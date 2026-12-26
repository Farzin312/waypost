// Package cleanup says what a repository could let go of and what speaks
// against it. It reads and reports. Nothing here deletes, tags or writes.
//
// There is no score. One piece of evidence for keeping something outweighs any
// number of reasons to delete it, and doubt goes to the owner as a question.
package cleanup

import (
	"cmp"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/archgraph"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/staleness"
)

// The four dispositions. Only safe_to_prune says that nothing would be lost.
const (
	KeepAsEvidence = "keep_as_evidence"
	SafeToPrune    = "safe_to_prune"
	ArchiveToTag   = "archive_to_tag"
	AskOwner       = "ask_owner"

	// MaxQuestions is how many decisions one report asks an owner to make.
	MaxQuestions = 5

	maxListed = 5 // consumers or files named in one candidate
)

const graphGap = "imports are resolved for TypeScript, JavaScript, Go, Python and Rust only; C++, Unreal assets, dynamic loading and users outside this repository are not seen"

// Options narrows the report. Without any it covers every component that is no
// longer active and everything whose review date has passed.
type Options struct {
	ID       string // a component
	Path     string // a tracked file or folder
	LocalDir string // an untracked folder on this disk
	Now      time.Time
}

// Reason is one piece of evidence.
type Reason struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// Consumers are the files outside a candidate that import it, by what they are.
type Consumers struct {
	Active      int      `json:"active"`
	TestOnly    int      `json:"test_only"`
	Legacy      int      `json:"legacy"` // in components that are no longer active
	ActiveFiles []string `json:"active_files,omitempty"`
	OtherFiles  []string `json:"other_files,omitempty"`
}

// Candidate is one thing and what should happen to it.
type Candidate struct {
	Kind         string     `json:"kind"` // component, path, local_dir, retirement or crutch
	ID           string     `json:"id"`
	Path         string     `json:"path,omitempty"`
	Stage        string     `json:"stage,omitempty"`
	Disposition  string     `json:"disposition"`
	Reasons      []Reason   `json:"reasons"`
	Files        int        `json:"files"`
	Bytes        int64      `json:"bytes"`
	AtLeast      bool       `json:"at_least,omitempty"` // the walk stopped at its limit
	Consumers    *Consumers `json:"consumers,omitempty"`
	Recovery     *Recovery  `json:"recovery,omitempty"`
	CoverageGaps []string   `json:"coverage_gaps,omitempty"`
	Suggested    []string   `json:"suggested,omitempty"` // for a person to run
	recommended  string
}

// Question groups the candidates that one answer settles.
type Question struct {
	Scope        []string `json:"scope"`
	Question     string   `json:"question"`
	Files        int      `json:"files"`
	Bytes        int64    `json:"bytes"`
	Active       int      `json:"active_consumers"`
	TestOnly     int      `json:"test_only_consumers"`
	Recovery     string   `json:"recovery"`
	CoverageGaps []string `json:"coverage_gaps,omitempty"`
	Recommended  string   `json:"recommended"`
}

// Report is the JSON payload emitted by `waypost cleanup`.
type Report struct {
	SchemaVersion    string            `json:"schema_version"`
	Snapshot         repoview.Identity `json:"snapshot"`
	Candidates       []Candidate       `json:"candidates"`
	Questions        []Question        `json:"questions"`
	QuestionsOmitted int               `json:"questions_omitted,omitempty"`
	CoverageGaps     []string          `json:"coverage_gaps"`
}

type evaluation struct {
	p       *project.Snapshot
	now     time.Time
	index   map[string]bool // files that hold decision records
	stages  map[string]string
	graph   *archgraph.Report
	changed map[string]bool
	git     bool
	tags    map[string]*archive
}

// Evaluate reads the working tree in p and answers for the selected things.
func Evaluate(p *project.Snapshot, opts Options) (*Report, error) {
	e := &evaluation{p: p, now: opts.Now.UTC(), index: make(map[string]bool), stages: make(map[string]string), git: p.View.GitDir != "", tags: make(map[string]*archive)}
	out := &Report{SchemaVersion: "1", Snapshot: p.View.Identity, Candidates: []Candidate{}, Questions: []Question{}, CoverageGaps: []string{}}
	narrowed := opts.ID != "" || opts.Path != "" || opts.LocalDir != ""

	// A folder outside Git needs no graph, so ask about it before loading one.
	if opts.LocalDir != "" {
		c, err := e.localDir(opts.LocalDir)
		if err != nil {
			return nil, err
		}
		out.Candidates = append(out.Candidates, *c)
	}
	var components []compmap.Component
	for _, c := range p.Map.Components {
		if stage := c.Lifecycle.EffectiveStage(); c.Lifecycle.Legacy() {
			e.stages[c.ID] = stage
		}
		if c.ID == opts.ID || !narrowed && c.Lifecycle.Legacy() {
			components = append(components, c)
		}
	}
	if opts.ID != "" && len(components) == 0 {
		return nil, fmt.Errorf("no component has the id %q", opts.ID)
	}
	if opts.Path != "" {
		if err := realPath(p.View.Repo, "--path", opts.Path); err != nil {
			return nil, err
		}
	}
	if len(components) > 0 || opts.Path != "" {
		if err := e.load(); err != nil {
			return nil, err
		}
		out.CoverageGaps = append(out.CoverageGaps, graphGap)
		if n := len(e.graph.ScanErrors); n > 0 {
			out.CoverageGaps = append(out.CoverageGaps, fmt.Sprintf("%d files could not be scanned for imports, the first is %s", n, e.graph.ScanErrors[0]))
		}
	}
	for _, c := range components {
		out.Candidates = append(out.Candidates, e.component(c))
	}
	if opts.Path != "" {
		c, err := e.path(opts.Path)
		if err != nil {
			return nil, err
		}
		out.Candidates = append(out.Candidates, *c)
	}
	if !narrowed {
		out.Candidates = append(out.Candidates, e.retirements()...)
		out.Candidates = append(out.Candidates, e.crutches()...)
	}
	out.Questions, out.QuestionsOmitted = questions(out.Candidates)
	return out, nil
}

func (e *evaluation) load() error {
	for _, r := range decisions.Discover(e.p.View).Records {
		rel, _, _ := strings.Cut(r.Path, "#")
		e.index[rel] = true
	}
	for _, rel := range []string{decisions.OutcomesFile, decisions.OtherOutcomesFile} {
		if _, ok := e.p.View.Files[rel]; ok {
			e.index[rel] = true
		}
	}
	// The boundary policy may ignore tests. Here they matter, so it is left out.
	graph, err := archgraph.AnalyzeWithOptions(e.p.View.Repo, e.p.Map, nil, archgraph.AnalyzeOptions{View: e.p.View})
	if err != nil {
		return fmt.Errorf("scan imports: %w", err)
	}
	e.graph = graph
	if e.git {
		if e.changed, err = worktreeChanges(e.p.View.Repo); err != nil {
			return err
		}
	}
	return nil
}

// target is a set of tracked files with what the policy says about them.
type target struct {
	Candidate
	inside     func(rel string) bool
	files      []string // tracked
	untracked  int
	lifecycle  *config.ComponentLifecycle
	dependents []string // active components that declare a dependency on it
	shared     int      // files that another active component owns too
	whole      bool     // Path holds these files and no others
}

func (e *evaluation) component(c compmap.Component) Candidate {
	t := &target{Candidate: Candidate{Kind: "component", ID: c.ID, Path: c.Root, Stage: c.Lifecycle.EffectiveStage()}, lifecycle: c.Lifecycle}
	t.inside = func(rel string) bool { return e.p.Map.PrimaryOwner(rel) == c.ID }
	for _, other := range e.p.Map.Components {
		if other.ID != c.ID && e.stages[other.ID] == "" && slices.Contains(other.DependsOn, c.ID) {
			t.dependents = append(t.dependents, other.ID)
		}
	}
	e.collect(t)
	for _, rel := range t.files {
		if slices.ContainsFunc(e.p.Map.OwnersOf(rel), func(id string) bool { return id != c.ID && e.stages[id] == "" && !e.contains(id, c.ID) }) {
			t.shared++
		}
	}
	e.decide(t)
	return t.Candidate
}

// contains reports that one component is a folder around the other, which owns
// everything below it without using it.
func (e *evaluation) contains(outer, inner string) bool {
	root := func(id string) string {
		for _, c := range e.p.Map.Components {
			if c.ID == id {
				return path.Clean(c.Root)
			}
		}
		return ""
	}
	a, b := root(outer), root(inner)
	return a != b && (a == "." || strings.HasPrefix(b, a+"/"))
}

func (e *evaluation) path(rel string) (*Candidate, error) {
	t := &target{Candidate: Candidate{Kind: "path", ID: rel, Path: rel, Stage: config.StageActive}}
	t.inside = func(name string) bool { return name == rel || strings.HasPrefix(name, rel+"/") }
	e.collect(t)
	if len(t.files) == 0 {
		if t.untracked > 0 {
			return nil, fmt.Errorf("--path %q holds no tracked file, use --local-dir for a folder outside Git", rel)
		}
		return nil, fmt.Errorf("--path %q holds no tracked file", rel)
	}
	owner := e.p.Map.PrimaryOwner(t.files[0])
	if slices.ContainsFunc(t.files, func(name string) bool { return e.p.Map.PrimaryOwner(name) != owner }) {
		owner = ""
	}
	for _, c := range e.p.Map.Components {
		if owner != "" && c.ID == owner {
			t.lifecycle, t.Stage = c.Lifecycle, c.Lifecycle.EffectiveStage()
		}
	}
	e.decide(t)
	return &t.Candidate, nil
}

func (e *evaluation) collect(t *target) {
	root := path.Clean(t.Path)
	t.whole = root != "." && root != ""
	for _, rel := range e.p.View.Paths() {
		file := e.p.View.Files[rel]
		if !t.inside(rel) {
			if file.Tracked && strings.HasPrefix(rel, root+"/") {
				t.whole = false
			}
			continue
		}
		if !file.Tracked {
			t.untracked++
			continue
		}
		t.files = append(t.files, rel)
		t.Bytes += file.Size
		if rel != root && !strings.HasPrefix(rel, root+"/") {
			t.whole = false
		}
	}
	t.Files = len(t.files)
}

func (c *Candidate) because(code, format string, args ...any) {
	c.Reasons = append(c.Reasons, Reason{code, fmt.Sprintf(format, args...)})
}

// decide walks the table from the strongest veto down. A row that keeps
// something ends the walk. Doubts are collected, because the owner needs all of
// them to answer.
func (e *evaluation) decide(t *target) {
	keep := func(code, format string, args ...any) {
		t.because(code, format, args...)
		t.Disposition = KeepAsEvidence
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
	doubts := len(t.Reasons)
	if l.Legacy() || t.Kind == "path" {
		e.recovery(t)
	}
	if r := t.Recovery; r != nil && r.State == "moved" {
		doubts++
	}
	switch held := t.Recovery != nil && t.Recovery.held(); {
	case doubts > 0:
		t.Disposition, t.recommended = AskOwner, KeepAsEvidence
		if l.Disposable() && len(t.files) > 0 && !t.has("uncommitted") {
			t.recommended = ArchiveToTag
			if held {
				t.recommended = SafeToPrune
				if t.has("graph_blind", "scan_errors", "named_by", "shared_files", "declared_dependents", "test_consumers", "legacy_consumers") {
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

// recordPath covers the records of a part that was once a project of its own.
// Discovery reads only those at the root.
func recordPath(rel string) bool {
	if !strings.EqualFold(path.Ext(rel), ".md") {
		return false
	}
	return slices.ContainsFunc(strings.Split(strings.ToLower(path.Dir(rel)), "/"), func(dir string) bool {
		return dir == "decisions" || dir == "adr" || dir == "adrs"
	}) || strings.EqualFold(path.Base(rel), "decisions.md")
}

func (c *Candidate) has(codes ...string) bool {
	return slices.ContainsFunc(c.Reasons, func(r Reason) bool { return slices.Contains(codes, r.Code) })
}

func (e *evaluation) consumers(t *target) {
	t.Consumers = &Consumers{}
	name := func(list *[]string, i archgraph.Importer) {
		if len(*list) < maxListed {
			*list = append(*list, fmt.Sprintf("%s:%d", i.File, i.Line))
		}
	}
	for _, i := range e.graph.ImportersOf(t.inside) {
		switch {
		case project.TestFile(i.File):
			t.Consumers.TestOnly++
			name(&t.Consumers.OtherFiles, i)
		case e.stages[i.Component] != "":
			t.Consumers.Legacy++
			name(&t.Consumers.OtherFiles, i)
		default:
			t.Consumers.Active++
			name(&t.Consumers.ActiveFiles, i)
		}
	}
}

// coverage doubts silence from a graph that could not have heard anything.
func (e *evaluation) coverage(t *target) {
	blind, first := 0, ""
	for _, rel := range t.files {
		if unseenCode(rel) && !e.graph.Scanned(rel) {
			if blind++; first == "" {
				first = rel
			}
		}
	}
	if blind > 0 {
		gap := fmt.Sprintf("%d of its files are in a language or format whose users the import graph cannot see, the first is %s", blind, first)
		t.CoverageGaps = append(t.CoverageGaps, gap)
		t.because("graph_blind", "%s", gap)
	}
	if n := len(e.graph.ScanErrors); n > 0 {
		t.because("scan_errors", "%d files of this repository could not be scanned for imports", n)
	}
}

// Unreal assets and build files load each other by name.
var assetExtensions = []string{".uasset", ".umap", ".uproject", ".uplugin", ".ush", ".usf", ".m", ".mm", ".cc", ".cxx", ".hh", ".inl", ".scala", ".dart", ".ex", ".exs", ".lua", ".zig", ".sql", ".proto", ".graphql"}

func unseenCode(rel string) bool {
	return project.ProductionFile(rel) && !archgraph.IsSupportedSource(rel) || slices.Contains(assetExtensions, strings.ToLower(path.Ext(rel)))
}

func (e *evaluation) uncommitted(t *target) {
	if !e.git {
		t.because("no_git", "this folder is not a Git repository, so nothing could bring it back")
		return
	}
	dirty := t.untracked
	for _, rel := range t.files {
		if e.changed[rel] || !e.p.View.Files[rel].Clean {
			dirty++
		}
	}
	if dirty > 0 {
		t.because("uncommitted", "%d file(s) hold work that no commit has", dirty)
	}
}

func (e *evaluation) retirements() []Candidate {
	cfg := e.p.Config()
	if cfg == nil {
		return nil
	}
	today := e.now.Format(time.DateOnly)
	var out []Candidate
	for _, r := range cfg.Retirements {
		if r.ReviewAfter == "" || today <= r.ReviewAfter {
			continue
		}
		c := Candidate{Kind: "retirement", ID: r.ID, Path: config.ConfigFileName, Disposition: SafeToPrune}
		places, skipped := 0, false
		// One at a time and without a base, so every use counts.
		for _, f := range staleness.Inspect(staleness.Input{View: e.p.View, Retirements: []config.Retirement{r}, Now: e.now}).Findings {
			switch f.Code {
			case "retired_reference", "retired_path":
				places += max(1, len(f.Paths))
			case "retirement_scan_skipped":
				skipped = true
			}
		}
		switch {
		case places > 0:
			c.Disposition = KeepAsEvidence
			c.because("still_found", "it was due for review on %s and still finds %d place(s)", r.ReviewAfter, places)
		case skipped:
			c.Disposition, c.recommended = AskOwner, KeepAsEvidence
			c.because("not_searched", "it was due for review on %s, and some files could not be searched", r.ReviewAfter)
		default:
			c.because("nothing_found", "it was due for review on %s and nothing uses the old name", r.ReviewAfter)
			c.Suggested = []string{"remove " + r.ID + " from retirements in " + config.ConfigFileName, "waypost sync --apply"}
		}
		out = append(out, c)
	}
	return out
}

func (e *evaluation) crutches() []Candidate {
	today := e.now.Format(time.DateOnly)
	var out []Candidate
	add := func(id, rel, due, exit, how string, tracked bool) {
		c := Candidate{Kind: "crutch", ID: id, Path: rel, Disposition: SafeToPrune, Suggested: []string{how}}
		c.because("review_passed", "it was due for review on %s", due)
		if exit != "" {
			c.because("drop_when", "confirm first: %s", exit)
		}
		if !tracked {
			c.Disposition, c.recommended = AskOwner, KeepAsEvidence
			c.because("uncommitted", "%s holds work that no commit has", rel)
		}
		out = append(out, c)
	}
	committed := func(rel string) bool {
		if e.changed == nil && e.git {
			e.changed, _ = worktreeChanges(e.p.View.Repo)
		}
		file := e.p.View.Files[rel]
		return e.changed != nil && file.Tracked && file.Clean && !e.changed[rel]
	}
	for _, c := range agentgov.Scan(e.p.View).InlineCrutches() {
		if c.Expired(today) {
			add(c.ID, fmt.Sprintf("%s:%d", c.Path, c.Line), c.ReviewAfter, c.DropWhen, "remove the marker and the lines it covers in "+c.Path, committed(c.Path))
		}
	}
	// Only what this repository declares can be removed here.
	raw, ok, err := e.p.View.Lookup(config.ConfigFileName, repopath.MaxPolicyBytes)
	if !ok || err != nil {
		return out
	}
	cfg, err := config.ParseBytes(raw, config.ConfigFileName)
	if err != nil {
		return out
	}
	due := func(kind, date string) bool { return kind == "crutch" && date != "" && today > date }
	policy := committed(config.ConfigFileName)
	for _, r := range cfg.Rules {
		if due(r.Kind, r.ReviewAfter) {
			add("rule:"+r.ID, config.ConfigFileName, r.ReviewAfter, r.DropWhen, "remove rule "+r.ID+" from "+config.ConfigFileName, policy)
		}
	}
	for _, s := range cfg.Skills {
		if due(s.Kind, s.ReviewAfter) {
			rel := config.CanonicalSkillsDir + "/" + s.ID + "/SKILL.md"
			add("skill:"+s.ID, rel, s.ReviewAfter, s.DropWhen, "waypost skills retire "+s.ID, committed(rel))
		}
	}
	for _, a := range cfg.Agents {
		if due(a.Kind, a.ReviewAfter) {
			rel := config.CanonicalAgentsDir + "/" + a.ID + ".md"
			add("agent:"+a.ID, rel, a.ReviewAfter, a.DropWhen, "waypost skills retire "+a.ID+" --agent", committed(rel))
		}
	}
	return out
}

// asks says what the owner knows and the repository does not, most telling first.
var asks = []struct{ code, question string }{
	{"tracked_files", "The folder holds files that Git tracks. Is it a cache at all?"},
	{"nested_repository", "The folder holds another Git repository. Does its history exist anywhere else?"},
	{"not_ignored", "Is anything in this folder work that was never committed?"},
	{"local_cache", "Can this folder be rebuilt, and is nobody using it now?"},
	{"uncommitted", "Should the uncommitted work in it be committed or dropped?"},
	{"no_git", "Is there a copy of this anywhere else?"},
	{"delete_when", "Has the condition in delete_when been met?"},
	{"still_active", "Is this finished? If so, give it a lifecycle stage and a review date."},
	{"migration_over", "Is the migration that this documents over?"},
	{"no_files", "Can the empty component leave the policy?"},
	{"test_consumers", "Do its remaining tests protect anything that still ships?"},
	{"legacy_consumers", "Can it go together with the old components that use it?"},
	{"declared_dependents", "Do the components that declare it still need it?"},
	{"shared_files", "Which component should own the shared files?"},
	{"named_by", "Do the files that name it still run?"},
	{"graph_blind", "Does anything outside the import graph still load it?"},
	{"scan_errors", "Does a file that could not be scanned use it?"},
	{"tag_moved", "The tag on the remote is another commit. Which one is right?"},
	{"keep_reason", "Does the written reason to keep it still hold?"},
	{"no_review_date", "When should it be looked at again?"},
	{"not_searched", "Do the files that could not be searched still use the old name?"},
}

// questions groups the open candidates by what they need to know, the largest
// first, because an owner answers five questions and skims fifty.
func questions(candidates []Candidate) ([]Question, int) {
	groups := make(map[string]*Question)
	var order []string
	for _, c := range candidates {
		if c.Disposition != AskOwner {
			continue
		}
		text := "Can this go?"
		for _, ask := range asks {
			if c.has(ask.code) {
				text = ask.question
				break
			}
		}
		recovery := "no archive tag"
		switch {
		case c.Recovery != nil:
			recovery = c.Recovery.String()
		case c.Kind == "local_dir":
			recovery = "not in Git, so deleting it is final"
		case c.Kind != "component" && c.Kind != "path":
			recovery = "in Git history"
		}
		key := strings.Join([]string{text, c.recommended, recovery}, "\x00")
		q := groups[key]
		if q == nil {
			q = &Question{Question: text, Recommended: c.recommended, Recovery: recovery}
			groups[key], order = q, append(order, key)
		}
		q.Scope = append(q.Scope, c.ID)
		q.Files += c.Files
		q.Bytes += c.Bytes
		if c.Consumers != nil {
			q.Active += c.Consumers.Active
			q.TestOnly += c.Consumers.TestOnly
		}
		for _, gap := range c.CoverageGaps {
			if len(q.CoverageGaps) < maxListed && !slices.Contains(q.CoverageGaps, gap) {
				q.CoverageGaps = append(q.CoverageGaps, gap)
			}
		}
	}
	out := make([]Question, 0, len(order))
	for _, key := range order {
		out = append(out, *groups[key])
	}
	slices.SortStableFunc(out, func(a, b Question) int { return cmp.Compare(b.Bytes, a.Bytes) })
	keep := min(len(out), MaxQuestions)
	return out[:keep], len(out) - keep
}

var errOutside = errors.New("must be a path inside the repository, without .. or a leading slash")
