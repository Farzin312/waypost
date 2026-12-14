package cli

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/repowrite"
	"github.com/Farzin312/waypost/internal/spec"
	"github.com/Farzin312/waypost/internal/syncer"
	"github.com/Farzin312/waypost/internal/uiprovision"
	"github.com/Farzin312/waypost/internal/version"
)

// A plan is advice for the current phase, not proof of product readiness.
// Only --apply can invoke a companion or change files.
type preparation struct {
	Reuse      []spec.ReuseHint   `json:"reuse,omitempty"`
	Governance *governanceContext `json:"governance"`
	Tools      []string           `json:"tools"`
	CI         string             `json:"ci"`
	Drift      []string           `json:"drift,omitempty"`
	Phase      string             `json:"phase"`
	Preset     string             `json:"preset"`
	UI         bool               `json:"ui"`
	Story      bool               `json:"story"`
	Video      bool               `json:"video"`
	Episode    string             `json:"episode,omitempty"`
	Wired      bool               `json:"wired"`
	Applied    bool               `json:"applied"`
	Steps      []string           `json:"steps"`
	Warnings   []string           `json:"warnings,omitempty"`
}

func runPrepare(args []string, w io.Writer) error {
	f := flag.NewFlagSet("prepare", flag.ContinueOnError)
	dir := f.String("dir", ".", "repository root")
	apply := f.Bool("apply", false, "initialize missing policy and prepare the requested work")
	ui := f.String("ui", "auto", "auto, on before a UI manifest, or off to skip UI setup")
	story := f.Bool("story", false, "plan a narrative or interactive story")
	video := f.Bool("video", false, "prepare a video script and edit")
	episode := f.String("episode", "", "episode slug (implies --video)")
	ci := f.Bool("ci", false, "generate a starter workflow if absent")
	offline := f.Bool("offline", false, "use already available tools and policy only")
	format := f.String("format", "text", "text or json")
	if err := parseCommandFlags(f, args, w); err != nil {
		return err
	}
	if f.NArg() != 0 || !slices.Contains([]string{"auto", "on", "off"}, *ui) || !slices.Contains([]string{"text", "json"}, *format) {
		return errors.New("invalid prepare arguments")
	}
	if err := checkPreparationRoot(*dir); err != nil {
		return err
	}
	p, err := preflightSnapshot(*dir, !*apply || *offline)
	if err != nil {
		return err
	}
	plan := preparation{Phase: "new", Preset: choosePreset(p.View, p.Map), Story: *story || p.View.Files[storyPath].Regular()}
	packages, stack := agentgov.PreparationStack(p.View)
	if err := plan.selectVideo(p.View, *video || stack["Remotion"], *episode); err != nil {
		return err
	}
	plan.UI = *ui != "off" && (len(packages) > 0 || *ui == "on")
	if cfg := p.Config(); cfg != nil {
		plan.Phase = "existing"
		plan.Preset = cfg.Extends
		plan.Wired = slices.ContainsFunc(cfg.Checks, agentgov.IsUICheck)
		plan.UI = plan.UI || plan.Wired && *ui != "off"
		if slices.Contains(cfg.DisableChecks, agentgov.UIStaticCheckID) {
			if *ui == "on" {
				return errors.New("ui-static is disabled in policy. Review that opt-out before enabling UI")
			}
			plan.UI = false
			plan.Warnings = append(plan.Warnings, "UI setup disabled by project policy.")
		}
		if p.Lock == nil || !lockfile.VerifyParsed(p.Lock, p.LockDigest, p.Policy).Valid {
			if *apply {
				return errors.New("missing or stale lock. Review waypost sync before applying setup")
			}
			plan.Warnings = append(plan.Warnings, "Review waypost sync before applying setup. The lock is missing or stale.")
		}
	} else if plan.UI && plan.Preset != "polyglot-native" {
		plan.Preset = "app-ui"
	}
	plan.Reuse = preparationReuse(p)
	plan.steps(packages, stack)
	if *apply {
		if err := plan.apply(p, *offline, *ci, *ui); err != nil {
			return err
		}
		plan.Applied = true
		p, err = preflightSnapshot(*dir, *offline)
		if err != nil {
			return err
		}
		plan.Preset = p.Config().Extends
		plan.Wired = slices.ContainsFunc(p.Config().Checks, agentgov.IsUICheck)
	}
	if err := plan.inspect(p, *offline); err != nil {
		return err
	}
	if *format == "json" {
		return writeJSON(w, plan)
	}
	fmt.Fprintf(w, "Waypost preparation · %s · %s · UI %t · wired %t · story %t · video %t\n", plan.Phase, plan.Preset, plan.UI, plan.Wired, plan.Story, plan.Video)
	fmt.Fprintf(w, "GitHub CI %s · tools %s\n", plan.CI, listOrNone(plan.Tools))
	renderReuse(w, plan.Reuse, false)
	renderGovernanceContext(w, plan.Governance)
	if len(plan.Drift) > 0 {
		fmt.Fprintln(w, "Review", strings.Join(plan.Drift, ", "))
	}
	for i, step := range plan.Steps {
		fmt.Fprintf(w, "%d. %s\n", i+1, step)
	}
	for _, warning := range plan.Warnings {
		fmt.Fprintln(w, "WARN", warning)
	}
	if !*apply {
		fmt.Fprintln(w, "Plan only. Add --apply to set up missing files. Use --ci to request starter CI.")
	}
	return nil
}

func (r *preparation) steps(packages []agentgov.Package, stack map[string]bool) {
	add := func(s string) { r.Steps = append(r.Steps, s) }
	if r.Phase == "existing" {
		add("Resume with waypost context --changed. Reuse settled decisions and test only the new risk.")
	}
	if !r.Video || r.UI {
		add("Define success. Try the hardest case using the current framework before adding a dependency. Check version fit, maintenance and license.")
	}
	if strings.Contains(r.Preset, "polyglot-native") {
		add("Prove the native toolchain and runtime budget on the target device. For games, try a playable loop with one real asset.")
	}
	if r.UI {
		add("Map the journey, navigation and recovery in design/shape.md. Use relevant references to test the hardest interaction with realistic empty, dense and error states.")
		if slices.ContainsFunc(packages, func(pkg agentgov.Package) bool { return pkg.Game }) {
			add("Test input latency, frame budget and asset loading on target hardware. Check menus and HUD separately from the canvas.")
		}
		if r.Story {
			add("Use design/story.md to connect each action to a payoff. Test timing, reduced motion and silent playback.")
		}
		add("Prototype before wiring services. Review one full journey, then run waypost ui sync and waypost ui probe --url <running-app> --sheet <file.png>.")
	} else if r.Story && !r.Video {
		add("Use design/story.md to try the turning point and payoff with a fresh reader, listener or player.")
	}
	if stack["Postgres or Supabase"] {
		add("Use the existing Postgres or Supabase migrations and tests. Check access rules with an allowed and a denied request before changing the schema.")
	}
	if stack["Server"] {
		add("Exercise the existing server framework with one request, a denied request and a retry. Check the API contract and rollback path.")
	}
	if r.Video {
		if stack["Remotion"] {
			add("Use the installed Remotion version and render command. Render a short range around the hardest transition before the full composition.")
		}
		if r.Episode != "" {
			add("Use " + r.Episode + " for the viewer promise, timed script, picture and sound. Try the hardest seconds with scratch audio before production.")
		} else {
			add("Resume the intended episode in episodes/. Use --episode slug for a new script.")
		}
		add("Keep original media backed up outside Git. Edit in the existing timeline. Review a real cut for pacing, clarity, rights, captions and sound. Use waypost video check <file> for export metadata only.")
	}
	add("Reuse existing skills and checks. Vet additions with waypost skills vet and keep only measured gains. Run waypost doctor before building and waypost verify after changes.")
}

func (r *preparation) apply(p *project.Snapshot, offline, ci bool, ui string) error {
	repo := p.View.Repo
	files, err := r.briefs(repo)
	if err != nil {
		return err
	}
	_, pointers, err := planAgentsPointer(repo, true)
	if err != nil {
		return err
	}
	if p.Config() == nil {
		if r.UI {
			if err := initDesign(repo, offline, r.Story); err != nil {
				return err
			}
		}
		args := []string{"--dir", repo, "--ui", ui, "--offline"}
		if ci {
			args = append(args, "--ci")
		}
		var output bytes.Buffer
		if err := runInit(args, &output); err != nil {
			return err
		}
		for _, line := range strings.Split(output.String(), "\n") {
			if warning, ok := strings.CutPrefix(line, "  Warning: "); ok {
				r.Warnings = append(r.Warnings, warning)
			}
		}
	} else if r.UI {
		checks := p.Config().Checks
		// Keep custom and workspace checks in their own directories. Never
		// authorize an arbitrary package script discovered during preparation.
		if !r.Wired || slices.ContainsFunc(checks, func(c config.Check) bool {
			return c.RequiresBin == uiprovision.Binary && (c.Workdir == "" || c.Workdir == ".")
		}) {
			if !r.Wired {
				raw, err := repowrite.Read(repo, config.ConfigFileName)
				if err != nil {
					return err
				}
				if err := syncer.CheckUIEdit(raw, p.Config().Policy.TrustPaths); err != nil {
					return err
				}
				for _, pkg := range agentgov.UIPackages(p.View) {
					if strings.TrimSpace(pkg.Scripts["waypost:ui"]) != "" || pkg.Dir != "." && p.View.Files[pkg.Dir+"/"+agentgov.UIContractPath].Regular() {
						return errors.New("review the existing workspace UI contract or waypost:ui script with waypost sync before applying")
					}
				}
			}
			if err := initDesign(repo, offline, r.Story); err != nil {
				return err
			}
		} else {
			r.Warnings = append(r.Warnings, "Preserved custom UI checks. Run waypost ui init --with-design-docs in the appropriate workspace for a new brief.")
		}
		if !r.Wired {
			report, err := syncer.Run(repo, syncer.Options{Apply: true, UIOnly: true, Offline: offline})
			if err != nil {
				return err
			}
			if report.Pending() {
				return errors.New("UI setup incomplete. Review waypost sync")
			}
			p, err = preflightSnapshot(repo, offline)
			if err != nil {
				return err
			}
			r.Wired = slices.ContainsFunc(p.Config().Checks, agentgov.IsUICheck)
			if !r.Wired {
				return errors.New("missing UI check after setup. Review waypost sync")
			}
		}
	}
	if r.Phase == "existing" {
		if err := r.workflow(p, ci); err != nil {
			return err
		}
	}
	if r.Phase == "existing" {
		files = append(files, pointers...)
	}
	if len(files) > 0 {
		tx, close, err := repowrite.Acquire(repo)
		if err != nil {
			return err
		}
		defer close()
		return tx.Commit(files...)
	}
	return nil
}

// Refresh only an unmodified starter. Custom CI remains user-owned.
func (r *preparation) workflow(p *project.Snapshot, create bool) error {
	repo := p.View.Repo
	old, err := repowrite.Read(repo, starterWorkflowPath)
	if err != nil {
		return err
	}
	if old == nil && !create {
		return nil
	}
	checks := p.Config().Checks
	next := starterWorkflow(p.View, checks)
	if bytes.Equal(old, next) {
		return nil
	}
	if old != nil {
		without := slices.DeleteFunc(slices.Clone(checks), agentgov.IsUICheck)
		// The v0.6.0 starter has the same shape. Compare the entire
		// file with its release pin normalized. Leave a pin alone when
		// setup needs no other change.
		const source = "github.com/Farzin312/waypost/cmd/waypost@v"
		candidate := bytes.Replace(old, []byte(source+"0.6.0\n"), []byte(source+version.CLIVersion+"\n"), 1)
		if bytes.Equal(candidate, next) {
			return nil
		}
		if !matchesStarter(candidate, p.View, checks, without) {
			r.Warnings = append(r.Warnings, "Preserved custom or older CI. Check the Waypost pin and UI setup before verification.")
			return nil
		}
	}
	tx, close, err := repowrite.Acquire(repo)
	if err != nil {
		return err
	}
	defer close()
	return tx.Commit(repowrite.Mutation{Path: starterWorkflowPath, Old: old, New: next})
}

// Compare whole rendered files. A new manifest can change every installation
// step, even when the user has never edited their original workflow.
func matchesStarter(old []byte, view *repoview.View, checks, without []config.Check) bool {
	if bytes.Equal(old, starterWorkflow(view, without)) {
		return true
	}
	if view.GitDir != "" {
		store := repoview.NewStore(view.Repo)
		defer store.Close()
		refs := []string{"HEAD"}
		if last, err := gitdiff.Git(view.Repo, "rev-list", "-1", "HEAD", "--", starterWorkflowPath); err == nil {
			if sha := strings.TrimSpace(string(last)); gitdiff.ValidSHA(sha) && sha != view.SHA {
				refs = append(refs, sha)
			}
		}
		for _, ref := range refs {
			head, err := store.Commit(ref)
			if err != nil {
				continue
			}
			head.GitDir = view.GitDir
			if bytes.Equal(old, starterWorkflow(head, checks)) || bytes.Equal(old, starterWorkflow(head, without)) {
				return true
			}
		}
	}
	empty := &repoview.View{Repo: view.Repo, GitDir: view.GitDir}
	return bytes.Equal(old, starterWorkflow(empty, without)) || bytes.Equal(old, starterWorkflow(empty, checks))
}

// Project instructions belong to the chosen workspace. Do not turn a home
// directory into a global instruction file or fork an existing parent policy.
func checkPreparationRoot(dir string) error {
	root, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	if root == filepath.Dir(root) {
		return errors.New("prepare in a project directory, not a filesystem root")
	}
	if home, err := os.UserHomeDir(); err == nil {
		homeInfo, e1 := os.Stat(home)
		rootInfo, e2 := os.Stat(root)
		if e1 == nil && e2 == nil && os.SameFile(homeInfo, rootInfo) {
			return errors.New("choose a project directory under your home before preparing")
		}
	}
	for current := root; ; current = filepath.Dir(current) {
		if _, err := os.Lstat(filepath.Join(current, config.ConfigFileName)); err == nil {
			if current != root {
				return fmt.Errorf("parent project already uses Waypost. Run prepare --dir %q", current)
			}
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if _, err := os.Lstat(filepath.Join(current, ".git")); err == nil || current == filepath.Dir(current) {
			break
		}
	}
	return nil
}
