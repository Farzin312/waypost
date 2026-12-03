package verify

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Farzin312/waypost/internal/repopath"
)

type ReportFinding struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Path     string `json:"path,omitempty"`
	Line     int    `json:"line,omitempty"`
}

type ReportCounts struct {
	Error   int `json:"error"`
	Warning int `json:"warning"`
	Info    int `json:"info"`
}

type CheckReport struct {
	Findings []ReportFinding `json:"findings"`
	Counts   ReportCounts    `json:"counts"`
	Omitted  int             `json:"omitted"`
}

func requiredStatus(required bool) string {
	if required {
		return StatusFail
	}
	return StatusWarn
}

func readCheckReport(dir *os.Root, name string) (*CheckReport, string) {
	raw, err := repopath.ReadRoot(dir, name, 256<<10)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "structured report missing"
	}
	if err != nil {
		return nil, "structured report must be a regular file of at most 256 KiB"
	}
	report, err := parseCheckReport(raw)
	if err != nil {
		return nil, "invalid structured report: " + err.Error()
	}
	return report, ""
}

func parseCheckReport(raw []byte) (*CheckReport, error) {
	if !utf8.Valid(raw) {
		return nil, errors.New("expected UTF-8 JSON")
	}
	if err := validateReportKeys(raw); err != nil {
		return nil, err
	}
	var source struct {
		SchemaVersion string          `json:"schema_version"`
		Findings      []ReportFinding `json:"findings"`
	}
	if err := json.Unmarshal(raw, &source); err != nil {
		return nil, errors.New("invalid field types")
	}
	if source.SchemaVersion != "1" || source.Findings == nil || len(source.Findings) > 1000 {
		return nil, errors.New("expected schema_version 1 and at most 1000 findings")
	}
	report := &CheckReport{Findings: source.Findings}
	for i := range report.Findings {
		f := &report.Findings[i]
		if strings.TrimSpace(f.Code) == "" || strings.TrimSpace(f.Message) == "" ||
			f.Line < 0 || f.Path != "" && !repopath.Valid(f.Path) {
			return nil, fmt.Errorf("invalid code, message, path or line in finding %d", i+1)
		}
		switch f.Severity {
		case "error":
			report.Counts.Error++
		case "warning":
			report.Counts.Warning++
		case "info":
			report.Counts.Info++
		default:
			return nil, fmt.Errorf("invalid severity in finding %d", i+1)
		}
		f.Code = cleanReportText(f.Code, 128)
		f.Message = cleanReportText(f.Message, 240)
		f.Path = cleanReportText(f.Path, 512)
	}
	slices.SortFunc(report.Findings, func(a, b ReportFinding) int {
		return cmp.Or(severityOrder(a.Severity)-severityOrder(b.Severity),
			strings.Compare(a.Code, b.Code), strings.Compare(a.Path, b.Path), cmp.Compare(a.Line, b.Line), strings.Compare(a.Message, b.Message))
	})
	keep := min(12, len(report.Findings))
	report.Omitted = len(report.Findings) - keep
	report.Findings = slices.Clone(report.Findings[:keep])
	return report, nil
}

func severityOrder(s string) int {
	switch s {
	case "error":
		return 0
	case "warning":
		return 1
	default:
		return 2
	}
}

func cleanReportText(s string, maxChars int) string {
	s = RedactAndTrim(s, 0)
	for i := range s {
		if maxChars == 0 {
			return s[:i]
		}
		maxChars--
	}
	return s
}

// Validate exact field spellings, duplicates and nulls before typed decoding.
func validateReportKeys(raw []byte) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	if err := reportObject(d, false); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("expected exactly one JSON object")
	}
	return nil
}

func reportObject(d *json.Decoder, finding bool) error {
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return errors.New("expected a JSON object")
	}
	seen := make(map[string]bool)
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return errors.New("invalid or duplicate JSON field")
		}
		seen[key] = true
		if !finding && key == "findings" {
			if token, err := d.Token(); err != nil || token != json.Delim('[') {
				return errors.New("expected a findings array")
			}
			for i := 0; d.More(); i++ {
				if i >= 1000 {
					return errors.New("expected at most 1000 findings")
				}
				if err := reportObject(d, true); err != nil {
					return err
				}
			}
			if token, err := d.Token(); err != nil || token != json.Delim(']') {
				return errors.New("invalid findings array")
			}
			continue
		}
		allowed := key == "schema_version"
		if finding {
			allowed = slices.Contains([]string{"code", "severity", "message", "path", "line"}, key)
		}
		if !allowed {
			return errors.New("unknown JSON field")
		}
		switch token, err := d.Token(); {
		case err != nil || token == nil:
			return errors.New("invalid JSON field value")
		default:
			if _, ok := token.(json.Delim); ok {
				return errors.New("expected scalar field value")
			}
		}
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') {
		return errors.New("invalid JSON object")
	}
	return nil
}

func fitReport(result *CheckResult, remaining *int) {
	for result.Report != nil {
		payload, _ := json.MarshalIndent(result.Report, "      ", "  ")
		size := len(payload) + len(result.ReportError) + 32
		if size <= *remaining {
			*remaining -= size
			return
		}
		if len(result.Report.Findings) == 0 {
			result.Report = nil
			if result.ReportError == "" {
				result.ReportError = "receipt report budget exhausted"
			}
			break
		}
		result.Report.Findings = result.Report.Findings[:len(result.Report.Findings)-1]
		result.Report.Omitted++
	}
	if result.ReportError != "" {
		size := len(result.ReportError) + 32
		if size > *remaining {
			result.ReportError = ""
		} else {
			*remaining -= size
		}
	}
}
