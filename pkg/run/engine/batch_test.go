package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/axnic/rtunk/pkg/trunk/config"
)

func TestRun_BatchCommandIsSplit(t *testing.T) {
	repoRoot := t.TempDir()
	for i := range maxBatchFiles + 1 {
		require.NoError(t, os.WriteFile(filepath.Join(repoRoot, fmt.Sprintf("%d.nt", i)), []byte("x\n"), 0o600))
	}
	cfg := config.Config{Lint: config.LintConfig{
		Files: map[string]config.FileType{"nt": {Name: "nt", Extensions: []string{"nt"}}},
		CategoryConfig: config.CategoryConfig[config.Linter]{Definitions: map[string]config.Linter{
			"l": {Name: "l", Files: []string{"nt"}, Commands: []config.Command{{
				Name: "lint", Run: "true ${target}", Output: "pass_fail", Batch: true, SuccessCodes: []int{0},
			}}},
		}},
	}}

	events, err := Run(context.Background(), Env{Cfg: cfg, RepoRoot: repoRoot, CacheDir: t.TempDir(), Concurrency: 1}, nil, notFormatter)
	require.NoError(t, err)

	running := 0
	for ev := range events {
		if ev.Phase == Running {
			running++
		}
	}
	assert.Equal(t, 2, running)
}
