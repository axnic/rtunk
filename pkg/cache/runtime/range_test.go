package runtime_test

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/axnic/rtunk/pkg/cache/runtime"
)

// installedSpec installs pkg@version through runtimeType's installer, with a stub package manager,
// and returns the last argument it was given.
func installedSpec(t *testing.T, runtimeType, manager, version string) string {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("the stub is a POSIX shell script")
	}
	runtimeDir := t.TempDir()
	last := filepath.Join(t.TempDir(), "last")
	require.NoError(t, os.MkdirAll(filepath.Join(runtimeDir, "bin"), 0o755))
	script := "#!/bin/sh\nfor a; do :; done\nprintf %s \"$a\" > " + last + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(runtimeDir, "bin", manager), []byte(script), 0o755))

	rt, ok := runtime.Lookup(runtimeType)
	require.True(t, ok)
	require.NoError(t, rt.Install(runtimeDir, filepath.Join(t.TempDir(), "install"), "pkg", version, nil))
	got, err := os.ReadFile(last)
	require.NoError(t, err)
	return string(got)
}

func TestInstallPackage_Python_Range(t *testing.T) {
	for version, want := range map[string]string{
		"1.2.3":    "pkg==1.2.3",
		">=1.2":    "pkg>=1.2",
		">=1.2,<2": "pkg>=1.2,<2",
		"<2":       "pkg<2",
		"=1.2.3":   "pkg===1.2.3",
		"==1.2.3":  "pkg==1.2.3",
		"==1.*":    "pkg==1.*",
		"~=1.2":    "pkg~=1.2",
	} {
		assert.Equal(t, want, installedSpec(t, "python", "pip", version), version)
	}
}

func TestInstallPackage_Go_Range(t *testing.T) {
	for version, want := range map[string]string{
		"1.2.3":    "pkg@v1.2.3",
		">=1.2.3":  "pkg@>=v1.2.3",
		">= 1.2.3": "pkg@>=v1.2.3",
		"<2":       "pkg@<v2",
		"latest":   "pkg@latest",
	} {
		assert.Equal(t, want, installedSpec(t, "go", "go", version), version)
	}
}
