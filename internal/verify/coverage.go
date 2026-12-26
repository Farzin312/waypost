package verify

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/archgraph"
	"github.com/Farzin312/waypost/internal/project"
)

const maxNamedGaps = 8

// boundaryGap explains which governed components a scan could not fully read. Finding no
// violation there proves nothing, so the check must not pass in silence.
func boundaryGap(target, head *project.Snapshot, baseReport, headReport *archgraph.Report) string {
	var ids, languages []string
	collect := func(report *archgraph.Report, owned []string) {
		if report == nil || len(owned) == 0 {
			return
		}
		ids = append(ids, owned...)
		languages = append(languages, report.UnparsedLanguages...)
	}
	if baseReport != nil {
		collect(baseReport, baseReport.Unjudged(architectureFloorMap(target, head), baseBoundariesForFloor(target, head)))
	}
	if headReport != nil {
		collect(headReport, headReport.Unjudged(head.Map, head.Boundaries()))
	}
	if len(ids) == 0 {
		return ""
	}
	slices.Sort(ids)
	slices.Sort(languages)
	ids, languages = slices.Compact(ids), slices.Compact(languages)
	more := ""
	if n := len(ids) - maxNamedGaps; n > 0 {
		ids, more = ids[:maxNamedGaps], fmt.Sprintf(" and %d more", n)
	}
	return fmt.Sprintf("boundaries of %s%s are unchecked because Waypost cannot parse %s; check them with that language's own tools",
		strings.Join(ids, ", "), more, strings.Join(languages, ", "))
}
