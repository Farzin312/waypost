package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/repoview"
)

// reviewFooter points from a passing local receipt to the review brief. It is
// advice after the fact, so a failed inspection stays quiet.
func reviewFooter(w io.Writer, repo, base string) {
	store := repoview.NewStore(repo)
	defer store.Close()
	change, err := inspectReview(store, repo, base)
	if err != nil {
		return
	}
	if tier := change.assess(false).Tier; tier != changeplan.ReviewNone {
		fmt.Fprintf(w, "\nReview tier %s, run waypost review for this project's brief.\n", tier)
	}
}

// capped keeps the first items and counts the rest as omitted.
func capped[T any](r *ReviewOutput, name string, items []T, limit int) []T {
	if n := len(items) - limit; n > 0 {
		r.Omitted[name] += n
		return items[:limit]
	}
	return items
}

// bound clips every field and returns the encoding, at most reviewBytes long.
func (r *ReviewOutput) bound() ([]byte, error) {
	lists := []struct {
		name         string
		list         *[]string
		limit, width int
	}{
		{"transitive_dependents", &r.TransitiveDependents, 16, 0}, {"direct_components", &r.DirectComponents, 16, 0},
		{"untested_components", &r.UntestedComponents, 12, 0}, {"coverage_gaps", &r.CoverageGaps, 4, 200},
	}
	for _, group := range lists {
		*group.list = slices.Clone(capped(r, group.name, *group.list, group.limit))
		shorten(*group.list, group.width)
	}
	r.LegacyComponents = shownTags(r.LegacyComponents)
	for _, reason := range r.Reasons {
		for i, item := range reason.Items {
			reason.Items[i] = clip(item, 120)
		}
	}
	for {
		dropUnlisted(r.LegacyComponents, r.DirectComponents, r.TransitiveDependents)
		var raw bytes.Buffer
		if err := writeJSON(&raw, r); err != nil || raw.Len() <= reviewBytes {
			return raw.Bytes(), err
		}
		switch {
		case changeplan.TrimReasons(r.Reasons):
		case len(r.Outcomes) > 0:
			r.Outcomes = capped(r, "outcomes", r.Outcomes, len(r.Outcomes)-1)
		case len(r.Decisions) > 0:
			r.Decisions = capped(r, "decisions", r.Decisions, len(r.Decisions)-1)
		case len(r.Retirements) > 0:
			r.Retirements = capped(r, "retirements", r.Retirements, len(r.Retirements)-1)
		case len(r.Invariants) > 1:
			r.Invariants = capped(r, "invariants", r.Invariants, len(r.Invariants)-1)
		case len(r.Skills) > 1:
			r.Skills = capped(r, "skills", r.Skills, len(r.Skills)-1)
		case len(r.Agents) > 1:
			r.Agents = capped(r, "agents", r.Agents, len(r.Agents)-1)
		default:
			trimmed := false
			for _, group := range lists {
				if n := len(*group.list); n > 1 && !trimmed {
					*group.list, trimmed = capped(r, group.name, *group.list, n-1), true
				}
			}
			if !trimmed {
				return nil, errors.New("review exceeds its size limit")
			}
		}
	}
}

func renderReview(w io.Writer, r *ReviewOutput) {
	fmt.Fprintf(w, "Waypost review · base %s · tier %s · ", shortHash(r.BaseSHA), r.Tier)
	if r.Tier == changeplan.ReviewNone {
		if r.BaseSHA == r.HeadSHA && !r.Dirty {
			fmt.Fprintln(w, "nothing changed since that base, name another with --base")
			return
		}
		fmt.Fprintln(w, "no review needed")
		return
	}
	fmt.Fprintf(w, "max %d passes\n", r.MaxPasses)
	for _, reason := range r.Reasons {
		fmt.Fprintf(w, "Reason %s %s", reason.Code, strings.Join(reason.Items, ", "))
		if reason.Omitted > 0 {
			fmt.Fprintf(w, " (+%d more)", reason.Omitted)
		}
		fmt.Fprintln(w)
	}
	for _, group := range []struct {
		label, name string
		list        []string
	}{
		{"Components", "direct_components", tagLegacy(r.DirectComponents, r.LegacyComponents)},
		{"Dependents", "transitive_dependents", tagLegacy(r.TransitiveDependents, r.LegacyComponents)},
		{"Untested", "untested_components", r.UntestedComponents}, {"Coverage gaps", "coverage_gaps", r.CoverageGaps},
	} {
		if len(group.list) > 0 {
			fmt.Fprintf(w, "%s %s%s\n", group.label, strings.Join(group.list, ", "), r.more(group.name))
		}
	}
	if len(r.Invariants) > 0 {
		fmt.Fprintf(w, "Invariants%s\n", r.more("invariants"))
		for _, rule := range r.Invariants {
			fmt.Fprintf(w, "- %s %s\n", rule.ID, rule.Summary)
		}
	}
	if len(r.Decisions) > 0 {
		fmt.Fprintf(w, "Decisions%s\n", r.more("decisions"))
		for _, d := range r.Decisions {
			label := decisions.Record{ID: d.ID, AmendedBy: d.AmendedBy}.Label()
			fmt.Fprintf(w, "- %s (%s)\n", strings.TrimSpace(label+" "+d.Title), d.Path)
		}
	}
	if len(r.Retirements) > 0 {
		fmt.Fprintf(w, "Retired%s\n", r.more("retirements"))
		for _, note := range r.Retirements {
			fmt.Fprintf(w, "- %s\n", note)
		}
	}
	if len(r.Outcomes) > 0 {
		fmt.Fprintf(w, "Learned here%s\n", r.more("outcomes"))
		for _, o := range r.Outcomes {
			fmt.Fprintf(w, "- %s\n", safeText(outcomeLine(o), false))
		}
	}
	if len(r.Outcomes) == 0 && r.Omitted["outcomes"] > 0 {
		fmt.Fprintf(w, "Omitted %d outcomes, run waypost outcomes list --open.\n", r.Omitted["outcomes"])
	}
	if r.NextRemedy != "" {
		fmt.Fprintf(w, "Remedy %s\n", safeText(r.NextRemedy, false))
	}
	for _, group := range []struct {
		label, name string
		list        []reviewDefinition
	}{{"Skills", "skills", r.Skills}, {"Agents", "agents", r.Agents}} {
		if len(group.list) > 0 {
			fmt.Fprintf(w, "%s%s\n", group.label, r.more(group.name))
			for _, d := range group.list {
				fmt.Fprintf(w, "- %s (%s) %s\n", d.ID, d.Path, d.Description)
				if d.Evidence != "" {
					fmt.Fprintf(w, "  Give it %s.\n", d.Evidence)
				}
			}
		}
	}
	if r.PictureCheck != "" {
		fmt.Fprintf(w, "Pictures %s\n", r.PictureCheck)
	}
	if r.Guidance != "" {
		fmt.Fprintln(w, r.Guidance)
	}
	fmt.Fprintln(w, "Sort each finding")
	for _, c := range r.Contract {
		fmt.Fprintf(w, "- %s: %s %s\n", c.Class, c.Means, c.Then)
	}
	fmt.Fprintf(w, "Loop %s\n", r.LoopRule)
}

func (r *ReviewOutput) more(name string) string {
	if n := r.Omitted[name]; n > 0 {
		return fmt.Sprintf(" (+%d more)", n)
	}
	return ""
}
