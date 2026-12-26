package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/remote"
	"github.com/Farzin312/waypost/internal/repopath"
	"gopkg.in/yaml.v3"
)

const (
	DefaultAgentsBaselinePath = ".waypost.agents-baseline.json"
	CanonicalSkillsDir        = ".agents/skills"
	CanonicalAgentsDir        = ".agents/agents"
	UIStaticReportPath        = ".waypost/ui-static.findings.json"
)

type AgentsPolicyConfig struct {
	Mode                string `yaml:"mode,omitempty" json:"mode,omitempty"`
	Baseline            string `yaml:"baseline,omitempty" json:"baseline,omitempty"`
	MaxSkills           *int   `yaml:"max_skills,omitempty" json:"max_skills,omitempty"`
	MaxAgents           *int   `yaml:"max_agents,omitempty" json:"max_agents,omitempty"`
	MaxSkillLines       *int   `yaml:"max_skill_lines,omitempty" json:"max_skill_lines,omitempty"`
	MaxSkillWords       *int   `yaml:"max_skill_words,omitempty" json:"max_skill_words,omitempty"`
	MaxDescriptionChars *int   `yaml:"max_description_chars,omitempty" json:"max_description_chars,omitempty"`
	MaxAutoEntries      *int   `yaml:"max_auto_entries,omitempty" json:"max_auto_entries,omitempty"`
	// These three have no default. A default would change every policy digest and
	// could block a repository that never asked for a limit.
	MaxAlwaysWords     *int   `yaml:"max_always_words,omitempty" json:"max_always_words,omitempty"`
	MaxGuidanceWords   *int   `yaml:"max_guidance_words,omitempty" json:"max_guidance_words,omitempty"`
	MaxAgentWords      *int   `yaml:"max_agent_words,omitempty" json:"max_agent_words,omitempty"`
	CanonicalSkillsDir string `yaml:"canonical_skills_dir,omitempty" json:"canonical_skills_dir,omitempty"`
	CanonicalAgentsDir string `yaml:"canonical_agents_dir,omitempty" json:"canonical_agents_dir,omitempty"`
}

type RepoAgent struct {
	ID           string   `yaml:"id" json:"id"`
	Kind         string   `yaml:"kind" json:"kind"`
	Purpose      string   `yaml:"purpose" json:"purpose"`
	ReadOnly     bool     `yaml:"read_only,omitempty" json:"read_only,omitempty"`
	ReviewAfter  string   `yaml:"review_after,omitempty" json:"review_after,omitempty"`
	Trigger      string   `yaml:"trigger,omitempty" json:"trigger,omitempty"`
	Paths        []string `yaml:"paths,omitempty" json:"paths,omitempty"`
	Components   []string `yaml:"components,omitempty" json:"components,omitempty"`
	SupersededBy []string `yaml:"superseded_by,omitempty" json:"superseded_by,omitempty"`
	WhyNeeded    string   `yaml:"why_needed,omitempty" json:"why_needed,omitempty"`
	DropWhen     string   `yaml:"drop_when,omitempty" json:"drop_when,omitempty"`
}

func (a *RepoAgent) UnmarshalYAML(node *yaml.Node) error {
	if err := validateMetadataYAML(node, "agent", map[string]string{
		"id": "!!str", "kind": "!!str", "purpose": "!!str", "read_only": "!!bool", "why_needed": "!!str", "drop_when": "!!str",
	}); err != nil {
		return err
	}
	type plain RepoAgent
	return node.Decode((*plain)(a))
}

func (s *SkillRef) UnmarshalYAML(node *yaml.Node) error {
	// Empty tags retain the v0.3 decoder behavior for existing fields.
	if err := validateMetadataYAML(node, "skill", map[string]string{
		"id": "", "source": "", "version": "", "kind": "", "authorized": "", "description": "", "sha256": "!!str", "why_needed": "!!str", "drop_when": "!!str",
	}); err != nil {
		return err
	}
	type plain SkillRef
	return node.Decode((*plain)(s))
}

func validateMetadataYAML(node *yaml.Node, category string, fields map[string]string) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: %s entry must be a mapping", node.Line, category)
	}
	var values map[string]yaml.Node
	if err := node.Decode(&values); err != nil {
		return err
	}
	for key, value := range values {
		n := unalias(&value)
		if key == "sha256" && !remote.IsValidSHA256Hex(n.Value) {
			return fmt.Errorf("line %d: invalid skill sha256", value.Line)
		}
		if tag, ok := fields[key]; ok {
			if tag == "" || n.ShortTag() == tag {
				continue
			}
		} else {
			switch key {
			case "review_after":
				if n.ShortTag() == "!!str" || n.ShortTag() == "!!timestamp" {
					continue
				}
			case "trigger":
				if n.ShortTag() == "!!str" && slices.Contains([]string{"auto", "manual", "on-demand"}, n.Value) {
					continue
				}
			case "paths", "components", "superseded_by":
				if n.Kind == yaml.SequenceNode && !slices.ContainsFunc(n.Content, func(item *yaml.Node) bool {
					return unalias(item).ShortTag() != "!!str"
				}) {
					continue
				}
			}
		}
		return fmt.Errorf("line %d: invalid %s field %q", value.Line, category, key)
	}
	return nil
}

func unalias(value *yaml.Node) *yaml.Node {
	if value.Kind == yaml.AliasNode && value.Alias != nil {
		return value.Alias
	}
	return value
}

func (p *AgentsPolicyConfig) UnmarshalYAML(node *yaml.Node) error {
	var fields map[string]yaml.Node
	if err := node.Decode(&fields); err != nil {
		return err
	}
	for key, value := range fields {
		valid := false
		value = *unalias(&value)
		isString := value.ShortTag() == "!!str"
		switch key {
		case "mode":
			valid = isString && slices.Contains([]string{"warn", "ratchet", "enforce"}, value.Value)
		case "baseline":
			valid = isString && validBaselinePath(value.Value) && filepath.IsLocal(value.Value)
		case "canonical_skills_dir":
			valid = isString && value.Value == CanonicalSkillsDir
		case "canonical_agents_dir":
			valid = isString && value.Value == CanonicalAgentsDir
		case "max_skills", "max_agents", "max_skill_lines", "max_skill_words", "max_description_chars", "max_auto_entries",
			"max_always_words", "max_guidance_words", "max_agent_words":
			var n int
			if value.ShortTag() == "!!int" && value.Decode(&n) == nil {
				switch key {
				case "max_skill_lines":
					valid = n >= 1 && n <= 500
				case "max_skill_words":
					valid = n >= 1 && n <= 5000
				case "max_description_chars":
					valid = n >= 1 && n <= 1024
				case "max_auto_entries":
					valid = n >= 0 && n <= 16
				case "max_always_words", "max_guidance_words", "max_agent_words":
					valid = n >= 1 && n <= 1_000_000
				default:
					valid = n >= 0
				}
			}
		}
		if !valid {
			return fmt.Errorf("line %d: invalid agents_policy.%s", value.Line, key)
		}
	}
	type plain AgentsPolicyConfig
	return node.Decode((*plain)(p))
}

func mergeAgentsPolicy(parent, child *AgentsPolicyConfig) *AgentsPolicyConfig {
	if child == nil {
		return parent
	}
	if parent == nil {
		return child
	}
	out := *parent
	if child.Mode != "" {
		out.Mode = child.Mode
	}
	if child.Baseline != "" {
		out.Baseline = child.Baseline
	}
	if child.MaxSkills != nil {
		out.MaxSkills = child.MaxSkills
	}
	if child.MaxAgents != nil {
		out.MaxAgents = child.MaxAgents
	}
	if child.MaxSkillLines != nil {
		out.MaxSkillLines = child.MaxSkillLines
	}
	if child.MaxSkillWords != nil {
		out.MaxSkillWords = child.MaxSkillWords
	}
	if child.MaxDescriptionChars != nil {
		out.MaxDescriptionChars = child.MaxDescriptionChars
	}
	if child.MaxAutoEntries != nil {
		out.MaxAutoEntries = child.MaxAutoEntries
	}
	if child.MaxAlwaysWords != nil {
		out.MaxAlwaysWords = child.MaxAlwaysWords
	}
	if child.MaxGuidanceWords != nil {
		out.MaxGuidanceWords = child.MaxGuidanceWords
	}
	if child.MaxAgentWords != nil {
		out.MaxAgentWords = child.MaxAgentWords
	}
	if child.CanonicalSkillsDir != "" {
		out.CanonicalSkillsDir = child.CanonicalSkillsDir
	}
	if child.CanonicalAgentsDir != "" {
		out.CanonicalAgentsDir = child.CanonicalAgentsDir
	}
	return &out
}

func (p *AgentsPolicyConfig) withDefaults() *AgentsPolicyConfig {
	if p == nil {
		return nil
	}
	out := *p
	if out.Mode == "" {
		out.Mode = "warn"
	}
	if out.Mode == "ratchet" && out.Baseline == "" {
		out.Baseline = DefaultAgentsBaselinePath
	}
	for field, fallback := range map[**int]int{
		&out.MaxSkills: 8, &out.MaxAgents: 4, &out.MaxSkillLines: 160,
		&out.MaxDescriptionChars: 320, &out.MaxAutoEntries: 4,
	} {
		if *field == nil {
			*field = new(fallback)
		}
	}
	return &out
}

// LoosenedLimits names each numeric limit of a blocking policy that next raises
// or removes. Guidance over the limit fails on its own; this stops a change that
// moves the limit first and grows the guidance later. A branch is not blamed for
// a limit that is no looser than the one it started from. Callers pass effective
// limits, so removing a limit that has a default is judged by that default.
func (p *AgentsPolicyConfig) LoosenedLimits(started, next *AgentsPolicyConfig) []string {
	if p == nil || started == nil || p.Mode != "ratchet" && p.Mode != "enforce" {
		return nil
	}
	if next == nil {
		next = &AgentsPolicyConfig{}
	}
	var out []string
	for _, limit := range []struct {
		name            string
		old, start, new *int
	}{
		{"max_always_words", p.MaxAlwaysWords, started.MaxAlwaysWords, next.MaxAlwaysWords},
		{"max_guidance_words", p.MaxGuidanceWords, started.MaxGuidanceWords, next.MaxGuidanceWords},
		{"max_agent_words", p.MaxAgentWords, started.MaxAgentWords, next.MaxAgentWords},
		{"max_skill_words", p.MaxSkillWords, started.MaxSkillWords, next.MaxSkillWords},
		{"max_skills", p.MaxSkills, started.MaxSkills, next.MaxSkills},
		{"max_agents", p.MaxAgents, started.MaxAgents, next.MaxAgents},
		{"max_skill_lines", p.MaxSkillLines, started.MaxSkillLines, next.MaxSkillLines},
		{"max_description_chars", p.MaxDescriptionChars, started.MaxDescriptionChars, next.MaxDescriptionChars},
		{"max_auto_entries", p.MaxAutoEntries, started.MaxAutoEntries, next.MaxAutoEntries},
	} {
		switch {
		case limit.old == nil || limit.start == nil || limit.new != nil && *limit.new <= *limit.start:
		case limit.new == nil:
			out = append(out, fmt.Sprintf("removes agents_policy.%s (%d)", limit.name, *limit.old))
		case *limit.new > *limit.old:
			out = append(out, fmt.Sprintf("raises agents_policy.%s from %d to %d", limit.name, *limit.old, *limit.new))
		}
	}
	return out
}

// GovernanceLimits returns defaults for inventory-only callers as well as loaded policy.
func (c *Config) GovernanceLimits() AgentsPolicyConfig {
	if c == nil || c.AgentsPolicy == nil {
		return *(&AgentsPolicyConfig{}).withDefaults()
	}
	return *c.AgentsPolicy.withDefaults()
}

var definitionID = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

func ValidDefinitionID(id string) bool { return len(id) <= 64 && definitionID.MatchString(id) }

func validateAgentMetadata(cfg *Config, label string) error {
	if err := checkDuplicateIDs(label, "agent", len(cfg.Agents), func(i int) string { return cfg.Agents[i].ID }); err != nil {
		return err
	}
	for _, a := range cfg.Agents {
		if !ValidDefinitionID(a.ID) || (a.Kind != "invariant" && a.Kind != "crutch") ||
			(a.Purpose != "context-isolation" && a.Purpose != "tool-restriction") {
			return fmt.Errorf("%s: agent %q requires a valid id, kind and purpose", label, a.ID)
		}
		if err := validateDefinitionFields(a.ID, a.ReviewAfter, a.Trigger, a.Paths, a.Components, a.SupersededBy); err != nil {
			return err
		}
		if err := validateNotes(label, "agent", a.ID, note{"why_needed", a.WhyNeeded}, note{"drop_when", a.DropWhen}); err != nil {
			return err
		}
	}
	for _, s := range cfg.Skills {
		if err := validateDefinitionFields(s.ID, s.ReviewAfter, s.Trigger, s.Paths, s.Components, s.SupersededBy); err != nil {
			return err
		}
		if err := validateNotes(label, "skill", s.ID, note{"why_needed", s.WhyNeeded}, note{"drop_when", s.DropWhen}); err != nil {
			return err
		}
	}
	return nil
}

func validateDefinitionFields(id, review, trigger string, lists ...[]string) error {
	if trigger != "" && !slices.Contains([]string{"auto", "manual", "on-demand"}, trigger) {
		return fmt.Errorf("definition %q has invalid trigger %q", id, trigger)
	}
	if review != "" {
		if date, err := time.Parse(time.DateOnly, review); err != nil || date.Format(time.DateOnly) != review {
			return fmt.Errorf("definition %q has invalid review_after %q", id, review)
		}
	}
	for _, list := range lists {
		if err := checkDuplicateIDs(id, "definition metadata value", len(list), func(i int) string { return list[i] }); err != nil {
			return err
		}
	}
	return nil
}

func validReportPath(rel string) bool {
	// The built-in UI integration uses this reserved logical report name.
	if rel == UIStaticReportPath {
		return true
	}
	fold := strings.ToLower(rel)
	for component := range strings.SplitSeq(fold, "/") {
		if component == ".git" || strings.HasPrefix(component, ".waypost") {
			return false
		}
	}
	return repopath.Valid(rel) && fold != ".github/workflows" && !strings.HasPrefix(fold, ".github/workflows/")
}

func ValidateAgentsBaselineFile(repo, rel string) error {
	return validateRegularBaselineFile(repo, rel, "agents_policy")
}

func validateRegularBaselineFile(repo, rel, field string) error {
	if !validBaselinePath(rel) || !filepath.IsLocal(rel) {
		return fmt.Errorf("%s.baseline %q must be a repository-relative file path", field, rel)
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return err
	}
	defer root.Close()
	var prefixes []string
	for prefix := rel; prefix != "."; prefix = path.Dir(prefix) {
		prefixes = append(prefixes, prefix)
	}
	slices.Reverse(prefixes)
	for _, prefix := range prefixes {
		info, err := root.Lstat(filepath.FromSlash(prefix))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if prefix == rel && !info.Mode().IsRegular() || prefix != rel && !info.IsDir() {
			return fmt.Errorf("%s.baseline %q must be a regular repository file", field, rel)
		}
	}
	return nil
}
