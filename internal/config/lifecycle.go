package config

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Farzin312/waypost/internal/repopath"
)

const (
	StageActive            = "active"
	StageMigrationEvidence = "migration_evidence"
	StageArchive           = "archive"
	StageDeprecated        = "deprecated"

	maxNote = 240 // characters
)

// ComponentLifecycle says why a component that is no longer developed is still
// in the tree and what would let it go.
type ComponentLifecycle struct {
	Stage       string `yaml:"stage,omitempty" json:"stage,omitempty"`
	ArchiveTag  string `yaml:"archive_tag,omitempty" json:"archive_tag,omitempty"`
	ReviewAfter string `yaml:"review_after,omitempty" json:"review_after,omitempty"`
	KeepReason  string `yaml:"keep_reason,omitempty" json:"keep_reason,omitempty"`
	DeleteWhen  string `yaml:"delete_when,omitempty" json:"delete_when,omitempty"`
	Decision    string `yaml:"decision,omitempty" json:"decision,omitempty"`
}

// EffectiveStage defaults to active, with or without a lifecycle.
func (l *ComponentLifecycle) EffectiveStage() string {
	if l == nil || l.Stage == "" {
		return StageActive
	}
	return l.Stage
}

// Legacy reports a component that new code should not build on.
func (l *ComponentLifecycle) Legacy() bool { return l.EffectiveStage() != StageActive }

// Disposable reports a stage that can end in deletion.
func (l *ComponentLifecycle) Disposable() bool {
	return l.EffectiveStage() == StageArchive || l.EffectiveStage() == StageDeprecated
}

// ReviewDue reports that the review date has passed. A date is good through the
// end of its day.
func (l *ComponentLifecycle) ReviewDue(now time.Time) bool {
	return l != nil && l.ReviewAfter != "" && now.UTC().Format(time.DateOnly) > l.ReviewAfter
}

// The tag is printed inside a suggested command, so nothing in it may need quotes.
var archiveTag = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._+@/-]{0,199}$`)

func (l *ComponentLifecycle) validate(label, id string) error {
	if l == nil {
		return nil
	}
	fail := func(format string, args ...any) error {
		return fmt.Errorf("%s: component %q lifecycle "+format, append([]any{label, id}, args...)...)
	}
	if !slices.Contains([]string{StageActive, StageMigrationEvidence, StageArchive, StageDeprecated}, l.EffectiveStage()) {
		return fail("has invalid stage %q (must be active, migration_evidence, archive or deprecated)", l.Stage)
	}
	if l.ReviewAfter != "" {
		if date, err := time.Parse(time.DateOnly, l.ReviewAfter); err != nil || date.Format(time.DateOnly) != l.ReviewAfter {
			return fail("has invalid review_after %q (want YYYY-MM-DD)", l.ReviewAfter)
		}
	}
	if tag := l.ArchiveTag; tag != "" && (!archiveTag.MatchString(tag) || strings.Contains(tag, "..") || strings.Contains(tag, "//") ||
		strings.Contains(tag, "@{") || strings.HasSuffix(tag, "/") || strings.HasSuffix(tag, ".") || strings.HasSuffix(tag, ".lock")) {
		return fail("has invalid archive_tag %q", tag)
	}
	if strings.Contains(l.Decision, "/") && !repopath.Valid(l.Decision) {
		return fail("decision %q must be a decision id or a repository-relative path", l.Decision)
	}
	return validateNotes(label, "component", id, note{"lifecycle.keep_reason", l.KeepReason}, note{"lifecycle.delete_when", l.DeleteWhen}, note{"lifecycle.decision", l.Decision})
}

type note struct{ field, text string }

// validateNotes keeps the reasons short, because agents read them with the policy.
func validateNotes(label, category, id string, notes ...note) error {
	for _, n := range notes {
		if size := utf8.RuneCountInString(n.text); size > maxNote {
			return fmt.Errorf("%s: %s %q %s is %d characters (limit %d)", label, category, id, n.field, size, maxNote)
		}
	}
	return nil
}
