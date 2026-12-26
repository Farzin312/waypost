package pins

import (
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/config"
)

const semver = `(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?`

var exactVersion = regexp.MustCompile(`^` + semver + `$`)

var vendoredVersion = regexp.MustCompile(`^file:(?:[^/]+/)*[^/]+?-(` + semver + `)\.tgz$`)

func resolvedDependencyVersion(resolved string) string {
	if version := DependencyVersion(resolved); version != "" {
		return version
	}
	u, err := url.Parse(resolved)
	if err == nil && (u.Scheme == "https" || u.Scheme == "http") {
		return DependencyVersion("file:" + path.Base(u.Path))
	}
	return ""
}

func DependencyVersion(spec string) string {
	if exactVersion.MatchString(spec) {
		return spec
	}
	if m := vendoredVersion.FindStringSubmatch(spec); m != nil {
		return m[1]
	}
	return ""
}

func LegacyVersion(pin config.CrossRepoPin, root, contracts *Manifest) string {
	if root != nil {
		for _, name := range []string{pin.Artifact, pin.ID} {
			if value, err := dependency(root, name); err == nil {
				if version := DependencyVersion(value); version != "" {
					return version
				}
				break
			}
		}
	}
	artifact := strings.TrimPrefix(pin.Artifact, "./")
	if contracts != nil && (pin.ID == "contracts" || artifact == "contracts" || strings.HasPrefix(artifact, "contracts/") ||
		(contracts.Name != "" && (contracts.Name == pin.Artifact || contracts.Name == pin.ID))) && exactVersion.MatchString(contracts.Version) {
		return contracts.Version
	}
	return ""
}

func CompareVersion(a, b string) int {
	if !exactVersion.MatchString(a) || !exactVersion.MatchString(b) {
		return strings.Compare(a, b)
	}
	a, _, _ = strings.Cut(a, "+")
	b, _, _ = strings.Cut(b, "+")
	a, ap, apre := strings.Cut(a, "-")
	b, bp, bpre := strings.Cut(b, "-")
	cmp := slices.CompareFunc(strings.Split(a, "."), strings.Split(b, "."), compareNumber)
	if cmp != 0 {
		return cmp
	}
	if apre != bpre {
		if apre {
			return -1
		}
		return 1
	}
	return slices.CompareFunc(strings.Split(ap, "."), strings.Split(bp, "."), func(a, b string) int {
		an, bn := numeric(a), numeric(b)
		if an && bn {
			return compareNumber(a, b)
		}
		if an != bn {
			if an {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
}

func compareNumber(a, b string) int {
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(a, b)
}

func numeric(value string) bool {
	return value != "" && strings.Trim(value, "0123456789") == ""
}
