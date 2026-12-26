package agentgov

import (
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repoview"
	"gopkg.in/yaml.v3"
)

// SkillReferences returns only explicit relative Markdown links. Invalid links
// are rejected before the caller opens a file or requests another GitHub blob.
func SkillReferences(raw []byte) ([]string, error) {
	_, body, _ := splitDefinition(strings.ReplaceAll(string(raw), "\r\n", "\n"))
	refs, invalid := skillLinks(body)
	if len(invalid) > 0 {
		return nil, fmt.Errorf("unsafe reference %q", invalid[0])
	}
	for _, rel := range refs {
		if path.Dir(rel) != "references" || path.Ext(rel) != ".md" || strings.ContainsAny(rel, "\r\n\t") {
			return nil, fmt.Errorf("only references/*.md can be imported: %q", rel)
		}
	}
	return refs, nil
}

// WithSkillID keeps the canonical directory and frontmatter name in sync
// when the caller explicitly requests an alias. Preserve unaliased bytes.
func WithSkillID(raw []byte, id string) ([]byte, error) {
	header, body, err := splitDefinition(strings.ReplaceAll(string(raw), "\r\n", "\n"))
	if err != nil {
		return raw, nil
	} // Vet reports malformed input.
	var doc yaml.Node
	if yaml.Unmarshal([]byte(header), &doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode || validateYAML(doc.Content[0]) != nil {
		return raw, nil
	}
	fields := doc.Content[0].Content
	for n := 0; n < len(fields); n += 2 {
		if fields[n].Value == "name" && fields[n+1].Value != id && fields[n+1].ShortTag() == "!!str" {
			fields[n+1].Value = id
			encoded, err := yaml.Marshal(&doc)
			if err != nil {
				return nil, err
			}
			return []byte("---\n" + string(encoded) + "---\n" + body), nil
		}
	}
	return raw, nil
}

var scriptHint = regexp.MustCompile(`(?im)(?:^|[\s(/\x60])(?:scripts?|hooks?)[/:]`)

// VetSkill reuses the inventory parser and limits without adding the
// candidate to disk, granting execution rights, or grandfathering new debt.
func (i *Inventory) VetSkill(cfg *config.Config, skill config.SkillRef, files map[string][]byte, scripts bool, now time.Time) (config.SkillRef, Report) {
	view := &repoview.View{Files: make(map[string]repoview.File)}
	for rel := range files {
		view.Files[rel] = repoview.File{Path: rel, Mode: "100644"}
	}
	d := definition{Entry: Entry{Category: "skill", ID: skill.ID, Path: "SKILL.md", Trigger: skill.Trigger}}
	raw := files[d.Path]
	d.parse(raw, view)
	for _, rel := range sortedKeys(files) {
		if rel != d.Path {
			d.hidden = appendHidden(d.hidden, rel, string(files[rel]))
		}
	}
	skill.ID, skill.SHA256 = d.ID, d.digest
	name := key("skill", d.ID)
	limits := cfg.GovernanceLimits()
	r := Report{Mode: "enforce", Findings: []Finding{}, proofs: proofNames(cfg)}
	m := metadata{kind: skill.Kind, review: skill.ReviewAfter, trigger: skill.Trigger}
	r.checkDefinition(name, d, m, true, limits)
	r.checkMetadata(name, m, nil, nil, now.UTC().Format(time.DateOnly))
	if scripts || scriptHint.Match(raw) {
		r.add("scripts_or_hooks", name, "", "scripts and hooks are excluded from skill intake", 1, true)
	}
	if i.incomplete {
		r.incomplete("existing inventory")
	}
	work := 2_000_000
	r.analyzeTrigger(d.Entry, nil, nil, &work)
	incoming := descriptionTokens(d.Description)
	ids := make(map[string]bool)
	for _, k := range sortedKeys(i.definitions) {
		existing := i.definitions[k]
		if existing.Category != "skill" {
			continue
		}
		ids[existing.ID] = true
		if existing.ID == d.ID || existing.err != "" {
			continue
		}
		if common := triggerOverlap(incoming, descriptionTokens(existing.Description), true); common > 0 {
			r.add("trigger_collision", name, k, "description overlaps "+k+"; consolidate or narrow the trigger", common, false)
		}
	}
	auto := 0
	if cfg != nil {
		for _, s := range cfg.Skills {
			if s.Source == "repo" || s.ID == skill.ID {
				ids[s.ID] = true
			}
			if s.Trigger == "auto" && s.ID != skill.ID {
				auto++
			}
		}
		for _, a := range cfg.Agents {
			if a.Trigger == "auto" {
				auto++
			}
		}
	}
	if ids[d.ID] {
		r.add("skill_exists", name, "", "skill already exists, use --force to replace it", 1, false)
	}
	ids[d.ID] = true
	if len(ids) > *limits.MaxSkills {
		r.add("inventory_budget", "skills", "", fmt.Sprintf("%d entries exceed the limit of %d", len(ids), *limits.MaxSkills), len(ids), false)
	}
	if skill.Trigger == "auto" && auto >= *limits.MaxAutoEntries {
		r.add("inventory_budget", "auto", "", "automatic trigger budget exceeded", auto+1, false)
	}
	i.checkStack(&r, cfg, d.ID)
	r.finalize(nil)
	return skill, r
}

func descriptionTokens(description string) map[string]bool {
	if use, bounded := positiveClause(description); bounded {
		return use
	}
	return tokens(description)
}
