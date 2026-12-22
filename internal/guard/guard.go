// Package guard checks repository security, migrations and module size.
package guard

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/repoview"
)

const maxFileBytes = 8 << 20

func migrationSource(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".sql", ".ts", ".js", ".go", ".py", ".rb", ".cs", ".php", ".java", ".kt", ".prisma":
		return true
	}
	return false
}

const (
	HardcodedSecret     = "hardcoded_secret"
	UnsafeSink          = "unsafe_sink"
	SQLInterpolation    = "sql_interpolation"
	ClientEnvLeak       = "client_env_leak"
	ImmutableMigration  = "immutable_migration"
	DestructiveDDL      = "destructive_ddl"
	ModuleSizeWarn      = "module_size_warn"
	ModuleSizeLimit     = "module_size_limit"
	TrackedEnvFile      = "tracked_env_file"
	EnvTemplateDrift    = "env_template_drift"
	ScanSkipped         = "guard_scan_skipped"
	PublicEnvSecret     = "public_env_secret"
	MissingRLS          = "missing_rls"
	UnclearRLS          = "unclear_rls"
	UnindexedForeignKey = "unindexed_foreign_key"
	AuthFailsOpen       = "auth_fails_open"
	DataImportWarn      = "data_import_warn"
	DataImportLimit     = "data_import_limit"
	LargeBinary         = "large_binary"
	GeneratedTracked    = "generated_tracked"
	MissingMeta         = "missing_meta"
)

type Finding struct {
	Entry
	Line          int    `json:"line,omitempty"`
	Message       string `json:"message"`
	Advisory      bool   `json:"advisory,omitempty"`
	Grandfathered bool   `json:"grandfathered,omitempty"`
}

type Report struct {
	SchemaVersion string    `json:"schema_version"`
	Mode          string    `json:"mode,omitempty"`
	FilesScanned  int       `json:"files_scanned"`
	Findings      []Finding `json:"findings"`
	Blocking      int       `json:"blocking"`
	Grandfathered int       `json:"grandfathered"`
	Diagnostics   []string  `json:"diagnostics,omitempty"`
}

type scanner struct {
	report Report
}

func (s *scanner) add(code, rel string, line int, subject, message string) {
	sum := sha256.Sum256([]byte(code + "\x00" + rel + "\x00" + subject))
	s.report.Findings = append(s.report.Findings, Finding{
		Entry: Entry{Code: code, Path: rel, Fingerprint: fmt.Sprintf("%x", sum), Count: 1},
		Line:  line, Message: message, Advisory: advisory(code),
	})
}

func advisory(code string) bool {
	switch code {
	case ModuleSizeWarn, EnvTemplateDrift, ScanSkipped, LargeBinary, GeneratedTracked, MissingMeta, UnclearRLS, AuthFailsOpen, UnindexedForeignKey, DataImportWarn:
		return true
	}
	return false
}

func Analyze(view *repoview.View, policy *config.GuardPolicyConfig, changes []gitdiff.Change) Report {
	s := scanner{report: Report{SchemaVersion: "1", Findings: []Finding{}}}
	if policy == nil {
		return s.report
	}
	p := policy.Defaults()
	s.report.Mode = p.Mode
	var security config.SecurityGuardConfig
	if p.Security != nil {
		security = *p.Security
	}
	var database config.DatabaseGuardConfig
	if p.Database != nil {
		database = *p.Database
	}
	var scale config.ScalabilityGuardConfig
	if p.Scalability != nil {
		scale = *p.Scalability
	}
	ignored := compmap.CompileGlobs(p.IgnorePaths)
	migrations := compmap.CompileGlobs(p.MigrationGlobs())
	// A loaded policy spells out the defaults, so compare the paths themselves.
	defaultPaths := slices.Equal(p.MigrationGlobs(), (*config.GuardPolicyConfig)(nil).MigrationGlobs())
	isMigration := func(rel string) bool {
		return migrationSource(rel) && compmap.MatchCompiled(migrations, rel) ||
			// SQL under any migrations directory is a migration. Other languages keep helpers there.
			defaultPaths && strings.EqualFold(path.Ext(rel), ".sql") && inDir(rel, "migrations") && !testDir(rel)
	}
	envHygiene := p.EnvHygieneEnabled()
	templates := make(envTemplates)
	for _, rel := range view.Paths() {
		file := view.Files[rel]
		if compmap.MatchCompiled(ignored, rel) {
			continue
		}
		if envHygiene && file.Tracked && realEnvFile(path.Base(rel)) {
			s.add(TrackedEnvFile, rel, 0, "", "dotenv file is tracked; keep environment values outside Git")
		}
		if !file.Regular() || excluded(rel) {
			continue
		}
		template := envHygiene && envTemplate(path.Base(rel))
		isTest := testFile(rel)
		sec := config.BoolVal(security.Enabled, true) && !isTest
		name := strings.ToLower(path.Base(rel))
		size := config.BoolVal(scale.Enabled, true) && productionSource(rel) &&
			!strings.Contains(name, ".generated.") && !strings.Contains(name, ".gen.") && !isTest && !inDir(rel, "migrations", "fixtures", "data", "docs", "documentation", "examples") && !isMigration(rel)
		sql := config.BoolVal(database.Enabled, true) && config.BoolVal(database.BlockDestructiveDDL, true) && strings.EqualFold(path.Ext(rel), ".sql") && isMigration(rel)
		if !sec && !size && !sql && !template || binaryMedia(view, file) {
			continue
		}
		raw, err := view.Read(rel, maxFileBytes)
		if err != nil {
			s.add(ScanSkipped, rel, 0, "", fmt.Sprintf("cannot scan file: %v", err))
			continue
		}
		if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
			s.add(ScanSkipped, rel, 0, "", "cannot scan file as UTF-8 text")
			continue
		}
		s.report.FilesScanned++
		if template {
			templates.add(rel, raw)
		}
		if sec {
			s.scanSecurity(rel, raw, security)
		}
		if sql {
			s.scanSQL(rel, string(raw))
		}
		if size {
			s.scanSize(rel, raw, &p)
		}
	}
	s.scanEnvTemplateDrift(templates)
	skip := func(rel string) bool { return compmap.MatchCompiled(ignored, rel) }
	if config.BoolVal(p.Assets, true) {
		s.scanAssets(view, skip)
	}
	if config.BoolVal(scale.Enabled, true) {
		s.scanDataImports(view, skip)
	}
	if config.BoolVal(database.Enabled, true) {
		migration := func(rel string) bool { return isMigration(rel) && !skip(rel) }
		s.scanForeignKeys(view, migration)
		if config.BoolVal(database.RequireRLS, true) {
			s.scanRLS(view, migration)
		}
	}
	if config.BoolVal(database.Enabled, true) && config.BoolVal(database.ImmutableMigrations, true) {
		for _, ch := range changes {
			rel := ch.Path
			status := ch.Status
			if strings.HasPrefix(status, "R") {
				rel, status = ch.OldPath, "D"
			}
			if (status == "M" || status == "D" || status == "T") && isMigration(rel) && !compmap.MatchCompiled(ignored, rel) {
				s.add(ImmutableMigration, rel, 0, status, "existing migration changed; add a new migration")
			}
		}
	}
	slices.SortFunc(s.report.Findings, func(a, b Finding) int {
		return cmp.Or(compare(a.Entry, b.Entry), cmp.Compare(a.Line, b.Line))
	})
	s.report.ApplyBaseline(nil)
	return s.report
}

func inDir(rel string, names ...string) bool {
	dir := "/" + path.Dir(rel) + "/"
	return slices.ContainsFunc(names, func(name string) bool { return strings.Contains(dir, "/"+name+"/") })
}

func excluded(rel string) bool {
	name := strings.ToLower(path.Base(rel))
	return inDir(rel, ".git", ".waypost", "node_modules", "vendor", "vendored", "generated", "dist", "build", ".next", "coverage", ".venv", "target", "testdata") ||
		strings.Contains(name, ".min.") || strings.HasSuffix(name, ".lock") || strings.HasSuffix(name, ".lock.json") ||
		slices.Contains([]string{"package-lock.json", "npm-shrinkwrap.json", "go.sum"}, name) ||
		packedFile(name)
}

func testDir(rel string) bool {
	return inDir(rel, "__tests__", "tests", "fixtures", "__fixtures__", "testdata")
}

func testFile(rel string) bool {
	name := strings.ToLower(path.Base(rel))
	return testDir(rel) ||
		strings.Contains(name, "_test.") || strings.Contains(name, ".test.") || strings.Contains(name, ".spec.") ||
		strings.HasPrefix(name, ".env") && strings.HasSuffix(name, ".example")
}

func productionSource(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".ts", ".tsx", ".js", ".jsx", ".go", ".py", ".rs", ".swift", ".kt":
		return !strings.HasSuffix(rel, ".d.ts")
	}
	return false
}

func (s *scanner) scanSize(rel string, raw []byte, p *config.GuardPolicyConfig) {
	if bytes.Contains(raw, []byte("waypost-scale:allow-large")) ||
		bytes.Contains(raw, []byte("DO NOT EDIT")) || bytes.Contains(raw, []byte("@generated")) {
		top := bytes.SplitN(raw, []byte("\n"), 11)
		for _, line := range top[:min(10, len(top))] {
			if bytes.Contains(line, []byte("waypost-scale:allow-large")) ||
				bytes.Contains(line, []byte("Code generated")) && bytes.Contains(line, []byte("DO NOT EDIT")) ||
				strings.HasPrefix(strings.TrimSpace(string(line)), "// @generated") {
				return
			}
		}
	}
	lines := bytes.Count(raw, []byte("\n"))
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		lines++
	}
	warn, limit := p.SizeLimits()
	switch {
	case lines > limit:
		s.add(ModuleSizeLimit, rel, 0, "", fmt.Sprintf("%d lines exceeds the %d-line limit", lines, limit))
		s.report.Findings[len(s.report.Findings)-1].Count = lines
	case lines > warn:
		s.add(ModuleSizeWarn, rel, 0, "", fmt.Sprintf("%d lines exceeds the %d-line advisory threshold", lines, warn))
	}
}

func DetectedMigrationPaths(view *repoview.View) []string {
	seen := make(map[string]bool)
	patterns := (*config.GuardPolicyConfig)(nil).MigrationGlobs()
	slices.SortFunc(patterns, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	for rel, file := range view.Files {
		if !file.Regular() || excluded(rel) || testFile(rel) || !migrationSource(rel) {
			continue
		}
		padded := "/" + rel
		for _, pattern := range patterns {
			root := strings.TrimSuffix(pattern, "**")
			if i := strings.LastIndex(padded, "/"+root); i >= 0 {
				seen[padded[1:i+1]+pattern] = true
				break
			}
		}
	}
	var detected []string
	for pattern := range seen {
		detected = append(detected, pattern)
	}
	slices.Sort(detected)
	return detected
}
