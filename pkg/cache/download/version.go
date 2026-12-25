package download

import "strings"

// ResolveVersion is the version to actually fetch for id: the pin from its own trunk.yaml
// enabled: entry (`id@version`, matching pkg/trunk/config's own enabledIDs/checkEnabled parsing
// of that syntax) if present, else fallback (the definition's KnownGoodVersion). The pin is
// returned as written, so a package manager resolves a range itself; see LowerBound.
func ResolveVersion(enabled []string, id, fallback string) string {
	for _, e := range enabled {
		entryID, version, hasVersion := strings.Cut(e, "@")
		if entryID == id && hasVersion {
			return version
		}
	}
	return fallback
}

// LowerBound turns a range (">=1.94.0", "^2.1.0, <3") into its inclusive lower bound, the one
// matching version known without asking a registry. Anything else is returned as is. It is for
// whatever needs one version number, above all a download URL.
func LowerBound(version string) string {
	for _, op := range []string{">=", "^", "~", "="} {
		if rest, ok := strings.CutPrefix(version, op); ok {
			rest, _, _ = strings.Cut(strings.TrimSpace(rest), ",")
			rest, _, _ = strings.Cut(rest, " ")
			return rest
		}
	}
	return version
}
