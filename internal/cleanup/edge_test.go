package cleanup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// reset brings the fixture back to its last commit.
func (f fixture) reset() {
	f.Helper()
	f.git("reset", "-q", "--hard")
	f.git("clean", "-fdxq")
}

func (f fixture) candidate(id string) Candidate {
	f.Helper()
	for _, c := range f.evaluate(Options{}).Candidates {
		if c.ID == id {
			return c
		}
	}
	f.Fatalf("no candidate %s", id)
	return Candidate{}
}

// skills retire deletes the whole folder and its mirror, so each of those files
// has to be in a commit before a command is worth printing.
func TestSkillRetirementNeedsEveryFileCommitted(t *testing.T) {
	const skill, agent = ".agents/skills/mine", ".agents/agents/critic.md"
	f := newFixture(t, "{stage: active}")
	f.write(".waypost.yaml", policy("{stage: active}")+`skills: [{id: mine, source: repo, kind: crutch, review_after: 2026-01-01}]
agents: [{id: critic, kind: crutch, purpose: context-isolation, review_after: 2026-01-01}]
`)
	f.write(skill+"/SKILL.md", "---\nname: mine\ndescription: D.\n---\nBody.\n")
	f.write(skill+"/references/a.md", "A\n")
	f.write(agent, "---\nname: critic\ndescription: D.\n---\nBody.\n")
	f.write(".claude/skills/mine", "a copy")
	f.commit("definitions")
	for id, command := range map[string]string{"skill:mine": "waypost skills retire mine", "agent:critic": "waypost skills retire critic --agent"} {
		if c := f.candidate(id); c.Disposition != SafeToPrune || len(c.Suggested) != 1 || c.Suggested[0] != command {
			t.Fatalf("%s: %s %+v %q", id, c.Disposition, c.Reasons, c.Suggested)
		}
	}
	for name, tc := range map[string]struct {
		id, file string
		change   func()
	}{
		"edited page":     {"skill:mine", skill + "/references/a.md", func() { f.write(skill+"/references/a.md", "B\n") }},
		"staged page":     {"skill:mine", skill + "/references/a.md", func() { f.write(skill+"/references/a.md", "B\n"); f.git("add", "-A") }},
		"deleted page":    {"skill:mine", skill + "/references/a.md", func() { _ = os.Remove(filepath.Join(f.dir, skill, "references/a.md")) }},
		"new page":        {"skill:mine", skill + "/references/b.md", func() { f.write(skill+"/references/b.md", "B\n") }},
		"ignored file":    {"skill:mine", skill + "/.cache/notes", func() { f.write(skill+"/.cache/notes", "B\n") }},
		"edited mirror":   {"skill:mine", ".claude/skills/mine", func() { f.write(".claude/skills/mine", "an edited copy") }},
		"edited SKILL.md": {"skill:mine", skill + "/SKILL.md", func() { f.write(skill+"/SKILL.md", "B\n") }},
		"edited agent":    {"agent:critic", agent, func() { f.write(agent, "B\n") }},
		"new mirror":      {"agent:critic", ".claude/agents/critic.md", func() { f.write(".claude/agents/critic.md", "B\n") }},
	} {
		tc.change()
		c := f.candidate(tc.id)
		if c.Disposition != AskOwner || !c.has("uncommitted") || len(c.Suggested) > 0 || !strings.Contains(c.Reasons[len(c.Reasons)-1].Detail, tc.file) {
			t.Errorf("%s: %s %+v %q", name, c.Disposition, c.Reasons, c.Suggested)
		}
		f.reset()
	}
}

func TestCandidatesCannotTogetherDropTheLastProof(t *testing.T) {
	f := newFixture(t, lifecycleDue)
	const more = "  - {id: more, root: more, paths: [\"more/**\"], lifecycle: " + lifecycleDue + "}\n"
	const rule = "rules: [{id: contract, kind: invariant, summary: S, verified_by: {tests: [\"**/test.ts\"]}}]\n"
	f.write("legacy/old/test.ts", "export const a = 1\n")
	f.write("more/test.ts", "export const b = 1\n")
	f.write(".waypost.yaml", policy(lifecycleDue)+more+rule)
	f.commit("two proofs")
	f.git("tag", "old-v1")
	for _, id := range []string{"old", "more"} {
		c := f.candidate(id)
		if c.Disposition != AskOwner || !c.has("last_proof") || c.recommended != KeepAsEvidence || len(c.Suggested) > 0 || !strings.Contains(c.Reasons[len(c.Reasons)-1].Detail, "rule contract") {
			t.Errorf("%s: %s %+v %q", id, c.Disposition, c.Reasons, c.Suggested)
		}
		if c = f.one(Options{ID: id}); c.Disposition != SafeToPrune {
			t.Errorf("%s alone: %s %+v", id, c.Disposition, c.Reasons)
		}
	}
	f.write("app/test.ts", "export const c = 1\n")
	f.commit("a third proof")
	for _, id := range []string{"old", "more"} {
		if c := f.candidate(id); c.Disposition != SafeToPrune || !suggests(c, "rm -r") {
			t.Errorf("%s with a proof left: %s %+v", id, c.Disposition, c.Reasons)
		}
	}
}

func TestCheckCommandsAreReadFromTheirWorkdir(t *testing.T) {
	f := newFixture(t, lifecycleDue)
	f.git("mv", "legacy/old", "app/old")
	base := strings.ReplaceAll(policy(lifecycleDue), "legacy/old", "app/old")
	for name, tc := range map[string]struct{ check, want string }{
		"below":          {"workdir: app, command: test -f old/index.ts", AskOwner},
		"bare word":      {"workdir: app, command: ls old", AskOwner},
		"local command":  {"workdir: app, command: make, local_command: ls ./old/index.ts", AskOwner},
		"beside":         {"workdir: app/web, command: ls ../old/index.ts", AskOwner},
		"from the root":  {"workdir: app, command: ls $ROOT/app/old/index.ts", AskOwner},
		"another folder": {"workdir: legacy, command: ls old/index.ts", SafeToPrune},
		"another word":   {"workdir: app, command: ls older/index.ts", SafeToPrune},
	} {
		f.write(".waypost.yaml", base+"checks: [{id: unit, required: true, "+tc.check+"}]\n")
		f.commit(name)
		f.git("tag", "-f", "old-v1")
		if c := f.one(Options{ID: "old"}); c.Disposition != tc.want || c.has("policy_binding") != (tc.want == AskOwner) {
			t.Errorf("%s: %s %+v", name, c.Disposition, c.Reasons)
		}
	}
}

func TestScriptsNameAFolderThroughVariablesAndBeforeACommit(t *testing.T) {
	f := newFixture(t, lifecycleDue)
	f.write(".waypost.yaml", strings.ReplaceAll(policy(lifecycleDue), "legacy/old", "old"))
	f.git("mv", "legacy/old", "old")
	f.commit("move")
	f.git("tag", "old-v1")
	for body, want := range map[string]string{
		"cp -r old /srv/":                  AskOwner,
		"cp -r ${ROOT}/old /srv/":          AskOwner,
		"cp -r \"${ROOT:-.}\"/old /srv/":   AskOwner,
		"cp -r $(pwd)/old /srv/":           AskOwner,
		"cp -r ${{ env.ROOT }}/old /srv/":  AskOwner,
		"tar c `pwd`/old":                  AskOwner,
		"cp -r {old,app} /srv/":            AskOwner,
		"cp -r ${ROOT}/older ${old} /srv/": SafeToPrune,
	} {
		for _, committed := range []bool{true, false} {
			f.write("deploy.sh", body+"\n")
			if committed {
				f.git("add", "deploy.sh")
			}
			if c := f.one(Options{ID: "old"}); c.Disposition != want || c.has("named_by") != (want == AskOwner) {
				t.Errorf("%q, tracked %v: %s %+v", body, committed, c.Disposition, c.Reasons)
			}
			f.reset()
		}
	}
	f.write("notes.md", "Run cp -r old /srv/ by hand.\n")
	f.write(".cache/deploy.sh", "cp -r old /srv/\n")
	if c := f.one(Options{ID: "old"}); c.Disposition != SafeToPrune {
		t.Errorf("prose and ignored files: %s %+v", c.Disposition, c.Reasons)
	}
}

// Git can hold the composed name of a folder that was typed decomposed.
func TestLocalDirSeesOtherSpellingsOfItsName(t *testing.T) {
	const composed, decomposed = "caf\u00e9", "cafe\u0301"
	f := newFixture(t, lifecycleDue)
	f.git("config", "core.precomposeunicode", "false")
	f.write(composed+"/important.bin", "x")
	f.commit("composed")
	if _, err := os.Lstat(filepath.Join(f.dir, decomposed)); err != nil {
		t.Skip("this disk tells the two names apart")
	}
	f.write(".gitignore", composed+"/\n"+decomposed+"/\n")
	if c := f.one(Options{LocalDir: decomposed}); !c.has("tracked_files") || c.recommended != KeepAsEvidence || len(c.Suggested) > 0 {
		t.Fatalf("%+v %s %q", c.Reasons, c.recommended, c.Suggested)
	}
}

// Whoever can write .git/config must not get a program run by a report.
func TestRemoteLookupRunsNoConfiguredProgram(t *testing.T) {
	f := newFixture(t, lifecycleDue)
	f.git("tag", "old-v1")
	bare, mark := filepath.Join(t.TempDir(), "remote.git"), filepath.Join(t.TempDir(), "ran")
	f.git("init", "-q", "--bare", bare)
	f.git("push", "-q", bare, "old-v1")
	if err := os.WriteFile(mark+".sh", []byte("#!/bin/sh\ntouch '"+mark+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		remote, url, want string
		config            []string
	}{
		"upload pack":        {"origin", bare, "pushed", []string{"remote.origin.uploadpack", "touch '" + mark + "'; git-upload-pack"}},
		"name with a sign":   {"a=b", bare, "pushed", []string{"remote.a=b.uploadpack", "touch '" + mark + "'; git-upload-pack"}},
		"proxy for git://":   {"origin", "git://127.0.0.1:1/x.git", "unknown", []string{"core.gitProxy", mark + ".sh"}},
		"another remote vcs": {"origin", bare, "unknown", []string{"remote.origin.vcs", "ext"}},
	} {
		f.git("remote", "add", tc.remote, tc.url)
		f.git(append([]string{"config"}, tc.config...)...)
		c := f.want(SafeToPrune)
		if _, err := os.Stat(mark); err == nil {
			t.Errorf("%s: a configured program ran", name)
			_ = os.Remove(mark)
		}
		if c.Recovery.Remote != tc.want {
			t.Errorf("%s: %+v", name, c.Recovery)
		}
		f.git("remote", "remove", tc.remote)
	}
}
