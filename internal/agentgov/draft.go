package agentgov

import (
	"fmt"
	"time"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
)

// Draft is a definition that is planned and not written yet.
type Draft struct {
	Category, ID, Kind, Purpose, ReviewAfter, Trigger string
	ReadOnly                                          bool
	Paths, Components                                 []string
	Text                                              []byte
}

// Path is where the canonical definition belongs.
func (d Draft) Path() string {
	for _, root := range roots {
		if root.category == d.Category {
			return definitionPath(root.canonical, d.Category, d.ID)
		}
	}
	return ""
}

// VetDraft applies the project's own rules to a draft, so that a new definition
// is not the next finding. Similar descriptions stay advice unless both are
// automatic, exactly as they would be once the file exists.
func (i *Inventory) VetDraft(cfg *config.Config, cm *compmap.Map, draft Draft, now time.Time) Report {
	name, limits := key(draft.Category, draft.ID), cfg.GovernanceLimits()
	current := i.Evaluate(cfg, cm, now, nil)
	r := Report{Mode: "enforce", Findings: []Finding{}, proofs: proofNames(cfg)}
	components := make(map[string]bool)
	if cm != nil {
		for _, c := range cm.Components {
			components[c.ID] = true
		}
	}
	m := metadata{kind: draft.Kind, purpose: draft.Purpose, review: draft.ReviewAfter, trigger: draft.Trigger, readOnly: draft.ReadOnly,
		paths: draft.Paths, components: draft.Components}
	d := definition{Entry: Entry{ID: draft.ID, Category: draft.Category, Path: draft.Path(), Trigger: draft.Trigger, Paths: draft.Paths, Components: draft.Components}}
	d.parse(draft.Text, i.view)
	r.checkDefinition(name, d, m, true, limits)
	// Existing pages contribute to the totals. Only the new page needs its
	// individual limit checked, so unrelated agent debt stays out of the draft.
	var proposed Inventory
	proposed.addPage(page{path: d.Path, owner: name, text: string(draft.Text)})
	r.Reading = current.Reading
	r.Reading.Descriptions += countWords(d.Description)
	if draft.Category == "agent" {
		r.Reading.Agents += proposed.pages[0].words
	} else {
		r.Reading.Skills += proposed.pages[0].words
	}
	beforeBudget := len(r.Findings)
	proposed.budgetFindings(&r, limits)
	if limits.Mode == "warn" {
		for idx := beforeBudget; idx < len(r.Findings); idx++ {
			if r.Findings[idx].Code == budgetCode {
				r.Findings[idx].Advisory = true
			}
		}
	}
	r.checkMetadata(name, m, components, nil, now.UTC().Format(time.DateOnly))
	if current.Incomplete {
		r.incomplete("existing inventory")
	}
	work := 2_000_000
	if tr, _ := r.analyzeTrigger(d.Entry, i.paths, cm, &work); tr.tokens != nil {
		var others Report // their own findings are not about the draft
		registered := definitionMetadata(cfg)
		for _, other := range sortedKeys(i.definitions) {
			o, m := i.definitions[other], registered[other]
			if o.err != "" {
				continue
			}
			o.Trigger, o.Paths, o.Components = m.trigger, m.paths, m.components
			if existing, _ := others.analyzeTrigger(o.Entry, i.paths, cm, &work); existing.tokens != nil {
				r.compareTriggers([]triggerEntry{tr, existing}, &work)
			}
		}
	}
	count, limit, subject := current.Skills+1, *limits.MaxSkills, "skills"
	if draft.Category == "agent" {
		count, limit, subject = current.Agents+1, *limits.MaxAgents, "agents"
	}
	budget := func(subject string, count, limit int) {
		if count > limit {
			r.add("inventory_budget", subject, "", fmt.Sprintf("%d entries would exceed the limit of %d; retire or merge one first", count, limit), count, limits.Mode == "warn")
		}
	}
	budget(subject, count, limit)
	if draft.Trigger == "auto" {
		budget("auto", current.Auto+1, *limits.MaxAutoEntries)
	}
	if draft.Category == "skill" {
		i.checkStack(&r, cfg, draft.ID)
	}
	kept := r.Findings[:0]
	for _, f := range r.Findings {
		if f.Code != "trigger_collision" || f.Subject == name {
			kept = append(kept, f)
		}
	}
	r.Findings = kept
	r.finalize(nil)
	return r
}
