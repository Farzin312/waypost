package gitdiff

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// ReadFileAtRef reads a file from a git commit/ref via `git show <ref>:<relPath>`.
// Returns (nil, false, nil) if the file does not exist at that ref.
func ReadFileAtRef(repoDir, ref, relPath string) ([]byte, bool, error) {
	if ref == "" {
		return nil, false, nil
	}
	sha, err := ResolveCommit(repoDir, ref)
	if err != nil {
		return nil, false, err
	}
	if !filepath.IsLocal(relPath) || relPath == "." || filepath.ToSlash(filepath.Clean(relPath)) != relPath {
		return nil, false, fmt.Errorf("invalid repository file %q", relPath)
	}
	entry, err := Git(repoDir, "ls-tree", "-z", sha, "--", ":(literal)"+relPath)
	if err != nil || len(entry) == 0 {
		return nil, false, err
	}
	meta, name, ok := strings.Cut(strings.TrimSuffix(string(entry), "\x00"), "\t")
	fields := strings.Fields(meta)
	if !ok || name != relPath || len(fields) != 3 || fields[1] != "blob" || (fields[0] != "100644" && fields[0] != "100755") || !ValidSHA(fields[2]) {
		return nil, false, fmt.Errorf("%q is not a regular file at %s", relPath, sha)
	}
	const limit = 4 << 20
	cmd := exec.Command("git", "--no-replace-objects", "--no-lazy-fetch", "-C", repoDir, "cat-file", "blob", fields[2])
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err = cmd.Start(); err != nil {
		return nil, false, err
	}
	raw, err := io.ReadAll(io.LimitReader(stdout, limit+1))
	if len(raw) > limit || err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, false, fmt.Errorf("%q exceeds %d bytes or could not be read", relPath, limit)
	}
	if err = cmd.Wait(); err != nil {
		return nil, false, err
	}
	return raw, true, nil
}

// ListTrackedFiles lists all tracked files in the git repo using NUL-delimited output.
func ListTrackedFiles(repoDir string) ([]string, error) {
	return listFiles(repoDir, "--cached")
}

// ListWorkingFiles lists tracked and untracked, non-ignored worktree paths.
func ListWorkingFiles(repoDir string) ([]string, error) {
	return listFiles(repoDir, "--cached", "--others", "--exclude-standard")
}

func listFiles(repoDir string, flags ...string) ([]string, error) {
	args := append([]string{"ls-files", "-z"}, flags...)
	out, err := runGitBytes(repoDir, args...)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, raw := range bytes.Split(out, []byte{0}) {
		if len(raw) > 0 {
			files = append(files, filepath.ToSlash(string(raw)))
		}
	}
	sort.Strings(files)
	return files, nil
}

func runGit(repoDir string, args ...string) (string, error) {
	b, err := runGitBytes(repoDir, args...)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func runGitBytes(repoDir string, args ...string) ([]byte, error) {
	fullArgs := append([]string{"--no-replace-objects", "--no-lazy-fetch", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-C", repoDir}, args...)
	cmd := exec.Command("git", fullArgs...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, errors.New(msg)
	}
	return stdout.Bytes(), nil
}

var objectID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

func ValidSHA(s string) bool { return objectID.MatchString(s) }

func ResolveCommit(repo, ref string) (string, error) {
	out, err := runGit(repo, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	out = strings.TrimSpace(out)
	if err != nil {
		return "", err
	}
	if !ValidSHA(out) {
		return "", fmt.Errorf("invalid commit object ID for %q", ref)
	}
	return out, nil
}

func IsRepository(repo string) bool {
	out, err := runGit(repo, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(out) == "true"
}

// Git executes a static Git plumbing command with replacement objects and lazy fetch disabled.
func Git(repo string, args ...string) ([]byte, error) { return runGitBytes(repo, args...) }

// Diff reports path changes, using an empty tree when parent is empty.
func Diff(repo, parent, child string) ([]Change, error) {
	if !ValidSHA(child) || (parent != "" && !ValidSHA(parent)) {
		return nil, errors.New("diff requires verified commit IDs")
	}
	args := []string{"diff-tree", "--no-ext-diff", "--no-textconv", "--no-commit-id", "-r", "-M", "--name-status", "-z"}
	if parent == "" {
		args = append(args, "--root", child)
	} else {
		args = append(args, parent, child)
	}
	raw, err := Git(repo, append(args, "--", ".")...)
	return ParseNameStatusZ(raw), err
}

// Git status and worktree diff can otherwise invoke configured clean filters.
func inertFilters(repo string) ([]string, error) {
	cmd := exec.Command("git", "-C", repo, "config", "--null", "--name-only", "--get-regexp", `^filter\..*\.(clean|process|required)$`)
	raw, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list Git filters: %w", err)
	}
	var opts []string
	for record := range bytes.SplitSeq(raw, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		key := string(record)
		value := ""
		if strings.HasSuffix(key, ".required") {
			value = "false"
		}
		opts = append(opts, "-c", key+"="+value)
	}
	return opts, nil
}
