package cli

import (
	"bytes"
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/presets"
	"github.com/Farzin312/waypost/internal/repoview"
	"gopkg.in/yaml.v3"
)

const (
	reviewBytes         = 16 << 10
	reviewLoopRule      = "Reproduce each finding before editing, fix confirmed defects, rerun waypost verify, stop when clean or after 2 passes, and disclose anything unresolved."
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

type reviewDefinition struct {
	ID          string `json:"id"`
	Category    string `json:"category"`
	Path        string `json:"path"`
	Description string `json:"description,omitempty"`
	Evidence    string `json:"evidence,omitempty"` // what a reviewer needs to be given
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
		if c.base != nil && slices.ContainsFunc(c.snap.AffectedPaths, isGuidance) {
			if growth := agentgov.Scan(c.project.View).GrowthSince(agentgov.Scan(c.base)); growth.Incomplete || growth.Words > 0 || growth.Always > 0 {
				out.Guidance = clip(describeGrowth(&growth), 640)
			}
		}
	}
	out.CoverageGaps = slices.Clone(c.gaps)
	return out
}

func isGuidance(rel string) bool {
	return rel == "AGENTS.md" || rel == "CLAUDE.md" || strings.HasPrefix(rel, config.CanonicalSkillsDir+"/") || strings.HasPrefix(rel, config.CanonicalAgentsDir+"/")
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

var (
	reviewWords   = []string{"review", "reviewer", "reviews", "audit", "auditor", "critic", "critique"}
	securityWords = []string{"security", "threat", "pentest"}
	visualWords   = []string{"visual", "visuals", "ui", "ux", "accessibility", "a11y"}
	mediaWords    = []string{"cut", "scene", "scenes", "story", "video", "film", "episode", "audio", "sound"}

	// A definition with one of these findings must not steer a review.
	unsafeDefinition = []string{"hidden_text", "skill_digest_mismatch", "invalid_definition", "agent_tools", "expired_crutch", "superseded_definition"}
)

// addDefinitions lists the project's own skills and agents that fit the change:
// eligible automatic entries, then declared scopes that overlap it, then review
// definitions recognized by id or tag.
func (r *ReviewOutput) addDefinitions(c *changeInspection) {
	view, cfg := c.project.View, c.project.Config()
	report, _ := agentgov.Inspect(view, cfg, c.project.Map, time.Now().UTC())
	if report.Incomplete {
		c.gaps = append(c.gaps, "skills and agents not fully scanned, run waypost skills")
		return
	}
	unsafe := make(map[string]bool)
	for _, f := range report.Findings {
		if slices.Contains(unsafeDefinition, f.Code) {
			unsafe[f.Subject] = true
		}
	}
	type scope struct{ paths, components []string }
	scopes := make(map[string]scope)
	if cfg != nil {
		for _, s := range cfg.Skills {
			if s.Source == "repo" {
				scopes["skill:"+s.ID] = scope{s.Paths, s.Components}
			}
		}
		for _, a := range cfg.Agents {
			scopes["agent:"+a.ID] = scope{a.Paths, a.Components}
		}
	}
	auto := make(map[string]bool)
	for _, e := range report.Eligible(c.snap.AffectedPaths, r.DirectComponents, *cfg.GovernanceLimits().MaxAutoEntries) {
		auto[e.Category+":"+e.ID] = true
	}

	type candidate struct {
		reviewDefinition
		rank int
	}
	var found []candidate
	for _, rel := range view.Paths() {
		category, id := definitionAt(rel)
		name := category + ":" + id
		if id == "" || !config.ValidDefinitionID(id) || !view.Files[rel].Regular() || unsafe[name] {
			continue
		}
		description, tags := definitionHeader(view, rel)
		item := candidate{reviewDefinition{ID: id, Category: category, Path: rel, Description: clip(description, 240)}, 2}
		if category == "agent" {
			item.Evidence = r.evidenceFor(id, description)
		}
		s := scopes[name]
		globs := compmap.CompileGlobs(s.paths)
		switch {
		case auto[name]:
			item.rank = 0
		case len(s.paths)+len(s.components) > 0:
			item.rank = 1
			if !slices.ContainsFunc(c.snap.AffectedPaths, func(p string) bool { return compmap.MatchCompiled(globs, p) }) &&
				!slices.ContainsFunc(r.DirectComponents, func(id string) bool { return slices.Contains(s.components, id) }) {
				continue
			}
		case category == "agent":
			if !r.reviews(id, description, c.snap.AffectedPaths) {
				continue
			}
		case !r.wants(append(tags, strings.Split(id, "-")...)):
			continue
		}
		found = append(found, item)
	}
	slices.SortStableFunc(found, func(a, b candidate) int { return cmp.Or(cmp.Compare(a.rank, b.rank), strings.Compare(a.ID, b.ID)) })
	for _, item := range found {
		if item.Category == "skill" {
			r.Skills = append(r.Skills, item.reviewDefinition)
		} else {
			r.Agents = append(r.Agents, item.reviewDefinition)
		}
	}
	r.Skills = capped(r, "skills", r.Skills, maxReviewSkills)
	r.Agents = capped(r, "agents", r.Agents, maxReviewAgents)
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

func definitionAt(rel string) (category, id string) {
	if rest, ok := strings.CutPrefix(rel, config.CanonicalSkillsDir+"/"); ok {
		id, file, _ := strings.Cut(rest, "/")
		if file == "SKILL.md" {
			return "skill", id
		}
	} else if rest, ok := strings.CutPrefix(rel, config.CanonicalAgentsDir+"/"); ok && !strings.Contains(rest, "/") {
		if id, ok := strings.CutSuffix(rest, ".md"); ok {
			return "agent", id
		}
	}
	return "", ""
}

// definitionHeader reads the description and tags. The governance scan already
// rejected definitions whose frontmatter is invalid.
func definitionHeader(view *repoview.View, rel string) (description string, tags []string) {
	raw, err := view.Read(rel, 512<<10)
	if err != nil {
		return "", nil
	}
	_, rest, _ := strings.Cut(strings.ReplaceAll(string(raw), "\r\n", "\n"), "---\n")
	header, _, _ := strings.Cut(rest, "\n---")
	var fields struct {
		Description string            `yaml:"description"`
		Metadata    map[string]string `yaml:"metadata"`
	}
	if yaml.Unmarshal([]byte(header), &fields) != nil {
		return "", nil
	}
	for _, key := range []string{"tags", "category"} {
		tags = append(tags, strings.FieldsFunc(strings.ToLower(fields.Metadata[key]), func(c rune) bool {
			return (c < 'a' || c > 'z') && (c < '0' || c > '9')
		})...)
	}
	return strings.Join(strings.Fields(fields.Description), " "), tags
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
		{"transitive_dependents", &r.TransitiveDependents, 16, 96}, {"direct_components", &r.DirectComponents, 16, 96},
		{"untested_components", &r.UntestedComponents, 12, 96}, {"coverage_gaps", &r.CoverageGaps, 4, 200},
	}
	for _, group := range lists {
		*group.list = slices.Clone(capped(r, group.name, *group.list, group.limit))
		for i, value := range *group.list {
			(*group.list)[i] = clip(value, group.width)
		}
	}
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
			fmt.Fprintf(w, "- %s\n", outcomeLine(o))
		}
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
