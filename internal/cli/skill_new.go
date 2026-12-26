package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repowrite"
	"github.com/Farzin312/waypost/internal/syncer"
	"gopkg.in/yaml.v3"
)

type newDefinition struct {
	dir, format, description string
	agent, mirror            bool
	apply, offline           bool
	dropWhen                 string
	draft                    agentgov.Draft
}

type newDefinitionReport struct {
	Status        string             `json:"status"` // DRY-RUN, CREATED or FAIL
	Category      string             `json:"category"`
	ID            string             `json:"id"`
	Path          string             `json:"path,omitempty"`
	Content       string             `json:"content,omitempty"`
	Registration  string             `json:"registration,omitempty"`
	Mirror        string             `json:"mirror,omitempty"`
	LockRefreshed bool               `json:"lock_refreshed"`
	Findings      []agentgov.Finding `json:"findings,omitempty"`
	Error         string             `json:"error,omitempty"`
}

// A definition without both clauses is chosen by guesswork.
var (
	useWhen  = regexp.MustCompile(`(?i)\buse[ \t]+when\b`)
	skipWhen = regexp.MustCompile(`(?i)\bskip[ \t]+when\b`)
)

func runSkillNew(args []string, w io.Writer) (int, error) {
	var o newDefinition
	d := &o.draft
	f := flag.NewFlagSet("skills new", flag.ContinueOnError)
	f.StringVar(&o.dir, "dir", ".", "repository root directory")
	f.StringVar(&o.format, "format", "text", "text or json")
	f.StringVar(&o.description, "description", "", "one line with Use when and Skip when, which decides when it is opened")
	f.BoolVar(&o.agent, "agent", false, "create an agent instead of a skill")
	f.StringVar(&d.Kind, "kind", "invariant", "invariant, or crutch for something a better model or tool will replace")
	f.StringVar(&d.ReviewAfter, "review-after", "", "UTC review date YYYY-MM-DD, required for a crutch")
	f.StringVar(&o.dropWhen, "drop-when", "", "what would let a crutch go")
	f.StringVar(&d.Purpose, "purpose", "context-isolation", "context-isolation or tool-restriction, for an agent")
	f.BoolVar(&d.ReadOnly, "read-only", false, "let an agent only read and search")
	f.StringVar(&d.Trigger, "trigger", "on-demand", "on-demand or auto")
	f.Func("paths", "file glob it applies to (repeatable)", collect(&d.Paths))
	f.Func("components", "component id it applies to (repeatable)", collect(&d.Components))
	f.BoolVar(&o.mirror, "claude-mirror", false, "add the relative link that Claude Code reads")
	f.BoolVar(&o.offline, "offline", false, "restrict remote presets to verified cache")
	f.BoolVar(&o.apply, "apply", false, "write the files (default is a preview)")
	if err := parseCommandFlags(f, args, w); err != nil {
		return 2, err
	}
	// Accept flags before and after the id.
	d.ID = f.Arg(0)
	if f.NArg() > 0 {
		if err := parseCommandFlags(f, f.Args()[1:], w); err != nil {
			return 2, err
		}
	}
	if d.ID == "" || f.NArg() != 0 || o.format != "text" && o.format != "json" {
		return 2, errors.New("expected one new definition id and --format text or json")
	}
	agentOnly := ""
	f.Visit(func(set *flag.Flag) {
		if set.Name == "purpose" || set.Name == "read-only" {
			agentOnly = "--" + set.Name
		}
	})
	if agentOnly != "" && !o.agent {
		return 2, errors.New(agentOnly + " needs --agent")
	}
	d.Category = "skill"
	if o.agent {
		d.Category = "agent"
	} else {
		d.Purpose = ""
	}
	if err := o.validate(time.Now().UTC()); err != nil {
		return 2, err
	}
	r, err := o.run()
	if err != nil {
		r.Status, r.Error = "FAIL", clip(err.Error(), 512)
	}
	if o.format == "json" {
		if err := writeJSON(w, r); err != nil {
			return 1, err
		}
	} else {
		r.render(w)
	}
	if err != nil {
		return 1, nil
	}
	return 0, nil
}

// collect returns a flag parser that adds each value once.
func collect(values *[]string) func(string) error {
	return func(value string) error {
		if value = strings.TrimSpace(value); value == "" {
			return errors.New("empty value")
		}
		if !slices.Contains(*values, value) {
			*values = append(*values, value)
		}
		return nil
	}
}

// validate checks what needs no repository.
func (o *newDefinition) validate(now time.Time) error {
	d := o.draft
	switch {
	case !config.ValidDefinitionID(d.ID):
		return errors.New("definition id must be a lowercase hyphenated slug of at most 64 characters")
	case d.Kind != "invariant" && d.Kind != "crutch":
		return errors.New("--kind must be invariant or crutch")
	case d.Trigger != "on-demand" && d.Trigger != "auto":
		return errors.New("--trigger must be on-demand or auto")
	case o.agent && d.Purpose != "context-isolation" && d.Purpose != "tool-restriction":
		return errors.New("--agent needs --purpose context-isolation or tool-restriction")
	case d.Kind == "crutch" && d.ReviewAfter == "":
		return errors.New("a crutch needs --review-after YYYY-MM-DD")
	case strings.ContainsAny(o.description+o.dropWhen, "\r\n"):
		return errors.New("--description and --drop-when take one line")
	case d.Trigger == "auto" && len(d.Paths)+len(d.Components) == 0:
		return errors.New("--trigger auto needs --paths or --components")
	case d.Trigger == "auto" && (!useWhen.MatchString(o.description) || !skipWhen.MatchString(o.description)):
		return errors.New("--trigger auto needs a --description with Use when and Skip when")
	}
	if d.ReviewAfter != "" {
		date, err := time.Parse(time.DateOnly, d.ReviewAfter)
		if err != nil {
			return errors.New("--review-after must be a date such as 2030-01-31")
		}
		if d.Kind == "crutch" && date.Format(time.DateOnly) < now.Format(time.DateOnly) {
			return errors.New("--review-after has already passed")
		}
	}
	for _, glob := range d.Paths {
		if err := repopath.ValidateGlob(glob); err != nil {
			return err
		}
	}
	return nil
}

func (o *newDefinition) run() (newDefinitionReport, error) {
	r := newDefinitionReport{Status: "DRY-RUN", Category: o.draft.Category, ID: o.draft.ID}
	var tx *repowrite.Transaction
	if o.apply {
		abs, err := filepath.Abs(o.dir)
		if err != nil {
			return r, err
		}
		var done func()
		if tx, done, err = repowrite.Acquire(abs); err != nil {
			return r, err
		}
		defer done()
	}
	p, err := preflightSnapshot(o.dir, o.offline)
	if err != nil {
		return r, err
	}
	if p.Policy == nil {
		return r, errors.New("missing .waypost.yaml, run waypost prepare --apply first")
	}
	text, err := o.scaffold()
	if err != nil {
		return r, err
	}
	o.draft.Text = text
	r.Path, r.Content = o.draft.Path(), string(text)
	if err := o.checkUnused(p); err != nil {
		return r, err
	}
	vet := agentgov.Scan(p.View).VetDraft(p.Config(), p.Map, o.draft, time.Now().UTC())
	r.Findings = vet.Findings
	if !useWhen.MatchString(o.description) && o.description != "" || !skipWhen.MatchString(o.description) && o.description != "" {
		r.Findings = append(r.Findings, agentgov.Finding{BaselineEntry: agentgov.BaselineEntry{Code: "trigger_bounds", Subject: o.draft.Category + ":" + o.draft.ID, Measure: 1},
			Message: "the description says neither or only one of Use when and Skip when, so an agent has to guess", Advisory: true})
	}
	if vet.Blocking > 0 || vet.Incomplete {
		return r, errors.New("the definition would break the project's own rules, see the findings")
	}
	edits, err := o.register(p, &r)
	if err != nil {
		return r, err
	}
	edits = append(edits, repowrite.Mutation{Path: r.Path, New: text})
	if o.mirror {
		link, err := o.mirrorEdit(p)
		if err != nil {
			return r, err
		}
		r.Mirror = link.Path + " -> " + string(link.New)
		edits = append(edits, link)
	}
	r.LockRefreshed = true
	if !o.apply {
		return r, nil
	}
	if err := tx.Commit(edits...); err != nil {
		return r, err
	}
	r.Status = "CREATED"
	return r, nil
}

// checkUnused refuses an id that a file or a registration already has. It looks
// at the disk too, because Git may ignore the file.
func (o *newDefinition) checkUnused(p *project.Snapshot) error {
	id, rel := o.draft.ID, o.draft.Path()
	old, err := repowrite.Read(p.View.Repo, rel)
	if err != nil {
		return err
	}
	if old != nil {
		return fmt.Errorf("%s already exists; improve it instead", rel)
	}
	cfg := p.Config()
	if o.agent && slices.ContainsFunc(cfg.Agents, func(a config.RepoAgent) bool { return a.ID == id }) ||
		!o.agent && slices.ContainsFunc(cfg.Skills, func(s config.SkillRef) bool { return s.ID == id }) {
		return fmt.Errorf("%s %q is already registered in the policy; use another id or retire it first", o.draft.Category, id)
	}
	return nil
}

func (o *newDefinition) register(p *project.Snapshot, r *newDefinitionReport) ([]repowrite.Mutation, error) {
	d := o.draft
	var entry any
	var edit func([]byte) ([]byte, error)
	if o.agent {
		agent := config.RepoAgent{ID: d.ID, Kind: d.Kind, Purpose: d.Purpose, ReadOnly: d.ReadOnly, ReviewAfter: d.ReviewAfter,
			Trigger: d.Trigger, Paths: d.Paths, Components: d.Components, DropWhen: o.dropWhen}
		entry, edit = agent, func(raw []byte) ([]byte, error) { return syncer.RegisterAgent(raw, agent) }
	} else {
		// No digest: the scaffold is there to be edited.
		skill := config.SkillRef{ID: d.ID, Source: "repo", Kind: d.Kind, ReviewAfter: d.ReviewAfter,
			Trigger: d.Trigger, Paths: d.Paths, Components: d.Components, DropWhen: o.dropWhen}
		entry, edit = skill, func(raw []byte) ([]byte, error) { return syncer.RegisterSkill(raw, skill) }
	}
	shown, err := yaml.Marshal(map[string]any{d.Category + "s": []any{entry}})
	if err != nil {
		return nil, err
	}
	r.Registration = string(shown)
	edits, _, err := editPolicy(p, o.offline, "creating a "+d.Category, func(raw []byte) ([]byte, bool, error) {
		next, err := edit(raw)
		return next, true, err
	})
	return edits, err
}

func (o *newDefinition) mirrorEdit(p *project.Snapshot) (repowrite.Mutation, error) {
	name := o.draft.ID
	if o.agent {
		name += ".md"
	}
	rel := path.Join(".claude", o.draft.Category+"s", name)
	if _, exists := p.View.Files[rel]; exists {
		return repowrite.Mutation{}, fmt.Errorf("%s already exists; remove it or leave out --claude-mirror", rel)
	}
	return repowrite.Mutation{Path: rel, New: []byte("../../.agents/" + o.draft.Category + "s/" + name), SkillMirror: true}, nil
}

// scaffold writes the smallest useful page. It has no references folder: a page
// that nothing names is never opened.
func (o *newDefinition) scaffold() ([]byte, error) {
	topic := strings.ReplaceAll(o.draft.ID, "-", " ")
	header := struct {
		Name        string    `yaml:"name"`
		Description string    `yaml:"description"`
		Tools       yaml.Node `yaml:"tools,omitempty"`
	}{Name: o.draft.ID, Description: strings.TrimSpace(o.description)}
	if header.Description == "" {
		header.Description = "Use when the task is about " + topic + ". Skip when a check or another skill already covers it."
	}
	if o.agent && (o.draft.ReadOnly || o.draft.Purpose == "tool-restriction") {
		header.Tools = yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
		for _, tool := range []string{"Read", "Grep", "Glob"} {
			header.Tools.Content = append(header.Tools.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: tool})
		}
	}
	raw, err := yaml.Marshal(header)
	if err != nil {
		return nil, err
	}
	title := strings.ToUpper(topic[:1]) + topic[1:]
	body := `## Steps

1. Say what to do first, and which file or command to use.
2. Say what usually goes wrong here, and what to do instead.

## Done when

- Name the test, check or output that proves it.
`
	if o.agent {
		body = `## Job

Say what this agent finds out or produces, from which files.

## Report

- Give the result first, then the evidence as file and line.
- Say what was not checked.
`
	}
	return []byte("---\n" + string(raw) + "---\n# " + title + "\n\n" + body), nil
}

func (r *newDefinitionReport) render(w io.Writer) {
	fmt.Fprintf(w, "%s %s %s\n", r.Status, r.Category, r.ID)
	for _, f := range r.Findings {
		status := "FAIL"
		if f.Advisory {
			status = "WARN"
		}
		fmt.Fprintf(w, "%s [%s] %s\n", status, f.Code, safeText(f.Message, true))
	}
	if r.Error != "" {
		fmt.Fprintln(w, safeText(r.Error, true))
		return
	}
	if r.Status == "CREATED" {
		fmt.Fprintln(w, "  wrote", r.Path)
	} else {
		fmt.Fprintf(w, "\n%s\n%s", r.Path, indent(r.Content))
	}
	fmt.Fprintf(w, "\n%s\n%s", config.ConfigFileName, indent(r.Registration))
	fmt.Fprintf(w, "\nRefreshes %s\n", lockfile.LockFileName)
	if r.Mirror != "" {
		fmt.Fprintln(w, "Links", r.Mirror)
	}
	if r.Status == "CREATED" {
		fmt.Fprintln(w, "Replace the scaffold text, then run waypost skills --check.")
	} else {
		fmt.Fprintln(w, "Preview only. Add --apply to create it.")
	}
}

func indent(text string) string {
	var out strings.Builder
	for line := range strings.Lines(text) {
		if strings.TrimSpace(line) != "" {
			out.WriteString("  ")
		}
		out.WriteString(line)
	}
	return out.String()
}
