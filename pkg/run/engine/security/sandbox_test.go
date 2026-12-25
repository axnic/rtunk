package security

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/axnic/rtunk/pkg/trunk/output"
)

func TestStageSandbox_CopyTargetsOnlyStagesGivenFiles(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "target.txt"), []byte("t"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sibling.txt"), []byte("s"), 0o644))

	sandboxDir, cleanup, err := StageSandbox("copy_targets", dir, []string{"target.txt"}, "")
	require.NoError(t, err)
	defer cleanup()

	data, err := os.ReadFile(filepath.Join(sandboxDir, "target.txt"))
	require.NoError(t, err)
	assert.Equal(t, "t", string(data))

	_, err = os.Stat(filepath.Join(sandboxDir, "sibling.txt"))
	assert.True(t, os.IsNotExist(err), "sibling.txt was not a target and must not be staged")
}

func TestStageSandbox_ExpandedCopiesWholeDirectoryNonRecursive(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.go"), []byte("a"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b.go"), []byte("b"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sub", "c.go"), []byte("c"), 0o644))

	sandboxDir, cleanup, err := StageSandbox("expanded", dir, []string{"a.go"}, "")
	require.NoError(t, err)
	defer cleanup()

	for _, name := range []string{"a.go", "b.go"} {
		_, err := os.Stat(filepath.Join(sandboxDir, name))
		assert.NoError(t, err, "%s must be staged (expanded copies the whole directory)", name)
	}
	_, err = os.Stat(filepath.Join(sandboxDir, "sub", "c.go"))
	assert.True(t, os.IsNotExist(err), "expanded must not recurse into subdirectories")
}

func TestStageSandbox_ExpandedAlsoStagesNestedTarget(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "unrelated.txt"), []byte("u"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sub", "a.go"), []byte("a"), 0o644))

	// dir's own top-level entries don't include "sub/a.go" -- a RunFrom that resolved to an
	// ancestor of the actual target (e.g. "${parent}"/"${root_or_parent_with*}") would otherwise
	// silently drop the one file the invocation is meant to check.
	sandboxDir, cleanup, err := StageSandbox("expanded", dir, []string{"sub/a.go"}, "")
	require.NoError(t, err)
	defer cleanup()

	data, err := os.ReadFile(filepath.Join(sandboxDir, "sub", "a.go"))
	require.NoError(t, err, "the nested target must be staged even though it's not one of dir's own top-level entries")
	assert.Equal(t, "a", string(data))

	_, err = os.Stat(filepath.Join(sandboxDir, "unrelated.txt"))
	assert.NoError(t, err, "unrelated.txt is a real top-level entry and must still be staged")
}

func TestStageSandbox_CleanupRemovesTempDir(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "target.txt"), []byte("t"), 0o644))

	sandboxDir, cleanup, err := StageSandbox("copy_targets", dir, []string{"target.txt"}, "")
	require.NoError(t, err)
	cleanup()

	_, err = os.Stat(sandboxDir)
	assert.True(t, os.IsNotExist(err), "cleanup must remove the sandbox directory")
}

func TestRemapFindings_NoOpWhenBaseIsRepoRoot(t *testing.T) {
	findings := []output.Finding{{File: "foo.txt"}}
	RemapFindings(findings, "/repo", "/repo")
	assert.Equal(t, "foo.txt", findings[0].File)
}

func TestRemapFindings_RebasesRelativeToRepoRoot(t *testing.T) {
	repoRoot := t.TempDir()
	base := filepath.Join(repoRoot, "sub", "dir")
	findings := []output.Finding{{File: "foo.txt"}}
	RemapFindings(findings, base, repoRoot)
	assert.Equal(t, filepath.Join("sub", "dir", "foo.txt"), findings[0].File)
}

func TestCopySandboxFile_RefusesPathOutsideSandbox(t *testing.T) {
	sandboxDir := t.TempDir()
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "target.txt")
	require.NoError(t, os.WriteFile(src, []byte("x"), 0o644))

	// A dst outside sandboxDir must be refused, even called directly with a malicious-looking
	// destination -- proving the guard holds independently of how StageSandbox itself computes dst.
	escapedDst := filepath.Join(sandboxDir, "..", "..", "etc", "evil.txt")
	err := copySandboxFile(sandboxDir, src, escapedDst)
	require.Error(t, err)

	_, statErr := os.Stat(escapedDst)
	assert.True(t, os.IsNotExist(statErr), "the escaped file must never actually be written")
}

func TestStageSandbox_ExpandedHandlesManyFilesWithoutPathologicalBehavior(t *testing.T) {
	dir := t.TempDir()
	const n = 500
	for i := range n {
		require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%03d.txt", i)), []byte("x"), 0o644))
	}

	sandboxDir, cleanup, err := StageSandbox("expanded", dir, []string{"f000.txt"}, "")
	require.NoError(t, err)
	defer cleanup()

	entries, err := os.ReadDir(sandboxDir)
	require.NoError(t, err)
	assert.Len(t, entries, n, "every file must be staged, none silently dropped")
}

func TestCopySandboxFile_SymlinkedTargetCopiesContentNotLinkItself(t *testing.T) {
	dir := t.TempDir()
	realFile := filepath.Join(dir, "real.txt")
	require.NoError(t, os.WriteFile(realFile, []byte("real content"), 0o644))
	linkDir := t.TempDir()
	link := filepath.Join(linkDir, "link.txt")
	require.NoError(t, os.Symlink(realFile, link))

	sandboxDir := t.TempDir()
	dst := filepath.Join(sandboxDir, "link.txt")
	require.NoError(t, copySandboxFile(sandboxDir, link, dst))

	data, err := os.ReadFile(dst)
	require.NoError(t, err)
	assert.Equal(t, "real content", string(data), "os.Open follows the symlink -- the staged copy must be a real, independent file, not another link")

	info, err := os.Lstat(dst)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0), info.Mode()&os.ModeSymlink, "the staged copy itself must not be a symlink")
}

func TestRemapFindings_AbsolutePathAtRepoRoot(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(filepath.Dir(root), "elsewhere.toml")
	findings := []output.Finding{{File: filepath.Join(root, "sub", "a.toml")}, {File: "b.toml"}, {File: outside}}
	RemapFindings(findings, root, root)
	assert.Equal(t, filepath.Join("sub", "a.toml"), findings[0].File)
	assert.Equal(t, "b.toml", findings[1].File)
	assert.Equal(t, outside, findings[2].File)
}
