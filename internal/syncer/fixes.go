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
	"github.com/Farzin312/waypost/internal/gitdiff"
)

const (
	untestedFixDays  = 30
	untestedFixCount = 8
)

var fixSubject = regexp.MustCompile(`(?i)^(?:fix|hotfix|bugfix|revert)\b`)

// inspectUntestedFixes names the components where repairs keep landing without a
// test, since nothing stops the same fault from coming back. Missing or shallow
// history gives no advice.
func (s *inspection) inspectUntestedFixes(cm *compmap.Map, now time.Time) {
	head := "HEAD"
	if s.view.Kind == "commit" {
		head = s.view.SHA
	}
	raw, err := gitdiff.Git(s.view.Repo, "-c", "core.quotepath=false", "log", "--since="+now.AddDate(0, 0, -untestedFixDays).Format(time.RFC3339),
		"--no-merges", "--relative", "--name-only", "--format=%x00%s", head, "--", ".")
	if err != nil {
		return
	}
	fixes, untested := make(map[string]int), make(map[string]int)
	for _, commit := range strings.Split(string(raw), "\x00") {
		subject, files, _ := strings.Cut(commit, "\n")
		if !fixSubject.MatchString(subject) {
			continue
		}
		touched, tested := make(map[string]bool), false
		for _, rel := range strings.Split(files, "\n") {
			if rel == "" || path.Ext(rel) == ".md" {
				continue
			}
			if testPath(rel) {
				tested = true
			} else if id := cm.PrimaryOwner(rel); id != "" {
				touched[id] = true
			}
		}
		for id := range touched {
			fixes[id]++
			if !tested {
				untested[id]++
			}
		}
	}
	ids := slices.DeleteFunc(sortedKeys(untested), func(id string) bool { return untested[id] < untestedFixCount })
	slices.SortStableFunc(ids, func(a, b string) int { return cmp.Compare(untested[b], untested[a]) })
	for _, id := range ids[:min(2, len(ids))] {
		s.add("untested_fixes", id, fmt.Sprintf("%d of %d fixes to component %q in %d days changed no test", untested[id], fixes[id], id, untestedFixDays),
			"look for a shared cause, then prevent it with a type, test or check, or with a skill when it takes judgement")
	}
}

func testPath(rel string) bool {
	name := strings.ToLower(path.Base(rel))
	return strings.Contains(name, ".test.") || strings.Contains(name, ".spec.") || strings.Contains(name, "_test.") || strings.HasPrefix(name, "test_") || strings.HasPrefix(name, "test-") ||
		slices.ContainsFunc(strings.Split(path.Dir(rel), "/"), func(dir string) bool {
			return dir == "tests" || dir == "test" || dir == "__tests__" || dir == "Tests" || dir == "e2e"
		})
}
