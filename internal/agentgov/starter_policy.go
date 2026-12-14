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
	managed := bytes.HasPrefix(raw, []byte(StarterHeader))
	if !managed && len(cfg.DisableChecks) == 0 && !bytes.HasPrefix(raw, []byte(contractHeader+"schema_version:")) {
		return StarterUpdate{}
	}
	root, err := config.ParseBytes(raw, config.ConfigFileName)
	if err != nil {
		return StarterUpdate{}
	}
	// V1 permits a project to keep a muted definition. Preserve historical
	// locks and make this visible instead of running the check.
	for _, check := range root.Checks {
		if slices.Contains(root.DisableChecks, check.ID) {
			return StarterUpdate{Message: fmt.Sprintf("Check %q is declared and listed in disable_checks in .waypost.yaml. It will not run. Review which entry to keep.", check.ID)}
		}
	}
	if !strings.HasPrefix(root.Extends, "builtin:") {
		return StarterUpdate{}
	}
	legacy := !managed && legacyEmptyStarter(raw, root)
	if !legacy && !managed {
		return StarterUpdate{}
	}
	missing, err := missingStarterChecks(view, root, cm)
	if err != nil {
		return StarterUpdate{Message: err.Error()}
	}
	var dormant map[string]bool
	if !legacy && len(cfg.DisableChecks) > 0 {
		dormant = dormantScripts(raw)
	}
	optedOut := func(id string) bool {
		return !legacy && id != UIStaticCheckID && !dormant[id]
	}
	if len(missing) == 0 && !slices.ContainsFunc(cfg.Checks, func(c config.Check) bool { return !IsUICheck(c) }) &&
		!slices.ContainsFunc(cfg.DisableChecks, optedOut) && sourceWithoutRunner(view) {
		return StarterUpdate{Message: "No project checks for application code. Add tests and rerun waypost prepare --apply, or declare the command in .waypost.yaml and review waypost sync."}
	}
	// A removed definition leaves an ID but no directory. Never transfer an
	// explicit opt-out to another workspace by guessing from path order.
	disabled := map[string]string{}
	for _, id := range cfg.DisableChecks {
		if runner := starterRunner(id); runner != "" && optedOut(id) {
			disabled[runner] = id
		}
	}
	var warning string
	missing = slices.DeleteFunc(missing, func(c config.Check) bool {
		id, held := disabled[starterRunner(c.ID)]
		if held && warning == "" && (!optedOut(c.ID) || !slices.Contains(cfg.DisableChecks, c.ID)) {
			warning = fmt.Sprintf("Cannot assign %q in disable_checks to a workspace. Kept the opt-out. Review the checks for each workspace in .waypost.yaml.", id)
		}
		return held
	})
	if len(missing) > 0 {
		message := strings.TrimSpace(missingChecksMessage(missing) + " " + warning)
		return StarterUpdate{Checks: missing, Legacy: legacy, Message: message}
	}
	if warning == "" {
		warning = unittestDiscoveryWarning(view, cfg.Checks)
	}
	return StarterUpdate{Message: warning}
}

// unittest discovery can exit successfully after ignoring a nested directory
// without a package marker, even when tests in the parent directory ran.
func unittestDiscoveryWarning(view *repoview.View, checks []config.Check) string {
	roots := make(map[string]bool)
	for _, c := range checks {
		if c.Command == "python3 -m unittest discover -s tests" {
			roots[path.Join(c.Workdir, "tests")] = true
		}
	}
	if len(roots) == 0 {
		return ""
	}
	for _, rel := range view.Paths() {
		base := path.Base(rel)
		if !view.Files[rel].Regular() || !strings.HasPrefix(base, "test") || !strings.HasSuffix(base, ".py") {
			continue
		}
		var missing string
		for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
			if roots[dir] {
				if missing != "" {
					return fmt.Sprintf("unittest may skip %q. Add %q or configure the project's test runner in .waypost.yaml.", rel, missing)
				}
				break
			}
			if marker := path.Join(dir, "__init__.py"); !view.Files[marker].Regular() {
				missing = marker
			}
		}
	}
	return ""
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
		if manifest == "pyproject.toml" {
			return true
		}
		for ; ; dir = path.Dir(dir) {
			if view.Files[path.Join(dir, manifest)].Regular() {
				if !composition(rel) {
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
func legacyEmptyStarter(raw []byte, cfg *config.Config) bool {
	if !bytes.HasPrefix(raw, []byte(contractHeader+"schema_version:")) {
		return false
	}
	want := config.Config{
		SchemaVersion: "1", Name: cfg.Name, Extends: "builtin:base@1.3.0",
		Policy:       config.PolicyConfig{TrustPaths: []string{".agents", ".agents/**", ".claude", ".claude/**"}},
		AgentsPolicy: &config.AgentsPolicyConfig{Mode: "enforce"},
		GuardPolicy:  &config.GuardPolicyConfig{Mode: "enforce"},
	}
	lateUI := cfg.Extends == want.Extends && len(cfg.Checks) == 1
	if cfg.Extends == "builtin:app-ui@1.3.0" || lateUI {
		want.Extends = cfg.Extends
		want.Policy.TrustPaths = append(want.Policy.TrustPaths, UIContractPath, "**/"+UIContractPath, UIBaselinePath, "**/"+UIBaselinePath)
		want.Checks = []config.Check{RootUIStaticCheck()}
		if lateUI {
			// The old sync editor appended checks after the other fields
			// and encoded the result with two-space indentation.
			var node yaml.Node
			if node.Encode(&want) != nil {
				return false
			}
			for i := 0; i < len(node.Content); i += 2 {
				if key := node.Content[i]; key.Value == "checks" {
					value := node.Content[i+1]
					node.Content = append(slices.Delete(node.Content, i, i+2), key, value)
					break
				}
			}
			var buf bytes.Buffer
			buf.WriteString(contractHeader)
			enc := yaml.NewEncoder(&buf)
			enc.SetIndent(2)
			return enc.Encode(&node) == nil && enc.Close() == nil && bytes.Equal(raw, buf.Bytes())
		}
		want.DisableChecks = []string{"ts-typecheck", "ts-test"}
	}
	body, err := yaml.Marshal(&want)
	return err == nil && bytes.Equal(raw, append([]byte(contractHeader), body...))
}
