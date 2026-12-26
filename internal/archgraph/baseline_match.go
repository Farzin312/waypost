package archgraph

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
)

// EvaluateBoundariesWithBaseline partitions a live ratchet report. A nil baseline
// is a blocking scan error, and incomplete scan diagnostics are never grandfathered.
func EvaluateBoundariesWithBaseline(report *Report, baseline *BaselineFile) {
	if baseline == nil {
		report.addBaselineError("", errors.New("ratchet requires a valid boundary baseline"))
		return
	}
	allowances := newAllowances(baseline)
	live := report.Violations[:0]
	for _, v := range report.Violations {
		if v.Kind != "scan-error" && allowances.consumeViolation(&v) {
			report.grandfathered = append(report.grandfathered, v)
		} else {
			live = append(live, v)
		}
	}
	report.Violations = live
	report.GrandfatheredCount = len(report.grandfathered)
	report.ResolvedBaselineCount = allowances.remaining()
}

// BaselineExpansion counts candidate occurrences outside the trusted allowances.
func BaselineExpansion(old, candidate *BaselineFile) int {
	allowances := newAllowances(old)
	added := 0
	entries := slices.Clone(candidate.Entries)
	// Prefer exact/larger SCCs before assigning split cycles.
	slices.SortStableFunc(entries, func(a, b BaselineEntry) int { return len(b.CycleEdges) - len(a.CycleEdges) })
	for _, e := range entries {
		used := allowances.consume(e)
		if used < e.Occurrences() && strings.HasSuffix(e.Source, ".go") {
			legacy, _ := allowances.consumeLegacyGo(e, e.Occurrences()-used)
			used += legacy
		}
		added += e.Occurrences() - used
	}
	return added
}

type cycleAllowance struct {
	entry   BaselineEntry
	members map[string]int
	edges   map[CycleEdge]int
	used    int
}

type allowances struct {
	exact       map[string]int
	goWitnesses map[string][]BaselineEntry
	cycles      []cycleAllowance
}

func newAllowances(b *BaselineFile) *allowances {
	a := &allowances{exact: make(map[string]int), goWitnesses: make(map[string][]BaselineEntry)}
	if b == nil {
		return a
	}
	for _, e := range b.Entries {
		if e.Kind != "cycle" {
			a.exact[e.Fingerprint] = e.Occurrences()
			if strings.HasSuffix(e.Source, ".go") && strings.HasSuffix(e.Target, ".go") {
				packageEntry := e
				packageEntry.Target = path.Dir(e.Target)
				key := packageEntry.digest()
				a.goWitnesses[key] = append(a.goWitnesses[key], e)
			}
			continue
		}
		c := cycleAllowance{entry: e, members: make(map[string]int), edges: make(map[CycleEdge]int)}
		for _, member := range e.CycleMembers {
			c.members[member] = 0
		}
		for _, edge := range e.CycleEdges {
			c.edges[edge] = 0
		}
		a.cycles = append(a.cycles, c)
	}
	return a
}

func (a *allowances) consumeViolation(v *Violation) bool {
	e := baselineEntry(*v)
	if a.consume(e) == 1 {
		return true
	}
	if v.TargetPackageDir == "" {
		return false
	}
	if n, witness := a.consumeLegacyGo(e, 1); n == 1 {
		v.TargetPackageDir, v.TargetFile = "", witness
		return true
	}
	return false
}

func (a *allowances) consumeLegacyGo(e BaselineEntry, n int) (used int, witness string) {
	for _, legacy := range a.goWitnesses[e.Fingerprint] {
		matched := min(a.exact[legacy.Fingerprint], n-used)
		if matched == 0 {
			continue
		}
		a.exact[legacy.Fingerprint] -= matched
		used += matched
		witness = legacy.Target
		if used == n {
			break
		}
	}
	return used, witness
}

func (a *allowances) consume(e BaselineEntry) int {
	n := e.Occurrences()
	if e.Kind != "cycle" {
		used := min(a.exact[e.Fingerprint], n)
		a.exact[e.Fingerprint] -= used
		return used
	}
	if len(e.CycleMembers) == 0 || len(e.CycleEdges) == 0 {
		return 0
	}
	chosen, consumed := -1, 0
	for i, c := range a.cycles {
		if c.entry.RuleID != e.RuleID {
			continue
		}
		capacity := min(c.entry.Occurrences(), n)
		for _, member := range e.CycleMembers {
			used, ok := c.members[member]
			if !ok {
				capacity = 0
				break
			}
			capacity = min(capacity, c.entry.Occurrences()-used)
		}
		for _, edge := range e.CycleEdges {
			used, ok := c.edges[edge]
			if !ok {
				capacity = 0
				break
			}
			capacity = min(capacity, c.entry.Occurrences()-used)
		}
		if capacity > consumed {
			chosen, consumed = i, capacity
			if consumed == n {
				break
			}
		}
	}
	if chosen < 0 {
		return 0
	}
	c := &a.cycles[chosen]
	for _, member := range e.CycleMembers {
		c.members[member] += consumed
		c.used = max(c.used, c.members[member])
	}
	for _, edge := range e.CycleEdges {
		c.edges[edge] += consumed
	}
	return consumed
}

func (a *allowances) remaining() int {
	n := 0
	for _, left := range a.exact {
		n += left
	}
	for _, cycle := range a.cycles {
		n += cycle.entry.Occurrences() - cycle.used
	}
	return n
}

// Grandfathered returns the still-live violations for shrinking a baseline.
func (r *Report) Grandfathered() []Violation { return r.grandfathered }

func (r *Report) addBaselineError(rel string, err error) {
	message := fmt.Sprintf("boundary baseline %q: %v (run waypost graph --update-baseline to seed)", rel, err)
	r.ScanErrors = append(r.ScanErrors, message)
	r.Violations = append(r.Violations, Violation{
		RuleID: "boundary-baseline", Kind: "scan-error", Severity: "error", Message: message,
	})
}
