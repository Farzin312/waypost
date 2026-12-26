package agentgov

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repopath"
)

type Entry struct {
	ID          string   `json:"id"`
	Category    string   `json:"category"`
	Path        string   `json:"path"`
	Description string   `json:"description,omitempty"`
	Trigger     string   `json:"trigger,omitempty"`
	Paths       []string `json:"paths,omitempty"`
	Components  []string `json:"components,omitempty"`
}

type Finding struct {
	BaselineEntry
	Message       string `json:"message"`
	Advisory      bool   `json:"advisory,omitempty"`
	Grandfathered bool   `json:"grandfathered,omitempty"`
}

type Report struct {
	Mode           string    `json:"mode"`
	Skills         int       `json:"skills"`
	Agents         int       `json:"agents"`
	Auto           int       `json:"auto"`
	Incomplete     bool      `json:"incomplete"`
	Findings       []Finding `json:"findings"`
	Grandfathered  int       `json:"grandfathered"`
	Resolved       int       `json:"resolved"`
	Blocking       int       `json:"blocking"`
	Reading        Reading   `json:"reading"`
	policyDisabled bool
	entries        []Entry
	considered     []candidate // every definition and registration, for Route
	proofs         []string    // the checks and rules that guidance can name
}

type metadata struct {
	kind, purpose, review, trigger string
	digest                         string
	readOnly                       bool
	paths, components, superseded  []string
}

func key(category, id string) string { return category + ":" + id }

// RetireCommand names the command that previews the removal of a definition such
// as skill:id. Adding --apply is left to whoever has read the preview. It is
// empty for any other subject, including an id that is unsafe to repeat.
func RetireCommand(subject string) string {
	category, id, _ := strings.Cut(subject, ":")
	if !config.ValidDefinitionID(id) || category != "skill" && category != "agent" {
		return ""
	}
	if category == "agent" {
		return "waypost skills retire " + id + " --agent"
	}
	return "waypost skills retire " + id
}

func retireHint(subject string) string {
	if command := RetireCommand(subject); command != "" {
		return " with " + command
	}
	return ""
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

func definitionMetadata(cfg *config.Config) map[string]metadata {
	out := make(map[string]metadata)
	if cfg == nil {
		return out
	}
	for _, s := range cfg.Skills {
		if s.Source == "repo" {
			out[key("skill", s.ID)] = metadata{kind: s.Kind, review: s.ReviewAfter, trigger: s.Trigger, digest: s.SHA256,
				paths: s.Paths, components: s.Components, superseded: s.SupersededBy}
		}
	}
	for _, a := range cfg.Agents {
		out[key("agent", a.ID)] = metadata{kind: a.Kind, purpose: a.Purpose, review: a.ReviewAfter,
			trigger: a.Trigger, readOnly: a.ReadOnly, paths: a.Paths, components: a.Components, superseded: a.SupersededBy}
	}
	return out
}

func newFinding(code, subject, detail, message string, measure int, advisory bool) Finding {
	raw, _ := json.Marshal([]string{code, subject, detail})
	sum := sha256.Sum256(raw)
	return Finding{BaselineEntry: BaselineEntry{Code: code, Subject: subject, Fingerprint: hex.EncodeToString(sum[:]), Measure: measure},
		Message: message, Advisory: advisory}
}

func (r *Report) add(code, subject, detail, message string, measure int, advisory bool) {
	r.Findings = append(r.Findings, newFinding(code, subject, detail, message, measure, advisory))
}

func (r *Report) incomplete(subject string) {
	if !r.Incomplete {
		r.add("scan_incomplete", subject, "", "governance analysis exceeded its work limit", 1, false)
	}
	r.Incomplete = true
}

// Evaluate applies governance policy to the same inventory for local inspection
// and for each CI policy floor. A supplied floor preserves base metadata for
// definitions still present and base proof bindings for replacement checks.
func (i *Inventory) Evaluate(cfg *config.Config, cm *compmap.Map, now time.Time, floor *config.Config) Report {
	limits := cfg.GovernanceLimits()
	registered := definitionMetadata(cfg)
	proofs := cfg.ActiveProofs()
	if floor != nil {
		limits = floor.GovernanceLimits()
		proofs = floor.ActiveProofs()
		for name, m := range definitionMetadata(floor) {
			if _, exists := i.definitions[name]; exists {
				registered[name] = m
			}
		}
	}
	r := Report{Mode: limits.Mode, Incomplete: i.incomplete, Findings: append([]Finding{}, i.findings...), proofs: proofNames(cfg)}
	componentIDs := make(map[string]bool)
	if cm != nil {
		for _, c := range cm.Components {
			componentIDs[c.ID] = true
		}
	}
	for _, name := range sortedKeys(registered) {
		m := registered[name]
		category, id, _ := strings.Cut(name, ":")
		dir := config.CanonicalSkillsDir
		if category == "agent" {
			dir = config.CanonicalAgentsDir
		}
		if !config.ValidDefinitionID(id) {
			r.add("missing_metadata", name, "id", "use a lowercase hyphenated definition id of at most 64 characters", 1, false)
		} else if !i.view.Files[definitionPath(dir, category, id)].Regular() {
			r.add("missing_definition", name, "", "create "+definitionPath(dir, category, id)+" or remove its registration", 1, false)
		}
		r.checkMetadata(name, m, componentIDs, proofs, now.UTC().Format(time.DateOnly))
	}
	var triggers []triggerEntry
	work := 2_000_000
	autoEligible := make(map[string]bool)
	bad := make(map[string]bool)
	seen := make(map[string]bool)
	for _, name := range sortedKeys(i.definitions) {
		d := i.definitions[name]
		m, managed := registered[name]
		seen[name] = true
		r.count(d.Category, m.trigger)
		r.checkDefinition(name, d, m, managed, limits)
		if !managed || d.err != "" || !strings.HasPrefix(d.Path, ".agents/") {
			continue
		}
		d.Trigger, d.Paths, d.Components = m.trigger, m.paths, m.components
		if d.Trigger == "" {
			d.Trigger = "on-demand"
		}
		tr, eligible := r.analyzeTrigger(d.Entry, i.paths, cm, &work)
		if tr.tokens != nil {
			triggers = append(triggers, tr)
		}
		if eligible {
			autoEligible[name] = true
		}
	}
	// A dangling registration still spends an inventory and auto slot.
	for name, m := range registered {
		if !seen[name] {
			category, _, _ := strings.Cut(name, ":")
			r.count(category, m.trigger)
		}
	}
	for _, budget := range []struct {
		subject      string
		count, limit int
	}{
		{"skills", r.Skills, *limits.MaxSkills}, {"agents", r.Agents, *limits.MaxAgents}, {"auto", r.Auto, *limits.MaxAutoEntries},
	} {
		if budget.count > budget.limit {
			r.add("inventory_budget", budget.subject, "", fmt.Sprintf("%d entries exceed the limit of %d", budget.count, budget.limit), budget.count, false)
		}
	}
	r.compareTriggers(triggers, &work)
	i.stackFindings(&r, cfg, registered)
	i.codexFindings(&r, registered)
	r.Findings = append(append(r.Findings, i.instructions...), i.deadLinks...)
	r.Reading = i.Reading()
	i.readingFindings(&r, limits.MaxSkillWords)
	i.budgetFindings(&r, limits)
	i.crutchFindings(&r, now.UTC().Format(time.DateOnly))
	if missing := i.unmirrored; len(missing) > 0 && i.usesClaude() {
		names := make([]string, len(missing))
		for n, m := range missing {
			names[n] = path.Base(m.Path)
		}
		r.add("missing_mirror", ".claude", "", fmt.Sprintf("Claude Code cannot load %s, run waypost skills mirror --apply", strings.Join(names, ", ")), len(missing), true)
	}
	for _, f := range r.Findings {
		if !f.Advisory {
			bad[f.Subject] = true
		}
	}
	r.policyDisabled = cfg == nil || cfg.AgentsPolicy == nil
	if !r.Incomplete && !r.policyDisabled {
		for _, tr := range triggers {
			name := key(tr.Category, tr.ID)
			if autoEligible[name] && !bad[name] && !bad[tr.Path] {
				r.entries = append(r.entries, tr.Entry)
			}
		}
	}
	r.considered = i.candidates(registered)
	r.finalize(nil)
	return r
}

func (r *Report) count(category, trigger string) {
	if category == "skill" {
		r.Skills++
	} else {
		r.Agents++
	}
	if trigger == "auto" {
		r.Auto++
	}
}

func (r *Report) checkMetadata(name string, m metadata, components, proofs map[string]bool, today string) {
	if m.kind == "" {
		r.add("missing_metadata", name, "", "give the registered definition a kind", 1, false)
	}
	if m.kind == "crutch" {
		switch {
		case m.review == "":
			r.add("missing_review_date", name, "", "give the crutch a UTC review_after date", 1, false)
		case today > m.review:
			r.add("expired_crutch", name, "", "review_after "+m.review+" has passed; prune or reevaluate the crutch"+retireHint(name), 1, false)
		}
	}
	for _, glob := range m.paths {
		if err := repopath.ValidateGlob(glob); err != nil {
			r.add("invalid_scope", name, glob, err.Error(), 1, false)
		}
	}
	for _, c := range m.components {
		if !components[c] {
			r.add("invalid_scope", name, c, fmt.Sprintf("unknown component %q", c), 1, false)
		}
	}
	for _, replacement := range m.superseded {
		if proofs[replacement] {
			r.add("superseded_definition", name, replacement, "prune the definition"+retireHint(name)+" or document the gap remaining after "+replacement, 1, false)
		} else {
			r.add("missing_metadata", name, replacement, "superseded_by must reference an active required check or enabled boundary rule", 1, false)
		}
	}
}

// ExpiredPolicy lists crutches past their review date that have no repository
// definition: rules and external skills. The inventory reports the others.
func ExpiredPolicy(cfg *config.Config, now time.Time) []string {
	today := now.UTC().Format(time.DateOnly)
	var expired []string
	check := func(name, kind, review string) {
		if kind == "crutch" && review != "" && review < today {
			expired = append(expired, name+" review date passed "+review)
		}
	}
	for _, rule := range cfg.Rules {
		check("rule:"+rule.ID, rule.Kind, rule.ReviewAfter)
	}
	for _, skill := range cfg.Skills {
		if skill.Source != "repo" {
			check("skill:"+skill.ID, skill.Kind, skill.ReviewAfter)
		}
	}
	return expired
}

// NextReview returns the first crutch or retirement review date that has not passed, or "".
func NextReview(cfg *config.Config, now time.Time) string {
	if cfg == nil {
		return ""
	}
	today, next := now.UTC().Format(time.DateOnly), ""
	check := func(kind, review string) {
		if kind == "crutch" && review >= today && (next == "" || review < next) {
			next = review
		}
	}
	for _, rule := range cfg.Rules {
		check(rule.Kind, rule.ReviewAfter)
	}
	for _, skill := range cfg.Skills {
		check(skill.Kind, skill.ReviewAfter)
	}
	for _, agent := range cfg.Agents {
		check(agent.Kind, agent.ReviewAfter)
	}
	// Every retirement is a crutch: it can go once nobody remembers the old way.
	for _, r := range cfg.Retirements {
		check("crutch", r.ReviewAfter)
	}
	return next
}

func (r *Report) checkDefinition(name string, d definition, m metadata, managed bool, limits config.AgentsPolicyConfig) {
	if m.digest != "" && d.digest != m.digest {
		r.add("skill_digest_mismatch", name, "", "SKILL.md differs from its registered sha256", 1, false)
	}
	if !managed {
		r.add("missing_metadata", name, "", "register the canonical definition and give it a kind", 1, false)
	}
	if d.err != "" {
		r.add("invalid_definition", name, d.err, d.Path+": "+d.err, 1, false)
	}
	for _, field := range d.unknown {
		r.add("unknown_frontmatter", name, field, fmt.Sprintf("%s has unsupported frontmatter field %q", d.Path, field), 1, false)
	}
	// "inherit" follows the session, so it never goes stale. The model is part of
	// the fingerprint, so a baseline cannot cover a move from one pin to another.
	if d.model != "" && d.model != "inherit" {
		r.add("pinned_model", name, d.model, fmt.Sprintf("%s sets model %q: do not pin a model in a repo skill or subagent; describe what the job needs and let routing pick the latest model", d.Path, d.model), 1, false)
	}
	lineLimit := 120
	if d.Category == "skill" {
		lineLimit = *limits.MaxSkillLines
	}
	if d.lines > lineLimit {
		r.add("definition_size", name, "", fmt.Sprintf("%s is %d lines (limit %d)", d.Path, d.lines, lineLimit), d.lines, false)
	} else if d.Category == "skill" && d.lines > min(120, lineLimit) {
		r.add("definition_size", name, "advisory", fmt.Sprintf("%s is %d lines; move detail to references/", d.Path, d.lines), d.lines, true)
	}
	if limit := limits.MaxSkillWords; d.Category == "skill" && limit != nil && d.words > *limit {
		r.add("definition_size", name, "words", fmt.Sprintf("%s is %d words (limit %d)", d.Path, d.words, *limit), d.words, false)
	}
	if d.descriptionChars > *limits.MaxDescriptionChars {
		r.add("description_size", name, "", fmt.Sprintf("%s description is %d characters (limit %d)", d.Path, d.descriptionChars, *limits.MaxDescriptionChars), d.descriptionChars, false)
	}
	n := prohibitions(d.body)
	orders := (n >= adviseProhibitions || d.prohibitionCount >= 6) && !r.grounded(d.body)
	switch {
	case orders && n >= adviseProhibitions:
		r.addProhibitions(name, d.Path, n)
	case orders || d.colorCount >= 8:
		r.add("scar_tissue", name, "", "move repeated prohibitions or styling literals into a test, contract, or reference", max(d.colorCount, d.prohibitionCount), true)
	}
	for _, h := range d.hidden {
		r.Findings = append(r.Findings, h.finding(name))
	}
	for _, ref := range d.invalidReferences {
		r.add("invalid_definition", name, ref, fmt.Sprintf("%s reference %q must name a regular file under references/", d.Path, ref), 1, false)
	}
	if d.Category == "skill" && d.err == "" && len(d.placeholders) > 0 {
		r.add("skill_arg_placeholder", name, "", fmt.Sprintf("%s has %s in code; Claude Code replaces $N with $ARGUMENTS[N] when the skill is invoked with arguments, so escape it as \\$N, reword it or declare argument-hint", d.Path, strings.Join(d.placeholders, ", ")), len(d.placeholders), true)
	}
	if d.Category == "agent" && d.err == "" {
		if d.toolsString {
			r.add("agent_tools_format", name, "", d.Path+" gives tools as a string; use a YAML list such as tools: [Read, Grep, Glob], which YAML-compliant agent harnesses (such as Claude Code and Antigravity) accept", 1, true)
		}
		if m.purpose == "tool-restriction" && len(d.tools) == 0 {
			r.add("agent_tools", name, "empty", "tool-restriction agents require an explicit non-empty tools allowlist", 1, false)
		}
		if m.readOnly && (len(d.tools) == 0 || slices.ContainsFunc(d.tools, func(tool string) bool {
			return tool != "Read" && tool != "Grep" && tool != "Glob"
		})) {
			r.add("agent_tools", name, "read-only", "read_only agents must explicitly allow only Read, Grep, or Glob", 1, false)
		}
		if len(d.skills) > 0 {
			r.add("agent_preload", name, "", "remove skill preloads to keep the agent context isolated", len(d.skills), false)
		}
	}
}

// Eligible returns bounded, scoped auto definitions for the changed context.
func (r Report) Eligible(paths, components []string, limit int) []Entry {
	var out []Entry
	for _, e := range r.entries {
		if len(out) >= limit {
			break
		}
		if !e.applies(paths, components) {
			continue
		}
		// Scope is used for matching and need not be repeated in the context.
		e.Paths, e.Components = nil, nil
		data, _ := json.Marshal(append(out, e))
		if len(data) <= maxContextEntryBytes {
			out = append(out, e)
		}
	}
	return out
}

func (e Entry) applies(paths, components []string) bool {
	globs := compmap.CompileGlobs(e.Paths)
	return slices.ContainsFunc(paths, func(p string) bool { return compmap.MatchCompiled(globs, p) }) ||
		slices.ContainsFunc(components, func(c string) bool { return slices.Contains(e.Components, c) })
}
