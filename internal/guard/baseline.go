package guard

import (
	"bytes"
	"cmp"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repoview"
)

const maxBaselineBytes = repopath.MaxPolicyBytes

type Entry struct {
	Code        string `json:"code"`
	Path        string `json:"path"`
	Fingerprint string `json:"fingerprint"`
	Count       int    `json:"count"`
}

type Baseline struct {
	SchemaVersion string  `json:"schema_version"`
	Entries       []Entry `json:"entries"`
}

func compare(a, b Entry) int {
	return cmp.Or(strings.Compare(a.Code, b.Code), strings.Compare(a.Path, b.Path), strings.Compare(a.Fingerprint, b.Fingerprint))
}

func baselineCode(code string) bool {
	switch code {
	case HardcodedSecret, UnsafeSink, SQLInterpolation, ClientEnvLeak, DestructiveDDL, ModuleSizeLimit, TrackedEnvFile, EnvTemplateDrift, MissingRLS, PublicEnvSecret, AuthFailsOpen, DataImportLimit:
		return true
	}
	return false
}

func ParseBaseline(raw []byte) (*Baseline, error) {
	var b Baseline
	if len(raw) > maxBaselineBytes || !utf8.Valid(raw) {
		return nil, errors.New("invalid guard baseline size or encoding")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&b); err != nil {
		return nil, fmt.Errorf("invalid guard baseline: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF || b.SchemaVersion != "1" || b.Entries == nil {
		return nil, errors.New("expected a guard baseline with schema_version 1 and an entries array")
	}
	for i, e := range b.Entries {
		sum, err := hex.DecodeString(e.Fingerprint)
		if !baselineCode(e.Code) || !repopath.Valid(e.Path) || e.Count <= 0 || err != nil || len(sum) != sha256Size ||
			e.Fingerprint != strings.ToLower(e.Fingerprint) || i > 0 && compare(b.Entries[i-1], e) >= 0 {
			return nil, fmt.Errorf("invalid, duplicate or unsorted guard baseline entry %d", i+1)
		}
	}
	return &b, nil
}

const sha256Size = 32

func ReadBaseline(view *repoview.View, rel string) (*Baseline, error) {
	if view.Kind == "worktree" {
		if err := config.ValidateGuardBaselineFile(view.Repo, rel); err != nil {
			return nil, err
		}
	}
	raw, err := view.Read(rel, maxBaselineBytes)
	if err != nil {
		return nil, err
	}
	return ParseBaseline(raw)
}

func (b *Baseline) Encode() ([]byte, error) {
	raw, err := json.MarshalIndent(b, "", "  ")
	if len(raw)+1 > maxBaselineBytes {
		return nil, errors.New("guard baseline exceeds size limit")
	}
	return append(raw, '\n'), err
}

func (b *Baseline) count(e Entry) int {
	if b != nil {
		if i, ok := slices.BinarySearchFunc(b.Entries, e, compare); ok {
			return b.Entries[i].Count
		}
	}
	return 0
}

func (b *Baseline) Expansion(next *Baseline) int {
	n := 0
	if next != nil {
		for _, e := range next.Entries {
			if e.Count > b.count(e) {
				n++
			}
		}
	}
	return n
}

func (r Report) CurrentBaseline() *Baseline {
	b := &Baseline{SchemaVersion: "1", Entries: []Entry{}}
	for _, f := range r.Findings {
		if !baselineCode(f.Code) {
			continue
		}
		last := len(b.Entries) - 1
		if last >= 0 && compare(b.Entries[last], f.Entry) == 0 {
			b.Entries[last].Count += f.Count
		} else {
			b.Entries = append(b.Entries, f.Entry)
		}
	}
	return b
}

func (r *Report) ApplyBaseline(b *Baseline) {
	r.Blocking, r.Grandfathered = 0, 0
	seen := make(map[string]int)
	for i := range r.Findings {
		f := &r.Findings[i]
		seen[f.Fingerprint] += f.Count
		f.Grandfathered = r.Mode == "ratchet" && baselineCode(f.Code) && seen[f.Fingerprint] <= b.count(f.Entry)
		switch {
		case f.Grandfathered:
			r.Grandfathered++
		case !f.Advisory && r.Mode != "warn":
			r.Blocking++
		}
	}
}

func Inspect(view *repoview.View, policy *config.GuardPolicyConfig, changes []gitdiff.Change) (Report, *Baseline) {
	r := Analyze(view, policy, changes)
	p := policy.Defaults()
	if p.Mode != "ratchet" {
		return r, nil
	}
	b, err := ReadBaseline(view, p.Baseline)
	if err != nil {
		r.Diagnostics = append(r.Diagnostics, fmt.Sprintf("guard baseline %q: %v", p.Baseline, err))
		return r, nil
	}
	r.ApplyBaseline(b)
	return r, b
}
