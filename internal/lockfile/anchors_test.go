package lockfile

import (
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/version"
)

func TestCheckAnchorsNeedsOneExactVersionPerPreset(t *testing.T) {
	digest := strings.Repeat("a", 64)
	step := func(ref, version, sum string) config.InheritanceStep {
		return config.InheritanceStep{Source: "builtin", Ref: ref, Version: version, SHA256: sum}
	}
	good := step("builtin:base@1.4.0", "1.4.0", digest)
	for name, tc := range map[string]struct {
		chain []config.InheritanceStep
		want  string
	}{
		"exact":            {[]config.InheritanceStep{good}, ""},
		"repeated":         {[]config.InheritanceStep{good, good}, ""},
		"floating version": {[]config.InheritanceStep{step("builtin:base@v1", "v1", digest)}, "recorded as version"},
		"other version":    {[]config.InheritanceStep{step("builtin:base@1.4.0", "1.1.0", digest)}, "recorded as version"},
		"two versions":     {[]config.InheritanceStep{step("builtin:base@1.1.0", "1.1.0", digest), good}, "pinned to both 1.1.0 and 1.4.0"},
		"no digest":        {[]config.InheritanceStep{step("builtin:base@1.4.0", "1.4.0", "")}, "no sha256"},
	} {
		lock := Lockfile{LockVersion: "1", SchemaVersion: version.SchemaVersion, ResolverVersion: version.ResolverVersion,
			ConfigSHA256: digest, PolicyDigest: digest, Chain: tc.chain}
		err := lock.CheckAnchors()
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}
