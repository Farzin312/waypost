package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/repowrite"
)

// runSkillsMirror links canonical skills and agents into .claude. It creates
// missing links only, and never touches a file that is already there.
func runSkillsMirror(args []string, w io.Writer) (int, error) {
	f := flag.NewFlagSet("skills mirror", flag.ContinueOnError)
	dir := f.String("dir", ".", "repository root directory")
	apply := f.Bool("apply", false, "create the links")
	if err := parseCommandFlags(f, args, w); err != nil {
		return 2, err
	}
	if f.NArg() != 0 {
		return 2, errors.New("invalid skills mirror arguments")
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return 1, err
	}
	var tx *repowrite.Transaction
	if *apply {
		var done func()
		if tx, done, err = repowrite.Acquire(abs); err != nil {
			return 1, err
		}
		defer done()
	}
	view, err := repoview.Working(abs)
	if err != nil {
		return 1, err
	}
	missing := agentgov.Scan(view).MissingMirrors()
	if len(missing) == 0 {
		fmt.Fprintln(w, "Every valid skill and agent has a Claude Code link.")
		return 0, nil
	}
	var edits []repowrite.Mutation
	for _, m := range missing {
		fmt.Fprintf(w, "%s -> %s\n", m.Path, m.Target)
		edits = append(edits, repowrite.Mutation{Path: m.Path, New: []byte(m.Target), SkillMirror: true})
	}
	if !*apply {
		fmt.Fprintln(w, "Preview only. Rerun with --apply to create the links.")
		return 0, nil
	}
	if err := tx.Commit(edits...); err != nil {
		return 1, err
	}
	fmt.Fprintf(w, "Created %d link(s). Start a new Claude Code session to load them.\n", len(edits))
	return 0, nil
}
