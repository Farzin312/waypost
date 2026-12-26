package history

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/archgraph"
	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/project"
)

type Comparison struct {
	Parent            string                    `json:"parent,omitempty"`
	Complete          bool                      `json:"complete"`
	Ownership         string                    `json:"ownership"`
	Changes           []changeplan.Ownership    `json:"changes,omitempty"`
	OmittedChanges    int                       `json:"omitted_changes,omitempty"`
	ComponentCounts   map[string]int            `json:"component_counts,omitempty"`
	OmittedUnmapped   int                       `json:"omitted_unmapped_paths,omitempty"`
	Impact            compmap.Impact            `json:"impact"`
	Checks            []string                  `json:"checks,omitempty"`
	Review            []changeplan.ReviewReason `json:"review_reasons,omitempty"`
	Policy            []Delta                   `json:"policy_changes,omitempty"`
	OmittedPolicy     int                       `json:"omitted_policy_changes,omitempty"`
	Baseline          []Occurrence              `json:"baseline_occurrences,omitempty"`
	BaselineCount     int                       `json:"baseline_count,omitempty"`
	OmittedBaseline   int                       `json:"omitted_baseline_occurrences,omitempty"`
	CycleEdges        []EdgeDelta               `json:"cycle_edges,omitempty"`
	CycleEdgeCount    int                       `json:"cycle_edge_count,omitempty"`
	OmittedCycleEdges int                       `json:"omitted_cycle_edges,omitempty"`
	Diagnostics       []string                  `json:"diagnostics,omitempty"`
}

type Delta struct {
	Kind   string   `json:"kind"`
	ID     string   `json:"id"`
	Change string   `json:"change"`
	Fields []string `json:"fields,omitempty"`
	Before any      `json:"-"`
	After  any      `json:"-"`
}

type Occurrence struct {
	Entry  archgraph.BaselineEntry `json:"entry"`
	Before int                     `json:"before"`
	After  int                     `json:"after"`
}

type EdgeDelta struct {
	Rule   string              `json:"rule"`
	Edge   archgraph.CycleEdge `json:"edge"`
	Change string              `json:"change"`
}

func (c *Comparison) incomplete(message string) {
	c.Complete = false
	c.Diagnostics = append(c.Diagnostics, message)
}

func side(p *project.Snapshot) changeplan.Side {
	if p == nil || p.Policy == nil {
		return changeplan.Side{}
	}
	return changeplan.Side{Map: p.Map, Config: p.Config()}
}

func comparePolicy(c *Comparison, old, next *project.Snapshot) {
	a, b := old.Config(), next.Config()
	if a == nil {
		a = &config.Config{}
	}
	if b == nil {
		b = &config.Config{}
	}
	c.Policy = append(c.Policy, deltas("rule", a.Rules, b.Rules, func(r config.Rule) string { return r.ID })...)
	c.Policy = append(c.Policy, deltas("retirement", a.Retirements, b.Retirements, func(r config.Retirement) string { return r.ID })...)
	c.Policy = append(c.Policy, deltas("component", a.Components, b.Components, func(c config.ComponentConfig) string { return c.ID })...)
	c.Policy = append(c.Policy, deltas("check", a.Checks, b.Checks, func(r config.Check) string { return r.ID })...)
	c.Policy = append(c.Policy, deltas("pin", a.Pins, b.Pins, func(r config.CrossRepoPin) string { return r.ID })...)
	var left, right []config.BoundaryRule
	var leftPolicy, rightPolicy *config.BoundariesConfig
	if a.Boundaries != nil {
		copy := *a.Boundaries
		left = copy.Rules
		copy.Rules = nil
		leftPolicy = &copy
	}
	if b.Boundaries != nil {
		copy := *b.Boundaries
		right = copy.Rules
		copy.Rules = nil
		rightPolicy = &copy
	}
	if !reflect.DeepEqual(leftPolicy, rightPolicy) {
		d := Delta{Kind: "boundary_policy", ID: "boundaries"}
		if leftPolicy != nil {
			d.Before = leftPolicy
		}
		if rightPolicy != nil {
			d.After = rightPolicy
		}
		c.Policy = append(c.Policy, d)
	}
	c.Policy = append(c.Policy, deltas("boundary_rule", left, right, func(r config.BoundaryRule) string { return r.ID })...)
	var before, after *archgraph.BaselineFile
	var err error
	if old != nil {
		before, err = old.RecordedBaseline()
		if err != nil {
			c.incomplete("parent baseline unavailable: " + err.Error())
		}
	}
	if next != nil && !sameBaseline(old, next) {
		after, err = next.RecordedBaseline()
		if err != nil {
			c.incomplete("child baseline unavailable: " + err.Error())
		}
	}
	if c.Complete && !sameBaseline(old, next) {
		compareBaselines(c, before, after)
	}
}

func sameBaseline(a, b *project.Snapshot) bool {
	if a == nil || b == nil || a.Boundaries() == nil || b.Boundaries() == nil {
		return false
	}
	rel := a.Boundaries().BaselinePath()
	if rel != b.Boundaries().BaselinePath() || a.Boundaries().EffectiveMode() != b.Boundaries().EffectiveMode() {
		return false
	}
	file := a.View.Files[rel]
	return file.Blob != "" && file.Blob == b.View.Files[rel].Blob && file.Mode == b.View.Files[rel].Mode
}

func (c *Comparison) project(id string, old, next *project.Snapshot) {
	c.Changes = slices.DeleteFunc(c.Changes, func(ch changeplan.Ownership) bool {
		return !slices.Contains(ch.OldOwners, id) && !slices.Contains(ch.NewOwners, id)
	})
	var scoped []gitdiff.Change
	for i := range c.Changes {
		ch := &c.Changes[i]
		ch.OldOwners = slices.DeleteFunc(slices.Clone(ch.OldOwners), func(owner string) bool { return owner != id })
		ch.NewOwners = slices.DeleteFunc(slices.Clone(ch.NewOwners), func(owner string) bool { return owner != id })
		scoped = append(scoped, ch.Change)
	}
	c.Policy = slices.DeleteFunc(c.Policy, func(d Delta) bool { return !policyTouchesComponent([]Delta{d}, old, next, id) })
	c.Baseline = slices.DeleteFunc(c.Baseline, func(d Occurrence) bool {
		return d.Entry.From != id && d.Entry.To != id && !slices.Contains(d.Entry.CycleMembers, id)
	})
	c.CycleEdges = slices.DeleteFunc(c.CycleEdges, func(d EdgeDelta) bool { return d.Edge.From != id && d.Edge.To != id })
	projected := changeplan.Create(side(old), side(next), scoped, false, c.Complete, false)
	c.Impact = compmap.Impact{}
	if len(c.Changes) > 0 {
		c.Impact.DirectComponents = []string{id}
	}
	c.Checks = nil
	c.Review = slices.DeleteFunc(projected.Review, func(r changeplan.ReviewReason) bool { return r.Code != "trust_path" })
	if len(projected.Impact.TriggeredPins) > 0 {
		var pinIDs []string
		for _, d := range c.Policy {
			if d.Kind == "pin" {
				pinIDs = append(pinIDs, d.ID)
			}
		}
		for _, snapshot := range []*project.Snapshot{old, next} {
			if snapshot.Config() == nil {
				continue
			}
			for _, pin := range snapshot.Config().Pins {
				if pin.ConsumerComponent == id || pin.ConsumerComponent == "" && pin.Consumer == id {
					pinIDs = append(pinIDs, pin.ID)
				}
			}
		}
		for _, pin := range projected.Impact.TriggeredPins {
			if slices.Contains(pinIDs, pin) {
				c.Impact.TriggeredPins = append(c.Impact.TriggeredPins, pin)
			}
		}
		if len(c.Impact.TriggeredPins) > 0 {
			n := min(12, len(c.Impact.TriggeredPins))
			c.Review = append(c.Review, changeplan.ReviewReason{Code: "contract_pin", Items: c.Impact.TriggeredPins[:n], Omitted: len(c.Impact.TriggeredPins) - n})
		}
	}
	if len(c.Policy) > 0 {
		ids := make([]string, 0, len(c.Policy))
		for _, d := range c.Policy {
			ids = append(ids, d.ID)
		}
		slices.Sort(ids)
		ids = slices.Compact(ids)
		n := min(12, len(ids))
		c.Review = append(c.Review, changeplan.ReviewReason{Code: "policy_floor", Items: ids[:n], Omitted: len(ids) - n})
	}
	for _, check := range changeplan.ComponentChecks(side(next), id, scoped) {
		if check.Selected {
			c.Checks = append(c.Checks, check.Check.ID)
		}
	}
}

func (c *Comparison) bound() {
	for _, ch := range c.Changes {
		owners := append(slices.Clone(ch.OldOwners), ch.NewOwners...)
		slices.Sort(owners)
		for _, owner := range slices.Compact(owners) {
			if c.ComponentCounts == nil {
				c.ComponentCounts = make(map[string]int)
			}
			c.ComponentCounts[owner]++
		}
	}
	c.Changes, c.OmittedChanges = sample(c.Changes, 50)
	c.Impact.UnmappedPaths, c.OmittedUnmapped = sample(c.Impact.UnmappedPaths, 20)
	c.Policy, c.OmittedPolicy = sample(c.Policy, 20)
	for i := range c.Policy {
		c.Policy[i].summarize()
	}
	c.BaselineCount, c.CycleEdgeCount = len(c.Baseline), len(c.CycleEdges)
	c.Baseline, c.OmittedBaseline = sample(c.Baseline, 12)
	for i := range c.Baseline {
		e := &c.Baseline[i].Entry
		e.CyclePath, e.CycleMembers, e.CycleEdges = nil, nil, nil
	}
	c.CycleEdges, c.OmittedCycleEdges = sample(c.CycleEdges, 20)
}

func sample[T any](values []T, limit int) ([]T, int) {
	n := min(len(values), limit)
	return slices.Clone(values[:n]), len(values) - n
}

func (d *Delta) summarize() {
	switch {
	case d.Before == nil:
		d.Change = "added"
	case d.After == nil:
		d.Change = "removed"
	default:
		d.Change = "modified"
		fields := func(value any) map[string]json.RawMessage {
			raw, _ := json.Marshal(value)
			var out map[string]json.RawMessage
			_ = json.Unmarshal(raw, &out)
			return out
		}
		a, b := fields(d.Before), fields(d.After)
		for k := range maps.Keys(a) {
			if string(a[k]) != string(b[k]) {
				d.Fields = append(d.Fields, k)
			}
		}
		for k := range maps.Keys(b) {
			if _, ok := a[k]; !ok {
				d.Fields = append(d.Fields, k)
			}
		}
		slices.Sort(d.Fields)
	}
	d.Before, d.After = nil, nil
}

func deltas[T any](kind string, a, b []T, id func(T) string) []Delta {
	before, after := make(map[string]T), make(map[string]T)
	for _, x := range a {
		before[id(x)] = x
	}
	for _, x := range b {
		after[id(x)] = x
	}
	var out []Delta
	for _, key := range changeplan.ChangedIDs(a, b, id) {
		d := Delta{Kind: kind, ID: key}
		if v, ok := before[key]; ok {
			d.Before = v
		}
		if v, ok := after[key]; ok {
			d.After = v
		}
		out = append(out, d)
	}
	return out
}

func compareBaselines(c *Comparison, old, next *archgraph.BaselineFile) {
	if old == nil {
		old = &archgraph.BaselineFile{}
	}
	if next == nil {
		next = &archgraph.BaselineFile{}
	}
	counts := make(map[string]Occurrence)
	type edge struct {
		rule string
		edge archgraph.CycleEdge
	}
	before, after := make(map[edge]bool), make(map[edge]bool)
	for _, e := range old.Entries {
		counts[e.Fingerprint] = Occurrence{Entry: e, Before: e.Occurrences()}
		for _, x := range e.CycleEdges {
			before[edge{e.RuleID, x}] = true
		}
	}
	for _, e := range next.Entries {
		d := counts[e.Fingerprint]
		d.Entry, d.After = e, e.Occurrences()
		counts[e.Fingerprint] = d
		for _, x := range e.CycleEdges {
			after[edge{e.RuleID, x}] = true
		}
	}
	for _, d := range counts {
		if d.Before != d.After {
			c.Baseline = append(c.Baseline, d)
		}
	}
	slices.SortFunc(c.Baseline, func(a, b Occurrence) int { return strings.Compare(a.Entry.Fingerprint, b.Entry.Fingerprint) })
	for x := range before {
		if !after[x] {
			c.CycleEdges = append(c.CycleEdges, EdgeDelta{x.rule, x.edge, "removed"})
		}
	}
	for x := range after {
		if !before[x] {
			c.CycleEdges = append(c.CycleEdges, EdgeDelta{x.rule, x.edge, "added"})
		}
	}
	slices.SortFunc(c.CycleEdges, func(a, b EdgeDelta) int {
		return slices.Compare([]string{a.Rule, a.Edge.From, a.Edge.To}, []string{b.Rule, b.Edge.From, b.Edge.To})
	})
}

func policyTouchesComponent(deltas []Delta, old, next *project.Snapshot, id string) bool {
	hasComponent := func(p *project.Snapshot) bool {
		return p != nil && slices.ContainsFunc(p.Map.Components, func(c compmap.Component) bool { return c.ID == id })
	}
	for _, delta := range deltas {
		for _, direction := range []struct {
			value    any
			snapshot *project.Snapshot
		}{{delta.Before, old}, {delta.After, next}} {
			switch value := direction.value.(type) {
			case config.ComponentConfig:
				if value.ID == id {
					return true
				}
			case config.Rule, config.Retirement, *config.BoundariesConfig:
				if hasComponent(direction.snapshot) {
					return true
				}
			case config.CrossRepoPin:
				if value.ConsumerComponent == id || value.ConsumerComponent == "" && value.Consumer == id {
					return true
				}
			case config.Check:
				if slices.Contains(value.Components, id) {
					return true
				}
				p := direction.snapshot
				if p == nil {
					continue
				}
				for _, c := range p.Map.Components {
					if c.ID == id && (slices.Contains(c.Checks, value.ID) || len(value.Paths) == 0 && len(value.Components) == 0) {
						return true
					}
				}
				globs := compmap.CompileGlobs(value.Paths)
				for path := range p.View.Files {
					if compmap.MatchCompiled(globs, path) && slices.Contains(p.Map.OwnersOf(path), id) {
						return true
					}
				}
			case config.BoundaryRule:
				if value.From != "" && archgraph.MatchesComponentPattern(value.From, id) || value.Target != "" && archgraph.MatchesComponentPattern(value.Target, id) {
					return true
				}
			}
		}
	}
	return false
}
