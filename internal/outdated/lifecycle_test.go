package outdated

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/Farzin312/waypost/internal/config"
)

func TestReviewWindowAndSupersededDefinitions(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	writeFixture(t, dir, config.ConfigFileName, `schema_version: '1'
rules:
  - {id: last-day, kind: crutch, summary: Review, review_after: '2025-04-15'}
  - {id: later, kind: crutch, summary: Review, review_after: '2025-04-16'}
  - {id: lasting, kind: invariant, summary: Keep, review_after: '2025-04-05'}
skills:
  - {id: soon, source: repo, kind: crutch, review_after: '2025-04-08', superseded_by: ['check:optional', 'check:absent', 'boundary:missing']}
  - {id: guarded, source: repo, kind: invariant, superseded_by: ['check:absent', 'check:guard', 'boundary:api']}
agents:
  - {id: critic, kind: invariant, purpose: context-isolation, superseded_by: ['boundary:api']}
checks:
  - {id: guard, command: 'echo guard'}
  - {id: optional, command: 'echo maybe', required: false}
components: [{id: web, root: web}]
boundaries:
  enabled: true
  rules: [{id: api, from: web, allow_depends_on: []}]
`)
	// This is still April 1 in UTC.
	now := time.Date(2025, time.April, 2, 1, 0, 0, 0, time.FixedZone("east", 5*60*60))
	report, err := inspect(dir, true, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Crutch{{"rule", "last-day", "2025-04-15"}, {"skill", "soon", "2025-04-08"}}; !slices.Equal(report.ExpiringCrutches, want) || len(report.ExpiredCrutches) != 0 {
		t.Errorf("expiring %+v, expired %+v", report.ExpiringCrutches, report.ExpiredCrutches)
	}
	want := []SupersededDefinition{{"skill", "guarded", []string{"check:guard", "boundary:api"}}, {"agent", "critic", []string{"boundary:api"}}}
	if !reflect.DeepEqual(report.SupersededDefinitions, want) {
		t.Errorf("superseded %+v", report.SupersededDefinitions)
	}
}
