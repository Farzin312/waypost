package agentgov

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repopath"
)

const (
	crutchMarker     = "waypost:crutch"
	maxCrutchComment = 1024 // bytes
	maxDropWhen      = 240  // characters
)

// InlineCrutch is a dated workaround marked inside a page:
//
//	<!-- waypost:crutch id=retry-once review_after=2026-06-01 drop_when="the parser retries" -->
type InlineCrutch struct {
	ID          string `json:"id,omitempty"`
	Path        string `json:"path"`
	Line        int    `json:"line"`
	ReviewAfter string `json:"review_after,omitempty"`
	DropWhen    string `json:"drop_when,omitempty"`
	Problem     string `json:"problem,omitempty"` // why the marker cannot be read
}

// Expired reports a review date before today, given as YYYY-MM-DD.
func (c InlineCrutch) Expired(today string) bool { return c.Problem == "" && today > c.ReviewAfter }

// InlineCrutches lists the markers in every page that agents read.
func (i *Inventory) InlineCrutches() []InlineCrutch {
	var out []InlineCrutch
	for _, p := range i.pages {
		if p.sample || !strings.Contains(p.text, crutchMarker) {
			continue
		}
		for _, c := range inlineCrutches(p.text) {
			c.Path = p.path
			out = append(out, c)
		}
	}
	return out
}

// inlineCrutches reads the comments of a page once, from left to right. Code
// holds examples, so a marker in a code block or span does not count. Whichever
// of a code span and a comment opens first hides the other.
func inlineCrutches(text string) []InlineCrutch {
	var out []InlineCrutch
	var comment strings.Builder
	inside, line := false, 0
	collect := func(s string) {
		// Only the start decides, and a long comment is not a marker.
		comment.WriteString(s[:min(len(s), max(0, maxCrutchComment+1-comment.Len()))])
	}
	finish := func() {
		if c, ok := parseCrutch(comment.String()); ok {
			c.Line = line
			out = append(out, c)
		}
		comment.Reset()
		inside = false
	}
	for _, block := range markdownBlocks(text) {
		if block.code {
			continue
		}
		unmatched := make(map[int]bool)
		at := block.line // the line of offset n
		body := block.text
		advance := func(from, to int) { at += strings.Count(body[from:to], "\n") }
		for n := 0; n < len(body); {
			if inside {
				end := strings.Index(body[n:], "-->")
				if end < 0 {
					collect(body[n:])
					break
				}
				collect(body[n : n+end])
				advance(n, n+end)
				n += end + 3
				finish()
				continue
			}
			size := backticks(body[n:])
			switch {
			case size > 0:
				next := n + size
				if end := spanEnd(body, next, size, unmatched); end >= 0 {
					next = end + size
				}
				advance(n, next)
				n = next
			case strings.HasPrefix(body[n:], "<!-->"):
				n += 5 // HTML ends this comment here, so it cannot hide the next one
			case strings.HasPrefix(body[n:], "<!--->"):
				n += 6
			case strings.HasPrefix(body[n:], "<!--"):
				inside, line = true, at
				n += 4
			case body[n] == '\\' && n+1 < len(body) && body[n+1] != '\n':
				n += 2
			default:
				if body[n] == '\n' {
					at++
				}
				n++
			}
		}
	}
	if inside {
		if c, ok := parseCrutch(comment.String()); ok {
			c.Line, c.Problem = line, "the comment is not closed"
			out = append(out, c)
		}
	}
	return out
}

// parseCrutch reads the fields of one comment. It is false for any other comment.
func parseCrutch(comment string) (InlineCrutch, bool) {
	var c InlineCrutch
	rest, ok := strings.CutPrefix(strings.TrimSpace(comment), crutchMarker)
	if !ok || rest != "" && !strings.ContainsAny(rest[:1], " \t\n-") {
		return c, false
	}
	fail := func(format string, args ...any) (InlineCrutch, bool) {
		c.Problem = fmt.Sprintf(format, args...)
		return c, true
	}
	if len(comment) > maxCrutchComment {
		return fail("the marker is longer than %d bytes", maxCrutchComment)
	}
	seen := make(map[string]bool)
	for rest = strings.TrimSpace(rest); rest != ""; rest = strings.TrimSpace(rest) {
		name, value, ok := strings.Cut(rest, "=")
		if !ok || !slices.Contains([]string{"id", "review_after", "drop_when"}, name) {
			return fail("expected id=, review_after= or drop_when=\"...\"")
		}
		if seen[name] {
			return fail("%s is given twice", name)
		}
		seen[name] = true
		if strings.HasPrefix(value, `"`) {
			if value, rest, ok = strings.Cut(value[1:], `"`); !ok {
				return fail("%s has no closing quote", name)
			}
		} else if end := strings.IndexAny(value, " \t\n"); end >= 0 {
			value, rest = value[:end], value[end:]
		} else {
			rest = ""
		}
		value = strings.Join(strings.Fields(value), " ")
		switch name {
		case "id":
			c.ID = value
		case "review_after":
			c.ReviewAfter = value
		case "drop_when":
			c.DropWhen = value
		}
	}
	date, err := time.Parse(time.DateOnly, c.ReviewAfter)
	switch {
	case !config.ValidDefinitionID(c.ID):
		c.ID = ""
		return fail("id must be lowercase and hyphenated")
	case err != nil || date.Format(time.DateOnly) != c.ReviewAfter:
		return fail("review_after must be a date such as 2026-06-01")
	case c.DropWhen == "":
		return fail("drop_when must say what lets the workaround go")
	case utf8.RuneCountInString(c.DropWhen) > maxDropWhen:
		return fail("drop_when is longer than %d characters", maxDropWhen)
	}
	return c, true
}

// crutchFindings lists workarounds that are due, unreadable or have no way out.
func (i *Inventory) crutchFindings(r *Report, today string) {
	counts := make(map[string]int)
	advise := func(code, subject, detail, message string) {
		if counts[code]++; counts[code] <= maxAdvice {
			r.add(code, subject, detail, message, 1, true)
		}
	}
	for _, c := range i.InlineCrutches() {
		switch {
		case c.Problem != "":
			advise("invalid_inline_crutch", c.Path, fmt.Sprint(c.ID, " ", c.Problem), fmt.Sprintf("line %d has a waypost:crutch marker that cannot be read: %s", c.Line, c.Problem))
		case c.Expired(today):
			advise("expired_inline_crutch", c.Path, c.ID, fmt.Sprintf("line %d: crutch %s was due for review on %s; drop it when %s", c.Line, c.ID, c.ReviewAfter, c.DropWhen))
		}
	}
	for _, code := range sortedKeys(counts) {
		if n := counts[code] - maxAdvice; n > 0 {
			r.add(code, "guidance", "omitted", fmt.Sprintf("%d more findings of this kind are not listed", n), n, true)
		}
	}
	if missing := i.missingExits(); len(missing) > 0 {
		names := strings.Join(missing[:min(maxNamedPages, len(missing))], ", ")
		if n := len(missing) - maxNamedPages; n > 0 {
			names += fmt.Sprintf(" and %d more", n)
		}
		r.add("crutch_missing_exit", config.ConfigFileName, "", "say with drop_when what would let these crutches go: "+names, len(missing), true)
	}
}

// missingExits lists the crutches that this repository declares without
// drop_when. Those of a preset belong to the preset.
func (i *Inventory) missingExits() []string {
	raw, ok, err := i.view.Lookup(config.ConfigFileName, repopath.MaxPolicyBytes)
	if !ok || err != nil {
		return nil
	}
	cfg, err := config.ParseBytes(raw, config.ConfigFileName)
	if err != nil {
		return nil
	}
	var out []string
	check := func(name, kind, exit string) {
		if kind == "crutch" && strings.TrimSpace(exit) == "" {
			out = append(out, name)
		}
	}
	for _, rule := range cfg.Rules {
		check("rule:"+rule.ID, rule.Kind, rule.DropWhen)
	}
	for _, s := range cfg.Skills {
		check("skill:"+s.ID, s.Kind, s.DropWhen)
	}
	for _, a := range cfg.Agents {
		check("agent:"+a.ID, a.Kind, a.DropWhen)
	}
	return out
}
