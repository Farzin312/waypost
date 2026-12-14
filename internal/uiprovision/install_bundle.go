package uiprovision

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/Farzin312/waypost/packages/ui"
)

var bundleCacheKey = sync.OnceValues(func() (string, error) {
	return sourceCacheKey(ui.Source)
})

func sourceCacheKey(source fs.FS) (string, error) {
	hash := sha256.New()
	err := fs.WalkDir(source, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := fs.ReadFile(source, path)
		if err != nil {
			return err
		}
		// Length prefixes keep file names and contents unambiguous in the digest.
		fmt.Fprintf(hash, "%d:%s%d:", len(path), path, len(data))
		hash.Write(data)
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("hash bundled waypost-ui: %w", err)
	}
	return fmt.Sprintf("bundle-%s-%x", PinnedVersion, hash.Sum(nil)), nil
}

func installBundle(ctx context.Context, stage, npm string) error {
	modules := filepath.Join(stage, "node_modules")
	source := filepath.Join(modules, Binary)
	if err := os.CopyFS(source, ui.Source); err != nil {
		return fmt.Errorf("unpack bundled waypost-ui: %w", err)
	}
	if err := run(ctx, source, nil, npm, "--prefix", source, "ci", "--include=dev", "--ignore-scripts", "--no-audit", "--no-fund", "--global=false"); err != nil {
		return fmt.Errorf("npm ci for waypost-ui: %w", err)
	}
	if err := run(ctx, source, nil, npm, "--prefix", source, "run", "build", "--ignore-scripts"); err != nil {
		return fmt.Errorf("npm run build for waypost-ui: %w", err)
	}
	if err := exposeBundleBinary(filepath.Join(modules, ".bin")); err != nil {
		return fmt.Errorf("expose built waypost-ui: %w", err)
	}
	return nil
}

func exposeBundleBinary(binDir string) error {
	if err := os.Mkdir(binDir, 0o700); err != nil {
		return err
	}
	target := filepath.Join("..", Binary, "dist", "cli.js")
	bin := filepath.Join(binDir, Binary)
	if runtime.GOOS == "windows" {
		// Keep the shim relative so it also works after the staging directory moves.
		return os.WriteFile(bin+".cmd", []byte("@echo off\r\nnode \"%~dp0"+target+"\" %*\r\n"), 0o644)
	}
	return os.Symlink(target, bin)
}
