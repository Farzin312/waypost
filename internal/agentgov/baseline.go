package agentgov

import (
	"bytes"
	"cmp"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repoview"
)

const maxBaselineBytes = 4 << 20

type BaselineEntry struct {
	Code        string `json:"code"`
	Subject     string `json:"subject"`
	Fingerprint string `json:"fingerprint"`
	Measure     int    `json:"measure"`
}

type Baseline struct {
	SchemaVersion string          `json:"schema_version"`
	Entries       []BaselineEntry `json:"entries"`
}

func ParseBaseline(raw []byte) (*Baseline, error) {
	var b Baseline
	if !utf8.Valid(raw) {
		return nil, errors.New("baseline must be valid UTF-8")
	}
	if len(raw) > maxBaselineBytes {
		return nil, errors.New("baseline exceeds 4 MiB")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&b); err != nil {
		return nil, fmt.Errorf("invalid baseline: %w", err)
	}
	if err := d.Decode(new(any)); err != io.EOF || b.SchemaVersion != "1" || b.Entries == nil {
		return nil, errors.New("expected one baseline with schema_version 1 and an entries array")
	}
	seen := make(map[string]bool)
	for j, e := range b.Entries {
		sum, err := hex.DecodeString(e.Fingerprint)
		if err != nil || len(sum) != 32 || strings.ToLower(e.Fingerprint) != e.Fingerprint ||
			e.Code == "" || e.Subject == "" || e.Measure <= 0 || !baselineCode(e.Code) ||
			seen[e.Fingerprint] || j > 0 && compareEntry(b.Entries[j-1], e) >= 0 {
			return nil, fmt.Errorf("invalid, duplicate or unsorted baseline entry %d", j+1)
		}
		seen[e.Fingerprint] = true
	}
	return &b, nil
}

func baselineCode(code string) bool {
	switch code {
	case "invalid_definition", "unknown_frontmatter", "missing_metadata", "missing_definition", "invalid_scope",
		"case_collision", "invalid_mirror", "mirror_copy", "mirror_orphan", "trigger_bounds", "trigger_collision",
		"inventory_budget", "description_size", "definition_size", "missing_review_date", "superseded_definition",
		"agent_tools", "agent_preload", "pinned_model", budgetCode:
		return true
	default:
		return false
	}
}

func compareEntry(a, b BaselineEntry) int {
	return cmp.Or(strings.Compare(a.Code, b.Code), strings.Compare(a.Subject, b.Subject), strings.Compare(a.Fingerprint, b.Fingerprint))
}

func ReadBaseline(view *repoview.View, rel string) (*Baseline, error) {
	if view.Kind == "worktree" {
		if err := config.ValidateAgentsBaselineFile(view.Repo, rel); err != nil {
			return nil, err
		}
	}
	raw, err := view.Read(rel, maxBaselineBytes)
	if err != nil {
		return nil, err
	}
	return ParseBaseline(raw)
}

func (b *Baseline) index() map[string]BaselineEntry {
	out := make(map[string]BaselineEntry)
	if b != nil {
		for _, e := range b.Entries {
			out[e.Fingerprint] = e
		}
	}
	return out
}

func (b *Baseline) Allows(candidate BaselineEntry) bool {
	if b == nil {
		return false
	}
	j, match := slices.BinarySearchFunc(b.Entries, candidate, compareEntry)
	return match && b.Entries[j].Measure >= candidate.Measure
}

func (b *Baseline) Expansion(next *Baseline) int {
	if next == nil {
		return 0
	}
	n := 0
	for _, e := range next.Entries {
		if !b.Allows(e) {
			n++
		}
	}
	return n
}

// NewDebt counts the entries of next that b does not allow, except those under a
// word limit that the trusted policy did not have yet. A ratchet starts from
// where the guidance is on the day the limit is set, so such an entry may record
// at most the words that the trusted tree holds.
func (b *Baseline) NewDebt(next *Baseline, trusted, limits config.AgentsPolicyConfig, tree *Inventory) int {
	if next == nil {
		return 0
	}
	words, kept := tree.budgetWords(), *next
	kept.Entries = slices.DeleteFunc(slices.Clone(next.Entries), func(e BaselineEntry) bool {
		if e.Code != budgetCode {
			return false
		}
		old, now := trusted.MaxAgentWords, limits.MaxAgentWords
		switch e.Subject {
		case alwaysSubject:
			old, now = trusted.MaxAlwaysWords, limits.MaxAlwaysWords
		case guidanceSubject:
			old, now = trusted.MaxGuidanceWords, limits.MaxGuidanceWords
		}
		return old == nil && now != nil && e.Measure <= words[e.Fingerprint]
	})
	return b.Expansion(&kept)
}

// Inflated counts the word entries that record more than the tree holds, which
// includes entries for an agent it does not have. A first baseline is compared
// with the tree before the change, so no change can add text and excuse it.
func (b *Baseline) Inflated(tree *Inventory) int {
	n, words := 0, tree.budgetWords()
	for _, e := range b.Entries {
		if e.Code == budgetCode && e.Measure > words[e.Fingerprint] {
			n++
		}
	}
	return n
}

// CurrentBaseline records only ratchetable findings, with actual (not excess) measures.
func (r Report) CurrentBaseline() *Baseline {
	b := &Baseline{SchemaVersion: "1", Entries: []BaselineEntry{}}
	current := make(map[string]BaselineEntry)
	for _, f := range r.Findings {
		if !f.Advisory && baselineCode(f.Code) && f.Measure > current[f.Fingerprint].Measure {
			current[f.Fingerprint] = f.BaselineEntry
		}
	}
	for _, e := range current {
		b.Entries = append(b.Entries, e)
	}
	slices.SortFunc(b.Entries, compareEntry)
	return b
}

func (b *Baseline) Encode() ([]byte, error) {
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return nil, err
	}
	if len(raw) >= maxBaselineBytes {
		return nil, errors.New("baseline exceeds 4 MiB")
	}
	return append(raw, '\n'), nil
}

func (r *Report) finalize(b *Baseline) {
	r.Grandfathered, r.Resolved, r.Blocking = 0, 0, 0
	remaining := b.index()
	for j := range r.Findings {
		f := &r.Findings[j]
		f.Grandfathered = false
		if f.Advisory {
			continue
		}
		if r.Mode == "ratchet" && baselineCode(f.Code) && b.Allows(f.BaselineEntry) {
			f.Grandfathered = true
			r.Grandfathered++
			delete(remaining, f.Fingerprint)
		} else if r.Mode != "warn" {
			r.Blocking++
		}
	}
	r.Resolved = len(remaining)
	slices.SortFunc(r.Findings, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(findingOrder(a), findingOrder(b)), compareEntry(a.BaselineEntry, b.BaselineEntry))
	})
}

func findingOrder(f Finding) int {
	if f.Advisory {
		return 2
	}
	if f.Grandfathered {
		return 1
	}
	return 0
}

func (r *Report) ApplyBaseline(b *Baseline) { r.finalize(b) }

func (r *Report) BaselineError(subject, message string) {
	r.add("baseline_error", subject, "", message, 1, false)
	if r.Mode != "warn" {
		r.Blocking++
	}
}

// Inspect loads the configured baseline from the same view as the definitions.
func Inspect(view *repoview.View, cfg *config.Config, cm *compmap.Map, now time.Time) (Report, *Baseline) {
	return Scan(view).Inspect(cfg, cm, now)
}

func (i *Inventory) Inspect(cfg *config.Config, cm *compmap.Map, now time.Time) (Report, *Baseline) {
	r := i.Evaluate(cfg, cm, now, nil)
	limits := cfg.GovernanceLimits()
	if limits.Baseline == "" {
		return r, nil
	}
	b, err := ReadBaseline(i.view, limits.Baseline)
	if errors.Is(err, fs.ErrNotExist) && limits.Mode != "ratchet" {
		return r, nil
	}
	if err != nil {
		r.BaselineError(limits.Baseline, err.Error())
		return r, nil
	}
	if limits.Mode == "ratchet" {
		r.ApplyBaseline(b)
	}
	return r, b
}
