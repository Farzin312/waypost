package syncer

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/config"
	"gopkg.in/yaml.v3"
)

type configDocument struct {
	root *yaml.Node
	file *yaml.Node // holds comments above and below the mapping
}

func parseDocument(raw []byte) (configDocument, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return configDocument{}, err
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return configDocument{}, errors.New("config root must be a YAML mapping")
	}
	return configDocument{root: doc.Content[0], file: &doc}, nil
}

func (d configDocument) marshal() ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(d.file); err != nil {
		return nil, err
	}
	return buf.Bytes(), enc.Close()
}

func findField(m *yaml.Node, name string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(m.Content); i += 2 {
		if m.Content[i].Value == name {
			return m.Content[i+1]
		}
	}
	return nil
}

func addField(m *yaml.Node, key string, value *yaml.Node) {
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, value)
}

func setString(m *yaml.Node, key, value string) bool {
	n := findField(m, key)
	if n == nil {
		addField(m, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value})
		return true
	}
	if n.Anchor != "" {
		return false
	}
	n.Kind, n.Tag, n.Value, n.Alias = yaml.ScalarNode, "!!str", value, nil
	return true
}

// editable reports whether a collection of the given kind can be extended. It
// never changes the document. An empty YAML value counts as an empty collection,
// and adding a key must not shadow one supplied by a merge.
func (d configDocument) editable(key string, kind yaml.Kind) (*yaml.Node, bool) {
	n := findField(d.root, key)
	if n == nil {
		return nil, findField(d.root, "<<") == nil
	}
	return n, n.Anchor == "" && (n.Kind == kind || n.Kind == yaml.ScalarNode && n.Tag == "!!null")
}

func (d configDocument) collection(key string, kind yaml.Kind, tag string) (*yaml.Node, bool) {
	n, ok := d.editable(key, kind)
	if !ok {
		return nil, false
	}
	if n == nil {
		n = &yaml.Node{Kind: kind, Tag: tag}
		addField(d.root, key, n)
	} else if n.Kind != kind {
		n.Kind, n.Tag, n.Value, n.Style = kind, tag, "", 0
	}
	return n, true
}

func (d configDocument) sequence(key string) (*yaml.Node, bool) {
	return d.collection(key, yaml.SequenceNode, "!!seq")
}

func (d configDocument) removeComponent(id string) bool {
	seq := findField(d.root, "components")
	if seq == nil || seq.Kind != yaml.SequenceNode || seq.Anchor != "" {
		return false
	}
	for i, item := range seq.Content {
		if field := findField(item, "id"); field != nil && field.Value == id && item.Anchor == "" {
			seq.Content = append(seq.Content[:i], seq.Content[i+1:]...)
			return true
		}
	}
	return false
}

func (d configDocument) updatePin(id, version string) bool {
	seq := findField(d.root, "pins")
	if seq == nil || seq.Kind != yaml.SequenceNode || seq.Anchor != "" {
		return false
	}
	for _, item := range seq.Content {
		if field := findField(item, "id"); field != nil && field.Value == id && item.Anchor == "" {
			return setString(item, "version", version)
		}
	}
	return false
}

func appendComponent(seq *yaml.Node, c config.ComponentConfig) error {
	var n yaml.Node
	if err := n.Encode(c); err != nil {
		return err
	}
	seq.Content = append(seq.Content, &n)
	return nil
}

func (d configDocument) graduate() bool {
	b := findField(d.root, "boundaries")
	if b == nil {
		b = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		addField(d.root, "boundaries", b)
	}
	return b.Kind == yaml.MappingNode && b.Anchor == "" && setString(b, "mode", "enforce")
}

// RegisterSkill edits only the skill entry, retaining comments and unrelated
// settings. Resolve and lock the returned document before publishing it.
func RegisterSkill(raw []byte, skill config.SkillRef) ([]byte, error) {
	return registerDefinition(raw, "skill", skill.ID, skill)
}

// RegisterAgent does the same for an agent entry.
func RegisterAgent(raw []byte, agent config.RepoAgent) ([]byte, error) {
	return registerDefinition(raw, "agent", agent.ID, agent)
}

func registerDefinition(raw []byte, category, id string, entry any) ([]byte, error) {
	doc, err := parseDocument(raw)
	if err != nil {
		return nil, err
	}
	seq, ok := doc.sequence(category + "s")
	if !ok {
		return nil, fmt.Errorf("%ss must be an editable list", category)
	}
	var node yaml.Node
	if err := node.Encode(entry); err != nil {
		return nil, err
	}
	for i, item := range seq.Content {
		if field := findField(item, "id"); field != nil && field.Value == id {
			if item.Anchor != "" {
				return nil, fmt.Errorf("cannot replace an anchored %s", category)
			}
			seq.Content[i] = &node
			return doc.marshal()
		}
	}
	seq.Content = append(seq.Content, &node)
	return doc.marshal()
}

// UnregisterDefinition removes one skill or agent entry, retaining comments and
// unrelated settings. The bytes are unchanged when no entry has the id. Anchored
// or aliased entries are refused because other settings may share them.
func UnregisterDefinition(raw []byte, category, id string) ([]byte, bool, error) {
	if category != "skill" && category != "agent" {
		return nil, false, fmt.Errorf("unknown definition category %q", category)
	}
	doc, err := parseDocument(raw)
	if err != nil {
		return nil, false, err
	}
	field := category + "s"
	value := findField(doc.root, field)
	seq := unalias(value)
	if seq == nil || seq.Kind != yaml.SequenceNode {
		return raw, false, nil
	}
	matches := func(item *yaml.Node) bool {
		found := unalias(findField(unalias(item), "id"))
		return found != nil && found.Value == id
	}
	if !slices.ContainsFunc(seq.Content, matches) {
		return raw, false, nil
	}
	if seq != value || seq.Anchor != "" {
		return nil, false, fmt.Errorf("%s must be an editable list without an anchor", field)
	}
	var kept []*yaml.Node
	for _, item := range seq.Content {
		if !matches(item) {
			kept = append(kept, item)
			continue
		}
		if item.Kind == yaml.AliasNode || hasAnchor(item) {
			return nil, false, fmt.Errorf("cannot remove an anchored %s; edit %s by hand", category, config.ConfigFileName)
		}
		// A comment below the entry can introduce whatever follows it.
		if item.FootComment != "" {
			key := fieldKey(doc.root, field)
			key.FootComment = strings.TrimPrefix(key.FootComment+"\n\n"+item.FootComment, "\n\n")
		}
	}
	seq.Content = kept
	next, err := doc.marshal()
	return next, err == nil, err
}

func unalias(n *yaml.Node) *yaml.Node {
	if n != nil && n.Kind == yaml.AliasNode {
		return n.Alias
	}
	return n
}

func hasAnchor(n *yaml.Node) bool {
	return n.Anchor != "" || slices.ContainsFunc(n.Content, hasAnchor)
}

func fieldKey(m *yaml.Node, name string) *yaml.Node {
	for i := 0; i < len(m.Content); i += 2 {
		if m.Content[i].Value == name {
			return m.Content[i]
		}
	}
	return nil
}

// wireUI adds a check and the trust paths that protect its contract and baseline,
// even when UI arrives after initialization and the repository keeps its original
// preset. It validates every edit first, so a failure leaves the document as is.
func (d configDocument) wireUI(check config.Check, trusted []string) error {
	policy, policyOK := d.editable("policy", yaml.MappingNode)
	var paths *yaml.Node
	pathsOK := policyOK
	if policyOK && policy != nil {
		paths, pathsOK = (configDocument{root: policy}).editable("trust_paths", yaml.SequenceNode)
	}
	var missing []string
	for _, name := range []string{agentgov.UIContractPath, "**/" + agentgov.UIContractPath, agentgov.UIBaselinePath, "**/" + agentgov.UIBaselinePath} {
		if !slices.Contains(trusted, name) && (paths == nil || !slices.ContainsFunc(paths.Content, func(n *yaml.Node) bool { return n.Value == name })) {
			missing = append(missing, name)
		}
	}
	if _, ok := d.editable("checks", yaml.SequenceNode); !ok {
		return errors.New("wire the UI check in an editable checks list")
	}
	if len(missing) > 0 && !pathsOK {
		return errors.New("add the UI check and its trust paths in an editable policy.trust_paths list")
	}
	var node yaml.Node
	if err := node.Encode(check); err != nil {
		return err
	}
	if len(missing) > 0 {
		policy, _ = d.collection("policy", yaml.MappingNode, "!!map")
		paths, _ = (configDocument{root: policy}).sequence("trust_paths")
		for _, name := range missing {
			paths.Content = append(paths.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name})
		}
	}
	checks, _ := d.sequence("checks")
	checks.Content = append(checks.Content, &node)
	return nil
}

// CheckUIEdit validates the intended edit in memory before creating design files.
func CheckUIEdit(raw []byte, trusted []string) error {
	doc, err := parseDocument(raw)
	if err != nil {
		return err
	}
	return doc.wireUI(agentgov.RootUIStaticCheck(), trusted)
}
