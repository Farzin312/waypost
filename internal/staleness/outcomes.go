package staleness

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/repoview"
)

// remedyLadder orders what to repair first: a guard that is gone, then a failure
// that no machine stops, then the memory itself. Every command follows it.
var remedyLadder = []string{"outcome_remedy_missing", "outcome_regressed", "recurring_outcome", "outcome_scope_unmatched", "outcome_review_due", "outcome_bloat"}

// NextRemedy says what to do about a finding from Outcomes.
func NextRemedy(f decisions.Finding) string {
	switch f.Code {
	case "outcomes_unreadable":
		return "repair " + f.Path
	case "outcome_remedy_missing":
		return "restore the guard, or point remedy_ref in " + f.Path + " at what replaced it"
	case "outcome_regressed", "recurring_outcome":
		return "let a type, test or check catch it and close it with waypost outcomes close; if only judgement can, correct the skill line that allowed it"
	case "outcome_scope_unmatched":
		return "correct scope in " + f.Path + ", or close the outcome if that code is gone"
	}
	return "run: waypost outcomes list --open"
}

// Outcomes checks the recorded outcomes against each other, the policy and the
// tree, in the order of the ladder. All of it is advice.
func Outcomes(view *repoview.View, cfg *config.Config, log decisions.OutcomeLog, now time.Time) []decisions.Finding {
	out := append(log.Findings(now.UTC().Format(time.DateOnly)), outcomeReferences(view, cfg, log)...)
	slices.SortStableFunc(out, func(a, b decisions.Finding) int {
		return slices.Index(remedyLadder, a.Code) - slices.Index(remedyLadder, b.Code)
	})
	return out
}

func outcomeReferences(view *repoview.View, cfg *config.Config, log decisions.OutcomeLog) []decisions.Finding {
	if len(log.Outcomes) == 0 {
		return nil
	}
	var out []decisions.Finding
	refs := remedies{view: view, cfg: cfg, exists: decisions.LookupFiles(view), names: make(map[string]bool)}
	if cfg != nil {
		refs.names = activeGuards(cfg)
	}
	empty := !slices.ContainsFunc(view.Paths(), func(rel string) bool {
		return !strings.HasPrefix(rel, ".waypost") && rel != log.Path
	})
	for _, o := range log.Outcomes {
		if o.Status == "mechanized" || o.Status == "active" {
			for _, ref := range refs.missing(o) {
				out = append(out, decisions.Finding{Code: "outcome_remedy_missing", Path: log.Path, Subject: o.ID,
					Message: fmt.Sprintf("is %s through %q, which is no active check, rule, skill, agent or file here", o.Status, ref)})
			}
		}
		if !o.Live() || empty {
			continue
		}
		for _, scope := range o.Scope {
			if !refs.covers(scope) {
				out = append(out, decisions.Finding{Code: "outcome_scope_unmatched", Path: log.Path, Subject: o.ID,
					Message: fmt.Sprintf("has the scope %q, which matches no component or file, so nobody is reminded of it", scope)})
			}
		}
	}
	return out
}

// remedies resolves the references of outcomes.
type remedies struct {
	view       *repoview.View
	cfg        *config.Config
	names      map[string]bool
	exists     func(ref, dir string) bool
	components map[string]bool
}

var (
	remedyToken   = regexp.MustCompile(`^[A-Za-z0-9_.@*][^\s;()"']*$`)
	commitHash    = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
	issueNumber   = regexp.MustCompile(`#\d+$`)
	fileExtension = regexp.MustCompile(`^\.[A-Za-z][A-Za-z0-9]{0,9}$`)
	productNames  = []string{".js", ".io", ".ai", ".com", ".dev", ".net"} // Node.js is no file
)

// missing returns the parts of remedy_ref that clearly name something here that
// is gone. Prose, web addresses, issues and commits cannot be looked up, and a
// false alarm would teach people to ignore the true ones, so they are left alone.
func (r *remedies) missing(o decisions.Outcome) []string {
	var out []string
	for part := range strings.SplitSeq(o.RemedyRef, ",") {
		if ref := strings.Trim(strings.TrimSpace(part), "`"); ref != "" && r.gone(ref, o) {
			out = append(out, ref)
		}
	}
	return out
}

func (r *remedies) gone(ref string, o decisions.Outcome) bool {
	if !remedyToken.MatchString(ref) || strings.Contains(ref, "://") || commitHash.MatchString(ref) || issueNumber.MatchString(ref) || r.names[ref] {
		return false
	}
	if kind, id, ok := strings.Cut(ref, ":"); ok && !strings.HasPrefix(id, ":") {
		switch kind {
		case "check", "rule", "boundary", "retirement":
			return r.cfg != nil // otherwise names holds it
		case "skill", "agent":
			return !r.defined(kind, id)
		}
		return false
	}
	if r.exists(ref, path.Dir(decisions.OutcomesFile)) {
		return false
	}
	first, _, nested := strings.Cut(strings.TrimPrefix(ref, "./"), "/")
	file, _, _ := strings.Cut(ref, "#")
	file, _, _ = strings.Cut(file, "::")
	extension := path.Ext(file)
	named := fileExtension.MatchString(extension)
	switch {
	case nested:
		// A branch or another repository has a slash too.
		return named || r.exists(first, ".")
	case named:
		return !slices.Contains(productNames, strings.ToLower(extension))
	case !config.ValidDefinitionID(ref) || r.defined("skill", ref) || r.defined("agent", ref) || r.cfg == nil:
		return false
	case slices.Contains(r.cfg.DisableChecks, ref):
		return true
	}
	// One word can be prose. A hyphenated name beside such a kind is an ID.
	return strings.Contains(ref, "-") && o.RemedyKind != "none" && o.RemedyKind != "trial"
}

func (r *remedies) defined(kind, id string) bool {
	if kind == "agent" {
		return r.view.Files[config.CanonicalAgentsDir+"/"+id+".md"].Regular()
	}
	if r.view.Files[config.CanonicalSkillsDir+"/"+id+"/SKILL.md"].Regular() {
		return true
	}
	return r.cfg != nil && slices.ContainsFunc(r.cfg.Skills, func(s config.SkillRef) bool { return s.ID == id && s.Source != "repo" })
}

func (r *remedies) covers(scope string) bool {
	if scope == "." || r.exists(scope, ".") {
		return true
	}
	if strings.ContainsAny(scope, "/*?[") {
		return false
	}
	// Component IDs are few. They are listed on first use, because a manifest can
	// declare one that the policy does not name.
	if r.components == nil {
		r.components = make(map[string]bool)
		if r.cfg != nil {
			for _, c := range r.cfg.Components {
				r.components[c.ID] = true
			}
		}
		if cm, err := compmap.BuildWithOptions(r.view.Repo, r.cfg, nil, compmap.BuildOptions{View: r.view}); err == nil {
			for _, c := range cm.Components {
				r.components[c.ID] = true
			}
		}
	}
	return r.components[scope]
}
