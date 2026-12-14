package verify

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/version"
)

// Strict 4-state verification statuses. SKIP and WARN are never reported as PASS.
const (
	StatusPass = "PASS"
	StatusFail = "FAIL"
	StatusWarn = "WARN"
	StatusSkip = "SKIP"
)

// Receipt is the versioned machine-readable verification artifact (receipt.v1.json).
type Receipt struct {
	Verifier        version.Info   `json:"verifier"`
	PlanComplete    bool           `json:"plan_complete"`
	NoWorkReason    string         `json:"no_work_reason,omitempty"`
	ReceiptVersion  string         `json:"receipt_version"`
	SchemaVersion   string         `json:"schema_version"`
	ResolverVersion string         `json:"resolver_version"`
	CLIVersion      string         `json:"cli_version"`
	Platform        string         `json:"platform"`
	GeneratedAt     string         `json:"generated_at"`
	Authority       string         `json:"authority"` // "local" | "ci"
	Git             ReceiptGit     `json:"git"`
	Digests         ReceiptDigests `json:"digests"`
	Policy          ReceiptPolicy  `json:"policy"`
	Impact          ReceiptImpact  `json:"impact"`
	Checks          []CheckResult  `json:"checks"`
	Summary         ReceiptSummary `json:"summary"`
}

type ReceiptGit struct {
	IsGitRepo      bool   `json:"is_git_repo"`
	HeadSHA        string `json:"head_sha,omitempty"`
	TreeHash       string `json:"tree_hash,omitempty"`
	BaseRef        string `json:"base_ref,omitempty"`
	TargetSHA      string `json:"target_sha,omitempty"`
	BaseSHA        string `json:"base_sha,omitempty"`
	Dirty          bool   `json:"dirty"`
	MergeBaseError string `json:"merge_base_error,omitempty"`
}

type ReceiptDigests struct {
	TargetPolicyDigest    string `json:"target_policy_digest,omitempty"`
	HeadPolicyDigest      string `json:"head_policy_digest,omitempty"`
	EffectivePolicyDigest string `json:"effective_policy_digest"`
	ConfigSHA256          string `json:"config_sha256"`
	LockDigest            string `json:"lock_digest,omitempty"`
}

type ReceiptPolicy struct {
	ApplicableRules          []string                  `json:"applicable_rules,omitempty"`
	Providers                []compmap.ProviderStatus  `json:"providers,omitempty"`
	ReviewRecommended        bool                      `json:"review_recommended,omitempty"`
	ReviewReasons            []changeplan.ReviewReason `json:"review_reasons,omitempty"`
	TrustBoundaryTriggered   bool                      `json:"trust_boundary_triggered"`
	PolicyFloorEnforced      bool                      `json:"policy_floor_enforced"`
	FullRepoEscalated        bool                      `json:"full_repo_escalated"`
	LocalOverrideApplied     bool                      `json:"local_override_applied"`
	LocalOverrideIgnored     bool                      `json:"local_override_ignored"`
	EscalationReasons        []string                  `json:"escalation_reasons,omitempty"`
	TamperingFindings        []string                  `json:"tampering_findings,omitempty"`
	LockRequired             bool                      `json:"lock_required"`
	LockValid                bool                      `json:"lock_valid"`
	LockMismatches           []string                  `json:"lock_mismatches,omitempty"`
	AuthorizationEscalations []string                  `json:"authorization_escalations,omitempty"`
	PreflightFailures        []string                  `json:"preflight_failures,omitempty"`
}

type ReceiptImpact struct {
	ChangedPaths         []string `json:"changed_paths,omitempty"`
	DirectComponents     []string `json:"direct_components,omitempty"`
	TransitiveDependents []string `json:"transitive_dependents,omitempty"`
	TriggeredPins        []string `json:"triggered_pins,omitempty"`
	UnmappedPaths        []string `json:"unmapped_paths,omitempty"`
}

type CheckResult struct {
	Lane             string       `json:"lane"`
	DefinitionSource string       `json:"definition_source"`
	SelectionReason  string       `json:"selection_reason,omitempty"`
	ID               string       `json:"id"`
	Command          string       `json:"command"`
	Workdir          string       `json:"workdir,omitempty"`
	Required         bool         `json:"required"`
	FromBaseFloor    bool         `json:"from_base_floor,omitempty"`
	Status           string       `json:"status"` // PASS | FAIL | WARN | SKIP
	ExitCode         int          `json:"exit_code"`
	DurationMS       int64        `json:"duration_ms"`
	Reason           string       `json:"reason,omitempty"`
	OutputExcerpt    string       `json:"output_excerpt,omitempty"`
	Report           *CheckReport `json:"report,omitempty"`
	ReportError      string       `json:"report_error,omitempty"`
}

type ReceiptSummary struct {
	// ProjectChecks counts configured commands in the evaluated project policy,
	// excluding built-in checks. Older v1 receipts predate this distinction.
	ProjectChecks *int   `json:"project_checks,omitempty"`
	Outcome       string `json:"outcome"` // PASS | FAIL | WARN
	Passed        int    `json:"passed"`
	Failed        int    `json:"failed"`
	Warned        int    `json:"warned"`
	Skipped       int    `json:"skipped"`
}

func (r *Receipt) addCheck(check CheckResult) {
	r.Checks = append(r.Checks, check)
	switch check.Status {
	case StatusPass:
		r.Summary.Passed++
	case StatusFail:
		r.Summary.Failed++
	case StatusWarn:
		r.Summary.Warned++
	case StatusSkip:
		r.Summary.Skipped++
	}
}

// WriteJSON writes receipt.v1.json cleanly to path.
func WriteJSON(path string, r *Receipt) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return WriteArtifact(path, b)
}

// WriteArtifact publishes an output with an atomic rename, including when the
// previous destination was a symlink.
func WriteArtifact(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".waypost-output-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// RenderMarkdown formats a concise PR-friendly verification summary.
func RenderMarkdown(r *Receipt) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("## Waypost Verification Receipt — `%s`\n\n", r.Summary.Outcome))
	b.WriteString(fmt.Sprintf("- **Authority:** `%s` | **CLI:** `waypost %s` (schema `%s`, resolver `%s`)\n",
		r.Authority, r.CLIVersion, r.SchemaVersion, r.ResolverVersion))
	if r.Git.IsGitRepo {
		b.WriteString(fmt.Sprintf("- **Git:** head `%s` | base `%s` | target `%s` | dirty `%v`\n",
			short(r.Git.HeadSHA), short(r.Git.BaseSHA), short(r.Git.TargetSHA), r.Git.Dirty))
	}
	b.WriteString(fmt.Sprintf("- **Digests:** policy `%s` | lock `%s` (valid: `%v`)\n",
		short(r.Digests.EffectivePolicyDigest), short(r.Digests.LockDigest), r.Policy.LockValid))
	if r.Policy.TrustBoundaryTriggered || r.Policy.FullRepoEscalated {
		b.WriteString(fmt.Sprintf("- **Escalation:** trust_boundary=`%v`, policy_floor=`%v`, full_repo=`%v`\n",
			r.Policy.TrustBoundaryTriggered, r.Policy.PolicyFloorEnforced, r.Policy.FullRepoEscalated))
	}
	if n := r.Summary.ProjectChecks; n != nil {
		fmt.Fprintf(&b, "- **Configured project checks** %d (excludes built-ins)\n", *n)
	}
	b.WriteString(fmt.Sprintf("- **Totals:** %d PASS · %d FAIL · %d WARN · %d SKIP\n\n",
		r.Summary.Passed, r.Summary.Failed, r.Summary.Warned, r.Summary.Skipped))

	if len(r.Policy.PreflightFailures) > 0 {
		b.WriteString("### Preflight Failures (Execution Aborted)\n")
		for _, f := range r.Policy.PreflightFailures {
			b.WriteString("- " + markdownField(f) + "\n")
		}
		b.WriteString("\n")
	}
	if len(r.Policy.TamperingFindings) > 0 {
		b.WriteString("### Policy Floor Findings\n")
		for _, f := range r.Policy.TamperingFindings {
			b.WriteString("- " + markdownField(f) + "\n")
		}
		b.WriteString("\n")
	}
	if len(r.Policy.LockMismatches) > 0 {
		b.WriteString("### Lockfile Mismatches\n")
		for _, m := range r.Policy.LockMismatches {
			b.WriteString("- " + markdownField(m) + "\n")
		}
		b.WriteString("\n")
	}

	if len(r.Checks) > 0 {
		b.WriteString("| Check | Status | Required | Exit | Duration | Reason |\n")
		b.WriteString("| --- | --- | --- | ---: | ---: | --- |\n")
		for _, c := range r.Checks {
			b.WriteString(fmt.Sprintf("| %s | **%s** | %v | %d | %dms | %s |\n",
				markdownField(c.ID), markdownField(c.Status), c.Required, c.ExitCode, c.DurationMS, markdownField(c.Reason)))
		}
	} else {
		b.WriteString("_No checks declared._\n")
	}
	return b.String()
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	if s == "" {
		return "-"
	}
	return s
}

// markdownField encodes Markdown punctuation without emitting controls or HTML.
func markdownField(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029':
			fmt.Fprintf(&b, "\\u%04x", r)
		case strings.ContainsRune(`\`+"`|<>[](){}!_#*&~:", r):
			fmt.Fprintf(&b, "&#%d;", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
