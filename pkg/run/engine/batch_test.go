package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/axnic/rtunk/pkg/trunk/config"
)

// invocations runs one batch command of linter name over n files and returns how many processes it
// was split into. It fails the test if any of them fails.
func invocations(t *testing.T, name, run string, n int, fileName string) int {
	t.Helper()
	repoRoot := t.TempDir()
	for i := range n {
		require.NoError(t, os.WriteFile(filepath.Join(repoRoot, fmt.Sprintf(fileName, i)), []byte("x\n"), 0o600))
	}
	cfg := config.Config{Lint: config.LintConfig{
		Files: map[string]config.FileType{"nt": {Name: "nt", Extensions: []string{"nt"}}},
		CategoryConfig: config.CategoryConfig[config.Linter]{Definitions: map[string]config.Linter{
			name: {Name: name, Files: []string{"nt"}, Commands: []config.Command{{
				Name: "lint", Run: run, Output: "pass_fail", Batch: true, SuccessCodes: []int{0}, ErrorCodes: []int{126, 127},
			}}},
		}},
	}}

	events, err := Run(context.Background(), Env{Cfg: cfg, RepoRoot: repoRoot, CacheDir: t.TempDir(), Concurrency: 1}, nil, notFormatter)
	require.NoError(t, err)

	running := 0
	for ev := range events {
		require.NotEqual(t, Failed, ev.Phase, "%v", ev.Err)
		if ev.Phase == Running {
			running++
		}
	}
	return running
}

// A cross-file linter (pylint's duplicate-code) only finds what it is handed in one process.
func TestRun_BatchCommandGetsEveryFileAtOnce(t *testing.T) {
	assert.Equal(t, 1, invocations(t, "pylint", "true ${target}", 401, "%d.nt"))
}

func TestRun_TrufflehogBatchIsSplit(t *testing.T) {
	assert.Equal(t, 2, invocations(t, "trufflehog", "true ${target}", trufflehogMaxFiles+1, "%d.nt"))
}

// 700 names of 200 bytes pass Linux's 128 KiB cap on the one string handed to `sh -c`.
func TestRun_BatchCommandOverTheOSLimitIsSplit(t *testing.T) {
	long := strings.Repeat("a", 196) + "%04d.nt"
	assert.Equal(t, 2, invocations(t, "l", "true ${target}", 700, long))
	// Naming ${target} twice halves what fits.
	assert.Equal(t, 3, invocations(t, "l", "true ${target} ${target}", 700, long))
}
