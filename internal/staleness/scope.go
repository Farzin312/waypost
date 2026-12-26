package staleness

import (
	"bytes"
	"errors"
	"path"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/gitdiff"
)

const (
	maxFileBytes = 1 << 20
	// A file that a blocking rule cannot search fails verification, so the limit
	// leaves room for large data files.
	maxBlockingFileBytes = 16 << 20
	maxReadBytes         = 64 << 20 // for blocking rules, and again for the others
)

var errOverLimit = errors.New("over the size limit")

// history keeps the old name on purpose. Waypost's own files hold it too.
var history = compmap.CompileGlobs([]string{
	"docs/decisions/**", "adr/**", "design/decisions.md", "**/CHANGELOG*", "**/archive/**", ".waypost*", ".waypost*/**",
})

func historical(rel string) bool { return compmap.MatchCompiled(history, rel) }

// noise is text that nobody writes by hand or that must not change.
func noise(rel string) bool {
	name := path.Base(rel)
	if slices.Contains([]string{"package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "go.sum", "Cargo.lock"}, name) ||
		strings.HasSuffix(name, ".lock") || strings.Contains(name, ".min.") {
		return true
	}
	if strings.HasPrefix(rel, ".agents/") {
		return false // a skill can be named build or vendor
	}
	for dir := range strings.SplitSeq(path.Dir(rel), "/") {
		if slices.Contains([]string{"migrations", "node_modules", "vendor", "vendored", "generated", "dist", "build", ".next", "coverage", ".venv", "target"}, dir) {
			return true
		}
	}
	return false
}

// media files hold no text that names a tool, whatever their size.
func media(rel string) bool {
	return slices.Contains([]string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".ico", ".icns", ".psd", ".tif", ".tiff",
		".mp3", ".wav", ".ogg", ".flac", ".m4a", ".mp4", ".mov", ".webm", ".pdf", ".zip", ".gz", ".tar", ".tgz", ".7z", ".br",
		".woff", ".woff2", ".ttf", ".otf", ".wasm", ".glb", ".gltf", ".fbx", ".blend", ".obj", ".stl", ".uasset", ".umap", ".pak",
		".uexp", ".ubulk", ".heic", ".bmp", ".tga", ".exr", ".aac", ".mkv", ".avi", ".zst", ".xz", ".rar", ".jar", ".class", ".pyc", ".safetensors", ".gguf",
		".exe", ".dll", ".so", ".dylib", ".a", ".o", ".bin", ".dat", ".db", ".sqlite", ".parquet", ".onnx"}, strings.ToLower(path.Ext(rel)))
}

func unreadable(raw []byte) bool {
	if bytes.IndexByte(raw[:min(len(raw), 8000)], 0) >= 0 {
		return true
	}
	for n, line := range bytes.SplitN(raw[:min(len(raw), 8000)], []byte("\n"), 11) {
		if n < 10 && (bytes.Contains(line, []byte("Code generated")) && bytes.Contains(line, []byte("DO NOT EDIT")) ||
			bytes.HasPrefix(bytes.TrimSpace(line), []byte("// @generated"))) {
			return true
		}
	}
	return false
}

// Renames maps each new path to its old one. Git reports paths from the root of
// the worktree; prefix is the project's directory below it.
func Renames(changes []gitdiff.Change, prefix string) map[string]string {
	if prefix = strings.Trim(prefix, "/"); prefix != "" && prefix != "." {
		prefix += "/"
	} else {
		prefix = ""
	}
	out := make(map[string]string)
	for _, ch := range changes {
		next, ok := strings.CutPrefix(ch.Path, prefix)
		old, from := strings.CutPrefix(ch.OldPath, prefix)
		if strings.HasPrefix(ch.Status, "R") && ok && from && old != "" {
			out[next] = old
		}
	}
	return out
}
