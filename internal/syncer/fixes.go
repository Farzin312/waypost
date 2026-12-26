package syncer

import (
	"cmp"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
)

const (
	untestedFixDays  = 30
	untestedFixCount = 8

	guidanceChurnCount = 5
)

var fixSubject = regexp.MustCompile(`(?i)^(?:fix|hotfix|bugfix|revert)\b`)

type commit struct {
	subject string
	files   []string
}

// recentCommits lists what each commit of the window changed, or nothing when
// the history is missing or shallow.
func (s *inspection) recentCommits(now time.Time) []commit {
	head := "HEAD"
	if s.view.Kind == "commit" {
		head = s.view.SHA
	}
	raw, err := gitdiff.Git(s.view.Repo, "-c", "core.quotepath=false", "log", "--since="+now.AddDate(0, 0, -untestedFixDays).Format(time.RFC3339),
		"--no-merges", "--relative", "--name-only", "--format=%x00%s", head, "--", ".")
	if err != nil {
		return nil
	}
	var out []commit
	for _, entry := range strings.Split(string(raw), "\x00") {
		subject, files, _ := strings.Cut(entry, "\n")
		if names := strings.FieldsFunc(files, func(c rune) bool { return c == '\n' }); len(names) > 0 {
			out = append(out, commit{subject, names})
		}
	}
	return out
}

// inspectUntestedFixes names the components where repairs keep landing without a
// test, since nothing stops the same fault from coming back.
func (s *inspection) inspectUntestedFixes(commits []commit, cm *compmap.Map) {
	fixes, untested := make(map[string]int), make(map[string]int)
	for _, c := range commits {
		if !fixSubject.MatchString(c.subject) {
			continue
		}
		touched, tested := make(map[string]bool), make(map[string]bool)
		for _, rel := range c.files {
			if path.Ext(rel) == ".md" {
				continue
			}
			if testPath(rel) {
				for _, id := range cm.OwnersOf(rel) {
					tested[id] = true // a test protects the components that own it, and no other
				}
			} else if id := cm.PrimaryOwner(rel); id != "" {
				touched[id] = true
			}
		}
		for id := range touched {
			fixes[id]++
			if !tested[id] {
				untested[id]++
			}
		}
	}
	for _, id := range most(untested, untestedFixCount) {
		s.add("untested_fixes", id, fmt.Sprintf("%d of %d fixes to component %q in %d days changed no test", untested[id], fixes[id], id, untestedFixDays),
			"look for a shared cause, then prevent it with a type, test or check, or with a skill when it takes judgement")
	}
}

// inspectGuidanceChurn names the pages that people keep rewording while nothing
// that a machine runs changes with them.
func (s *inspection) inspectGuidanceChurn(commits []commit) {
	edits, proven := make(map[string]int), make(map[string]bool)
	for _, c := range commits {
		checked := slices.ContainsFunc(c.files, func(rel string) bool { return rel == config.ConfigFileName || testPath(rel) })
		for _, rel := range c.files {
			if config.IsInstructions(rel) || strings.HasPrefix(rel, ".agents/") && path.Ext(rel) == ".md" {
				edits[rel]++
				proven[rel] = proven[rel] || checked
			}
		}
	}
	for rel := range proven {
		if _, exists := s.view.Files[rel]; proven[rel] || !exists {
			delete(edits, rel)
		}
	}
	for _, rel := range most(edits, guidanceChurnCount) {
		s.add("guidance_churn", rel, fmt.Sprintf("%s changed in %d commits in %d days, and none of them changed a test, a check or %s", rel, edits[rel], untestedFixDays, config.ConfigFileName),
			"let a check own the rule that keeps changing, or cut the page back to what holds")
	}
}

// most returns the two highest counts that reach least.
func most(counts map[string]int, least int) []string {
	ids := slices.DeleteFunc(sortedKeys(counts), func(id string) bool { return counts[id] < least })
	slices.SortStableFunc(ids, func(a, b string) int { return cmp.Compare(counts[b], counts[a]) })
	return ids[:min(2, len(ids))]
}

// checkName matches the usual names of tests and checks in any language, such as
// lake_test.cpp, lake-check.py, test_lake.py and page.spec.ts.
var checkName = regexp.MustCompile(`(?:[._-](?:tests?|spec|check)\.|^tests?[_-]|^check\.)`)

func testPath(rel string) bool {
	if path.Ext(rel) == ".md" {
		return false // a page about a check is not one
	}
	return checkName.MatchString(strings.ToLower(path.Base(rel))) ||
		slices.ContainsFunc(strings.Split(path.Dir(rel), "/"), func(dir string) bool {
			return dir == "tests" || dir == "test" || dir == "__tests__" || dir == "Tests" || dir == "e2e"
		})
}
