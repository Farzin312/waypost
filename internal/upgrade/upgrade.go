package upgrade

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repowrite"
	"gopkg.in/yaml.v3"
)

// Options controls a preset/lockfile upgrade run.
type Options struct {
	Target            string                                 // Optional new `extends` reference
	CandidateConfig   []byte                                 // Optional edited YAML to publish with its lock.
	ExpectedConfigSHA string                                 // Reject edits based on a stale config snapshot.
	Apply             bool                                   // False = dry-run (default)
	Offline           bool                                   // Restrict remote preset resolution to verified local cache
	ReadFile          func(repo, rel string) ([]byte, error) // Optional reader for the configuration and lock.
}

// Plan reports the exact reviewable delta of upgrading inheritance/lockfile state.
type Plan struct {
	Applied              bool     `json:"applied"`
	Changed              bool     `json:"changed"`
	PreviousExtends      string   `json:"previous_extends,omitempty"`
	TargetExtends        string   `json:"target_extends,omitempty"`
	PreviousPolicyDigest string   `json:"previous_policy_digest"`
	NewPolicyDigest      string   `json:"new_policy_digest"`
	PreviousLockDigest   string   `json:"previous_lock_digest,omitempty"`
	NewLockDigest        string   `json:"new_lock_digest,omitempty"`
	AddedRules           []string `json:"added_rules,omitempty"`
	RemovedRules         []string `json:"removed_rules,omitempty"`
	ChangedRules         []string `json:"changed_rules,omitempty"`
	AddedChecks          []string `json:"added_checks,omitempty"`
	RemovedChecks        []string `json:"removed_checks,omitempty"`
	ChangedChecks        []string `json:"changed_checks,omitempty"`
	PermissionChanges    []string `json:"permission_changes,omitempty"`
	Warnings             []string `json:"warnings,omitempty"`
}

// Run computes a reviewable upgrade plan and, when opts.Apply is true, updates
// .waypost.yaml and .waypost.lock through the recoverable policy writer.
func Run(repoDir string, opts Options) (*Plan, error) {
	var tx *repowrite.Transaction
	if opts.Apply {
		writer, close, err := repowrite.Acquire(repoDir)
		if err != nil {
			return nil, err
		}
		defer close()
		tx = writer
	}
	readFile := opts.ReadFile
	if readFile == nil {
		readFile = func(repo, rel string) ([]byte, error) { return repopath.Read(repo, rel, repopath.MaxPolicyBytes) }
	}
	cfgPath := filepath.Join(repoDir, config.ConfigFileName)
	rawBefore, err := readFile(repoDir, config.ConfigFileName)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", cfgPath, err)
	}
	if len(rawBefore) == 0 {
		return nil, fmt.Errorf("%s is empty", cfgPath)
	}

	if opts.ExpectedConfigSHA != "" && fmt.Sprintf("%x", sha256.Sum256(rawBefore)) != opts.ExpectedConfigSHA {
		return nil, fmt.Errorf("%s changed during sync; rerun waypost sync", config.ConfigFileName)
	}
	if opts.Target != "" && opts.CandidateConfig != nil {
		return nil, fmt.Errorf("target extends and candidate config are mutually exclusive")
	}

	prevLockRaw, err := readFile(repoDir, lockfile.LockFileName)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("read %s: %w", lockfile.LockFileName, err)
	}
	if os.IsNotExist(err) {
		prevLockRaw = nil
	} else if prevLockRaw == nil {
		prevLockRaw = []byte{}
	}
	prevLock, prevLockDigest, _ := lockfile.ParseBytes(prevLockRaw)
	pinnedPrev := lockfile.PinnedRemoteSHAs(prevLock)

	// Prefer loading the previously locked remote snapshot from local cache for accurate
	// before/after diffs; if the old remote blob is absent locally, warn clearly and preserve
	// the previous locked policy digest so remote mutations are never hidden.
	var beforeRes *config.ResolvedConfig
	var upgradeWarnings []string
	if len(pinnedPrev) > 0 {
		beforeRes, err = config.Load(repoDir, config.LoadOptions{
			Mode:                "local",
			PinnedBuiltins:      lockfile.PinnedBuiltins(prevLock),
			OverrideRootRaw:     rawBefore,
			PinnedRemoteSHAs:    pinnedPrev,
			RequirePinnedRemote: true,
			Offline:             true,
		})
		if beforeRes == nil {
			upgradeWarnings = append(upgradeWarnings,
				"previous locked remote preset snapshot not found in local cache; rule/check delta against previous remote content may be incomplete (policy/lock digest delta reflects exact change)")
		}
	}
	if beforeRes == nil {
		beforeRes, err = config.Load(repoDir, config.LoadOptions{
			Mode:            "local",
			PinnedBuiltins:  lockfile.PinnedBuiltins(prevLock),
			OverrideRootRaw: rawBefore,
			Offline:         opts.Offline,
			ReadOnly:        !opts.Apply,
		})
		if err != nil {
			return nil, fmt.Errorf("load current config: %w", err)
		}
	}

	rawAfter := rawBefore
	if opts.CandidateConfig != nil {
		rawAfter = opts.CandidateConfig
	}
	targetExt := strings.TrimSpace(opts.Target)
	if targetExt != "" && targetExt != beforeRes.Effective.Extends {
		rawAfter, err = replaceExtendsField(rawBefore, targetExt)
		if err != nil {
			return nil, fmt.Errorf("update extends field: %w", err)
		}
	}

	afterLoadOpts := config.LoadOptions{
		Mode:            "local",
		OverrideRootRaw: rawAfter,
		OverrideLabel:   cfgPath + " (candidate)",
		Offline:         opts.Offline,
		ReadOnly:        !opts.Apply,
	}
	if strings.TrimSpace(opts.Target) == "" {
		afterLoadOpts.PinnedBuiltins = lockfile.PinnedBuiltins(prevLock)
	}
	if opts.Offline || opts.CandidateConfig != nil {
		afterLoadOpts.PinnedRemoteSHAs = pinnedPrev
		afterLoadOpts.RequirePinnedRemote = opts.Offline
	}
	afterRes, err := config.Load(repoDir, afterLoadOpts)
	if err != nil {
		return nil, fmt.Errorf("resolve target config: %w", err)
	}

	newLock := lockfile.Generate(afterRes)
	newLockBytes, err := lockfile.Marshal(newLock)
	if err != nil {
		return nil, err
	}
	newLockSum := sha256.Sum256(newLockBytes)
	newLockDigestPreview := hex.EncodeToString(newLockSum[:])

	prevPolicyDigest := beforeRes.PolicyDigest
	if prevLock != nil && prevLock.PolicyDigest != "" {
		prevPolicyDigest = prevLock.PolicyDigest
	}
	plan := &Plan{
		Applied:              false,
		PreviousExtends:      beforeRes.Effective.Extends,
		TargetExtends:        afterRes.Effective.Extends,
		PreviousPolicyDigest: prevPolicyDigest,
		NewPolicyDigest:      afterRes.PolicyDigest,
		PreviousLockDigest:   prevLockDigest,
		NewLockDigest:        newLockDigestPreview,
		Warnings:             upgradeWarnings,
	}

	// Compare complete rules.
	beforeRules := make(map[string]config.Rule)
	for _, r := range beforeRes.Effective.Rules {
		beforeRules[r.ID] = r
	}
	afterRules := make(map[string]config.Rule)
	for _, r := range afterRes.Effective.Rules {
		afterRules[r.ID] = r
	}
	for id, ar := range afterRules {
		br, ok := beforeRules[id]
		if !ok {
			plan.AddedRules = append(plan.AddedRules, fmt.Sprintf("%s (%s)", id, ar.Kind))
		} else if !reflect.DeepEqual(br, ar) {
			plan.ChangedRules = append(plan.ChangedRules, describeRuleChange(br, ar))
		}
	}
	for id, br := range beforeRules {
		if _, ok := afterRules[id]; !ok {
			plan.RemovedRules = append(plan.RemovedRules, fmt.Sprintf("%s (%s)", id, br.Kind))
		}
	}

	// Compare complete checks, including the report path and execution lane.
	beforeChecks := make(map[string]config.Check)
	for _, c := range beforeRes.Effective.Checks {
		beforeChecks[c.ID] = c
	}
	afterChecks := make(map[string]config.Check)
	for _, c := range afterRes.Effective.Checks {
		afterChecks[c.ID] = c
	}
	for id, ac := range afterChecks {
		bc, ok := beforeChecks[id]
		if !ok {
			plan.AddedChecks = append(plan.AddedChecks, fmt.Sprintf("%s (%s)", id, ac.Command))
		} else if !checksEqual(bc, ac) {
			plan.ChangedChecks = append(plan.ChangedChecks,
				fmt.Sprintf("%s: cmd=%q->%q local_command=%q->%q serial=%v->%v req=%v->%v timeout=%ds->%ds bin=%q->%q workdir=%q->%q report=%q->%q paths=%q->%q components=%q->%q description=%q->%q",
					id, bc.Command, ac.Command, bc.LocalCommand, ac.LocalCommand, config.BoolVal(bc.Serial, true), config.BoolVal(ac.Serial, true), bc.IsRequired(), ac.IsRequired(),
					bc.TimeoutSeconds, ac.TimeoutSeconds, bc.RequiresBin, ac.RequiresBin, bc.Workdir, ac.Workdir,
					bc.Report, ac.Report, bc.Paths, ac.Paths, bc.Components, ac.Components, bc.Description, ac.Description))
		}
	}
	for id := range beforeChecks {
		if _, ok := afterChecks[id]; !ok {
			plan.RemovedChecks = append(plan.RemovedChecks, id)
		}
	}

	plan.PermissionChanges = permissionChanges(prevLock, &newLock, beforeRes.Effective.Agents, afterRes.Effective.Agents)

	sort.Strings(plan.AddedRules)
	sort.Strings(plan.RemovedRules)
	sort.Strings(plan.ChangedRules)
	sort.Strings(plan.AddedChecks)
	sort.Strings(plan.RemovedChecks)
	sort.Strings(plan.ChangedChecks)

	// Canonical lock comparison ensures version-only or formatting mismatches are always repaired.
	lockChanged := prevLock == nil || !bytes.Equal(prevLockRaw, newLockBytes)
	cfgChanged := !bytes.Equal(rawBefore, rawAfter)
	plan.Changed = cfgChanged || lockChanged

	if tx != nil && plan.Changed {
		var mutations []repowrite.Mutation
		if cfgChanged {
			mutations = append(mutations, repowrite.Mutation{Path: config.ConfigFileName, Old: rawBefore, New: rawAfter})
		} else if live, err := repowrite.Read(repoDir, config.ConfigFileName); err != nil || !repowrite.Same(live, rawBefore) {
			return nil, fmt.Errorf("%s changed during upgrade", config.ConfigFileName)
		}
		if lockChanged {
			mutations = append(mutations, repowrite.Mutation{Path: lockfile.LockFileName, Old: prevLockRaw, New: newLockBytes})
		}
		if err := tx.Commit(mutations...); err != nil {
			return nil, err
		}
		plan.Applied = true
	}
	return plan, nil
}

func describeRuleChange(before, after config.Rule) string {
	var changes []string
	for _, field := range []struct{ name, before, after string }{
		{"kind", before.Kind, after.Kind},
		{"summary", before.Summary, after.Summary},
		{"review_after", before.ReviewAfter, after.ReviewAfter},
		{"reason", before.Reason, after.Reason},
	} {
		if field.before != field.after {
			changes = append(changes, fmt.Sprintf("%s=%q -> %q", field.name, field.before, field.after))
		}
	}
	if !reflect.DeepEqual(before.VerifiedBy, after.VerifiedBy) {
		changes = append(changes, fmt.Sprintf("verified_by=%+v -> %+v", before.VerifiedBy, after.VerifiedBy))
	}
	return before.ID + ": " + strings.Join(changes, ", ")
}

func permissionChanges(prevLock, newLock *lockfile.Lockfile, beforeAgents, afterAgents []config.RepoAgent) []string {
	var changes []string
	prevSkills := make(map[string]lockfile.LockedSkill)
	prevProvs := make(map[string]lockfile.LockedProvider)
	if prevLock != nil {
		for _, s := range prevLock.Skills {
			if s.Authorized {
				prevSkills[s.ID] = s
			}
		}
		for _, p := range prevLock.Providers {
			if p.Authorized {
				prevProvs[p.ID] = p
			}
		}
	}
	for _, s := range newLock.Skills {
		if !s.Authorized {
			continue
		}
		prev, ok := prevSkills[s.ID]
		switch {
		case !ok:
			changes = append(changes, fmt.Sprintf("skill %q execution authorized (%s@%s)", s.ID, s.Source, s.Version))
		case prev.Source != s.Source || prev.Version != s.Version:
			changes = append(changes, fmt.Sprintf("skill %q authorized execution changed (%s@%s -> %s@%s)", s.ID, prev.Source, prev.Version, s.Source, s.Version))
		}
		delete(prevSkills, s.ID)
	}
	for _, s := range prevSkills {
		changes = append(changes, fmt.Sprintf("skill %q execution authorization removed (%s@%s)", s.ID, s.Source, s.Version))
	}
	for _, p := range newLock.Providers {
		if !p.Authorized {
			continue
		}
		prev, ok := prevProvs[p.ID]
		switch {
		case !ok:
			changes = append(changes, fmt.Sprintf("provider %q command authorized (%s: %s)", p.ID, p.Tool, p.Command))
		case prev.Tool != p.Tool || prev.Command != p.Command:
			changes = append(changes, fmt.Sprintf("provider %q authorized command changed (%s: %s -> %s: %s)", p.ID, prev.Tool, prev.Command, p.Tool, p.Command))
		}
		delete(prevProvs, p.ID)
	}
	for _, p := range prevProvs {
		changes = append(changes, fmt.Sprintf("provider %q command authorization removed (%s: %s)", p.ID, p.Tool, p.Command))
	}
	prevAgents := make(map[string]bool, len(beforeAgents))
	for _, a := range beforeAgents {
		prevAgents[a.ID] = a.ReadOnly
	}
	for _, a := range afterAgents {
		readOnly, ok := prevAgents[a.ID]
		switch {
		case !ok:
			changes = append(changes, fmt.Sprintf("agent %q added (read_only=%t)", a.ID, a.ReadOnly))
		case readOnly != a.ReadOnly:
			changes = append(changes, fmt.Sprintf("agent %q read_only=%t -> %t", a.ID, readOnly, a.ReadOnly))
		}
		delete(prevAgents, a.ID)
	}
	for id, readOnly := range prevAgents {
		changes = append(changes, fmt.Sprintf("agent %q removed (read_only=%t)", id, readOnly))
	}
	sort.Strings(changes)
	return changes
}

func checksEqual(a, b config.Check) bool {
	if a.IsRequired() != b.IsRequired() || config.BoolVal(a.Serial, true) != config.BoolVal(b.Serial, true) {
		return false
	}
	a.Required, b.Required, a.Serial, b.Serial = nil, nil, nil, nil
	return reflect.DeepEqual(a, b)
}

// replaceExtendsField updates or inserts `extends` in a YAML document, safely replacing
// scalar or alias nodes with a clean scalar string node.
func replaceExtendsField(raw []byte, newExtends string) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("config root must be a YAML mapping")
	}
	m := doc.Content[0]
	found := false
	for i := 0; i < len(m.Content)-1; i += 2 {
		if m.Content[i].Value == "extends" {
			value := m.Content[i+1]
			if value.Anchor != "" {
				preserveAliases(&doc, value)
			}
			replaceScalar(value, newExtends, value.Style)
			found = true
			break
		}
	}
	if !found {
		k := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "extends"}
		v := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: newExtends}
		m.Content = append(m.Content, k, v)
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Existing aliases must keep their previous values when extends owns an anchor.
func preserveAliases(node, target *yaml.Node) {
	if node.Kind == yaml.AliasNode && node.Alias == target {
		replaceScalar(node, target.Value, target.Style)
		return
	}
	for _, child := range node.Content {
		preserveAliases(child, target)
	}
}

func replaceScalar(node *yaml.Node, value string, style yaml.Style) {
	node.Kind, node.Tag, node.Value, node.Style = yaml.ScalarNode, "!!str", value, style
	node.Anchor, node.Alias, node.Content = "", nil, nil
}
