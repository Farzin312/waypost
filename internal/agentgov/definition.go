package agentgov

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repoview"
	"gopkg.in/yaml.v3"
)

type definition struct {
	Entry
	lines, words, descriptionChars, colorCount, prohibitionCount int
	unknown, tools, skills, invalidReferences                    []string
	err                                                          string
	digest, model                                                string
	hidden                                                       []hiddenText
	toolsString, argumentHint                                    bool
	placeholders                                                 []string // $0 to $9 in code
	body                                                         string
}

// hiddenText is a character that an agent reads and a reviewer cannot see.
type hiddenText struct {
	path string
	line int
	char rune
}

func (h hiddenText) finding(subject string) Finding {
	return newFinding("hidden_text", subject, h.path, fmt.Sprintf("%s:%d hides U+%04X, which an agent reads and a reviewer cannot see", h.path, h.line, h.char), 1, false)
}

// appendHidden records the first hidden character in a file. Zero-width joiners
// stay legal because emoji and several scripts need them. Tag characters are
// legal only inside a complete emoji flag, which names a region in 3 to 6 of them.
func appendHidden(out []hiddenText, rel, text string) []hiddenText {
	line, flagEnd := 1, 0
	for n, c := range text {
		if n < flagEnd {
			continue
		}
		switch {
		case c == '\n':
			line++
		case c == 0x1F3F4:
			flagEnd = n + len(emojiFlag.FindString(text[n:]))
		case c >= 0xE0000 && c <= 0xE007F:
			return append(out, hiddenText{rel, line, c})
		case c == 0, c >= 0x202A && c <= 0x202E, c >= 0x2066 && c <= 0x2069, c == 0x034F, c == 0x200B, c == 0x2060, c == 0xFEFF && n > 0:
			return append(out, hiddenText{rel, line, c})
		}
	}
	return out
}

var skillFields = map[string]string{
	"name": "!!str", "description": "!!str", "license": "!!str", "compatibility": "!!str",
	"metadata": "strings", "allowed-tools": "!!str", "argument-hint": "!!str", "model": "!!str",
	"disable-model-invocation": "!!bool", "user-invocable": "!!bool",
}
var agentFields = map[string]string{
	"name": "!!str", "description": "!!str", "tools": "tools", "disallowedTools": "tools",
	"model": "!!str", "permissionMode": "!!str", "maxTurns": "!!int", "skills": "list",
}

var (
	hexColor        = regexp.MustCompile(`(?i)#[0-9a-f]{8}\b|#[0-9a-f]{6}\b|#[0-9a-f]{4}\b|#[0-9a-f]{3}\b`)
	prohibitionItem = regexp.MustCompile(`(?im)^\s*(?:[-+*]|[0-9]+[.)])\s+(?:\*{0,2})(?:never|do not|don't|don’t|must not|avoid)\s+`)
	emojiFlag       = regexp.MustCompile(`^\x{1F3F4}(?:[\x{E0030}-\x{E0039}\x{E0061}-\x{E007A}]{3,6}\x{E007F})?`)
	inlineLink      = regexp.MustCompile(`\]\(\s*(<[^>\r\n]+>|[^\s)]+)`)
	referenceLink   = regexp.MustCompile(`(?m)^ {0,3}\[[^]\r\n]+\]:[ \t]*(<[^>\r\n]+>|\S+)`)
)

func (d *definition) parse(raw []byte, view *repoview.View) {
	d.digest = fmt.Sprintf("%x", sha256.Sum256(raw))
	d.words = countWords(string(raw))
	d.lines = bytes.Count(raw, []byte{'\n'})
	if len(raw) != 0 && raw[len(raw)-1] != '\n' {
		d.lines++
	}
	if !utf8.Valid(raw) {
		d.err = "definition must be valid UTF-8"
		return
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	d.hidden = appendHidden(d.hidden, d.Path, text)
	header, body, err := splitDefinition(text)
	if err == nil {
		err = d.parseHeader(header)
	}
	if err != nil {
		d.err = err.Error()
	}
	if d.Category == "skill" {
		d.invalidReferences = invalidReferences(body, path.Dir(d.Path), view)
		if !d.argumentHint {
			d.placeholders = argPlaceholders(body)
		}
	}
	colors := make(map[string]bool)
	for _, hit := range hexColor.FindAllString(body, -1) {
		colors[strings.ToLower(hit)] = true
	}
	d.colorCount = len(colors)
	d.prohibitionCount = len(prohibitionItem.FindAllStringIndex(body, -1))
	d.body = body
	d.descriptionChars = utf8.RuneCountInString(d.Description)
}

func splitDefinition(text string) (header, body string, err error) {
	first, remaining, _ := strings.Cut(text, "\n")
	if first != "---" {
		return "", "", errors.New("definition must start with YAML frontmatter delimited by ---")
	}
	offset := 0
	for line := range strings.SplitSeq(remaining, "\n") {
		if line == "---" {
			body = remaining[min(len(remaining), offset+len(line)+1):]
			if strings.TrimSpace(body) == "" {
				return remaining[:offset], body, errors.New("definition requires a Markdown body")
			}
			return remaining[:offset], body, nil
		}
		offset += len(line) + 1
	}
	return "", "", errors.New("definition is missing the closing frontmatter delimiter")
}

func (d *definition) parseHeader(header string) error {
	var doc yaml.Node
	decoder := yaml.NewDecoder(strings.NewReader(header))
	if err := decoder.Decode(&doc); err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return errors.New("frontmatter must be a valid YAML mapping")
	}
	if err := decoder.Decode(new(yaml.Node)); err != io.EOF {
		return errors.New("frontmatter must contain one YAML mapping")
	}
	fields := skillFields
	if d.Category == "agent" {
		fields = agentFields
	}
	if err := validateYAML(doc.Content[0]); err != nil {
		return err
	}
	var invalid []string
	for i := 0; i < len(doc.Content[0].Content); i += 2 {
		k, v := doc.Content[0].Content[i].Value, doc.Content[0].Content[i+1]
		t, ok := fields[k]
		if !ok {
			d.unknown = append(d.unknown, k)
			continue
		}
		if !validField(v, t) {
			invalid = append(invalid, k)
			continue
		}
		switch k {
		case "name":
			if d.ID == "" {
				d.ID = v.Value
			}
			if !config.ValidDefinitionID(v.Value) || v.Value != d.ID {
				invalid = append(invalid, k)
			}
		case "description":
			d.Description = strings.TrimSpace(v.Value)
		case "compatibility":
			if utf8.RuneCountInString(v.Value) > 500 {
				invalid = append(invalid, k)
			}
		case "model":
			d.model = strings.TrimSpace(v.Value)
		case "tools":
			d.tools = values(v)
			d.toolsString = v.Kind == yaml.ScalarNode
		case "argument-hint":
			d.argumentHint = true
		case "skills":
			d.skills = values(v)
		}
	}
	for _, key := range []string{"name", "description"} {
		if !mappingContains(doc.Content[0], key) || key == "description" && d.Description == "" {
			invalid = append(invalid, key)
		}
	}
	if len(invalid) > 0 {
		slices.Sort(invalid)
		return fmt.Errorf("invalid or missing frontmatter fields: %s (name must match %q)", strings.Join(slices.Compact(invalid), ", "), d.ID)
	}
	return nil
}

func mappingContains(node *yaml.Node, key string) bool {
	for i := 0; i < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return true
		}
	}
	return false
}

func validateYAML(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode {
		return errors.New("YAML aliases are prohibited")
	}
	if node.Kind == yaml.MappingNode {
		seen := make(map[string]bool)
		for i := 0; i < len(node.Content); i += 2 {
			key := node.Content[i]
			if key.Kind != yaml.ScalarNode || key.ShortTag() != "!!str" || key.Value == "<<" || seen[key.Value] {
				return errors.New("YAML mappings require unique string keys and prohibit merge keys")
			}
			seen[key.Value] = true
		}
	}
	for _, child := range node.Content {
		if err := validateYAML(child); err != nil {
			return err
		}
	}
	return nil
}

func validField(node *yaml.Node, want string) bool {
	switch want {
	case "tools":
		if node.Kind == yaml.ScalarNode && node.ShortTag() == "!!str" {
			return true
		}
		fallthrough
	case "list":
		return node.Kind == yaml.SequenceNode && !slices.ContainsFunc(node.Content, func(item *yaml.Node) bool {
			return item.Kind != yaml.ScalarNode || item.ShortTag() != "!!str" || strings.TrimSpace(item.Value) == ""
		})
	case "strings":
		if node.Kind != yaml.MappingNode {
			return false
		}
		for i := 1; i < len(node.Content); i += 2 {
			if !validField(node.Content[i], "!!str") {
				return false
			}
		}
		return true
	case "!!int":
		var n int
		return node.Kind == yaml.ScalarNode && node.ShortTag() == "!!int" && node.Decode(&n) == nil && n > 0
	default:
		return node.Kind == yaml.ScalarNode && node.ShortTag() == want
	}
}

func values(node *yaml.Node) []string {
	var parts []string
	if node.Kind == yaml.ScalarNode {
		parts = strings.Split(node.Value, ",")
	} else {
		for _, item := range node.Content {
			parts = append(parts, item.Value)
		}
	}
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return slices.DeleteFunc(parts, func(s string) bool { return s == "" })
}

func invalidReferences(body, root string, view *repoview.View) []string {
	refs, invalid := skillLinks(body)
	for _, rel := range refs {
		if !view.Files[path.Join(root, rel)].Regular() {
			invalid = append(invalid, rel)
		}
	}
	slices.Sort(invalid)
	return slices.Compact(invalid)
}

func skillLinks(body string) (refs, invalid []string) {
	for _, pattern := range []*regexp.Regexp{inlineLink, referenceLink} {
		for _, match := range pattern.FindAllStringSubmatch(body, -1) {
			dest := strings.Trim(match[1], "<>")
			rel, _, _ := strings.Cut(dest, "#")
			rel, _, _ = strings.Cut(rel, "?")
			decoded, err := url.PathUnescape(rel)
			candidate := strings.TrimPrefix(decoded, "./")
			if !strings.HasPrefix(candidate, "references/") && !strings.HasPrefix(rel, "references/") &&
				!strings.HasPrefix(rel, "./references/") && !strings.HasPrefix(candidate, "../references/") {
				continue
			}
			if err != nil || !strings.HasPrefix(candidate, "references/") || !repopath.Valid(candidate) {
				invalid = append(invalid, dest)
			} else {
				refs = append(refs, candidate)
			}
		}
	}
	slices.Sort(refs)
	return slices.Compact(refs), invalid
}
