package history

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/Farzin312/waypost/internal/gitdiff"
)

type logReader struct {
	cmd         *exec.Cmd
	cancel      context.CancelFunc
	scanner     *bufio.Scanner
	pending     string
	withChanges bool
	finished    bool
}

// Git emits first-parent changes with the log, using NUL-delimited names.
func openLog(repo, sha string, opts Options) (*logReader, error) {
	ctx, cancel := context.WithCancel(context.Background())
	args := []string{"--no-replace-objects", "--no-lazy-fetch", "-C", repo, "log", "--no-show-signature", "--no-notes", "--encoding=UTF-8", "--format=%x1e%H%x00%P%x00%cI%x00%s", "-z"}
	if !opts.AllParents {
		args = append(args, "--first-parent", "--diff-merges=first-parent", "--root", "--relative", "--name-status", "-r", "-M", "--no-ext-diff", "--no-textconv")
	}
	if opts.Since != "" {
		args = append(args, "--since-as-filter="+opts.Since+"T00:00:00Z")
	}
	if opts.MaxCommits > 0 {
		args = append(args, fmt.Sprintf("--max-count=%d", opts.MaxCommits+1))
	}
	cmd := exec.CommandContext(ctx, "git", append(args, sha, "--")...)
	cmd.Stderr = io.Discard
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		stdout.Close()
		cancel()
		return nil, err
	}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 4096), 4<<20)
	scanner.Split(splitNUL)
	return &logReader{cmd: cmd, cancel: cancel, scanner: scanner, withChanges: !opts.AllParents}, nil
}

func (r *logReader) close() {
	r.cancel()
	if !r.finished {
		_ = r.finish()
	}
}

func (r *logReader) finish() error {
	r.finished = true
	return r.cmd.Wait()
}

func (r *logReader) scan() (string, error) {
	if r.scanner.Scan() {
		return r.scanner.Text(), nil
	}
	if err := r.scanner.Err(); err != nil {
		return "", err
	}
	return "", io.EOF
}

func (r *logReader) next() (Event, []gitdiff.Change, error) {
	var event Event
	token := r.pending
	r.pending = ""
	if token == "" {
		var err error
		token, err = r.scan()
		if err != nil {
			return event, nil, err
		}
	}
	sha, ok := strings.CutPrefix(token, "\x1e")
	if !ok || !gitdiff.ValidSHA(sha) {
		return event, nil, errors.New("invalid commit in Git log")
	}
	fields := make([]string, 3)
	for i := range fields {
		value, err := r.scan()
		if err != nil {
			return event, nil, fmt.Errorf("incomplete Git log record: %w", err)
		}
		fields[i] = value
	}
	event = Event{SHA: sha, Parents: strings.Fields(fields[0]), Date: fields[1], Subject: EscapeControls(fields[2])}
	if event.Parents == nil {
		event.Parents = []string{}
	}
	if match := conventional.FindStringSubmatch(event.Subject); match != nil {
		event.Type, event.Scope = match[1], match[2]
	}
	if !r.withChanges {
		return event, nil, nil
	}
	var changes []gitdiff.Change
	for {
		code, err := r.scan()
		if errors.Is(err, io.EOF) {
			return event, changes, nil
		}
		if err != nil {
			return event, nil, err
		}
		code = strings.TrimPrefix(code, "\n")
		if code == "" {
			continue
		}
		if strings.HasPrefix(code, "\x1e") {
			r.pending = code
			return event, changes, nil
		}
		name, err := r.scan()
		if err != nil {
			return event, nil, fmt.Errorf("incomplete Git path change: %w", err)
		}
		ch := gitdiff.Change{Status: code[:1], Path: name}
		if ch.Status == "R" || ch.Status == "C" {
			ch.OldPath = name
			ch.Path, err = r.scan()
			if err != nil {
				return event, nil, fmt.Errorf("incomplete Git rename: %w", err)
			}
		}
		changes = append(changes, ch)
	}
}

func splitNUL(data []byte, eof bool) (int, []byte, error) {
	for i, b := range data {
		if b == 0 {
			return i + 1, data[:i], nil
		}
	}
	if eof && len(data) > 0 {
		return 0, nil, errors.New("unterminated Git log field")
	}
	return 0, nil, nil
}
