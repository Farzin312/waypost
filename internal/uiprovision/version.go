package uiprovision

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type versionOutput struct{ strings.Builder }

func (b *versionOutput) Write(data []byte) (int, error) {
	if b.Len()+len(data) > 1024 {
		return 0, io.ErrShortBuffer
	}
	return b.Builder.Write(data)
}

func checked(ctx context.Context, bin, source string) (Result, error) {
	version, outdated, err := CheckVersion(ctx, bin)
	if err != nil {
		return Result{}, err
	}
	return Result{Path: bin, Source: source, Version: version, Outdated: outdated}, nil
}

// CheckVersion probes the actual executable. A supported older version is
// usable offline, even when it trails the version installed for new projects.
func CheckVersion(parent context.Context, bin string) (version string, outdated bool, err error) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	var out versionOutput
	if err := run(ctx, filepath.Dir(bin), &out, bin, "--version"); err != nil {
		return "", false, fmt.Errorf("waypost-ui --version: %w", err)
	}
	return parseVersion(strings.TrimSpace(out.String()))
}

var semver = regexp.MustCompile(`^(?:waypost-ui[ @])?v?((0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?)$`)

func parseVersion(raw string) (string, bool, error) {
	m := semver.FindStringSubmatch(raw)
	invalid := fmt.Errorf("waypost-ui --version did not return a semantic version")
	if m == nil {
		return "", false, invalid
	}
	for id := range strings.SplitSeq(m[5], ".") {
		if len(id) > 1 && id[0] == '0' && strings.Trim(id, "0123456789") == "" {
			return "", false, invalid
		}
	}
	if older(m, MinSupportedVersion) {
		return m[1], true, fmt.Errorf("waypost-ui %s requires an upgrade to at least %s", m[1], MinSupportedVersion)
	}
	return m[1], older(m, PinnedVersion), nil
}

// Story briefs have been supported since UI 0.3.0. A newer bundled patch
// must not force an install when the user's existing tool can do the work.
func (r Result) SupportsStory() bool { return r.atLeast("0.3.0") }

// SupportsSharpness reports whether this release measures pictures and knows
// the probe.sharpness settings. An older one reads past them without a word.
func (r Result) SupportsSharpness() bool { return r.atLeast("0.4.0") }

// UsesSharpness reports whether a UI contract says anything about them.
func UsesSharpness(contract []byte) bool { return bytes.Contains(contract, []byte("sharpness")) }

func (r Result) atLeast(release string) bool {
	m := semver.FindStringSubmatch(r.Version)
	return m != nil && !older(m, release)
}

// Compare numeric identifiers without integer overflow. Prereleases sort
// below the corresponding stable release.
func older(m []string, release string) bool {
	for i, n := range strings.Split(release, ".") {
		got := m[2+i]
		if len(got) != len(n) {
			return len(got) < len(n)
		}
		if got != n {
			return got < n
		}
	}
	return m[5] != ""
}
