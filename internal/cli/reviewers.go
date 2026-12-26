package cli

import (
	"crypto/sha256"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/history"
)

// reviewClass says what a finding of one kind can do. Without the split, taste
// blocks good work and a missing recording passes as approval.
type reviewClass struct {
	Class string `json:"class"`
	Means string `json:"means"`
	Then  string `json:"then"`
}

// reviewContract names retirements only to a project that has some.
func reviewContract(retired bool) []reviewClass {
	broken := "A declared contract, check or invariant is broken"
	if retired {
		broken = "A declared contract, check, invariant or retirement is broken"
	}
	return []reviewClass{
		{"BLOCKER", broken + ", shown by an exact place or time and a way to reproduce it.", "Fix it or record an explicit exception."},
		{"INCOMPLETE", "Required evidence, playback or a device is missing.", "Name what is missing and do not claim approval."},
		{"DIRECTION_OR_TASTE", "The work follows the creator's direction, or another look would also be good.", "Advice only, it never blocks. To change a direction, reopen its decision."},
	}
}

var (
	// Words that say someone reviews, and nothing about what.
	plainWords = []string{"agent", "change", "changes", "code", "diff", "final", "independent", "quality", "second", "verifier", "verify"}
	// Folders and suffixes that every project has say nothing about the subject.
	commonPaths = []string{"src", "lib", "app", "apps", "internal", "package", "test", "tests", "doc", "docs", "index", "main", "page", "file", "util", "utils", "common", "core", "root", "public", "agents", "skills"}
	// Words that descriptions share whatever they are about.
	commonWords = []string{"read", "only", "review", "reviewer", "independent", "change", "changes", "changed", "using", "when", "where", "from", "with", "into", "that", "this", "them", "they", "before", "after", "against", "across", "between", "project", "evidence", "check", "checks", "checked", "work", "code", "diff", "real", "what", "whether", "says", "anyone", "expected", "standard", "branch", "commit", "range", "scope", "claiming", "asked", "source"}
)

// reviews reports whether a repository's own reviewer knows the subject of this
// change. Its name decides first. A reviewer of one subject is matched by the
// words of its description with the changed paths, components and reasons.
func (r *ReviewOutput) reviews(id, description string, paths []string) bool {
	words := strings.Split(id, "-")
	has := func(list []string) bool {
		return slices.ContainsFunc(words, func(word string) bool { return slices.Contains(list, word) })
	}
	if visual, film := has(visualWords), has(mediaWords); visual || film {
		return r.wants(words) || film && slices.ContainsFunc(paths, playable)
	}
	if has(securityWords) && r.Tier == changeplan.ReviewDeep {
		return true
	}
	if !has(reviewWords) && !has(securityWords) {
		return false
	}
	subject := slices.DeleteFunc(slices.Clone(words), func(word string) bool {
		return slices.Contains(reviewWords, word) || slices.Contains(plainWords, word)
	})
	if len(subject) == 0 {
		return true
	}
	touched := r.subjects(paths)
	about, _, _ := strings.Cut(description, "Skip ") // what it is not for
	for _, word := range append(subject, tokens(about)...) {
		word = singular(strings.ToLower(word))
		if len(word) >= 3 && !slices.Contains(commonWords, word) && touched[word] {
			return true
		}
	}
	return false
}

// subjects are the words of the changed paths, components and review reasons.
func (r *ReviewOutput) subjects(paths []string) map[string]bool {
	out := make(map[string]bool)
	add := func(text string) {
		for _, word := range tokens(text) {
			if word = singular(strings.ToLower(word)); !slices.Contains(commonPaths, word) {
				out[word] = true
			}
		}
	}
	for _, rel := range paths {
		add(strings.TrimSuffix(rel, path.Ext(rel)))
	}
	for _, id := range r.DirectComponents {
		add(id)
	}
	if r.because("trust_path") {
		add("trust")
	}
	return out
}

// playable reports a file that a reviewer has to play, wherever it lives.
func playable(rel string) bool {
	return slices.Contains([]string{".mp4", ".mov", ".webm", ".mkv", ".wav", ".mp3", ".ogg", ".flac", ".m4a"}, strings.ToLower(path.Ext(rel)))
}

func tokens(text string) []string {
	return strings.FieldsFunc(text, func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsDigit(c) })
}

func singular(word string) string {
	if len(word) > 3 && !strings.HasSuffix(word, "ss") {
		return strings.TrimSuffix(word, "s")
	}
	return word
}

// evidenceFor says what a reviewer has to be given, because one that only reads
// the author's summary cannot find a fault.
func (r *ReviewOutput) evidenceFor(id, description string) string {
	words := strings.Split(id, "-")
	about, _, _ := strings.Cut(strings.ToLower(description), "skip ")
	says := func(list ...string) bool {
		return slices.ContainsFunc(tokens(about), func(word string) bool { return slices.Contains(list, singular(word)) })
	}
	has := func(list []string) bool {
		return slices.ContainsFunc(words, func(word string) bool { return slices.Contains(list, word) })
	}
	switch {
	case has(securityWords) || slices.Contains(words, "trust"):
		return "the diff, the boundary it touches and the result of a denied request"
	case has(mediaWords) || has(visualWords) && r.because("media_surface") || says("recording", "video", "playback", "soundscape"):
		return "the finished file with its sound, played at normal speed, and its waypost video check result"
	case has(visualWords) || says("screenshot", "picture", "browser"):
		return "pictures of the running result at the sizes people use, before the author's notes"
	}
	return "the diff, the contract it must keep and the output of its checks"
}

// legacyTags names the stage of each listed component that is no longer active.
func legacyTags(cm *compmap.Map, lists ...[]string) map[string]string {
	tags := make(map[string]string)
	for _, c := range cm.Components {
		if c.Lifecycle.Legacy() && slices.ContainsFunc(lists, func(list []string) bool { return slices.Contains(list, c.ID) }) {
			tags[c.ID] = c.Lifecycle.EffectiveStage()
		}
	}
	return tags
}

// dropUnlisted removes the stages of components that the trimmed lists no longer
// name, so the map can never outgrow them.
func dropUnlisted(stages map[string]string, lists ...[]string) {
	for id := range stages {
		if !slices.ContainsFunc(lists, func(list []string) bool { return slices.Contains(list, id) }) {
			delete(stages, id)
		}
	}
}

const componentWidth = 96

// componentName is how a list shows a component. A long id is cut and ends in a
// digest of the whole, so two of them never share a name or a tag.
func componentName(id string) string {
	if len(history.EscapeControls(id)) <= componentWidth {
		return clip(id, componentWidth)
	}
	return clip(id, componentWidth-8) + fmt.Sprintf("%x", sha256.Sum256([]byte(id)))[:8]
}

// shorten clips the entries of one list. Without a width they are components.
func shorten(list []string, width int) {
	for i, value := range list {
		if width == 0 {
			list[i] = componentName(value)
		} else {
			list[i] = clip(value, width)
		}
	}
}

// shownTags gives the stages the names that the lists show.
func shownTags(stages map[string]string) map[string]string {
	if stages == nil {
		return nil
	}
	out := make(map[string]string, len(stages))
	for id, stage := range stages {
		out[componentName(id)] = stage
	}
	return out
}

func tagLegacy(ids []string, stages map[string]string) []string {
	out := slices.Clone(ids)
	for i, id := range out {
		if stage := stages[id]; stage != "" {
			out[i] = id + " [LEGACY: " + stage + "]"
		}
	}
	return out
}
