package guard

import (
	"bytes"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/repoview"
)

// largeBinaryBytes is the size above which every clone pays for each revision
// of a binary. GitHub warns at 50 MiB and rejects at 100 MiB.
const largeBinaryBytes = 10 << 20

// engine describes a game project root and the directories it regenerates.
// Unreal plugin Binaries are left out because teams ship them on purpose.
type engine struct {
	name      string
	marker    func(rel string) (root string, ok bool)
	generated []string
}

func markerFile(name string) func(string) (string, bool) {
	return func(rel string) (string, bool) {
		if rel == name {
			return ".", true
		}
		root, ok := strings.CutSuffix(rel, "/"+name)
		return root, ok
	}
}

var engines = []engine{
	{"Unreal", func(rel string) (string, bool) { return path.Dir(rel), path.Ext(rel) == ".uproject" },
		[]string{"Intermediate", "Saved", "DerivedDataCache"}},
	{"Unity", markerFile("ProjectSettings/ProjectVersion.txt"), []string{"Library", "Temp", "Obj", "Logs", "UserSettings"}},
	{"Godot", markerFile("project.godot"), []string{".godot", ".import"}},
}

func under(root, rel string) (string, bool) {
	if root == "." {
		return rel, true
	}
	return strings.CutPrefix(rel, root+"/")
}

// scanAssets reports repository weight and engine output. All of it is advisory.
func (s *scanner) scanAssets(view *repoview.View, ignored func(string) bool) {
	paths := slices.DeleteFunc(view.Paths(), func(rel string) bool { return !view.Files[rel].Tracked || ignored(rel) })
	for _, rel := range paths {
		for _, e := range engines {
			if root, ok := e.marker(rel); ok {
				s.scanEngine(e, root, paths)
			}
		}
	}
	var large []string
	for _, rel := range paths {
		if file := view.Files[rel]; file.Regular() && file.Size > largeBinaryBytes && (packedFile(rel) || binaryMedia(view, file)) {
			large = append(large, rel)
		}
	}
	if view.Kind == "worktree" && len(large) > 0 {
		// The worktree holds the full file for Git LFS too, so ask Git which it is.
		stored, err := lfsPaths(view.Repo, large)
		if err != nil {
			return
		}
		large = slices.DeleteFunc(large, func(rel string) bool { return stored[rel] })
	}
	for _, rel := range large {
		s.add(LargeBinary, rel, 0, "", fmt.Sprintf("%d MiB binary is stored in Git itself; track the type with Git LFS or keep it outside the repository", view.Files[rel].Size>>20))
	}
}

func (s *scanner) scanEngine(e engine, root string, paths []string) {
	counts := make(map[string]int)
	metas := make(map[string]bool)
	assets := make(map[string]bool) // Files and the folders that hold them.
	for _, rel := range paths {
		local, ok := under(root, rel)
		if !ok {
			continue
		}
		dir, rest, nested := strings.Cut(local, "/")
		if !nested {
			continue
		}
		if slices.Contains(e.generated, dir) {
			counts[dir]++
		} else if e.name == "Unreal" && dir == "Plugins" {
			// A plugin builds into its own directory, at any depth.
			parts := strings.Split(path.Dir(rest), "/")
			for i, part := range parts {
				if part == "Source" || part == "Content" {
					break
				}
				if i > 0 && slices.Contains(e.generated, part) {
					counts[path.Join(dir, path.Join(parts[:i+1]...))]++
					break
				}
			}
		}
		if e.name == "Unity" && dir == "Assets" {
			asset, meta := strings.CutSuffix(rel, ".meta")
			if meta {
				metas[asset] = true
			}
			if !unityIgnores(local) {
				if !meta {
					assets[rel] = true
				}
				for folder := path.Dir(rel); folder != path.Join(root, "Assets"); folder = path.Dir(folder) {
					assets[folder] = true
				}
			}
		}
	}
	for dir, count := range counts {
		s.add(GeneratedTracked, path.Join(root, dir), 0, "", fmt.Sprintf("%d tracked file(s) in %s output; ignore the directory and remove it from the index", count, e.name))
	}
	for rel := range assets {
		if !metas[rel] {
			s.add(MissingMeta, rel, 0, "", "Unity asset has no .meta file; references to it break on another machine")
		}
	}
}

// unityIgnores follows the importer: hidden names and names ending in ~ get no .meta file.
func unityIgnores(rel string) bool {
	return slices.ContainsFunc(strings.Split(rel, "/"), func(name string) bool {
		return strings.HasPrefix(name, ".") || strings.HasSuffix(name, "~") || strings.EqualFold(name, "cvs") || strings.HasSuffix(name, ".tmp")
	})
}

func lfsPaths(repo string, paths []string) (map[string]bool, error) {
	stored := make(map[string]bool)
	for batch := range slices.Chunk(paths, 200) { // Stay below platform argument limits.
		raw, err := gitdiff.Git(repo, append([]string{"check-attr", "-z", "filter", "--"}, batch...)...)
		if err != nil {
			return nil, err
		}
		fields := bytes.Split(raw, []byte{0})
		for i := 0; i+2 < len(fields); i += 3 {
			stored[string(fields[i])] = string(fields[i+2]) == "lfs"
		}
	}
	return stored, nil
}
