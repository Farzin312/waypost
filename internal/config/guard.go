package config

import (
	"fmt"
	"slices"

	"github.com/Farzin312/waypost/internal/repopath"
)

const (
	DefaultGuardBaselinePath = ".waypost.guard-baseline.json"
	GuardCheckID             = "waypost-guard"
)

type GuardPolicyConfig struct {
	Mode        string                  `yaml:"mode,omitempty" json:"mode,omitempty"`
	Baseline    string                  `yaml:"baseline,omitempty" json:"baseline,omitempty"`
	IgnorePaths []string                `yaml:"ignore_paths,omitempty" json:"ignore_paths,omitempty"`
	Security    *SecurityGuardConfig    `yaml:"security,omitempty" json:"security,omitempty"`
	EnvHygiene  *bool                   `yaml:"env_hygiene,omitempty" json:"env_hygiene,omitempty"`
	Assets      *bool                   `yaml:"assets,omitempty" json:"assets,omitempty"`
	Database    *DatabaseGuardConfig    `yaml:"database,omitempty" json:"database,omitempty"`
	Scalability *ScalabilityGuardConfig `yaml:"scalability,omitempty" json:"scalability,omitempty"`
}

type SecurityGuardConfig struct {
	Enabled          *bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Secrets          *bool `yaml:"secrets,omitempty" json:"secrets,omitempty"`
	UnsafeSinks      *bool `yaml:"unsafe_sinks,omitempty" json:"unsafe_sinks,omitempty"`
	SQLInterpolation *bool `yaml:"sql_interpolation,omitempty" json:"sql_interpolation,omitempty"`
	ClientEnvLeak    *bool `yaml:"client_env_leak,omitempty" json:"client_env_leak,omitempty"`
}

type DatabaseGuardConfig struct {
	Enabled             *bool    `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	MigrationPaths      []string `yaml:"migration_paths,omitempty" json:"migration_paths,omitempty"`
	ImmutableMigrations *bool    `yaml:"immutable_migrations,omitempty" json:"immutable_migrations,omitempty"`
	BlockDestructiveDDL *bool    `yaml:"block_destructive_ddl,omitempty" json:"block_destructive_ddl,omitempty"`
	RequireRLS          *bool    `yaml:"require_rls,omitempty" json:"require_rls,omitempty"`
}

type ScalabilityGuardConfig struct {
	Enabled       *bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	WarnFileLines *int  `yaml:"warn_file_lines,omitempty" json:"warn_file_lines,omitempty"`
	MaxFileLines  *int  `yaml:"max_file_lines,omitempty" json:"max_file_lines,omitempty"`
}

func (p *GuardPolicyConfig) Defaults() GuardPolicyConfig {
	if p == nil {
		return GuardPolicyConfig{}
	}
	out := *p
	if out.Mode == "" {
		out.Mode = "warn"
	}
	if out.Baseline == "" && out.Mode == "ratchet" {
		out.Baseline = DefaultGuardBaselinePath
	}
	if out.Database != nil && out.Database.MigrationPaths == nil {
		database := *out.Database
		database.MigrationPaths = p.MigrationGlobs()
		out.Database = &database
	}
	return out
}

func (p *GuardPolicyConfig) MigrationGlobs() []string {
	if p != nil && p.Database != nil && p.Database.MigrationPaths != nil {
		return p.Database.MigrationPaths
	}
	return []string{"migrations/**", "packages/db/migrations/**", "prisma/migrations/**", "supabase/migrations/**", "drizzle/**"}
}

func (p GuardPolicyConfig) EnvHygieneEnabled() bool {
	securityEnabled := p.Security == nil || BoolVal(p.Security.Enabled, true)
	return BoolVal(p.EnvHygiene, securityEnabled)
}

func (p *GuardPolicyConfig) SizeLimits() (warn, limit int) {
	warn, limit = 450, 700
	if p != nil && p.Scalability != nil {
		if p.Scalability.WarnFileLines != nil {
			warn = *p.Scalability.WarnFileLines
		}
		if p.Scalability.MaxFileLines != nil {
			limit = *p.Scalability.MaxFileLines
		}
	}
	return
}

func (p *GuardPolicyConfig) validate() error {
	if p == nil {
		return nil
	}
	policy := p.Defaults()
	if !slices.Contains([]string{"warn", "ratchet", "enforce"}, policy.Mode) {
		return fmt.Errorf("invalid guard_policy.mode %q", p.Mode)
	}
	if policy.Baseline != "" && !validBaselinePath(policy.Baseline) {
		return fmt.Errorf("guard_policy.baseline %q must be a repository-relative file path", policy.Baseline)
	}
	warn, limit := p.SizeLimits()
	if warn < 1 || limit < 1 || p.Scalability != nil && p.Scalability.WarnFileLines != nil && p.Scalability.MaxFileLines != nil && warn > limit {
		return fmt.Errorf("guard_policy scalability requires positive line limits with warn_file_lines <= max_file_lines when both are set")
	}
	for _, group := range [][]string{p.IgnorePaths, p.MigrationGlobs()} {
		for _, pattern := range group {
			if err := repopath.ValidateGlob(pattern); err != nil {
				return fmt.Errorf("guard_policy: %w", err)
			}
		}
	}
	return nil
}

func ValidateGuardBaselineFile(repo, rel string) error {
	return validateRegularBaselineFile(repo, rel, "guard_policy")
}

func mergeGuardPolicy(parent, child *GuardPolicyConfig) *GuardPolicyConfig {
	if child == nil {
		return parent
	}
	if parent == nil {
		return child
	}
	out := *parent
	if child.Mode != "" {
		out.Mode = child.Mode
	}
	if child.Baseline != "" {
		out.Baseline = child.Baseline
	}
	out.IgnorePaths = mergeUniqueStrings(parent.IgnorePaths, child.IgnorePaths)
	out.EnvHygiene = prefer(parent.EnvHygiene, child.EnvHygiene)
	out.Assets = prefer(parent.Assets, child.Assets)
	if p := child.Security; p != nil {
		var security SecurityGuardConfig
		if parent.Security != nil {
			security = *parent.Security
		}
		security.Enabled = prefer(security.Enabled, p.Enabled)
		security.Secrets = prefer(security.Secrets, p.Secrets)
		security.UnsafeSinks = prefer(security.UnsafeSinks, p.UnsafeSinks)
		security.SQLInterpolation = prefer(security.SQLInterpolation, p.SQLInterpolation)
		security.ClientEnvLeak = prefer(security.ClientEnvLeak, p.ClientEnvLeak)
		out.Security = &security
	}
	if p := child.Database; p != nil {
		var database DatabaseGuardConfig
		if parent.Database != nil {
			database = *parent.Database
		}
		database.Enabled = prefer(database.Enabled, p.Enabled)
		database.ImmutableMigrations = prefer(database.ImmutableMigrations, p.ImmutableMigrations)
		database.BlockDestructiveDDL = prefer(database.BlockDestructiveDDL, p.BlockDestructiveDDL)
		database.RequireRLS = prefer(database.RequireRLS, p.RequireRLS)
		if p.MigrationPaths != nil {
			database.MigrationPaths = p.MigrationPaths
		}
		out.Database = &database
	}
	if p := child.Scalability; p != nil {
		var scale ScalabilityGuardConfig
		if parent.Scalability != nil {
			scale = *parent.Scalability
		}
		scale.Enabled = prefer(scale.Enabled, p.Enabled)
		scale.WarnFileLines = prefer(scale.WarnFileLines, p.WarnFileLines)
		scale.MaxFileLines = prefer(scale.MaxFileLines, p.MaxFileLines)
		out.Scalability = &scale
	}
	return &out
}

func prefer[T any](original, override *T) *T {
	if override != nil {
		return override
	}
	return original
}
