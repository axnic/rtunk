package download_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/axnic/rtunk/pkg/cache/download"
)

func TestResolveVersion_Pinned(t *testing.T) {
	got := download.ResolveVersion([]string{"node@22.16.0", "python@3.14.4"}, "node", "22.18.0")
	assert.Equal(t, "22.16.0", got)
}

func TestResolveVersion_FallsBackToKnownGoodVersion(t *testing.T) {
	got := download.ResolveVersion([]string{"node@22.16.0"}, "python", "3.14.4")
	assert.Equal(t, "3.14.4", got, "python isn't in the enabled list, so KnownGoodVersion wins")
}

func TestResolveVersion_EnabledWithoutPin(t *testing.T) {
	got := download.ResolveVersion([]string{"git-diff-check"}, "git-diff-check", "1.0.0")
	assert.Equal(t, "1.0.0", got, "enabled but with no @version falls back the same as not-enabled")
}

func TestResolveVersion_RangeResolvesToItsLowerBound(t *testing.T) {
	for pin, want := range map[string]string{
		">=1.94.0":      "1.94.0",
		">= 1.94.0, <2": "1.94.0",
		">=1.94.0 <2":   "1.94.0",
		"^1.94.0":       "1.94.0",
		"~1.94.0":       "1.94.0",
		"=1.94.0":       "1.94.0",
		"1.94.0":        "1.94.0",
	} {
		assert.Equal(t, want, download.ResolveVersion([]string{"rust@" + pin}, "rust", "1.0.0"), pin)
	}
}

func TestResolveVersion_ToolWithPackagesUsesTheLinterPin(t *testing.T) {
	assert.Equal(t, "8.57.0", download.ResolveVersion([]string{"eslint@8.57.0"}, "eslint+0a1b2c3d", "8.10.0"))
}
