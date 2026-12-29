package helm

import (
	"fmt"
	"slices"
	"strings"

	"golang.org/x/mod/semver"
)

// SupportedVersions lists the KServe chart versions this operator build can install.
// It is the single source for the CRD spec.version enum (see hack/gen-version-enum.go)
// and holds exactly one minor in v1.
var SupportedVersions = []string{"v0.21.0"}

// SortedVersions returns a copy of versions ordered by semantic version, ascending.
func SortedVersions(versions []string) []string {
	out := slices.Clone(versions)
	slices.SortFunc(out, semver.Compare)
	return out
}

// Ordinal returns the position of version in the semver-sorted versions, or -1.
func Ordinal(versions []string, version string) int {
	return slices.Index(SortedVersions(versions), version)
}

// OrdinalMapCEL renders a CEL map literal mapping each version to its semver ordinal,
// for example {'v0.21.0': 0, 'v0.21.1': 1}. Ordinals avoid lexical string comparison.
func OrdinalMapCEL(versions []string) string {
	sorted := SortedVersions(versions)
	parts := make([]string, len(sorted))
	for i, v := range sorted {
		parts[i] = fmt.Sprintf("'%s': %d", v, i)
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// DowngradeRuleCEL returns the CEL transition rule rejecting a spec.version downgrade.
func DowngradeRuleCEL(versions []string) string {
	m := OrdinalMapCEL(versions)
	return fmt.Sprintf("%s[self] >= %s[oldSelf]", m, m)
}
