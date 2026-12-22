package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const answeredVoice = `# Voice
<!-- waypost:voice -->
## Who is speaking, and to whom
- Speaker: Ada, who runs the shop
- Reader, and what they already know: first visitors
## What they believe
- Repair beats replacement.
## Real sentences
- "I'd rather fix it twice." (source: talk, 04:10)
## Facts we may state
- 212 repairs in 2025 (source: ledger)
## Never say
- "solutions"
## Who approves the words
- Ada
`

func TestVoiceStateIsHonest(t *testing.T) {
	for _, tc := range []struct {
		name, body, state string
		open              []string
	}{
		{"untouched", voiceBrief, voiceBlank, nil},
		{"untouched with CRLF", strings.ReplaceAll(voiceBrief, "\n", "\r\n"), voiceBlank, nil},
		{"placeholders removed", strings.NewReplacer("…", "", `"`, "").Replace(voiceBrief), voiceBlank, nil},
		{"answers only in comments", strings.Replace(voiceBrief, "- Speaker: …", "<!-- Speaker: Ada -->", 1), voiceBlank, nil},
		{"questions deleted", "# Voice\n<!-- waypost:voice -->\n", voiceBlank, nil},
		{"only the how-to edited", voiceBrief + "8. Ours too.\n", voiceBlank, nil},
		{"empty", " \n", voiceBlank, nil},
		{"one label left", strings.Replace(answeredVoice, "first visitors", "…", 1), voicePartial, []string{"Who is speaking, and to whom"}},
		{"one section left", strings.Replace(answeredVoice, "- Ada\n", "- …\n", 1), voicePartial, []string{"Who approves the words"}},
		{"answered", answeredVoice, voiceDone, nil},
		{"a section the project does not want", strings.Replace(answeredVoice, "## Never say\n- \"solutions\"\n", "", 1), voiceDone, nil},
		{"answers around the how-to", answeredVoice + voiceBrief[strings.Index(voiceBrief, "## "+voiceHowTo):], voiceDone, nil},
		{"quote without a source", strings.Replace(answeredVoice, "talk, 04:10", "…", 1), voicePartial, []string{"Real sentences"}},
		{"emptied source", strings.Replace(answeredVoice, "talk, 04:10", "", 1), voicePartial, []string{"Real sentences"}},
		{"source without a quote", strings.Replace(answeredVoice, "I'd rather fix it twice.", "…", 1), voicePartial, []string{"Real sentences"}},
		{"source without a fact", strings.Replace(answeredVoice, "212 repairs in 2025", "…", 1), voicePartial, []string{"Facts we may state"}},
		{"fact erased before its source", strings.Replace(answeredVoice, "- 212 repairs in 2025 (", "- (", 1), voicePartial, []string{"Facts we may state"}},
		{"label with another bullet", strings.Replace(answeredVoice, "- Reader, and what they already know: first visitors", "* Reader, and what they already know:", 1), voicePartial, []string{"Who is speaking, and to whom"}},
		{"blank before a note", strings.Replace(answeredVoice, "- Ada\n", "- …\n\nAsk her first.\n", 1), voicePartial, []string{"Who approves the words"}},
		{"divider", answeredVoice + "\n---\n* * *\n", voiceDone, nil},
		{"quotes inside a quote", strings.Replace(answeredVoice, "fix it twice.", "ask, \"Which one?\"", 1), voiceDone, nil},
		{"empty quotes in a rule", strings.Replace(answeredVoice, "\"solutions\"", "Never use \"\" in labels", 1), voiceDone, nil},
		{"wrapped answers", strings.NewReplacer("know: first", "know:\n  first", "twice.\" (", "twice.\"\n  (").Replace(answeredVoice), voiceDone, nil},
		{"answers in prose", strings.Replace(answeredVoice, "- Repair beats", "Repair beats", 1), voiceDone, nil},
		{"ellipses in real answers", strings.NewReplacer("fix it twice.", "… fix it… twice …", "- Ada\n", "- …or so says Ada, \"boss\" \"owner\"\n").Replace(answeredVoice), voiceDone, nil},
		{"a long heading of the project", answeredVoice + "\n## " + strings.Repeat("x", 17000) + "\n", voiceDone, nil},
		{"own guide", "See docs/brand.md …", voiceOwn, nil},
		{"opted out", "Off\n", voiceOff, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mustWriteFile(t, filepath.Join(dir, voicePath), tc.body)
			page := inspectVoice(dir)
			if page.state != tc.state || !slices.Equal(page.open, tc.open) {
				t.Fatalf("state %q %v, want %q %v", page.state, page.open, tc.state, tc.open)
			}
			warned := tc.state == voiceBlank || tc.state == voicePartial
			if (page.warning() != "") != warned || (page.guidance() == "") != (tc.state == voiceOff) {
				t.Fatalf("warning %q, guidance %q", page.warning(), page.guidance())
			}
		})
	}
}

func TestPrepareAddsVoiceOnlyForWordsPeopleRead(t *testing.T) {
	library := map[string]string{"README.md": "# Lib", "LICENSE": "MIT", "go.mod": "module lib\n"}
	for _, tc := range []struct {
		name  string
		files map[string]string
		args  []string
		want  bool
	}{
		{"service", map[string]string{"README.md": "# API", "go.mod": "module api\n"}, nil, false},
		{"nested license", map[string]string{"README.md": "# API", "go.mod": "module api\n", "vendored/LICENSE": "MIT"}, nil, false},
		{"license without a package", map[string]string{"README.md": "# Notes", "LICENSE": "MIT"}, nil, false},
		{"detected renderer", map[string]string{"package.json": remotionPackage}, nil, false},
		{"library", library, nil, true},
		{"story", nil, []string{"--story"}, true},
		{"episode", nil, []string{"--episode", "tide"}, true},
		{"requested", nil, []string{"--voice"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for rel, body := range tc.files {
				mustWriteFile(t, filepath.Join(dir, rel), body)
			}
			page := filepath.Join(dir, voicePath)
			prepare := func(extra ...string) preparation {
				t.Helper()
				var p preparation
				raw := command(t, 0, slices.Concat([]string{"prepare", "--offline", "--format", "json", "--dir", dir}, tc.args, extra)...)
				if err := json.Unmarshal(raw, &p); err != nil {
					t.Fatal(err, string(raw))
				}
				return p
			}
			if p := prepare(); p.Voice != tc.want {
				t.Fatalf("plan voice %t, want %t", p.Voice, tc.want)
			}
			if _, err := os.Stat(page); !os.IsNotExist(err) {
				t.Fatal("a plan wrote the page")
			}
			p := prepare("--apply")
			raw, err := os.ReadFile(page)
			if (err == nil) != tc.want || slices.ContainsFunc(p.Warnings, func(s string) bool { return strings.Contains(s, "not filled in") }) != tc.want {
				t.Fatalf("page %v, warnings %v", err, p.Warnings)
			}
			if !tc.want {
				return
			}
			if string(raw) != voiceBrief {
				t.Fatal(string(raw))
			}
			if tc.name != "library" {
				return // later runs do not depend on why the page exists
			}
			checkDoctor(t, dir, "WARN", "voice_sheet")
			// Whatever the project does with the page survives later runs.
			for _, body := range []string{answeredVoice, "See docs/brand.md\n", "off\n"} {
				mustWriteFile(t, page, body)
				p := prepare("--apply")
				if raw, _ := os.ReadFile(page); string(raw) != body {
					t.Fatalf("rewrote %q as %q", body, raw)
				}
				step := slices.ContainsFunc(p.Steps, func(s string) bool { return strings.Contains(s, voicePath) })
				if slices.ContainsFunc(p.Steps, func(s string) bool { return strings.Contains(s, "Fill in "+voicePath) }) {
					t.Fatalf("%q: asked to fill in a finished page", body)
				}
				if off := body == "off\n"; p.Voice == off || step == off || slices.ContainsFunc(p.Warnings, func(s string) bool { return strings.Contains(s, voicePath) }) {
					t.Fatalf("%q: voice %t, warnings %v", body, p.Voice, p.Warnings)
				}
				if raw := command(t, 0, "doctor", "--dir", dir, "--offline"); strings.Contains(string(raw), "voice_sheet") {
					t.Fatal(string(raw))
				}
			}
		})
	}
}

func TestVoiceReachesLaterSessions(t *testing.T) {
	dir := t.TempDir()
	frozenFixture(t, dir, "")
	for _, tc := range []struct{ body, want string }{
		{"", ""},
		{voiceBrief, "is not filled in"},
		{answeredVoice, "Read " + voicePath},
		{"See docs/brand.md\n", "Read " + voicePath},
		{"off\n", ""},
	} {
		if tc.body != "" {
			mustWriteFile(t, filepath.Join(dir, voicePath), tc.body)
		}
		for _, args := range [][]string{{"context"}, {"context", "--changed"}, {"context", "--format", "json"}} {
			raw := string(command(t, 0, append(args, "--dir", dir)...))
			if tc.want == "" && (strings.Contains(raw, "Read "+voicePath) || strings.Contains(raw, "not filled in")) || !strings.Contains(raw, tc.want) {
				t.Fatalf("%v with %.20q: %s", args, tc.body, raw)
			}
		}
	}
	// Advice never turns into a failed check.
	mustWriteFile(t, filepath.Join(dir, voicePath), voiceBrief)
	if raw := string(command(t, 0, "verify", "--dir", dir)); strings.Contains(raw, "voice") {
		t.Fatal(raw)
	}
	if uiSurface(voicePath) || !uiSurface("design/shape.md") {
		t.Fatal("the voice page is words, not an interface")
	}
}

func TestVoiceLeavesUnusualPathsAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "docs/brand.md"), "# Brand")
	if err := os.Mkdir(filepath.Join(dir, "design"), 0o755); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(dir, voicePath)
	if err := os.Symlink("../docs/brand.md", page); err != nil {
		t.Fatal(err)
	}
	if raw := command(t, 0, "prepare", "--apply", "--offline", "--voice", "--dir", dir); strings.Contains(string(raw), "WARN "+voicePath) || strings.Contains(string(raw), "Skipped") {
		t.Fatal(string(raw))
	}
	if target, err := os.Readlink(page); err != nil || target != "../docs/brand.md" {
		t.Fatal(target, err)
	}
	// None of these may stop the work that was asked for, or gain a file.
	for name, setup := range map[string]func(dir string){
		"file":             func(dir string) { mustWriteFile(t, filepath.Join(dir, "design"), "a file") },
		"other repository": func(dir string) { mustWriteFile(t, filepath.Join(dir, "design/.git"), "gitdir: elsewhere") },
		"empty submodule": func(dir string) {
			runGitCmd(t, dir, "init", "-q")
			if err := os.Mkdir(filepath.Join(dir, "design"), 0o755); err != nil {
				t.Fatal(err)
			}
			runGitCmd(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("a", 40)+",design")
		},
		"submodule without a directory": func(dir string) {
			runGitCmd(t, dir, "init", "-q")
			runGitCmd(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("a", 40)+",design")
		},
		"read-only directory": func(dir string) {
			if os.Geteuid() == 0 {
				t.Skip("root ignores permissions")
			}
			design := filepath.Join(dir, "design")
			if err := os.Mkdir(design, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(design, 0o755) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			setup(dir)
			var p preparation
			raw := command(t, 0, "prepare", "--apply", "--offline", "--episode", "tide", "--format", "json", "--dir", dir)
			if err := json.Unmarshal(raw, &p); err != nil || p.Voice || strings.Contains(strings.Join(p.Steps, " "), voicePath) ||
				!slices.ContainsFunc(p.Warnings, func(s string) bool { return strings.Contains(s, voicePath) }) {
				t.Fatal(err, string(raw))
			}
			if _, err := os.Stat(filepath.Join(dir, "episodes/tide.md")); err != nil {
				t.Fatal("lost the requested episode:", err)
			}
			if _, err := os.Stat(filepath.Join(dir, voicePath)); err == nil {
				t.Fatal("wrote the page")
			}
			// A failed page leaves no interrupted write behind.
			command(t, 0, "prepare", "--offline", "--dir", dir)
		})
	}
}

// A page that belongs to another repository says nothing about this one.
func TestVoiceStopsAtTheRepository(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, voicePath), voiceBrief)
	mustWriteFile(t, filepath.Join(dir, "design/.git"), "gitdir: elsewhere")
	if page := inspectVoice(dir); page.state != voiceForeign || page.guidance() != "" {
		t.Fatal(page)
	}
	dir = t.TempDir()
	mustWriteFile(t, filepath.Join(dir, voicePath, "a.md"), "")
	if page := inspectVoice(dir); page.state != voiceForeign {
		t.Fatal(page)
	}
}

// Git ignoring the page, or a later run without the flag, changes nothing.
func TestVoiceSurvivesIgnoredPathsAndLaterRuns(t *testing.T) {
	dir := t.TempDir()
	runGitCmd(t, dir, "init", "-q")
	mustWriteFile(t, filepath.Join(dir, ".gitignore"), "design/\n")
	command(t, 0, "prepare", "--apply", "--offline", "--voice", "--dir", dir)
	if raw := string(command(t, 0, "prepare", "--offline", "--format", "json", "--dir", dir)); !strings.Contains(raw, `"voice": true`) || !strings.Contains(raw, "not filled in") {
		t.Fatal(raw)
	}
	checkDoctor(t, dir, "WARN", "voice_sheet")
	mustWriteFile(t, filepath.Join(dir, voicePath), "off\n")
	if raw := string(command(t, 0, "prepare", "--apply", "--offline", "--voice", "--format", "json", "--dir", dir)); !strings.Contains(raw, `"voice": false`) || strings.Contains(raw, voicePath) {
		t.Fatal(raw)
	}
}
