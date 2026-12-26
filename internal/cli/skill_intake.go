package cli

import (
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/remote"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repowrite"
	"github.com/Farzin312/waypost/internal/syncer"
)

type intakeOptions struct {
	dir, format, source                       string
	install, offline, mirror, register, force bool
	skill                                     config.SkillRef
}

type intakeReport struct {
	Status    string             `json:"status"`
	ID        string             `json:"id,omitempty"`
	SHA256    string             `json:"sha256,omitempty"`
	Findings  []agentgov.Finding `json:"findings,omitempty"`
	Error     string             `json:"error,omitempty"`
	Installed string             `json:"installed,omitempty"`
	Forced    bool               `json:"forced,omitempty"`
}

func runSkillIntake(args []string, w io.Writer) (int, error) {
	o := intakeOptions{skill: config.SkillRef{Source: "repo", Kind: "invariant", Trigger: "on-demand"}}
	f := flag.NewFlagSet("skills "+args[0], flag.ContinueOnError)
	f.StringVar(&o.dir, "dir", ".", "repository root directory")
	f.StringVar(&o.format, "format", "text", "text or json")
	f.BoolVar(&o.offline, "offline", false, "disable network access")
	if args[0] == "fetch" {
		f.BoolVar(&o.install, "apply", true, "install after vetting (--apply=false for preview)")
		f.StringVar(&o.skill.ID, "id", "", "canonical slug (defaults to frontmatter name)")
		f.StringVar(&o.skill.Kind, "kind", "invariant", "invariant or crutch")
		f.StringVar(&o.skill.ReviewAfter, "review-after", "", "UTC review date YYYY-MM-DD")
		f.StringVar(&o.skill.DropWhen, "drop-when", "", "what would let a crutch go")
		f.StringVar(&o.skill.Trigger, "trigger", "on-demand", "on-demand or auto")
		f.BoolVar(&o.mirror, "claude-mirror", false, "create a relative Claude skill symlink")
		f.BoolVar(&o.register, "register", false, "register the skill and refresh the frozen lock")
		f.BoolVar(&o.force, "force", false, "allow replacement or blocking vet findings")
	}
	// Accept both command-first examples and the Go flag convention.
	rest := args[1:]
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		rest = append(slices.Clone(rest[1:]), rest[0])
	}
	if err := parseCommandFlags(f, rest, w); err != nil {
		return 2, err
	}
	if f.NArg() != 1 || o.format != "text" && o.format != "json" || o.skill.ID != "" && !config.ValidDefinitionID(o.skill.ID) ||
		o.skill.Kind != "invariant" && o.skill.Kind != "crutch" || o.skill.Trigger != "auto" && o.skill.Trigger != "on-demand" {
		return 2, fmt.Errorf("invalid %s arguments, see --help", f.Name())
	}
	o.source = f.Arg(0)
	if o.skill.ReviewAfter != "" {
		if _, err := time.Parse(time.DateOnly, o.skill.ReviewAfter); err != nil {
			return 2, err
		}
	}
	var r intakeReport
	err := o.intake(&r, args[0] == "fetch")
	if err != nil {
		r.Status = "FAIL"
		r.Error = clip(err.Error(), 512)
	}
	if o.format == "json" {
		if err := writeJSON(w, r); err != nil {
			return 1, err
		}
	} else {
		fmt.Fprintf(w, "%s %s", r.Status, safeText(r.ID, false))
		if r.SHA256 != "" {
			fmt.Fprintf(w, " sha256 %s", r.SHA256)
		}
		fmt.Fprintln(w)
		for _, finding := range r.Findings {
			fmt.Fprintf(w, "[%s] %s\n", finding.Code, safeText(finding.Message, false))
		}
		if r.Error != "" {
			fmt.Fprintln(w, r.Error)
		}
		if r.Installed != "" {
			fmt.Fprintln(w, "Installed", r.Installed)
		}
	}
	if err != nil || r.Status == "FAIL" && !r.Forced {
		return 1, nil
	}
	return 0, nil
}

const skillBytes = 512 << 10

var githubSkill = regexp.MustCompile(`^github:([a-zA-Z0-9_-]+/[a-zA-Z0-9_.-]+)/([^@]+)@([a-fA-F0-9]{40})$`)

type skillReader func(rel string, limit int) ([]byte, error)

func (o *intakeOptions) reader(fetch bool) (skillReader, bool, error) {
	if fetch || strings.HasPrefix(o.source, "github:") {
		m := githubSkill.FindStringSubmatch(o.source)
		if m == nil || !repopath.Valid(m[1]) || !repopath.Valid(m[2]) || path.Base(m[2]) != "SKILL.md" {
			return nil, false, errors.New("expected github:owner/repo/path/SKILL.md@<40-hex-commit-sha>")
		}
		if o.offline {
			return nil, false, errors.New("offline intake requires a local skill")
		}
		o.skill.Version = m[1] + "@" + m[3][:12]
		return func(rel string, limit int) ([]byte, error) {
			return remote.ReadPinnedFile("github:"+m[1]+"/"+path.Join(path.Dir(m[2]), rel)+"@"+m[3], limit)
		}, false, nil
	}
	info, err := os.Lstat(o.source)
	if err != nil {
		return nil, false, err
	}
	root, file := o.source, "SKILL.md"
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return nil, false, errors.New("candidate must be a regular Markdown file or skill directory")
		}
		root, file = filepath.Dir(o.source), filepath.Base(o.source)
	}
	scripts := false
	for _, dir := range []string{"scripts", "hooks", ".hooks"} {
		if _, err := os.Lstat(filepath.Join(root, dir)); err == nil {
			scripts = true
		}
	}
	return func(rel string, limit int) ([]byte, error) {
		if rel == "SKILL.md" {
			rel = file
		}
		return repopath.Read(root, rel, limit)
	}, scripts, nil
}

func (o *intakeOptions) intake(r *intakeReport, fetch bool) error {
	read, scripts, err := o.reader(fetch)
	if err != nil {
		return err
	}
	raw, err := read("SKILL.md", skillBytes)
	if err != nil {
		return err
	}
	r.SHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
	refs, err := agentgov.SkillReferences(raw)
	if err != nil {
		return err
	}
	if len(refs) >= 8 {
		return errors.New("skill exceeds eight files including SKILL.md")
	}
	files := map[string][]byte{"SKILL.md": raw}
	remaining := skillBytes - len(raw)
	for _, rel := range refs {
		data, err := read(rel, remaining)
		if err != nil {
			return fmt.Errorf("read %q: %w", rel, err)
		}
		files[rel] = data
		remaining -= len(data)
	}
	for rel, data := range files {
		if !utf8.Valid(data) || slices.Contains(data, byte(0)) || strings.HasPrefix(string(data), "#!") {
			return fmt.Errorf("%q must be non-executable UTF-8 Markdown", rel)
		}
	}
	if o.skill.ID != "" {
		files["SKILL.md"], err = agentgov.WithSkillID(raw, o.skill.ID)
		if err != nil {
			return err
		}
		if len(files["SKILL.md"]) > remaining+len(raw) {
			return errors.New("renamed skill exceeds 512 KiB")
		}
	}
	p, err := preflightSnapshot(o.dir, o.offline)
	if err != nil {
		return err
	}
	skill, vet := agentgov.Scan(p.View).VetSkill(p.Config(), o.skill, files, scripts, time.Now())
	r.ID, r.SHA256, r.Findings = skill.ID, skill.SHA256, vet.Findings
	r.Status = "PASS"
	if len(vet.Findings) > 0 {
		r.Status = "WARN"
	}
	if vet.Blocking > 0 || vet.Incomplete {
		r.Status = "FAIL"
	}
	if !o.install || r.Status == "FAIL" && !o.force {
		return nil
	}
	if !config.ValidDefinitionID(skill.ID) {
		return errors.New("a valid skill id is required")
	}
	if err := o.publish(p, skill, files); err != nil {
		return err
	}
	r.Installed = path.Join(config.CanonicalSkillsDir, skill.ID)
	r.Forced = r.Status == "FAIL"
	return nil
}

func (o *intakeOptions) publish(p *project.Snapshot, skill config.SkillRef, files map[string][]byte) error {
	repo := p.View.Repo
	tx, close, err := repowrite.Acquire(repo)
	if err != nil {
		return err
	}
	defer close()
	var edits []repowrite.Mutation
	for _, rel := range slices.Sorted(maps.Keys(files)) {
		dest := path.Join(config.CanonicalSkillsDir, skill.ID, rel)
		old, err := repowrite.Read(repo, dest)
		if err != nil {
			return err
		}
		if old != nil && !o.force {
			return fmt.Errorf("%s already exists", dest)
		}
		if old != nil {
			info, err := os.Lstat(filepath.Join(repo, dest))
			if err != nil || info.Mode().Perm()&0o111 != 0 {
				return fmt.Errorf("refusing executable destination %q", dest)
			}
		}
		edits = append(edits, repowrite.Mutation{Path: dest, Old: old, New: files[rel]})
	}
	if o.mirror {
		rel, target := ".claude/skills/"+skill.ID, "../../.agents/skills/"+skill.ID
		existing, link, err := p.View.ReadLink(rel)
		if err != nil {
			return err
		}
		if !link || existing != target {
			edits = append(edits, repowrite.Mutation{Path: rel, New: []byte(target), SkillMirror: true})
		}
	}
	if o.register {
		policy, err := registerSkill(p, skill, o.offline)
		if err != nil {
			return err
		}
		edits = append(edits, policy...)
	}
	return tx.Commit(edits...)
}

func registerSkill(p *project.Snapshot, skill config.SkillRef, offline bool) ([]repowrite.Mutation, error) {
	if p.Policy == nil {
		return nil, errors.New("--register requires .waypost.yaml")
	}
	edits, _, err := editPolicy(p, offline, "registering a skill", func(raw []byte) ([]byte, bool, error) {
		next, err := syncer.RegisterSkill(raw, skill)
		return next, true, err
	})
	return edits, err
}

// editPolicy plans a registration change with a matching lock and returns the
// resulting effective config. It refuses a stale snapshot, an invalid lock and
// any newly granted authorization. An edit that changes nothing plans nothing.
func editPolicy(p *project.Snapshot, offline bool, action string, edit func([]byte) ([]byte, bool, error)) ([]repowrite.Mutation, *config.Config, error) {
	old, err := repowrite.Read(p.View.Repo, config.ConfigFileName)
	if err != nil {
		return nil, nil, err
	}
	lock, err := repowrite.Read(p.View.Repo, lockfile.LockFileName)
	if err != nil {
		return nil, nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(old)) != p.Policy.RawRootSHA256 ||
		(lock != nil && fmt.Sprintf("%x", sha256.Sum256(lock)) != p.LockDigest) || (lock == nil && p.Lock != nil) {
		return nil, nil, fmt.Errorf("policy changed before %s", action)
	}
	next, changed, err := edit(old)
	if err != nil {
		return nil, nil, err
	}
	if !changed {
		return nil, p.Config(), nil
	}
	if p.Lock != nil && !lockfile.VerifyParsed(p.Lock, p.LockDigest, p.Policy).Valid {
		return nil, nil, fmt.Errorf("repair the existing lock before %s", action)
	}
	resolved, err := config.Load(p.View.Repo, config.LoadOptions{Mode: "ci", ReadOnly: true, Offline: offline, RequirePinnedRemote: true,
		PinnedBuiltins: lockfile.PinnedBuiltins(p.Lock), PinnedRemoteSHAs: lockfile.PinnedRemoteSHAs(p.Lock), HasRootBytes: true, OverrideRootRaw: next})
	if err != nil {
		return nil, nil, err
	}
	previous := p.Lock
	if previous == nil {
		previous = &lockfile.Lockfile{}
	}
	if len(lockfile.VerifyParsed(previous, p.LockDigest, resolved).AuthorizationEscalation) > 0 {
		return nil, nil, fmt.Errorf("review authorization changes with waypost upgrade before %s", action)
	}
	generated, err := lockfile.Marshal(lockfile.Generate(resolved))
	if err != nil {
		return nil, nil, err
	}
	return []repowrite.Mutation{{Path: config.ConfigFileName, Old: old, New: next}, {Path: lockfile.LockFileName, Old: lock, New: generated}}, &resolved.Effective, nil
}
