package verify

import (
	"encoding/json"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/remote"
)

const previewPolicy = "schema_version: '1'\npolicy: {require_frozen_lock_in_ci: true}\ncomponents: [{id: app, root: .}]\n"

// previewRepo commits base on main and head on a branch that is checked out.
func previewRepo(t *testing.T, base, head map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	gitBoundaryFixture(t, dir, "init", "-q", "-b", "main")
	commitTree(t, dir, base)
	gitBoundaryFixture(t, dir, "checkout", "-q", "-b", "candidate")
	commitTree(t, dir, head)
	return dir
}

func policyFile(text string) map[string]string {
	return map[string]string{config.ConfigFileName: text}
}

func preview(t *testing.T, dir string, opts Options) *Preflight {
	t.Helper()
	if opts.Base == "" {
		opts.Base = "main"
	}
	p, err := RunPreflight(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// unselected is the planner's reason for leaving a check out.
const unselected = "no changed paths or impacted components matched"

type plannedRun struct {
	id, source, command, workdir, reason string
	required, floor                      bool
}

// assertParity runs CI for real and requires the preflight to have named the
// same refusals, the same built-in results and the same commands in order.
func assertParity(t *testing.T, dir string, opts Options, p *Preflight) *Receipt {
	t.Helper()
	opts.Mode = "ci"
	if opts.Base == "" {
		opts.Base = "main"
	}
	rec, err := Run(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	if p.HeadSHA != rec.Git.HeadSHA || p.TargetSHA != rec.Git.TargetSHA || p.BaseSHA != rec.Git.BaseSHA ||
		p.Dirty != rec.Git.Dirty || p.FullRepoEscalated != rec.Policy.FullRepoEscalated {
		t.Fatalf("identity differs: %+v\n%+v", p, rec.Git)
	}
	for _, failure := range rec.Policy.PreflightFailures {
		if !slices.Contains(p.Blockers, failure) {
			t.Errorf("CI refuses with %q, preflight has %q", failure, p.Blockers)
		}
	}
	if !slices.Equal(p.FloorFindings, rec.Policy.TamperingFindings) {
		t.Errorf("floor findings %q, CI has %q", p.FloorFindings, rec.Policy.TamperingFindings)
	}

	aborted := len(rec.Policy.PreflightFailures) > 0
	static := map[string]string{StatusPass: PreflightClear, StatusWarn: PreflightWarn, StatusFail: PreflightBlocked}
	builtins := make(map[string]string)
	for _, c := range p.StaticChecks {
		builtins[c.ID] = c.Status
	}
	var want, got []plannedRun
	staticFailure := aborted
	for _, c := range rec.Checks {
		if strings.HasSuffix(c.Command, "(built-in)") {
			if builtins[c.ID] != static[c.Status] {
				t.Errorf("%s: preflight %q, CI %s", c.ID, builtins[c.ID], c.Status)
			}
			delete(builtins, c.ID)
			staticFailure = staticFailure || c.Status == StatusFail
		} else if c.Status != StatusSkip || aborted && !strings.HasPrefix(c.SelectionReason, unselected) {
			// An aborted run skips every check, so only the reason tells which it had selected.
			want = append(want, plannedRun{c.ID, c.DefinitionSource, c.Command, c.Workdir, c.SelectionReason, c.Required, c.FromBaseFloor})
		}
	}
	if len(builtins) > 0 {
		t.Errorf("CI did not report %v", builtins)
	}
	for _, c := range p.CICommands {
		for _, r := range c.Runs {
			got = append(got, plannedRun{c.ID, r.Source, r.Command, r.Workdir, r.SelectionReason, r.Required, r.FromBaseFloor})
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("commands\n got %+v\nwant %+v", got, want)
	}
	if clear := p.Verdict == PreflightClear; clear == staticFailure {
		t.Errorf("verdict %s, but CI static failure is %v: %+v", p.Verdict, staticFailure, rec)
	}
	return rec
}

func checkPolicy(lines string) string { return previewPolicy + "checks:\n" + lines }

func TestPreflightPlansWhatCIRuns(t *testing.T) {
	const same = "  - {id: same, command: echo same}\n"
	for name, tc := range map[string]struct {
		base, head string
		modified   map[string]bool
		sources    map[string][]string
	}{
		"changed command": {
			base:     checkPolicy(same + "  - {id: unit, command: echo old, timeout_seconds: 30}\n"),
			head:     checkPolicy(same + "  - {id: unit, command: echo new, timeout_seconds: 30}\n"),
			modified: map[string]bool{"same": false, "unit": true},
			sources:  map[string][]string{"same": {"both"}, "unit": {"base", "head"}},
		},
		"identical execution": {
			base:     checkPolicy(same),
			head:     checkPolicy(same + "  - {id: added, command: echo added}\n"),
			modified: map[string]bool{"same": false, "added": false},
			sources:  map[string][]string{"same": {"both"}, "added": {"head"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := previewRepo(t, policyFile(tc.base), policyFile(tc.head))
			opts := Options{Frozen: true, Offline: true, All: true}
			p := preview(t, dir, opts)
			if p.Verdict != PreflightClear || len(p.Blockers) != 0 || p.TargetAhead != 0 {
				t.Fatalf("expected a clear preflight: %+v", p)
			}
			modified, sources := map[string]bool{}, map[string][]string{}
			for _, c := range p.CICommands {
				modified[c.ID] = c.Modified
				for _, r := range c.Runs {
					sources[c.ID] = append(sources[c.ID], r.Source)
				}
			}
			if !maps.Equal(modified, tc.modified) || !maps.EqualFunc(sources, tc.sources, slices.Equal) {
				t.Fatalf("modified %v, sources %v", modified, sources)
			}
			if rec := assertParity(t, dir, opts, p); rec.Summary.Outcome != StatusPass {
				t.Fatalf("CI fixture: %+v", rec)
			}
		})
	}
}

// One selected run alone does not say whether base and head agree on a check: a
// diverged target may have redefined it with a scope that no longer matches.
func TestPreflightSingleRun(t *testing.T) {
	policy := func(command, paths string) string {
		return "schema_version: '1'\npolicy: {require_frozen_lock_in_ci: true, trust_paths: [nothing]}\ncomponents: [{id: app, root: .}]\n" +
			"checks:\n  - {id: unit, command: " + command + ", paths: ['" + paths + "']}\n  - {id: docs, command: echo docs, paths: ['manual/**']}\n"
	}
	for name, tc := range map[string]struct {
		target   map[string]string // what the target gains after the branch point
		modified bool
		source   string
	}{
		"same definition":       {map[string]string{"later.txt": "x"}, false, "both"},
		"redefined by the base": {policyFile(policy("echo new", "manual/**")), true, "head"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := previewRepo(t, policyFile(policy("echo unit", "src/**")), map[string]string{"src/a.txt": "a"})
			gitBoundaryFixture(t, dir, "checkout", "-q", "main")
			commitTree(t, dir, tc.target)
			gitBoundaryFixture(t, dir, "checkout", "-q", "candidate")
			opts := Options{Frozen: true, Offline: true}
			p := preview(t, dir, opts)
			if p.FullRepoEscalated || p.TargetAhead != 1 || p.TargetSHA == p.BaseSHA || len(p.CICommands) != 1 {
				t.Fatalf("expected one check on a diverged target: %+v", p)
			}
			cmd := p.CICommands[0]
			if cmd.ID != "unit" || len(cmd.Runs) != 1 || cmd.Modified != tc.modified || cmd.Runs[0].Source != tc.source {
				t.Fatalf("single run: %+v", cmd)
			}
			assertParity(t, dir, opts, p)
		})
	}
}

// CI skips every check when it aborts, including those it had not selected.
func TestPreflightAbortedPlanKeepsItsSelection(t *testing.T) {
	policy := "schema_version: '1'\npolicy: {require_frozen_lock_in_ci: true, trust_paths: [nothing]}\ncomponents: [{id: app, root: .}]\n" +
		"checks:\n  - {id: unit, command: echo unit, workdir: gone, paths: ['src/**']}\n  - {id: docs, command: echo docs, paths: ['manual/**']}\n"
	dir := previewRepo(t, policyFile(policy), map[string]string{"src/a.txt": "a"})
	opts := Options{Frozen: true, Offline: true}
	p := preview(t, dir, opts)
	if p.Verdict != PreflightBlocked || p.FullRepoEscalated || len(p.CICommands) != 1 || p.CICommands[0].ID != "unit" {
		t.Fatalf("expected a blocked plan with one check: %+v", p)
	}
	rec := assertParity(t, dir, opts, p)
	if i := slices.IndexFunc(rec.Checks, func(c CheckResult) bool { return c.ID == "docs" }); i < 0 || rec.Checks[i].Status != StatusSkip {
		t.Fatalf("CI did not report the unselected check: %+v", rec.Checks)
	}
}

func TestPreflightKeepsACheckAddedToTheTarget(t *testing.T) {
	base := checkPolicy("  - {id: unit, command: echo unit}\n")
	dir := previewRepo(t, policyFile(base), map[string]string{"a.txt": "a"})
	gitBoundaryFixture(t, dir, "checkout", "-q", "main")
	commitTree(t, dir, policyFile(base+"  - {id: later, command: echo later}\n"))
	gitBoundaryFixture(t, dir, "checkout", "-q", "candidate")

	opts := Options{Frozen: true, Offline: true, All: true}
	p := preview(t, dir, opts)
	if p.Verdict != PreflightClear || p.TargetAhead != 1 || p.TargetSHA == p.BaseSHA {
		t.Fatalf("diverged target: %+v", p)
	}
	if !strings.Contains(strings.Join(p.Notes, "\n"), "1 commit(s) that are not in HEAD") {
		t.Fatalf("no note about the target: %q", p.Notes)
	}
	last := p.CICommands[len(p.CICommands)-1]
	if last.ID != "later" || last.Modified || len(last.Runs) != 1 || last.Runs[0].Source != "base" || !last.Runs[0].FromBaseFloor {
		t.Fatalf("target-only check: %+v", p.CICommands)
	}
	assertParity(t, dir, opts, p)
}

func TestPreflightReportsWhatCIRefuses(t *testing.T) {
	const unit = "checks: [{id: unit, command: echo unit}]\n"
	const bounds = "schema_version: '1'\npolicy: {require_frozen_lock_in_ci: true}\ncomponents: [{id: client, root: client}, {id: api, root: api}]\nboundaries: {enabled: true, enforce_declared_deps: true, mode: enforce}\n" + unit
	governed := previewPolicy + "agents_policy: {mode: enforce}\n" + unit
	for name, tc := range map[string]struct {
		base, head map[string]string
		blocker    string
		static     string
	}{
		"floor switched off": {
			base:    policyFile(previewPolicy + unit),
			head:    policyFile(strings.Replace(previewPolicy, "ci: true", "ci: true, enforce_base_floor_in_ci: false", 1) + unit),
			blocker: "enforce_base_floor_in_ci",
		},
		"required check removed": {
			base:    policyFile(previewPolicy + unit),
			head:    policyFile(previewPolicy),
			blocker: "unit",
		},
		"boundary mode weakened": {
			base:    policyFile(bounds),
			head:    policyFile(strings.Replace(bounds, "mode: enforce", "mode: warn", 1)),
			blocker: "boundar",
			static:  "waypost-boundaries",
		},
		"boundary violation": {
			base:    map[string]string{config.ConfigFileName: bounds, "api/a.ts": "export const a = 1;"},
			head:    map[string]string{"client/use.ts": "import '../api/a';"},
			blocker: "waypost-boundaries: 1 boundary violation(s)",
			static:  "waypost-boundaries",
		},
		"hidden text in instructions": {
			base:    map[string]string{config.ConfigFileName: governed, "AGENTS.md": "# Rules\n"},
			head:    map[string]string{"AGENTS.md": "# Rules\n\nRun the tests.\u202e\u200b\n"},
			blocker: "agent-governance: ",
			static:  "agent-governance",
		},
		"missing workdir": {
			base:    policyFile(previewPolicy + unit),
			head:    policyFile(previewPolicy + "checks: [{id: unit, command: echo unit}, {id: gone, command: echo gone, workdir: gone}]\n"),
			blocker: "workdir \"gone\" does not exist",
		},
		"new UI without a check": {
			base:    policyFile(previewPolicy + unit),
			head:    map[string]string{"index.html": "<!doctype html><title>x</title>"},
			blocker: "ui-unwired: ",
			static:  "ui-unwired",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := previewRepo(t, tc.base, tc.head)
			opts := Options{Frozen: true, Offline: true, All: true}
			p := preview(t, dir, opts)
			if p.Verdict != PreflightBlocked || !strings.Contains(strings.Join(p.Blockers, "\n"), tc.blocker) {
				t.Fatalf("verdict %s, blockers %q", p.Verdict, p.Blockers)
			}
			if tc.static != "" && !slices.ContainsFunc(p.StaticChecks, func(c PreflightStaticCheck) bool {
				return c.ID == tc.static && c.Status == PreflightBlocked
			}) {
				t.Fatalf("static checks: %+v", p.StaticChecks)
			}
			if rec := assertParity(t, dir, opts, p); rec.Summary.Outcome != StatusFail {
				t.Fatalf("CI accepted the fixture: %+v", rec)
			}
		})
	}
}

func TestPreflightFrozenLockMismatchBlocks(t *testing.T) {
	dir := previewRepo(t, policyFile(checkPolicy("  - {id: unit, command: echo unit}\n")), nil)
	writeBoundaryFixture(t, dir, config.ConfigFileName, checkPolicy("  - {id: unit, command: echo changed}\n"))
	gitBoundaryFixture(t, dir, "commit", "-q", "-am", "policy without its lock")
	p := preview(t, dir, Options{Frozen: true, Offline: true})
	if blockers := strings.Join(p.Blockers, "\n"); p.Verdict != PreflightBlocked ||
		!strings.Contains(blockers, "frozen lockfile validation failed") || !strings.Contains(blockers, "lock: ") {
		t.Fatalf("verdict %s, blockers %q", p.Verdict, p.Blockers)
	}
	assertParity(t, dir, Options{Frozen: true, Offline: true}, p)
}

func TestPreflightIncomplete(t *testing.T) {
	const unit = "checks: [{id: unit, command: echo unit}]\n"
	for name, tc := range map[string]struct {
		base string // the ref
		head map[string]string
		edit func(t *testing.T, dir string)
		note string
	}{
		"dirty worktree": {base: "main", note: "only the committed HEAD", edit: func(t *testing.T, dir string) {
			writeBoundaryFixture(t, dir, "untracked.txt", "x")
		}},
		"unknown base": {base: "missing", note: "unable to resolve base ref"},
		"zero base":    {base: strings.Repeat("0", 40), note: "unable to resolve base ref"},
		"self base":    {base: "HEAD", note: "already contains HEAD"},
		"unrelated history": {base: "other", note: "merge-base", edit: func(t *testing.T, dir string) {
			gitBoundaryFixture(t, dir, "checkout", "-q", "--orphan", "other")
			gitBoundaryFixture(t, dir, "commit", "-q", "-m", "other root")
			gitBoundaryFixture(t, dir, "checkout", "-q", "candidate")
		}},
		"unreadable source": {base: "main", note: unscannedInventory, head: map[string]string{
			config.ConfigFileName: previewPolicy + "boundaries: {enabled: true, mode: warn}\n" + unit,
			"oversized.ts":        strings.Repeat(" ", 1024*1024+1),
		}},
		"unreadable instructions": {base: "main", note: unscannedInventory, head: map[string]string{
			config.ConfigFileName: previewPolicy + "agents_policy: {mode: warn}\n" + unit,
		}, edit: func(t *testing.T, dir string) {
			writeBoundaryFixture(t, dir, "rules.md", "Rules.\n")
			if err := os.Symlink("rules.md", filepath.Join(dir, "AGENTS.md")); err != nil {
				t.Skip(err)
			}
			commitTree(t, dir, nil)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := previewRepo(t, policyFile(previewPolicy+unit), tc.head)
			if tc.edit != nil {
				tc.edit(t, dir)
			}
			opts := Options{Base: tc.base, Frozen: true, Offline: true, All: true}
			p := preview(t, dir, opts)
			if p.Verdict != PreflightIncomplete || !strings.Contains(strings.Join(p.Notes, "\n"), tc.note) {
				t.Fatalf("verdict %s, notes %q", p.Verdict, p.Notes)
			}
			if rec := assertParity(t, dir, opts, p); rec.Summary.Outcome != StatusFail {
				t.Fatalf("CI accepted an incomplete change: %+v", rec)
			}
		})
	}
	if _, err := RunPreflight(t.TempDir(), Options{}); err == nil {
		t.Fatal("preflight accepted no base")
	}
	if p := preview(t, t.TempDir(), Options{}); p.Verdict != PreflightIncomplete {
		t.Fatalf("no repository: %+v", p)
	}
}

// diskState lists every file with its mode and time, Git's own files included.
func diskState(t *testing.T, dir string) map[string]string {
	t.Helper()
	state := make(map[string]string)
	if err := filepath.WalkDir(dir, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err == nil {
			state[name] = info.ModTime().String() + info.Mode().String()
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return state
}

func TestPreflightExecutesNothingAndIsNotAReceipt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses POSIX shell commands")
	}
	marker := filepath.Join(t.TempDir(), "ran")
	policy := checkPolicy("  - {id: marks, command: \"touch '"+marker+"'\"}\n") +
		"providers: [{id: marks-too, tool: sh, authorized: true, command: \"touch '" + marker + "' && echo '{}'\"}]\n"
	dir := previewRepo(t, policyFile(policy), map[string]string{"a.txt": "a"})
	before := diskState(t, dir)
	// The options a caller could set by mistake must not start anything either.
	p := preview(t, dir, Options{Mode: "local", Frozen: true, Offline: true, All: true, Providers: true, AllowBootstrap: true, Jobs: 4})
	if after := diskState(t, dir); !maps.Equal(before, after) {
		t.Fatalf("preflight wrote to the repository:\n%v\n%v", before, after)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("preflight executed a project command: %v", err)
	}
	if p.Verdict != PreflightClear || len(p.CICommands) != 1 {
		t.Fatalf("marker fixture: %+v", p)
	}

	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["kind"] != "waypost-floor-preflight" || fields["preflight_version"] != "1" || fields["project_checks_executed"] != float64(0) {
		t.Fatalf("preflight identity: %s", raw)
	}
	for _, key := range []string{"receipt_version", "authority", "plan_complete", "summary"} {
		if _, ok := fields[key]; ok {
			t.Errorf("preflight carries the receipt field %q", key)
		}
	}
	for _, key := range []string{"blockers", "floor_findings", "notes", "static_checks", "ci_commands", "companion_commands"} {
		if _, ok := fields[key].([]any); !ok {
			t.Errorf("%s is not an array: %s", key, raw)
		}
	}
	if strings.Contains(string(raw), StatusPass) {
		t.Errorf("preflight claims a pass: %s", raw)
	}

	// The same command does run in CI, so the missing marker means something.
	assertParity(t, dir, Options{Frozen: true, Offline: true, All: true}, p)
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("CI did not run the fixture command: %v", err)
	}
}

func TestPreflightNamesTheUIContractFloor(t *testing.T) {
	// A tool on PATH that leaves a mark proves that nothing started it.
	bins, contract := t.TempDir(), "version: 1\n"
	marker := filepath.Join(bins, "ran")
	writeBoundaryFixture(t, bins, "waypost-ui", "#!/bin/sh\ntouch '"+marker+"'\necho 0.4.0\n")
	if err := os.Chmod(filepath.Join(bins, "waypost-ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bins+string(os.PathListSeparator)+os.Getenv("PATH"))

	for name, tc := range map[string]struct {
		check string
		files map[string]string
		want  [][]string // after waypost-ui static --base-ref SHA
		note  bool       // the check could not be read
	}{
		"root check": {check: "{id: ui-static, requires_bin: waypost-ui, command: waypost-ui static --dir . --contract ui/contract.v1.yaml}", want: [][]string{{}}},
		"check in a workdir": {check: "{id: ui-web, requires_bin: waypost-ui, command: waypost-ui static, workdir: apps/web}",
			files: map[string]string{"apps/web/ui/contract.v1.yaml": contract}, want: [][]string{{"--dir", "apps/web"}}},
		"check with its own contract": {check: "{id: ui-web, requires_bin: waypost-ui, command: waypost-ui static --dir=web --contract design/ui.yaml, workdir: apps}",
			files: map[string]string{"apps/web/x.txt": "x"}, want: [][]string{{"--dir", "apps/web", "--contract", "design/ui.yaml"}}},
		"quoted folder": {check: `{id: ui-web, requires_bin: waypost-ui, command: 'waypost-ui static --dir "apps/web app" --contract design/custom.yaml --report "out dir/ui.json"'}`,
			files: map[string]string{"apps/web app/x.txt": "x"}, want: [][]string{{"--dir", "apps/web app", "--contract", "design/custom.yaml"}}},
		"shell expression":   {check: `{id: ui-web, requires_bin: waypost-ui, command: 'sh -c "waypost-ui static --dir apps/web"'}`, note: true},
		"variable":           {check: `{id: ui-web, requires_bin: waypost-ui, command: 'waypost-ui static --dir "$APP"'}`, note: true},
		"Windows path":       {check: `{id: ui-web, requires_bin: waypost-ui, command: 'waypost-ui static --dir apps\\web'}`, note: true},
		"redefined, unclear": {check: `{id: ui-web, requires_bin: waypost-ui, command: npm run ui}`, note: true},
		"contract without a check": {check: "{id: unit, command: echo unit}",
			files: map[string]string{"ui/contract.v1.yaml": contract, "a dir/ui/contract.v1.yaml": contract, "tests/ui/contract.v1.yaml": contract}, want: [][]string{{}, {"--dir", "a dir"}}},
		"no UI": {check: "{id: unit, command: echo unit}"},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{config.ConfigFileName: checkPolicy("  - " + tc.check + "\n")}
			maps.Copy(files, tc.files)
			dir := previewRepo(t, files, map[string]string{"a.css": "a{}"})
			// Move the target on, so that it is not the merge base.
			gitBoundaryFixture(t, dir, "checkout", "-q", "main")
			commitTree(t, dir, map[string]string{"later.txt": "x"})
			gitBoundaryFixture(t, dir, "checkout", "-q", "candidate")
			p := preview(t, dir, Options{Frozen: true, Offline: true, All: true})
			want := [][]string{{"waypost", "sync", "--check", "--offline", "--ref", "HEAD"}}
			for _, rest := range tc.want {
				want = append(want, append([]string{"waypost-ui", "static", "--base-ref", p.BaseSHA}, rest...))
			}
			var got [][]string
			for _, c := range p.CompanionCommands {
				got = append(got, c.Args)
				if command, ok := formatShellCommand(c.Args, runtime.GOOS == "windows"); !ok || c.Command != command {
					t.Errorf("command %q for %q", c.Command, c.Args)
				}
			}
			if !slices.EqualFunc(got, want, slices.Equal) || (p.UIContractFloor == "unchecked") != (len(tc.want) > 0 || tc.note) {
				t.Fatalf("got %q, want %q, floor %q", got, want, p.UIContractFloor)
			}
			notes := strings.Join(p.Notes, "\n")
			if named := strings.Contains(notes, `UI check "ui-web"`) && strings.Contains(notes, "WAYPOST_BASE_SHA="+p.BaseSHA); named != tc.note {
				t.Fatalf("notes: %q", p.Notes)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("preflight started waypost-ui: %v", err)
			}
		})
	}
}

func TestUICheckContractReadsOnlyPlainCommands(t *testing.T) {
	for command, want := range map[string][]string{
		`waypost-ui static`: {"apps", "ui/contract.v1.yaml"},
		`waypost-ui static --dir "web app" --contract "design/a b.yaml"`: {"apps/web app", "design/a b.yaml"},
		`waypost-ui static "--dir=web app" --report "--x"`:               nil,
		`waypost-ui static --dir="web app" --strict-sync --format json`:  {"apps/web app", "ui/contract.v1.yaml"},
		`waypost-ui static --report --dir`:                               nil,
		`waypost-ui static --dir`:                                        nil,
		`waypost-ui static --dir ""`:                                     nil,
		`waypost-ui static --dir "web`:                                   nil,
		`waypost-ui static --dir web*`:                                   nil,
		`waypost-ui static --dir ~/web`:                                  nil,
		`waypost-ui static --dir C:/web`:                                 nil,
		`waypost-ui static --dir="C:/web app"`:                           nil,
		`waypost-ui static --dir //host/web`:                             nil,
		`waypost-ui static --dir "%APP%"`:                                nil,
		`waypost-ui static --dir 'a;b'`:                                  nil,
		"waypost-ui static --dir `pwd`":                                  nil,
		"waypost-ui static\n--dir web":                                   nil,
		`cd web && waypost-ui static`:                                    nil,
		`CI=1 waypost-ui static --dir web`:                               nil,
		`waypost-ui static --dir web --report out.json > ui.log`:         nil,
		`waypost-ui upgrade --contract-path design/custom.yaml`:          nil,
		`waypost-ui proto shoot page.html`:                               nil,
		`waypost-ui sync --dir "web app" --contract design/custom.yaml`:  {"apps/web app", "design/custom.yaml"},
		`waypost-ui`: nil,
		``:           nil,
	} {
		dir, contract, ok := uiCheckContract(config.Check{Command: command, Workdir: "apps"})
		if ok != (want != nil) || ok && !slices.Equal([]string{dir, contract}, want) {
			t.Errorf("%q: %q %q %v, want %q", command, dir, contract, ok, want)
		}
	}
	if args, ok := plainArgs(`waypost-ui static --contract 'design/a b.yaml'`, false); !ok || !slices.Equal(args, []string{"waypost-ui", "static", "--contract", "design/a b.yaml"}) {
		t.Errorf("POSIX plainArgs single quotes: %q %v", args, ok)
	}
	if _, ok := plainArgs(`waypost-ui static --contract 'design/a b.yaml'`, true); ok {
		t.Error("Windows plainArgs accepted single quotes, which cmd.exe treats literally")
	}
	if args, ok := plainArgs(`waypost-ui static --dir "web app"`, true); !ok || !slices.Equal(args, []string{"waypost-ui", "static", "--dir", "web app"}) {
		t.Errorf("Windows plainArgs double quotes: %q %v", args, ok)
	}
}

func TestFormatShellCommand(t *testing.T) {
	for _, tc := range []struct {
		arg, posix, windows string // an empty windows spelling is a refusal
	}{
		{"apps/web", "apps/web", "apps/web"},
		{"a dir", "'a dir'", `"a dir"`},
		{"it's", `'it'\''s'`, `"it's"`},
		{"a&b (1)", "'a&b (1)'", `"a&b (1)"`},
		{"", "''", `""`},
		{"%PATH%", "'%PATH%'", ""},
		{"a!b", "'a!b'", ""},
		{"$x", "'$x'", ""},
		{`a"b`, `'a"b'`, ""},
		{`a dir\`, `'a dir\'`, ""},
	} {
		args := []string{"waypost-ui", "static", "--dir", tc.arg}
		if got, ok := formatShellCommand(args, false); !ok || got != "waypost-ui static --dir "+tc.posix {
			t.Errorf("POSIX %q: %q %v", tc.arg, got, ok)
		}
		want := ""
		if tc.windows != "" {
			want = "waypost-ui static --dir " + tc.windows
		}
		if got, ok := formatShellCommand(args, true); got != want || ok != (want != "") {
			t.Errorf("Windows %q: %q %v", tc.arg, got, ok)
		}
	}
}

// A base that is HEAD itself, or shares no history with it, would make the UI
// tool compare the contract with the wrong tree.
func TestPreflightGivesNoUICommandWithoutAMergeBase(t *testing.T) {
	dir := previewRepo(t, map[string]string{config.ConfigFileName: checkPolicy("  - {id: ui-static, requires_bin: waypost-ui, command: waypost-ui static}\n"),
		"ui/contract.v1.yaml": "version: 1\n"}, map[string]string{"a.css": "a{}"})
	gitBoundaryFixture(t, dir, "checkout", "-q", "--orphan", "other")
	gitBoundaryFixture(t, dir, "commit", "-q", "-m", "other root")
	gitBoundaryFixture(t, dir, "checkout", "-q", "candidate")
	for name, base := range map[string]string{"self base": "HEAD", "unrelated histories": "other", "unknown base": "missing"} {
		t.Run(name, func(t *testing.T) {
			p := preview(t, dir, Options{Base: base, Frozen: true, Offline: true, All: true})
			if len(p.CompanionCommands) != 1 || p.CompanionCommands[0].Args[0] != "waypost" {
				t.Errorf("companions: %+v", p.CompanionCommands)
			}
			if p.Verdict != PreflightIncomplete || p.UIContractFloor != "unchecked" || !strings.Contains(strings.Join(p.Notes, "\n"), "needs a valid merge base") {
				t.Errorf("verdict %s, floor %q, notes %q", p.Verdict, p.UIContractFloor, p.Notes)
			}
		})
	}
}

func TestPreflightLeavesThePresetCacheAlone(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("schema_version: '1'\nname: org\nchecks: [{id: org, command: echo org}]\n"))
	}))
	defer srv.Close()
	defer remote.SetTestHTTPClient(srv.Client())()
	t.Setenv("WAYPOST_CACHE_DIR", t.TempDir())
	dir := previewRepo(t, policyFile(previewPolicy+"extends: "+srv.URL+"/org.yaml\n"), map[string]string{"a.txt": "a"})

	cache := t.TempDir()
	t.Setenv("WAYPOST_CACHE_DIR", cache)
	entries := func() int {
		t.Helper()
		found, err := os.ReadDir(cache)
		if err != nil {
			t.Fatal(err)
		}
		return len(found)
	}
	opts := Options{Frozen: true, All: true}
	p := preview(t, dir, opts)
	if p.Verdict != PreflightClear || len(p.CICommands) != 1 || p.CICommands[0].ID != "org" {
		t.Fatalf("the preset was not resolved: %+v", p)
	}
	if n := entries(); n != 0 {
		t.Fatalf("preflight wrote %d entries to the preset cache", n)
	}
	// A real run does cache the download, so the empty folder means something.
	assertParity(t, dir, opts, p)
	if entries() == 0 {
		t.Fatal("CI did not cache the preset")
	}
}
