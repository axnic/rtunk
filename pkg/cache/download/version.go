package download

import "strings"

// ResolveVersion is the version to actually fetch for id: the pin from its own trunk.yaml
// enabled: entry (`id@version`, matching pkg/trunk/config's own enabledIDs/checkEnabled parsing
// of that syntax) if present, else fallback (the definition's KnownGoodVersion).
func ResolveVersion(enabled []string, id, fallback string) string {
	id, _, _ = strings.Cut(id, "+") // a tool with its own packages (config's applyOptions)
	for _, e := range enabled {
		entryID, version, hasVersion := strings.Cut(e, "@")
		if entryID == id && hasVersion {
			return lowerBound(version)
		}
	}
	return fallback
}

// lowerBound turns a range (">=1.94.0", "^2.1.0, <3") into its inclusive lower bound, the one
// matching version known without asking a registry. Anything else is returned as is.
func lowerBound(version string) string {
	for _, op := range []string{">=", "^", "~", "="} {
		if rest, ok := strings.CutPrefix(version, op); ok {
			rest, _, _ = strings.Cut(strings.TrimSpace(rest), ",")
			rest, _, _ = strings.Cut(rest, " ")
			return rest
		}
	}
	return version
}
