package cli

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repoview"
	"gopkg.in/yaml.v3"
)

type reviewDefinition struct {
	ID          string `json:"id"`
	Category    string `json:"category"`
	Path        string `json:"path"`
	Description string `json:"description,omitempty"`
	Evidence    string `json:"evidence,omitempty"` // what a reviewer needs to be given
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
