package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/axnic/rtunk/pkg/trunk/config"
)

// A range picks the command variant of its lower bound, except where a package manager may install
// a later major version than that: such a range is left alone.
func TestGatingToolVersion_Range(t *testing.T) {
	for _, c := range []struct{ version, download, pkg string }{
		{"8.1.0", "8.1.0", "8.1.0"},
		{"^8.1.0", "8.1.0", "8.1.0"},
		{"~8.1.0", "8.1.0", "8.1.0"},
		{"~=8.1", "8.1", "8.1"},
		{"==8.1.0", "8.1.0", "8.1.0"},
		{">=8.1.0", "8.1.0", ">=8.1.0"},
		{"^8.1.0 || ^9", "8.1.0", "^8.1.0 || ^9"},
	} {
		for recipe, want := range map[string]string{"recipe": c.download, "": c.pkg} {
			cfg := config.Config{
				Lint:  config.LintConfig{CategoryConfig: config.CategoryConfig[config.Linter]{Enabled: []string{"t@" + c.version}}},
				Tools: map[string]config.Tool{"t": {Download: recipe}},
			}
			assert.Equal(t, want, gatingToolVersion(cfg, config.Linter{Tools: []string{"t"}}), "%s, download %q", c.version, recipe)
		}
	}
}

func TestSelectApplicableCommands_PackageRange(t *testing.T) {
	linter := config.Linter{Tools: []string{"eslint"}, Commands: []config.Command{
		{Name: "lint", Run: "flat", Version: ">=9.0.0"},
		{Name: "lint", Run: "legacy", Version: "<=8.57.0"},
	}}
	for version, want := range map[string]string{"^8.0.0": "legacy", "==8.57.0": "legacy", "^9.1.0": "flat", ">=8.0.0": "flat"} {
		cfg := config.Config{
			Lint:  config.LintConfig{CategoryConfig: config.CategoryConfig[config.Linter]{Enabled: []string{"eslint@" + version}}},
			Tools: map[string]config.Tool{"eslint": {Runtime: "node", Package: "eslint"}},
		}
		got := selectApplicableCommands(cfg, linter)
		if assert.Len(t, got, 1, version) {
			assert.Equal(t, want, got[0].Run, version)
		}
	}
}
