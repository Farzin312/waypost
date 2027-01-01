package cli

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/guard"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repoview"
)

// changeInspection attributes one diff for both context and review.
type changeInspection struct {
	project     *project.Snapshot
	snap        *gitdiff.Snapshot
	base        *repoview.View
	plan        changeplan.Plan
	outcomes    decisions.OutcomeLog
	verifyPlan  changeplan.Plan // what verify selects for this diff
	complete    bool
	untested    []string
	gaps        []string
	composition func(rel string) bool
	pictures    []string // filled once by pictureSurface
	pictureDirs []string // the UI contracts those pictures answer to
}

// inspectReview reads the shared policy without local overrides, and only
// presets that are already verified on this machine.
func inspectReview(store *repoview.Store, repo, base string) (*changeInspection, error) {
	view, err := repoview.Working(repo)
	if err != nil {
		return nil, err
	}
	p, err := project.Load(view, config.LoadOptions{Mode: "ci", Offline: true, RequirePinnedRemote: true, ReadOnly: true}, compmap.BuildOptions{})
	if err != nil {
		return nil, err
	}
	return inspectChange(store, p, base)
}

func inspectChange(store *repoview.Store, p *project.Snapshot, base string) (*changeInspection, error) {
	c := &changeInspection{project: p, snap: &gitdiff.Snapshot{}, composition: agentgov.CompositionScope(p.View)}
	var err error
	if p.View.GitDir != "" {
		c.snap, err = gitdiff.InspectWorktree(p.View.Repo, base, "local", p.View.SHA)
	}
	if err != nil {
		return nil, err
	}
	raw := c.snap.Changes
	c.snap.Changes, c.snap.AffectedPaths = projectPaths(p.View.Prefix, raw, c.snap.AffectedPaths)
	var old changeplan.Side
	if c.snap.MergeBaseError != "" {
		c.gaps = append(c.gaps, c.snap.MergeBaseError)
	} else if c.snap.BaseSHA != "" {
		c.base, err = store.Tree(c.snap.BaseSHA)
		if err == nil {
			// Removed files belong to the packages of the base.
			head, base := c.composition, agentgov.CompositionScope(c.base)
			c.composition = func(rel string) bool {
				if _, ok := p.View.Files[rel]; ok {
					return head(rel)
				}
				return base(rel)
			}
			var prior *project.Snapshot
			prior, err = project.Load(c.base, config.LoadOptions{Offline: true}, compmap.BuildOptions{})
			if err == nil {
				old = changeplan.Side{Map: prior.Map, Config: prior.Config()}
				c.complete = true
			}
		}
		if err != nil {
			c.gaps = append(c.gaps, "base snapshot unavailable: "+err.Error())
		}
	}
	head := changeplan.Side{Map: p.Map, Config: p.Config()}
	c.plan = changeplan.Create(old, head, c.snap.Changes, false, c.complete, false)
	c.verifyPlan = c.plan
	if p.View.Prefix != "" {
		// verify still plans with paths from the Git root, and its digest does too.
		c.verifyPlan = changeplan.Create(old, head, raw, false, c.complete, false)
	}
	c.outcomes = decisions.ReadOutcomes(p.View)
	c.untested = changeplan.Untested(c.plan.Changes, project.ProductionFile, project.TestFile)
	return c, nil
}

// projectPaths makes Git root paths relative to a project in a subdirectory,
// like the paths of its view, map and policy. Git already limits the diff to it.
func projectPaths(prefix string, changes []gitdiff.Change, paths []string) ([]gitdiff.Change, []string) {
	if prefix == "" {
		return changes, paths
	}
	changes, paths = slices.Clone(changes), slices.Clone(paths)
	for i := range changes {
		changes[i].Path = strings.TrimPrefix(changes[i].Path, prefix)
		changes[i].OldPath = strings.TrimPrefix(changes[i].OldPath, prefix)
	}
	for i := range paths {
		paths[i] = strings.TrimPrefix(paths[i], prefix)
	}
	return changes, paths
}

// assess gathers the review signals. The guard scan is the only costly one, so
// a caller that needs just the tier skips it once the tier cannot rise.
func (c *changeInspection) assess(allReasons bool) changeplan.ReviewAssessment {
	signals := changeplan.ReviewSignals{Untested: c.untested, PictureSurface: c.pictureSurface(), PlanIncomplete: !c.complete}
	for _, o := range c.outcomes.Outcomes {
		if o.NeedsReview() && o.Covers(c.snap.AffectedPaths, c.plan.Impact.DirectComponents) {
			signals.ReviewOutcomes = append(signals.ReviewOutcomes, o.ID)
		}
	}
	for _, rel := range c.snap.AffectedPaths {
		switch {
		case c.mediaSurface(rel):
			signals.MediaSurface = append(signals.MediaSurface, rel)
		case uiSurface(rel):
			signals.UISurface = append(signals.UISurface, rel)
		}
	}
	if allReasons || changeplan.Assess(c.plan, signals).Tier == changeplan.ReviewNone {
		signals.Staleness = c.staleReferences()
	}
	if allReasons || changeplan.Assess(c.plan, signals).Tier != changeplan.ReviewDeep {
		var gap string
		signals.GuardFindings, gap = c.guardFindings()
		if gap != "" {
			c.gaps = append(c.gaps, gap)
			signals.PlanIncomplete = true
		}
	}
	return changeplan.Assess(c.plan, signals)
}

// mediaSurface covers films, episode and story pages, editor timelines and the source
// of packages that only render video.
func (c *changeInspection) mediaSurface(rel string) bool {
	if movieFile(rel) {
		return c.movieSurface(rel)
	}
	ext := strings.ToLower(path.Ext(rel))
	switch {
	case strings.HasPrefix(rel, "episodes/"), rel == storyPath:
		return true
	case slices.Contains([]string{".otio", ".kdenlive", ".mlt", ".fcpxml"}, ext):
		return true
	case project.TestFile(rel):
		return false
	}
	return (agentgov.UIChanged(rel) || slices.Contains([]string{".ts", ".js", ".mjs"}, ext)) && c.composition(rel)
}

// A film here is a record, a fixture or a try, not one that ships.
var movieDrafts = append([]string{"fixture", "scratch", "tmp", "temp"}, pictureRecords...)

// movieSurface covers a film that was added or changed, wherever it ships. A
// page that shows it still answers for its sharpness as well.
func (c *changeInspection) movieSurface(rel string) bool {
	return c.project.View.Files[rel].Regular() &&
		!slices.ContainsFunc(strings.Split(path.Dir(strings.ToLower(rel)), "/"), func(dir string) bool { return slices.Contains(movieDrafts, dir) })
}

func movieFile(rel string) bool {
	return slices.Contains([]string{".mp4", ".mov", ".webm", ".m4v"}, strings.ToLower(path.Ext(rel)))
}

// uiSurface covers interface source and design notes. A decision log or code
// that happens to live in design/ is not something to look at.
func uiSurface(rel string) bool {
	if project.TestFile(rel) {
		return false
	}
	return agentgov.UIChanged(rel) ||
		strings.HasPrefix(rel, "design/") && rel != "design/decisions.md" && !project.ProductionFile(rel)
}

// guardFindings lists what this change adds or touches. The scan reads the
// whole view because migrations only make sense together. A finding elsewhere
// counts when the base did not have it. Recorded debt and advisories do not.
func (c *changeInspection) guardFindings() (items []string, gap string) {
	cfg := c.project.Config()
	if cfg == nil || cfg.GuardPolicy == nil || len(c.snap.Changes) == 0 {
		return nil, ""
	}
	report, _ := guard.Inspect(c.project.View, cfg.GuardPolicy, c.snap.Changes)
	if len(report.Diagnostics) > 0 {
		gap = "guard scan incomplete: " + report.Diagnostics[0]
	}
	var before map[string]int
	seen := make(map[string]int)
	for _, f := range report.Findings {
		seen[f.Fingerprint] += f.Count
		if f.Advisory || f.Grandfathered {
			continue
		}
		touched := slices.Contains(c.snap.AffectedPaths, f.Path)
		if !touched || report.Mode == "warn" {
			// Warn mode tolerates old findings, so only new ones matter there.
			if c.base == nil && !touched {
				continue
			}
			if before == nil {
				before = make(map[string]int)
				if c.base != nil {
					for _, old := range guard.Analyze(c.base, cfg.GuardPolicy, nil).Findings {
						before[old.Fingerprint] += old.Count
					}
				}
			}
			if seen[f.Fingerprint] <= before[f.Fingerprint] {
				continue
			}
		}
		item := f.Code + " " + f.Path
		if f.Line > 0 {
			item += fmt.Sprintf(":%d", f.Line)
		}
		items = append(items, item)
	}
	return items, gap
}
