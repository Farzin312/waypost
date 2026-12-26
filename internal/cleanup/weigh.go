package cleanup

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/config"
)

func (c *Candidate) because(code, format string, args ...any) {
	c.Reasons = append(c.Reasons, Reason{code, fmt.Sprintf(format, args...)})
}

// weigh walks the table from the strongest veto down. A row that keeps
// something ends the walk. Doubts are collected, because the owner needs all of
// them to answer.
func (e *evaluation) weigh(t *target) {
	keep := func(code, format string, args ...any) {
		t.because(code, format, args...)
		t.Disposition, t.kept = KeepAsEvidence, true
	}
	for _, rel := range t.files {
		switch {
		case e.index[rel] || recordPath(rel):
			keep("decision_records", "holds decision records or outcomes (%s), which are never deleted", rel)
			return
		case rel == config.ConfigFileName || rel == ".waypost.lock" || strings.HasPrefix(rel, ".waypost/"):
			keep("policy", "holds the policy of this repository (%s)", rel)
			return
		}
	}
	e.consumers(t)
	if n := t.Consumers.Active; n > 0 {
		keep("active_consumers", "%d active file(s) import it: %s", n, strings.Join(t.Consumers.ActiveFiles, ", "))
		return
	}
	proofs, bindings := e.bindings(t)
	if len(proofs) > 0 {
		keep("policy_proof", "an active rule has no other proof: %s", strings.Join(proofs, "; "))
		return
	}
	l := t.lifecycle
	due := l.ReviewDue(e.now)
	dated := l != nil && l.ReviewAfter != ""
	if l.Legacy() && !due && (dated || t.Stage == config.StageMigrationEvidence && l.KeepReason != "") {
		detail := l.KeepReason
		if dated {
			detail = strings.TrimPrefix(strings.TrimSuffix(detail, ".")+"; not due for review until after "+l.ReviewAfter, "; ")
		}
		keep("kept_on_purpose", "%s", detail)
		return
	}

	if !l.Disposable() {
		if l.Legacy() {
			t.because("migration_over", "it is kept as migration evidence and nothing says for how long")
		} else {
			t.because("still_active", "no lifecycle says that it is archived or deprecated")
		}
	}
	if len(t.files) == 0 {
		t.because("no_files", "no tracked file belongs to it")
	}
	if n := t.Consumers.TestOnly; n > 0 {
		t.because("test_consumers", "%d test file(s) import it: %s", n, strings.Join(t.Consumers.OtherFiles, ", "))
	}
	if n := t.Consumers.Legacy; n > 0 {
		t.because("legacy_consumers", "%d file(s) of components that are not active import it: %s", n, strings.Join(t.Consumers.OtherFiles, ", "))
	}
	if len(t.dependents) > 0 {
		t.because("declared_dependents", "active components still declare it in depends_on: %s", strings.Join(t.dependents, ", "))
	}
	if n := len(bindings); n > 0 {
		t.because("policy_binding", "the policy names it %d time(s): %s", n, strings.Join(bindings[:min(n, maxListed)], "; "))
	}
	if t.shared > 0 {
		t.because("shared_files", "%d of its files also belong to an active component", t.shared)
	}
	e.named(t)
	if l.Disposable() && !dated {
		t.because("no_review_date", "no review_after says when it could go")
	}
	if l != nil && l.KeepReason != "" && t.Stage != config.StageMigrationEvidence {
		t.because("keep_reason", "a reason to keep it is written down: %s", l.KeepReason)
	}
	if l != nil && l.DeleteWhen != "" {
		t.because("delete_when", "only a person can say whether this has happened: %s", l.DeleteWhen)
	}
	e.uncommitted(t)
	e.coverage(t)
	t.doubts = len(t.Reasons)
	if l.Legacy() || t.Kind == "path" {
		e.recovery(t)
	}
}

// conclude picks the disposition once the remote has answered.
func (e *evaluation) conclude(t *target) {
	if t.kept {
		return
	}
	l := t.lifecycle
	if r := t.Recovery; r != nil && r.State == "moved" {
		t.because("tag_moved", "%s", r)
		t.doubts++
	}
	switch held := t.Recovery != nil && t.Recovery.held(); {
	case t.doubts > 0:
		t.Disposition, t.recommended = AskOwner, KeepAsEvidence
		if l.Disposable() && len(t.files) > 0 && !t.has("uncommitted") {
			t.recommended = ArchiveToTag
			if held {
				t.recommended = SafeToPrune
				if t.has("graph_blind", "scan_errors", "named_by", "shared_files", "declared_dependents", "policy_binding", "test_consumers", "legacy_consumers") {
					t.recommended = KeepAsEvidence
				}
			}
		}
	case held:
		t.Disposition = SafeToPrune
		t.because("recoverable", "nothing active uses it, its review date has passed and the tag %s holds every file unchanged", t.Recovery.Tag)
	default:
		t.Disposition = ArchiveToTag
	}
	e.suggest(t)
}

func (c *Candidate) has(codes ...string) bool {
	return slices.ContainsFunc(c.Reasons, func(r Reason) bool { return slices.Contains(codes, r.Code) })
}
