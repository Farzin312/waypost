package cleanup

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// one returns the only candidate of a report.
func (f fixture) one(opts Options) Candidate {
	f.Helper()
	r := f.evaluate(opts)
	if len(r.Candidates) != 1 {
		f.Fatalf("candidates: %+v", r.Candidates)
	}
	return r.Candidates[0]
}

func TestPolicyKeepsWhatItRestsOn(t *testing.T) {
	t.Parallel()
	const boundary = "boundaries:\n  enabled: true\n  rules:\n    - {id: wall, from: app, %s}\n"
	for name, tc := range map[string]struct{ policy, want, code, detail string }{
		"proof":             {"rules: [{id: contract, kind: invariant, summary: S, verified_by: {tests: [\"legacy/old/*.json\"]}}]\n", KeepAsEvidence, "policy_proof", "rule contract"},
		"proof elsewhere":   {"rules: [{id: contract, kind: invariant, summary: S, verified_by: {tests: [\"**/*.ts\"]}}]\n", SafeToPrune, "recoverable", ""},
		"check component":   {"checks: [{id: unit, command: make unit, components: [old]}]\n", AskOwner, "policy_binding", "check unit has component old"},
		"check path":        {"checks: [{id: unit, command: make unit, paths: [\"legacy/old/**\"]}]\n", AskOwner, "policy_binding", "legacy/old/**"},
		"check workdir":     {"checks: [{id: unit, command: make unit, workdir: legacy/old}]\n", AskOwner, "policy_binding", "runs in legacy/old"},
		"check command":     {"checks: [{id: unit, command: npm --prefix legacy/old test}]\n", AskOwner, "policy_binding", "runs a command"},
		"check for all":     {"checks: [{id: unit, command: make unit, paths: [\"**\"]}]\n", SafeToPrune, "recoverable", ""},
		"pin":               {"pins: [{id: api, producer: up, artifact: api.json, consumer: demo, paths: [legacy/old/data.json]}]\n", AskOwner, "policy_binding", "pin api"},
		"boundary target":   {strings.Replace(boundary, "%s", "deny_depends_on: [old]", 1), AskOwner, "policy_binding", "boundary rule wall"},
		"boundary disabled": {strings.Replace(strings.Replace(boundary, "%s", "deny_depends_on: [old]", 1), "enabled: true", "enabled: false", 1), SafeToPrune, "recoverable", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, lifecycleDue)
			f.write(".waypost.yaml", policy(lifecycleDue)+tc.policy)
			f.commit("policy")
			f.git("tag", "old-v1")
			for _, opts := range []Options{{ID: "old"}, {Path: "legacy/old"}} {
				c := f.one(opts)
				if c.Disposition != tc.want || !c.has(tc.code) || c.Disposition != SafeToPrune && suggests(c, "rm -r") {
					t.Fatalf("%+v: %s %+v %v", opts, c.Disposition, c.Reasons, c.Suggested)
				}
				for _, r := range c.Reasons {
					if r.Code == tc.code && !strings.Contains(r.Detail, tc.detail) {
						t.Fatalf("the binding is not named: %s", r.Detail)
					}
				}
			}
		})
	}
}

func TestPathAnswersLikeItsComponent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, lifecycleDue)
	f.write(".waypost.yaml", strings.Replace(policy(lifecycleDue), `paths: ["app/**"]`, `paths: ["app/**"], depends_on: [old]`, 1))
	f.commit("declared")
	f.git("tag", "old-v1")
	for _, rel := range []string{"legacy/old", "legacy/old/data.json"} {
		if c := f.one(Options{Path: rel}); c.Disposition != AskOwner || !c.has("declared_dependents") || c.recommended != KeepAsEvidence || suggests(c, "rm -r") {
			t.Fatalf("%s: %s %+v %v", rel, c.Disposition, c.Reasons, c.Suggested)
		}
	}
	f.write(".waypost.yaml", strings.Replace(policy(lifecycleDue), `paths: ["app/**"]`, `paths: ["app/**", "legacy/old/data.json"]`, 1))
	f.commit("shared")
	f.git("tag", "-f", "old-v1")
	component, folder := f.one(Options{ID: "old"}), f.one(Options{Path: "legacy/old"})
	if component.has("shared_files") != folder.has("shared_files") || folder.Disposition == SafeToPrune {
		t.Fatalf("component %+v, path %+v", component.Reasons, folder.Reasons)
	}
}

func TestStagedWorkIsUncommitted(t *testing.T) {
	t.Parallel()
	for name, stage := range map[string]func(f fixture){
		"staged edit": func(f fixture) {
			f.write("legacy/old/index.ts", "export const old = 2\n")
			f.git("add", "-A")
		},
		"staged edit, undone on disk": func(f fixture) {
			f.write("legacy/old/index.ts", "export const old = 2\n")
			f.git("add", "-A")
			f.write("legacy/old/index.ts", "export const old = 1\n")
		},
		"staged deletion":   func(f fixture) { f.git("rm", "-q", "legacy/old/data.json") },
		"unstaged deletion": func(f fixture) { _ = os.Remove(filepath.Join(f.dir, "legacy/old/data.json")) },
		"all removed":       func(f fixture) { f.git("rm", "-rq", "legacy/old") },
		"tag holds the staged edit": func(f fixture) {
			f.write("legacy/old/index.ts", "export const old = 2\n")
			f.commit("two")
			f.git("tag", "-f", "old-v1")
			f.write("legacy/old/index.ts", "export const old = 3\n")
			f.commit("three")
			f.git("tag", "-f", "old-v1")
			f.git("rm", "-q", "--cached", "legacy/old/index.ts")
			f.git("add", "-A")
			f.write("legacy/old/extra.txt", "x")
			f.git("add", "-A")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, lifecycleDue)
			f.git("tag", "old-v1")
			stage(f)
			c := f.want(AskOwner, "uncommitted")
			if c.Recovery.State == "verified" || len(c.Suggested) > 0 || c.recommended != KeepAsEvidence {
				t.Fatalf("recovery %+v, suggested %v, recommended %s", c.Recovery, c.Suggested, c.recommended)
			}
		})
	}
}

func TestBlockingRetirementNeedsItsDecisionToEnd(t *testing.T) {
	t.Parallel()
	const retirement = "retirements:\n  - {id: gone, retired: OldName, match: {literals: [OldName]}, mode: enforce, review_after: 2026-01-01%s}\n"
	f := newFixture(t, "{stage: active}")
	f.write(".waypost.yaml", policy("{stage: active}")+strings.Replace(retirement, "%s", "", 1))
	f.commit("no decision")
	if c := f.one(Options{}); c.Disposition != AskOwner || !c.has("decision_stands") || len(c.Suggested) > 0 || !strings.Contains(c.Reasons[1].Detail, "names no decision") {
		t.Fatalf("no decision: %s %+v %v", c.Disposition, c.Reasons, c.Suggested)
	}
	f.write(".waypost.yaml", policy("{stage: active}")+strings.Replace(retirement, "%s", ", decision: \"0001\"", 1))
	f.write("docs/decisions/0001-x.md", "---\nid: \"0001\"\nstatus: accepted\ndate: 2026-01-01\n---\n# X\n")
	f.commit("decision")
	if c := f.one(Options{}); c.Disposition != AskOwner || !strings.Contains(c.Reasons[1].Detail, "supersedes decision 0001") || len(c.Suggested) > 0 {
		t.Fatalf("in force: %s %+v %v", c.Disposition, c.Reasons, c.Suggested)
	}
	f.write("docs/decisions/0001-x.md", "---\nid: \"0001\"\nstatus: superseded by 0002\ndate: 2026-01-01\n---\n# X\n")
	f.write("docs/decisions/0002-y.md", "---\nid: \"0002\"\nstatus: accepted\ndate: 2026-02-01\nsupersedes: \"0001\"\n---\n# Y\n")
	if c := f.one(Options{}); c.Disposition != SafeToPrune || !suggests(c, "remove gone") {
		t.Fatalf("superseded: %s %+v %v", c.Disposition, c.Reasons, c.Suggested)
	}
}

func TestLocalDirDoubtsWhatItCannotSee(t *testing.T) {
	t.Parallel()
	f := newFixture(t, lifecycleDue)
	f.write("Cache/kept.txt", "x")
	f.write(".gitignore", "")
	f.commit("tracked")
	f.write(".gitignore", "cache/\nCache/\n")
	if !holds("cache", "Cache/kept.txt") || !holds("a/B", "A/b/c") || holds("cache", "Cache") || holds("cache", "cached/x") {
		t.Fatal("folders are compared with their case")
	}
	if _, err := os.Lstat(filepath.Join(f.dir, "cache")); err == nil { // the disk ignores case
		if c := f.one(Options{LocalDir: "cache"}); !c.has("tracked_files") || len(c.Suggested) > 0 {
			t.Fatalf("other case: %+v %v", c.Reasons, c.Suggested)
		}
	}
	f.write(".gitignore", ".cache/\n")
	f.write(".cache/a/b", "x")
	deep := ".cache"
	for range localLimits.depth + 1 {
		deep += "/d"
	}
	f.write(deep+"/f", "x")
	c := f.one(Options{LocalDir: ".cache"})
	if !c.AtLeast || !c.has("walk_incomplete") || c.recommended != KeepAsEvidence || len(c.Suggested) > 0 {
		t.Fatalf("a folder that was not read whole: %+v %s %v", c.Reasons, c.recommended, c.Suggested)
	}
}

func TestUnsupportedCodeIsSeenInTestFolders(t *testing.T) {
	t.Parallel()
	f := newFixture(t, lifecycleDue)
	f.write("legacy/old/tests/Old.cpp", "int main() {}\n")
	f.write("legacy/old/docs/Sample.java", "class A {}\n")
	f.commit("more")
	f.git("tag", "old-v1")
	if c := f.want(AskOwner, "graph_blind"); len(c.CoverageGaps) == 0 || !strings.HasPrefix(c.CoverageGaps[0], "2 of its files") {
		t.Fatalf("%v", c.CoverageGaps)
	}
}

func TestBareFolderNameInACommand(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ rel, body, want string }{
		"script":       {"deploy.sh", "cp -r old /srv/\n", AskOwner},
		"variable":     {"deploy.sh", "cp -r $ROOT/old /srv/\n", AskOwner},
		"workflow":     {".github/workflows/ci.yml", "jobs:\n  a:\n    steps:\n      - run: tar cf x.tar old\n", AskOwner},
		"makefile":     {"Makefile", "all:\n\trsync -a old host:\n", AskOwner},
		"package":      {"package.json", `{"scripts": {"ship": "cp -r old /srv"}}` + "\n", AskOwner},
		"prose":        {"notes.md", "The old way is gone.\n", SafeToPrune},
		"code":         {"app/x.ts", "// the old way\n", SafeToPrune},
		"another word": {"deploy.sh", "cp -r older old-er x.old old_1 /srv/\n", SafeToPrune},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, lifecycleDue)
			f.write(".waypost.yaml", strings.ReplaceAll(policy(lifecycleDue), "legacy/old", "old"))
			f.git("mv", "legacy/old", "old")
			f.write(tc.rel, tc.body)
			f.commit("move")
			f.git("tag", "old-v1")
			if c := f.one(Options{ID: "old"}); c.Disposition != tc.want || c.has("named_by") != (tc.want == AskOwner) {
				t.Fatalf("%s %+v", c.Disposition, c.Reasons)
			}
		})
	}
}

func TestSuggestedCommandsAreSafeToPaste(t *testing.T) {
	t.Parallel()
	f := newFixture(t, lifecycleDue)
	f.write(".waypost.yaml", policy(lifecycleDue)+`skills:
  - {id: "x; touch pwned", source: "https://example.com/x.git", version: v1, kind: crutch, review_after: 2026-01-01}
  - {id: "y; touch pwned", source: repo, kind: crutch, review_after: 2026-01-01}
  - {id: mine, source: repo, kind: crutch, review_after: 2026-01-01}
`)
	f.write("legacy/old/li\nne.txt", "x\n")
	f.write(".cache/a\tb/c", "x\n")
	f.commit("names")
	f.git("tag", "old-v1")
	mine := false
	for _, c := range f.evaluate(Options{}).Candidates {
		for _, s := range c.Suggested {
			mine = mine || s == "waypost skills retire mine --apply"
			if strings.HasPrefix(s, "waypost skills") && strings.Contains(s, "pwned") {
				t.Errorf("an id reached a command: %s", s)
			}
		}
	}
	if !mine {
		t.Error("a repository skill lost its command")
	}
	for _, opts := range []Options{{Path: "legacy/old/li\nne.txt"}, {LocalDir: ".cache/a\tb"}} {
		c := f.one(opts)
		if len(c.Suggested) != 1 || strings.Contains(c.Suggested[0], "rm -r") || !strings.Contains(c.Suggested[0], "by hand") {
			t.Errorf("%+v: %q", opts, c.Suggested)
		}
	}
}

// Not parallel: it reads Git's trace of every call.
func TestRemoteIsAskedOnceForAllTags(t *testing.T) {
	f := newFixture(t, lifecycleDue)
	more := ""
	for _, id := range []string{"two", "three", "four"} {
		more += "  - {id: " + id + ", root: legacy/" + id + ", paths: [\"legacy/" + id + "/**\"], lifecycle: " + strings.Replace(lifecycleDue, "old-v1", id+"-v1", 1) + "}\n"
		f.write("legacy/"+id+"/a.txt", id)
	}
	f.write(".waypost.yaml", policy(lifecycleDue)+more)
	f.commit("four components")
	bare := filepath.Join(t.TempDir(), "remote.git")
	f.git("init", "-q", "--bare", bare)
	f.git("remote", "add", "origin", bare)
	f.git("tag", "-am", "x", "old-v1")
	f.git("tag", "two-v1")
	f.git("tag", "three-v1", "HEAD^")
	f.git("push", "-q", "origin", "old-v1", "two-v1", "three-v1")
	f.git("tag", "-f", "three-v1")
	f.git("tag", "four-v1")
	trace := filepath.Join(t.TempDir(), "trace")
	asked := func(opts Options) (map[string]string, []string) {
		_ = os.Remove(trace)
		t.Setenv("GIT_TRACE", trace)
		got := make(map[string]string)
		for _, c := range f.evaluate(opts).Candidates {
			got[c.ID] = c.Recovery.Remote
		}
		t.Setenv("GIT_TRACE", "0")
		raw, err := os.ReadFile(trace)
		if err != nil {
			t.Fatal(err)
		}
		var calls []string
		for line := range strings.SplitSeq(string(raw), "\n") {
			if strings.Contains(line, "built-in: git ls-remote") {
				calls = append(calls, line)
			}
		}
		return got, calls
	}
	got, calls := asked(Options{})
	if len(calls) != 1 || got["old"] != "pushed" || got["two"] != "pushed" || got["three"] != "moved" || got["four"] != "local-only" {
		t.Fatalf("%d calls, %v\n%s", len(calls), got, strings.Join(calls, "\n"))
	}
	if got, calls = asked(Options{Offline: true}); len(calls) != 0 || got["old"] != "unknown" || got["four"] != "unknown" {
		t.Fatalf("offline: %d calls, %v", len(calls), got)
	}
}

// A stored credential must never be used to answer a question nobody asked.
func TestRemoteLookupRunsNoConfiguredHelper(t *testing.T) {
	t.Parallel()
	f := newFixture(t, lifecycleDue)
	f.git("tag", "old-v1")
	mark := filepath.Join(t.TempDir(), "ran")
	server := unauthorized(t)
	f.git("remote", "add", "origin", server+"/x.git")
	f.git("config", "credential.helper", "!touch '"+mark+"'; true")
	f.git("config", "core.fsmonitor", "touch '"+mark+"'; false")
	if c := f.want(SafeToPrune); c.Recovery.Remote != "unknown" {
		t.Fatalf("%+v", c.Recovery)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("a configured helper ran")
	}
}

func unauthorized(t *testing.T) string {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	return server.URL
}
