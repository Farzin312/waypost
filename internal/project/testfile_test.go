package project

import "testing"

func TestFilesAreSortedIntoTestsAndProduction(t *testing.T) {
	for rel, want := range map[string]string{
		"api/a.go": "production", "api/a_test.go": "test", "web/a.vue": "production", "web/a.spec.ts": "test",
		"server/src/main/java/App.java": "production", "server/src/test/java/Helper.java": "test", "server/AppTest.java": "test", "app/LakeTests.swift": "test",
		"lib/lake_test.dart": "test", "spec/lake_spec.rb": "test", "lib/Latest.java": "production", "lib/Contest.kt": "production", "docs/sample.java": "", "notes.md": "",
	} {
		got := ""
		switch {
		case TestFile(rel):
			got = "test"
		case ProductionFile(rel):
			got = "production"
		}
		if got != want {
			t.Errorf("%s: %q, want %q", rel, got, want)
		}
	}
}
