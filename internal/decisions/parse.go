package decisions

import (
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// metadata maps normalized known keys to their values. A scope and the links
// between records may hold several.
type metadata map[string][]string

var knownKeys = []string{"id", "title", "status", "date", "lens", "scope", "reopen_when", "learned", "supersedes", supersededBy, amends, guard}

// supersededBy is read to name a successor. It is never required, and a value
// that cannot be read does not make the record unreadable.
const supersededBy = "superseded_by"

// amends and guard came later. Older records may use these words for prose.
const (
	amends = "amends"
	guard  = "guard"
)

// optional keys never make a record unreadable.
func optional(key string) bool { return key == supersededBy || key == amends || key == guard }

func listKey(key string) bool { return key == "scope" || linkKey(key) }

func linkKey(key string) bool { return key == "supersedes" || optional(key) }

func knownKey(name string) (string, bool) {
	key := strings.NewReplacer(" ", "_", "-", "_").Replace(strings.ToLower(strings.TrimSpace(name)))
	return key, slices.Contains(knownKeys, key)
}

func (m metadata) add(key string, values []string) error {
	if _, ok := m[key]; ok {
		return fmt.Errorf("%s is repeated", key)
	}
	if key == "scope" {
		var scope []string
		for _, value := range values {
			for item := range strings.SplitSeq(value, ",") {
				if item = unquote(item); item != "" {
					scope = append(scope, item)
				}
			}
		}
		values = scope
	}
	m[key] = values
	return nil
}

func (m metadata) text(key string) string {
	// Folding whitespace keeps every field on one line.
	return strings.Join(strings.Fields(strings.Join(m[key], " ")), " ")
}

func (m metadata) record(rel, title string) Record {
	if own := m.text("title"); own != "" {
		title = own
	}
	folded := func(key string) (out []string) {
		for _, item := range m[key] {
			if item = strings.Join(strings.Fields(item), " "); item != "" {
				out = append(out, item)
			}
		}
		return out
	}
	replaces, changes := folded("supersedes"), folded(amends)
	var guards []string
	named := make(map[string]bool)
	for _, item := range folded(guard) {
		for part := range strings.SplitSeq(item, ",") {
			if part = unquote(part); part != "" && !named[part] {
				named[part] = true
				guards = append(guards, part)
			}
		}
	}
	extra := max(0, len(guards)-maxGuards)
	return Record{
		ID: m.text("id"), Title: title, Status: m.text("status"), Date: m.text("date"), Lens: m.text("lens"),
		Scope: m["scope"], ReopenWhen: m.text("reopen_when"), Learned: m.text("learned"), Supersedes: strings.Join(replaces, ", "), Path: rel,
		Amends: strings.Join(changes, ", "), Guard: guards[:len(guards)-extra], extraGuards: extra,
		replaces: replaces, replacedBy: m[supersededBy], changes: changes,
	}
}

func parse(rel string, raw []byte) ([]Record, []error) {
	if !utf8.Valid(raw) {
		return nil, []error{errors.New("file must be UTF-8 text")}
	}
	text := strings.ReplaceAll(strings.TrimPrefix(string(raw), "\uFEFF"), "\r\n", "\n")
	meta, body, err := frontmatter(text)
	if err != nil {
		return nil, []error{err}
	}
	lines := proseLines(body)
	// A title or date alone describes the file, not a single decision.
	if rel == SharedFile && !slices.ContainsFunc(knownKeys, func(key string) bool {
		return key != "title" && key != "date" && !optional(key) && len(meta[key]) > 0
	}) {
		if records, problems := parseSections(rel, lines); len(records)+len(problems) > 0 {
			return records, problems
		}
	}
	title := strings.TrimSuffix(path.Base(rel), path.Ext(rel))
	for _, line := range lines {
		if level, name := heading(line); level == 1 {
			title = name
			break
		}
	}
	return []Record{meta.record(rel, title)}, nil
}

func frontmatter(text string) (metadata, string, error) {
	meta := metadata{}
	first, rest, _ := strings.Cut(text, "\n")
	if strings.TrimRight(first, " \t") != "---" {
		return meta, text, nil
	}
	header, body, found := "", "", false
	for offset := 0; offset < len(rest); {
		line, _, _ := strings.Cut(rest[offset:], "\n")
		next := min(len(rest), offset+len(line)+1)
		if strings.TrimRight(line, " \t") == "---" {
			header, body, found = rest[:offset], rest[next:], true
			break
		}
		offset = next
	}
	if !found {
		return nil, "", errors.New("frontmatter has no closing ---")
	}
	// The leading newline makes YAML line numbers match the file.
	decoder := yaml.NewDecoder(strings.NewReader("\n" + header))
	var doc yaml.Node
	if err := decoder.Decode(&doc); err == io.EOF {
		return meta, body, nil
	} else if err != nil {
		return nil, "", fmt.Errorf("invalid frontmatter: %w", err)
	}
	if err := decoder.Decode(new(yaml.Node)); err != io.EOF {
		return nil, "", errors.New("frontmatter must contain one YAML mapping")
	}
	if len(doc.Content) != 1 {
		return meta, body, nil
	}
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.ShortTag() == "!!null" {
		return meta, body, nil
	}
	if root.Kind != yaml.MappingNode {
		return nil, "", errors.New("frontmatter must be a YAML mapping")
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, ok := knownKey(root.Content[i].Value)
		if !ok {
			continue
		}
		values, ok := scalars(root.Content[i+1], listKey(key))
		if optional(key) && (!ok || meta[key] != nil) {
			continue
		}
		if !ok {
			want := "a single value"
			if listKey(key) {
				want = "a string or a list of strings"
			}
			return nil, "", fmt.Errorf("%s must be %s", key, want)
		}
		if err := meta.add(key, values); err != nil {
			return nil, "", err
		}
	}
	return meta, body, nil
}

func scalars(node *yaml.Node, list bool) ([]string, bool) {
	switch {
	case node.Kind == yaml.ScalarNode && node.ShortTag() == "!!null":
		return nil, true
	case node.Kind == yaml.ScalarNode:
		return []string{node.Value}, true
	case node.Kind != yaml.SequenceNode || !list:
		return nil, false
	}
	var out []string
	for _, item := range node.Content {
		if item.Kind != yaml.ScalarNode || item.ShortTag() == "!!null" {
			return nil, false
		}
		out = append(out, item.Value)
	}
	return out, true
}

type section struct {
	level int
	title string
	meta  metadata
}

// parseSections reads records from second and third level headings. A section
// with metadata is a record. A section without any is a pointer, unless it only
// groups annotated subsections or explains the section above it.
func parseSections(rel string, lines []string) ([]Record, []error) {
	var sections []section
	var problems []error
	for i, line := range lines {
		level, title := heading(line)
		if level != 2 && level != 3 {
			continue
		}
		meta, err := inlineMetadata(lines[i+1:])
		if err != nil {
			problems = append(problems, fmt.Errorf("section %q: %w", title, err))
		}
		sections = append(sections, section{level, title, meta})
	}
	var records []Record
	nested := false
	for i, s := range sections {
		nested = nested || s.level == 2
		if s.meta == nil {
			continue // already reported
		}
		if len(s.meta) == 0 {
			if s.level == 3 && nested || s.level == 2 && groups(sections[i+1:]) {
				continue
			}
		}
		records = append(records, s.meta.record(rel, s.title))
	}
	return records, problems
}

func groups(following []section) bool {
	for _, s := range following {
		if s.level == 2 {
			return false
		}
		if len(s.meta) != 0 || s.meta == nil {
			return true
		}
	}
	return false
}

var (
	headingLine = regexp.MustCompile(`^ {0,3}(#{1,6})[ \t]+(.*?)(?:[ \t]+#+)?[ \t]*$`)
	// Matches "key: value", "- key: value", "**Key:** value" and "**Key**: value".
	metadataLine = regexp.MustCompile(`^\s*(?:[-*+]\s+)?(?:\*\*([A-Za-z][\w -]{0,31})(?::\*\*|\*\*:)|([A-Za-z][\w -]{0,31}):)(?:\s+(.*))?$`)
	listLine     = regexp.MustCompile(`^\s*[-*+]\s+(.+)$`)
)

func heading(line string) (int, string) {
	m := headingLine.FindStringSubmatch(line)
	if m == nil || m[2] == "" {
		return 0, ""
	}
	return len(m[1]), m[2]
}

// inlineMetadata reads the key and value lines directly below a heading.
// Prose, code and headings end the block. Unknown keys are ignored.
func inlineMetadata(lines []string) (metadata, error) {
	meta := metadata{}
	for i := 0; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		m := metadataLine.FindStringSubmatch(lines[i])
		if m == nil {
			break
		}
		key, ok := knownKey(m[1] + m[2])
		if !ok {
			continue
		}
		value := strings.TrimSpace(m[3])
		values := []string{unquote(value)}
		switch {
		case value == "":
			values = nil
			for listKey(key) && i+1 < len(lines) && !metadataLine.MatchString(lines[i+1]) {
				item := listLine.FindStringSubmatch(lines[i+1])
				if item == nil {
					break
				}
				values = append(values, item[1])
				i++
			}
		case linkKey(key) && strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]"):
			// A Markdown link ends differently and stays one value.
			var node yaml.Node
			if yaml.Unmarshal([]byte(value), &node) == nil && len(node.Content) == 1 {
				if items, ok := scalars(node.Content[0], true); ok {
					values = items
				}
			}
		case key == "scope" && strings.HasPrefix(value, "["):
			var node yaml.Node
			if yaml.Unmarshal([]byte(value), &node) != nil || len(node.Content) != 1 {
				return nil, errors.New("scope is not a valid list")
			}
			if values, ok = scalars(node.Content[0], true); !ok {
				return nil, errors.New("scope must be a string or a list of strings")
			}
		}
		if optional(key) && meta[key] != nil {
			continue
		}
		if err := meta.add(key, values); err != nil {
			return nil, err
		}
	}
	// These two alone do not turn a section into a record.
	for key := range meta {
		if key != amends && key != guard {
			return meta, nil
		}
	}
	return metadata{}, nil
}

// proseLines blanks HTML comments and replaces fenced code with a line that is
// neither a heading nor metadata, so examples never become records.
func proseLines(body string) []string {
	const code = "\x00"
	lines := strings.Split(body, "\n")
	fence, comment := "", false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case comment:
			comment = !strings.Contains(line, "-->")
			lines[i] = ""
		case fence != "":
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
			lines[i] = code
		case strings.HasPrefix(trimmed, "<!--"):
			comment = !strings.Contains(trimmed, "-->")
			lines[i] = ""
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			info := strings.TrimLeft(trimmed, trimmed[:1])
			if trimmed[0] != '`' || !strings.Contains(info, "`") {
				fence = trimmed[:len(trimmed)-len(info)]
				lines[i] = code
			}
		}
	}
	return lines
}

// unquote removes one pair of quotes or backticks around a whole value.
func unquote(value string) string {
	value = strings.TrimSpace(value)
	if len(value) < 2 || !strings.ContainsRune("\"'`", rune(value[0])) || value[0] != value[len(value)-1] {
		return value
	}
	if inner := value[1 : len(value)-1]; !strings.Contains(inner, value[:1]) {
		return strings.TrimSpace(inner)
	}
	return value
}
