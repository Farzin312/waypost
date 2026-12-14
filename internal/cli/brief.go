package cli

import (
	"errors"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/repowrite"
)

const storyPath = "design/story.md"
const storyBrief = `# Story

Who is this for and what should change for them? What do they know at the start?

## Beats

What is wanted, what gets in the way and what changes at each turn?
What do we reveal or withhold? What is the payoff?

## Test

Try the hardest transition in the intended medium. What did a fresh reader,
listener or player understand? Keep one change to test next.
`

const episodeBrief = `# Episode

<!-- waypost:episode -->
What does the title and thumbnail promise? Who is watching, and what should
they feel, know or do by the end? Where will they watch and for how long?

## Script or paper edit

| Rough time | Picture or action | Spoken words, sound or silence |
| --- | --- | --- |
| Opening | | |
| Turn | | |
| Payoff | | |

## First test

Which few seconds could sink the idea? Try them with scratch sound before
full production. What worked at viewing size? What's the fallback?

## Cut and release

Link the editor project, current cut and backed-up originals. The timeline
takes over timing after the first cut. What is the next edit?
Which claims need sources? Record credits, permissions and any disclosures.
Check the actual export, captions and sound. Did an unfamiliar viewer get
what was promised? Keep a useful lesson for the next episode.
`

var episodeSlug = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,79}$")

// Existing episode notes and deliberate composition projects are meaningful.
// A movie asset, a library for playing movies or a 3D model alone isn't.
// Callers may preset Video for a detected renderer. That earns advice, while a
// new page needs an explicit request through requested or slug.
func (r *preparation) selectVideo(view *repoview.View, requested bool, slug string) error {
	if slug != "" && (!episodeSlug.MatchString(slug) || !filepath.IsLocal(slug+".md")) {
		return errors.New("--episode requires a short lowercase slug with letters, digits, hyphens or underscores")
	}
	r.Video = r.Video || requested || slug != "" || view.Files["remotion.config.ts"].Regular() || view.Files["remotion.config.js"].Regular()
	count := 0
	for _, rel := range view.Paths() {
		if path.Dir(rel) != "episodes" || !strings.HasSuffix(rel, ".md") || !view.Files[rel].Regular() {
			continue
		}
		count++
		if count == 1 {
			r.Episode = rel
		} else {
			r.Episode = ""
		}
		if !r.Video && count <= 8 {
			raw, err := view.Read(rel, 64<<10)
			if err == nil && strings.Contains(string(raw), "<!-- waypost:episode -->") {
				r.Video = true
			}
		}
	}
	r.hasEpisodes = count > 0
	if !r.Video {
		r.Episode = ""
	} else if slug != "" {
		r.Episode = "episodes/" + slug + ".md"
	} else if count == 0 && requested {
		r.Episode = "episodes/first.md"
	}
	return nil
}

func addBrief(repo string, mutations *[]repowrite.Mutation, rel, body string) error {
	raw, err := repowrite.Read(repo, rel)
	if err != nil {
		return err
	}
	if raw == nil {
		*mutations = append(*mutations, repowrite.Mutation{Path: rel, New: []byte(body)})
	}
	return nil
}

func (r *preparation) briefs(repo string) ([]repowrite.Mutation, error) {
	var files []repowrite.Mutation
	if r.Episode != "" {
		if err := addBrief(repo, &files, r.Episode, episodeBrief); err != nil {
			return nil, err
		}
	}
	// An episode page carries its own story. A detected renderer has no page.
	if r.Story && !r.UI && (!r.Video || r.Episode == "" && !r.hasEpisodes) {
		if err := addBrief(repo, &files, storyPath, storyBrief); err != nil {
			return nil, err
		}
	}
	return files, nil
}
