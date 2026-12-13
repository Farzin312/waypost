//go:build !windows

package uiprovision

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func isolated(t *testing.T) (string, string) {
	t.Helper()
	home, cache := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("WAYPOST_CACHE_DIR", cache)
	t.Setenv("WAYPOST_NO_AUTO_DOWNLOAD", "")
	t.Setenv("WAYPOST_UI_SPEC", "")
	return home, cache
}

func put(t *testing.T, path, value string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), mode); err != nil {
		t.Fatal(err)
	}
}

func cacheExecutable(cache, prefix, spec string) string {
	sum := sha256.Sum256([]byte(spec))
	return filepath.Join(cache, "tools", Binary, fmt.Sprintf("%s-%x", prefix, sum[:6]), "node_modules", ".bin", Binary)
}

func TestResolutionAndDisabledInstall(t *testing.T) {
	home, cache := isolated(t)
	bins := t.TempDir()
	t.Setenv("PATH", bins)
	if _, err := ensure(Options{}, nil); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "npm is required") {
		t.Fatalf("missing npm: %v", err)
	}
	put(t, filepath.Join(bins, "npm"), "#!/bin/sh\nexit 42\n", 0o755)
	for _, opts := range []Options{{Offline: true}, {Mode: "ci"}} {
		if result, err := ensure(opts, nil); !errors.Is(err, ErrNotFound) || result.Path != "" || !strings.Contains(err.Error(), "disabled") {
			t.Fatalf("ensure(%+v) = %+v, %v", opts, result, err)
		}
	}
	t.Setenv("WAYPOST_NO_AUTO_DOWNLOAD", "1")
	if _, err := ensure(Options{}, nil); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("disabled by environment: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cache, "tools")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disabled install created cache: %v", err)
	}
	const script = "#!/bin/sh\necho 0.1.0\n"
	local := filepath.Join(home, Binary, "dist", "cli.js")
	put(t, local, script, 0o755)
	legacy := filepath.Join(cache, "tools", Binary, PinnedVersion, "node_modules", ".bin", Binary)
	put(t, legacy, script, 0o755)
	if _, err := ensure(Options{Offline: true}, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("used an unkeyed cache or home checkout: %v", err)
	}
	cacheBin := cacheExecutable(cache, PinnedVersion, PinnedSpec)
	put(t, cacheBin, script, 0o755)
	pathBin := filepath.Join(bins, Binary)
	for _, want := range []Result{{cacheBin, "cache", "0.1.0", true}, {pathBin, "path", "0.1.0", true}} {
		if want.Source == "path" {
			put(t, pathBin, script, 0o755)
		}
		if got, err := ensure(Options{Offline: true}, nil); err != nil || got != want {
			t.Fatalf("got %+v, %v; want %+v", got, err, want)
		}
	}
}

func TestLockedInstallPublishesOnce(t *testing.T) {
	home, cache := isolated(t)
	bins := t.TempDir()
	t.Setenv("PATH", bins+":/usr/bin:/bin")
	calls := filepath.Join(t.TempDir(), "calls")
	t.Setenv("TEST_NPM_CALLS", calls)
	local := filepath.Join(home, Binary)
	put(t, filepath.Join(local, "package.json"), "{}", 0o644)
	t.Setenv("TEST_NPM_SPEC", PinnedSpec)
	put(t, filepath.Join(bins, "npm"), `#!/bin/sh
set -eu
[ "$1" = install ] && [ "$2" = --prefix ] && [ "$PWD" = "$3" ]
[ "$6" = --ignore-scripts ]
for last; do :; done
[ "$last" = "$TEST_NPM_SPEC" ]
printf '%s\n' "$3" >> "$TEST_NPM_CALLS"
mkdir -p "$3/node_modules/.bin"
printf '#!/bin/sh\n[ "$1" = --version ] && echo 0.2.0\n' > "$3/node_modules/.bin/waypost-ui"
chmod +x "$3/node_modules/.bin/waypost-ui"
`, 0o755)
	cacheBin := cacheExecutable(cache, PinnedVersion, PinnedSpec)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			got, err := ensure(Options{}, nil)
			if err != nil || got.Path != cacheBin {
				t.Errorf("ensure = %+v, %v", got, err)
			}
		})
	}
	wg.Wait()
	if raw, err := os.ReadFile(calls); err != nil || len(raw) == 0 || raw[len(raw)-1] != '\n' || string(raw[:len(raw)-1]) == filepath.Dir(cacheBin) {
		t.Fatalf("unexpected npm calls: %q, %v", raw, err)
	} else {
		for _, c := range raw[:len(raw)-1] {
			if c == '\n' {
				t.Fatalf("npm called more than once: %q", raw)
			}
		}
	}
}

func TestCustomSpecCacheIsIsolated(t *testing.T) {
	_, cache := isolated(t)
	bins := t.TempDir()
	t.Setenv("PATH", bins+":/usr/bin:/bin")
	put(t, filepath.Join(bins, "npm"), `#!/bin/sh
set -eu
for spec; do :; done
mkdir -p "$3/node_modules/.bin"
printf '#!/bin/sh\nprintf "%%s\\n" "%s"\n' "$spec" > "$3/node_modules/.bin/waypost-ui"
chmod +x "$3/node_modules/.bin/waypost-ui"
`, 0o755)
	for _, spec := range []string{"waypost-ui@0.2.0", "waypost-ui@0.3.0", "", "waypost-ui@0.2.0", ""} {
		t.Setenv("WAYPOST_UI_SPEC", spec)
		prefix, installedSpec := "custom", spec
		if spec == "" {
			prefix, installedSpec = PinnedVersion, PinnedSpec
		}
		got, err := ensure(Options{}, nil)
		if err != nil || got.Path != cacheExecutable(cache, prefix, installedSpec) {
			t.Fatalf("ensure(%q) = %+v, %v", spec, got, err)
		}
		if raw, err := exec.Command(got.Path, "--version").Output(); err != nil || strings.TrimSpace(string(raw)) != installedSpec {
			t.Fatalf("version for %q: %q, %v", spec, raw, err)
		}
		if cached, err := ensure(Options{Offline: true}, nil); err != nil || cached.Source != "cache" || cached.Path != got.Path {
			t.Fatalf("cache for %q: %+v, %v", spec, cached, err)
		}
	}
}

func TestFailedVersionLeavesNoPromotedCache(t *testing.T) {
	_, cache := isolated(t)
	bins := t.TempDir()
	t.Setenv("PATH", bins+":/usr/bin:/bin")
	put(t, filepath.Join(bins, "npm"), `#!/bin/sh
mkdir -p "$3/node_modules/.bin"
printf '#!/bin/sh\nexit 42\n' > "$3/node_modules/.bin/waypost-ui"
chmod +x "$3/node_modules/.bin/waypost-ui"
`, 0o755)
	if _, err := ensure(Options{}, nil); err == nil {
		t.Fatal("accepted unhealthy binary")
	}
	entries, err := os.ReadDir(filepath.Join(cache, "tools", Binary))
	sum := sha256.Sum256([]byte(PinnedSpec))
	if err != nil || len(entries) != 1 || entries[0].Name() != fmt.Sprintf("%s-%x.lock", PinnedVersion, sum[:6]) {
		t.Fatalf("left partial install: %v, %v", entries, err)
	}
}

func TestRealNPMInstallsOverrideWithoutChangingPackage(t *testing.T) {
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("npm is unavailable")
	}
	_, _ = isolated(t)
	pkg := t.TempDir()
	t.Setenv("WAYPOST_UI_SPEC", pkg)
	t.Setenv("npm_config_cache", filepath.Join(t.TempDir(), "npm-cache"))
	bins := t.TempDir()
	npm, err := exec.LookPath("npm")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(npm, filepath.Join(bins, "npm")); err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is unavailable")
	}
	if err := os.Symlink(node, filepath.Join(bins, "node")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bins+":/usr/bin:/bin")
	const manifest = `{"name":"waypost-ui","version":"0.1.0","bin":{"waypost-ui":"cli.js"}}`
	put(t, filepath.Join(pkg, "package.json"), manifest, 0o644)
	put(t, filepath.Join(pkg, "cli.js"), "#!/usr/bin/env node\nconsole.log('0.1.0');\n", 0o755)
	got, err := ensure(Options{}, nil)
	if err != nil || got.Source != "installed" {
		t.Fatalf("ensure local package = %+v, %v", got, err)
	}
	if raw, err := os.ReadFile(filepath.Join(pkg, "package.json")); err != nil || string(raw) != manifest {
		t.Fatalf("source manifest changed: %s, %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(pkg, "node_modules")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source node_modules: %v", err)
	}
}

func TestPathRequiresSupportedVersion(t *testing.T) {
	isolated(t)
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for _, tc := range []struct {
		command, version string
		outdated         bool
	}{
		{"echo waypost-ui v0.1.0", "0.1.0", true},
		{"echo 0.2.0-rc.1", "0.2.0-rc.1", true},
		{"echo 0.2.0+build.7", "0.2.0+build.7", false},
		{"echo 0.10.0", "0.10.0", false},
		{"echo 0.1.0-rc.1", "", false},
		{"echo 0.0.99", "", false},
		{"echo 0.2.0-01", "", false},
		{"echo 0.2", "", false},
		{"echo 01.2.3", "", false},
		{"echo broken", "", false},
		{"exit 0", "", false},
		{"echo 0.2.0; exit 1", "", false},
	} {
		put(t, filepath.Join(dir, Binary), "#!/bin/sh\n"+tc.command+"\n", 0o755)
		got, err := Ensure(Options{Offline: true})
		if (err != nil) != (tc.version == "") || got.Version != tc.version || got.Outdated != tc.outdated {
			t.Errorf("%s: %+v %v", tc.command, got, err)
		}
	}
}

func TestOfflineAllowsPreviousKeyedCache(t *testing.T) {
	_, cache := isolated(t)
	t.Setenv("PATH", t.TempDir())
	legacy := cacheExecutable(cache, "0.1.0", "waypost-ui@0.1.0")
	put(t, legacy, "#!/bin/sh\necho 0.1.0\n", 0o755)
	got, err := ensure(Options{Offline: true}, nil)
	if err != nil || got.Path != legacy || !got.Outdated {
		t.Fatalf("previous version: %+v %v", got, err)
	}
}
