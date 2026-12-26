package cleanup

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/gitdiff"
)

const remoteTimeout = 8 * time.Second

// askRemote fills in where the verified tags stand on the remote. All of them
// share one call and one deadline, so no number of components can add up to a
// long wait.
func (e *evaluation) askRemote(targets []*target, offline bool) {
	var verified []*target
	commits := make(map[string]string)
	for _, t := range targets {
		if !t.kept && t.Recovery != nil && t.Recovery.held() {
			verified = append(verified, t)
			commits[t.Recovery.Tag] = t.Recovery.Commit
		}
	}
	if len(verified) == 0 {
		return
	}
	answers := make(map[string]string)
	if !offline {
		answers = remoteTags(e.p.View.Repo, commits)
	}
	for _, t := range verified {
		r := t.Recovery
		if r.Remote = answers[r.Tag]; r.Remote == "" {
			r.Remote = "unknown"
		}
		if r.Remote == "moved" {
			r.State = "moved"
		}
	}
}

// remoteTags looks up tags with their local commits. It never asks for a
// password or uses a stored one, runs no program that the configuration names,
// and leaves out a tag without an answer.
func remoteTags(repo string, commits map[string]string) map[string]string {
	out := make(map[string]string)
	raw, err := gitdiff.Git(repo, "remote")
	if err != nil {
		return out
	}
	remotes := strings.Fields(string(raw))
	if len(remotes) == 0 {
		for tag := range commits {
			out[tag] = "no-remote"
		}
		return out
	}
	remote := remotes[0]
	if slices.Contains(remotes, "origin") {
		remote = "origin"
	}
	args := []string{"--no-replace-objects", "--no-lazy-fetch", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "credential.helper=",
		"-C", repo, "ls-remote", "--upload-pack=git-upload-pack", "--tags", "--", remote}
	for tag := range commits {
		args = append(args, "refs/tags/"+tag, "refs/tags/"+tag+"^{}")
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=true", "SSH_ASKPASS=true", "GIT_OPTIONAL_LOCKS=0", "GIT_PROXY_COMMAND=",
		"GIT_ALLOW_PROTOCOL=file:git:http:https:ssh", "GIT_SSH_COMMAND=ssh -oBatchMode=yes -oConnectTimeout=5")
	cmd.WaitDelay = time.Second
	raw, err = cmd.Output()
	if err != nil {
		return out
	}
	found := make(map[string][]string) // an annotated tag has its own object and a commit
	for line := range strings.SplitSeq(string(raw), "\n") {
		sha, name, _ := strings.Cut(strings.TrimSpace(line), "\t")
		name = strings.TrimSuffix(name, "^{}")
		found[name] = append(found[name], sha)
	}
	for tag, commit := range commits {
		switch shas := found["refs/tags/"+tag]; {
		case len(shas) == 0:
			out[tag] = "local-only"
		case slices.Contains(shas, commit):
			out[tag] = "pushed"
		default:
			out[tag] = "moved"
		}
	}
	return out
}
