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
	s := &scan{Input: in, files: make(map[string]*file)}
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
	if n := len(s.skipped); n > 0 {
		names := strings.Join(s.skipped[:min(3, n)], ", ")
		if n > 3 {
			names += fmt.Sprintf(" and %d more", n-3)
		}
		s.add(Finding{Code: "retirement_scan_skipped", Path: s.skipped[0], Subject: "scan", Message: "not searched, because of the 1 MiB file or 64 MiB total limit: " + names})
	}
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
	text   string
	folded string
	blocks []paragraph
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
	spent   int
	skipped []string
	report  Report
}

func (s *scan) add(f Finding) { s.report.Findings = append(s.report.Findings, f) }

// read returns nil for a file that holds no text or is over a limit.
func (s *scan) read(rel string) *file {
	if f, ok := s.files[rel]; ok {
		return f
	}
	s.files[rel] = nil
	entry := s.View.Files[rel]
	if !entry.Regular() {
		return nil
	}
	if entry.Size > maxFileBytes || s.spent+int(entry.Size) > maxReadBytes {
		if !media(rel) {
			s.skipped = append(s.skipped, rel)
		}
		return nil
	}
	raw, err := s.View.Read(rel, maxFileBytes)
	if err != nil {
		s.skipped = append(s.skipped, rel)
		return nil
	}
	s.spent += len(raw)
	s.report.Files++
	if unreadable(raw) {
		return nil
	}
	s.files[rel] = newFile(raw)
	return s.files[rel]
}

func newFile(raw []byte) *file {
	text := strings.ToValidUTF8(string(raw), "?")
	return &file{text: text, folded: fold(text)}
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
		paths: compmap.CompileGlobs(r.Match.Paths), replacement: fold(squeeze(r.ReplacedBy))}
	for _, literal := range r.Match.Literals {
		literal = squeeze(literal)
		if !r.Match.CaseSensitive {
			literal = fold(literal)
		}
		out.literals = append(out.literals, literal)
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
		text := p.lower
		if r.Match.CaseSensitive {
			text = p.text
		}
		var spans [][2]int
		for _, literal := range r.literals {
			for _, at := range find(text, literal) {
				spans = append(spans, [2]int{at, at + len(literal)})
			}
		}
		if len(spans) == 0 || len(find(p.lower, r.replacement)) > 0 || p.marked(r.ID) {
			continue
		}
		// Two literals can overlap in one mention.
		slices.SortFunc(spans, func(a, b [2]int) int { return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(b[1], a[1])) })
		end := 0
		for _, span := range spans {
			if span[0] >= end {
				out = append(out, p.line(span[0]))
				end = span[1]
			}
		}
	}
	return out
}

func (s *scan) retirements(index *decisions.Index) {
	s.paths = s.View.Paths()
	today := s.Now.UTC().Format(time.DateOnly)
	for _, retirement := range s.Retirements {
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
			f := s.read(rel)
			if f == nil {
				continue
			}
			if lines := r.hits(rel, f); len(lines) > 0 {
				s.mention(r, rel, lines)
			}
		}
	}
}

func (s *scan) mention(r rule, rel string, lines []int) {
	blocking, note := r.EffectiveMode() == "enforce", ""
	if r.EffectiveMode() == "ratchet" && s.Base != nil {
		if before, ok := s.before(r, rel); ok && len(lines) > before {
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

// before counts the mentions in the base tree. It is false when the old file
// could not be read, because a wrong count must not fail a change.
func (s *scan) before(r rule, rel string) (int, bool) {
	if old, ok := s.Renames[rel]; ok {
		rel = old
	}
	entry, exists := s.Base.Files[rel]
	if !exists || !r.searches(rel) {
		return 0, true
	}
	if !entry.Regular() {
		return 0, true
	}
	raw, err := s.Base.Read(rel, maxFileBytes)
	if err != nil {
		return 0, false
	}
	if unreadable(raw) {
		return 0, true
	}
	return len(r.hits(rel, newFile(raw))), true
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
			s.add(Finding{Code: "retired_path", Subject: r.ID, Path: group.paths[0], Blocking: group.blocking,
				Message: fmt.Sprintf("belongs to %s, which is retired (%s); %s", r.Retired, names, r.advice(false))})
		}
	}
}
