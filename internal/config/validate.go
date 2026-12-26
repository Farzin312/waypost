package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/version"
)

var safeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func validateSingle(cfg *Config, label string) error {
	if err := cfg.GuardPolicy.validate(); err != nil {
		return fmt.Errorf("%s: %w", label, err)
	}
	if cfg.SchemaVersion != "" && cfg.SchemaVersion != version.SchemaVersion {
		return fmt.Errorf("%s: unsupported schema_version %q (supported: %q)", label, cfg.SchemaVersion, version.SchemaVersion)
	}
	for _, entry := range cfg.Rules {
		if !safeID.MatchString(entry.ID) {
			return fmt.Errorf("%s: invalid rule ID %q", label, entry.ID)
		}
	}
	if err := checkDuplicateIDs(label, "rule", len(cfg.Rules), func(i int) string { return cfg.Rules[i].ID }); err != nil {
		return err
	}
	for _, r := range cfg.Rules {
		if r.ReviewAfter != "" {
			if _, err := time.Parse(time.DateOnly, r.ReviewAfter); err != nil {
				return fmt.Errorf("%s: rule %q has invalid review_after: %w", label, r.ID, err)
			}
		}
		if r.Kind != "invariant" && r.Kind != "crutch" {
			return fmt.Errorf("%s: rule %q has invalid kind %q (must be \"invariant\" or \"crutch\")", label, r.ID, r.Kind)
		}
		if r.VerifiedBy != nil {
			proof := r.VerifiedBy
			if len(proof.Checks)+len(proof.Tests) == 0 {
				return fmt.Errorf("%s: rule %q requires at least one verified_by link", label, r.ID)
			}
			for _, links := range [][]string{proof.Checks, proof.Tests} {
				if err := checkDuplicateIDs(label, "proof link", len(links), func(i int) string {
					return strings.TrimPrefix(links[i], "./")
				}); err != nil {
					return err
				}
			}
			for _, glob := range proof.Tests {
				if err := repopath.ValidateGlob(glob); err != nil {
					return fmt.Errorf("rule %q: %w", r.ID, err)
				}
			}
		}
		if strings.TrimSpace(r.Summary) == "" {
			return fmt.Errorf("%s: rule %q requires a non-empty summary", label, r.ID)
		}
		if err := validateNotes(label, "rule", r.ID, note{"why_needed", r.WhyNeeded}, note{"drop_when", r.DropWhen}); err != nil {
			return err
		}
	}
	for _, entry := range cfg.Components {
		if !safeID.MatchString(entry.ID) {
			return fmt.Errorf("%s: invalid component ID %q", label, entry.ID)
		}
	}
	if err := checkDuplicateIDs(label, "component", len(cfg.Components), func(i int) string { return cfg.Components[i].ID }); err != nil {
		return err
	}
	for _, c := range cfg.Components {
		if strings.TrimSpace(c.Root) == "" {
			return fmt.Errorf("%s: component %q requires a non-empty root", label, c.ID)
		}
		if err := c.Lifecycle.validate(label, c.ID); err != nil {
			return err
		}
	}
	for _, entry := range cfg.Pins {
		if !safeID.MatchString(entry.ID) {
			return fmt.Errorf("%s: invalid pin ID %q", label, entry.ID)
		}
	}
	if err := checkDuplicateIDs(label, "pin", len(cfg.Pins), func(i int) string { return cfg.Pins[i].ID }); err != nil {
		return err
	}
	for _, p := range cfg.Pins {
		if p.Role != "" && p.Role != "producer" && p.Role != "consumer" {
			return fmt.Errorf("pin %q has invalid role %q", p.ID, p.Role)
		}
		if src := p.Source; src != nil {
			if !repopath.Valid(src.Manifest) ||
				(src.Kind != "npm-package-version" && src.Kind != "npm-dependency") ||
				(src.Kind == "npm-dependency" && strings.TrimSpace(src.Package) == "") ||
				(src.Kind == "npm-package-version" && src.Package != "") {
				return fmt.Errorf("pin %q has invalid source", p.ID)
			}
		}
		if strings.TrimSpace(p.Producer) == "" || strings.TrimSpace(p.Artifact) == "" || strings.TrimSpace(p.Consumer) == "" {
			return fmt.Errorf("%s: pin %q requires non-empty producer, artifact, and consumer", label, p.ID)
		}
	}
	for _, entry := range cfg.Checks {
		if !safeID.MatchString(entry.ID) {
			return fmt.Errorf("%s: invalid check ID %q", label, entry.ID)
		}
	}
	if err := checkDuplicateIDs(label, "check", len(cfg.Checks), func(i int) string { return cfg.Checks[i].ID }); err != nil {
		return err
	}
	for _, c := range cfg.Checks {
		if c.TimeoutSeconds < 0 || (c.Workdir != "" && c.Workdir != "." && !repopath.Valid(c.Workdir)) {
			return fmt.Errorf("check %q has invalid timeout or workdir", c.ID)
		}
		if strings.TrimSpace(c.Command) == "" {
			return fmt.Errorf("%s: check %q requires a non-empty command", label, c.ID)
		}
	}
	if err := checkDuplicateIDs(label, "skill", len(cfg.Skills), func(i int) string { return cfg.Skills[i].ID }); err != nil {
		return err
	}
	if err := validateAgentMetadata(cfg, label); err != nil {
		return err
	}
	for _, s := range cfg.Skills {
		if strings.TrimSpace(s.Source) == "" {
			return fmt.Errorf("%s: skill %q requires a non-empty source", label, s.ID)
		}
		if s.Kind != "" && s.Kind != "invariant" && s.Kind != "crutch" {
			return fmt.Errorf("%s: skill %q has invalid kind %q (must be \"invariant\" or \"crutch\")", label, s.ID, s.Kind)
		}
	}
	if err := checkDuplicateIDs(label, "provider", len(cfg.Providers), func(i int) string { return cfg.Providers[i].ID }); err != nil {
		return err
	}
	for _, p := range cfg.Providers {
		if strings.TrimSpace(p.Tool) == "" || strings.TrimSpace(p.Command) == "" {
			return fmt.Errorf("%s: provider %q requires non-empty tool and command", label, p.ID)
		}
	}
	if bounds := cfg.Boundaries; bounds != nil {
		if bounds.Mode != "" && bounds.Mode != "enforce" && bounds.Mode != "ratchet" && bounds.Mode != "warn" {
			return fmt.Errorf("%s: boundaries.mode %q must be enforce, ratchet, or warn", label, bounds.Mode)
		}
		if err := checkDuplicateIDs(label, "boundary rule", len(bounds.Rules), func(i int) string { return bounds.Rules[i].ID }); err != nil {
			return err
		}
		for _, rule := range bounds.Rules {
			from := strings.TrimSpace(rule.From) != ""
			target := strings.TrimSpace(rule.Target) != ""
			dependencies := rule.AllowDependsOn != nil || rule.DenyDependsOn != nil
			entrypoints := rule.PublicEntrypoints != nil
			switch {
			case dependencies && !from:
				return fmt.Errorf("%s: boundary rule %q with allow_depends_on or deny_depends_on requires from", label, rule.ID)
			case entrypoints && !target:
				return fmt.Errorf("%s: boundary rule %q with public_entrypoints requires target", label, rule.ID)
			case rule.DenyDependsOn != nil && len(rule.DenyDependsOn) == 0:
				return fmt.Errorf("%s: boundary rule %q requires a non-empty deny_depends_on list", label, rule.ID)
			case entrypoints && len(rule.PublicEntrypoints) == 0:
				return fmt.Errorf("%s: boundary rule %q requires a non-empty public_entrypoints list", label, rule.ID)
			case !dependencies && !entrypoints:
				return fmt.Errorf("%s: boundary rule %q requires a dependency or public entrypoint constraint", label, rule.ID)
			}
		}
	}
	if err := validateRetirements(cfg, label); err != nil {
		return err
	}
	return validateGlobs(cfg)
}

func validateGlobs(cfg *Config) error {
	groups := [][]string{cfg.Policy.TrustPaths}
	for _, c := range cfg.Components {
		if c.Root != "." && !repopath.Valid(c.Root) {
			return fmt.Errorf("component %q has invalid root %q", c.ID, c.Root)
		}
		groups = append(groups, c.Paths, c.Entrypoints, c.TrustPaths)
	}
	for _, c := range cfg.Checks {
		groups = append(groups, c.Paths)
	}
	for _, p := range cfg.Pins {
		groups = append(groups, p.Paths)
	}
	if b := cfg.Boundaries; b != nil {
		groups = append(groups, b.IgnorePaths)
		for _, r := range b.Rules {
			groups = append(groups, r.PublicEntrypoints, r.DenyDependsOn)
			if r.AllowDependsOn != nil {
				groups = append(groups, *r.AllowDependsOn)
			}
			for _, pattern := range []string{r.From, r.Target} {
				if pattern != "" {
					groups = append(groups, []string{pattern})
				}
			}
		}
	}
	for _, group := range groups {
		for _, pattern := range group {
			if err := repopath.ValidateGlob(pattern); err != nil {
				return err
			}
		}
	}
	return nil
}

func validBaselinePath(rel string) bool {
	if !fs.ValidPath(rel) || strings.ContainsAny(rel, "\\:\x00") {
		return false
	}
	first, _, _ := strings.Cut(strings.ToLower(rel), "/")
	switch first {
	case ".", ".git", ConfigFileName, LocalConfigFileName, ".waypost.lock":
		return false
	default:
		return true
	}
}

// ValidateBaselinePath accepts a missing file but rejects an existing path that
// resolves outside the repository, including a symlink in a parent directory.
func ValidateBaselinePath(repo, rel string) error {
	if !validBaselinePath(rel) || !filepath.IsLocal(rel) {
		return fmt.Errorf("boundaries.baseline %q must be a repository-relative file path", rel)
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return err
	}
	defer root.Close()
	for prefix := filepath.FromSlash(rel); prefix != "."; prefix = filepath.Dir(prefix) {
		_, err := root.Stat(prefix)
		if errors.Is(err, os.ErrNotExist) {
			// Lstat distinguishes a broken link from a missing path.
			if _, linkErr := root.Lstat(prefix); errors.Is(linkErr, os.ErrNotExist) {
				continue
			}
		}
		if err != nil {
			return fmt.Errorf("boundaries.baseline %q: %w", rel, err)
		}
		break
	}
	return nil
}

func validateEffective(cfg *Config) error {
	if err := cfg.GuardPolicy.validate(); err != nil {
		return err
	}
	for _, c := range cfg.Components {
		for _, dep := range c.DependsOn {
			if dep == c.ID {
				return fmt.Errorf("component %q cannot depend on itself", c.ID)
			}
		}
	}
	checkIDs := make(map[string]bool, len(cfg.Checks))
	for _, c := range cfg.Checks {
		if c.ID == GuardCheckID && cfg.GuardPolicy != nil {
			return fmt.Errorf("check ID %q is reserved by guard_policy", c.ID)
		}
		if c.ID == StalenessCheckID {
			return fmt.Errorf("check ID %q is reserved by the built-in staleness check", c.ID)
		}
		checkIDs[c.ID] = true
	}
	for _, rule := range cfg.Rules {
		if rule.VerifiedBy != nil {
			for _, id := range rule.VerifiedBy.Checks {
				if !checkIDs[id] {
					return fmt.Errorf("rule %q references unknown verified_by check %q", rule.ID, id)
				}
			}
		}
	}
	for _, comp := range cfg.Components {
		for _, cid := range comp.Checks {
			if !checkIDs[cid] {
				return fmt.Errorf("component %q references unknown check %q", comp.ID, cid)
			}
		}
	}
	for _, pin := range cfg.Pins {
		if pin.CompatibilityCheck != "" && !checkIDs[pin.CompatibilityCheck] {
			return fmt.Errorf("pin %q references unknown compatibility_check %q", pin.ID, pin.CompatibilityCheck)
		}
	}
	return nil
}

func checkDuplicateIDs(label, kind string, n int, getID func(int) string) error {
	seen := make(map[string]bool, n)
	for i := 0; i < n; i++ {
		id := strings.TrimSpace(getID(i))
		if id == "" {
			return fmt.Errorf("%s: %s at index %d has empty id", label, kind, i)
		}
		if seen[id] {
			return fmt.Errorf("%s: duplicate %s id %q", label, kind, id)
		}
		seen[id] = true
	}
	return nil
}
