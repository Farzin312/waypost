package gitdiff

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseNameStatusRenameAndDelete(t *testing.T) {
	raw := "M\tsrc/app.ts\nR100\told/auth.ts\tnew/auth.ts\nD\tlegacy/secret.ts\nA\tdocs/guide.md\n"
	changes := ParseNameStatus(raw)
	if len(changes) != 4 {
		t.Fatalf("expected 4 changes, got %d: %+v", len(changes), changes)
	}
	if changes[1].Status != "R" || changes[1].OldPath != "old/auth.ts" || changes[1].Path != "new/auth.ts" {
		t.Fatalf("unexpected rename entry: %+v", changes[1])
	}
	if changes[2].Status != "D" || changes[2].Path != "legacy/secret.ts" {
		t.Fatalf("unexpected delete entry: %+v", changes[2])
	}
}

func TestInspectBothSidesOfRenameAndReadFileAtRef(t *testing.T) {
	dir := t.TempDir()
	mustGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	mustGit("init", "-b", "main")
	if err := os.MkdirAll(filepath.Join(dir, "trust"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trust/policy.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "remove.txt"), []byte("bye\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit("add", ".")
	mustGit("commit", "-m", "init")

	mustGit("checkout", "-b", "feat/rename")
	if err := os.MkdirAll(filepath.Join(dir, "public"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit("mv", "trust/policy.txt", "public/policy.txt")
	mustGit("rm", "remove.txt")
	mustGit("commit", "-m", "rename trust file and delete file")

	snap, err := Inspect(dir, "main", "ci")
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	want := []string{"public/policy.txt", "remove.txt", "trust/policy.txt"}
	if !reflect.DeepEqual(snap.AffectedPaths, want) {
		t.Fatalf("AffectedPaths mismatch:\ngot:  %v\nwant: %v", snap.AffectedPaths, want)
	}

	raw, ok, err := ReadFileAtRef(dir, snap.BaseSHA, "trust/policy.txt")
	if err != nil || !ok || string(raw) != "v1\n" {
		t.Fatalf("ReadFileAtRef failed: ok=%v err=%v raw=%q", ok, err, string(raw))
	}
}

// A pushed work branch tracks its own remote copy. Comparing it with that copy
// finds nothing, so the base must be the branch it will merge into.
func TestInspectDefaultBase(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	commit := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", ".")
		git("commit", "-m", name)
	}
	publish := func(branch string) {
		t.Helper()
		git("update-ref", "refs/remotes/origin/"+branch, "HEAD")
		git("config", "branch."+branch+".remote", "origin")
		git("config", "branch."+branch+".merge", "refs/heads/"+branch)
	}
	check := func(state, base string, want ...string) {
		t.Helper()
		snap, err := Inspect(dir, "", "local")
		if err != nil {
			t.Fatal(err)
		}
		if snap.BaseRef != base || len(snap.AffectedPaths) != len(want) || len(want) > 0 && !reflect.DeepEqual(snap.AffectedPaths, want) {
			t.Fatalf("%s: got base %q and paths %v, want %q and %v", state, snap.BaseRef, snap.AffectedPaths, base, want)
		}
	}

	upstream := func(branch, remote, merge string) {
		t.Helper()
		git("config", "branch."+branch+".remote", remote)
		git("config", "branch."+branch+".merge", "refs/heads/"+merge)
	}

	git("init", "-b", "main")
	git("config", "remote.origin.url", "https://example.invalid/repo.git")
	git("config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	commit("start.txt")
	git("switch", "-c", "dev")
	commit("on-dev.txt")
	publish("dev")
	git("switch", "main")
	commit("on-main.txt")
	publish("main")

	git("switch", "-c", "feat/one", "dev")
	commit("one.txt")
	check("before the first push", "origin/dev", "one.txt")
	publish("feat/one")
	check("after a push", "origin/dev", "one.txt")
	commit("two.txt")
	check("one commit after a push", "origin/dev", "one.txt", "two.txt")
	git("branch", "-m", "feat/renamed")
	check("renamed after a push", "origin/dev", "one.txt", "two.txt")
	git("update-ref", "refs/remotes/origin/someone/feat", "HEAD")
	upstream("feat/renamed", "origin", "someone/feat")
	check("pushed under another name", "origin/dev", "one.txt", "two.txt")
	git("switch", "--detach")
	check("detached", "origin/dev", "one.txt", "two.txt")

	git("tag", "origin/dev", "HEAD")
	git("tag", "dev", "HEAD")
	check("tags named like the shared branch", "origin/dev", "one.txt", "two.txt")
	git("switch", "dev")
	check("a shared branch with a tag of the same name", "@{upstream}")
	git("tag", "-d", "origin/dev", "dev")

	git("switch", "-c", "feat/on-top", "feat/renamed")
	commit("top.txt")
	upstream("feat/on-top", ".", "feat/renamed")
	check("stacked on a local branch", "@{upstream}", "top.txt")

	git("switch", "-c", "feat/tracks-dev", "--track", "origin/dev")
	commit("three.txt")
	check("tracking the branch it merges into", "@{upstream}", "three.txt")

	git("switch", "-c", "hotfix", "main")
	commit("fix.txt")
	publish("hotfix")
	check("cut from main", "origin/main", "fix.txt")

	git("switch", "dev")
	check("a shared branch that is pushed", "@{upstream}")
	commit("local.txt")
	check("a shared branch with local work", "@{upstream}", "local.txt")
	git("config", "--unset", "branch.dev.merge")
	check("a shared branch without an upstream", "origin/dev", "local.txt")

	// A fork: origin is behind the project it came from.
	git("config", "remote.upstream.url", "https://example.invalid/upstream.git")
	git("switch", "-c", "fork-tip", "main")
	commit("newer.txt")
	git("update-ref", "refs/remotes/upstream/main", "HEAD")
	git("switch", "-c", "feat/fork")
	commit("fork.txt")
	publish("feat/fork")
	check("a fork whose origin is behind", "upstream/main", "fork.txt")

	// One remote that is not called origin, with its own default branch.
	git("config", "remote.corp/host.url", "https://example.invalid/host.git")
	git("update-ref", "refs/remotes/corp/host/trunk", "fork-tip")
	git("symbolic-ref", "refs/remotes/corp/host/HEAD", "refs/remotes/corp/host/trunk")
	for _, ref := range []string{"origin/main", "origin/dev", "upstream/main"} {
		git("update-ref", "-d", "refs/remotes/"+ref)
	}
	git("branch", "-D", "main", "dev")
	check("another remote name and default branch", "corp/host/trunk", "fork.txt")

	// A remote's default branch wins a tie, whatever other remotes prefer.
	git("update-ref", "refs/remotes/corp/host/main", "fork-tip")
	git("symbolic-ref", "refs/remotes/upstream/HEAD", "refs/remotes/upstream/main")
	check("two shared branches at the same commit", "corp/host/trunk", "fork.txt")

	// A branch below a shared name is not that shared branch.
	git("switch", "-c", "dev/topic")
	publish("dev/topic")
	check("a work branch called dev/topic", "corp/host/trunk", "fork.txt")
	git("switch", "feat/fork")

	// A shared branch without common history gives way to one that has it.
	git("switch", "--orphan", "unrelated")
	commit("other.txt")
	git("update-ref", "refs/remotes/corp/host/main", "HEAD")
	git("update-ref", "-d", "refs/remotes/corp/host/trunk")
	git("symbolic-ref", "--delete", "refs/remotes/corp/host/HEAD")
	git("switch", "feat/fork")
	git("branch", "develop", "fork-tip")
	check("unrelated history on the remote", "develop", "fork.txt")
}
