package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/axnic/rtunk/pkg/trunk/config"
)

// A downloaded tool pinned to a range is its lower bound, which is what picks the command variant.
// A package's version is the package manager's choice, so its range is left alone.
func TestGatingToolVersion_Range(t *testing.T) {
	for download, want := range map[string]string{"recipe": "1.2.0", "": "^1.2.0"} {
		cfg := config.Config{
			Lint:  config.LintConfig{CategoryConfig: config.CategoryConfig[config.Linter]{Enabled: []string{"t@^1.2.0"}}},
			Tools: map[string]config.Tool{"t": {Download: download}},
		}
		assert.Equal(t, want, gatingToolVersion(cfg, config.Linter{Tools: []string{"t"}}))
	}
}
