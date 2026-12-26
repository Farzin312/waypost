package video

import (
	"slices"
	"strings"
	"testing"
)

func TestSplitSheetPath(t *testing.T) {
	const refused = "refused"
	for _, test := range []struct {
		windows      bool
		path, anchor string
		steps, name  string // steps are joined with a bar
	}{
		{false, "a.png", ".", "", "a.png"},
		{false, "./a.png", ".", ".", "a.png"},
		{false, "a/b.png", ".", "a", "b.png"},
		{false, "../a//b/../c.png", ".", "..|a|b|..", "c.png"},
		{false, "/a.png", "/", "", "a.png"},
		{false, "/tmp/a.png", "/", "tmp", "a.png"},
		{false, "//tmp/a.png", "/", "tmp", "a.png"},
		{false, "/screen/latest/../check.png", "/", "screen|latest|..", "check.png"},
		{false, `a\b.png`, ".", "", `a\b.png`}, // an ordinary character on Unix, like the colon
		{false, "C:/a:b.png", ".", "C:", "a:b.png"},
		{false, "a/", refused, "", ""},
		{false, "", refused, "", ""},

		{true, "a.png", ".", "", "a.png"},
		{true, `.\a/b.png`, ".", ".|a", "b.png"},
		{true, `C:\a\b.png`, `C:\`, "a", "b.png"},
		{true, "C:/a/b.png", `C:\`, "a", "b.png"},
		{true, `c:\b.png`, `c:\`, "", "b.png"},
		{true, `C:\screen\latest\..\check.png`, `C:\`, "screen|latest|..", "check.png"},
		{true, `\screen\latest\..\check.png`, `\`, "screen|latest|..", "check.png"},
		{true, "/screen/latest/../check.png", `\`, "screen|latest|..", "check.png"},
		{true, `\check.png`, `\`, "", "check.png"},
		{true, `C:screen\..\check.png`, "C:.", "screen|..", "check.png"},
		{true, "C:check.png", "C:.", "", "check.png"},
		{true, `\\host\share\a\b.png`, `\\host\share\`, "a", "b.png"},
		{true, `\\host\share\b.png`, `\\host\share\`, "", "b.png"},
		{true, "//host/share/b.png", `\\host\share\`, "", "b.png"},
		{true, `\\host\share\a\..\b.png`, `\\host\share\`, "a|..", "b.png"},
		{true, `\\host\share.png`, refused, "", ""},
		{true, `\\host\`, refused, "", ""},
		{true, `\\host\share\`, refused, "", ""},
		{true, `\\host\\b.png`, refused, "", ""},
		{true, `\\`, refused, "", ""},
		{true, `\\\a\b.png`, refused, "", ""},
		{true, `\\.\check.png`, refused, "", ""},
		{true, `\\.\UNC\host\share\a.png`, refused, "", ""},
		{true, `\\?\C:\a.png`, refused, "", ""},
		{true, `//?/C:/a.png`, refused, "", ""},
		{true, `\??\C:\a.png`, refused, "", ""},
		{true, `\??\a.png`, refused, "", ""},
		{true, `film.mp4:a.png`, refused, "", ""},
		{true, `C:\film.mp4:a.png`, refused, "", ""},
		{true, `1:a.png`, refused, "", ""},
		{true, `C:\a\`, refused, "", ""},
		{true, "C:", refused, "", ""},
	} {
		got, err := splitSheetPath(test.path, test.windows)
		if (err != nil) != (test.anchor == refused) {
			t.Errorf("windows=%t %q: %+v, %v", test.windows, test.path, got, err)
		} else if err == nil && (got.anchor != test.anchor || strings.Join(got.steps, "|") != test.steps || got.name != test.name) {
			t.Errorf("windows=%t %q: %+v", test.windows, test.path, got)
		}
	}
}

// Every short path made of the characters that matter either splits into plain
// names or is refused. None may panic.
func TestSplitSheetPathNeverPanics(t *testing.T) {
	const letters = `\/:.?Ca`
	paths := []string{""}
	for range 6 {
		for _, path := range paths {
			for _, windows := range []bool{false, true} {
				got, err := splitSheetPath(path+".png", windows)
				if err != nil {
					continue
				}
				separators := "/"
				if windows {
					separators = `\/:?`
				}
				if got.anchor == "" || got.name == "" || slices.Contains(got.steps, "") || strings.ContainsAny(strings.Join(got.steps, "")+got.name, separators) {
					t.Fatalf("windows=%t %q: %+v", windows, path+".png", got)
				}
			}
		}
		var longer []string
		for _, path := range paths {
			if len(path) < 5 {
				for _, letter := range letters {
					longer = append(longer, path+string(letter))
				}
			}
		}
		paths = longer
	}
}
