package update

import "testing"

func TestVersionOrder(t *testing.T) {
	ordered := []string{
		"0.9.0",
		"0.9.0-dev.1-gabc1234",
		"0.9.0-dev.2-gabc1234",
		"0.9.0-dev.10-gabc1234",
		"0.9.1",
		"0.10.0",
		"0.10.0-dev.1-gabc1234",
		"1.0.0",
	}
	for i := range ordered {
		for j := range ordered {
			a, okA := parseVersion(ordered[i])
			b, okB := parseVersion("v" + ordered[j])
			if !okA || !okB {
				t.Fatalf("parseVersion refused %q or v%q", ordered[i], ordered[j])
			}
			if got := less(a, b); got != (i < j) {
				t.Errorf("less(%s, v%s) = %v, want %v", ordered[i], ordered[j], got, i < j)
			}
			if got := a == b; got != (i == j) {
				t.Errorf("%s == v%s is %v, want %v", ordered[i], ordered[j], got, i == j)
			}
		}
	}
}

func TestVersionRejectsOtherBuilds(t *testing.T) {
	for _, s := range []string{
		"", "dev", "abc1234", "0.9", "v0.9.0-rc.1", "v0.9.0/../x", "v0.9.0\n",
		"v0.9.0-18-gabc1234", "v0.9.0-18-gabc1234-dirty", "v0.9.0-dev.1-gabc1234-dirty",
		"v99999999999999999999.0.0",
	} {
		if v, ok := parseVersion(s); ok {
			t.Errorf("parseVersion(%q) = %v, want refused", s, v)
		}
	}
}
