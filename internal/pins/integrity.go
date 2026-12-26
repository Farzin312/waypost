package pins

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/repoview"
)

func lockIntegrity(view *repoview.View, manifest, pkg, expected string) (string, error) {
	type entry struct{ Version, Integrity, Resolved string }
	var doc struct {
		Packages     map[string]entry `json:"packages"`
		Dependencies map[string]entry `json:"dependencies"`
	}
	dir := path.Dir(manifest)
	for parent := dir; ; parent = path.Dir(parent) {
		rel := path.Join(parent, "package-lock.json")
		raw, exists, err := view.Lookup(rel, 8<<20)
		if err != nil {
			return "", err
		}
		if exists {
			if err := json.Unmarshal(raw, &doc); err != nil {
				return "", fmt.Errorf("%s: %w", rel, err)
			}
			workspace := strings.TrimPrefix(strings.TrimPrefix(dir, parent), "/")
			if parent == "." && dir != "." {
				workspace = dir
			}
			locked, found := doc.Packages[path.Join(workspace, "node_modules", pkg)]
			if !found {
				locked, found = doc.Packages["node_modules/"+pkg]
			}
			if !found {
				locked, found = doc.Dependencies[pkg]
			}
			if !found {
				return "", fmt.Errorf("%s has no lock entry for %q", rel, pkg)
			}
			lockedVersion := locked.Version
			if lockedVersion == "" {
				lockedVersion = resolvedDependencyVersion(locked.Resolved)
			}
			if lockedVersion != expected && DependencyVersion(lockedVersion) != expected {
				return "", fmt.Errorf("%s locks %q at %q, expected %s", rel, pkg, locked.Version, expected)
			}
			if locked.Integrity != "" && !validIntegrity(locked.Integrity) {
				return "", fmt.Errorf("%s has invalid integrity for %q", rel, pkg)
			}
			return locked.Integrity, nil
		}
		if parent == "." {
			break
		}
	}
	return "", nil
}

func integrityParts(spec string) (int, [][]byte) {
	var strongest int
	var digests [][]byte
	for _, part := range strings.Fields(spec) {
		kind, encoded, _ := strings.Cut(part, "-")
		size := map[string]int{"sha512": 64, "sha384": 48, "sha256": 32, "sha1": 20}[kind]
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if size == 0 || err != nil || len(decoded) != size || size < strongest {
			continue
		}
		if size > strongest {
			strongest = size
			digests = nil
		}
		digests = append(digests, decoded)
	}
	return strongest, digests
}

func validIntegrity(spec string) bool { size, _ := integrityParts(spec); return size > 0 }

func matchIntegrity(raw []byte, spec string) bool {
	size, expected := integrityParts(spec)
	var digest []byte
	switch size {
	case 64:
		x := sha512.Sum512(raw)
		digest = x[:]
	case 48:
		x := sha512.Sum384(raw)
		digest = x[:]
	case 32:
		x := sha256.Sum256(raw)
		digest = x[:]
	case 20:
		x := sha1.Sum(raw)
		digest = x[:]
	}
	return slices.ContainsFunc(expected, func(want []byte) bool { return bytes.Equal(digest, want) })
}
