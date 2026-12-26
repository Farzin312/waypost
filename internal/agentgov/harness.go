package agentgov

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

// The checks in this file find settings that an agent harness accepts and then
// ignores, or text that it rewrites. They are advice, so a new binary never
// blocks a repository that passed with the previous one.

// claudeSettings are in the order Claude Code merges their deny lists. A rule in
// the shared file must not rely on somebody's local one.
var claudeSettings = []string{".claude/settings.json", ".claude/settings.local.json"}

func (i *Inventory) scanHarness() {
	denied := make(map[string]bool)
	for _, rel := range claudeSettings {
		if raw, ok := i.readHarness("claude_dead_deny_rule", rel); ok {
			i.deadDenyRules(rel, raw, denied)
		}
	}
	for _, rel := range i.paths {
		if ok, _ := path.Match(".codex/agents/*.toml", rel); !ok {
			continue
		}
		if raw, ok := i.readHarness("codex_dead_agent_setting", rel); ok && tomlTopLevelKeys(string(raw))["sandbox_mode"] {
			i.codexSandbox = append(i.codexSandbox, rel)
		}
	}
}

// readHarness spends the inventory budget. A file that does not fit is named as
// unchecked, but it does not make the inventory incomplete: that fails CI, and
// these checks only advise.
func (i *Inventory) readHarness(code, rel string) ([]byte, bool) {
	file := i.view.Files[rel]
	if !file.Regular() {
		return nil, false
	}
	limit := max(0, min(maxDefinitionBytes, i.remaining))
	raw, err := i.view.Read(rel, limit)
	if err != nil {
		i.advise(code, rel, "unread", "not checked: "+err.Error())
		return nil, false
	}
	i.remaining -= len(raw)
	return raw, true
}

func (i *Inventory) advise(code, subject, detail, message string) {
	i.findings = append(i.findings, newFinding(code, subject, detail, message, 1, true))
}

// Claude Code matches file writes against Edit and Read rules only. The path *
// is the exception: Write(*) means the whole tool, exactly as Write does.
var fileWriteRule = regexp.MustCompile(`^(?:Write|MultiEdit)\((.+)\)$`)

func (i *Inventory) deadDenyRules(rel string, raw []byte, denied map[string]bool) {
	// Maps keep the keys case-sensitive, as they are for Claude Code.
	var settings, permissions map[string]json.RawMessage
	var deny []any
	if json.Unmarshal(raw, &settings) != nil || json.Unmarshal(settings["permissions"], &permissions) != nil ||
		json.Unmarshal(permissions["deny"], &deny) != nil {
		return
	}
	seen := make(map[string]bool)
	var dead [][]string
	for _, entry := range deny {
		rule, ok := entry.(string)
		if !ok || seen[rule] {
			continue
		}
		denied[rule], seen[rule] = true, true
		if m := fileWriteRule.FindStringSubmatch(rule); m != nil && m[1] != "*" {
			dead = append(dead, m)
		}
	}
	for _, m := range dead {
		rule, edit, read := m[0], "Edit("+m[1]+")", "Read("+m[1]+")"
		message := fmt.Sprintf("%s in permissions.deny matches nothing and leaves its target unprotected unless a broader rule covers it; replace it with %s, or %s to block reading too", rule, edit, read)
		switch {
		case denied[edit]:
			message = fmt.Sprintf("%s in permissions.deny is dead and redundant, because %s already covers it; remove it", rule, edit)
		case denied[read]:
			message = fmt.Sprintf("%s in permissions.deny is dead; %s already blocks the Read, Edit and Write tools there, so remove it or replace it with %s to cover NotebookEdit too", rule, read, edit)
		}
		i.advise("claude_dead_deny_rule", rel, rule, message)
	}
}

// codexFindings needs the policy, so it runs for each evaluation. The detail
// stays empty to give both policy floors the same fingerprint.
func (i *Inventory) codexFindings(r *Report, registered map[string]metadata) {
	for _, rel := range i.codexSandbox {
		id := strings.TrimSuffix(path.Base(rel), ".toml")
		message := "sets sandbox_mode, which Codex ignores in an agent file; the subagent inherits the sandbox of its parent session, so remove the key and start the parent with the sandbox you need"
		if registered[key("agent", id)].readOnly {
			message = fmt.Sprintf("sets sandbox_mode, which Codex ignores in an agent file; agent %s is read_only in policy, but Codex does not enforce that and the subagent inherits the sandbox of its parent session", id)
		}
		r.add("codex_dead_agent_setting", rel, "", message, 1, true)
	}
}

// tomlTopLevelKeys lists the undotted keys before the first table. It is empty
// when the scanned part is not well formed, because no tool would load the file.
func tomlTopLevelKeys(text string) map[string]bool {
	if !utf8.ValidString(text) {
		return nil
	}
	text = strings.TrimPrefix(text, "\uFEFF")
	keys := make(map[string]bool)
	for {
		text = strings.TrimLeft(text, " \t\r\n")
		switch {
		case text == "" || text[0] == '[':
			return keys
		case text[0] == '#':
			_, text, _ = strings.Cut(text, "\n")
			continue
		}
		m := tomlKey.FindStringSubmatch(text)
		if m == nil {
			return nil
		}
		if m[2] == "" {
			keys[strings.Trim(m[1], `"'`)] = true
		}
		end, ok := tomlValueEnd(text[len(m[0]):])
		if !ok {
			return nil
		}
		text = text[len(m[0])+end:]
	}
}

const tomlKeyPart = `(?:[A-Za-z0-9_-]+|"(?:[^"\\\n]|\\.)*"|'[^'\n]*')`

var tomlKey = regexp.MustCompile(`^(` + tomlKeyPart + `)((?:[ \t]*\.[ \t]*` + tomlKeyPart + `)*)[ \t]*=`)

// tomlValueEnd returns the offset of the line end that closes a value. Strings,
// arrays and inline tables can hold line breaks and text that looks like a key.
func tomlValueEnd(text string) (int, bool) {
	depth := 0
	for n := 0; n < len(text); {
		switch c := text[n]; c {
		case '\n':
			if depth == 0 {
				return n, true
			}
			n++
		case '#':
			end := strings.IndexByte(text[n:], '\n')
			if end < 0 {
				return len(text), depth == 0
			}
			n += end
		case '"', '\'':
			size := tomlString(text[n:])
			if size == 0 {
				return 0, false
			}
			n += size
		case '[', '{':
			depth++
			n++
		case ']', '}':
			if depth--; depth < 0 {
				return 0, false
			}
			n++
		default:
			n++
		}
	}
	return len(text), depth == 0
}

// tomlString returns the length of the string that text starts with, or 0 when
// it is not closed. Only double quotes have escapes.
func tomlString(text string) int {
	quote := text[:1]
	long := strings.HasPrefix(text, strings.Repeat(quote, 3))
	if long {
		quote = strings.Repeat(quote, 3)
	}
	for n := len(quote); n < len(text); n++ {
		switch {
		case text[n] == '\\' && quote[0] == '"':
			n++
		case text[n] == '\n' && !long:
			return 0
		case strings.HasPrefix(text[n:], quote):
			n += len(quote)
			// A long string may end with one or two quotes of its own.
			for extra := 0; long && extra < 2 && n < len(text) && text[n] == quote[0]; extra++ {
				n++
			}
			return n
		}
	}
	return 0
}

// argPlaceholders lists the distinct $0 to $9 in code that Claude Code replaces
// with an argument of the skill. It leaves alone an escaped \$1, a longer number,
// a price such as $1.50 or $1,000, and a digit after one or two capitals (US$5).
func argPlaceholders(body string) []string {
	var found [10]bool
	for _, code := range markdownCode(body) {
		for n := 0; n+1 < len(code); n++ {
			if code[n] != '$' || code[n+1] < '0' || code[n+1] > '9' || notPlaceholder.MatchString(code[n+2:]) {
				continue
			}
			before := code[:n]
			capitals := len(before) - len(strings.TrimRight(before, "ABCDEFGHIJKLMNOPQRSTUVWXYZ"))
			if strings.HasSuffix(before, `\`) || strings.HasSuffix(before, "$") || capitals == 1 || capitals == 2 {
				continue
			}
			found[code[n+1]-'0'] = true
		}
	}
	var out []string
	for digit, ok := range found {
		if ok {
			out = append(out, fmt.Sprintf("$%d", digit))
		}
	}
	return out
}

var (
	notPlaceholder = regexp.MustCompile(`^(?:\w|\.\d|,\d{3}(?:\D|$))`)
	quoteMarker    = regexp.MustCompile(`^(?:[ \t]*>)+`)
	listMarker     = regexp.MustCompile(`^(?:[ \t]*(?:[-+*]|\d{1,9}[.)])[ \t]+)+`)
	blockStart     = regexp.MustCompile(`^[ \t]*(?:#{1,6}[ \t]|\|)`)
	fenceStart     = regexp.MustCompile("^[ \t]*(`{3,}|~{3,})(.*)$")
)

// markdownCode returns the fenced code and the inline code spans of a page.
func markdownCode(body string) []string {
	var out []string
	for _, block := range markdownBlocks(body) {
		if block.code {
			out = append(out, block.text)
			continue
		}
		for _, span := range codeSpans(block.text) {
			out = append(out, block.text[span[0]:span[1]])
		}
	}
	return out
}

// markdownBlock is one line of fenced code or one block of prose, without its
// quote markers. Lines count from 1.
type markdownBlock struct {
	line int
	text string
	code bool
}

// markdownBlocks splits a page. A code span never crosses a block, so a stray
// backtick cannot turn prose into code.
func markdownBlocks(body string) []markdownBlock {
	var out []markdownBlock
	var block strings.Builder
	line, start := 0, 1
	flush := func(next int) {
		if block.Len() > 0 {
			out = append(out, markdownBlock{line: start, text: block.String()})
			block.Reset()
		}
		start = next
	}
	fence, fenceIndent, fenceQuoted := "", 0, false
	for raw := range strings.SplitSeq(body, "\n") {
		line++
		text := raw
		quoted := quoteMarker.MatchString(raw)
		if quoted && (fence == "" || fenceQuoted) {
			text = quoteMarker.ReplaceAllString(raw, "")
		}
		if fence != "" && (!fenceQuoted || quoted) {
			trimmed := strings.TrimSpace(text)
			indent := len(text) - len(strings.TrimLeft(text, " \t"))
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" && indent <= fenceIndent+3 {
				fence = ""
			} else {
				out = append(out, markdownBlock{line: line, text: text, code: true})
			}
			start = line + 1
			continue
		}
		fence = "" // A quoted fence also ends with its quote.
		item := listMarker.ReplaceAllString(text, "")
		if m := fenceStart.FindStringSubmatch(item); m != nil && (m[1][0] == '~' || !strings.Contains(m[2], "`")) {
			flush(line + 1)
			fence, fenceQuoted = m[1], quoted
			fenceIndent = strings.Index(text, m[1])
			continue
		}
		starts := blockStart.MatchString(text)
		if starts || item != text || strings.TrimSpace(text) == "" {
			flush(line)
		}
		block.WriteString(text)
		block.WriteByte('\n')
		if starts {
			flush(line + 1)
		}
	}
	flush(line)
	return out
}

// codeSpans pairs each run of backticks with the next run of the same length
// and returns the offsets of the text between them.
func codeSpans(text string) [][2]int {
	var out [][2]int
	code := spans{text: text}
	for n := 0; n < len(text); {
		if text[n] == '\\' {
			n += 2
			continue
		}
		size := backticks(text[n:])
		if size == 0 {
			n++
			continue
		}
		n += size
		if end := code.end(n, size); end >= 0 {
			out = append(out, [2]int{n, end})
			n = end + size
		}
	}
	return out
}

// spans finds the ends of code spans in one text. It lists every run of
// backticks once, by length, and each lookup moves a cursor forward, so a pass
// is linear however many lengths have no partner.
type spans struct {
	text string
	runs map[int][]int
}

// end returns where the run of size backticks that closes a span begins, or -1.
// Lookups must not move backwards, and from must follow a whole run.
func (s *spans) end(from, size int) int {
	if s.runs == nil {
		s.runs = make(map[int][]int)
		for n := 0; ; {
			next := strings.IndexByte(s.text[n:], '`')
			if next < 0 {
				break
			}
			n += next
			run := backticks(s.text[n:])
			s.runs[run] = append(s.runs[run], n)
			n += run
		}
	}
	left := s.runs[size]
	for len(left) > 0 && left[0] < from {
		left = left[1:]
	}
	s.runs[size] = left
	if len(left) == 0 {
		return -1
	}
	return left[0]
}

func backticks(text string) int { return len(text) - len(strings.TrimLeft(text, "`")) }
