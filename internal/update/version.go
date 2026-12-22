package update

import (
	"regexp"
	"slices"
	"strconv"
)

// version is major, minor, patch, and the dev build number (0 for a stable release).
type version [4]int

var reReleaseTag = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-dev\.(\d+)-g[0-9a-f]+)?$`)

// parseVersion accepts only the tags that the release workflow accepts, with or
// without the leading v.
func parseVersion(s string) (version, bool) {
	match := reReleaseTag.FindStringSubmatch(s)
	if match == nil {
		return version{}, false
	}
	var v version
	for i, part := range match[1:] {
		if part == "" {
			continue
		}
		n, err := strconv.Atoi(part)
		if err != nil {
			return version{}, false
		}
		v[i] = n
	}
	return v, true
}

// less orders a dev build after the stable release it is based on. Semver orders
// it before.
func less(a, b version) bool {
	return slices.Compare(a[:], b[:]) < 0
}
