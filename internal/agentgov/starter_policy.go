package agentgov

import (
	"bytes"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repoview"
	"gopkg.in/yaml.v3"
)

const (
	contractHeader = "# Waypost v1 repository contract. See https://github.com/Farzin312/waypost\n"
	StarterHeader  = "# Waypost v1 project policy. See https://github.com/Farzin312/waypost\n# waypost:starter-checks Prepare adds missing standard checks. Remove this line to manage them yourself.\n"
	WaitForScript  = "# waypost:until-script"
)

type StarterUpdate struct {
	Checks  []config.Check
	Legacy  bool
	Message string
}

// PlanStarterChecks uses only the selected snapshot. The same decision informs
// preparation, context, doctor, sync and verification. Only prepare can apply it.
func PlanStarterChecks(view *repoview.View, cfg *config.Config, cm *compmap.Map) StarterUpdate {
	if cfg == nil || cm == nil || (!strings.HasPrefix(cfg.Extends, "builtin:") && len(cfg.DisableChecks) == 0) {
		return StarterUpdate{}
	}
	raw, err := view.Read(config.ConfigFileName, repopath.MaxPolicyBytes)
	if err != nil {
		return StarterUpdate{}
	}
	if len(cfg.DisableChecks) > 0 {
		// V1 permits a project to keep a definition while muting it. Preserve
		// historical locks and make this visible instead of running the check.
		root, err := config.ParseBytes(raw, config.ConfigFileName)
		if err != nil {
			return StarterUpdate{}
		}
		for _, check := range root.Checks {
			if slices.Contains(root.DisableChecks, check.ID) {
				return StarterUpdate{Message: fmt.Sprintf("Check %q is declared and listed in disable_checks in .waypost.yaml. It will not run. Review which entry to keep.", check.ID)}
			}
		}
	}
	if !strings.HasPrefix(cfg.Extends, "builtin:") {
		return StarterUpdate{}
	}
	legacy := legacyEmptyStarter(raw)
	if !legacy && !bytes.HasPrefix(raw, []byte(StarterHeader)) {
		return StarterUpdate{}
	}
	missing, err := missingStarterChecks(view, cfg, cm)
	if err != nil {
		return StarterUpdate{Message: err.Error()}
	}
	if len(missing) == 0 {
		if len(cfg.Checks) == 0 && !slices.ContainsFunc(cfg.DisableChecks, func(id string) bool { return id != UIStaticCheckID }) && sourceWithoutRunner(view) {
			return StarterUpdate{Message: "No project checks cover this code. Add a test script and rerun waypost prepare --apply, or declare the command in .waypost.yaml and review waypost sync."}
		}
		return StarterUpdate{}
	}
	if !legacy && len(cfg.DisableChecks) > 0 {
		dormant := dormantScripts(raw)
		missing = slices.DeleteFunc(missing, func(c config.Check) bool { return slices.Contains(cfg.DisableChecks, c.ID) && !dormant[c.ID] })
	}
	if len(missing) == 0 {
		return StarterUpdate{}
	}
	return StarterUpdate{Checks: missing, Legacy: legacy, Message: missingChecksMessage(missing)}
}

// Bare metadata, briefs and compositions have no implied test command.
// Look for code in a supported package before advising on missing checks.
func sourceWithoutRunner(view *repoview.View) bool {
	composition := CompositionScope(view)
	for rel, file := range view.Files {
		var manifest string
		switch path.Ext(rel) {
		case ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".mts", ".cts":
			manifest = "package.json"
		case ".py":
			manifest = "pyproject.toml"
		default:
			continue
		}
		dir := path.Dir(rel)
		if !file.Regular() || !compmap.StaticComponentInput(path.Join(dir, manifest)) {
			continue
		}
		for ; ; dir = path.Dir(dir) {
			if view.Files[path.Join(dir, manifest)].Regular() {
				if manifest == "pyproject.toml" || !composition(rel) {
					return true
				}
				break
			}
			if dir == "." {
				break
			}
		}
	}
	return false
}

// A single marked scalar is generator-owned. Manual entries, aliases, anchored
// lists and duplicates are never permission to undo an opt-out.
func dormantScripts(raw []byte) map[string]bool {
	var doc yaml.Node
	if yaml.Unmarshal(raw, &doc) != nil || len(doc.Content) != 1 {
		return nil
	}
	root := doc.Content[0]
	for i := 0; i+1 < len(root.Content); i += 2 {
		seq := root.Content[i+1]
		if root.Content[i].Value != "disable_checks" || seq.Kind != yaml.SequenceNode || seq.Anchor != "" {
			continue
		}
		found := make(map[string]bool)
		for _, n := range seq.Content {
			if n.Kind != yaml.ScalarNode {
				return nil
			}
			_, duplicate := found[n.Value]
			found[n.Value] = !duplicate && n.Anchor == "" && n.LineComment == WaitForScript && (n.Value == "ts-typecheck" || n.Value == "ts-test")
		}
		return found
	}
	return nil
}

// Before 0.6.2 an empty starter didn't distinguish dormant preset checks.
// Migrate only a byte-identical default scaffold. A single custom edit
// (including a comment) leaves legacy policy entirely user-managed.
func legacyEmptyStarter(raw []byte) bool {
	if !bytes.HasPrefix(raw, []byte(contractHeader+"schema_version:")) {
		return false
	}
	cfg, err := config.ParseBytes(raw, config.ConfigFileName)
	if err != nil {
		return false
	}
	want := config.Config{
		SchemaVersion: "1", Name: cfg.Name, Extends: "builtin:base@1.3.0",
		Policy:       config.PolicyConfig{TrustPaths: []string{".agents", ".agents/**", ".claude", ".claude/**"}},
		AgentsPolicy: &config.AgentsPolicyConfig{Mode: "enforce"},
		GuardPolicy:  &config.GuardPolicyConfig{Mode: "enforce"},
	}
	if cfg.Extends == "builtin:app-ui@1.3.0" {
		want.Extends = cfg.Extends
		want.Policy.TrustPaths = append(want.Policy.TrustPaths, UIContractPath, "**/"+UIContractPath, UIBaselinePath, "**/"+UIBaselinePath)
		want.Checks = []config.Check{RootUIStaticCheck()}
		want.DisableChecks = []string{"ts-typecheck", "ts-test"}
	}
	body, err := yaml.Marshal(&want)
	return err == nil && bytes.Equal(raw, append([]byte(contractHeader), body...))
}
