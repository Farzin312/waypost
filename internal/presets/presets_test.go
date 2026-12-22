package presets

import (
	"strings"
	"testing"
)

// Installed locks pin these digests. A released preset never changes.
var releasedSHA256 = map[string]string{
	"builtin:app-ts@1.0.0":          "dd7e7093a8522c523de8a89ab29cef926b24cde97ae7d84f8c6514fed983d4fb",
	"builtin:app-ts@1.1.0":          "e94d68eea5725b43d6b14730c9e5f988a46781baf3cde010c0c2ee2f7cf1dfe9",
	"builtin:app-ts@1.2.0":          "9be7f35aa01f92ecb440028365327485a85bafdbf20167ae236085d7b7c7e5c2",
	"builtin:app-ts@1.3.0":          "a11021d123464b7b6fd238ba1c3d6afab622e9c23686802ec9d6018625e47c29",
	"builtin:app-ts@1.4.0":          "52b1845702ec53ea975ac2c40aaf796da2e5bc29171c02b986da97e91ce818fb",
	"builtin:app-ui@1.2.0":          "3e0a4ea6336cbc12472a5621c75d41d5087e2e624bca1cc2131e3a7f15b3c5ed",
	"builtin:app-ui@1.3.0":          "ed442b8272f19d7f2df3227505e58d313f560d21f26f3b9053ebe58dcf565170",
	"builtin:app-ui@1.4.0":          "7a85b241c0f499e596c71850131c4623fbb14b96f9034b676e1528c3e8876e76",
	"builtin:base@1.0.0":            "bea6c9e841864f66a22aca5675497df75f6a98c82ff07bb753f045abb376c333",
	"builtin:base@1.1.0":            "1f6b643b4d68710908e839144300d678ea0c78d2edf51b7a99979ea1c7d87a45",
	"builtin:base@1.2.0":            "f705e51f52bbe82b3974fdff65456e8594daf9cf41758a231c547aa04149467d",
	"builtin:base@1.3.0":            "df2464960ed0eadcc910e48ada0d51404be9cd9462dc4fb2c3472ab8aca7b174",
	"builtin:base@1.4.0":            "be477ed6b40b31718b32bf650b47e311a978b31bf2768bbaea6ada09b3a722fa",
	"builtin:polyglot-native@1.0.0": "ea2c2c6b8da01a7d24e0018ba4ba280dfbc88fe7d306b8d6b690e000d427b2f9",
	"builtin:polyglot-native@1.1.0": "79620eac350c3b37917b09fb257daeac07327aadb4c19cf57c71296a9c720401",
	"builtin:polyglot-native@1.2.0": "0e659769033a795d269dd4ca5f34f5edfd6cd229ab95366fefcc3f9bb1994ee1",
	"builtin:polyglot-native@1.3.0": "33455f581e97cdea1e834c6f58e0c33967643ecd85eae6edb5e784246713e871",
	"builtin:polyglot-native@1.4.0": "fecbeffa72bec24e09daf01fc2081d1c542a2512b2265e15d20f01b2993937bd",
}

func TestReleasedPresetsAreImmutable(t *testing.T) {
	for name, versions := range catalog {
		for version := range versions {
			ref := "builtin:" + name + "@" + version
			if _, pinned := releasedSHA256[ref]; !pinned && version != LatestVersion {
				t.Errorf("%s has no pinned digest", ref)
			}
		}
	}
	for ref, want := range releasedSHA256 {
		got, err := Resolve(ref)
		if err != nil || got.SHA256 != want {
			t.Errorf("%s changed: %+v, %v", ref, got, err)
		}
	}
}

func TestPresetReleasesOnlyAddTheirRule(t *testing.T) {
	for _, release := range []struct {
		from, to, rule string
		reworded       [2]string // the one line of base that changed on purpose
	}{
		{from: "1.3.0", to: "1.4.0", rule: "consequential-fork-council"},
		{from: "1.4.0", to: "1.5.0", rule: "adaptive-review-loop", reworded: [2]string{
			`    summary: "Fix recurring issues at the source, automate deterministic checks, and inspect waypost skills before adding a procedural definition."`,
			`    summary: "Fix a recurring mistake at its source and let a type, test or check catch it. If only judgement can, correct the skill line that allowed it instead of adding one. waypost skills --changed shows whether guidance grew."`,
		}},
	} {
		for _, name := range Names() {
			before, err := Resolve("builtin:" + name + "@" + release.from)
			if err != nil {
				t.Fatal(err)
			}
			after, err := Resolve("builtin:" + name + "@" + release.to)
			if err != nil {
				t.Fatal(err)
			}
			got, want := string(after.Raw), strings.ReplaceAll(string(before.Raw), release.from+`"`, release.to+`"`)
			if old := release.reworded[0]; name == "base" && old != "" {
				if rule := "  - id: smallest-durable-remedy\n    kind: invariant\n" + old + "\n"; strings.Count(want, rule) != 1 {
					t.Fatalf("smallest-durable-remedy does not hold the old summary:\n%s", want)
				}
				want = strings.Replace(want, old, release.reworded[1], 1)
			}
			if name == "base" {
				start := strings.Index(got, "  - id: "+release.rule+"\n    kind: invariant\n")
				end := strings.Index(got, "checks: []\n")
				if start < 0 || end < start || strings.Count(got[start:end], "\n") != 3 {
					t.Fatalf("missing %s at the end of rules:\n%s", release.rule, got)
				}
				got = got[:start] + got[end:]
			}
			if got != want {
				t.Errorf("%s changed beyond its version:\n%s", name, got)
			}
			if latest, stale := StaleUpgrade(before.Ref); !stale || latest != "builtin:"+name+"@"+LatestVersion {
				t.Errorf("StaleUpgrade(%s) = %q, %t", before.Ref, latest, stale)
			}
		}
	}
	for _, name := range Names() {
		if latest, stale := StaleUpgrade("builtin:" + name + "@" + LatestVersion); stale {
			t.Errorf("%s reported stale against %s", name, latest)
		}
	}
}
