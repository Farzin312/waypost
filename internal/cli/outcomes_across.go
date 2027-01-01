package cli

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/gitdiff"
)

// AcrossOutput is the JSON payload emitted by `waypost outcomes across`.
type AcrossOutput struct {
	SchemaVersion string             `json:"schema_version"`
	Repositories  []acrossRepository `json:"repositories"`
	Patterns      []acrossPattern    `json:"patterns"`
}

type acrossRepository struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	Outcomes    int      `json:"outcomes"`
	Diagnostics []string `json:"diagnostics,omitempty"`
}

type acrossPattern struct {
	Pattern      string   `json:"pattern"`
	Repositories []string `json:"repositories"`
	Outcomes     []string `json:"outcomes"`
	Mechanical   bool     `json:"mechanical"` // a check, boundary or retirement holds it somewhere
	Suggestion   string   `json:"suggestion"`
}

const (
	suggestSkill = "Compare the causes and exceptions before considering shared guidance."
	suggestCore  = "Check that the same cause applies and reproduce the named guard before considering a common check."
)

func outcomesAcross(args []string, w io.Writer) error {
	f := flag.NewFlagSet("outcomes across", flag.ContinueOnError)
	format := f.String("format", "text", "text or json")
	dirs, err := parseMixed(f, args, w)
	if err != nil {
		return err
	}
	if *format != "text" && *format != "json" {
		return errors.New("invalid outcomes across arguments")
	}
	out := AcrossOutput{SchemaVersion: "1", Repositories: []acrossRepository{}, Patterns: []acrossPattern{}}
	seen := make(map[string]bool)
	found := make(map[string]*acrossPattern)
	for _, dir := range dirs {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		log, err := readOutcomes(abs)
		if err != nil {
			return fmt.Errorf("%s: %w", dir, err)
		}
		// Two worktrees of one repository are one piece of evidence.
		if key := repositoryKey(abs); seen[key] {
			continue
		} else {
			seen[key] = true
		}
		repo := acrossRepository{Name: filepath.Base(abs), Path: abs, Outcomes: len(log.Outcomes), Diagnostics: log.Diagnostics}
		if slices.ContainsFunc(out.Repositories, func(r acrossRepository) bool { return r.Name == repo.Name }) {
			repo.Name = abs
		}
		out.Repositories = append(out.Repositories, repo)
		for _, o := range log.Outcomes {
			if !o.Shared() || o.Status == "retired" {
				continue
			}
			p := found[o.Pattern]
			if p == nil {
				p = &acrossPattern{Pattern: o.Pattern}
				found[o.Pattern] = p
			}
			if !slices.Contains(p.Repositories, repo.Name) {
				p.Repositories = append(p.Repositories, repo.Name)
			}
			p.Outcomes = append(p.Outcomes, repo.Name+":"+o.ID)
			p.Mechanical = p.Mechanical || o.ReferencedGuard(definitionExists(abs))
		}
	}
	if len(out.Repositories) < 2 {
		return errors.New("outcomes across needs at least two different repositories")
	}
	for _, p := range found {
		if len(p.Repositories) < 2 {
			continue
		}
		p.Suggestion = suggestSkill
		if len(p.Repositories) >= 3 && p.Mechanical {
			p.Suggestion = suggestCore
		}
		out.Patterns = append(out.Patterns, *p)
	}
	slices.SortFunc(out.Patterns, func(a, b acrossPattern) int {
		return cmp.Or(cmp.Compare(len(b.Repositories), len(a.Repositories)), cmp.Compare(a.Pattern, b.Pattern))
	})
	if *format == "json" {
		return writeJSON(w, out)
	}
	fmt.Fprintf(w, "Waypost outcomes across %d repositories\n", len(out.Repositories))
	for _, r := range out.Repositories {
		for _, d := range r.Diagnostics {
			fmt.Fprintf(w, "Unreadable %s: %s\n", safeText(r.Name, false), safeText(d, false))
		}
	}
	if len(out.Patterns) == 0 {
		fmt.Fprintln(w, "No explicitly shared pattern appears in more than one of them.")
	}
	for _, p := range out.Patterns {
		fmt.Fprintf(w, "- %s in %s. %s\n", p.Pattern, safeText(strings.Join(p.Repositories, ", "), false), p.Suggestion)
	}
	return nil
}

func repositoryKey(dir string) string {
	if raw, err := gitdiff.Git(dir, "rev-parse", "--path-format=absolute", "--git-common-dir", "--show-prefix"); err == nil {
		return string(raw)
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return dir
}
