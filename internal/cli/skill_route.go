package cli

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repopath"
	"gopkg.in/yaml.v3"
)

const (
	maxRouteFixture = 64 << 10
	maxRouteCases   = 128
	maxRoutePaths   = 256
)

// routeCase is one question: which automatic skills and agents does a change to
// these paths load?
type routeCase struct {
	Name   string   `yaml:"name" json:"name,omitempty"`
	Paths  []string `yaml:"paths" json:"paths"`
	Expect []string `yaml:"expect" json:"expect,omitempty"`
	Forbid []string `yaml:"forbid" json:"forbid,omitempty"`
}

type routeResult struct {
	routeCase
	Components []string `json:"components"`
	agentgov.Route
	Outcomes        []decisions.Outcome `json:"outcomes,omitempty"`
	OutcomesOmitted int                 `json:"outcomes_omitted,omitempty"`
	NextRemedy      string              `json:"next_remedy,omitempty"`
	RejectedOmitted int                 `json:"rejected_omitted,omitempty"`
	Failures        []string            `json:"failures,omitempty"`
}

type routeReport struct {
	SchemaVersion string        `json:"schema_version"`
	Status        string        `json:"status"`
	Cases         []routeResult `json:"cases"`
	Warnings      []string      `json:"warnings,omitempty"`
}

// runSkillRoute runs the selection that context --changed uses. No model is
// involved, so a repository can keep its cases as a check in CI.
func runSkillRoute(args []string, w io.Writer) (int, error) {
	var one routeCase
	f := flag.NewFlagSet("skills route", flag.ContinueOnError)
	dir := f.String("dir", ".", "repository root directory")
	from := f.String("from", "", "YAML file in the repository with cases of name, paths, expect and forbid")
	brief := f.Bool("brief", false, "omit routine rejections and trigger metadata, keep problems and assertion failures")
	offline := f.Bool("offline", false, "restrict remote presets to verified cache")
	format := f.String("format", "text", "text or json")
	f.Func("expect", "id that must be selected (repeatable)", collect(&one.Expect))
	f.Func("forbid", "id that must not be selected (repeatable)", collect(&one.Forbid))
	// Accept flags before, between and after the paths.
	for rest := args; ; {
		if err := parseCommandFlags(f, rest, w); err != nil {
			return 2, err
		}
		if f.NArg() == 0 {
			break
		}
		one.Paths, rest = append(one.Paths, f.Arg(0)), f.Args()[1:]
	}
	if *format != "text" && *format != "json" {
		return 2, errors.New("--format must be text or json")
	}
	if *from == "" && len(one.Paths) == 0 {
		return 2, errors.New("name at least one path, or a file of cases with --from")
	}
	if *from != "" && len(one.Paths)+len(one.Expect)+len(one.Forbid) > 0 {
		return 2, errors.New("--from holds its own paths, expect and forbid")
	}
	cases := []routeCase{one}
	if *from != "" {
		abs, err := filepath.Abs(*dir)
		if err != nil {
			return 1, err
		}
		if cases, err = readRouteCases(abs, *from); err != nil {
			return 2, err
		}
	}
	for n := range cases {
		if err := cases[n].clean(); err != nil {
			return 2, err
		}
	}
	p, err := preflightSnapshot(*dir, *offline)
	if err != nil {
		return 1, err
	}
	if p.Config() == nil {
		return 1, errors.New("missing .waypost.yaml, run waypost prepare --apply first")
	}
	r := routeAll(p, cases, time.Now().UTC())
	// Only a direct lookup with no assertions is a preview. Never copy incident
	// details to CI output, or let an advisory record influence a selection.
	if *from == "" && len(one.Expect)+len(one.Forbid) == 0 {
		r.Status = "PREVIEW"
		c := &r.Cases[0]
		log := decisions.ReadOutcomes(p.View)
		var notes []string
		c.Outcomes, c.OutcomesOmitted, notes = shownOutcomes(log, c.Paths, c.Components)
		c.NextRemedy = nextRemedy(p, log, c.Paths, c.Components)
		r.Warnings = append(r.Warnings, notes...)
	}
	if *brief {
		for i := range r.Cases {
			r.Cases[i].shorten()
		}
	}
	if *format == "json" {
		if err := writeJSON(w, r); err != nil {
			return 1, err
		}
	} else {
		r.render(w)
	}
	if r.Status == "FAIL" {
		return 1, nil
	}
	return 0, nil
}

func readRouteCases(repo, rel string) ([]routeCase, error) {
	raw, err := repopath.Read(repo, filepath.ToSlash(filepath.Clean(rel)), maxRouteFixture)
	if err != nil {
		return nil, fmt.Errorf("--from: %w", err)
	}
	var fixture struct {
		Cases []routeCase `yaml:"cases"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err := decoder.Decode(&fixture); err != nil {
		return nil, fmt.Errorf("--from %s: %w", rel, err)
	}
	if err := decoder.Decode(new(yaml.Node)); err != io.EOF {
		return nil, fmt.Errorf("--from %s must hold one YAML document", rel)
	}
	if n := len(fixture.Cases); n == 0 || n > maxRouteCases {
		return nil, fmt.Errorf("--from %s: expected cases with 1 to %d entries", rel, maxRouteCases)
	}
	for n, c := range fixture.Cases {
		// A case that asserts nothing always passes, which looks like coverage.
		if len(c.Expect)+len(c.Forbid) == 0 {
			return nil, fmt.Errorf("--from %s: case %d (%s) needs expect or forbid", rel, n+1, c.Name)
		}
	}
	return fixture.Cases, nil
}

func (c *routeCase) clean() error {
	if len(c.Paths) == 0 || len(c.Paths) > maxRoutePaths {
		return fmt.Errorf("case %q needs 1 to %d paths", c.Name, maxRoutePaths)
	}
	for n, rel := range c.Paths {
		rel = path.Clean(filepath.ToSlash(rel))
		if !repopath.Valid(rel) {
			return fmt.Errorf("path %q must be relative to the repository root", c.Paths[n])
		}
		c.Paths[n] = rel
	}
	return nil
}

func routeAll(p *project.Snapshot, cases []routeCase, now time.Time) routeReport {
	cfg := p.Config()
	governance, _ := agentgov.Inspect(p.View, cfg, p.Map, now)
	out := routeReport{SchemaVersion: "1", Status: "PASS"}
	warn := func(text string) {
		if !slices.Contains(out.Warnings, text) {
			out.Warnings = append(out.Warnings, text)
		}
	}
	if cfg.AgentsPolicy == nil {
		warn("agents_policy is not set, so waypost context --changed lists no automatic entries")
	}
	for _, f := range governance.Findings {
		if f.Code == "trigger_collision" && f.Advisory {
			warn(f.Subject + " " + f.Message)
		}
	}
	for _, c := range cases {
		components := p.Map.ImpactedByPaths(c.Paths).DirectComponents
		result := routeResult{routeCase: c, Components: append([]string{}, components...),
			Route: governance.Route(c.Paths, components, *cfg.GovernanceLimits().MaxAutoEntries)}
		selected := func(name string) bool {
			return slices.ContainsFunc(result.Selected, func(e agentgov.Entry) bool { return agentgov.Names(e.Category, e.ID, name) })
		}
		for _, name := range c.Expect {
			if selected(name) {
				continue
			}
			why := "no skill or agent has that id"
			for _, no := range result.Rejected {
				if agentgov.Names(no.Category, no.ID, name) {
					why = no.Reason + ", " + no.Detail
				}
			}
			result.Failures = append(result.Failures, fmt.Sprintf("expected %s, which was not selected: %s", name, why))
		}
		for _, name := range c.Forbid {
			if selected(name) {
				result.Failures = append(result.Failures, fmt.Sprintf("%s is forbidden here and was selected", name))
			} else if !governance.Defined(name) {
				warn(fmt.Sprintf("forbidden %s is no skill or agent here, so that case proves nothing", name))
			}
		}
		if len(result.Failures) > 0 {
			out.Status = "FAIL"
		}
		out.Cases = append(out.Cases, result)
	}
	return out
}

// Keep budget omissions and ineligible automatic entries visible. Rejection
// reasons have already been attached to failed expectations by routeAll.
func (c *routeResult) shorten() {
	n := len(c.Rejected)
	c.Rejected = slices.DeleteFunc(c.Rejected, func(r agentgov.Rejection) bool {
		return r.Reason == "on-demand" || r.Reason == "scope_miss"
	})
	c.RejectedOmitted = n - len(c.Rejected)
	for i := range c.Selected {
		e := &c.Selected[i]
		e.Paths, e.Components, e.Description = nil, nil, ""
	}
}

func (r routeReport) render(w io.Writer) {
	for n, c := range r.Cases {
		if n > 0 {
			fmt.Fprintln(w)
		}
		if c.Name != "" {
			fmt.Fprintln(w, safeText(c.Name, false))
		}
		fmt.Fprintf(w, "Paths %s · components %s\n", safeText(strings.Join(c.Paths, ", "), false), safeText(listOrNone(c.Components), false))
		for _, e := range c.Selected {
			fmt.Fprintf(w, "  selected  %s:%s %s\n", e.Category, e.ID, safeText(e.Path, false))
		}
		if len(c.Selected) == 0 {
			fmt.Fprintln(w, "  selected  (none)")
		}
		for _, no := range c.Rejected {
			fmt.Fprintf(w, "  left out  %s:%s %s, %s\n", no.Category, safeText(no.ID, false), no.Reason, safeText(no.Detail, false))
		}
		if c.RejectedOmitted > 0 {
			fmt.Fprintf(w, "  omitted   %d routine exclusions\n", c.RejectedOmitted)
		}
		for _, o := range c.Outcomes {
			fmt.Fprintf(w, "  Learned %s · %s\n", o.ID, safeText(outcomeLine(o), true))
		}
		if c.OutcomesOmitted > 0 {
			fmt.Fprintf(w, "  %d more matching outcomes. Narrow the paths or run waypost outcomes list --open.\n", c.OutcomesOmitted)
		}
		if c.NextRemedy != "" {
			fmt.Fprintln(w, "  Review", safeText(c.NextRemedy, true))
		}
		for _, failure := range c.Failures {
			fmt.Fprintln(w, "FAIL", safeText(failure, false))
		}
	}
	for _, warning := range r.Warnings {
		fmt.Fprintln(w, "WARN", safeText(warning, false))
	}
	if r.Status == "PREVIEW" {
		fmt.Fprintln(w, "Waypost skills route PREVIEW (no assertions). Use --expect or --forbid to test a route.")
		return
	}
	fmt.Fprintln(w, "Waypost skills route", r.Status)
}
