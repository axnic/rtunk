package engine

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
