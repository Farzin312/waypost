// Package uiprovision finds waypost-ui and installs a versioned local cache on demand.
package uiprovision

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/repowrite"
)

const (
	Binary              = "waypost-ui"
	MinSupportedVersion = "0.1.0"
	PinnedVersion       = "0.2.0"
	PinnedSpec          = Binary + "@" + PinnedVersion
)

var ErrNotFound = errors.New("waypost-ui is unavailable")

type Options struct {
	Offline bool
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
	custom := os.Getenv("WAYPOST_UI_SPEC")
	if custom == "" {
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

	home, _ := os.UserHomeDir()
	cache := os.Getenv("WAYPOST_CACHE_DIR")
	if cache == "" && home != "" {
		cache = filepath.Join(home, ".cache", "waypost")
	}
	cacheRoot := ""
	if cache != "" {
		abs, err := filepath.Abs(cache)
		if err != nil {
			return Result{}, err
		}
		cacheRoot = filepath.Join(abs, "tools", Binary)
	}

	spec, cachePrefix := PinnedSpec, PinnedVersion
	if custom != "" {
		spec = custom
		if strings.HasPrefix(spec, ".") {
			var err error
			spec, err = filepath.Abs(spec)
			if err != nil {
				return Result{}, err
			}
		}
		cachePrefix = "custom"
	}
	cacheKey := toolCacheKey(cachePrefix, spec)
	if cacheRoot != "" {
		if bin := cachedBin(filepath.Join(cacheRoot, cacheKey)); bin != "" {
			return checked(opts.Context, bin, "cache")
		}
	}
	if opts.Offline || opts.Mode == "ci" || os.Getenv("WAYPOST_NO_AUTO_DOWNLOAD") == "1" {
		// Keep the previous keyed cache usable when upgrades are disabled.
		if custom == "" && cacheRoot != "" {
			key := toolCacheKey(MinSupportedVersion, Binary+"@"+MinSupportedVersion)
			if bin := cachedBin(filepath.Join(cacheRoot, key)); bin != "" {
				return checked(opts.Context, bin, "cache")
			}
		}
		return Result{}, fmt.Errorf("%w (automatic installation disabled)", ErrNotFound)
	}
	if cacheRoot == "" {
		return Result{}, fmt.Errorf("%w: set WAYPOST_CACHE_DIR to choose a cache directory", ErrNotFound)
	}
	return install(opts, cacheRoot, cacheKey, spec)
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

func install(opts Options, cache, cacheKey, spec string) (Result, error) {
	npm, err := exec.LookPath("npm")
	if err != nil {
		return Result{}, fmt.Errorf("%w: npm is required to install it", ErrNotFound)
	}
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return Result{}, err
	}
	lock, err := repowrite.AcquireFileLock(filepath.Join(cache, cacheKey+".lock"))
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()

	dest := filepath.Join(cache, cacheKey)
	if bin := cachedBin(dest); bin != "" {
		return checked(opts.Context, bin, "cache")
	}
	stage, err := os.MkdirTemp(cache, "."+cacheKey+"-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(stage)
	parent := opts.Context
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	args := []string{"install", "--prefix", stage, "--no-audit", "--no-fund", "--ignore-scripts", "--global=false", "--install-links", "--", spec}
	if err := run(ctx, stage, nil, npm, args...); err != nil {
		return Result{}, fmt.Errorf("install waypost-ui with npm: %w", err)
	}
	bin := cachedBin(stage)
	if bin == "" {
		return Result{}, fmt.Errorf("%w after npm install", ErrNotFound)
	}
	result, err := checked(ctx, bin, "installed")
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

func run(ctx context.Context, dir string, stdout io.Writer, bin string, args ...string) error {
	if runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(bin), ".cmd") {
		// npm and the waypost-ui package both supply Node entrypoints.
		var script string
		switch strings.ToLower(filepath.Base(bin)) {
		case "npm.cmd":
			script = filepath.Join(filepath.Dir(bin), "node_modules", "npm", "bin", "npm-cli.js")
		case "waypost-ui.cmd":
			modules := filepath.Join(filepath.Dir(bin), "node_modules")
			if filepath.Base(filepath.Dir(bin)) == ".bin" {
				modules = filepath.Dir(filepath.Dir(bin))
			}
			script = filepath.Join(modules, Binary, "dist", "cli.js")
		default:
			return fmt.Errorf("unsupported Node command shim %q", bin)
		}
		bin, args = "node", append([]string{script}, args...)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdout = stdout
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	return cmd.Run()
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
