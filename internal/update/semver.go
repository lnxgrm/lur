package update

import (
	"fmt"
	"strconv"
	"strings"
)

// SemVer represents a parsed semantic version (major.minor.patch with optional prerelease).
type SemVer struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease string
}

// ParseSemVer parses "v0.2.0", "0.2.0", or "0.2.0-rc1+meta".
func ParseSemVer(raw string) (SemVer, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return SemVer{}, fmt.Errorf("invalid semantic version %q", raw)
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil || maj < 0 {
		return SemVer{}, fmt.Errorf("invalid major version in %q", raw)
	}
	min, err := strconv.Atoi(parts[1])
	if err != nil || min < 0 {
		return SemVer{}, fmt.Errorf("invalid minor version in %q", raw)
	}
	pat, err := strconv.Atoi(parts[2])
	if err != nil || pat < 0 {
		return SemVer{}, fmt.Errorf("invalid patch version in %q", raw)
	}
	return SemVer{
		Major:      maj,
		Minor:      min,
		Patch:      pat,
		Prerelease: pre,
	}, nil
}

// CompareSemVer returns -1 if a < b, 0 if a == b, +1 if a > b.
func CompareSemVer(a, b string) (int, error) {
	va, err := ParseSemVer(a)
	if err != nil {
		return 0, err
	}
	vb, err := ParseSemVer(b)
	if err != nil {
		return 0, err
	}
	switch {
	case va.Major != vb.Major:
		return cmpInt(va.Major, vb.Major), nil
	case va.Minor != vb.Minor:
		return cmpInt(va.Minor, vb.Minor), nil
	case va.Patch != vb.Patch:
		return cmpInt(va.Patch, vb.Patch), nil
	}
	// Stable release > prerelease of same core version
	switch {
	case va.Prerelease == "" && vb.Prerelease != "":
		return 1, nil
	case va.Prerelease != "" && vb.Prerelease == "":
		return -1, nil
	case va.Prerelease != vb.Prerelease:
		return strings.Compare(va.Prerelease, vb.Prerelease), nil
	default:
		return 0, nil
	}
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	return 1
}

// IsNewer returns true if latest is strictly newer than current (or if current is "dev"/empty).
func IsNewer(current, latest string) (bool, error) {
	cur := strings.TrimSpace(current)
	if cur == "" || strings.EqualFold(cur, "dev") {
		if _, err := ParseSemVer(latest); err != nil {
			return false, err
		}
		return true, nil
	}
	cmp, err := CompareSemVer(latest, cur)
	if err != nil {
		return false, err
	}
	return cmp > 0, nil
}
