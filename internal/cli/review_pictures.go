package cli

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repoview"
	"gopkg.in/yaml.v3"
)

const pictureGuidance = "; pictures changed, so also run waypost ui probe --only sharpness"

var (
	pictureFiles = []string{".png", ".jpg", ".jpeg", ".webp", ".avif", ".gif", ".mp4", ".webm", ".mov", ".m4v"}
	// Files here are records, inputs or fixtures. No visitor sees them.
	pictureRecords = []string{"docs", "doc", "design", "evidence", "test", "tests", "__tests__", "e2e", "fixtures", "testdata", ".github", ".waypost-ui"}
	// Scripts hold picture lists and draw canvases without any markup.
	pictureScripts = []string{".ts", ".js", ".mjs", ".mts"}

	pictureTag = regexp.MustCompile(`<(?:img|picture|source|video|canvas|(?:[A-Z]\w*)?(?:Image|Img|Picture|Photo|Video|Canvas))\b`)
	// A line that decides which file is shown, or how many pixels a canvas has.
	pictureLine = regexp.MustCompile("(?i)[\"'`(][^\"'`()\\s]*\\.(?:png|jpe?g|webp|avif|gif|mp4|webm|mov|m4v)(?:[?#][^\"'`()\\s]*)?[\"'`)]" +
		"|\\bsizes\\s*[=:]\\s*[{(]?\\s*[\"'`][^\"'`]*(?:\\d(?:vw|px|em|%)|auto)" + `|background(?:-?image)?["']?\s*:.*url\(` +
		`|\bsrcset\b|\bposter\s*[=:]|image-set\(|object-?fit|background-?size|devicePixelRatio|setPixelRatio|canvas\.(?:width|height)\s*=`)
)

// pictureSurface lists changed pictures and the interface code that changed how
// one is shown. It only speaks for a project whose pages waypost-ui can open.
func (c *changeInspection) pictureSurface() []string {
	if c.pictures != nil {
		return c.pictures
	}
	c.pictures = []string{}
	before := make(map[string]string)
	for _, change := range c.snap.Changes {
		if change.OldPath != "" {
			before[change.Path] = change.OldPath
		}
	}
	off := make(map[string]bool)
	for _, rel := range c.snap.AffectedPaths {
		// A film that ships is a picture on a page. The source of one is not.
		if !c.project.View.Files[rel].Regular() || c.mediaSurface(rel) != movieFile(rel) || slices.ContainsFunc(strings.Split(path.Dir(rel), "/"), func(dir string) bool { return slices.Contains(pictureRecords, dir) }) {
			continue
		}
		dir, ok := contractDir(c.project.View, rel)
		if !ok || !c.changesPicture(rel, before[rel]) {
			continue
		}
		if _, known := off[dir]; !known {
			off[dir] = sharpnessOff(c.project.View, path.Join(dir, agentgov.UIContractPath))
		}
		if off[dir] {
			continue
		}
		c.pictures = append(c.pictures, rel)
		if !slices.Contains(c.pictureDirs, dir) {
			c.pictureDirs = append(c.pictureDirs, dir)
		}
	}
	return c.pictures
}

// pictureCheck is the question no diff can answer: whether a file has enough
// pixels depends on how large a real screen draws it.
func (c *changeInspection) pictureCheck() string {
	const most = 3
	var runs []string
	for i, dir := range c.pictureDirs {
		if i == most {
			runs = append(runs, fmt.Sprintf("the same with --dir for %d more apps", len(c.pictureDirs)-most))
			break
		}
		at := ""
		if dir != "." {
			at = " --dir " + dir
		}
		runs = append(runs, "waypost ui probe"+at+" --only sharpness --url <running-app>")
	}
	return "Run " + strings.Join(runs, " and ") + ". Does every picture, film and canvas have at least the pixels that the largest screen and zoom showing it need?"
}

func (c *changeInspection) changesPicture(rel, old string) bool {
	ext := strings.ToLower(path.Ext(rel))
	if slices.Contains(pictureFiles, ext) {
		return true
	}
	if !uiSurface(rel) && (!slices.Contains(pictureScripts, ext) || !project.ProductionFile(rel)) {
		return false
	}
	if old == "" {
		old = rel
	}
	now, read := pictureCode(c.project.View, rel)
	before, readBefore := pictureCode(c.base, old)
	// A file too large to read here may well hold pictures.
	return !read || !readBefore || !slices.Equal(now, before)
}

// contractDir finds the closest UI contract above a file, so an app in a
// monorepo answers to its own.
func contractDir(view *repoview.View, rel string) (string, bool) {
	for dir := path.Dir(rel); ; dir = path.Dir(dir) {
		if view.Files[path.Join(dir, agentgov.UIContractPath)].Regular() {
			return dir, true
		}
		if dir == "." || dir == "/" {
			return "", false
		}
	}
}

// pictureCode returns what a file says about pictures: every picture tag in
// full, however many lines it takes, and every other line that names one. It
// reports false for a file that is there but cannot be read.
func pictureCode(view *repoview.View, rel string) (code []string, read bool) {
	if view == nil || !view.Files[rel].Regular() {
		return nil, true
	}
	raw, err := view.Read(rel, 1<<20)
	if err != nil {
		return nil, false
	}
	text := string(raw)
	for {
		at := pictureTag.FindStringIndex(text)
		if at == nil {
			break
		}
		code = append(code, pictureLines(text[:at[0]])...)
		end := at[0] + tagEnd(text[at[0]:])
		code = append(code, strings.Join(strings.Fields(text[at[0]:end]), " "))
		text = text[end:]
	}
	return append(code, pictureLines(text)...), true
}

func pictureLines(text string) (lines []string) {
	for line := range strings.Lines(text) {
		if pictureLine.MatchString(line) {
			lines = append(lines, strings.Join(strings.Fields(line), " "))
		}
	}
	return lines
}

// tagEnd returns where the tag that starts the text closes. A > inside quotes
// or braces belongs to a value, as in onLoad={() => ready()}.
func tagEnd(text string) int {
	const longest = 8 << 10
	depth, quote := 0, byte(0)
	for i := 0; i < len(text) && i < longest; i++ {
		switch b := text[i]; {
		case quote != 0:
			if b == '\\' && depth > 0 {
				i++
			} else if b == quote {
				quote = 0
			}
		case b == '"' || b == '\'' || b == '`':
			quote = b
		case b == '{':
			depth++
		case b == '}':
			depth--
		case b == '>' && depth <= 0:
			return i + 1
		}
	}
	// Not a tag after all, or one that never closes: its first line has to do.
	if end := strings.IndexByte(text, '\n'); end >= 0 {
		return end + 1
	}
	return len(text)
}

// sharpnessOff respects a project that switched the check off in its contract.
func sharpnessOff(view *repoview.View, contractPath string) bool {
	raw, err := view.Read(contractPath, 1<<20)
	if err != nil {
		return false
	}
	var contract struct {
		Probe struct {
			Sharpness any `yaml:"sharpness"`
		} `yaml:"probe"`
	}
	if yaml.Unmarshal(raw, &contract) != nil {
		return false
	}
	return contract.Probe.Sharpness == false || contract.Probe.Sharpness == "off"
}
