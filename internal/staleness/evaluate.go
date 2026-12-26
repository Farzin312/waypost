package staleness

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/repoview"
)

// Finding is one stale reference. Only a retirement can block.
type Finding struct {
	Code     string
	Subject  string // a retirement or decision id
	Path     string
	Paths    []string // every file, when the finding covers more than one
	Line     int
	Message  string
	Blocking bool
}

// Place is the file and line, as an editor accepts them.
func (f Finding) Place() string {
	if f.Line > 0 {
		return fmt.Sprintf("%s:%d", f.Path, f.Line)
	}
	return f.Path
}

// In returns the given paths that the finding is about.
func (f Finding) In(paths []string) []string {
	covered := f.Paths
	if len(covered) == 0 {
		covered = []string{f.Path}
	}
	var out []string
	for _, rel := range covered {
		if slices.Contains(paths, rel) {
			out = append(out, rel)
		}
	}
	return out
}

func (f Finding) String() string { return fmt.Sprintf("[%s] %s %s", f.Code, f.Place(), f.Message) }

// Input holds the tree to check. Base is the tree a ratchet compares with; it
// is nil when there is none, and then a ratchet only warns.
type Input struct {
	View, Base  *repoview.View
	Retirements []config.Retirement
	Renames     map[string]string
	Now         time.Time
}

// Report lists what Inspect found, blocking findings first.
type Report struct {
	Findings []Finding
	Files    int
	// Relevant is false when the project has nothing that could be stale: no
	// retirement, no superseded decision and no conflict between decisions.
	Relevant bool
}

func (r Report) Blocking() int {
	n := 0
	for _, f := range r.Findings {
		if f.Blocking {
			n++
		}
	}
	return n
}

// Inspect runs every check on one tree.
func Inspect(in Input) Report {
	s := &scan{Input: in, files: make(map[string]*file), spent: make(map[bool]int)}
	records := decisions.Discover(in.View).Records
	index := decisions.NewIndex(in.View, records)
	conflicts := index.Consistency()
	s.report.Relevant = len(in.Retirements) > 0 || len(conflicts) > 0 || slices.ContainsFunc(records, decisions.Record.Replaced)
	if !s.report.Relevant {
		return s.report
	}
	s.retirements(index)
	s.citations(index, records)
	for _, f := range conflicts {
		s.report.Findings = append(s.report.Findings, Finding{Code: f.Code, Subject: f.Subject, Path: f.Path, Message: f.Message})
	}
	s.unsearched(s.failed, true)
	s.unsearched(slices.DeleteFunc(s.skipped, func(rel string) bool { return slices.Contains(s.failed, rel) }), false)
	slices.SortStableFunc(s.report.Findings, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(severity(a), severity(b)), cmp.Compare(a.Path, b.Path), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Code, b.Code))
	})
	return s.report
}

func severity(f Finding) int {
	if f.Blocking {
		return 0
	}
	return 1
}

type file struct {
	text    string
	folded  string
	blocks  []paragraph
	skipped bool // it may hold text, but could not be read
}

func (f *file) paragraphs(rel string) []paragraph {
	if f.blocks == nil {
		f.blocks = paragraphs(rel, f.text)
	}
	return f.blocks
}

type scan struct {
	Input
	files   map[string]*file
	paths   []string
	spent   map[bool]int // bytes of text read for blocking and for other rules
	skipped []string
	failed  []string // skipped files that a blocking rule had to search
	report  Report
}

func (s *scan) add(f Finding) { s.report.Findings = append(s.report.Findings, f) }

func (s *scan) unsearched(paths []string, blocking bool) {
	if len(paths) == 0 {
		return
	}
	names := strings.Join(paths[:min(3, len(paths))], ", ")
	if n := len(paths) - 3; n > 0 {
		names += fmt.Sprintf(" and %d more", n)
	}
	message := "not searched, because it could not be read or is over a size limit: " + names
	if blocking {
		message += "; a blocking retirement covers it, so make it smaller or split it"
	}
	s.add(Finding{Code: "retirement_scan_skipped", Path: paths[0], Paths: paths, Subject: "scan", Blocking: blocking, Message: message})
}

// read returns nil for a file that holds no text. Blocking rules run first and
// have a budget of their own, so that nothing else can leave them without one.
func (s *scan) read(rel string, blocking bool) *file {
	if f, ok := s.files[rel]; ok {
		return f
	}
	s.files[rel] = nil
	entry := s.View.Files[rel]
	if !entry.Regular() || media(rel) {
		return nil
	}
	limit, budget := maxFileBytes, maxReadBytes-s.spent[blocking]
	if blocking {
		limit = maxBlockingFileBytes
	}
	var raw []byte
	err := errOverLimit
	if entry.Size <= int64(limit) {
		raw, err = s.View.Read(rel, limit)
	}
	switch {
	case err == nil && unreadable(raw):
		return nil // costs nothing, or binary files would use up the budget
	case err != nil || len(raw) > budget:
		s.skipped = append(s.skipped, rel)
		s.files[rel] = &file{skipped: true}
		return s.files[rel]
	}
	s.spent[blocking] += len(raw)
	s.report.Files++
	s.files[rel] = newFile(raw)
	return s.files[rel]
}

func newFile(raw []byte) *file {
	text := strings.ToValidUTF8(string(raw), "?")
	return &file{text: text, folded: config.FoldCase(text)}
}

// rule is a retirement with its patterns prepared.
type rule struct {
	config.Retirement
	scopes, allow, paths []compmap.Glob
	literals             []string
	replacement          string
}

func compile(r config.Retirement) rule {
	out := rule{Retirement: r, scopes: compmap.CompileGlobs(r.ScopeGlobs()), allow: compmap.CompileGlobs(r.Allow),
		paths: compmap.CompileGlobs(r.Match.Paths), replacement: r.Match.Normal(r.ReplacedBy)}
	for _, literal := range r.Match.Literals {
		out.literals = append(out.literals, r.Match.Normal(literal))
	}
	return out
}

func (r rule) searches(rel string) bool {
	return len(r.literals) > 0 && compmap.MatchCompiled(r.scopes, rel) && !historical(rel) && !noise(rel) && !compmap.MatchCompiled(r.allow, rel)
}

// forbids matches a path that should be gone. Scopes limit the text search only.
func (r rule) forbids(rel string) bool {
	return compmap.MatchCompiled(r.paths, rel) && !historical(rel) && !compmap.MatchCompiled(r.allow, rel)
}

// hits returns the line of each live mention.
func (r rule) hits(rel string, f *file) []int {
	whole := f.folded
	if r.Match.CaseSensitive {
		whole = f.text
	}
	// Most files hold none of the words, so rule them out before splitting.
	if !slices.ContainsFunc(r.literals, func(literal string) bool {
		return !slices.ContainsFunc(strings.Fields(literal), func(word string) bool { return !strings.Contains(whole, word) })
	}) {
		return nil
	}
	var out []int
	for _, p := range f.paragraphs(rel) {
		in := p.folded
		if r.Match.CaseSensitive {
			in = p.source
		}
		var spans [][2]int
		for _, literal := range r.literals {
			for _, at := range config.FindWords(in.text, literal) {
				spans = append(spans, [2]int{at, at + len(literal)})
			}
		}
		// The old name can hold the new one, as "Old Kit" holds "Kit". That does
		// not name the replacement.
		named := slices.ContainsFunc(config.FindWords(in.text, r.replacement), func(at int) bool {
			return !slices.ContainsFunc(spans, func(span [2]int) bool { return span[0] <= at && at+len(r.replacement) <= span[1] })
		})
		if len(spans) == 0 || named || p.marked(r.ID) {
			continue
		}
		// Two literals can overlap in one mention.
		slices.SortFunc(spans, func(a, b [2]int) int { return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(b[1], a[1])) })
		end := 0
		for _, span := range spans {
			if span[0] >= end {
				out = append(out, p.line(in, span[0]))
				end = span[1]
			}
		}
	}
	return out
}

func (s *scan) retirements(index *decisions.Index) {
	s.paths = s.View.Paths()
	today := s.Now.UTC().Format(time.DateOnly)
	rules := slices.Clone(s.Retirements)
	slices.SortStableFunc(rules, func(a, b config.Retirement) int { return cmp.Compare(rank(a), rank(b)) })
	for _, retirement := range rules {
		r := compile(retirement)
		if r.ReviewAfter != "" && today > r.ReviewAfter {
			s.add(Finding{Code: "retirement_review_due", Subject: r.ID, Path: config.ConfigFileName, Message: fmt.Sprintf("retirement %s passed its review date %s; remove it if nobody uses the old name, or set a later date", r.ID, r.ReviewAfter)})
		}
		if r.Decision != "" {
			if _, known, _ := index.Resolve(r.Decision, "."); !known {
				s.add(Finding{Code: "retirement_decision_missing", Subject: r.ID, Path: config.ConfigFileName, Message: fmt.Sprintf("retirement %s names decision %s, which does not exist", r.ID, r.Decision)})
			}
		}
		s.stalePaths(r)
		for _, rel := range s.paths {
			if !r.searches(rel) {
				continue
			}
			f := s.read(rel, r.Blocks())
			if f == nil {
				continue
			}
			if f.skipped {
				if s.mustSearch(r, rel) && !slices.Contains(s.failed, rel) {
					s.failed = append(s.failed, rel)
				}
				continue
			}
			if lines := r.hits(rel, f); len(lines) > 0 {
				s.mention(r, rel, lines)
			}
		}
	}
}

func rank(r config.Retirement) int {
	if r.Blocks() {
		return 0
	}
	return 1
}

// mustSearch reports a file whose text could fail verification. A ratchet does
// not mind an old file that this change leaves alone.
func (s *scan) mustSearch(r rule, rel string) bool {
	switch r.EffectiveMode() {
	case "enforce":
		return true
	case "ratchet":
		return s.Base != nil && !s.unchanged(rel)
	}
	return false
}

// unchanged compares the recorded contents. In a working tree those are the
// staged ones, so an unstaged edit of equal size passes here and not in CI.
func (s *scan) unchanged(rel string) bool {
	now := s.View.Files[rel]
	if old, ok := s.Renames[rel]; ok {
		rel = old
	}
	old := s.Base.Files[rel]
	return now.Blob != "" && now.Blob == old.Blob && now.Size == old.Size
}

func (s *scan) mention(r rule, rel string, lines []int) {
	blocking, note := r.EffectiveMode() == "enforce", ""
	if r.EffectiveMode() == "ratchet" && s.Base != nil {
		switch before, err := s.before(r, rel); {
		case err != nil:
			blocking, note = true, ", and the base version could not be read to compare"
		case len(lines) > before:
			blocking, note = true, ", which is new"
			if before > 0 {
				note = fmt.Sprintf(", up from %d", before)
			}
		}
	}
	at := make([]string, 0, 3)
	for _, line := range slices.Compact(slices.Clone(lines)) {
		if len(at) == 3 {
			break
		}
		at = append(at, fmt.Sprint(line))
	}
	count := "once"
	if n := len(lines); n > 1 {
		word := "line"
		if len(at) > 1 {
			word = "lines"
		}
		count = fmt.Sprintf("%d times%s (%s %s)", n, note, word, strings.Join(at, ", "))
	} else {
		count += note
	}
	s.add(Finding{Code: "retired_reference", Subject: r.ID, Path: rel, Line: lines[0], Blocking: blocking,
		Message: fmt.Sprintf("mentions %s %s; %s", r.Retired, count, r.advice(true))})
}

func (r rule) advice(text bool) string {
	fix := "remove it"
	if r.ReplacedBy != "" {
		fix = "use " + r.ReplacedBy
	}
	if text {
		fix += ", or mark a deliberate mention with waypost:retired " + r.ID
	}
	if r.Decision != "" {
		fix += " (decision " + r.Decision + ")"
	}
	return fix
}

// before counts the mentions in the base tree.
func (s *scan) before(r rule, rel string) (int, error) {
	if old, ok := s.Renames[rel]; ok {
		rel = old
	}
	entry, exists := s.Base.Files[rel]
	if !exists || !r.searches(rel) || !entry.Regular() {
		return 0, nil
	}
	raw, err := s.Base.Read(rel, maxBlockingFileBytes)
	if err != nil || unreadable(raw) {
		return 0, err
	}
	return len(r.hits(rel, newFile(raw))), nil
}

func (s *scan) stalePaths(r rule) {
	var fresh, kept []string
	for _, rel := range s.paths {
		if !r.forbids(rel) {
			continue
		}
		old := rel
		if from, ok := s.Renames[rel]; ok {
			old = from
		}
		known := false
		if s.Base != nil {
			_, known = s.Base.Files[old]
			known = known && r.forbids(old)
		}
		if r.EffectiveMode() == "enforce" || r.EffectiveMode() == "ratchet" && s.Base != nil && !known {
			fresh = append(fresh, rel)
		} else {
			kept = append(kept, rel)
		}
	}
	for _, group := range []struct {
		paths    []string
		blocking bool
	}{{fresh, true}, {kept, false}} {
		if n := len(group.paths); n > 0 {
			names := group.paths[0]
			if n > 1 {
				names = fmt.Sprintf("%d files, such as %s", n, names)
			}
			s.add(Finding{Code: "retired_path", Subject: r.ID, Path: group.paths[0], Paths: group.paths, Blocking: group.blocking,
				Message: fmt.Sprintf("belongs to %s, which is retired (%s); %s", r.Retired, names, r.advice(false))})
		}
	}
}
