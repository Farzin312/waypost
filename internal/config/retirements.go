package config

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Farzin312/waypost/internal/repopath"
)

const (
	// StalenessCheckID names the built-in check for retired and superseded text.
	StalenessCheckID = "waypost-staleness"

	minRetiredLiteral = 4
)

// Retirement records something the project replaced, so that an agent does not
// bring it back. Every optional field is omitted when empty: the policy digest
// of a repository without retirements must match the one in its lock.
type Retirement struct {
	ID          string          `yaml:"id" json:"id"`
	Retired     string          `yaml:"retired" json:"retired"`
	ReplacedBy  string          `yaml:"replaced_by,omitempty" json:"replaced_by,omitempty"`
	Decision    string          `yaml:"decision,omitempty" json:"decision,omitempty"`
	Match       RetirementMatch `yaml:"match" json:"match"`
	Scopes      []string        `yaml:"scopes,omitempty" json:"scopes,omitempty"`
	Allow       []string        `yaml:"allow,omitempty" json:"allow,omitempty"`
	Mode        string          `yaml:"mode,omitempty" json:"mode,omitempty"` // "warn" (default) | "ratchet" | "enforce"
	ReviewAfter string          `yaml:"review_after,omitempty" json:"review_after,omitempty"`
}

// RetirementMatch finds the retired thing by the words in a file or by the path
// of one. There are no regular expressions: they are slow and easy to get wrong.
type RetirementMatch struct {
	Literals      []string `yaml:"literals,omitempty" json:"literals,omitempty"`
	Paths         []string `yaml:"paths,omitempty" json:"paths,omitempty"`
	CaseSensitive bool     `yaml:"case_sensitive,omitempty" json:"case_sensitive,omitempty"`
}

// EffectiveMode defaults to warn.
func (r Retirement) EffectiveMode() string {
	if r.Mode == "" {
		return "warn"
	}
	return r.Mode
}

// Blocks reports whether a finding can fail verification.
func (r Retirement) Blocks() bool { return r.EffectiveMode() != "warn" }

var guidanceGlobs = []string{"AGENTS.md", "CLAUDE.md", "GEMINI.md", ".agents/**/*.md"}

// GuidanceGlobs lists the files that tell agents what to do.
func GuidanceGlobs() []string { return slices.Clone(guidanceGlobs) }

// ScopeGlobs are the files searched for literals.
func (r Retirement) ScopeGlobs() []string {
	if len(r.Scopes) == 0 {
		return GuidanceGlobs()
	}
	return r.Scopes
}

// Weakened names the first way in which next protects less than r, or "".
func (r Retirement) Weakened(next Retirement) string {
	rank := map[string]int{"warn": 1, "ratchet": 2, "enforce": 3}
	lost := func(old, kept []string) bool {
		return slices.ContainsFunc(old, func(s string) bool { return !slices.Contains(kept, s) })
	}
	switch {
	case rank[next.EffectiveMode()] < rank[r.EffectiveMode()]:
		return fmt.Sprintf("lowers mode from %s to %s", r.EffectiveMode(), next.EffectiveMode())
	case lost(r.Match.Literals, next.Match.Literals):
		return "drops a literal"
	case lost(r.Match.Paths, next.Match.Paths):
		return "drops a path"
	case !r.Match.CaseSensitive && next.Match.CaseSensitive:
		return "becomes case sensitive"
	case len(r.Match.Literals) > 0 && lost(r.ScopeGlobs(), next.ScopeGlobs()):
		return "narrows scopes"
	case lost(next.Allow, r.Allow):
		return "widens allow"
	case r.excusesLessThan(next):
		return "excuses more text through replaced_by"
	}
	return ""
}

// excusesLessThan compares the paragraphs that name a replacement, which are not
// reported. A longer name that still holds the old one excuses fewer of them.
func (r Retirement) excusesLessThan(next Retirement) bool {
	if len(r.Match.Literals) == 0 || next.ReplacedBy == "" {
		return false
	}
	return r.ReplacedBy == "" || r.Match.CaseSensitive && !next.Match.CaseSensitive || !r.Match.names(next.ReplacedBy, r.ReplacedBy)
}

// SameMatch reports whether both entries find the same text and paths.
func (r Retirement) SameMatch(next Retirement) bool {
	r.Retired, r.Decision, r.ReviewAfter = next.Retired, next.Decision, next.ReviewAfter
	return reflect.DeepEqual(r, next)
}

func (r Retirement) validate() error {
	if !ValidDefinitionID(r.ID) {
		return errors.New("requires a lowercase hyphenated id of at most 64 characters")
	}
	for _, field := range []struct {
		name, value string
		limit       int
	}{{"retired", r.Retired, 160}, {"replaced_by", r.ReplacedBy, 240}, {"decision", r.Decision, 240}} {
		if n := utf8.RuneCountInString(field.value); n > field.limit {
			return fmt.Errorf("%s is %d characters (limit %d)", field.name, n, field.limit)
		}
		if field.value != "" && !strings.ContainsFunc(field.value, wordRune) {
			return fmt.Errorf("%s must hold a letter or digit", field.name)
		}
	}
	if r.Retired == "" {
		return errors.New("requires retired text")
	}
	if strings.Contains(r.Decision, "/") && !repopath.Valid(r.Decision) {
		return fmt.Errorf("decision %q must be a decision id or a repository-relative path", r.Decision)
	}
	if !slices.Contains([]string{"warn", "ratchet", "enforce"}, r.EffectiveMode()) {
		return fmt.Errorf("mode %q must be warn, ratchet, or enforce", r.Mode)
	}
	if len(r.Match.Literals)+len(r.Match.Paths) == 0 {
		return errors.New("requires match.literals or match.paths")
	}
	for _, literal := range r.Match.Literals {
		text := JoinWords(literal)
		if utf8.RuneCountInString(text) < minRetiredLiteral || !strings.ContainsFunc(text, wordRune) {
			return fmt.Errorf("literal %q needs at least %d characters and a letter or digit", literal, minRetiredLiteral)
		}
		// Every mention of such a replacement would be reported, or excused by the
		// very text that is retired.
		if r.Match.names(r.ReplacedBy, literal) {
			return fmt.Errorf("replaced_by %q holds the retired literal %q; name the replacement without it, or set case_sensitive: true if only capitals differ", r.ReplacedBy, literal)
		}
	}
	for _, group := range [][]string{r.Match.Paths, r.Scopes, r.Allow} {
		for _, pattern := range group {
			if err := repopath.ValidateGlob(pattern); err != nil {
				return err
			}
		}
	}
	if r.ReviewAfter != "" {
		if _, err := time.Parse(time.DateOnly, r.ReviewAfter); err != nil {
			return fmt.Errorf("has invalid review_after: %w", err)
		}
	}
	return nil
}

func wordRune(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) }

func validateRetirements(cfg *Config, label string) error {
	if err := checkDuplicateIDs(label, "retirement", len(cfg.Retirements), func(i int) string { return cfg.Retirements[i].ID }); err != nil {
		return err
	}
	for _, r := range cfg.Retirements {
		if err := r.validate(); err != nil {
			return fmt.Errorf("%s: retirement %q %w", label, r.ID, err)
		}
	}
	return nil
}

func mergeRetirements(parent, child Config) []Retirement {
	merged := mergeByID(parent.Retirements, child.Retirements, func(r Retirement) string { return r.ID })
	disabled := toSet(child.DisableRetirements)
	return slices.DeleteFunc(merged, func(r Retirement) bool { return disabled[r.ID] })
}
