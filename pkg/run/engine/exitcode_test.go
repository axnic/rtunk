package engine

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/axnic/rtunk/pkg/trunk/config"
)

// runShell runs cmd as the only command of a linter "l" over files (repo-relative name ->
// content) and returns the linter's terminal event.
func runShell(t *testing.T, cmd config.Command, files map[string]string) Event {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("invoked via sh -c")
	}
	repoRoot := t.TempDir()
	for name, content := range files {
		p := filepath.Join(repoRoot, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	}
	cmd.Name = "lint"
	cfg := config.Config{Lint: config.LintConfig{
		Files: map[string]config.FileType{},
		CategoryConfig: config.CategoryConfig[config.Linter]{Definitions: map[string]config.Linter{
			"l": {Name: "l", Files: []string{"ALL"}, Commands: []config.Command{cmd}},
		}},
	}}
	events, err := Run(context.Background(), Env{Cfg: cfg, RepoRoot: repoRoot, CacheDir: t.TempDir(), Concurrency: 1}, nil, notFormatter)
	require.NoError(t, err)
	var last Event
	for ev := range events {
		if ev.Phase == Done || ev.Phase == Failed || ev.Phase == Skipped {
			last = ev
		}
	}
	return last
}

// TestRun_ExitCodeOutsideDeclaredCodesIsFailed: a linter that crashed or was never found must not
// pass as a clean run. Expected phases were measured on trunk 1.25.0.
func TestRun_ExitCodeOutsideDeclaredCodesIsFailed(t *testing.T) {
	const crash = "echo boom >&2; exit 3"
	for name, tc := range map[string]struct {
		cmd  config.Command
		want Phase
	}{
		"regex crash":              {config.Command{Run: crash, Output: "regex", SuccessCodes: []int{0}}, Failed},
		"sarif crash":              {config.Command{Run: crash, Output: "sarif", SuccessCodes: []int{0, 1}}, Failed},
		"pass_fail crash":          {config.Command{Run: crash, Output: "pass_fail", SuccessCodes: []int{0, 1}}, Failed},
		"missing binary":           {config.Command{Run: "nosuchtool ${target}", Output: "regex", ErrorCodes: []int{2}}, Failed},
		"missing binary, no codes": {config.Command{Run: "nosuchtool ${target}", Output: "pass_fail"}, Failed},
		"declared success code":    {config.Command{Run: "exit 5", Output: "sarif", SuccessCodes: []int{0, 5}}, Done},
		"not a declared error":     {config.Command{Run: crash, Output: "regex", ErrorCodes: []int{2}}, Done},
	} {
		t.Run(name, func(t *testing.T) {
			tc.cmd.ParseRegex = `(?P<path>[^:\n]+):(?P<line>\d+):(?P<message>.*)`
			got := runShell(t, tc.cmd, map[string]string{"a.txt": "x\n"})
			assert.Equal(t, tc.want, got.Phase)
			if tc.want == Failed {
				assert.Error(t, got.Err)
			}
		})
	}
}

// TestRun_QuotedTarget: buildifier's plugin writes "${target}" in quotes; each file must still
// arrive as its own argument, under its real name.
func TestRun_QuotedTarget(t *testing.T) {
	files := map[string]string{"a.txt": "BAD\n", "b c.txt": "BAD\n", "d'e.txt": "BAD\n"}
	for name, cmd := range map[string]config.Command{
		"batch":         {Run: `grep -Hn BAD "${target}"`, Batch: true},
		"single":        {Run: `grep -Hn BAD "${target}"`},
		"unquoted":      {Run: `grep -Hn BAD ${target}`, Batch: true},
		"nested quotes": {Run: `sh -c 'grep -Hn BAD "$@"' x "${target}"`, Batch: true},
	} {
		t.Run(name, func(t *testing.T) {
			cmd.Output, cmd.SuccessCodes = "regex", []int{0, 1}
			cmd.ParseRegex = `(?P<path>[^:\n]+):(?P<line>\d+):(?P<message>.*)`
			got := runShell(t, cmd, files)
			require.Equal(t, Done, got.Phase, "%v", got.Err)
			var seen []string
			for _, f := range got.Findings {
				seen = append(seen, f.File)
			}
			assert.ElementsMatch(t, []string{"a.txt", "b c.txt", "d'e.txt"}, seen)
		})
	}
}

func TestUnquoteTarget(t *testing.T) {
	assert.Equal(t, `x ${target} -o "${tmpfile}"`, unquoteTarget(`x "${target}" -o "${tmpfile}"`))
	assert.Equal(t, `sh -c 'x "${target}"'`, unquoteTarget(`sh -c 'x "${target}"'`), "inside single quotes the double quotes belong to the inner shell")
}

// TestRun_StdinCommand: with stdin: true each file is one invocation that reads the file on stdin,
// even when Run has no ${target} or asks for batching.
func TestRun_StdinCommand(t *testing.T) {
	for name, cmd := range map[string]config.Command{
		"no target": {Run: `echo "x:1:$(cat)"`},
		"target":    {Run: `cat ${target} >/dev/null; echo "x:1:$(cat)"`},
		"batch":     {Run: `echo "x:1:$(cat)"`, Batch: true},
	} {
		t.Run(name, func(t *testing.T) {
			cmd.Stdin, cmd.Output, cmd.SuccessCodes = true, "regex", []int{0}
			cmd.ParseRegex = `(?P<path>[^:\n]+):(?P<line>\d+):(?P<message>.*)`
			got := runShell(t, cmd, map[string]string{"a.txt": "one\n", "sub/b.txt": "two\n"})
			require.Equal(t, Done, got.Phase, "%v", got.Err)
			var seen []string
			for _, f := range got.Findings {
				seen = append(seen, f.Message)
			}
			assert.ElementsMatch(t, []string{"one", "two"}, seen)
		})
	}
}
