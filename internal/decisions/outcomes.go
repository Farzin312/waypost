package decisions

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Farzin312/waypost/internal/repoview"
	"gopkg.in/yaml.v3"
)

const (
	// OutcomesFile is optional. OtherOutcomesFile is read when it is absent.
	OutcomesFile      = "docs/decisions/outcomes.yaml"
	OtherOutcomesFile = "design/outcomes.yaml"

	// MaxOpenOutcomes is where the list stops being a short memory.
	MaxOpenOutcomes = 30

	maxOutcomeNotes = 8 // diagnostics
)

// Outcome is one observed result: what happened, what it cost and what was done
// about it. It is evidence. Nothing in it is ever executed.
type Outcome struct {
	ID          string   `yaml:"id" json:"id"`
	Date        string   `yaml:"date" json:"date"`
	Kind        string   `yaml:"kind" json:"kind"`
	Pattern     string   `yaml:"pattern" json:"pattern"`
	Scope       []string `yaml:"scope" json:"scope"`
	Impact      string   `yaml:"impact" json:"impact"`
	Cost        string   `yaml:"cost,omitempty" json:"cost,omitempty"`
	Summary     string   `yaml:"summary" json:"summary"`
	RemedyKind  string   `yaml:"remedy_kind" json:"remedy_kind"`
	RemedyRef   string   `yaml:"remedy_ref,omitempty" json:"remedy_ref,omitempty"`
	Portability string   `yaml:"portability,omitempty" json:"portability,omitempty"`
	Status      string   `yaml:"status" json:"status"`
	ReviewAfter string   `yaml:"review_after,omitempty" json:"review_after,omitempty"`
}

// The accepted values of each field, in the order the help lists them.
var (
	OutcomeKinds     = []string{"win", "failure"}
	OutcomeImpacts   = []string{"low", "medium", "high"}
	OutcomeRemedies  = []string{"check", "boundary", "retirement", "skill_edit", "crutch", "trial", "none"}
	OutcomeStatuses  = []string{"open", "active", "mechanized", "graduated", "retired"}
	OutcomePortables = []string{"repo", "shared"}
)

// Live reports an outcome that still depends on somebody remembering it.
func (o Outcome) Live() bool { return o.Status == "open" || o.Status == "active" }

// Mechanical reports a remedy that a machine enforces.
func (o Outcome) Mechanical() bool {
	return o.Status == "mechanized" || mechanicalKind(o.RemedyKind)
}

func mechanicalKind(kind string) bool {
	return kind == "check" || kind == "boundary" || kind == "retirement"
}

// Shared reports an outcome that may help other repositories.
func (o Outcome) Shared() bool { return o.Portability == "shared" }

// ReviewDue reports that the review date is before today, given as YYYY-MM-DD.
func (o Outcome) ReviewDue(today string) bool {
	return o.Live() && o.ReviewAfter != "" && today > o.ReviewAfter
}

// OutcomeLog is what the file holds. A file with a problem still gives every
// entry that can be read.
type OutcomeLog struct {
	Path        string
	Outcomes    []Outcome
	Diagnostics []string
}

// ReadOutcomes never fails: the file is evidence, so a broken one is a note.
func ReadOutcomes(view *repoview.View) OutcomeLog {
	return ReadOutcomesWith(func(rel string, limit int) ([]byte, error) {
		file, ok := view.Files[rel]
		if !ok {
			return nil, fs.ErrNotExist
		}
		if !file.Regular() {
			return nil, errors.New(rel + " is not a regular file")
		}
		return view.Read(rel, limit)
	})
}

// ReadOutcomesWith reads the two fixed paths and nothing else, so it needs no
// list of the files around them.
func ReadOutcomesWith(read func(rel string, limit int) ([]byte, error)) OutcomeLog {
	log := OutcomeLog{Path: OutcomesFile}
	raw, err := read(OutcomesFile, MaxFileBytes)
	other, otherErr := read(OtherOutcomesFile, MaxFileBytes)
	switch missing := errors.Is(err, fs.ErrNotExist); {
	case missing && errors.Is(otherErr, fs.ErrNotExist):
		return log
	case missing:
		log.Path, raw, err = OtherOutcomesFile, other, otherErr
	case !errors.Is(otherErr, fs.ErrNotExist):
		log.Diagnostics = append(log.Diagnostics, OtherOutcomesFile+" is ignored, because "+OutcomesFile+" exists")
	}
	if err != nil {
		log.Diagnostics = append(log.Diagnostics, brief(err.Error()))
		return log
	}
	outcomes, problems := ParseOutcomes(raw)
	log.Outcomes = outcomes
	for _, problem := range problems {
		log.Diagnostics = append(log.Diagnostics, log.Path+": "+problem)
	}
	return log
}

type outcomeFile struct {
	SchemaVersion string    `yaml:"schema_version"`
	Outcomes      []Outcome `yaml:"outcomes"`
}

// ParseOutcomes returns the valid entries and one note for each problem.
func ParseOutcomes(raw []byte) ([]Outcome, []string) {
	if len(raw) > MaxFileBytes {
		return nil, []string{fmt.Sprintf("exceeds %d bytes", MaxFileBytes)}
	}
	if !utf8.Valid(raw) {
		return nil, []string{"must be UTF-8 text"}
	}
	var doc outcomeFile
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err := decoder.Decode(&doc); err != nil {
		return nil, []string{brief(err.Error())}
	}
	if err := decoder.Decode(new(yaml.Node)); err != io.EOF {
		return nil, []string{"must hold one YAML document"}
	}
	if doc.SchemaVersion != "1" {
		return nil, []string{fmt.Sprintf("unsupported schema_version %q, want \"1\"", brief(doc.SchemaVersion))}
	}
	var out []Outcome
	var problems []string
	seen := make(map[string]bool)
	for n, o := range doc.Outcomes {
		if o.Portability == "" {
			o.Portability = "repo"
		}
		err := o.Validate()
		if err == nil && seen[o.ID] {
			err = errors.New("id is used twice")
		}
		if err != nil {
			problems = append(problems, fmt.Sprintf("outcome %d (%s): %s", n+1, brief(o.ID), brief(err.Error())))
			continue
		}
		seen[o.ID] = true
		out = append(out, o)
	}
	if n := len(problems) - maxOutcomeNotes; n > 0 {
		problems = append(problems[:maxOutcomeNotes], fmt.Sprintf("%d more entries cannot be read", n))
	}
	return out, problems
}

var outcomeSlug = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// Validate reports the first field that breaks the schema.
func (o Outcome) Validate() error {
	for _, field := range []struct{ name, value string }{{"id", o.ID}, {"pattern", o.Pattern}} {
		if len(field.value) > 80 || !outcomeSlug.MatchString(field.value) {
			return fmt.Errorf("%s must be lowercase and hyphenated, at most 80 characters", field.name)
		}
	}
	if !validDate(o.Date) {
		return errors.New("date must be YYYY-MM-DD")
	}
	if o.ReviewAfter != "" && !validDate(o.ReviewAfter) {
		return errors.New("review_after must be YYYY-MM-DD")
	}
	for _, field := range []struct {
		name, value string
		allowed     []string
	}{
		{"kind", o.Kind, OutcomeKinds}, {"impact", o.Impact, OutcomeImpacts}, {"remedy_kind", o.RemedyKind, OutcomeRemedies},
		{"status", o.Status, OutcomeStatuses}, {"portability", o.Portability, OutcomePortables},
	} {
		if !slices.Contains(field.allowed, field.value) {
			return fmt.Errorf("%s must be one of %s", field.name, strings.Join(field.allowed, ", "))
		}
	}
	for _, field := range []struct {
		name, value string
		limit       int
	}{{"summary", o.Summary, 240}, {"cost", o.Cost, 120}, {"remedy_ref", o.RemedyRef, 120}} {
		if utf8.RuneCountInString(field.value) > field.limit {
			return fmt.Errorf("%s is longer than %d characters", field.name, field.limit)
		}
		if strings.ContainsFunc(field.value, func(c rune) bool { return unicode.IsControl(c) }) {
			return fmt.Errorf("%s must be one line of plain text", field.name)
		}
	}
	if strings.TrimSpace(o.Summary) == "" {
		return errors.New("summary is required")
	}
	if len(o.Scope) == 0 || len(o.Scope) > 16 {
		return errors.New("scope needs 1 to 16 paths, globs or component IDs")
	}
	for _, scope := range o.Scope {
		if len(scope) > 200 || !validScope(scope) {
			return fmt.Errorf("scope %q must be a repository-relative path, a glob or a component ID", brief(scope))
		}
	}
	return nil
}

func validScope(scope string) bool {
	if scope == "." {
		return true
	}
	clean := strings.TrimSuffix(strings.TrimPrefix(scope, "./"), "/")
	if clean != strings.TrimSpace(clean) || !fs.ValidPath(clean) || strings.ContainsAny(clean, "\\:\x00\r\n") {
		return false
	}
	for segment := range strings.SplitSeq(clean, "/") {
		if _, err := path.Match(segment, ""); err != nil {
			return false
		}
	}
	return true
}

func validDate(value string) bool {
	date, err := time.Parse(time.DateOnly, value)
	return err == nil && date.Format(time.DateOnly) == value
}

// SelectOutcomes returns the live outcomes whose scope covers the change, the
// costliest and newest first. Once a check owns a lesson it is not read again.
func SelectOutcomes(outcomes []Outcome, paths, components []string, limit int) ([]Outcome, int) {
	var out []Outcome
	for _, o := range outcomes {
		if o.Live() && slices.ContainsFunc(o.Scope, func(scope string) bool { return matches(scope, paths, components) }) {
			out = append(out, o)
		}
	}
	slices.SortStableFunc(out, func(a, b Outcome) int {
		return cmp.Or(cmp.Compare(slices.Index(OutcomeImpacts, b.Impact), slices.Index(OutcomeImpacts, a.Impact)),
			cmp.Compare(b.Date, a.Date), cmp.Compare(a.ID, b.ID))
	})
	keep := min(len(out), max(0, limit))
	return out[:keep], len(out) - keep
}

// Findings is advice about the list itself. today is YYYY-MM-DD.
func (l OutcomeLog) Findings(today string) []Finding {
	var out []Finding
	add := func(code, subject, format string, args ...any) {
		out = append(out, Finding{Code: code, Path: l.Path, Subject: subject, Message: fmt.Sprintf(format, args...)})
	}
	for _, note := range l.Diagnostics {
		add("outcomes_unreadable", l.Path, "%s", note)
	}
	repeats := make(map[string][]string)
	live := 0
	for _, o := range l.Outcomes {
		if o.Live() {
			live++
		}
		if o.Kind == "failure" && !o.Mechanical() && o.Status != "retired" && o.Status != "mechanized" {
			repeats[o.Pattern] = append(repeats[o.Pattern], o.ID)
		}
		if o.ReviewDue(today) {
			add("outcome_review_due", o.ID, "was due for review on %s; close it, or say what it still teaches", o.ReviewAfter)
		}
	}
	for _, o := range l.Outcomes {
		if ids := repeats[o.Pattern]; len(ids) > 1 {
			add("recurring_outcome", o.Pattern, "failed %d times (%s) and no machine prevents it; add a check, boundary or type, then close them as mechanized",
				len(ids), strings.Join(ids[:min(5, len(ids))], ", "))
			delete(repeats, o.Pattern)
		}
	}
	if live > MaxOpenOutcomes {
		add("outcome_bloat", l.Path, "%d outcomes are open or active (advice %d); close what a check owns and retire what no longer applies", live, MaxOpenOutcomes)
	}
	return out
}

// AddOutcome returns raw with o at the end. Comments and order are kept.
func AddOutcome(raw []byte, o Outcome) ([]byte, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	doc, list, err := outcomeNodes(raw)
	if err != nil {
		return nil, err
	}
	var item yaml.Node
	if err := item.Encode(o); err != nil {
		return nil, err
	}
	if scope := field(&item, "scope"); scope != nil {
		scope.Style = yaml.FlowStyle
	}
	list.Style = 0
	list.Content = append(list.Content, &item)
	return encodeOutcomes(doc)
}

// CloseOutcome returns raw with the new status of one outcome. An empty remedy
// keeps what is there, except that a mechanized outcome with a new reference and
// no mechanical kind becomes a check: the reference names what prevents it.
func CloseOutcome(raw []byte, id, status, remedyKind, remedyRef string) ([]byte, error) {
	if status == "mechanized" && remedyKind != "" && !mechanicalKind(remedyKind) {
		return nil, fmt.Errorf("a mechanized outcome needs the remedy kind check, boundary or retirement, not %q", brief(remedyKind))
	}
	doc, list, err := outcomeNodes(raw)
	if err != nil {
		return nil, err
	}
	for _, item := range list.Content {
		if name := field(item, "id"); name == nil || name.Value != id {
			continue
		}
		set(item, "status", status)
		if kind := field(item, "remedy_kind"); remedyKind == "" && status == "mechanized" && remedyRef != "" && (kind == nil || !mechanicalKind(kind.Value)) {
			remedyKind = "check"
		}
		if remedyKind != "" {
			set(item, "remedy_kind", remedyKind)
		}
		if remedyRef != "" {
			set(item, "remedy_ref", remedyRef)
		}
		return encodeOutcomes(doc)
	}
	return nil, fmt.Errorf("no outcome has the id %q", id)
}

// outcomeNodes refuses a file with any problem, because an edit could then lose
// an entry that only a person can repair.
func outcomeNodes(raw []byte) (doc, list *yaml.Node, err error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("schema_version: \"1\"\noutcomes: []\n")
	}
	if _, problems := ParseOutcomes(raw); len(problems) > 0 {
		return nil, nil, fmt.Errorf("repair the file first: %s", strings.Join(problems, "; "))
	}
	doc = new(yaml.Node)
	if err := yaml.Unmarshal(raw, doc); err != nil {
		return nil, nil, err
	}
	if indirect(doc) {
		return nil, nil, errors.New("repair the file first: write each outcome in full, without YAML aliases or merge keys")
	}
	root := doc.Content[0]
	list = field(root, "outcomes")
	if list == nil || list.Kind != yaml.SequenceNode {
		if list == nil {
			list = &yaml.Node{}
			root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "outcomes"}, list)
		}
		*list = yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	}
	return doc, list, nil
}

// indirect reports an alias or a merge key anywhere below node. An edit sees
// only what is written in place, so it could change or lose what they stand for.
func indirect(node *yaml.Node) bool {
	return node.Kind == yaml.AliasNode || node.Tag == "!!merge" || slices.ContainsFunc(node.Content, indirect)
}

func encodeOutcomes(doc *yaml.Node) ([]byte, error) {
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := errors.Join(encoder.Encode(doc), encoder.Close()); err != nil {
		return nil, err
	}
	if _, problems := ParseOutcomes(out.Bytes()); len(problems) > 0 {
		return nil, errors.New(strings.Join(problems, "; "))
	}
	return out.Bytes(), nil
}

func field(mapping *yaml.Node, key string) *yaml.Node {
	for n := 0; n+1 < len(mapping.Content); n += 2 {
		if mapping.Content[n].Value == key {
			return mapping.Content[n+1]
		}
	}
	return nil
}

func set(mapping *yaml.Node, key, value string) {
	if node := field(mapping, key); node != nil {
		*node = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value, LineComment: node.LineComment, HeadComment: node.HeadComment, FootComment: node.FootComment}
		return
	}
	mapping.Content = append(mapping.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value})
}
