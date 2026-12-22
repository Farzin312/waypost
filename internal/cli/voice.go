package cli

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/repowrite"
)

const voicePath = "design/voice.md"

// The page carries its own short how-to, so an agent without a writing skill
// still gets one. A project changes the guidance by editing the page.
const voiceBrief = `# Voice

<!-- waypost:voice -->
> For anyone writing for this project. Answer from what the owner wrote or
> said themselves, and ask when you don't know. Delete the comment above once
> the page is yours to manage. To use your own guide, replace the page with a
> link to it. To opt out, replace it with the single word ` + "`off`" + `.

## Who is speaking, and to whom

- Speaker: …
- Reader, and what they already know: …

## What they believe

- …

## Real sentences

Five to ten, copied exactly. Text an agent wrote does not count.

- "…" (source: …)

## Facts we may state

- … (source: …)

## Never say

- …

## Who approves the words

- …

## How to write here

1. What should the reader know, feel or do after each piece? If you can't say, leave the piece out.
2. Start with the belief or the answer. Products and features come later, as evidence.
3. Take rhythm and vocabulary from the real sentences. Write as the speaker would talk to one person.
4. Keep the facts accurate and say how sure they are. If one is missing, ask or leave the line out. Never invent one.
5. Read the words where they will appear and fit them to that space.
6. Could another project say this line? Does the ending repeat the point? Is the list padded to three? Does it deny something nobody said? Rewrite those lines.
7. Show the result to someone who hasn't seen the brief. What does the speaker believe? Which line would be embarrassing to say aloud? Fix that before asking for approval.
`

// Guidance, not a question to answer.
const voiceHowTo = "How to write here"

const (
	voiceMissing = "missing"
	voiceForeign = "foreign" // design is a file, a link or another repository
	voiceOff     = "off"
	voiceOwn     = "own" // the project replaced the page with its own guide
	voiceBlank   = "blank"
	voicePartial = "partial"
	voiceDone    = "answered"
)

var (
	markdownComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	markdownDivider = regexp.MustCompile(`^([-*_]\s*){3,}$`)
	voiceSource     = regexp.MustCompile(`^(.*)\(source:(.*)\)$`)
	voiceQuestions  = voiceSections(voiceBrief)
)

type voiceSection struct {
	title string
	items []voiceItem
}

// voiceItem is a bullet with its wrapped lines, or a paragraph.
type voiceItem struct {
	text   string
	bullet bool
}

func voiceSections(text string) []voiceSection {
	var sections []voiceSection
	open := false // the previous line can continue
	for line := range strings.Lines(markdownComment.ReplaceAllString(text, "")) {
		line = strings.TrimSpace(line)
		if title, ok := strings.CutPrefix(line, "## "); ok {
			sections, open = append(sections, voiceSection{title: strings.TrimSpace(title)}), false
			continue
		}
		if len(sections) == 0 || line == "" || markdownDivider.MatchString(line) {
			open = false
			continue
		}
		items := &sections[len(sections)-1].items
		bullet := strings.IndexAny(line, "-*+") == 0 && (len(line) == 1 || line[1] == ' ')
		if bullet {
			line = strings.TrimSpace(line[1:])
		}
		if last := len(*items) - 1; open && !bullet {
			(*items)[last].text += " " + line
		} else {
			*items = append(*items, voiceItem{line, bullet})
		}
		open = true
	}
	return sections
}

// check reports whether an item answers something and whether it leaves a slot
// empty. A bullet has a value and sometimes a source. Text without a letter or
// digit, like "…", fills neither. The question supplies the generated lines.
func (i voiceItem) check(question voiceSection) (answer, blank bool) {
	if !i.bullet {
		return voiceWords(i.text) != "" && !slices.Contains(question.items, i), false
	}
	value, source := i.text, "none"
	if parts := voiceSource.FindStringSubmatch(value); parts != nil {
		value, source = parts[1], parts[2]
	}
	for _, generated := range question.items {
		if label, ok := strings.CutSuffix(generated.text, " …"); ok && generated.bullet {
			value = strings.TrimPrefix(value, label)
		}
	}
	hasValue, hasSource := voiceWords(value) != "", voiceWords(source) != ""
	return hasValue || hasSource && source != "none", !hasValue || !hasSource
}

func voiceWords(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return r
		}
		return -1
	}, text)
}

// voicePage says whether the page has answers, never whether they are good.
type voicePage struct {
	state string
	open  []string // unanswered questions of a partial page
}

// inspectVoice reads the page from disk, so a page that Git ignores counts too.
// Only a page with the generated marker is held to its questions.
func inspectVoice(repo string) voicePage {
	dir := filepath.Join(repo, path.Dir(voicePath))
	if info, err := os.Lstat(dir); err == nil && !info.IsDir() {
		return voicePage{state: voiceForeign}
	}
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
		return voicePage{state: voiceForeign}
	}
	info, err := os.Lstat(filepath.Join(repo, voicePath))
	switch {
	case err != nil:
		return voicePage{state: voiceMissing}
	case info.IsDir():
		return voicePage{state: voiceForeign}
	case !info.Mode().IsRegular():
		return voicePage{state: voiceOwn} // a link to a guide elsewhere
	}
	raw, err := repowrite.Read(repo, voicePath)
	text := strings.TrimSpace(string(raw))
	switch {
	case err != nil:
		return voicePage{state: voiceOwn}
	case strings.EqualFold(text, "off"):
		return voicePage{state: voiceOff}
	case text == "":
		return voicePage{state: voiceBlank}
	case !strings.Contains(text, "<!-- waypost:voice -->"):
		return voicePage{state: voiceOwn}
	}
	page := voicePage{state: voiceBlank}
	sections := voiceSections(text)
	for _, question := range voiceQuestions {
		if question.title == voiceHowTo {
			continue
		}
		present, answers, blanks := false, 0, 0
		for _, section := range sections {
			if section.title != question.title {
				continue
			}
			present = true
			for _, item := range section.items {
				answer, blank := item.check(question)
				if answer {
					answers++
				}
				if blank {
					blanks++
				}
			}
		}
		if answers > 0 {
			page.state = voiceDone
		}
		// A question the project removed is not a blank.
		if present && (answers == 0 || blanks > 0) {
			page.open = append(page.open, question.title)
		}
	}
	if page.state == voiceBlank {
		page.open = nil
	} else if len(page.open) > 0 {
		page.state = voicePartial
	}
	return page
}

// warning is advice only. No check depends on it.
func (v voicePage) warning() string {
	switch v.state {
	case voiceBlank:
		return voicePath + " is not filled in. Answer it from the owner's own words, or ask them, before writing copy."
	case voicePartial:
		return voicePath + " still has blanks under " + strings.Join(v.open, ", ") + "."
	}
	return ""
}

// guidance points a later session at the page. Projects without one see no
// extra output.
func (v voicePage) guidance() string {
	if v.state == voiceMissing || v.state == voiceForeign || v.state == voiceOff {
		return ""
	}
	if warning := v.warning(); warning != "" {
		return warning
	}
	return "Read " + voicePath + " before writing words people will read."
}

// selectVoice asks for the page when people will read the result. A detected
// renderer alone has no script yet, like in selectVideo.
func (r *preparation) selectVoice(view *repoview.View, requested bool) {
	page := inspectVoice(view.Repo)
	if page.state != voiceMissing && page.state != voiceForeign {
		r.Voice = page.state != voiceOff
		r.voiceStep = page.guidance()
		return
	}
	if !requested && !r.UI && !r.Story && r.Episode == "" && !readmeLed(view) {
		return
	}
	if page.state == voiceMissing && view.GitDir != "" {
		// A submodule can be registered without its directory.
		index, err := gitdiff.Git(view.Repo, "ls-files", "--stage", "--", path.Dir(voicePath))
		if err == nil && strings.HasPrefix(string(index), "160000 ") {
			page.state = voiceForeign
		}
	}
	if page.state == voiceForeign {
		r.Warnings = append(r.Warnings, "Skipped "+voicePath+" because this repository cannot keep a page there.")
		return
	}
	r.Voice, r.addVoice = true, true
	r.voiceStep = "Fill in " + voicePath + " from the owner's own words before writing copy."
}

// createVoice publishes the optional page on its own, so that a failure never
// stops the rest of the setup.
func (r *preparation) createVoice(repo string) error {
	if !r.addVoice || inspectVoice(repo).state != voiceMissing {
		return nil
	}
	tx, close, err := repowrite.Acquire(repo)
	if err != nil {
		return err
	}
	defer close()
	if err := tx.Commit(repowrite.Mutation{Path: voicePath, New: []byte(voiceBrief)}); err != nil {
		if ready := repowrite.CheckReady(repo); ready != nil {
			return ready
		}
		r.Voice = false
		r.Steps = slices.DeleteFunc(r.Steps, func(step string) bool { return step == r.voiceStep })
		r.Warnings = append(r.Warnings, "Could not create "+voicePath+". "+err.Error())
	}
	return nil
}

// readmeLed recognizes a project that people first meet through its README: a
// package at the root, published under a license. A private service has no
// license file, and --voice covers what this misses.
func readmeLed(view *repoview.View) bool {
	var readme, license, manifest bool
	for _, rel := range view.Paths() {
		if strings.Contains(rel, "/") || !view.Files[rel].Regular() {
			continue
		}
		name := strings.ToLower(rel)
		switch strings.TrimSuffix(name, path.Ext(name)) {
		case "readme":
			readme = true
		case "license", "licence", "copying":
			license = true
		}
		switch rel {
		case "package.json", "go.mod", "Cargo.toml", "pyproject.toml":
			manifest = true
		}
	}
	return readme && license && manifest
}
