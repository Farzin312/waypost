package agentgov

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Only links and @imports are checked. A path in prose or in a code span is
// often an example, a generated file or one in another repository.

var (
	linkDefinition = regexp.MustCompile(`(?m)^ {0,3}\[[^\]^\r\n][^\]\r\n]*\]:[ \t]+(<[^>\r\n]+>|\S+)[ \t]*(?:["'(].*)?$`)
	importMention  = regexp.MustCompile(`(?m)(?:^|[ \t(])@([^\s@]+)`)
	linkScheme     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)
	lineSuffix     = regexp.MustCompile(`:\d+(?:[-:]\d+)?$`)
	placeholder    = regexp.MustCompile("[<>{}$*…|\"`\\\\]|\\.\\.\\.|NNN|XXX|YYYY|(?:^|/)path/to(?:/|$)")
)

const maxDestination = 1024 // bytes

// documentTypes are the files an @import can load. Without this limit a package
// such as @scope/name or a decorator would look like an import.
var documentTypes = []string{".md", ".mdc", ".markdown", ".txt", ".yaml", ".yml", ".json", ".toml"}

type guidanceLink struct {
	target   string
	line     int
	imported bool
}

// scanLinks runs last, so the extra pages it reads take nothing from the budget
// of the checks that can block.
func (i *Inventory) scanLinks() {
	var pages []page
	have := make(map[string]bool)
	for _, p := range i.pages {
		have[p.path] = true
		// Folder and harness files keep their own conventions for paths.
		if !sampleGuidance(p.path) && (!p.extra || p.path == "GEMINI.md") {
			pages = append(pages, p)
		}
	}
	for _, rel := range i.paths {
		if have[rel] || sampleGuidance(rel) || !markdownFile(rel) ||
			!strings.HasPrefix(rel, ".agents/skills/") && !strings.HasPrefix(rel, ".agents/agents/") {
			continue
		}
		file := i.view.Files[rel]
		if limit := min(maxDefinitionBytes, i.remaining); file.Regular() && file.Size <= int64(limit) {
			if raw, err := i.view.Read(rel, limit); err == nil {
				i.remaining -= len(raw)
				pages = append(pages, page{path: rel, text: string(raw)})
			}
		}
	}
	slices.SortStableFunc(pages, func(a, b page) int { return strings.Compare(a.path, b.path) })
	count := 0
	seen := make(map[[2]string]bool)
	for _, p := range pages {
		for _, link := range guidanceLinks(p.text) {
			message := i.deadLink(p, link)
			if at := [2]string{p.path, link.target}; message == "" || seen[at] {
				continue
			} else {
				seen[at] = true
			}
			if count++; count <= maxAdvice {
				i.deadLinks = append(i.deadLinks, newFinding("dead_guidance_link", p.path, link.target,
					fmt.Sprintf("line %d %s", link.line, message), 1, true))
			}
		}
	}
	if n := count - maxAdvice; n > 0 {
		i.deadLinks = append(i.deadLinks, newFinding("dead_guidance_link", "guidance", "omitted",
			fmt.Sprintf("%d more dead links are not listed", n), n, true))
	}
}

// sampleGuidance reports material that is copied elsewhere, where its links
// have another base.
func sampleGuidance(rel string) bool {
	return strings.Contains(rel, "/assets/") || strings.Contains(rel, "/templates/") || strings.Contains(strings.ToLower(path.Base(rel)), "template")
}

func (i *Inventory) deadLink(p page, link guidanceLink) string {
	target := link.target
	if path.Base(p.path) == "SKILL.md" && !link.imported {
		// invalid_definition reports these, and it can block.
		if rel := strings.TrimPrefix(target, "./"); strings.HasPrefix(rel, "references/") || strings.HasPrefix(rel, "../references/") {
			return ""
		}
	}
	rel := path.Join(path.Dir(p.path), target)
	if i.reachable(rel) {
		return ""
	}
	root := path.Clean(target)
	fromRoot := !strings.HasPrefix(root, "../") && i.reachable(root)
	switch {
	case link.imported && fromRoot:
		return ""
	case link.imported:
		return fmt.Sprintf("imports @%s, which does not exist; correct the path or remove the import", target)
	case fromRoot:
		return fmt.Sprintf("links to %s, which exists only from the repository root; make the link relative to this file", target)
	}
	return fmt.Sprintf("links to %s, which does not exist; correct the link or remove it", target)
}

// reachable accepts whatever cannot be checked here: a path outside the
// repository or below a symlink or submodule.
func (i *Inventory) reachable(rel string) bool {
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || i.dirs[rel] || hasFile(i.view, rel) {
		return true
	}
	for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
		if file, ok := i.view.Files[dir]; ok && !file.Regular() {
			return true
		}
	}
	return false
}

// guidanceLinks lists the relative links and imports of a page. Code and
// comments hold examples, so they are skipped.
func guidanceLinks(body string) []guidanceLink {
	var out []guidanceLink
	comment := false
	for _, block := range markdownBlocks(body) {
		if block.code {
			continue
		}
		var text string
		text, comment = maskExamples(block.text, comment)
		breaks := lineBreaks(text)
		add := func(offset int, target string, imported bool) {
			if target, ok := localTarget(target, imported); ok {
				out = append(out, guidanceLink{target, block.line + sort.SearchInts(breaks, offset), imported})
			}
		}
		inlineTargets(text, func(at int, target string) { add(at, target, false) })
		for _, m := range linkDefinition.FindAllStringSubmatchIndex(text, -1) {
			add(m[2], strings.Trim(text[m[2]:m[3]], "<>"), false)
		}
		for _, m := range importMention.FindAllStringSubmatchIndex(text, -1) {
			add(m[2], strings.TrimRight(text[m[2]:m[3]], ".,;:!?)'\"*_"), true)
		}
	}
	return out
}

// inlineTargets finds each "](" with an opening bracket somewhere before it. A
// page can hold a hundred thousand, so no step looks over the rest of the text.
func inlineTargets(text string, found func(at int, target string)) {
	bracket := strings.IndexByte(text, '[')
	if bracket < 0 {
		return
	}
	for at := bracket + 1; ; at += 2 {
		next := strings.Index(text[at:], "](")
		if next < 0 {
			return
		}
		at += next
		if text[at-1] != '\\' {
			if target, ok := linkDestination(text[at+2:]); ok {
				found(at, target)
			}
		}
	}
}

func lineBreaks(text string) []int {
	var out []int
	for n := range len(text) {
		if text[n] == '\n' {
			out = append(out, n)
		}
	}
	return out
}

// maskExamples blanks code spans and comments and keeps every offset. A comment
// can run across blocks. Whichever opens first hides the marks of the other.
func maskExamples(text string, comment bool) (string, bool) {
	masked := []byte(text)
	blank := func(from, to int) {
		for n := from; n < to; n++ {
			if masked[n] != '\n' {
				masked[n] = ' '
			}
		}
	}
	code := spans{text: text}
	for n := 0; n < len(text); {
		if comment {
			end := strings.Index(text[n:], "-->")
			if end < 0 {
				blank(n, len(text))
				break
			}
			blank(n, n+end+3)
			n, comment = n+end+3, false
			continue
		}
		size := backticks(text[n:])
		switch {
		case size > 0:
			n += size
			if end := code.end(n, size); end >= 0 {
				blank(n, end)
				n = end + size
			}
		case strings.HasPrefix(text[n:], "<!--"):
			comment = true
		case text[n] == '\\':
			n += 2
		default:
			n++
		}
	}
	return string(masked), comment
}

// linkDestination reads what follows "](". It accepts balanced parentheses, as
// in app/(auth)/page.tsx, and rejects text that is not a link.
func linkDestination(text string) (string, bool) {
	text = strings.TrimLeft(text, " \t")
	if strings.HasPrefix(text, "<") {
		target, _, ok := strings.Cut(text[1:min(len(text), maxDestination+2)], ">")
		return target, ok && !strings.Contains(target, "\n")
	}
	depth, end := 0, -1
	for n := 0; n < min(len(text), maxDestination) && end < 0; n++ {
		switch text[n] {
		case '(':
			depth++
		case ')':
			if depth--; depth < 0 {
				return text[:n], n > 0
			}
		case ' ', '\t', '\n':
			end = n
		}
	}
	if end <= 0 || depth != 0 {
		return "", false
	}
	// Only a quoted title may follow.
	rest := strings.TrimLeft(text[end:], " \t\n")
	return text[:end], rest != "" && strings.ContainsRune(`)"'(`, rune(rest[0]))
}

// localTarget reduces a destination to a path. It is false for a URL, an anchor,
// a placeholder and anything that is not clearly a file or directory here.
func localTarget(target string, imported bool) (string, bool) {
	target, _, _ = strings.Cut(target, "#")
	target, _, _ = strings.Cut(target, "?")
	decoded, err := url.PathUnescape(target)
	if err != nil {
		return "", false
	}
	target = lineSuffix.ReplaceAllString(strings.TrimSpace(decoded), "")
	if target == "" || strings.HasPrefix(target, "/") || strings.HasPrefix(target, "~") ||
		linkScheme.MatchString(target) || placeholder.MatchString(target) || strings.ContainsAny(target, "\n\x00") {
		return "", false
	}
	if imported {
		return target, strings.HasPrefix(target, "./") || strings.HasPrefix(target, "../") ||
			slices.Contains(documentTypes, strings.ToLower(path.Ext(target)))
	}
	return target, strings.ContainsAny(target, "./")
}
