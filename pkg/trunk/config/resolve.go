package config

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/axnic/rtunk/pkg/git"
)

// pluginCategories are the plugin repository subdirs that hold plugin.yaml files
// (ARCHITECTURE.md "Plugin repository layout"). repo-tools/ is deliberately excluded: it is
// internal tooling for the plugins repo itself, not consumed by trunk/rtunk.
var pluginCategories = []string{"linters", "actions", "tools", "runtimes"}

// trunkFile is the raw shape of a trunk.yaml file, as YAML naturally decodes it (lists, not
// maps) — the lecture phase's output, before Resolve merges it into a map-keyed Config.
type trunkFile struct {
	Version string `yaml:"version"`
	CLI     struct {
		Version string `yaml:"version"`
	} `yaml:"cli"`
	Plugins struct {
		Sources []PluginSource `yaml:"sources"`
	} `yaml:"plugins"`
	Runtimes struct {
		Enabled []string `yaml:"enabled"`
	} `yaml:"runtimes"`
	Lint struct {
		Entries  []yaml.Node  `yaml:"enabled"` // split into Enabled and options by readTrunkFile
		Enabled  []string     `yaml:"-"`
		Disabled []string     `yaml:"disabled"` // dropped from Enabled by readLayered, whichever file enabled them
		Ignore   []IgnoreRule `yaml:"ignore"`
		// Definitions stay raw nodes: overlayLinters must tell a key left out from a zero value.
		Definitions []yaml.Node `yaml:"definitions"`
		Downloads   []Download  `yaml:"downloads"`
	} `yaml:"lint"`
	Downloads []Download `yaml:"downloads"`
	Actions   struct {
		Enabled  []string `yaml:"enabled"`
		Disabled []string `yaml:"disabled"`
	} `yaml:"actions"`

	warnings                  []string
	options                   map[string]linterOptions // by bare id, of the lint.enabled entries that have some
	enabledFrom, disabledFrom map[string]string        // see LintConfig; filled by readLayered
}

// pluginFile is the raw shape of one plugin.yaml: any mix of the section kinds below
// (ARCHITECTURE.md "a single file commonly mixes sections"). The same shape covers both a
// resource file (linters/<name>/plugin.yaml, contributing Lint.Definitions etc.) and a global
// config file (the repo-root plugin.yaml, contributing Environments; a category-root file like
// linters/plugin.yaml, contributing Lint.CommentFormats) — whichever fields a given file sets.
type pluginFile struct {
	Environments []NamedEnvironment `yaml:"environments"`
	Downloads    []Download         `yaml:"downloads"`
	Tools        struct {
		Definitions []Tool `yaml:"definitions"`
	} `yaml:"tools"`
	Lint struct {
		Definitions    []Linter        `yaml:"definitions"`
		Downloads      []Download      `yaml:"downloads"`
		CommentFormats []CommentFormat `yaml:"comment_formats"`
		Files          []FileType      `yaml:"files"`
	} `yaml:"lint"`
	Actions struct {
		Definitions []Action `yaml:"definitions"`
	} `yaml:"actions"`
	Runtimes struct {
		Definitions []Runtime `yaml:"definitions"`
	} `yaml:"runtimes"`
}

// Resolve reads the trunk.yaml file at path and merges in every definition contributed by its
// plugin sources — local ones read straight off disk, git ones fetched via fetchGitSource, which
// caches the parsed result (not the raw checkout) under cacheDir ("" uses the OS default cache
// dir). See the package doc for the pipeline; call Validate on the result to check enabled lists
// and dangling references. Before returning, filterEnabled trims the merged result down to what
// trunk.yaml actually enabled plus whatever those enabled definitions reference transitively — a
// plugin source's whole catalog is a poor stand-in for "the effective configuration" (mirrors
// `trunk config print`'s default view). Use ResolveAll for the untrimmed catalog (`trunk config
// print --all`). The returned Config is always populated with everything Resolve managed to read
// (and keep), even when it also returns an error — callers that only care about specific
// resources may still use it.
func Resolve(file, cacheDir string) (Config, error) {
	cfg, err := resolveMerged(file, cacheDir)
	filterEnabled(&cfg)
	return cfg, err
}

// ResolveAll is Resolve without the enabled+used trim: every definition merged from trunk.yaml's
// plugin sources, regardless of what trunk.yaml itself turns on (`trunk config print --all`).
// Environments and Lint.CommentFormats are global, non-enableable config either way, so they're
// identical between Resolve and ResolveAll.
func ResolveAll(file, cacheDir string) (Config, error) {
	return resolveMerged(file, cacheDir)
}

// resolveMerged is Resolve/ResolveAll's shared pipeline, before filterEnabled trims anything.
func resolveMerged(file, cacheDir string) (cfg Config, err error) {
	cfg = Config{
		Tools:     map[string]Tool{},
		Downloads: map[string]Download{},
	}
	cfg.Plugins.Sources = map[string]PluginSource{}
	cfg.Runtimes.Definitions = map[string]Runtime{}
	cfg.Lint.Definitions = map[string]Linter{}
	cfg.Lint.Files = map[string]FileType{}
	cfg.Actions.Definitions = map[string]Action{}

	// 1. Lecture
	tf, err := readLayered(file)
	if err != nil {
		return cfg, err
	}
	cfg.Version = tf.Version
	cfg.Warnings = tf.warnings
	cfg.CLI.Version = tf.CLI.Version
	cfg.Runtimes.Enabled = tf.Runtimes.Enabled
	cfg.Lint.Enabled = tf.Lint.Enabled
	cfg.Lint.Ignore = tf.Lint.Ignore
	cfg.Lint.EnabledFrom, cfg.Lint.DisabledFrom = tf.enabledFrom, tf.disabledFrom
	cfg.Actions.Enabled = tf.Actions.Enabled
	cfg.Actions.Disabled = tf.Actions.Disabled

	var errs []error
	mergeKeyed(cfg.Plugins.Sources, tf.Plugins.Sources, func(s PluginSource) string { return s.ID }, "plugin source", &errs)

	// 2. Merge
	for _, src := range tf.Plugins.Sources {
		switch {
		case src.Local != "":
			// Like trunk, local: is relative to the git repo root; outside git, to the project root
			// (the parent of .trunk/.rtunk).
			root, err := git.RepoRoot(filepath.Dir(file))
			if err != nil {
				root = filepath.Dir(filepath.Dir(file))
			}
			dir := filepath.Join(root, src.Local)
			if info, statErr := os.Stat(dir); statErr != nil || !info.IsDir() {
				notFound := &SourceNotFoundError{SourceID: src.ID, Path: dir}
				// The config-relative spelling is the common mistake: name the one that works.
				beside := filepath.Join(filepath.Dir(file), src.Local)
				if info, statErr := os.Stat(beside); statErr == nil && info.IsDir() {
					notFound.Hint = filepath.Join(filepath.Base(filepath.Dir(file)), src.Local)
				}
				return cfg, notFound
			}
			if err := mergePluginRepo(&cfg, dir, &errs); err != nil {
				return cfg, err
			}
		case src.URI != "":
			defs, dupErrs, err := fetchGitSource(cacheDir, src)
			if err != nil {
				return cfg, err
			}
			errs = append(errs, dupErrs...)
			mergeSourceInto(&cfg, defs, &errs)
		default:
			return cfg, &InvalidSourceError{SourceID: src.ID}
		}
	}

	// The project's own recipes replace a plugin's of the same name.
	for _, d := range slices.Concat(tf.Downloads, tf.Lint.Downloads) {
		cfg.Downloads[d.Name] = d
	}
	if err := overlayLinters(cfg.Lint.Definitions, tf.Lint.Definitions); err != nil {
		return cfg, &ParseError{Path: file, Err: err}
	}
	addLinterTools(cfg.Lint.Definitions, cfg.Tools) // last: the tool is made from the overridden keys
	pinMainTools(&cfg)
	if err := applyOptions(&cfg, tf.options); err != nil {
		return cfg, &ParseError{Path: file, Err: err}
	}

	return cfg, errors.Join(errs...)
}

// overlayLinters applies the project's own lint.definitions over the plugins': only the keys an
// entry sets change, and its commands are matched by name (an unknown name adds a command).
func overlayLinters(defs map[string]Linter, nodes []yaml.Node) error {
	for i := range nodes {
		var over struct {
			Name     string      `yaml:"name"`
			Commands []yaml.Node `yaml:"commands"`
		}
		if err := nodes[i].Decode(&over); err != nil {
			return err
		}
		l := defs[over.Name]
		cmds := slices.Clone(l.Commands)
		if err := nodes[i].Decode(&l); err != nil {
			return err
		}
		for j := range over.Commands {
			var c Command
			if err := over.Commands[j].Decode(&c); err != nil {
				return err
			}
			found := false
			for k := range cmds { // every same-named command: a plugin may have one per platform
				if cmds[k].Name != c.Name {
					continue
				}
				found = true
				if err := over.Commands[j].Decode(&cmds[k]); err != nil {
					return err
				}
			}
			if !found {
				cmds = append(cmds, c)
			}
		}
		l.Commands = cmds
		defs[over.Name] = l
	}
	return nil
}

func readTrunkFile(path string) (trunkFile, error) {
	var tf trunkFile
	data, err := os.ReadFile(path)
	if err != nil {
		return tf, &ReadError{Path: path, Err: err}
	}
	if err := yaml.Unmarshal(data, &tf); err != nil {
		return tf, &ParseError{Path: path, Err: err}
	}
	tf.options = map[string]linterOptions{}
	for i := range tf.Lint.Entries {
		if err := tf.addEnabledEntry(&tf.Lint.Entries[i]); err != nil {
			return tf, &ParseError{Path: path, Err: err}
		}
	}
	tf.warnings = fileWarnings(filepath.Base(path), data, tf)
	return tf, nil
}

// unknownKeyRE matches yaml.v3's KnownFields error for one key.
var unknownKeyRE = regexp.MustCompile(`^line (\d+): field (.+) not found in type`)

// fileWarnings lists what one config file says that has no effect: keys rtunk does not read
// (misspelled, or a trunk section it does not support) and linters it both enables and disables.
func fileWarnings(name string, data []byte, tf trunkFile) []string {
	var out []string
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var typeErr *yaml.TypeError
	if err := dec.Decode(&trunkFile{}); errors.As(err, &typeErr) {
		for _, e := range typeErr.Errors {
			if m := unknownKeyRE.FindStringSubmatch(e); m != nil {
				out = append(out, fmt.Sprintf("%s:%s: key %q is not supported and has no effect", name, m[1], m[2]))
			}
		}
	}
	off := enabledIDs(tf.Lint.Disabled)
	for _, e := range tf.Lint.Enabled {
		if _, ok := off[bareID(e)]; ok {
			out = append(out, fmt.Sprintf("%s: %s is both enabled and disabled, it stays disabled", name, bareID(e)))
		}
	}
	return out
}

// linterOptions is what the map form of a lint.enabled entry sets
// (`- eslint@8.57.0: {packages: [...]}`).
type linterOptions struct {
	Commands []string `yaml:"commands"` // the only commands to run, whatever their own enabled:
	Packages []string `yaml:"packages"` // installed next to the linter's own, as name@version
}

// addEnabledEntry reads one lint.enabled entry, either `id@version` or its map form.
func (tf *trunkFile) addEnabledEntry(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		var e string
		if err := n.Decode(&e); err != nil {
			return err
		}
		tf.Lint.Enabled = append(tf.Lint.Enabled, e)
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		var o linterOptions
		if err := n.Content[i+1].Decode(&o); err != nil {
			return err
		}
		tf.Lint.Enabled = append(tf.Lint.Enabled, n.Content[i].Value)
		tf.options[bareID(n.Content[i].Value)] = o
	}
	return nil
}

// packageVersionSeparator is how each package manager spells trunk's `name@version`, where it is
// not "@" already.
var packageVersionSeparator = map[string]string{"python": "==", "ruby": ":", "php": ":"}

// applyOptions applies the map-form lint.enabled entries to the linters they enable.
func applyOptions(cfg *Config, options map[string]linterOptions) error {
	for id, o := range options {
		l, ok := cfg.Lint.Definitions[id]
		if !ok {
			continue // an unknown id, options or not
		}
		if len(o.Commands) > 0 {
			var cmds []Command
			for _, c := range l.Commands {
				if slices.Contains(o.Commands, c.Name) {
					c.Enabled = nil
					cmds = append(cmds, c)
				}
			}
			for _, name := range o.Commands {
				if !slices.ContainsFunc(cmds, func(c Command) bool { return c.Name == name }) {
					return fmt.Errorf("lint.enabled: %s has no command %q", id, name)
				}
			}
			l.Commands = cmds
		}
		if len(o.Packages) > 0 {
			var toolID string
			if len(l.Tools) > 0 {
				toolID = cmp.Or(l.MainTool, l.Tools[0])
			}
			t := cfg.Tools[toolID]
			if t.Package == "" {
				return fmt.Errorf("lint.enabled: %s does not support packages: it is not installed by a package manager", id)
			}
			t.ExtraPackages = slices.Clone(t.ExtraPackages)
			for _, p := range o.Packages {
				if i, sep := strings.LastIndex(p, "@"), packageVersionSeparator[t.Runtime]; i > 0 && sep != "" {
					p = p[:i] + sep + p[i+1:]
				}
				t.ExtraPackages = append(t.ExtraPackages, p)
			}
			// Installs are keyed by tool id and version: a set of packages needs an id of its own.
			sum := sha256.Sum256([]byte(strings.Join(t.ExtraPackages, "\n")))
			t.Name = toolID + "+" + hex.EncodeToString(sum[:4])
			cfg.Tools[t.Name] = t
			l.Tools = slices.Clone(l.Tools)
			l.Tools[slices.Index(l.Tools, toolID)] = t.Name
			l.MainTool = t.Name
		}
		cfg.Lint.Definitions[id] = l
	}
	return nil
}

// overrideFiles are the local override files read, in this order, from the directory of the
// config file: trunk's own user_trunk.yaml and user.yaml, then rtunk.local.yaml. They are meant to
// stay out of version control (rtunk init's .rtunk/.gitignore lists them).
var overrideFiles = []string{"user_trunk.yaml", "user.yaml", "rtunk.local.yaml"}

// readLayered reads path, merges every override file next to it over it (the last one wins), then
// drops what lint.disabled turns off.
func readLayered(path string) (trunkFile, error) {
	tf, err := readTrunkFile(path)
	if err != nil {
		return tf, err
	}
	tf.enabledFrom, tf.disabledFrom = map[string]string{}, map[string]string{}
	noteDisabled := func(f trunkFile, name string) {
		for _, e := range f.Lint.Disabled {
			tf.disabledFrom[bareID(e)] = name
		}
	}
	noteDisabled(tf, filepath.Base(path))
	for _, name := range overrideFiles {
		over, err := readTrunkFile(filepath.Join(filepath.Dir(path), name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return tf, err
		}
		for _, e := range over.Lint.Enabled {
			tf.enabledFrom[bareID(e)] = name
		}
		noteDisabled(over, name)
		tf.merge(over)
	}
	off := enabledIDs(tf.Lint.Disabled)
	tf.Lint.Enabled = slices.DeleteFunc(tf.Lint.Enabled, func(e string) bool {
		_, disabled := off[bareID(e)]
		return disabled
	})
	return tf, nil
}

// bareID is an enabled entry without its "@version" pin.
func bareID(entry string) string {
	id, _, _ := strings.Cut(entry, "@")
	return id
}

// merge applies an override file: its scalars replace the base's when set, its plugin sources
// merge by id, and its lists add to the base's (see mergeEnabled).
func (tf *trunkFile) merge(o trunkFile) {
	tf.warnings = append(tf.warnings, o.warnings...)
	tf.Version = cmp.Or(o.Version, tf.Version)
	tf.CLI.Version = cmp.Or(o.CLI.Version, tf.CLI.Version)
	for _, src := range o.Plugins.Sources {
		if i := slices.IndexFunc(tf.Plugins.Sources, func(e PluginSource) bool { return e.ID == src.ID }); i >= 0 {
			tf.Plugins.Sources[i] = src
		} else {
			tf.Plugins.Sources = append(tf.Plugins.Sources, src)
		}
	}
	tf.Runtimes.Enabled = mergeEnabled(tf.Runtimes.Enabled, o.Runtimes.Enabled)
	tf.Lint.Enabled = mergeEnabled(tf.Lint.Enabled, o.Lint.Enabled)
	for _, e := range o.Lint.Enabled {
		delete(tf.options, bareID(e)) // the later entry replaces the whole earlier one
	}
	maps.Copy(tf.options, o.options)
	tf.Lint.Disabled = append(tf.Lint.Disabled, o.Lint.Disabled...)
	tf.Lint.Ignore = append(tf.Lint.Ignore, o.Lint.Ignore...)
	tf.Lint.Definitions = append(tf.Lint.Definitions, o.Lint.Definitions...)
	tf.Lint.Downloads = append(tf.Lint.Downloads, o.Lint.Downloads...)
	tf.Downloads = append(tf.Downloads, o.Downloads...)
	tf.Actions.Enabled = mergeEnabled(tf.Actions.Enabled, o.Actions.Enabled)
	tf.Actions.Disabled = append(tf.Actions.Disabled, o.Actions.Disabled...)
}

// mergeEnabled adds extra's entries to base, one per bare id (the part before "@"): an id already
// in base keeps its position but takes the later entry, so an override can re-pin a version.
func mergeEnabled(base, extra []string) []string {
	for _, e := range extra {
		i := slices.IndexFunc(base, func(b string) bool { return bareID(b) == bareID(e) })
		if i >= 0 {
			base[i] = e
		} else {
			base = append(base, e)
		}
	}
	return base
}

// mergePluginRepo walks every plugin.yaml under dir's category subdirs and merges its
// definitions into cfg, recording any duplicate keys (within dir, or against what's already in
// cfg from an earlier source) into *errs.
func mergePluginRepo(cfg *Config, dir string, errs *[]error) error {
	defs, dupErrs, err := parseSourceDir(dir)
	if err != nil {
		return err
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	setSourceRoot(defs, absDir)
	*errs = append(*errs, dupErrs...)
	mergeSourceInto(cfg, defs, errs)
	return nil
}

// parseSourceDir walks dir's category subdirs and returns everything its plugin.yaml files
// define, unmerged — the per-source shape fetchGitSource caches. dupErrs holds a *DuplicateError
// for every key repeated across the plugin.yaml files within this one dir (e.g. two files each
// defining a tool named "foo"); duplicates against another source are mergeSourceInto's job.
func parseSourceDir(dir string) (defs sourceDefs, dupErrs []error, err error) {
	defs = sourceDefs{
		Downloads: map[string]Download{},
		Tools:     map[string]Tool{},
		Lint:      map[string]Linter{},
		Files:     map[string]FileType{},
		Actions:   map[string]Action{},
		Runtimes:  map[string]Runtime{},
	}

	// The repo-root plugin.yaml (environments:) and each category's own root plugin.yaml (e.g.
	// linters/plugin.yaml's lint.comment_formats:) are optional global config, not per-resource
	// definitions (ARCHITECTURE.md "Built-in / global config") — read whichever are present.
	globalFiles := make([]string, 0, 1+len(pluginCategories))
	globalFiles = append(globalFiles, filepath.Join(dir, "plugin.yaml"))
	for _, category := range pluginCategories {
		globalFiles = append(globalFiles, filepath.Join(dir, category, "plugin.yaml"))
	}
	for _, path := range globalFiles {
		pf, err := readPluginFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return sourceDefs{}, nil, err
		}
		defs.Environments = append(defs.Environments, pf.Environments...)
		defs.CommentFormats = append(defs.CommentFormats, pf.Lint.CommentFormats...)
		mergeKeyed(defs.Files, pf.Lint.Files, func(f FileType) string { return f.Name }, "file", &dupErrs)
	}

	for _, category := range pluginCategories {
		matches, err := filepath.Glob(filepath.Join(dir, category, "*", "plugin.yaml"))
		if err != nil {
			return sourceDefs{}, nil, err // malformed glob pattern; unreachable with our fixed patterns
		}
		for _, path := range matches {
			pf, err := readPluginFile(path)
			if err != nil {
				return sourceDefs{}, nil, err
			}

			// path is always dir/category/<name>/plugin.yaml (built from the Glob pattern just
			// above), so filepath.Dir(path) is always under dir -- Rel cannot fail here.
			sourceDir, relErr := filepath.Rel(dir, filepath.Dir(path))
			if relErr != nil {
				return sourceDefs{}, nil, relErr
			}
			for i := range pf.Lint.Definitions {
				pf.Lint.Definitions[i].SourceDir = sourceDir
			}
			for i := range pf.Actions.Definitions {
				pf.Actions.Definitions[i].SourceDir = sourceDir
			}

			mergeKeyed(defs.Downloads, pf.Downloads, func(d Download) string { return d.Name }, "download", &dupErrs)
			mergeKeyed(defs.Downloads, pf.Lint.Downloads, func(d Download) string { return d.Name }, "download", &dupErrs)
			mergeKeyed(defs.Tools, pf.Tools.Definitions, func(t Tool) string { return t.Name }, "tool", &dupErrs)
			mergeKeyed(defs.Lint, pf.Lint.Definitions, func(l Linter) string { return l.Name }, "lint", &dupErrs)
			mergeKeyed(defs.Actions, pf.Actions.Definitions, func(a Action) string { return a.ID }, "action", &dupErrs)
			mergeKeyed(defs.Runtimes, pf.Runtimes.Definitions, func(r Runtime) string { return r.Type }, "runtime", &dupErrs)
		}
	}
	return defs, dupErrs, nil
}

// addLinterTools makes Tools list everything the engine must install and put on PATH for a
// linter: its main_tool, and the tool it declares inline (download, or runtime and package).
func addLinterTools(linters map[string]Linter, tools map[string]Tool) {
	for name, l := range linters {
		if _, ok := tools[l.MainTool]; ok && !slices.Contains(l.Tools, l.MainTool) {
			l.Tools = append([]string{l.MainTool}, l.Tools...)
			linters[name] = l
		}
		packaged := l.Runtime != "" && l.Package != ""
		if (l.Download == "" && !packaged) || len(l.Tools) > 0 {
			continue
		}
		if _, ok := tools[name]; !ok {
			t := Tool{Name: name, Download: l.Download, Shims: []string{name}, KnownGoodVersion: l.KnownGoodVersion}
			if l.Download == "" {
				t.Runtime, t.Package, t.ExtraPackages, t.Shims = l.Runtime, l.Package, l.ExtraPackages, nil
			}
			tools[name] = t
		}
		l.Tools = []string{name}
		linters[name] = l
	}
}

// pinMainTools applies the version a linter is enabled at to its main_tool when that has another
// name (dotnet-format runs dotnet): versions are otherwise looked up under the tool's own id.
func pinMainTools(cfg *Config) {
	for _, e := range cfg.Lint.Enabled {
		id, version, pinned := strings.Cut(e, "@")
		main := cfg.Lint.Definitions[id].MainTool
		if t, ok := cfg.Tools[main]; ok && pinned && main != id {
			t.KnownGoodVersion = version
			cfg.Tools[main] = t
		}
	}
}

// setSourceRoot stamps root onto every Linter defs.Lint holds -- root is where ${plugin} should
// resolve to for this one source: a local source's own directory (mergePluginRepo), or a git
// source's persisted checkout (fetchGitSource). Map values aren't addressable in Go, so this reads
// each entry, sets the field, and writes it back.
func setSourceRoot(defs sourceDefs, root string) {
	for name, l := range defs.Lint {
		l.SourceRoot = root
		defs.Lint[name] = l
	}
	for name, a := range defs.Actions {
		a.SourceRoot = root
		defs.Actions[name] = a
	}
}

// readPluginFile reads and parses one plugin.yaml. A missing file is returned as the raw
// os.ErrNotExist-wrapping error (unwrapped by errors.Is), not a *ReadError, so callers reading an
// optional global file (see globalFiles above) can tell "absent" from "unreadable".
func readPluginFile(path string) (pluginFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return pluginFile{}, err
		}
		return pluginFile{}, &ReadError{Path: path, Err: err}
	}
	var pf pluginFile
	if err := yaml.Unmarshal(data, &pf); err != nil {
		return pluginFile{}, &ParseError{Path: path, Err: err}
	}
	return pf, nil
}

// mergeSourceInto folds defs into cfg's global maps, recording a *DuplicateError for any key
// already contributed by an earlier source into *errs.
func mergeSourceInto(cfg *Config, defs sourceDefs, errs *[]error) {
	cfg.Environments = append(cfg.Environments, defs.Environments...)
	cfg.Lint.CommentFormats = append(cfg.Lint.CommentFormats, defs.CommentFormats...)
	mergeMapInto(cfg.Downloads, defs.Downloads, "download", errs)
	mergeMapInto(cfg.Tools, defs.Tools, "tool", errs)
	mergeMapInto(cfg.Lint.Definitions, defs.Lint, "lint", errs)
	mergeMapInto(cfg.Lint.Files, defs.Files, "file", errs)
	mergeMapInto(cfg.Actions.Definitions, defs.Actions, "action", errs)
	mergeMapInto(cfg.Runtimes.Definitions, defs.Runtimes, "runtime", errs)
}

// mergeMapInto copies src into dst key by key, recording a *DuplicateError for any key already
// present in dst.
func mergeMapInto[T any](dst map[string]T, src map[string]T, category string, errs *[]error) {
	for k, v := range src {
		if _, exists := dst[k]; exists {
			*errs = append(*errs, &DuplicateError{Category: category, Key: k})
		}
		dst[k] = v
	}
}

// mergeKeyed inserts each item into dst, keyed by key(item). A key already present in dst (from
// an earlier file or source) is fully overwritten — never merged field-by-field — and the
// collision is appended to *errs as a *DuplicateError.
func mergeKeyed[T any](dst map[string]T, items []T, key func(T) string, category string, errs *[]error) {
	for _, item := range items {
		k := key(item)
		if _, exists := dst[k]; exists {
			*errs = append(*errs, &DuplicateError{Category: category, Key: k})
		}
		dst[k] = item
	}
}
