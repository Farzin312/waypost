package syncer

import (
	"errors"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/config"
	"gopkg.in/yaml.v3"
)

// StarterPolicy distinguishes temporarily absent scripts in inherited presets
// from an owner's explicit opt-outs. The comments keep schema v1 compatible.
func StarterPolicy(cfg *config.Config) ([]byte, error) {
	var root yaml.Node
	if err := root.Encode(cfg); err != nil {
		return nil, err
	}
	markDormant(&root)
	raw, err := yaml.Marshal(&root)
	if err != nil {
		return nil, err
	}
	return append([]byte(agentgov.StarterHeader), raw...), nil
}

func markDormant(root *yaml.Node) {
	if disabled := findField(root, "disable_checks"); disabled != nil {
		for _, item := range disabled.Content {
			if item.Value == "ts-test" || item.Value == "ts-typecheck" {
				item.LineComment = agentgov.WaitForScript
			}
		}
	}
}

func (d configDocument) addStarterChecks(update agentgov.StarterUpdate) error {
	seq, ok := d.sequence("checks")
	if !ok {
		return errors.New("prepare needs an editable checks list. Review .waypost.yaml")
	}
	if update.Legacy {
		markDormant(d.root)
		d.root.Content[0].HeadComment = strings.TrimSuffix(agentgov.StarterHeader, "\n")
	}
	disabled, ok := d.editable("disable_checks", yaml.SequenceNode)
	if !ok {
		return errors.New("prepare needs an editable disable_checks list. Review .waypost.yaml")
	}
	for _, c := range update.Checks {
		if disabled != nil {
			i := slices.IndexFunc(disabled.Content, func(n *yaml.Node) bool { return n.Value == c.ID })
			if i >= 0 {
				entry := disabled.Content[i]
				if entry.Anchor != "" || entry.Kind != yaml.ScalarNode || entry.LineComment != agentgov.WaitForScript || (c.ID != "ts-typecheck" && c.ID != "ts-test") {
					return errors.New("prepare cannot override an explicit opt-out")
				}
				disabled.Content = slices.Delete(disabled.Content, i, i+1)
			}
		}
		var n yaml.Node
		if err := n.Encode(c); err != nil {
			return err
		}
		seq.Content = append(seq.Content, &n)
	}
	return nil
}
