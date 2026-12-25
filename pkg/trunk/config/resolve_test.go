package config_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/axnic/rtunk/pkg/trunk/config"
)

// TestResolve_InvalidSource: a plugins.sources entry has neither local: nor uri: set. Resolve
// must report an *InvalidSourceError rather than trying (and failing confusingly) to fetch it as
// a git source.
func TestResolve_InvalidSource(t *testing.T) {
	_, err := config.Resolve("testdata/trunk-invalid-source.yaml", t.TempDir())

	var invalidErr *config.InvalidSourceError
	require.ErrorAs(t, err, &invalidErr)
	assert.Equal(t, "neither", invalidErr.SourceID)
}

func TestResolve_MissingFile(t *testing.T) {
	_, err := config.Resolve("testdata/does-not-exist.yaml", t.TempDir())

	var readErr *config.ReadError
	require.ErrorAs(t, err, &readErr)
	assert.Equal(t, "testdata/does-not-exist.yaml", readErr.Path)
}

func TestResolve_InvalidYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trunk.yaml")
	require.NoError(t, os.WriteFile(path, []byte("version: [not-a-mapping\n"), 0o644))

	_, err := config.Resolve(path, t.TempDir())

	var parseErr *config.ParseError
	require.ErrorAs(t, err, &parseErr)
	assert.Equal(t, path, parseErr.Path)
}

// TestResolve_WithPluginRepo resolves a real trunk.yaml against a local plugin repository built
// from the excerpts documented in ARCHITECTURE.md (github.com/trunk-io/plugins), proving Resolve
// merges definitions from every category dir and that everything it enables/references checks
// out: this fixture is a fully valid, self-consistent config, so Resolve must return no error.
//
// The fixture's trunk.yaml only enables lint: [actionlint, prettier], actions: [commitlint],
// runtimes: [node] — Resolve's enabled+used filter must keep exactly that closure (actionlint's
// and prettier's own tools:, since they're referenced) and drop everything else the plugin repo
// merely defines: eslint/shellcheck (unreferenced tools, and shellcheck's download with them) and
// the go-mod-tidy action (defined but never enabled).
func TestResolve_WithPluginRepo(t *testing.T) {
	cfg, err := config.Resolve("testdata/trunk-with-plugins.yaml", t.TempDir())
	require.NoError(t, err)

	require.Contains(t, cfg.Downloads, "actionlint")
	assert.NotContains(t, cfg.Downloads, "shellcheck")

	assert.Contains(t, cfg.Tools, "actionlint")
	assert.Contains(t, cfg.Tools, "prettier")
	assert.NotContains(t, cfg.Tools, "eslint")
	assert.NotContains(t, cfg.Tools, "shellcheck")

	require.Contains(t, cfg.Lint.Definitions, "actionlint")
	require.Contains(t, cfg.Lint.Definitions, "prettier")

	// actionlint/prettier's own files: (github-workflow/javascript) must survive; "yaml", defined
	// but never referenced by an enabled linter, must not.
	assert.Contains(t, cfg.Lint.Files, "github-workflow")
	assert.Contains(t, cfg.Lint.Files, "javascript")
	assert.NotContains(t, cfg.Lint.Files, "yaml")

	require.Contains(t, cfg.Actions.Definitions, "commitlint")
	assert.NotContains(t, cfg.Actions.Definitions, "go-mod-tidy")

	require.Contains(t, cfg.Runtimes.Definitions, "node")
	assert.Equal(t, config.ShimList{"node", "npm", "npx", "corepack"}, cfg.Runtimes.Definitions["node"].Shims)

	// Environments (from the repo-root plugin.yaml) and Lint.CommentFormats (from linters/
	// plugin.yaml) are global config, not enableable definitions — they must survive Resolve's
	// enabled+used trim untouched, unlike everything asserted absent above.
	require.Len(t, cfg.Environments, 1)
	assert.Equal(t, "SYSTEM", cfg.Environments[0].Name)
	assert.ElementsMatch(t, []config.CommentFormat{
		{Name: "hash", LeadingDelimiter: "#"},
		{Name: "slashes-inline", LeadingDelimiter: "//"},
	}, cfg.Lint.CommentFormats)

	// SourceDir/SourceRoot let ${cwd}/${plugin} resolve into this local source's own directory
	// tree (pkg/run/engine's job): SourceDir is derived from the plugin.yaml's own path within
	// the source; SourceRoot is that source's own directory as mergePluginRepo resolved it.
	assert.Equal(t, filepath.Join("linters", "actionlint"), cfg.Lint.Definitions["actionlint"].SourceDir)
	wantRoot, err := filepath.Abs(filepath.Join("testdata", "pluginrepo"))
	require.NoError(t, err)
	assert.Equal(t, wantRoot, cfg.Lint.Definitions["actionlint"].SourceRoot)
}

// TestResolveAll_WithPluginRepo mirrors TestResolve_WithPluginRepo but via ResolveAll: every
// definition the fixture plugin repo contributes must survive, including eslint/shellcheck
// (unreferenced tools) and go-mod-tidy (a defined but never-enabled action) that Resolve trims.
func TestResolveAll_WithPluginRepo(t *testing.T) {
	cfg, err := config.ResolveAll("testdata/trunk-with-plugins.yaml", t.TempDir())
	require.NoError(t, err)

	assert.Contains(t, cfg.Tools, "eslint")
	assert.Contains(t, cfg.Tools, "shellcheck")
	assert.Contains(t, cfg.Downloads, "shellcheck")
	assert.Contains(t, cfg.Actions.Definitions, "go-mod-tidy")
	assert.Contains(t, cfg.Lint.Files, "yaml", "unreferenced but defined file type; Resolve trims it, ResolveAll keeps it")

	require.Len(t, cfg.Environments, 1)
	assert.Equal(t, "SYSTEM", cfg.Environments[0].Name)
	assert.Len(t, cfg.Lint.CommentFormats, 2)
}

// TestResolve_DuplicateResource: two plugin.yaml files under the same local source both define a
// tool named "foo". Resolve must report a *DuplicateError, and the later file (foo-b, sorted
// after foo-a) must win the overwrite.
func TestResolve_DuplicateResource(t *testing.T) {
	cfg, err := config.Resolve("testdata/trunk-duplicate.yaml", t.TempDir())

	var dupErr *config.DuplicateError
	require.ErrorAs(t, err, &dupErr)
	assert.Equal(t, "tool", dupErr.Category)
	assert.Equal(t, "foo", dupErr.Key)

	require.Contains(t, cfg.Tools, "foo")
	assert.Equal(t, "2.0.0", cfg.Tools["foo"].KnownGoodVersion, "later source must win the whole key, not merge fields")
}

// TestResolve_DanglingReference: a linter names a tool that no plugin.yaml defines. Resolve
// itself reads it in without complaint; Validate must report a *ReferenceError identifying
// exactly what's missing.
func TestResolve_DanglingReference(t *testing.T) {
	cfg, err := config.Resolve("testdata/trunk-dangling.yaml", t.TempDir())
	require.NoError(t, err)

	err = cfg.Validate()

	var refErr *config.ReferenceError
	require.ErrorAs(t, err, &refErr)
	assert.Equal(t, "lint", refErr.Category)
	assert.Equal(t, "orphan", refErr.Key)
	assert.Equal(t, "tools", refErr.Field)
	assert.Equal(t, "nonexistent-tool", refErr.Reference)
}

// TestResolve_SourceNotFound: a `local:` plugin source pointing nowhere is a config error — unlike
// a git source, a local source is expected to already be present, never fetched.
func TestResolve_SourceNotFound(t *testing.T) {
	path := filepath.Join(initGitRepo(t), "trunk.yaml")
	require.NoError(t, os.WriteFile(path, []byte("plugins:\n  sources:\n    - id: gone\n      local: ./nowhere\n"), 0o644))

	_, err := config.Resolve(path, t.TempDir())

	var notFoundErr *config.SourceNotFoundError
	require.ErrorAs(t, err, &notFoundErr)
	assert.Equal(t, "gone", notFoundErr.SourceID)
}

func TestResolve_LocalSource_StampsActionSourceDirAndRoot(t *testing.T) {
	cfg, err := config.Resolve("testdata/trunk-with-plugins.yaml", "")
	require.NoError(t, err)
	a, ok := cfg.Actions.Definitions["commitlint"]
	require.True(t, ok, "trunk-with-plugins.yaml enables the commitlint action")
	assert.Equal(t, "actions/commitlint", a.SourceDir)
	absRepo, err := filepath.Abs("testdata/pluginrepo")
	require.NoError(t, err)
	assert.Equal(t, absRepo, a.SourceRoot)
}

func TestResolve_LinterDownloadBecomesATool(t *testing.T) {
	root := t.TempDir()
	write := func(path, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	write(filepath.Join(root, "p", "linters", "oxipng", "plugin.yaml"), `lint:
  downloads:
    - name: oxipng
      downloads: [{url: "https://example.invalid/oxipng"}]
  definitions:
    - name: oxipng
      download: oxipng
      known_good_version: 9.1.5
`)
	file := filepath.Join(root, ".rtunk", "rtunk.yaml")
	write(file, "plugins:\n  sources:\n    - id: p\n      local: p\nlint:\n  enabled: [oxipng@10.2.0]\n")

	cfg, err := config.Resolve(file, t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, []string{"oxipng"}, cfg.Lint.Definitions["oxipng"].Tools)
	assert.Equal(t, "oxipng", cfg.Tools["oxipng"].Download)
	assert.Contains(t, cfg.Downloads, "oxipng")
}

func TestResolve_ProjectLintDefinitionsOverlayThePlugins(t *testing.T) {
	root := t.TempDir()
	write := func(path, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	write(filepath.Join(root, "p", "linters", "shfmt", "plugin.yaml"), `lint:
  definitions:
    - name: shfmt
      description: kept
      commands:
        - {name: format, run: "shfmt -w -s ${target}", formatter: true, batch: true}
        - {name: other, run: other}
`)
	file := filepath.Join(root, ".rtunk", "rtunk.yaml")
	write(file, `plugins:
  sources: [{id: p, local: p}]
lint:
  enabled: [shfmt]
  definitions:
    - name: shfmt
      commands:
        - {name: format, run: "shfmt -w ${target}"}
        - {name: extra, run: extra}
`)
	write(filepath.Join(root, ".rtunk", "user.yaml"), `lint:
  definitions:
    - name: shfmt
      commands: [{name: format, batch: false}]
`)

	cfg, err := config.Resolve(file, t.TempDir())
	require.NoError(t, err)
	l := cfg.Lint.Definitions["shfmt"]
	assert.Equal(t, "kept", l.Description)
	assert.Equal(t, []config.Command{
		{Name: "format", Run: "shfmt -w ${target}", Formatter: true},
		{Name: "other", Run: "other"},
		{Name: "extra", Run: "extra"},
	}, l.Commands)
}

func TestResolve_ProjectLinterWithItsOwnDownload(t *testing.T) {
	file := filepath.Join(t.TempDir(), ".rtunk", "rtunk.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
	require.NoError(t, os.WriteFile(file, []byte(`lint:
  enabled: [mylint@1.2.3]
  downloads:
    - name: mylint
      downloads: [{url: "https://example.invalid/mylint"}]
  definitions:
    - name: mylint
      download: mylint
      commands: [{name: lint, run: "mylint ${target}"}]
`), 0o600))

	cfg, err := config.Resolve(file, t.TempDir())
	require.NoError(t, err)
	require.NoError(t, cfg.Validate())
	assert.Equal(t, []string{"mylint"}, cfg.Lint.Definitions["mylint"].Tools)
	assert.Equal(t, config.Tool{Name: "mylint", Download: "mylint", Shims: []string{"mylint"}}, cfg.Tools["mylint"])
	assert.Contains(t, cfg.Downloads, "mylint")
}

// writePlugin writes a config whose only source holds plugin, and returns the config's path.
func writePlugin(t *testing.T, plugin, cfg string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "p", "linters", "x")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte(plugin), 0o600))
	file := filepath.Join(root, ".rtunk", "rtunk.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
	require.NoError(t, os.WriteFile(file, []byte("plugins: {sources: [{id: p, local: p}]}\n"+cfg), 0o600))
	return file
}

func TestResolve_ProjectOverridesAPluginLintersInlineTool(t *testing.T) {
	file := writePlugin(t, `lint:
  downloads: [{name: tl}]
  definitions:
    - {name: tl, download: tl, known_good_version: 1.0.0}
    - {name: rl, runtime: node, package: rl, known_good_version: 1.0.0}
`, `lint:
  enabled: [tl, rl]
  downloads: [{name: tl2}]
  definitions:
    - {name: tl, download: tl2, known_good_version: 2.0.0}
    - {name: rl, package: rl-fork}
`)
	cfg, err := config.Resolve(file, t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, config.Tool{Name: "tl", Download: "tl2", Shims: []string{"tl"}, KnownGoodVersion: "2.0.0"}, cfg.Tools["tl"])
	assert.Equal(t, config.Tool{Name: "rl", Runtime: "node", Package: "rl-fork", KnownGoodVersion: "1.0.0"}, cfg.Tools["rl"])
}

func TestResolve_PinAppliesToAMainToolOfAnotherName(t *testing.T) {
	plugin := `tools:
  definitions: [{name: dotnet, known_good_version: 7.0.400}]
lint:
  definitions: [{name: dotnet-format, main_tool: dotnet}]
`
	for enabled, want := range map[string]string{"dotnet-format@8.0.100": "8.0.100", "dotnet-format": "7.0.400"} {
		cfg, err := config.Resolve(writePlugin(t, plugin, "lint: {enabled: ["+enabled+"]}\n"), t.TempDir())
		require.NoError(t, err)
		assert.Equal(t, want, cfg.Tools["dotnet"].KnownGoodVersion, enabled)
	}
}

func TestSourceNotFoundError_Hint(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".rtunk", "local-plugin"), 0o750))
	file := filepath.Join(root, ".rtunk", "rtunk.yaml")
	require.NoError(t, os.WriteFile(file, []byte("plugins:\n  sources:\n    - id: x\n      local: local-plugin\n"), 0o600))

	_, err := config.Resolve(file, t.TempDir())
	assert.ErrorContains(t, err, `did you mean ".rtunk/local-plugin"?`)
}

// TestResolve_LocalSource_ResolvedFromRepoRoot: with the config in .trunk/, `local:` is relative to
// the repo root, not to .trunk/ (issue #62).
func TestResolve_LocalSource_ResolvedFromRepoRoot(t *testing.T) {
	root := initGitRepo(t)
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".trunk", "plugins", "myplugin"), 0o755))
	path := filepath.Join(root, ".trunk", "trunk.yaml")
	require.NoError(t, os.WriteFile(path, []byte("plugins:\n  sources:\n    - id: myplugin\n      local: .trunk/plugins/myplugin\n"), 0o644))

	_, err := config.Resolve(path, t.TempDir())
	var notFoundErr *config.SourceNotFoundError
	assert.NotErrorAs(t, err, &notFoundErr)
}

func TestResolve_ActionsDisabledList_Parsed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trunk.yaml")
	require.NoError(t, os.WriteFile(path, []byte("version: \"0.1\"\nactions:\n  enabled: [commitlint]\n  disabled: [trunk-announce]\n"), 0o644))
	cfg, err := config.Resolve(path, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"trunk-announce"}, cfg.Actions.Disabled)
}

// initGitRepo returns a fresh, empty git repo: `local:` plugin sources resolve from the git root.
func initGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, exec.Command("git", "-C", dir, "init", "-q").Run())
	return dir
}

// writeConfigDir writes files (name -> body) into a fresh dir and returns the path of its
// trunk.yaml, for the override-file tests below.
func writeConfigDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := initGitRepo(t)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub"), 0o755))
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	return filepath.Join(dir, "trunk.yaml")
}

func TestResolve_OverrideFiles_ListsAddUpAndLastFileWins(t *testing.T) {
	path := writeConfigDir(t, map[string]string{
		"trunk.yaml":       "lint:\n  enabled: [gofmt@1.0.0, yamllint]\n",
		"user_trunk.yaml":  "lint:\n  enabled: [shellcheck]\n",
		"user.yaml":        "lint:\n  enabled: [gofmt@2.0.0]\n",
		"rtunk.local.yaml": "lint:\n  enabled: [shfmt]\nactions:\n  enabled: [hook]\n  disabled: [noisy]\n",
	})

	cfg, err := config.ResolveAll(path, t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, []string{"gofmt@2.0.0", "yamllint", "shellcheck", "shfmt"}, cfg.Lint.Enabled,
		"ids added, a later pin replaces the earlier one in place")
	assert.Equal(t, []string{"hook"}, cfg.Actions.Enabled)
	assert.Equal(t, []string{"noisy"}, cfg.Actions.Disabled)
}

func TestResolve_LintDisabledDropsAnyEnabledEntry(t *testing.T) {
	path := writeConfigDir(t, map[string]string{
		"trunk.yaml":       "lint:\n  enabled: [gofmt, yamllint@1.0.0, shellcheck]\n",
		"user.yaml":        "lint:\n  enabled: [shfmt]\n",
		"rtunk.local.yaml": "lint:\n  disabled: [yamllint, shfmt]\n",
	})

	cfg, err := config.ResolveAll(path, t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, []string{"gofmt", "shellcheck"}, cfg.Lint.Enabled)
}

func TestResolve_OverrideSourcesMergeByIDAndScalarsReplace(t *testing.T) {
	path := writeConfigDir(t, map[string]string{
		"trunk.yaml":       "version: \"0.1\"\nplugins:\n  sources:\n    - id: a\n      local: .\n    - id: b\n      local: .\n",
		"rtunk.local.yaml": "version: \"0.2\"\nplugins:\n  sources:\n    - id: a\n      local: sub\n    - id: c\n      local: sub\n",
	})

	cfg, err := config.ResolveAll(path, t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, "0.2", cfg.Version)
	assert.Equal(t, "sub", cfg.Plugins.Sources["a"].Local, "same id: the override replaces the source")
	assert.Equal(t, ".", cfg.Plugins.Sources["b"].Local)
	assert.Contains(t, cfg.Plugins.Sources, "c", "a new id is added")
}

func TestResolve_InvalidOverrideReportsItsOwnPath(t *testing.T) {
	path := writeConfigDir(t, map[string]string{
		"trunk.yaml": "version: \"0.1\"\n",
		"user.yaml":  "version: [not-a-mapping\n",
	})

	_, err := config.ResolveAll(path, t.TempDir())

	var parseErr *config.ParseError
	require.ErrorAs(t, err, &parseErr)
	assert.Equal(t, filepath.Join(filepath.Dir(path), "user.yaml"), parseErr.Path)
}

func TestResolve_OverrideProvenance(t *testing.T) {
	path := writeConfigDir(t, map[string]string{
		"trunk.yaml":       "lint:\n  enabled: [gofmt, yamllint]\n  disabled: [old]\n",
		"user.yaml":        "lint:\n  enabled: [shfmt, gofmt@2.0.0]\n",
		"rtunk.local.yaml": "lint:\n  disabled: [yamllint@1.0.0]\n",
	})

	cfg, err := config.ResolveAll(path, t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"shfmt": "user.yaml", "gofmt": "user.yaml"}, cfg.Lint.EnabledFrom,
		"only entries an override set; the base file's own are left out")
	assert.Equal(t, map[string]string{"old": "trunk.yaml", "yamllint": "rtunk.local.yaml"}, cfg.Lint.DisabledFrom,
		"disabling is attributed to any file, base included, by bare id")
}

// TestResolve_LintIgnore: lint.ignore entries parse as written, and an override file's entries are
// added after the base file's rather than replacing them.
func TestResolve_LintIgnore(t *testing.T) {
	tests := []struct {
		name     string
		base     string
		override string
		want     []config.IgnoreRule
	}{
		{
			name: "none",
			base: "version: 0.1\n",
			want: nil,
		},
		{
			name: "all linters and a named one",
			base: "lint:\n  ignore:\n    - linters: [ALL]\n      paths: [.mise/]\n    - linters: [prettier, yamllint]\n      paths: [docs/**, '*.lock']\n",
			want: []config.IgnoreRule{
				{Linters: []string{"ALL"}, Paths: []string{".mise/"}},
				{Linters: []string{"prettier", "yamllint"}, Paths: []string{"docs/**", "*.lock"}},
			},
		},
		{
			name:     "override entries follow the base's",
			base:     "lint:\n  ignore:\n    - linters: [ALL]\n      paths: [a/]\n",
			override: "lint:\n  ignore:\n    - linters: [ALL]\n      paths: [b/]\n",
			want: []config.IgnoreRule{
				{Linters: []string{"ALL"}, Paths: []string{"a/"}},
				{Linters: []string{"ALL"}, Paths: []string{"b/"}},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "trunk.yaml"), []byte(tc.base), 0o644))
			if tc.override != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "rtunk.local.yaml"), []byte(tc.override), 0o644))
			}

			cfg, err := config.Resolve(filepath.Join(dir, "trunk.yaml"), t.TempDir())
			require.NoError(t, err)
			assert.Equal(t, tc.want, cfg.Lint.Ignore)
		})
	}
}

func TestResolve_LinterToolsFromMainToolAndPackage(t *testing.T) {
	file := filepath.Join(t.TempDir(), ".rtunk", "rtunk.yaml")
	require.NoError(t, os.MkdirAll(filepath.Join(filepath.Dir(file), "p", "linters", "x"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "p", "linters", "x", "plugin.yaml"), []byte(`runtimes:
  definitions: [{type: node}, {type: java}]
tools:
  definitions:
    - {name: regal, runtime: node, package: regal}
    - {name: oxlint, runtime: node, package: oxlint}
    - {name: oxfmt, runtime: node, package: oxfmt}
lint:
  definitions:
    - {name: regal, main_tool: regal}
    - {name: oxlint, main_tool: oxlint, tools: [oxfmt]}
    - {name: remark-lint, runtime: node, package: remark-cli, extra_packages: [preset], known_good_version: 12.0.1}
    - {name: ktlint, runtime: java}
`), 0o600))
	require.NoError(t, os.WriteFile(file, []byte(`plugins: {sources: [{id: p, local: .rtunk/p}]}
lint: {enabled: [regal, oxlint, remark-lint, ktlint]}
`), 0o600))

	cfg, err := config.Resolve(file, t.TempDir())
	require.NoError(t, err)
	require.NoError(t, cfg.Validate())
	assert.Equal(t, []string{"regal"}, cfg.Lint.Definitions["regal"].Tools)
	assert.Equal(t, []string{"oxlint", "oxfmt"}, cfg.Lint.Definitions["oxlint"].Tools)
	assert.Equal(t, []string{"remark-lint"}, cfg.Lint.Definitions["remark-lint"].Tools)
	assert.Equal(t, config.Tool{
		Name: "remark-lint", Runtime: "node", Package: "remark-cli", ExtraPackages: []string{"preset"}, KnownGoodVersion: "12.0.1",
	}, cfg.Tools["remark-lint"])
	assert.Empty(t, cfg.Lint.Definitions["ktlint"].Tools)
	assert.Contains(t, cfg.Runtimes.Definitions, "java")
}

func TestResolve_EnabledMapForm(t *testing.T) {
	resolve := func(t *testing.T, enabled string) (config.Config, error) {
		t.Helper()
		file := filepath.Join(t.TempDir(), "rtunk.yaml")
		require.NoError(t, os.WriteFile(file, []byte(`lint:
  definitions:
    - name: ruff
      runtime: python
      package: ruff
      commands: [{name: lint}, {name: format, enabled: false}]
    - {name: plain}
  enabled:
    - plain
    - `+enabled+"\n"), 0o600))
		return config.Resolve(file, t.TempDir())
	}

	t.Run("commands", func(t *testing.T) {
		cfg, err := resolve(t, "ruff@0.14.3: {commands: [format]}")
		require.NoError(t, err)
		assert.Equal(t, []string{"plain", "ruff@0.14.3"}, cfg.Lint.Enabled)
		assert.Equal(t, []config.Command{{Name: "format"}}, cfg.Lint.Definitions["ruff"].Commands)
	})
	t.Run("packages", func(t *testing.T) {
		cfg, err := resolve(t, "ruff@0.14.3: {packages: [nbqa@1.8.5, bare]}")
		require.NoError(t, err)
		require.Len(t, cfg.Lint.Definitions["ruff"].Tools, 1)
		id := cfg.Lint.Definitions["ruff"].Tools[0]
		assert.Regexp(t, `^ruff\+[0-9a-f]{8}$`, id, "its own install, not the one shared by plain ruff@0.14.3")
		assert.Equal(t, []string{"nbqa==1.8.5", "bare"}, cfg.Tools[id].ExtraPackages)
	})
	t.Run("unknown command", func(t *testing.T) {
		_, err := resolve(t, "ruff: {commands: [nope]}")
		require.ErrorContains(t, err, `ruff has no command "nope"`)
	})
	t.Run("packages without a package manager", func(t *testing.T) {
		_, err := resolve(t, "plain: {packages: [x]}")
		require.ErrorContains(t, err, "plain does not support packages")
	})
}
