package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/axnic/rtunk/pkg/cache/download"
	"github.com/axnic/rtunk/pkg/trunk/config"
)

// runLinter runs linter (enabled alone, no tool) over dir and returns its messages per command
// output line.
func runLinter(t *testing.T, dir string, linter config.Linter) []string {
	t.Helper()
	cfg := config.Config{Lint: config.LintConfig{
		CategoryConfig: config.CategoryConfig[config.Linter]{
			Enabled:     []string{linter.Name},
			Definitions: map[string]config.Linter{linter.Name: linter},
		},
		Files: map[string]config.FileType{
			"text": {Name: "text", Extensions: []string{"txt"}},
			"go":   {Name: "go", Extensions: []string{"go"}},
		},
	}}
	events, err := Run(t.Context(), Env{Cfg: cfg, RepoRoot: dir, CacheDir: t.TempDir(), Concurrency: 1}, nil, notFormatter)
	require.NoError(t, err)
	var got []string
	for ev := range events {
		require.NoError(t, ev.Err)
		for _, f := range ev.Findings {
			got = append(got, f.Message)
		}
	}
	return got
}

func echoCommand(name, text string, files ...string) config.Command {
	return config.Command{
		Name: name, Run: "echo " + text, Files: files, Output: "regex", Batch: true,
		ParseRegex: `(?P<path>[^:\n]+):(?P<line>\d+):(?P<message>.*)`,
	}
}

func TestRun_CommandFiles(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "a.txt"), "x\n")
	mustWrite(t, filepath.Join(dir, "b.go"), "x\n")
	mustWrite(t, filepath.Join(dir, "c.md"), "x\n")

	t.Run("only on commands", func(t *testing.T) {
		got := runLinter(t, dir, config.Linter{Name: "g", Commands: []config.Command{
			echoCommand("text", "x:1:${target}", "text"),
			echoCommand("go", "x:1:${target}", "go"),
		}})
		assert.ElementsMatch(t, []string{"a.txt", "b.go"}, got)
	})
	t.Run("replaces the linter's own", func(t *testing.T) {
		got := runLinter(t, dir, config.Linter{Name: "g", Files: []string{"text"}, Commands: []config.Command{
			echoCommand("inherits", "x:1:${target}"),
			echoCommand("go", "x:1:${target}", "go"),
		}})
		assert.ElementsMatch(t, []string{"a.txt", "b.go"}, got)
	})
	t.Run("no matching file", func(t *testing.T) {
		assert.Empty(t, runLinter(t, dir, config.Linter{Name: "g", Commands: []config.Command{
			echoCommand("ruby", "x:1:${target}", "ruby"),
		}}))
	})
}

func TestRun_LinterRuntimeIsOnPath(t *testing.T) {
	dir, cacheDir := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(dir, "a.txt"), "x\n")
	root, err := download.Root(cacheDir)
	require.NoError(t, err)
	shim := download.ShimPath(root, "runtimes", "java", "13", "fakejava")
	require.NoError(t, os.MkdirAll(download.InstallDir(root, "runtimes", "java", "13"), 0o750))
	require.NoError(t, download.WriteShim(shim, "/bin/echo"))

	cmd := echoCommand("lint", "")
	cmd.Run = "fakejava x:1:${target}"
	linter := config.Linter{Name: "ktlint", Files: []string{"ALL"}, Runtime: "java", Commands: []config.Command{cmd}}
	cfg := config.Config{
		Runtimes: config.CategoryConfig[config.Runtime]{Definitions: map[string]config.Runtime{
			"java": {Type: "java", KnownGoodVersion: "13", Shims: config.ShimList{"fakejava"}},
		}},
		Lint: config.LintConfig{CategoryConfig: config.CategoryConfig[config.Linter]{
			Definitions: map[string]config.Linter{"ktlint": linter},
		}},
	}
	events, err := Run(t.Context(), Env{Cfg: cfg, RepoRoot: dir, CacheDir: cacheDir, Concurrency: 1}, nil, notFormatter)
	require.NoError(t, err)
	var got []string
	for ev := range events {
		require.NoError(t, ev.Err)
		for _, f := range ev.Findings {
			got = append(got, f.Message)
		}
	}
	assert.Equal(t, []string{"a.txt"}, got)
}

func TestRun_LinterEnvironment(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "a.txt"), "x\n")
	t.Setenv("MY_TOKEN", "hunter2")
	t.Setenv("UNSET_TOKEN", "")

	got := runLinter(t, dir, config.Linter{
		Name: "g", Files: []string{"ALL"}, SourceRoot: "/plugins",
		Environment: []config.EnvironmentEntry{
			{Name: "FOO", Value: "bar"},
			{Name: "TOKEN", Value: "${env.MY_TOKEN}", Optional: true},
			{Name: "UNSET", Value: "${env.UNSET_TOKEN}", Optional: true},
			{Name: "PATH", List: []string{"${plugin}/bin", "", "relative"}},
		},
		Commands: []config.Command{echoCommand("lint", `"x:1:$FOO $TOKEN [$UNSET] $PATH"`)},
	})
	assert.Equal(t, []string{"bar hunter2 [] /plugins/bin:" + os.Getenv("PATH")}, got)
}

func TestRun_LinterEnvironment_ListCreatesCachedir(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "a.txt"), "x\n")

	got := runLinter(t, dir, config.Linter{
		Name: "g", Files: []string{"ALL"},
		Environment: []config.EnvironmentEntry{{Name: "CACHE", List: []string{"${cachedir}"}}},
		Commands:    []config.Command{echoCommand("lint", `"x:1:$(test -d "$CACHE" && echo there)"`)},
	})
	assert.Equal(t, []string{"there"}, got)
}

// The files a linter reports as checked are all of its files, not those of its last directory.
func TestRun_RunFromParent_ReportsEveryFile(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o750))
	want := []string{"a.txt", filepath.Join("sub", "b.txt"), filepath.Join("sub", "c.txt")}
	for _, f := range want {
		mustWrite(t, filepath.Join(dir, f), "x\n")
	}
	cfg := config.Config{Lint: config.LintConfig{CategoryConfig: config.CategoryConfig[config.Linter]{
		Enabled: []string{"g"},
		Definitions: map[string]config.Linter{"g": {Name: "g", Files: []string{"ALL"}, Commands: []config.Command{
			{Name: "lint", Run: "true ${target}", Output: "pass_fail", Batch: true, RunFrom: "${parent}"},
		}}},
	}}}
	events, err := Run(t.Context(), Env{Cfg: cfg, RepoRoot: dir, CacheDir: t.TempDir(), Concurrency: 1}, nil, notFormatter)
	require.NoError(t, err)
	var got []string
	for ev := range events {
		require.NoError(t, ev.Err)
		if ev.Phase == Done {
			got = ev.Files
		}
	}
	assert.ElementsMatch(t, want, got)
}
