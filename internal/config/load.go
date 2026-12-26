package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Farzin312/waypost/internal/presets"
	"github.com/Farzin312/waypost/internal/remote"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/version"
	"gopkg.in/yaml.v3"
)

const (
	ConfigFileName      = ".waypost.yaml"
	LocalConfigFileName = ".waypost.local.yaml"
)

// ReadRepoFileFunc reads a repository-relative path from a trusted source (e.g., git commit).
type ReadRepoFileFunc func(relPath string) ([]byte, bool, error)

// LoadOptions configures how .waypost.yaml and its inheritance chain are resolved.
type LoadOptions struct {
	// Mode is "local" (default) or "ci". In "ci" mode, .waypost.local.yaml is never opened or applied.
	Mode string
	// HasRootBytes distinguishes a supplied empty document from a filesystem read.
	HasRootBytes bool
	// OverrideRootRaw contains the supplied YAML document.
	OverrideRootRaw []byte
	// OverrideLabel is used in error messages when OverrideRootRaw is set.
	OverrideLabel string
	// RepoFileReader, when non-nil, reads in-repo file-based `extends` ancestors from that trusted reader
	// (e.g. `git show <baseTip>:<relPath>`) instead of the live worktree.
	RepoFileReader ReadRepoFileFunc
	// PinnedRemoteSHAs maps remote `extends` refs to their expected SHA-256 digests from .waypost.lock.
	PinnedRemoteSHAs     map[string]string
	PinnedBuiltins       map[string]string
	RequireBuiltinAnchor bool
	// RequirePinnedRemote fails closed if a remote `extends` ref is not present in PinnedRemoteSHAs.
	RequirePinnedRemote bool
	// Offline restricts remote preset resolution to the verified local content-addressed cache.
	Offline bool
	// ReadOnly prevents remote downloads from updating the local cache.
	ReadOnly bool
}

// ParseBytes unmarshals and validates a single config YAML document.
func ParseBytes(raw []byte, label string) (*Config, error) {
	var cfg Config
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", label, err)
	}
	if err := dec.Decode(new(yaml.Node)); err != io.EOF {
		return nil, fmt.Errorf("parse %s: expected one YAML document", label)
	}
	if err := validateSingle(&cfg, label); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Load resolves <repoDir>/.waypost.yaml (or OverrideRootRaw), walks its single-parent
// `extends` chain (builtin, local file, or SHA-256-verified remote HTTPS/GitHub),
// optionally merges .waypost.local.yaml in local mode, and computes a deterministic policy digest.
func Load(repoDir string, opts LoadOptions) (*ResolvedConfig, error) {
	mode := opts.Mode
	if mode == "" {
		mode = "local"
	}
	if mode != "local" && mode != "ci" {
		return nil, fmt.Errorf("invalid mode %q (must be \"local\" or \"ci\")", mode)
	}

	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		return nil, fmt.Errorf("resolve repo dir: %w", err)
	}

	var rootRaw []byte
	rootPath := filepath.Join(absRepo, ConfigFileName)
	label := rootPath
	if opts.HasRootBytes || opts.OverrideRootRaw != nil {
		rootRaw = opts.OverrideRootRaw
		if opts.OverrideLabel != "" {
			label = opts.OverrideLabel
		}
	} else {
		rootRaw, err = repopath.Read(absRepo, ConfigFileName, repopath.MaxPolicyBytes)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", rootPath, err)
		}
	}

	rootCfg, err := ParseBytes(rootRaw, label)
	if err != nil {
		return nil, err
	}
	rootSum := sha256Hex(rootRaw)

	visited := map[string]bool{
		"file:" + filepath.Clean(rootPath): true,
		"repo:" + ConfigFileName:           true,
	}

	type layer struct {
		cfg  *Config
		step *InheritanceStep
	}
	var layers []layer
	layers = append(layers, layer{cfg: rootCfg})

	currDir := absRepo
	currRelDir := "."
	fromRemote := false
	nextRef := strings.TrimSpace(rootCfg.Extends)
	var repoAncestorTrustPaths []string

	for nextRef != "" {
		if len(layers) >= 64 {
			return nil, fmt.Errorf("preset inheritance exceeds 64 layers")
		}
		parentCfg, step, parentDir, parentRelDir, visitKey, repoRelPath, isRemoteParent, err := resolveParent(
			nextRef, absRepo, currDir, currRelDir, mode, fromRemote, opts,
		)
		if err != nil {
			return nil, err
		}
		if visited[visitKey] {
			return nil, fmt.Errorf("inheritance cycle detected at %q", nextRef)
		}
		visited[visitKey] = true
		if repoRelPath != "" {
			repoAncestorTrustPaths = append(repoAncestorTrustPaths, repoRelPath)
		}
		layers = append(layers, layer{cfg: parentCfg, step: step})
		currDir = parentDir
		currRelDir = parentRelDir
		fromRemote = fromRemote || isRemoteParent
		nextRef = strings.TrimSpace(parentCfg.Extends)
	}

	var effective Config
	effective.SchemaVersion = version.SchemaVersion
	chain := make([]InheritanceStep, 0, len(layers)-1)
	origins := make(map[string]RuleOrigin)
	recordOrigins := func(cfg *Config, source string) {
		for _, rule := range cfg.Rules {
			origins[rule.ID] = RuleOrigin{Source: source, Overrides: origins[rule.ID].Source}
		}
		for _, id := range cfg.DisableRules {
			delete(origins, id)
		}
	}
	for i := len(layers) - 1; i >= 0; i-- {
		source := ConfigFileName
		if layers[i].step != nil {
			source = layers[i].step.Ref
		}
		recordOrigins(layers[i].cfg, source)
		if layers[i].step != nil {
			chain = append(chain, *layers[i].step)
		}
		effective = mergeConfigs(effective, *layers[i].cfg)
	}

	if len(repoAncestorTrustPaths) > 0 {
		effective.Policy.TrustPaths = mergeUniqueStrings(effective.Policy.TrustPaths, repoAncestorTrustPaths)
	}

	// In CI mode, never open or read .waypost.local.yaml (only Lstat to report ignored=true).
	localApplied := false
	localIgnored := false
	if !opts.HasRootBytes && opts.OverrideRootRaw == nil {
		localPath := filepath.Join(absRepo, LocalConfigFileName)
		if mode == "ci" {
			if _, statErr := os.Lstat(localPath); statErr == nil {
				localIgnored = true
			}
		} else {
			if localRaw, err := repopath.Read(absRepo, LocalConfigFileName, repopath.MaxPolicyBytes); err == nil {
				localCfg, err := ParseBytes(localRaw, localPath)
				if err != nil {
					return nil, fmt.Errorf("invalid local override %s: %w", localPath, err)
				}
				if strings.TrimSpace(localCfg.Extends) != "" {
					return nil, fmt.Errorf("%s may not declare extends", localPath)
				}
				recordOrigins(localCfg, LocalConfigFileName)
				effective = mergeConfigs(effective, *localCfg)
				localApplied = true
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("read %s: %w", localPath, err)
			}
		}
	}

	if effective.Policy.FailClosedOnUnmapped == nil {
		effective.Policy.FailClosedOnUnmapped = BoolPtr(true)
	}
	if effective.Policy.RequireFrozenLockInCI == nil {
		effective.Policy.RequireFrozenLockInCI = BoolPtr(true)
	}
	if effective.Policy.EnforceBaseFloorInCI == nil {
		effective.Policy.EnforceBaseFloorInCI = BoolPtr(true)
	}
	if effective.Policy.MaxContextItems <= 0 {
		effective.Policy.MaxContextItems = 50
	}

	effective.AgentsPolicy = effective.AgentsPolicy.withDefaults()
	if effective.GuardPolicy != nil {
		p := effective.GuardPolicy.Defaults()
		effective.GuardPolicy = &p
	}
	for i := range effective.Agents {
		if effective.Agents[i].Trigger == "" {
			effective.Agents[i].Trigger = "on-demand"
		}
	}
	if err := validateEffective(&effective); err != nil {
		return nil, err
	}

	if b := effective.Boundaries; b != nil && (b.Baseline != "" || b.EffectiveMode() == "ratchet") && opts.RepoFileReader == nil {
		if err := ValidateBaselinePath(absRepo, b.BaselinePath()); err != nil {
			return nil, err
		}
	}

	if p := effective.AgentsPolicy; p != nil && p.Baseline != "" && opts.RepoFileReader == nil {
		if err := ValidateAgentsBaselineFile(absRepo, p.Baseline); err != nil {
			return nil, err
		}
	}

	if p := effective.GuardPolicy.Defaults(); p.Baseline != "" && opts.RepoFileReader == nil {
		if err := ValidateGuardBaselineFile(absRepo, p.Baseline); err != nil {
			return nil, err
		}
	}

	digest, err := ComputeDigest(effective)
	if err != nil {
		return nil, err
	}

	return &ResolvedConfig{
		Effective:            effective,
		RootPath:             rootPath,
		Chain:                chain,
		PolicyDigest:         digest,
		LocalOverrideApplied: localApplied,
		LocalOverrideIgnored: localIgnored,
		RawRootSHA256:        rootSum,
		RuleOrigins:          origins,
	}, nil
}

func resolveParent(ref, absRepo, baseDir, baseRelDir, mode string, fromRemote bool, opts LoadOptions) (*Config, *InheritanceStep, string, string, string, string, bool, error) {
	if presets.IsBuiltin(ref) {
		anchored := presets.Anchor(ref, opts.PinnedBuiltins)
		if opts.RequireBuiltinAnchor && presets.Floating(anchored) {
			return nil, nil, "", "", "", "", false, fmt.Errorf("historical builtin %q requires an exact lock anchor", ref)
		}
		b, err := presets.Resolve(anchored)
		if err != nil {
			return nil, nil, "", "", "", "", false, err
		}
		cfg, err := ParseBytes(b.Raw, b.Ref)
		if err != nil {
			return nil, nil, "", "", "", "", false, err
		}
		if cfg.PresetVersion != b.Version {
			return nil, nil, "", "", "", "", false, fmt.Errorf("builtin %s version is %q", b.Ref, cfg.PresetVersion)
		}
		step := &InheritanceStep{
			Ref:     b.Ref,
			Source:  "builtin",
			Version: b.Version,
			SHA256:  b.SHA256,
		}
		return cfg, step, baseDir, baseRelDir, b.Ref, "", false, nil
	}

	if remote.IsRemote(ref) {
		expectedSHA := ""
		if opts.PinnedRemoteSHAs != nil {
			expectedSHA = strings.ToLower(strings.TrimSpace(opts.PinnedRemoteSHAs[strings.TrimSpace(ref)]))
		}
		if opts.RequirePinnedRemote && !remote.IsValidSHA256Hex(expectedSHA) {
			return nil, nil, "", "", "", "", true, fmt.Errorf("remote preset %q is not validly SHA-256 pinned in .waypost.lock (run `waypost upgrade --apply`)", ref)
		}
		fetch := remote.Fetch
		if opts.ReadOnly {
			fetch = remote.FetchReadOnly
		}
		r, err := fetch(ref, expectedSHA, opts.Offline)
		if err != nil {
			return nil, nil, "", "", "", "", true, err
		}
		cfg, err := ParseBytes(r.Raw, r.Ref)
		if err != nil {
			return nil, nil, "", "", "", "", true, err
		}
		step := &InheritanceStep{
			Ref:     r.Ref,
			Source:  "remote",
			URL:     r.URL,
			Version: cfg.PresetVersion,
			SHA256:  r.SHA256,
		}
		return cfg, step, baseDir, baseRelDir, "remote:" + r.URL, "", true, nil
	}

	// Security boundary: a remote preset may NEVER extend a local filesystem path!
	if fromRemote {
		return nil, nil, "", "", "", "", false, fmt.Errorf("remote preset cannot extend local file path %q (only builtin: or remote refs allowed)", ref)
	}

	cleanRefBase := filepath.Base(filepath.Clean(ref))
	if mode == "ci" && cleanRefBase == LocalConfigFileName {
		return nil, nil, "", "", "", "", false, fmt.Errorf("extends may not reference %s in CI mode", LocalConfigFileName)
	}

	// Trusted repo reader path (resolving base-branch policy floor strictly from git commit).
	if opts.RepoFileReader != nil {
		isExternal := filepath.IsAbs(ref)
		joinedRel := ""
		if !isExternal {
			joinedRel = filepath.ToSlash(filepath.Clean(filepath.Join(baseRelDir, ref)))
			if strings.HasPrefix(joinedRel, "../") || joinedRel == ".." {
				isExternal = true
			}
		}
		if !isExternal {
			raw, exists, err := opts.RepoFileReader(joinedRel)
			if err != nil {
				return nil, nil, "", "", "", "", false, fmt.Errorf("read extends preset %q from trusted ref: %w", joinedRel, err)
			}
			if !exists {
				return nil, nil, "", "", "", "", false, fmt.Errorf("extends preset %q not found in trusted git ref", joinedRel)
			}
			cfg, err := ParseBytes(raw, "git:"+joinedRel)
			if err != nil {
				return nil, nil, "", "", "", "", false, err
			}
			step := &InheritanceStep{
				Ref:     ref,
				Source:  "file",
				Version: cfg.PresetVersion,
				SHA256:  sha256Hex(raw),
			}
			return cfg, step, baseDir, filepath.ToSlash(filepath.Dir(joinedRel)), "repo:" + joinedRel, joinedRel, false, nil
		}
		return nil, nil, "", "", "", "", false, fmt.Errorf("external extends path %q is not permitted for a trusted snapshot", ref)
	}

	p := ref
	if !filepath.IsAbs(p) {
		p = filepath.Join(baseDir, p)
	}
	absPath, err := filepath.Abs(p)
	if err != nil {
		return nil, nil, "", "", "", "", false, fmt.Errorf("resolve extends path %q: %w", ref, err)
	}
	if mode == "ci" && filepath.Clean(absPath) == filepath.Clean(filepath.Join(absRepo, LocalConfigFileName)) {
		return nil, nil, "", "", "", "", false, fmt.Errorf("extends may not reference %s in CI mode", LocalConfigFileName)
	}

	rel, relErr := filepath.Rel(absRepo, absPath)
	inRepo := relErr == nil && repopath.Valid(filepath.ToSlash(rel))
	if mode == "ci" && !inRepo {
		return nil, nil, "", "", "", "", false, fmt.Errorf("external extends path %q is not permitted in CI", ref)
	}
	readRoot, readPath := absRepo, filepath.ToSlash(rel)
	if !inRepo {
		readRoot, readPath = filepath.Dir(absPath), filepath.Base(absPath)
	}
	raw, err := repopath.Read(readRoot, readPath, repopath.MaxPolicyBytes)
	if err != nil {
		return nil, nil, "", "", "", "", false, fmt.Errorf("read extends preset %q (%s): %w", ref, absPath, err)
	}
	cfg, err := ParseBytes(raw, absPath)
	if err != nil {
		return nil, nil, "", "", "", "", false, err
	}
	step := &InheritanceStep{
		Ref:     ref,
		Source:  "file",
		Version: cfg.PresetVersion,
		SHA256:  sha256Hex(raw),
	}

	repoRelPath := ""
	if rel, err := filepath.Rel(absRepo, absPath); err == nil {
		rel = filepath.ToSlash(filepath.Clean(rel))
		if !strings.HasPrefix(rel, "../") && rel != ".." {
			repoRelPath = rel
		}
	}

	return cfg, step, filepath.Dir(absPath), filepath.Dir(repoRelPath), "file:" + filepath.Clean(absPath), repoRelPath, false, nil
}

// ComputeDigest returns a deterministic SHA-256 hex digest of a Config.
func ComputeDigest(cfg Config) (string, error) {
	b, err := json.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("marshal config for digest: %w", err)
	}
	return sha256Hex(b), nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
