package cli

import (
	"errors"
	"flag"
	"io"
	"path/filepath"
	"slices"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/presets"
	"github.com/Farzin312/waypost/internal/repoview"
)

const (
	reviewBytes         = 16 << 10
	reviewLoopRule      = "Reproduce each finding before editing. For a confirmed defect, look for the pattern in waypost outcomes. Fix the source and test the failure and a valid case. If a tradeoff needs judgement, refine the existing skill or record a scoped question with waypost outcomes add --remedy-kind review. Rerun waypost verify, stop when clean or after 2 passes, and disclose anything unresolved."
	maxReviewInvariants = 8
	maxReviewSkills     = 6
	maxReviewAgents     = 4
	maxReviewDecisions  = 4
)

// ReviewOutput is the JSON payload emitted by `waypost review`. It holds only
// what adapts to this project and diff.
type ReviewOutput struct {
	SchemaVersion        string                    `json:"schema_version"`
	BaseRef              string                    `json:"base_ref,omitempty"`
	BaseSHA              string                    `json:"base_sha,omitempty"`
	HeadSHA              string                    `json:"head_sha,omitempty"`
	Dirty                bool                      `json:"dirty"`
	Tier                 string                    `json:"tier"`
	MaxPasses            int                       `json:"max_passes"`
	Reasons              []changeplan.ReviewReason `json:"reasons"`
	DirectComponents     []string                  `json:"direct_components,omitempty"`
	TransitiveDependents []string                  `json:"transitive_dependents,omitempty"`
	UntestedComponents   []string                  `json:"untested_components,omitempty"`
	Invariants           []contextRule             `json:"invariants,omitempty"`
	Decisions            []reviewDecision          `json:"decisions,omitempty"`
	Retirements          []retirementNote          `json:"retirements,omitempty"`
	Skills               []reviewDefinition        `json:"skills,omitempty"`
	Agents               []reviewDefinition        `json:"agents,omitempty"`
	Outcomes             []decisions.Outcome       `json:"outcomes,omitempty"`
	NextRemedy           string                    `json:"next_remedy,omitempty"`
	LegacyComponents     map[string]string         `json:"legacy_components,omitempty"`
	Contract             []reviewClass             `json:"review_contract,omitempty"`
	PictureCheck         string                    `json:"picture_check,omitempty"`
	Guidance             string                    `json:"guidance,omitempty"`
	LoopRule             string                    `json:"loop_rule,omitempty"`
	CoverageGaps         []string                  `json:"coverage_gaps,omitempty"`
	Omitted              map[string]int            `json:"omitted,omitempty"`
}

type reviewDecision struct {
	ID        string   `json:"id,omitempty"`
	Title     string   `json:"title"`
	Path      string   `json:"path"`
	AmendedBy []string `json:"amended_by,omitempty"`
}

func runReview(args []string, w io.Writer) error {
	f := flag.NewFlagSet("review", flag.ContinueOnError)
	dir := f.String("dir", ".", "repository root directory")
	base := f.String("base", "", "base ref for change attribution")
	format := f.String("format", "text", "text or json")
	if err := parseCommandFlags(f, args, w); err != nil {
		return err
	}
	if f.NArg() != 0 || *format != "text" && *format != "json" {
		return errors.New("invalid review arguments")
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	store := repoview.NewStore(abs)
	defer store.Close()
	change, err := inspectReview(store, abs, *base)
	if err != nil {
		return err
	}
	if change.snap.MergeBaseError != "" {
		// Without the requested base there is no diff to assess.
		return errors.New(change.snap.MergeBaseError)
	}
	out := change.review()
	raw, err := out.bound()
	if err != nil {
		return err
	}
	if *format == "json" {
		_, err = w.Write(raw)
		return err
	}
	renderReview(w, out)
	return nil
}

func (c *changeInspection) review() *ReviewOutput {
	assessment := c.assess(true)
	out := &ReviewOutput{
		SchemaVersion: "1", BaseRef: clip(c.snap.BaseRef, 160), BaseSHA: c.snap.BaseSHA, HeadSHA: c.snap.HeadSHA, Dirty: c.snap.Dirty,
		Tier: assessment.Tier, MaxPasses: assessment.MaxPasses, Reasons: assessment.Reasons,
		DirectComponents: c.plan.Impact.DirectComponents, TransitiveDependents: c.plan.Impact.TransitiveDependents,
		UntestedComponents: c.untested, Omitted: make(map[string]int),
	}
	if out.Tier != changeplan.ReviewNone {
		out.LoopRule = reviewLoopRule
		out.Contract = reviewContract(c.project.Config() != nil && len(c.project.Config().Retirements) > 0)
		out.LegacyComponents = legacyTags(c.project.Map, out.DirectComponents, out.TransitiveDependents)
		if out.because("picture_surface") {
			out.PictureCheck = c.pictureCheck()
		}
		out.addInvariants(c)
		out.addDecisions(c)
		out.addRetirements(c)
		out.addOutcomes(c)
		out.addDefinitions(c)
		if c.base != nil && slices.ContainsFunc(c.snap.AffectedPaths, config.IsGuidance) {
			if growth := agentgov.Scan(c.project.View).GrowthSince(agentgov.Scan(c.base)); growth.Incomplete || growth.Words > 0 || growth.Always > 0 {
				out.Guidance = clip(describeGrowth(&growth), 640)
			}
		}
	}
	out.CoverageGaps = slices.Clone(c.gaps)
	return out
}

// addInvariants prefers rules whose proof tests live in the impacted code, then
// project rules without a location. A rule proven elsewhere is left out.
// Preset rules apply everywhere, so they only stand in when nothing else does.
func (r *ReviewOutput) addInvariants(c *changeInspection) {
	impacted := append(slices.Clone(r.DirectComponents), r.TransitiveDependents...)
	var scoped, global, inherited []contextRule
	for _, rule := range c.plan.Invariants {
		item := contextRule{clip(rule.ID, 96), clip(rule.Summary, 220)}
		located, hit := false, false
		if rule.VerifiedBy != nil {
			for _, test := range c.proofTests(rule.VerifiedBy.Tests) {
				owners := c.project.Map.OwnersOf(test)
				located = located || len(owners) > 0
				hit = hit || slices.Contains(c.snap.AffectedPaths, test) ||
					slices.ContainsFunc(owners, func(id string) bool { return slices.Contains(impacted, id) })
			}
		}
		switch {
		case hit:
			scoped = append(scoped, item)
		case located:
		case presets.IsBuiltin(c.project.Policy.RuleOrigins[rule.ID].Source):
			inherited = append(inherited, item)
		default:
			global = append(global, item)
		}
	}
	r.Invariants = append(scoped, global...)
	if len(r.Invariants) == 0 {
		r.Invariants = inherited
	}
	r.Invariants = capped(r, "invariants", r.Invariants, maxReviewInvariants)
}

// proofTests expands the globs of a rule like project.ValidateProofs does. It
// adds changed paths, so a test that this change deletes still counts.
func (c *changeInspection) proofTests(globs []string) []string {
	matcher := compmap.CompileGlobs(globs)
	var tests []string
	for rel, file := range c.project.View.Files {
		if file.Regular() && (file.Tracked || c.project.View.GitDir == "") && compmap.MatchCompiled(matcher, rel) {
			tests = append(tests, rel)
		}
	}
	for _, rel := range c.snap.AffectedPaths {
		if compmap.MatchCompiled(matcher, rel) {
			tests = append(tests, rel)
		}
	}
	return tests
}

// addDecisions keeps records whose scope names the changed code. The changed
// context lists the project-wide ones.
func (r *ReviewOutput) addDecisions(c *changeInspection) {
	records := slices.DeleteFunc(decisions.Discover(c.project.View).Records, func(d decisions.Record) bool { return len(d.Scope) == 0 })
	selected, omitted := decisions.SelectForChanges(records, c.snap.AffectedPaths, r.DirectComponents, maxReviewDecisions)
	for _, d := range selected {
		r.Decisions = append(r.Decisions, reviewDecision{clip(d.ID, 96), clip(d.Title, 160), clip(d.Path, 160), clipList(d.AmendedBy, 4)})
	}
	if omitted > 0 {
		r.Omitted["decisions"] = omitted
	}
}

// wants matches the words of an unscoped definition to this review. A visual or
// media review only helps when such work changed.
func (r *ReviewOutput) wants(words []string) bool {
	has := func(list []string) bool {
		return slices.ContainsFunc(words, func(word string) bool { return slices.Contains(list, word) })
	}
	ui, media := r.because("ui_surface") || r.because("picture_surface"), r.because("media_surface")
	if visual, film := has(visualWords), has(mediaWords); visual || film {
		return visual && (ui || media) || film && media
	}
	return has(reviewWords) || has(securityWords) && r.Tier == changeplan.ReviewDeep
}

func (r *ReviewOutput) because(code string) bool {
	return slices.ContainsFunc(r.Reasons, func(reason changeplan.ReviewReason) bool { return reason.Code == code })
}
