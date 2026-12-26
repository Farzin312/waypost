// Package cleanup says what a repository could let go of and what speaks
// against it. It reads and reports. Nothing here deletes, tags or writes.
//
// There is no score. One piece of evidence for keeping something outweighs any
// number of reasons to delete it, and doubt goes to the owner as a question.
package cleanup

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/archgraph"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/project"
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
	Offline  bool   // do not ask the remote about archive tags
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
	removes      func(rel string) bool // the tracked files it would take away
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
	globs   map[string][]string // a policy pattern to its tracked files
}

// Evaluate reads the working tree in p and answers for the selected things.
func Evaluate(p *project.Snapshot, opts Options) (*Report, error) {
	e := &evaluation{p: p, now: opts.Now.UTC(), index: make(map[string]bool), stages: make(map[string]string), git: p.View.GitDir != "", tags: make(map[string]*archive), globs: make(map[string][]string)}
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
	var targets []*target
	for _, c := range components {
		targets = append(targets, e.component(c))
	}
	if opts.Path != "" {
		t, err := e.path(opts.Path)
		if err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	// Everything local comes first, so that one question to the remote can cover
	// every tag that turned out to matter.
	for _, t := range targets {
		e.weigh(t)
	}
	e.askRemote(targets, opts.Offline)
	for _, t := range targets {
		e.conclude(t)
		out.Candidates = append(out.Candidates, t.Candidate)
	}
	if !narrowed {
		out.Candidates = append(out.Candidates, e.retirements()...)
		out.Candidates = append(out.Candidates, e.crutches()...)
	}
	e.keepLastProofs(out.Candidates)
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
		if e.changed, err = uncommittedPaths(e.p.View.Repo); err != nil {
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
	owned      map[string]bool
	kept       bool // decided before recovery mattered
	doubts     int
}

func (e *evaluation) component(c compmap.Component) *target {
	t := &target{Candidate: Candidate{Kind: "component", ID: c.ID, Path: c.Root, Stage: c.Lifecycle.EffectiveStage()}, lifecycle: c.Lifecycle}
	t.inside = func(rel string) bool { return e.p.Map.PrimaryOwner(rel) == c.ID }
	e.collect(t)
	e.owners(t, map[string]bool{c.ID: true})
	return t
}

func (e *evaluation) path(rel string) (*target, error) {
	t := &target{Candidate: Candidate{Kind: "path", ID: rel, Path: rel, Stage: config.StageActive}}
	t.inside = func(name string) bool { return name == rel || strings.HasPrefix(name, rel+"/") }
	e.collect(t)
	if len(t.files) == 0 {
		if t.untracked > 0 {
			return nil, fmt.Errorf("--path %q holds no tracked file, use --local-dir for a folder outside Git", rel)
		}
		return nil, fmt.Errorf("--path %q holds no tracked file", rel)
	}
	ids := make(map[string]bool)
	for _, name := range t.files {
		ids[e.p.Map.PrimaryOwner(name)] = true
	}
	for _, c := range e.p.Map.Components {
		if len(ids) == 1 && ids[c.ID] {
			t.lifecycle, t.Stage = c.Lifecycle, c.Lifecycle.EffectiveStage()
		}
	}
	e.owners(t, ids)
	return t, nil
}

func (e *evaluation) collect(t *target) {
	t.removes = t.inside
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
		case r.Blocks() && !e.ended(r.Decision):
			c.Disposition, c.recommended = AskOwner, KeepAsEvidence
			c.because("nothing_found", "it was due for review on %s and nothing uses the old name", r.ReviewAfter)
			c.because("decision_stands", "it blocks in CI, which fails a change that removes it unless %s", retirementExit(r))
		default:
			c.because("nothing_found", "it was due for review on %s and nothing uses the old name", r.ReviewAfter)
			c.Suggested = []string{"remove " + r.ID + " from retirements in " + config.ConfigFileName, "waypost sync --apply"}
		}
		out = append(out, c)
	}
	return out
}

var errOutside = errors.New("must be a path inside the repository, without .. or a leading slash")
