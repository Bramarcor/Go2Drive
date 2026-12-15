package update

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// semver is the subset of Semantic Versioning 2.0.0 needed to compare release
// versions. Build metadata is ignored for precedence, as the spec requires.
type semver struct {
	major      int
	minor      int
	patch      int
	prerelease []string
}

func parseSemver(v string) (semver, error) {
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return semver{}, errors.New("empty version")
	}
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}

	pre := ""
	hasPre := false
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		hasPre = true
		s = s[:i]
	}
	if hasPre && pre == "" {
		return semver{}, fmt.Errorf("invalid semver %q: empty prerelease", v)
	}

	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return semver{}, fmt.Errorf("invalid semver %q: expected major.minor.patch", v)
	}
	nums := [3]int{}
	for i, p := range parts {
		if p == "" || (len(p) > 1 && p[0] == '0') {
			return semver{}, fmt.Errorf("invalid semver %q: bad numeric identifier %q", v, p)
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return semver{}, fmt.Errorf("invalid semver %q: bad numeric identifier %q", v, p)
		}
		nums[i] = n
	}

	var identifiers []string
	if hasPre {
		identifiers = strings.Split(pre, ".")
		for _, id := range identifiers {
			if id == "" {
				return semver{}, fmt.Errorf("invalid semver %q: empty prerelease identifier", v)
			}
			allDigits := true
			for _, r := range id {
				if (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && r != '-' {
					return semver{}, fmt.Errorf("invalid semver %q: bad prerelease identifier %q", v, id)
				}
				if r < '0' || r > '9' {
					allDigits = false
				}
			}
			if allDigits && len(id) > 1 && id[0] == '0' {
				return semver{}, fmt.Errorf("invalid semver %q: leading zero in prerelease %q", v, id)
			}
		}
	}

	return semver{
		major:      nums[0],
		minor:      nums[1],
		patch:      nums[2],
		prerelease: identifiers,
	}, nil
}

func compareSemver(a, b semver) int {
	if c := compareInt(a.major, b.major); c != 0 {
		return c
	}
	if c := compareInt(a.minor, b.minor); c != 0 {
		return c
	}
	if c := compareInt(a.patch, b.patch); c != 0 {
		return c
	}

	if len(a.prerelease) == 0 && len(b.prerelease) == 0 {
		return 0
	}
	// A pre-release version has lower precedence than the normal version.
	if len(a.prerelease) == 0 {
		return 1
	}
	if len(b.prerelease) == 0 {
		return -1
	}

	for i := 0; i < len(a.prerelease) && i < len(b.prerelease); i++ {
		ai, aNum := parsePrereleaseNumber(a.prerelease[i])
		bi, bNum := parsePrereleaseNumber(b.prerelease[i])
		switch {
		case aNum && bNum:
			if c := compareInt(ai, bi); c != 0 {
				return c
			}
		case aNum:
			return -1
		case bNum:
			return 1
		default:
			if c := strings.Compare(a.prerelease[i], b.prerelease[i]); c != 0 {
				return c
			}
		}
	}
	return compareInt(len(a.prerelease), len(b.prerelease))
}

func parsePrereleaseNumber(id string) (int, bool) {
	if id == "" {
		return 0, false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(id)
	if err != nil {
		return 0, false
	}
	return n, true
}

func compareInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

// isNewerVersion reports whether candidate has higher semver precedence than
// current. Both versions must be valid semantic versions.
func isNewerVersion(candidate, current string) (bool, error) {
	c, err := parseSemver(candidate)
	if err != nil {
		return false, fmt.Errorf("candidate version: %w", err)
	}
	cur, err := parseSemver(current)
	if err != nil {
		return false, fmt.Errorf("current version: %w", err)
	}
	return compareSemver(c, cur) > 0, nil
}
