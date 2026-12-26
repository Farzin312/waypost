package cleanup

import (
	"bytes"
	"cmp"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/archgraph"
	"github.com/Farzin312/waypost/internal/gitdiff"
)

// coverage doubts silence from a graph that could not have heard anything.
func (e *evaluation) coverage(t *target) {
	blind, first := 0, ""
	for _, rel := range t.files {
		if unseenCode(rel) && !e.graph.Scanned(rel) {
			if blind++; first == "" {
				first = rel
			}
		}
	}
	if blind > 0 {
		gap := fmt.Sprintf("%d of its files are in a language or format whose users the import graph cannot see, the first is %s", blind, first)
		t.CoverageGaps = append(t.CoverageGaps, gap)
		t.because("graph_blind", "%s", gap)
	}
	if n := len(e.graph.ScanErrors); n > 0 {
		t.because("scan_errors", "%d files of this repository could not be scanned for imports", n)
	}
}

// unseenExtensions are languages whose imports the graph does not read, and
// Unreal assets and build files, which load each other by name. Tests count too:
// what a test folder holds is just as invisible.
var unseenExtensions = []string{
	".c", ".cc", ".cpp", ".cxx", ".h", ".hh", ".hpp", ".inl", ".m", ".mm", ".java", ".kt", ".kts", ".swift", ".rb", ".php", ".cs", ".vue", ".svelte",
	".scala", ".dart", ".ex", ".exs", ".lua", ".zig", ".sql", ".proto", ".graphql", ".uasset", ".umap", ".uproject", ".uplugin", ".ush", ".usf",
}

func unseenCode(rel string) bool {
	return slices.Contains(unseenExtensions, strings.ToLower(path.Ext(rel))) && !archgraph.IsSupportedSource(rel)
}

// uncommitted looks at the last commit, the index and the disk. A staged edit or
// deletion is as easy to lose as one that is only on disk.
func (e *evaluation) uncommitted(t *target) {
	if !e.git {
		t.because("no_git", "this folder is not a Git repository, so nothing could bring it back")
		return
	}
	dirty := t.untracked
	for rel := range e.changed {
		if t.inside(rel) {
			dirty++
		}
	}
	for _, rel := range t.files {
		if !e.p.View.Files[rel].Clean && !e.changed[rel] {
			dirty++
		}
	}
	if dirty > 0 {
		t.because("uncommitted", "%d file(s) hold work that no commit has", dirty)
	}
}

// uncommittedPaths lists the files that differ between the last commit, the
// index and the disk, with those that only the last commit still has.
func uncommittedPaths(repo string) (map[string]bool, error) {
	changed, err := gitdiff.WorktreeChanges(repo)
	if err != nil {
		return nil, fmt.Errorf("list changed files: %w", err)
	}
	list := []string{"diff-index", "--cached", "--relative", "--no-renames", "--no-ext-diff", "--no-textconv", "--name-only", "-z", "HEAD", "--", "."}
	if _, err := gitdiff.ResolveCommit(repo, "HEAD"); err != nil {
		list = []string{"ls-files", "-z", "--", "."} // nothing is committed yet
	}
	raw, err := gitdiff.Git(repo, list...)
	if err != nil {
		return nil, fmt.Errorf("list staged files: %w", err)
	}
	for name := range bytes.SplitSeq(raw, []byte{0}) {
		if len(name) > 0 {
			changed[string(name)] = true
		}
	}
	return changed, nil
}

// pathStart is what a script writes before a path: $ROOT/, ${ROOT}/, "$ROOT"/,
// ./ or ../.
const pathStart = `(\$([A-Za-z_][A-Za-z0-9_]*|\{[^}]*\})["']?/)?(\.{0,2}/)*`

// folderPattern finds a folder used as a path. A bare word such as web is
// everywhere, so it counts only before a slash or between quotes.
func folderPattern(root string) string {
	name := pathStart + regexp.QuoteMeta(root)
	if strings.Contains(root, "/") {
		return `(^|[^A-Za-z0-9_./-])` + name + `(/|[^A-Za-z0-9_-]|$)`
	}
	return `((^|[^A-Za-z0-9_./-])` + name + `/|["'](\./)?` + regexp.QuoteMeta(root) + `["'])`
}

// wordPattern finds a folder that stands alone as a word of a command. It is
// for files that run commands, never for prose. ${old} is a variable, {old,new}
// is not.
func wordPattern(root string) string {
	return "(^|[^$][{]|[[:space:]=:;&|()}<>,\"'`])" + pathStart + regexp.QuoteMeta(root) + "([[:space:];&|(){}<>,:\"'`]|$)"
}

// executable reports files whose words are commands or paths.
func (e *evaluation) executable(rel string) bool {
	base, ext := strings.ToLower(path.Base(rel)), strings.ToLower(path.Ext(rel))
	switch {
	case ext == ".md" || ext == ".mdx" || ext == ".rst":
		return false
	case strings.HasPrefix(rel, ".github/") || strings.HasPrefix(rel, ".circleci/") || strings.HasPrefix(rel, ".husky/"):
		return true
	case strings.HasPrefix(base, "dockerfile") || strings.HasPrefix(base, "docker-compose") || strings.HasPrefix(base, "compose."):
		return true
	case slices.Contains([]string{"makefile", "gnumakefile", "justfile", "taskfile.yml", "taskfile.yaml", "procfile", "jenkinsfile", "package.json", "cmakelists.txt", ".gitlab-ci.yml", "action.yml", "action.yaml"}, base):
		return true
	}
	return e.p.View.Files[rel].Mode == "100755" || slices.Contains([]string{".sh", ".bash", ".zsh", ".fish", ".ps1", ".bat", ".cmd", ".mk", ".cmake", ".gradle"}, ext)
}

// grep searches the tracked files and the new ones that Git does not ignore. A
// script is in use from the moment it is written.
func (e *evaluation) grep(pattern string) ([]string, error) {
	raw, err := gitdiff.Git(e.p.View.Repo, "grep", "--untracked", "-l", "-z", "-I", "-E", "--no-color", "--no-textconv", "-e", pattern, "--", ".")
	if err != nil {
		if err.Error() == "exit status 1" { // nothing matched
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for name := range bytes.SplitSeq(raw, []byte{0}) {
		if len(name) > 0 {
			out = append(out, string(name))
		}
	}
	return out, nil
}

// named looks for the folder in scripts, workflows and settings, which use it
// without an import. Prose that mentions it is only reported.
func (e *evaluation) named(t *target) {
	root := path.Clean(t.Path)
	if !e.git || root == "." || root == "" || len(t.files) == 0 {
		return
	}
	found, err := e.grep(folderPattern(root))
	words, wordErr := e.grep(wordPattern(root))
	if err = cmp.Or(err, wordErr); err != nil {
		t.because("named_by", "the files that may name it could not be searched: %v", err)
		return
	}
	for _, rel := range words {
		if e.executable(rel) && !slices.Contains(found, rel) {
			found = append(found, rel)
		}
	}
	slices.Sort(found)
	var users, pages []string
	for _, rel := range found {
		switch base := path.Base(rel); {
		case rel == "" || t.inside(rel) || strings.HasPrefix(rel, ".waypost") || base == ".gitignore" || base == ".gitattributes" || base == "CODEOWNERS":
		case !e.executable(rel) && slices.Contains([]string{".md", ".mdx", ".txt", ".rst"}, strings.ToLower(path.Ext(rel))):
			pages = append(pages, rel)
		case e.stages[e.p.Map.PrimaryOwner(rel)] == "":
			users = append(users, rel)
		}
	}
	if n := len(users); n > 0 {
		t.because("named_by", "%d active file(s) name it without importing it: %s", n, strings.Join(users[:min(n, maxListed)], ", "))
	}
	if n := len(pages); n > 0 {
		t.CoverageGaps = append(t.CoverageGaps, fmt.Sprintf("%d page(s) mention it and would need an edit: %s", n, strings.Join(pages[:min(n, maxListed)], ", ")))
	}
}
