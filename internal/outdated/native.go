package outdated

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/pins"
	"github.com/Farzin312/waypost/internal/repoview"
)

const toolTimeout = 20 * time.Second

type toolRunner func(dir, name string, args ...string) (stdout, stderr []byte, err error)

func runTool(dir, name string, args ...string) ([]byte, []byte, error) {
	timeout := toolTimeout
	if filepath.IsAbs(name) && len(args) == 1 && args[0] == "--version" {
		timeout = 2 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if ctx.Err() != nil {
		err = fmt.Errorf("timed out after %s: %w", timeout, ctx.Err())
	}
	return stdout, stderr.Bytes(), err
}

type nativeCheck struct {
	tool      string
	args      []string
	parse     func([]byte) ([]Package, error)
	parseExit int
}

func nativeChecks(view *repoview.View) []nativeCheck {
	var checks []nativeCheck
	if view.Files["go.mod"].Regular() {
		checks = append(checks, nativeCheck{tool: "go", args: []string{"list", "-m", "-u", "-json", "all"}, parse: parseGo})
	}
	if view.Files["package.json"].Regular() {
		checks = append(checks, nativeCheck{tool: "npm", args: []string{"outdated", "--json"}, parse: parseNPM, parseExit: 1})
	}
	if view.Files["pyproject.toml"].Regular() || view.Files["requirements.txt"].Regular() {
		checks = append(checks, nativeCheck{tool: "python3", args: []string{"-I", "-m", "pip", "list", "--outdated", "--format", "json"}, parse: parsePip})
	}
	if view.Files["ui/contract.v1.yaml"].Regular() {
		checks = append(checks, nativeCheck{tool: "waypost-ui", args: []string{"--version"}})
	}
	return checks
}

func (c nativeCheck) run(dir string, runner toolRunner) ([]Package, string, error) {
	stdout, stderr, err := runner(dir, c.tool, c.args...)
	if errors.Is(err, exec.ErrNotFound) {
		if c.parse == nil {
			return nil, "", nil
		}
		return nil, "executable unavailable on PATH", nil
	}
	if err != nil && c.tool == "python3" && bytes.Contains(stderr, []byte("No module named pip")) {
		return nil, "pip is unavailable for python3", nil
	}
	var exit *exec.ExitError
	if err != nil && !(c.parseExit != 0 && errors.As(err, &exit) && exit.ExitCode() == c.parseExit) {
		if len(bytes.TrimSpace(stderr)) != 0 {
			err = fmt.Errorf("%w (%s)", err, strings.TrimSpace(string(stderr)))
		}
		return nil, "", fmt.Errorf("%s %s: %w", c.tool, strings.Join(c.args, " "), err)
	}
	if c.parse == nil {
		return nil, strings.TrimSpace(string(stdout)), nil
	}
	packages, parseErr := c.parse(stdout)
	if parseErr != nil {
		return nil, "", fmt.Errorf("%s %s output: %w", c.tool, strings.Join(c.args, " "), parseErr)
	}
	return packages, "", nil
}

func parseGo(raw []byte) ([]Package, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var packages []Package
	for {
		var module struct {
			Path, Version  string
			Main, Indirect bool
			Update         *struct{ Version string }
		}
		err := dec.Decode(&module)
		if errors.Is(err, io.EOF) {
			return packages, nil
		}
		if err != nil {
			return nil, err
		}
		if module.Main || module.Indirect || module.Update == nil {
			continue
		}
		if module.Path == "" || module.Update.Version == "" {
			return nil, errors.New("module update is missing its path or version")
		}
		packages = append(packages, packageUpdate("gomod", module.Path, module.Version, module.Update.Version))
	}
}

func parseNPM(raw []byte) ([]Package, error) {
	var updates map[string]json.RawMessage
	if err := json.Unmarshal(raw, &updates); err != nil {
		return nil, err
	}
	if updates == nil {
		return nil, errors.New("expected a JSON object")
	}
	var packages []Package
	// npm emits an object for one dependent and an array for multiple dependents.
	type version struct{ Current, Latest string }
	for name, entry := range updates {
		var versions []version
		if entry[0] == '[' {
			if err := json.Unmarshal(entry, &versions); err != nil {
				return nil, fmt.Errorf("entry %q: %w", name, err)
			}
		} else {
			var single version
			if err := json.Unmarshal(entry, &single); err != nil {
				return nil, fmt.Errorf("entry %q: %w", name, err)
			}
			versions = []version{single}
		}
		if name == "" || len(versions) == 0 {
			return nil, fmt.Errorf("entry %q is missing a package name or update", name)
		}
		for _, update := range versions {
			if update.Latest == "" {
				return nil, fmt.Errorf("entry %q is missing a latest version", name)
			}
			packages = append(packages, packageUpdate("npm", name, update.Current, update.Latest))
		}
	}
	return packages, nil
}

func parsePip(raw []byte) ([]Package, error) {
	var updates []struct {
		Name          string `json:"name"`
		Version       string `json:"version"`
		LatestVersion string `json:"latest_version"`
	}
	if err := json.Unmarshal(raw, &updates); err != nil {
		return nil, err
	}
	if updates == nil {
		return nil, errors.New("expected a JSON array")
	}
	var packages []Package
	for _, update := range updates {
		if update.Name == "" || update.LatestVersion == "" {
			return nil, errors.New("entry is missing its package name or latest version")
		}
		packages = append(packages, packageUpdate("pip", update.Name, update.Version, update.LatestVersion))
	}
	return packages, nil
}

const identifiers = `[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*`

var semver = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)(?:-(` + identifiers + `))?(?:\+` + identifiers + `)?$`)

func packageUpdate(ecosystem, name, current, latest string) Package {
	return Package{Ecosystem: ecosystem, Name: name, Current: current, Latest: latest, Kind: updateKind(current, latest)}
}

func updateKind(current, latest string) string {
	current, latest = strings.TrimPrefix(current, "v"), strings.TrimPrefix(latest, "v")
	before, after := semverParts(current), semverParts(latest)
	if before == nil || after == nil || pins.CompareVersion(current, latest) >= 0 {
		return "unknown"
	}
	if before[1] != after[1] {
		return "major"
	}
	if before[2] != after[2] {
		return "minor"
	}
	// A newer prerelease or a stable release at the same core version has patch scope.
	return "patch"
}

func semverParts(version string) []string {
	parts := semver.FindStringSubmatch(version)
	if parts != nil {
		for id := range strings.SplitSeq(parts[3], ".") {
			if len(id) > 1 && id[0] == '0' && strings.Trim(id, "0123456789") == "" {
				return nil
			}
		}
	}
	return parts
}
