//go:build !windows

package uiprovision

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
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

func bundleExecutable(t *testing.T, cache string) string {
	t.Helper()
	key, err := bundleCacheKey()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(cache, "tools", Binary, key, "node_modules", ".bin", Binary)
}

func TestResolutionAndDisabledInstall(t *testing.T) {
	home, cache := isolated(t)
	bins := t.TempDir()
	t.Setenv("PATH", bins)
	if _, err := ensure(Options{}, nil); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "npm is required") {
		t.Fatalf("missing npm: %v", err)
	}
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
	const script = "#!/bin/sh\necho " + PinnedVersion + "\n"
	local := filepath.Join(home, Binary, "dist", "cli.js")
	put(t, local, script, 0o755)
	legacy := filepath.Join(cache, "tools", Binary, PinnedVersion, "node_modules", ".bin", Binary)
	put(t, legacy, script, 0o755)
	if _, err := ensure(Options{Offline: true}, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("used an unkeyed cache or home checkout: %v", err)
	}
	cacheBin := bundleExecutable(t, cache)
	put(t, cacheBin, script, 0o755)
	pathBin := filepath.Join(bins, Binary)
	for _, want := range []Result{{cacheBin, "cache", PinnedVersion, false}, {pathBin, "path", PinnedVersion, false}} {
		if want.Source == "path" {
			put(t, pathBin, script, 0o755)
		}
		if got, err := ensure(Options{Offline: true}, nil); err != nil || got != want {
			t.Fatalf("got %+v, %v; want %+v", got, err, want)
		}
	}
}

func fakeBundleNPM(t *testing.T) string {
	t.Helper()
	bins := t.TempDir()
	t.Setenv("PATH", bins)
	calls := filepath.Join(t.TempDir(), "calls")
	t.Setenv("TEST_TOOL_CALLS", calls)
	t.Setenv("TEST_UI_VERSION", PinnedVersion)
	t.Setenv("TEST_FAIL_STEP", "")
	put(t, filepath.Join(bins, "npm"), `#!/bin/sh
set -eu
[ "$1" = --prefix ]
[ "$2" = "$(pwd -P)" ]
shift 2
step="$1"
printf 'npm %s\n' "$step" >> "$TEST_TOOL_CALLS"
if [ "$TEST_FAIL_STEP" = "$step" ]; then
  echo "npm $step failed" >&2
  exit 41
fi
if [ "$TEST_FAIL_STEP" = cancel ]; then
  exec /bin/sleep 60
fi
case "$step" in
  ci)
    [ -f package.json ]
    [ -f package-lock.json ]
    [ -f tsconfig.json ]
    [ -f tsconfig.build.json ]
    [ -f scripts/postbuild.mjs ]
    [ -f src/cli.ts ]
    [ "$*" = "ci --include=dev --ignore-scripts --no-audit --no-fund --global=false" ]
    /bin/mkdir node_modules ;;
  run)
    [ -d node_modules ]
    [ "$*" = "run build --ignore-scripts" ]
    /bin/mkdir dist
    printf '#!/bin/sh\n[ "$1" = --version ] && echo %s\n' "$TEST_UI_VERSION" > dist/cli.js
    /bin/chmod +x dist/cli.js ;;
  *) exit 42 ;;
esac
`, 0o755)
	return calls
}

func TestBundledInstallUnderSymlinkedCache(t *testing.T) {
	_, cache := isolated(t)
	alias := filepath.Join(t.TempDir(), "cache with spaces")
	if err := os.Symlink(cache, alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WAYPOST_CACHE_DIR", alias)
	fakeBundleNPM(t)
	got, err := Ensure(Options{Bundled: true})
	if err != nil || got.Path != bundleExecutable(t, alias) {
		t.Fatalf("install through alias = %+v, %v", got, err)
	}
	t.Setenv("WAYPOST_CACHE_DIR", cache)
	got, err = Ensure(Options{Bundled: true, Offline: true})
	if err != nil || got.Path != bundleExecutable(t, cache) || got.Source != "cache" {
		t.Fatalf("offline physical cache = %+v, %v", got, err)
	}
}

func TestLockedInstallPublishesOnce(t *testing.T) {
	_, cache := isolated(t)
	calls := fakeBundleNPM(t)
	cacheBin := bundleExecutable(t, cache)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			got, err := ensure(Options{}, nil)
			if err != nil || got.Path != cacheBin || got.Version != PinnedVersion || got.Outdated {
				t.Errorf("ensure = %+v, %v", got, err)
			}
		})
	}
	wg.Wait()
	const want = "npm ci\nnpm run\n"
	if raw, err := os.ReadFile(calls); err != nil || string(raw) != want {
		t.Fatalf("install calls: %q, %v; want %q", raw, err, want)
	}
	t.Setenv("PATH", t.TempDir())
	if got, err := ensure(Options{Offline: true}, nil); err != nil || got.Path != cacheBin || got.Source != "cache" {
		t.Fatalf("offline cache = %+v, %v", got, err)
	}
}

func TestCustomSpecCacheIsIsolated(t *testing.T) {
	_, physical := isolated(t)
	cache := filepath.Join(t.TempDir(), "linked cache")
	if err := os.Symlink(physical, cache); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WAYPOST_CACHE_DIR", cache)
	fakeBundleNPM(t)
	bundled, err := ensure(Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	bins := t.TempDir()
	t.Setenv("PATH", bins+":/usr/bin:/bin")
	put(t, filepath.Join(bins, "npm"), `#!/bin/sh
set -eu
for spec; do :; done
[ "$3" = "$(pwd -P)" ]
mkdir -p "$3/node_modules/.bin"
printf '#!/bin/sh\nprintf "%%s\\n" "%s"\n' "$spec" > "$3/node_modules/.bin/waypost-ui"
chmod +x "$3/node_modules/.bin/waypost-ui"
`, 0o755)
	for _, spec := range []string{"waypost-ui@0.2.0", "waypost-ui@0.3.0", "waypost-ui@0.2.0"} {
		t.Setenv("WAYPOST_UI_SPEC", spec)
		got, err := ensure(Options{}, nil)
		if err != nil || got.Path != cacheExecutable(cache, "custom", spec) {
			t.Fatalf("ensure(%q) = %+v, %v", spec, got, err)
		}
		if raw, err := exec.Command(got.Path, "--version").Output(); err != nil || strings.TrimSpace(string(raw)) != spec {
			t.Fatalf("version for %q: %q, %v", spec, raw, err)
		}
		if cached, err := ensure(Options{Offline: true}, nil); err != nil || cached.Source != "cache" || cached.Path != got.Path {
			t.Fatalf("cache for %q: %+v, %v", spec, cached, err)
		}
	}
	t.Setenv("WAYPOST_UI_SPEC", "")
	if got, err := ensure(Options{Offline: true}, nil); err != nil || got.Path != bundled.Path || got.Version != PinnedVersion {
		t.Fatalf("default cache after override = %+v, %v", got, err)
	}
}

func TestSourceCacheKeyIncludesPathsAndContents(t *testing.T) {
	key := func(source fstest.MapFS) string {
		got, err := sourceCacheKey(source)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	manifest := &fstest.MapFile{Data: []byte("{}")}
	main := &fstest.MapFile{Data: []byte("export {}")}
	base := key(fstest.MapFS{"package.json": manifest, "src/main.ts": main})
	if reordered := key(fstest.MapFS{"src/main.ts": main, "package.json": manifest}); reordered != base {
		t.Fatalf("stable key = %s, want %s", reordered, base)
	}
	for _, source := range []fstest.MapFS{
		{"package.json": manifest, "src/cli.ts": main},
		{"package.json": manifest, "src/main.ts": {Data: []byte("export const n = 1")}},
		{"package.json": manifest, "src/main.ts": main, "package-lock.json": manifest},
	} {
		if changed := key(source); changed == base {
			t.Fatalf("changed source reused cache key %s", changed)
		}
	}
}

func TestBundledBypassesOtherSourcesAndChecksExactVersion(t *testing.T) {
	_, cache := isolated(t)
	calls := fakeBundleNPM(t)
	bins := os.Getenv("PATH")
	standard := t.TempDir()
	const exact = "#!/bin/sh\necho " + PinnedVersion + "\n"
	put(t, filepath.Join(bins, Binary), exact, 0o755)
	put(t, filepath.Join(standard, Binary), exact, 0o755)
	put(t, filepath.Join(cache, "tools", Binary, "0.3.0-794783e200aa", "node_modules", ".bin", Binary), exact, 0o755)
	t.Setenv("WAYPOST_UI_SPEC", Binary+"@"+PinnedVersion)
	put(t, cacheExecutable(cache, "custom", Binary+"@"+PinnedVersion), exact, 0o755)

	// Even an exact version under a different source digest is isolated.
	other, err := sourceCacheKey(fstest.MapFS{"package.json": {Data: []byte("{}")}})
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(cache, "tools", Binary, other, "node_modules", ".bin", Binary), exact, 0o755)
	standards := []string{standard}
	if _, err := ensure(Options{Bundled: true, Offline: true}, standards); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bundled-only resolution used another source: %v", err)
	}
	bundle := bundleExecutable(t, cache)
	put(t, bundle, "#!/bin/sh\necho "+PinnedVersion+"+other\n", 0o755)
	if _, err := ensure(Options{Bundled: true, Offline: true}, standards); err == nil || !strings.Contains(err.Error(), "expected "+PinnedVersion+", got "+PinnedVersion+"+other") {
		t.Fatalf("bundled-only resolution accepted a different version: %v", err)
	}
	if got, err := ensure(Options{Bundled: true}, standards); err != nil || got != (Result{bundle, "installed", PinnedVersion, false}) {
		t.Fatalf("bundled install = %+v, %v", got, err)
	}
	if got, err := ensure(Options{Bundled: true, Mode: "ci"}, standards); err != nil || got != (Result{bundle, "cache", PinnedVersion, false}) {
		t.Fatalf("bundled cache = %+v, %v", got, err)
	}
	if raw, err := os.ReadFile(calls); err != nil || string(raw) != "npm ci\nnpm run\n" {
		t.Fatalf("install calls = %q, %v", raw, err)
	}
}

func TestCachedIsPassiveAndRespectsOverride(t *testing.T) {
	_, cache := isolated(t)
	bins := t.TempDir()
	t.Setenv("PATH", bins)
	marker := filepath.Join(t.TempDir(), "invoked")
	t.Setenv("TEST_UI_MARKER", marker)
	const script = "#!/bin/sh\nprintf called > \"$TEST_UI_MARKER\"\nexit 42\n"
	put(t, filepath.Join(bins, Binary), script, 0o755)
	put(t, filepath.Join(bins, "npm"), script, 0o755)
	if Cached(false) {
		t.Fatal("PATH executable counted as a cache")
	}
	legacy := cacheExecutable(cache, "0.2.0", Binary+"@0.2.0")
	put(t, legacy, script, 0o755)
	t.Setenv("WAYPOST_NO_AUTO_DOWNLOAD", "")
	if !Cached(true) || Cached(false) {
		t.Fatal("legacy cache must be offline only")
	}
	if err := os.Remove(legacy); err != nil {
		t.Fatal(err)
	}
	put(t, bundleExecutable(t, cache), script, 0o755)
	if !Cached(false) {
		t.Fatal("bundled cache is missing")
	}
	spec := Binary + "@0.1.0"
	t.Setenv("WAYPOST_UI_SPEC", spec)
	if Cached(false) {
		t.Fatal("bundled cache counted for an override")
	}
	put(t, cacheExecutable(cache, "custom", spec), script, 0o755)
	if !Cached(false) {
		t.Fatal("custom cache is missing")
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cache check ran a command: %v", err)
	}
}

func TestFailedBundleInstallLeavesNoPromotedCache(t *testing.T) {
	for _, tc := range []struct {
		name, variable, value, diagnostic string
	}{
		{"dependency install", "TEST_FAIL_STEP", "ci", "npm ci failed"},
		{"build", "TEST_FAIL_STEP", "run", "npm run failed"},
		{"invalid version", "TEST_UI_VERSION", "broken", "semantic version"},
		{"wrong version", "TEST_UI_VERSION", "0.2.0", "expected " + PinnedVersion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, cache := isolated(t)
			fakeBundleNPM(t)
			t.Setenv(tc.variable, tc.value)
			if _, err := ensure(Options{}, nil); err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
				t.Fatalf("ensure error = %v; want %q", err, tc.diagnostic)
			}
			entries, err := os.ReadDir(filepath.Join(cache, "tools", Binary))
			key, keyErr := bundleCacheKey()
			if keyErr != nil {
				t.Fatal(keyErr)
			}
			if err != nil || len(entries) != 1 || entries[0].Name() != key+".lock" {
				t.Fatalf("left partial install: %v, %v", entries, err)
			}
		})
	}
}

func TestBundleInstallHonorsContext(t *testing.T) {
	isolated(t)
	fakeBundleNPM(t)
	t.Setenv("TEST_FAIL_STEP", "cancel")
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	if _, err := ensure(Options{Context: ctx}, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ensure error = %v; want deadline exceeded", err)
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
		{"echo 0.2.0+build.7", "0.2.0+build.7", true},
		{"echo 0.3.0+build.7", "0.3.0+build.7", true},
		{"echo " + PinnedVersion, PinnedVersion, false},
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
	previous := cacheExecutable(cache, "0.2.0", "waypost-ui@0.2.0")
	put(t, previous, "#!/bin/sh\necho 0.2.0\n", 0o755)
	for _, opts := range []Options{{Offline: true}, {Mode: "ci"}, {}} {
		t.Setenv("WAYPOST_NO_AUTO_DOWNLOAD", "0")
		if opts == (Options{}) {
			t.Setenv("WAYPOST_NO_AUTO_DOWNLOAD", "1")
		}
		if got, err := ensure(opts, nil); err != nil || got.Path != previous || !got.Outdated {
			t.Fatalf("ensure(%+v) previous version: %+v %v", opts, got, err)
		}
	}
	preBundle := filepath.Join(cache, "tools", Binary, "0.3.0-794783e200aa", "node_modules", ".bin", Binary)
	put(t, preBundle, "#!/bin/sh\necho 0.3.0\n", 0o755)
	if got, err := ensure(Options{Offline: true}, nil); err != nil || got.Path != preBundle || !got.Outdated {
		t.Fatalf("pre-bundle cache = %+v, %v", got, err)
	}
	old := filepath.Join(cache, "tools", Binary, "bundle-0.3.0-f6bdc1622b552cd3ddc204ced09bd4d75abcfbacee0a01d8c5e8d744376a42e2", "node_modules", ".bin", Binary)
	put(t, old, "#!/bin/sh\necho 0.3.0\n", 0o755)
	if got, err := ensure(Options{Offline: true}, nil); err != nil || got.Path != old || !got.Outdated || !got.SupportsStory() {
		t.Fatalf("previous bundle = %+v, %v", got, err)
	}
	if _, err := ensure(Options{Bundled: true, Offline: true}, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("exact bundle should not reuse older source: %v", err)
	}
}

func TestExecuteCapturesBoundedStderr(t *testing.T) {
	bin := filepath.Join(t.TempDir(), Binary)
	put(t, bin, `#!/bin/sh
echo 'stdout should stay separate'
echo 'companion diagnostic' >&2
printf '%05000d\n' 0 >&2
exit 9
`, 0o755)
	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), Result{Path: bin}, "", &stdout, nil)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 9 || !strings.Contains(err.Error(), "companion diagnostic") || len(err.Error()) > 4200 {
		t.Fatalf("unexpected error (length %d): %.100s", len(fmt.Sprint(err)), err)
	}
	if stdout.String() != "stdout should stay separate\n" || strings.Contains(err.Error(), "stdout should stay separate") {
		t.Fatalf("stdout = %q, error = %.100s", &stdout, err)
	}
	err = Execute(context.Background(), Result{Path: bin}, "", nil, &stderr)
	if !errors.As(err, &exit) || strings.Contains(err.Error(), "companion diagnostic") || stderr.Len() <= 4096 {
		t.Fatalf("streamed stderr length = %d, error = %.100s", stderr.Len(), err)
	}
}

func TestExecuteLimitsWaitForInheritedStderr(t *testing.T) {
	bin := filepath.Join(t.TempDir(), Binary)
	put(t, bin, "#!/bin/sh\n/bin/sleep 5 &\n", 0o755)
	if err := Execute(context.Background(), Result{Path: bin}, "", nil, nil); !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("Execute error = %v, want ErrWaitDelay", err)
	}
}
