package outdated

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/lockfile"
)

func TestOfflineInspectsEffectivePolicyAndPinsWithoutTools(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir) // Isolate the separate shadowed-binary probe.
	writeFixture(t, dir, config.ConfigFileName, `schema_version: '1'
extends: 'builtin:base@1.1.0'
rules:
  - {id: old-rule, kind: crutch, summary: Review this rule, review_after: '2025-03-31'}
  - {id: today, kind: crutch, summary: Review today, review_after: '2025-04-01'}
  - {id: keep, kind: invariant, summary: Permanent rule, review_after: '2025-03-01'}
skills:
  - {id: old-skill, kind: crutch, source: 'https://example.test/skill', review_after: '2025-03-31'}
agents:
  - {id: old-agent, kind: crutch, purpose: context-isolation, review_after: '2025-03-31'}
  - {id: future, kind: crutch, purpose: context-isolation, review_after: '2025-04-02'}
pins:
  - {id: contracts, producer: org/contracts, consumer: org/app, artifact: contracts, version: '1.0.0'}
`)
	writeFixture(t, dir, "go.mod", "module example.test/app\n")
	writeFixture(t, dir, "package.json", `{"dependencies":{"contracts":"1.2.0"}}`)
	writeFixture(t, dir, "pyproject.toml", "[project]\n")
	writeFixture(t, dir, "ui/contract.v1.yaml", "{}")
	now := time.Date(2025, time.March, 31, 20, 15, 0, 0, time.FixedZone("west", -5*60*60))
	report, err := inspect(dir, true, now, func(dir, name string, args ...string) ([]byte, []byte, error) {
		t.Fatalf("offline invoked %s %v", name, args)
		return nil, nil, nil
	})
	if err != nil || !report.Offline || report.SchemaVersion != "1" {
		t.Fatalf("report: %+v, %v", report, err)
	}
	if !slices.Equal(report.StalePresets, []StalePreset{{"builtin:base@1.1.0", "builtin:base@1.7.0"}}) {
		t.Errorf("stale presets: %+v", report.StalePresets)
	}
	want := []Crutch{{"rule", "old-rule", "2025-03-31"}, {"skill", "old-skill", "2025-03-31"}, {"agent", "old-agent", "2025-03-31"}}
	if !slices.Equal(report.ExpiredCrutches, want) {
		t.Errorf("expired crutches: %+v, want %+v", report.ExpiredCrutches, want)
	}
	due := []Crutch{{"rule", "today", "2025-04-01"}, {"agent", "future", "2025-04-02"}}
	if !slices.Equal(report.ExpiringCrutches, due) || report.SupersededDefinitions != nil {
		t.Errorf("expiring crutches: %+v, want %+v; superseded: %+v", report.ExpiringCrutches, due, report.SupersededDefinitions)
	}
	if len(report.PinNotes) != 1 || report.PinNotes[0].Status != "drift" || report.PinNotes[0].Observed != "1.2.0" {
		t.Errorf("pin notes: %+v", report.PinNotes)
	}
	if len(report.OutdatedPackages) != 0 || len(report.ToolNotes) != 0 {
		t.Errorf("unexpected tool results: %+v", report)
	}
}

func TestNativeParsersFilterAndClassify(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		parse       func([]byte) ([]Package, error)
		want        []Package
	}{
		{"go", `{"Path":"example.test/root","Main":true,"Update":{"Version":"v9.0.0"}}
{"Path":"example.test/direct","Version":"v1.2.3","Update":{"Version":"v1.3.0"}}
{"Path":"example.test/transitive","Version":"v0.0.1","Indirect":true,"Update":{"Version":"v1.0.0"}}
{"Path":"example.test/current","Version":"v1.0.0"}`, parseGo,
			[]Package{{"gomod", "example.test/direct", "v1.2.3", "v1.3.0", "minor"}}},
		{"npm", `{"@scope/dep":{"current":"1.2.3","wanted":"1.2.3","latest":"2.0.0"}}`, parseNPM,
			[]Package{{"npm", "@scope/dep", "1.2.3", "2.0.0", "major"}}},
		{"pip", `[{"name":"first","version":"1.1.1","latest_version":"1.1.2","latest_filetype":"wheel"},
{"name":"second","version":"2026.1","latest_version":"2026.2"}]`, parsePip,
			[]Package{{"pip", "first", "1.1.1", "1.1.2", "patch"}, {"pip", "second", "2026.1", "2026.2", "unknown"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			packages, err := tc.parse([]byte(tc.input))
			if err != nil || !slices.Equal(packages, tc.want) {
				t.Fatalf("packages: %+v, %v; want %+v", packages, err, tc.want)
			}
			if _, err := tc.parse([]byte(`{"bad":`)); err == nil {
				t.Fatal("malformed JSON accepted")
			}
		})
	}
	if _, err := parseNPM([]byte(`{"error":{"code":"EACCES","summary":"permissions"}}`)); err == nil {
		t.Fatal("npm error JSON accepted as a dependency update")
	}
}

func TestNPMWorkspaceUpdates(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	writeFixture(t, dir, "package.json", "{}")
	raw := `{
		"shared":[
			{"current":"2.0.0","latest":"2.0.1","dependent":"web"},
			{"current":"1.0.0","latest":"2.0.1","dependent":"app"},
			{"current":"2.0.0","latest":"2.0.1","dependent":"docs"}
		],
		"@scope/missing":{"wanted":"1.2.0","latest":"1.3.0"}
	}`
	report, err := inspect(dir, false, time.Now(), func(_, _ string, _ ...string) ([]byte, []byte, error) {
		return []byte(raw), nil, nil
	})
	want := []Package{
		{"npm", "@scope/missing", "", "1.3.0", "unknown"},
		{"npm", "shared", "1.0.0", "2.0.1", "major"},
		{"npm", "shared", "2.0.0", "2.0.1", "patch"},
	}
	if err != nil || !slices.Equal(report.OutdatedPackages, want) {
		t.Fatalf("report: %+v, %v; want %+v", report, err, want)
	}
}

func TestNPMRejectsInvalidWorkspaceEntries(t *testing.T) {
	for _, raw := range []string{
		`null`, `[]`, `{"pkg":[]}`, `{"pkg":null}`, `{"pkg":[null]}`,
		`{"":[{"latest":"1.0.0"}]}`, `{"pkg":[{"latest":"1.0.0"},{"current":"1.0.0"}]}`,
		`{"pkg":[{"latest":"1.0.0"},false]}`, `{"pkg":[{"error":{"code":"EACCES"}}]}`,
	} {
		if got, err := parseNPM([]byte(raw)); err == nil || len(got) != 0 {
			t.Errorf("accepted %s: %+v, %v", raw, got, err)
		}
	}
}

func TestSemverUpdateKinds(t *testing.T) {
	for _, tc := range []struct{ before, after, want string }{
		{"1.9.9", "1.10.0", "minor"}, {"v9.0.0", "v10.0.0", "major"},
		{"1.2.3-rc.9", "1.2.3-rc.10", "patch"}, {"1.2.3-rc.1", "1.2.3", "patch"},
		{"1.2.3", "1.2.3+build", "unknown"}, {"1.2.3", "1.2.3-rc.1", "unknown"},
		{"1.2.3-rc.01", "1.2.3", "unknown"}, {"01.2.3", "1.2.4", "unknown"},
		{"1.2", "1.3", "unknown"}, {"", "2.0.0", "unknown"},
	} {
		if got := updateKind(tc.before, tc.after); got != tc.want {
			t.Errorf("%s -> %s = %s, want %s", tc.before, tc.after, got, tc.want)
		}
	}
}

func TestNativeChecksKeepPartialResultsAndSkipUnavailablePip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for _, name := range []string{"go.mod", "package.json", "requirements.txt", "ui/contract.v1.yaml"} {
		writeFixture(t, dir, name, "{}")
	}
	wantArgs := map[string][]string{
		"go": {"list", "-m", "-u", "-json", "all"}, "npm": {"outdated", "--json"},
		"python3": {"-I", "-m", "pip", "list", "--outdated", "--format", "json"}, "waypost-ui": {"--version"},
	}
	var calls []string
	report, err := inspect(dir, false, time.Now(), func(cwd, tool string, args ...string) ([]byte, []byte, error) {
		calls = append(calls, tool)
		if cwd != dir || !slices.Equal(args, wantArgs[tool]) {
			t.Fatalf("unexpected command in %s: %s %v", cwd, tool, args)
		}
		switch tool {
		case "go":
			return nil, []byte("module proxy unavailable"), errors.New("exit status 1")
		case "npm":
			return []byte(`{"z":{"current":"1.0.0","latest":"1.1.0"},"a":{"current":"1.0.0","latest":"1.0.1"}}`), nil, nil
		case "python3":
			return nil, []byte("/path/python3: No module named pip\n"), errors.New("exit status 1")
		case "waypost-ui":
			return nil, nil, exec.ErrNotFound
		default:
			t.Fatalf("unknown tool %s", tool)
			return nil, nil, nil
		}
	})
	if err == nil || !strings.Contains(err.Error(), "module proxy unavailable") ||
		!slices.Equal(calls, []string{"go", "npm", "python3", "waypost-ui"}) {
		t.Fatalf("calls: %v, error: %v", calls, err)
	}
	if len(report.OutdatedPackages) != 2 || report.OutdatedPackages[0].Name != "a" ||
		!slices.Equal(report.ToolNotes, []ToolNote{{"python3", "pip is unavailable for python3"}}) {
		t.Fatalf("partial report: %+v", report)
	}
}

func TestFloatingPresetIsJudgedByItsLock(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	run := func() (*Report, error) { return inspect(dir, true, time.Now(), nil) }
	writeFixture(t, dir, config.ConfigFileName, "schema_version: '1'\nextends: builtin:base@latest\n")
	if report, err := run(); err != nil || len(report.StalePresets) != 0 {
		t.Fatalf("missing lock: %+v, %v", report, err)
	}
	old, err := config.Load(dir, config.LoadOptions{Mode: "ci", Offline: true, PinnedBuiltins: map[string]string{"builtin:base": "builtin:base@1.1.0"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockfile.Write(dir, lockfile.Generate(old)); err != nil {
		t.Fatal(err)
	}
	report, err := run()
	if err != nil || !slices.Equal(report.StalePresets, []StalePreset{{"builtin:base@1.1.0", "builtin:base@1.7.0"}}) {
		t.Fatalf("locked at 1.1.0: %+v, %v", report, err)
	}
	valid, err := os.ReadFile(filepath.Join(dir, lockfile.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	head, _, _ := strings.Cut(string(valid), "chain:")
	for name, raw := range map[string]string{
		"malformed": "lock: [", "empty object": "{}", "null": "null",
		"other version": strings.Replace(string(valid), "version: 1.1.0", "version: 1.0.0", 1),
		"no version":    strings.Replace(string(valid), "version: 1.1.0", "version: ''", 1),
		"no anchor":     head,
		"no digest":     strings.Replace(string(valid), "config_sha256: ", "config_sha256: x", 1),
	} {
		writeFixture(t, dir, lockfile.LockFileName, raw)
		if report, err := run(); err == nil || !strings.Contains(err.Error(), lockfile.LockFileName) {
			t.Errorf("%s lock: %+v, %v", name, report, err)
		}
	}
}

func writeFixture(t *testing.T, dir, rel, raw string) {
	t.Helper()
	name := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestOutdatedPipIgnoresRepositoryModule(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is unavailable")
	}
	t.Setenv("PATH", filepath.Dir(python))
	dir := t.TempDir()
	writeFixture(t, dir, "requirements.txt", "")
	writeFixture(t, dir, "pip.py", "# Deliberately empty local module.\n")
	t.Setenv("PYTHONPATH", dir)
	report, err := inspect(dir, false, time.Now(), func(cwd, name string, args ...string) ([]byte, []byte, error) {
		if name != "python3" || !slices.Equal(args, []string{"-I", "-m", "pip", "list", "--outdated", "--format", "json"}) {
			t.Fatalf("unexpected package check: %s %v", name, args)
		}
		// Probe import resolution using the command's interpreter flags without accessing the network.
		probe := append(slices.Clone(args[:1]), "-c", "import importlib.util, pathlib; spec = importlib.util.find_spec('pip'); assert spec is None or pathlib.Path(spec.origin).resolve() != pathlib.Path('pip.py').resolve()")
		stdout, stderr, err := runTool(cwd, name, probe...)
		if err != nil {
			t.Fatalf("pip import probe: %s%s (%v)", stdout, stderr, err)
		}
		return []byte("[]"), nil, nil
	})
	if err != nil || len(report.ToolNotes) != 0 {
		t.Fatalf("isolated pip check: %+v, %v", report, err)
	}
}

func TestOfflineSkipsRelativeWaypostOnPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixture")
	}
	repo, bin := t.TempDir(), t.TempDir()
	t.Chdir(repo)
	for _, dir := range []string{repo, filepath.Join(repo, "relative"), bin} {
		writeFixture(t, dir, "waypost", "")
		if err := os.Chmod(filepath.Join(dir, "waypost"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", strings.Join([]string{"", ".", "relative", bin}, string(os.PathListSeparator)))
	report, err := inspect(repo, true, time.Now(), func(_ string, name string, args ...string) ([]byte, []byte, error) {
		t.Fatalf("unexpected version probe: %s %v", name, args)
		return nil, nil, nil
	})
	if err != nil || len(report.ToolNotes) != 0 {
		t.Fatalf("offline inspection: %+v, %v", report, err)
	}
}

func TestOutdatedReportsShadowedWaypostEvenOffline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixture")
	}
	older, newer := t.TempDir(), t.TempDir()
	for _, dir := range []string{older, newer} {
		path := filepath.Join(dir, "waypost")
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", newer+string(os.PathListSeparator)+older)
	report, err := inspect(t.TempDir(), true, time.Now(), func(_ string, bin string, args ...string) ([]byte, []byte, error) {
		if len(args) != 1 || args[0] != "--version" {
			t.Fatalf("unexpected offline tool command %s %v", bin, args)
		}
		if filepath.Dir(bin) == older {
			return []byte("waypost v0.3.0"), nil, nil
		}
		return []byte("waypost 0.4.0 (commit example)"), nil, nil
	})
	if err != nil || len(report.ToolNotes) != 1 || !strings.Contains(report.ToolNotes[0].Detail, older) ||
		!strings.Contains(report.ToolNotes[0].Detail, "v0.3.0") {
		t.Fatalf("shadowed binary: %+v, %v", report, err)
	}
}
