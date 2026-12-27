package verify

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/uiprovision"
)

// Preflight verdicts and static check states. They share no word with the
// receipt statuses, so a preflight cannot be read as a verification result.
const (
	PreflightClear      = "clear"
	PreflightBlocked    = "blocked"
	PreflightIncomplete = "incomplete"
	PreflightWarn       = "warn"
)

// unscannedInventory ends every failure that CI raises when a built-in check
// could not read all of its input.
const unscannedInventory = "could not be scanned completely"

// Preflight says what the CI base floor would refuse before it starts a project
// check, and which commands it would then run. It is not a receipt: it carries
// no authority, and no project check ran.
type Preflight struct {
	Kind                  string                 `json:"kind"`
	PreflightVersion      string                 `json:"preflight_version"`
	Verdict               string                 `json:"verdict"` // clear | blocked | incomplete
	ProjectChecksExecuted int                    `json:"project_checks_executed"`
	HeadSHA               string                 `json:"head_sha"`
	TargetSHA             string                 `json:"target_sha"`
	BaseSHA               string                 `json:"base_sha"` // the merge base
	Dirty                 bool                   `json:"dirty"`
	TargetAhead           int                    `json:"target_ahead"`
	FullRepoEscalated     bool                   `json:"full_repo_escalated"`
	Blockers              []string               `json:"blockers"`
	FloorFindings         []string               `json:"floor_findings"`
	Notes                 []string               `json:"notes"`
	StaticChecks          []PreflightStaticCheck `json:"static_checks"`
	CICommands            []PreflightCommand     `json:"ci_commands"`
	CompanionCommands     []PreflightCompanion   `json:"companion_commands"`
	UIContractFloor       string                 `json:"ui_contract_floor,omitempty"` // "unchecked" when a UI contract applies
}

// PreflightStaticCheck is the result of one built-in check.
type PreflightStaticCheck struct {
	ID       string `json:"id"`
	Status   string `json:"status"` // clear | warn | blocked
	Required bool   `json:"required"`
	Reason   string `json:"reason,omitempty"`
	Details  string `json:"details,omitempty"`
}

// PreflightCommand groups what CI would run for one check. A check has two runs
// when the base and the candidate define it differently.
type PreflightCommand struct {
	ID       string         `json:"id"`
	Modified bool           `json:"modified"`
	Runs     []PreflightRun `json:"runs"`
}

type PreflightRun struct {
	Source          string `json:"source"` // base | head | both
	Command         string `json:"command"`
	Workdir         string `json:"workdir,omitempty"`
	Required        bool   `json:"required"`
	RequiresBin     string `json:"requires_bin,omitempty"`
	TimeoutSeconds  int    `json:"timeout_seconds,omitempty"`
	Report          string `json:"report,omitempty"`
	FromBaseFloor   bool   `json:"from_base_floor"`
	SelectionReason string `json:"selection_reason"`
}

// PreflightCompanion is a command for the reader to run from the repository
// root. The preflight neither ran it nor knows its result. Args is exact.
// Command spells it for this system's shell, and is empty if that is unsafe.
type PreflightCompanion struct {
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
	Reason  string   `json:"reason"`
}

// RunPreflight judges the committed HEAD as CI would, up to the point where CI
// starts running commands. It never starts a project check or a provider, never
// provisions a tool, and leaves the work state and the preset cache alone.
func RunPreflight(repoDir string, opts Options) (*Preflight, error) {
	if opts.Base == "" {
		return nil, errors.New("preflight requires a base ref")
	}
	opts.Mode, opts.AllowBootstrap, opts.Providers = "ci", false, false
	v, err := newVerification(repoDir, opts)
	if err != nil {
		return nil, err
	}
	v.readOnly = true
	defer v.close()
	plan, err := v.prepare()
	if err != nil {
		return nil, err
	}
	v.recordPlan(plan)
	if len(v.rec.Policy.PreflightFailures) == 0 {
		v.checkWiring(plan)
	}
	return v.preview(plan), nil
}

func (v *verification) preview(plan changeplan.Plan) *Preflight {
	p := &Preflight{
		Kind: "waypost-floor-preflight", PreflightVersion: "1", Verdict: PreflightClear,
		HeadSHA: v.snap.HeadSHA, TargetSHA: v.snap.TargetSHA, BaseSHA: v.snap.BaseSHA, Dirty: v.snap.Dirty,
		FullRepoEscalated: plan.Full,
		Blockers:          append([]string{}, v.rec.Policy.PreflightFailures...),
		FloorFindings:     append([]string{}, v.rec.Policy.TamperingFindings...),
		StaticChecks:      []PreflightStaticCheck{},
		CICommands:        v.ciCommands(plan),
	}
	for _, c := range v.rec.Checks {
		item := PreflightStaticCheck{ID: c.ID, Status: PreflightClear, Required: c.Required, Reason: c.Reason, Details: c.OutputExcerpt}
		switch c.Status {
		case StatusWarn:
			item.Status = PreflightWarn
		case StatusFail:
			item.Status = PreflightBlocked
			p.Blockers = append(p.Blockers, c.ID+": "+c.Reason)
		}
		p.StaticChecks = append(p.StaticChecks, item)
	}
	lockProblems := slices.Concat(v.rec.Policy.LockMismatches, v.rec.Policy.AuthorizationEscalations)
	if v.rec.Policy.LockRequired {
		for _, problem := range lockProblems {
			p.Blockers = append(p.Blockers, "lock: "+problem)
		}
	}

	incomplete := v.unjudged()
	switch {
	case len(incomplete) > 0:
		p.Verdict = PreflightIncomplete
	case len(p.Blockers) > 0:
		p.Verdict = PreflightBlocked
	}
	p.Notes = append([]string{}, incomplete...)
	v.countTargetAhead(p)
	if !v.rec.Policy.LockRequired {
		p.Notes = append(p.Notes, "The policy does not require a frozen lock. A CI job that passes --frozen does; add --frozen here to match it.")
		for _, problem := range lockProblems {
			p.Notes = append(p.Notes, "lock: "+problem)
		}
	}
	if !v.rec.Policy.PolicyFloorEnforced && len(incomplete) == 0 {
		p.Notes = append(p.Notes, "The target enforces no base floor, so CI holds this change only to its own policy.")
	}
	if v.rec.Policy.LocalOverrideIgnored {
		p.Notes = append(p.Notes, config.LocalConfigFileName+" is ignored, as it is in CI.")
	}
	p.Notes = append(p.Notes, v.rec.Policy.EscalationReasons...)
	v.companions(p, plan)
	return p
}

// unjudged lists why the committed change could not be judged in full. Each one
// also fails CI or keeps it from seeing what is in the worktree now.
func (v *verification) unjudged() []string {
	var out []string
	switch {
	case !v.snap.IsGitRepo:
		out = append(out, "This is not a Git worktree, so there is no committed HEAD to judge.")
	case v.snap.MergeBaseError != "":
		out = append(out, "The change has no comparison range: "+v.snap.MergeBaseError)
	case !gitdiff.ValidSHA(v.snap.TargetSHA) || !gitdiff.ValidSHA(v.snap.BaseSHA):
		out = append(out, "The base ref could not be verified against a committed HEAD.")
	case v.selfBase:
		out = append(out, "The base already contains HEAD, so there is no change to judge.")
	case !v.complete:
		out = append(out, "The merge base could not be read, so the change cannot be attributed.")
	}
	if v.snap.Dirty {
		out = append(out, "The worktree has uncommitted changes. CI semantics can judge only the committed HEAD; commit or stash them and run this again.")
	}
	for _, failure := range v.rec.Policy.PreflightFailures {
		if strings.HasSuffix(failure, unscannedInventory) {
			out = append(out, failure)
		}
	}
	return out
}

func (v *verification) countTargetAhead(p *Preflight) {
	if !gitdiff.ValidSHA(p.HeadSHA) || !gitdiff.ValidSHA(p.TargetSHA) {
		return
	}
	raw, err := gitdiff.Git(v.repoDir, "rev-list", "--count", p.HeadSHA+".."+p.TargetSHA)
	if err == nil {
		p.TargetAhead, err = strconv.Atoi(strings.TrimSpace(string(raw)))
	}
	switch {
	case err != nil:
		p.Notes = append(p.Notes, "Could not count the target commits that HEAD lacks: "+err.Error())
	case p.TargetAhead > 0:
		p.Notes = append(p.Notes, fmt.Sprintf("The target has %d commit(s) that are not in HEAD. CI may test a synthetic merge of the two, which this preflight does not build. Update the branch to judge the merged tree.", p.TargetAhead))
	}
}

// ciCommands groups the selected checks by ID in plan order.
func (v *verification) ciCommands(plan changeplan.Plan) []PreflightCommand {
	out := []PreflightCommand{}
	index := make(map[string]int)
	for _, c := range plan.Checks {
		if !c.Selected {
			continue
		}
		result := checkResult(c, "full")
		i, seen := index[result.ID]
		if !seen {
			i = len(out)
			index[result.ID] = i
			out = append(out, PreflightCommand{ID: result.ID, Modified: v.redefined(result.ID)})
		}
		out[i].Runs = append(out[i].Runs, PreflightRun{
			Source: result.DefinitionSource, Command: result.Command, Workdir: result.Workdir, Required: result.Required,
			RequiresBin: c.Check.RequiresBin, TimeoutSeconds: c.Check.TimeoutSeconds, Report: c.Check.Report,
			FromBaseFloor: result.FromBaseFloor, SelectionReason: result.SelectionReason,
		})
	}
	return out
}

// redefined reports whether the target and HEAD both define a check and would
// execute it differently. It compares the fields that make the planner keep
// both definitions, and still answers when only one of them is selected.
func (v *verification) redefined(id string) bool {
	find := func(cfg *config.Config) *config.Check {
		if cfg != nil {
			for i := range cfg.Checks {
				if cfg.Checks[i].ID == id {
					return &cfg.Checks[i]
				}
			}
		}
		return nil
	}
	base, head := find(v.target.Config()), find(v.head.Config())
	return base != nil && head != nil && (base.Command != head.Command || base.Workdir != head.Workdir ||
		base.RequiresBin != head.RequiresBin || base.TimeoutSeconds != head.TimeoutSeconds || base.Report != head.Report)
}

// companions names the related gates that this preflight leaves to the reader.
func (v *verification) companions(p *Preflight, plan changeplan.Plan) {
	p.CompanionCommands = []PreflightCompanion{companion("The GitHub Action runs this as an earlier stage of its own.",
		"waypost", "sync", "--check", "--offline", "--ref", "HEAD")}
	type contract struct{ dir, file string }
	var contracts []contract
	var unread []string
	add := func(dir, file string) {
		if c := (contract{path.Clean(dir), path.Clean(file)}); !slices.Contains(contracts, c) {
			contracts = append(contracts, c)
		}
	}
	for _, c := range plan.Checks {
		if !c.Selected || !agentgov.IsUICheck(c.Check) {
			continue
		}
		if dir, file, ok := uiCheckContract(c.Check); ok {
			add(dir, file)
		} else if !slices.Contains(unread, c.Check.ID) {
			unread = append(unread, c.Check.ID)
		}
	}
	if v.headView != nil {
		var dirs []string
		for rel, file := range v.headView.Files {
			if file.Regular() && isUIContract(rel) && uiProjectPath(rel) {
				dirs = append(dirs, path.Dir(path.Dir(rel)))
			}
		}
		slices.Sort(dirs)
		for _, dir := range dirs {
			add(dir, agentgov.UIContractPath)
		}
	}
	if len(contracts) == 0 && len(unread) == 0 {
		return
	}
	p.UIContractFloor = "unchecked"
	if v.selfBase || v.snap.MergeBaseError != "" || !gitdiff.ValidSHA(p.BaseSHA) {
		p.Notes = append(p.Notes, "The UI contract floor needs a valid merge base before it can be checked, so no command is given for it.")
		return
	}
	for _, id := range unread {
		p.Notes = append(p.Notes, fmt.Sprintf("The command of UI check %q could not be read plainly, so its contract is unknown and no command is given for it. Run that UI check directly with WAYPOST_BASE_SHA=%s.", id, p.BaseSHA))
	}
	for _, c := range contracts {
		args := []string{uiprovision.Binary, "static", "--base-ref", p.BaseSHA}
		if c.dir != "." {
			args = append(args, "--dir", c.dir)
		}
		if c.file != agentgov.UIContractPath {
			args = append(args, "--contract", c.file)
		}
		p.CompanionCommands = append(p.CompanionCommands,
			companion("The UI tool compares its contract and baseline with the base itself. This preflight did not.", args...))
	}
}

func companion(reason string, args ...string) PreflightCompanion {
	command, ok := formatShellCommand(args, runtime.GOOS == "windows")
	if !ok {
		reason += " An argument has no safe spelling in this system's shell, so only the argument list is given."
	}
	return PreflightCompanion{Command: command, Args: args, Reason: reason}
}

// uiCheckContract finds the project folder, from the repository root, and the
// contract that a UI check reads. It reports false when it cannot tell, because
// a guess would point the reader at the wrong contract.
func uiCheckContract(check config.Check) (dir, contract string, ok bool) {
	dir, contract = ".", agentgov.UIContractPath
	args, ok := plainArgs(check.Command, runtime.GOOS == "windows")
	if !ok || len(args) < 2 || args[0] != uiprovision.Binary || !slices.Contains([]string{"static", "probe", "sync"}, args[1]) {
		return "", "", false
	}
	for i := 2; i < len(args); i++ {
		name, value, joined := strings.Cut(args[i], "=")
		switch name {
		case "--dir", "--contract", "--report", "--base-ref", "--format":
		default:
			continue
		}
		if !joined {
			if i++; i < len(args) {
				value = args[i]
			}
		}
		if value == "" || strings.HasPrefix(value, "-") {
			return "", "", false
		}
		switch name {
		case "--dir":
			dir = value
		case "--contract":
			contract = value
		}
	}
	if !path.IsAbs(dir) {
		dir = path.Join(check.Workdir, dir)
	}
	return dir, contract, true
}

var windowsPath = regexp.MustCompile(`(^|=)([A-Za-z]:|//)`)

// plainArgs splits a command that the platform shell reads simply. It refuses
// expansion, operators, escapes, Windows paths and, on Windows, single quotes.
func plainArgs(command string, windows bool) ([]string, bool) {
	if strings.ContainsAny(command, "\\$%`;|&<>\r\n") || (windows && strings.ContainsRune(command, '\'')) {
		return nil, false
	}
	var args []string
	var word strings.Builder
	var quote rune
	started := false
	for _, r := range command + " " {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(r)
		case r == '"' || r == '\'':
			quote, started = r, true
		case r == ' ' || r == '\t':
			if started {
				args = append(args, word.String())
				word.Reset()
				started = false
			}
		case !selectorToken.MatchString(string(r)):
			return nil, false
		default:
			word.WriteRune(r)
			started = true
		}
	}
	return args, quote == 0 && !slices.ContainsFunc(args, windowsPath.MatchString)
}

// formatShellCommand spells args for a POSIX shell or for cmd.exe. It reports
// false for a character that double quotes do not protect on Windows.
func formatShellCommand(args []string, windows bool) (string, bool) {
	words := make([]string, len(args))
	for i, arg := range args {
		switch {
		case selectorToken.MatchString(arg):
			words[i] = arg
		case !windows:
			words[i] = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
		case strings.ContainsAny(arg, "\"%!$`\\\r\n"):
			return "", false
		default:
			words[i] = `"` + arg + `"`
		}
	}
	return strings.Join(words, " "), true
}
