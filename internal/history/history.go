// Package history compares resolved Waypost snapshots along Git history.
package history

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repoview"
)

type Options struct {
	Ref, Component, Since, Cursor string
	Limit                         int
	TrustOnly, AllParents         bool
	MaxCommits                    int // optional bound used by interactive orientation
}

type Result struct {
	Version     string   `json:"history_version"`
	RefSHA      string   `json:"ref_sha"`
	Traversal   string   `json:"traversal"`
	Complete    bool     `json:"complete"`
	Truncated   bool     `json:"truncated"`
	NextCursor  string   `json:"next_cursor,omitempty"`
	Events      []Event  `json:"events"`
	Diagnostics []string `json:"diagnostics"`
}

type Event struct {
	SHA         string       `json:"sha"`
	Date        string       `json:"date"`
	Subject     string       `json:"subject"`
	Type        string       `json:"type,omitempty"`
	Scope       string       `json:"scope,omitempty"`
	Parents     []string     `json:"parents"`
	Comparisons []Comparison `json:"comparisons"`
}

type cursor struct {
	SHA, Component, Since, After string
	TrustOnly, AllParents        bool
}

var conventional = regexp.MustCompile(`^([a-z][a-z0-9-]*)(?:\(([^()]+)\))?!?:[ \t]`)

func Read(repo string, opts Options) (Result, error) {
	return Scan(repo, opts, nil)
}

// Scan visits matching history incrementally. With emit, events are streamed
// without retaining the full traversal in memory.
func Scan(repo string, opts Options, emit func(Event) error) (Result, error) {
	out := Result{Version: "1", Traversal: "first-parent", Complete: true, Events: []Event{}, Diagnostics: []string{}}
	if opts.AllParents {
		out.Traversal = "all-parents"
	}
	if opts.Limit < 0 {
		return out, errors.New("history limit must be non-negative")
	}
	if opts.Since != "" {
		if _, err := time.Parse(time.DateOnly, opts.Since); err != nil {
			return out, fmt.Errorf("invalid --since date %q (expected YYYY-MM-DD)", opts.Since)
		}
	}
	c := cursor{Component: opts.Component, Since: opts.Since, TrustOnly: opts.TrustOnly, AllParents: opts.AllParents}
	if opts.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(opts.Cursor)
		var prior cursor
		if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &prior) != nil || !gitdiff.ValidSHA(prior.SHA) || !gitdiff.ValidSHA(prior.After) {
			return out, errors.New("invalid history cursor")
		}
		c.SHA, c.After = prior.SHA, prior.After
		if c != prior {
			return out, errors.New("history cursor filters changed")
		}
	}
	ref := opts.Ref
	if ref == "" {
		ref = c.SHA
	}
	if ref == "" {
		ref = "HEAD"
	}
	sha, err := gitdiff.ResolveCommit(repo, ref)
	if err != nil {
		return out, fmt.Errorf("resolve history ref: %w", err)
	}
	if c.SHA != "" && c.SHA != sha {
		return out, errors.New("history cursor ref changed")
	}
	c.SHA = sha
	out.RefSHA = sha

	log, err := openLog(repo, sha, opts)
	if err != nil {
		return out, err
	}
	defer log.close()
	prefix, err := repoview.GitPrefix(repo)
	if err != nil {
		return out, err
	}

	store := repoview.NewStore(repo)
	defer store.Close()
	type loaded struct {
		snapshot *project.Snapshot
		error    error
	}
	snapshots := make(map[string]loaded)
	var order []string
	get := func(sha string) (*project.Snapshot, error) {
		if sha == "" {
			return nil, nil
		}
		if item, ok := snapshots[sha]; ok {
			return item.snapshot, item.error
		}
		view, err := store.HistoricalTree(sha, prefix)
		var snapshot *project.Snapshot
		if err == nil {
			snapshot, err = project.Load(view, config.LoadOptions{Offline: true}, compmap.BuildOptions{SkipInventoryOwnership: true})
		}
		if len(order) == 12 {
			delete(snapshots, order[0])
			order = order[1:]
		}
		snapshots[sha] = loaded{snapshot, err}
		order = append(order, sha)
		return snapshot, err
	}
	n, scanned := 0, 0
	last := ""
	seeking := c.After != ""
	for {
		event, firstParentChanges, err := log.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return out, err
		}
		if seeking {
			if event.SHA == c.After {
				seeking = false
			}
			continue
		}
		if (opts.MaxCommits > 0 && scanned == opts.MaxCommits) ||
			(opts.Limit > 0 && n == opts.Limit && opts.Component == "" && !opts.TrustOnly) {
			out.Truncated = true
			break
		}
		scanned++

		parents := event.Parents
		missingParents := false
		if len(parents) == 0 {
			raw, readErr := gitdiff.Git(repo, "cat-file", "commit", event.SHA)
			header, _, _ := strings.Cut(string(raw), "\n\n")
			for line := range strings.SplitSeq(header, "\n") {
				if parent, ok := strings.CutPrefix(line, "parent "); ok {
					event.Parents = append(event.Parents, parent)
				}
			}
			missingParents = readErr != nil || len(event.Parents) > 0
			parents = []string{""}
		}
		if !opts.AllParents {
			parents = parents[:1]
		}
		child, childErr := get(event.SHA)
		matches := false
		for _, parent := range parents {
			old, oldErr := get(parent)
			comparison := Comparison{Parent: parent, Complete: true, Ownership: "resolved"}
			if childErr != nil {
				comparison.incomplete("child policy unavailable: " + childErr.Error())
			}
			if oldErr != nil {
				comparison.incomplete("parent policy unavailable: " + oldErr.Error())
			}
			changes, diffErr := firstParentChanges, error(nil)
			if opts.AllParents {
				changes, diffErr = gitdiff.Diff(repo, parent, event.SHA)
			}
			if missingParents {
				comparison.incomplete("shallow or missing parent; change attribution unavailable")
				changes = nil
			}
			if diffErr != nil {
				comparison.incomplete("Git diff unavailable: " + diffErr.Error())
			}
			if child == nil || child.Policy == nil || (old == nil && parent != "") || (old != nil && old.Policy == nil) {
				comparison.Ownership = "unknown"
				if child != nil && child.Policy == nil || old != nil && old.Policy == nil {
					comparison.Diagnostics = append(comparison.Diagnostics, "pre-adoption history has no resolved Waypost policy")
				}
			}
			plan := changeplan.Create(side(old), side(child), changes, false, comparison.Complete, false)
			comparison.Changes, comparison.Impact, comparison.Review = plan.Changes, plan.Impact, plan.Review
			for _, check := range plan.Checks {
				if check.Selected {
					comparison.Checks = append(comparison.Checks, check.Check.ID)
				}
			}
			if childErr == nil && oldErr == nil && !missingParents {
				comparePolicy(&comparison, old, child)
			}
			if !comparison.Complete {
				out.Complete = false
			}
			for _, diagnostic := range comparison.Diagnostics {
				if len(out.Diagnostics) < 20 {
					out.Diagnostics = append(out.Diagnostics, event.SHA[:12]+": "+diagnostic)
				}
			}
			if opts.Component != "" {
				comparison.project(opts.Component, old, child)
			}
			componentMatch := opts.Component == "" || len(comparison.Changes)+len(comparison.Policy)+len(comparison.Baseline)+len(comparison.CycleEdges) > 0
			trustMatch := !opts.TrustOnly || len(comparison.Review) > 0 || len(comparison.Baseline) > 0 || len(comparison.CycleEdges) > 0
			if componentMatch && trustMatch || !comparison.Complete {
				matches = true
				comparison.bound()
				event.Comparisons = append(event.Comparisons, comparison)
			}
		}
		if !matches {
			continue
		}
		if opts.Limit > 0 && n == opts.Limit {
			out.Truncated = true
			break
		}
		if emit != nil {
			if err := emit(event); err != nil {
				return out, err
			}
		} else {
			out.Events = append(out.Events, event)
		}
		n++
		last = event.SHA
	}
	if seeking {
		return out, errors.New("history cursor is not reachable with these filters")
	}
	if out.Truncated {
		if last != "" {
			c.After = last
			raw, _ := json.Marshal(c)
			out.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
		}
	} else {
		if err := log.finish(); err != nil {
			out.Complete = false
			out.Diagnostics = append(out.Diagnostics, "Git traversal incomplete: "+err.Error())
		}
	}
	return out, nil
}

// Recent returns at most limit distinct subjects across directly touched components.
func Recent(repo, ref string, cm *compmap.Map, components []string, limit int) ([]RecentCommit, error) {
	if len(components) == 0 || limit <= 0 || !gitdiff.ValidSHA(ref) {
		return nil, nil
	}
	log, err := openLog(repo, ref, Options{MaxCommits: 39})
	if err != nil {
		return nil, err
	}
	defer log.close()
	var out []RecentCommit
	seen := make(map[string]bool)
	for len(out) < limit {
		event, changes, err := log.next()
		if errors.Is(err, io.EOF) {
			return out, log.finish()
		}
		if err != nil {
			return out, err
		}
		if seen[event.Subject] {
			continue
		}
		var owner string
		for _, ch := range changes {
			for _, rel := range []string{ch.Path, ch.OldPath} {
				if rel == "" {
					continue
				}
				for _, id := range cm.OwnersOf(rel) {
					if slices.Contains(components, id) && (owner == "" || id < owner) {
						owner = id
					}
				}
			}
		}
		if owner == "" {
			continue
		}
		seen[event.Subject] = true
		subject := event.Subject
		if r := []rune(subject); len(r) > 120 {
			subject = string(r[:117]) + "..."
		}
		out = append(out, RecentCommit{event.SHA, owner, subject})
	}
	return out, nil
}

type RecentCommit struct {
	SHA       string `json:"sha"`
	Component string `json:"component"`
	Subject   string `json:"subject"`
}
