package download

import (
	"regexp"
	"strings"
)

// ResolveVersion is the version to actually fetch for id: the pin from its own trunk.yaml
// enabled: entry (`id@version`, matching pkg/trunk/config's own enabledIDs/checkEnabled parsing
// of that syntax) if present, else fallback (the definition's KnownGoodVersion). The pin is
// returned as written, so a package manager resolves a range itself; see LowerBound.
func ResolveVersion(enabled []string, id, fallback string) string {
	id, _, _ = strings.Cut(id, "+") // a tool with its own packages (config's applyOptions)
	for _, e := range enabled {
		entryID, version, hasVersion := strings.Cut(e, "@")
		if entryID == id && hasVersion {
			return version
		}
	}
	return fallback
}

// rangeRE is a range that names its lowest version first: the operator, that version, then nothing
// or the rest of a compound range ("<3", "|| ^3").
var rangeRE = regexp.MustCompile(`^(?:===|==|>=|~=|~>|\^|~|=)\s*(v?\d[\w.+-]*)(?:$|[\s,|])`)

// LowerBound turns a range (">=1.94.0", "~>1.2", ">=1.2||^3") into its inclusive lower bound, the
// one matching version known without asking a registry. Anything else, wildcards included, is
// returned as is. It is for whatever needs one version number, above all a download URL.
func LowerBound(version string) string {
	m := rangeRE.FindStringSubmatch(version)
	if m == nil || strings.HasSuffix(m[1], ".x") || strings.Contains(m[1], ".x.") {
		return version
	}
	return m[1]
}
