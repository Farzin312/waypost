package cli

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A sharp file and a blurry one look the same in a diff, so the review names the
// check that opens the page. It stays quiet when no picture is involved.
func TestReviewAsksAboutPictures(t *testing.T) {
	dir := reviewFixture(t)
	page := "export const Card = () => (\n  <figure>\n    <Image src=\"/a.webp\" sizes=\"50vw\" />\n    <p>Old words</p>\n  </figure>\n)\n"
	tall := "export const Tall = () => (\n  <Image\n    onLoad={() => ready(1 > 0)}\n    width={800}\n    src={hero}\n  />\n)\nexport const note = 1\n"
	list := "export const films = [\n  { title: \"One\", file: \"/one.mp4\" },\n]\n"
	mustWriteFile(t, filepath.Join(dir, "web/Card.tsx"), page)
	mustWriteFile(t, filepath.Join(dir, "web/Tall.tsx"), tall)
	mustWriteFile(t, filepath.Join(dir, "web/films.ts"), list)
	mustWriteFile(t, filepath.Join(dir, "web/page.css"), ".a{color:red}\n")
	mustWriteFile(t, filepath.Join(dir, "web/public/a.webp"), "old")
	commit := func() {
		mustGit(t, dir, "add", "-A")
		mustGit(t, dir, "commit", "-qm", "state")
	}
	commit()
	asks := func(rel, body string) bool {
		t.Helper()
		mustWriteFile(t, filepath.Join(dir, rel), body)
		out := reviewJSON(t, dir)
		text := string(command(t, 0, "review", "--dir", dir))
		mustGit(t, dir, "checkout", "-q", "--", ".")
		mustGit(t, dir, "clean", "-qfd")
		asked := out.PictureCheck != ""
		if asked != slices.Contains(codes(out), "picture_surface") || asked != strings.Contains(text, "\nPictures Run waypost ui probe --only sharpness") {
			t.Fatalf("%s: text, JSON and reasons disagree: %v\n%s", rel, codes(out), text)
		}
		if asked && !slices.Contains(ids(out.Skills), "visual-review") {
			t.Errorf("%s: no visual review skill in %v", rel, ids(out.Skills))
		}
		return asked
	}
	if asks("web/public/a.webp", "new") {
		t.Fatal("spoke for a project without a UI contract")
	}
	mustWriteFile(t, filepath.Join(dir, "ui/contract.v1.yaml"), "schema_version: \"1\"\n")
	commit()
	for _, tc := range []struct {
		rel, body string
		want      bool
	}{
		{"web/public/a.webp", "new", true},
		{"web/public/film.mp4", "new", true},
		{"web/Card.tsx", strings.Replace(page, "50vw", "100vw", 1), true},
		{"web/Sky.tsx", "export const Sky = () => <canvas />\n", true},
		{"web/page.css", ".a{background:url(/b.png)}\n", true},
		{"web/Tall.tsx", strings.Replace(tall, "800", "400", 1), true},
		{"web/films.ts", strings.Replace(list, "/one", "/two", 1), true},
		{"web/sky.ts", "export const fit = (canvas, w) => {\n  canvas.width = w\n}\n", true},
		{"web/Card.tsx", strings.Replace(page, "Old", "New", 1), false},
		{"web/Card.tsx", strings.Replace(page, "    <Image src=\"/a.webp\" sizes", "      <Image\n        src=\"/a.webp\"\n        sizes", 1), false},
		{"web/Tall.tsx", strings.Replace(tall, "note = 1", "note = 2", 1), false},
		{"web/films.ts", strings.Replace(list, "[\n", "[ // newest first\n", 1), false},
		{"web/films.test.ts", list, false},
		{"web/page.css", ".a{color:blue}\n", false},
		{"docs/evidence/shot.png", "new", false},
		{"design/mock.png", "new", false},
		{"web/Hero.tsx", "export const Hero = () => <ProductPhoto of={hero} width={900} />\n", true},
		{"web/Grid.tsx", "export const Grid = () => (\n  <Photo\n    of={a}\n    sizes=\"(min-width: 900px) 50vw, 100vw\"\n  />\n)\n", true},
		{"web/page.css", ".a{background-image:url(/media/42)}\n", true},
		{"web/paint.ts", "el.style.backgroundImage = `url(${file})`\nexport const css = { backgroundImage: `url(${file})` }\n", true},
		{"web/page.css", ".a{color:red}\n/*" + strings.Repeat("x", 1<<20) + "*/\n", true}, // too large to rule pictures out
		{"web/shirts.ts", "export const shirt = { sizes: [\"S\", \"M\"], price: 20 }\nexport const sizes = \"S, M\"\n", false},
		{"web/web.go", "package web\n\nvar X = 1\n", false},
	} {
		if got := asks(tc.rel, tc.body); got != tc.want {
			t.Errorf("%s asks %v, want %v", tc.rel, got, tc.want)
		}
	}
	// An app in a monorepo answers to the closest contract, not to the root.
	mustWriteFile(t, filepath.Join(dir, "ui/contract.v1.yaml"), "schema_version: \"1\"\nprobe: {sharpness: off}\n")
	for _, app := range []string{"apps/shop", "apps/site"} {
		mustWriteFile(t, filepath.Join(dir, app, "ui/contract.v1.yaml"), "schema_version: \"1\"\n")
	}
	commit()
	if asks("web/public/a.webp", "new") {
		t.Fatal("ignored a contract that switched the check off")
	}
	mustWriteFile(t, filepath.Join(dir, "web/public/a.webp"), "new")
	mustWriteFile(t, filepath.Join(dir, "apps/site/public/b.webp"), "new")
	mustWriteFile(t, filepath.Join(dir, "apps/shop/public/c.webp"), "new")
	if got, want := reviewJSON(t, dir).PictureCheck, "Run waypost ui probe --dir apps/shop --only sharpness --url <running-app> and waypost ui probe --dir apps/site --only sharpness --url <running-app>."; !strings.HasPrefix(got, want) {
		t.Fatalf("picture check = %q, want %q", got, want)
	}
	// A change across a whole monorepo still fits in a review.
	for i := range 40 {
		app := fmt.Sprintf("apps/app-%02d", i)
		mustWriteFile(t, filepath.Join(dir, app, "ui/contract.v1.yaml"), "schema_version: \"1\"\n")
		mustWriteFile(t, filepath.Join(dir, app, "public/a.webp"), "new")
	}
	if got := reviewJSON(t, dir).PictureCheck; len(got) > 500 || !strings.Contains(got, "the same with --dir for 39 more apps") {
		t.Fatalf("picture check for many apps = %q", got)
	}
}
