package verify

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/config"
)

func reportJSON(severity string) string {
	return fmt.Sprintf(`{"schema_version":"1","findings":[{"code":"example","severity":%q,"message":"API_KEY=hidden issue","path":"src/view.tsx","line":8}]}`, severity)
}

func TestStructuredReportExecutionStatuses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	t.Setenv("WAYPOST_REPORT_PATH", "/untrusted/inherited.json")
	for _, tc := range []struct {
		name, report, exit, want        string
		required, selected, reportError bool
	}{
		{"error", reportJSON("error"), "0", StatusFail, true, true, false},
		{"optional error", reportJSON("error"), "0", StatusWarn, false, true, false},
		{"warning", reportJSON("warning"), "0", StatusWarn, true, true, false},
		{"info", reportJSON("info"), "0", StatusPass, true, true, false},
		{"nonzero optional", reportJSON("info"), "7", StatusWarn, false, true, false},
		{"nonzero without report", "", "127", StatusWarn, false, true, true},
		{"nonzero required", reportJSON("info"), "7", StatusFail, true, true, false},
		{"missing", "", "0", StatusFail, true, true, true},
		{"optional malformed", "bad JSON", "0", StatusWarn, false, true, true},
		{"skipped", "", "0", StatusSkip, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			command := `printf '%s\n' "$WAYPOST_REPORT_PATH"`
			if tc.report != "" {
				command += fmt.Sprintf("; printf '%%s' '%s' > \"$WAYPOST_REPORT_PATH\"", tc.report)
			}
			command += "; exit " + tc.exit
			r := executeCheckContext(context.Background(), repo, changeplan.Check{Check: config.Check{
				ID: "static", Command: command, Report: config.UIStaticReportPath, Required: config.BoolPtr(tc.required),
			}, Selected: tc.selected}, "full", handoff{})
			if r.Status != tc.want || (r.ReportError != "") != tc.reportError {
				t.Fatalf("result = %+v", r)
			}
			if !tc.selected {
				if r.Report != nil || r.OutputExcerpt != "" {
					t.Fatalf("skipped check ran: %+v", r)
				}
				return
			}
			f := r.OutputExcerpt
			if f == "/untrusted/inherited.json" || !strings.HasSuffix(f, ".json") || strings.HasPrefix(f, repo+string(filepath.Separator)) {
				t.Fatalf("expected private .json path, got %q", f)
			}
			if _, err := os.Stat(filepath.Dir(f)); !os.IsNotExist(err) {
				t.Fatalf("private report directory was not cleaned: %v", err)
			}
			if tc.report != "" && !tc.reportError {
				if r.Report == nil || len(r.Report.Findings) != 1 || r.Report.Findings[0].Message != "API_KEY=[REDACTED] issue" {
					t.Fatalf("parsed report = %+v", r.Report)
				}
			}
		})
	}
}

func TestStructuredReportStrictJSON(t *testing.T) {
	for _, raw := range []string{
		`{"schema_version":"1","findings":null}`,
		`{"schema_version":"2","findings":[]}`,
		`{"schema_version":"1","findings":[]} {}`,
		`{"schema_version":"1","Schema_Version":"1","findings":[]}`,
		`{"schema_version":"1","findings":[],"findings":[]}`,
		`{"schema_version":"1","findings":[null]}`,
		`{"schema_version":"1","findings":[{"code":"x","severity":"warn","message":"x"}]}`,
		`{"schema_version":"1","findings":[{"code":"x","severity":"info","message":"x","path":"../escape"}]}`,
		`{"schema_version":"1","findings":[{"code":"x","severity":"info","message":"x","line":-1}]}`,
		`{"schema_version":"1","findings":[{"code":"x","severity":"info","message":"x","extra":true}]}`,
		`{"schema_version":"1","findings":[{"code":"x","severity":"info","message":null}]}`,
		`{"schema_version":"1","findings":[` + strings.Repeat(`{},`, 1000) + `{}]}`,
	} {
		if r, err := parseCheckReport([]byte(raw)); err == nil || r != nil {
			t.Errorf("accepted invalid structured report %s", raw[:min(len(raw), 160)])
		}
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.WriteFile(filepath.Join(dir, "oversized.json"), []byte(strings.Repeat("x", 256<<10+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if r, err := readCheckReport(root, "oversized.json"); r != nil || !strings.Contains(err, "256 KiB") {
		t.Fatalf("oversized read = %+v, %q", r, err)
	}
	if err := os.Symlink("oversized.json", filepath.Join(dir, "linked.json")); err == nil {
		if r, err := readCheckReport(root, "linked.json"); r != nil || !strings.Contains(err, "regular") {
			t.Fatalf("nonregular report = %+v, %q", r, err)
		}
	}
}

func TestStructuredReportRetentionAndReceiptBudget(t *testing.T) {
	var findings []ReportFinding
	for i := 21; i >= 0; i-- {
		severity := []string{"warning", "error", "info"}[i%3]
		findings = append(findings, ReportFinding{Code: fmt.Sprintf("id-%02d", i), Severity: severity,
			Message: "token=secret " + strings.Repeat("漢", 300), Path: "src/path.ts", Line: 1})
	}
	raw, err := json.Marshal(map[string]any{"schema_version": "1", "findings": findings})
	if err != nil {
		t.Fatal(err)
	}
	p, err := parseCheckReport(raw)
	if err != nil || p.Counts != (ReportCounts{Error: 7, Warning: 8, Info: 7}) || len(p.Findings) != 12 || p.Omitted != 10 {
		t.Fatalf("retention result = %+v, %v", p, err)
	}
	if p.Findings[0].Code != "id-01" || p.Findings[7].Severity != "warning" ||
		len([]rune(p.Findings[0].Message)) != 240 || strings.Contains(p.Findings[0].Message, "secret") {
		t.Fatalf("sorting/clipping/redaction = %+v", p.Findings)
	}

	remaining, bytes := 32<<10, 0
	for i := 0; i < 50; i++ {
		report := *p
		result := CheckResult{ID: fmt.Sprint(i), Report: &report, Status: StatusWarn}
		fitReport(&result, &remaining)
		data, _ := json.MarshalIndent(result, "    ", "  ")
		result.Report = nil
		result.ReportError = ""
		plain, _ := json.MarshalIndent(result, "    ", "  ")
		bytes += len(data) - len(plain)
	}
	if bytes > 32<<10 || bytes < 28<<10 {
		t.Fatalf("report bytes %d, remaining estimate %d", bytes, remaining)
	}
}
