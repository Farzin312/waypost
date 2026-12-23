// Package uiprovision finds waypost-ui and installs a versioned local cache on demand.
package uiprovision

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/repowrite"
)

const (
	Binary              = "waypost-ui"
	MinSupportedVersion = "0.1.0"
	PinnedVersion       = "0.4.0"
)

var ErrNotFound = errors.New("waypost-ui is unavailable")

type Options struct {
	Offline bool
	Bundled bool // Use the embedded release, including when an override is configured.
	Mode    string
	Context context.Context
}

type Result struct {
	Path     string `json:"path"`
	Source   string `json:"source"`
	Version  string `json:"version"`
	Outdated bool   `json:"outdated"`
}

func Ensure(opts Options) (Result, error) {
	return ensure(opts, []string{"/opt/homebrew/bin", "/usr/local/bin"})
}

func ensure(opts Options, standard []string) (Result, error) {
	var custom string
	if !opts.Bundled {
		var err error
		custom, err = customSpec()
		if err != nil {
			return Result{}, err
		}
	}
	if !opts.Bundled && custom == "" {
		if bin, err := exec.LookPath(Binary); err == nil {
			absolute, err := filepath.Abs(bin)
			if err != nil {
				return Result{}, err
			}
			return checked(opts.Context, absolute, "path")
		}
		for _, dir := range standard {
			if bin := executable(filepath.Join(dir, Binary)); bin != "" {
				if result, err := checked(opts.Context, bin, "standard"); err == nil {
					return result, nil
				}
			}
		}
	}

	root, err := cacheRoot()
	if err != nil {
		return Result{}, err
	}
	offline := opts.Offline || opts.Mode == "ci" || os.Getenv("WAYPOST_NO_AUTO_DOWNLOAD") == "1"
	if root == "" {
		if offline {
			return Result{}, fmt.Errorf("%w (automatic installation disabled)", ErrNotFound)
		}
		return Result{}, fmt.Errorf("%w: set WAYPOST_CACHE_DIR to choose a cache directory", ErrNotFound)
	}
	key, err := cacheKey(custom)
	if err != nil {
		return Result{}, err
	}
	if bin := cachedBin(filepath.Join(root, key)); bin != "" {
		result, err := checkedInstall(opts.Context, bin, "cache", custom == "")
		if err == nil || custom != "" || offline {
			return result, err
		}
	}
	if offline {
		if !opts.Bundled && custom == "" {
			if bin := legacyCachedBin(root); bin != "" {
				return checked(opts.Context, bin, "cache")
			}
		}
		return Result{}, fmt.Errorf("%w (automatic installation disabled)", ErrNotFound)
	}
	return install(opts.Context, root, key, custom)
}

// Cached reports whether the current source has a local cache entry. It does
// not run the executable or validate its version.
func Cached(offline bool) bool {
	root, err := cacheRoot()
	if err != nil || root == "" {
		return false
	}
	custom, err := customSpec()
	if err != nil {
		return false
	}
	key, err := cacheKey(custom)
	if err == nil && cachedBin(filepath.Join(root, key)) != "" {
		return true
	}
	return (offline || os.Getenv("WAYPOST_NO_AUTO_DOWNLOAD") == "1") && custom == "" && legacyCachedBin(root) != ""
}

func customSpec() (string, error) {
	spec := os.Getenv("WAYPOST_UI_SPEC")
	if strings.HasPrefix(spec, ".") {
		return filepath.Abs(spec)
	}
	return spec, nil
}

func cacheRoot() (string, error) {
	cache := os.Getenv("WAYPOST_CACHE_DIR")
	if cache == "" {
		home, _ := os.UserHomeDir()
		if home == "" {
			return "", nil
		}
		cache = filepath.Join(home, ".cache", "waypost")
	}
	abs, err := filepath.Abs(cache)
	if err != nil {
		return "", err
	}
	return filepath.Join(abs, "tools", Binary), nil
}

func cacheKey(custom string) (string, error) {
	if custom != "" {
		return toolCacheKey("custom", custom), nil
	}
	return bundleCacheKey()
}

func legacyCachedBin(root string) string {
	// v0.6.0 and v0.6.1 shipped this exact source. Only ordinary offline
	// resolution can fall back to a previous release.
	if bin := cachedBin(filepath.Join(root, "bundle-0.3.0-f6bdc1622b552cd3ddc204ced09bd4d75abcfbacee0a01d8c5e8d744376a42e2")); bin != "" {
		return bin
	}
	// This was the 0.3.0 key before the source was embedded.
	if bin := cachedBin(filepath.Join(root, "0.3.0-794783e200aa")); bin != "" {
		return bin
	}
	for _, version := range []string{"0.2.0", "0.1.0"} {
		key := toolCacheKey(version, Binary+"@"+version)
		if bin := cachedBin(filepath.Join(root, key)); bin != "" {
			return bin
		}
	}
	return ""
}

func toolCacheKey(prefix, spec string) string {
	sum := sha256.Sum256([]byte(spec))
	return fmt.Sprintf("%s-%x", prefix, sum[:6])
}

func executable(path string) string {
	if bin, err := exec.LookPath(path); err == nil {
		return bin
	}
	return ""
}

func cachedBin(dir string) string {
	bin := executable(filepath.Join(dir, "node_modules", ".bin", Binary))
	if bin == "" {
		return ""
	}
	cache, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return ""
	}
	target, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(cache, target)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	return bin
}

func install(parent context.Context, cache, key, custom string) (Result, error) {
	if parent == nil {
		parent = context.Background()
	}
	if err := parent.Err(); err != nil {
		return Result{}, err
	}
	npm, err := exec.LookPath("npm")
	if err != nil {
		return Result{}, fmt.Errorf("%w: npm is required to install it", ErrNotFound)
	}
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return Result{}, err
	}
	lock, err := repowrite.AcquireFileLock(filepath.Join(cache, key+".lock"))
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()

	dest := filepath.Join(cache, key)
	if bin := cachedBin(dest); bin != "" {
		result, err := checkedInstall(parent, bin, "cache", custom == "")
		if err == nil || custom != "" {
			return result, err
		}
	}
	if err := parent.Err(); err != nil {
		return Result{}, err
	}
	stage, err := os.MkdirTemp(cache, "."+key+"-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(stage)
	// npm compares --prefix with the physical working directory. An alias
	// such as /tmp on macOS otherwise makes the package its own dependency.
	stage, err = filepath.EvalSymlinks(stage)
	if err != nil {
		return Result{}, fmt.Errorf("resolve UI installation directory: %w", err)
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	if custom == "" {
		if err := installBundle(ctx, stage, npm); err != nil {
			return Result{}, err
		}
	} else {
		args := []string{"install", "--prefix", stage, "--no-audit", "--no-fund", "--ignore-scripts", "--global=false", "--install-links", "--", custom}
		if err := run(ctx, stage, nil, npm, args...); err != nil {
			return Result{}, fmt.Errorf("install waypost-ui with npm: %w", err)
		}
	}
	bin := cachedBin(stage)
	if bin == "" {
		return Result{}, fmt.Errorf("%w: installation did not produce an executable in the cache", ErrNotFound)
	}
	result, err := checkedInstall(ctx, bin, "installed", custom == "")
	if err != nil {
		return Result{}, fmt.Errorf("validate installed waypost-ui: %w", err)
	}
	// Replace incomplete caches only after the new install is usable.
	if err := os.RemoveAll(dest); err != nil {
		return Result{}, err
	}
	if err := os.Rename(stage, dest); err != nil {
		return Result{}, err
	}
	result.Path = filepath.Join(dest, "node_modules", ".bin", filepath.Base(bin))
	return result, nil
}

func checkedInstall(ctx context.Context, bin, source string, bundled bool) (Result, error) {
	result, err := checked(ctx, bin, source)
	if err == nil && bundled && result.Version != PinnedVersion {
		return Result{}, fmt.Errorf("waypost-ui: expected %s, got %s", PinnedVersion, result.Version)
	}
	return result, err
}

// Init scaffolds the contract through the resolved executable.
func Init(result Result, repo string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return run(ctx, repo, nil, result.Path, "init", "--dir", repo)
}

// WithPath returns a directory exposing the resolved executable as waypost-ui.
func WithPath(path string) (string, func(), error) {
	cleanup := func() {}
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(path)), strings.ToLower(filepath.Ext(path)))
	if name == Binary {
		return filepath.Dir(path), cleanup, nil
	}
	dir, err := os.MkdirTemp("", "waypost-ui-path-")
	if err != nil {
		return "", cleanup, err
	}
	cleanup = func() { _ = os.RemoveAll(dir) }
	if err := os.Symlink(path, filepath.Join(dir, Binary)); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return dir, cleanup, nil
}

func PrependPath(env []string, dir string) []string {
	var path string
	env = slices.DeleteFunc(env, func(entry string) bool {
		key, value, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "PATH") {
			path = value
			return true
		}
		return false
	})
	if path != "" {
		dir += string(os.PathListSeparator) + path
	}
	return append(env, "PATH="+dir)
}
