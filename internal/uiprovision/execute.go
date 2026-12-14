package uiprovision

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Execute passes arguments directly to the companion. Resolve npm's Windows
// shim to its Node entry point so arbitrary user arguments never need a shell.
func Execute(ctx context.Context, result Result, dir string, stdout, stderr io.Writer, args ...string) error {
	bin := result.Path
	if runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(bin), ".cmd") {
		bin, args = "node", append([]string{windowsUIEntry(bin)}, args...)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	var diagnostics commandDiagnostics
	if stderr == nil {
		stderr = &diagnostics
	}
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, stdout, stderr
	return runCommand(ctx, cmd, &diagnostics)
}

func run(ctx context.Context, dir string, stdout io.Writer, bin string, args ...string) error {
	if runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(bin), ".cmd") {
		var script string
		switch strings.ToLower(filepath.Base(bin)) {
		case "npm.cmd":
			script = filepath.Join(filepath.Dir(bin), "node_modules", "npm", "bin", "npm-cli.js")
		case "waypost-ui.cmd":
			script = windowsUIEntry(bin)
		default:
			return fmt.Errorf("unsupported Node command shim %q", bin)
		}
		bin, args = "node", append([]string{script}, args...)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	var diagnostics commandDiagnostics
	if stdout == nil {
		stdout = &diagnostics
	}
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, stdout, &diagnostics
	return runCommand(ctx, cmd, &diagnostics)
}

func windowsUIEntry(bin string) string {
	dir := filepath.Dir(bin)
	modules := filepath.Join(dir, "node_modules")
	if filepath.Base(dir) == ".bin" {
		modules = filepath.Dir(dir)
	}
	return filepath.Join(modules, Binary, "dist", "cli.js")
}

func runCommand(ctx context.Context, cmd *exec.Cmd, diagnostics *commandDiagnostics) error {
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		err = fmt.Errorf("%w (%v)", ctxErr, err)
	}
	if output := strings.TrimSpace(diagnostics.String()); output != "" {
		return fmt.Errorf("%w: %s", err, output)
	}
	return err
}

type commandDiagnostics struct{ strings.Builder }

func (b *commandDiagnostics) Write(data []byte) (int, error) {
	const limit = 4096
	_, _ = b.Builder.Write(data[:min(len(data), limit-b.Len())])
	return len(data), nil
}
