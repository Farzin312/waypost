package guard

import (
	"bytes"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repoview"
)

const mediaHeaderBytes = 4096

// mediaFile names formats that can be binary. Text variants, such as ASCII FBX or
// a YAML .asset, are still scanned because binaryMedia checks the content. It omits
// .ts and .mts, which are source here as well as video containers.
func mediaFile(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".mov", ".mkv", ".avi", ".m4v", ".webm", ".mpg", ".mpeg", ".m2ts", ".mxf", ".wmv", ".flv", ".3gp", ".braw", ".r3d",
		".wav", ".mp3", ".m4a", ".aac", ".flac", ".ogg", ".opus", ".aif", ".aiff", ".wma", ".caf",
		".cr2", ".cr3", ".crw", ".nef", ".nrw", ".arw", ".sr2", ".dng", ".raf", ".orf", ".rw2", ".pef", ".srw", ".3fr", ".iiq", ".x3f",
		".tif", ".tiff", ".heic", ".heif", ".avif", ".bmp", ".exr", ".psd",
		// Game engines, models, textures, audio banks and fonts.
		".uasset", ".umap", ".ubulk", ".uexp", ".pak", ".ucas", ".utoc", ".asset", ".unitypackage", ".res", ".scn",
		".fbx", ".glb", ".blend", ".blend1", ".abc", ".usdc", ".usdz", ".vdb", ".mb", ".max", ".c4d", ".ztl", ".zpr", ".spp", ".sbsar",
		".dds", ".ktx", ".ktx2", ".basis", ".tga", ".lkr", ".bank", ".bnk", ".wem",
		".ttf", ".otf", ".ttc", ".eot":
		return true
	}
	return false
}

// packedFile names formats that are never source text.
func packedFile(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico", ".pdf", ".zip", ".gz", ".tar", ".mp4", ".woff", ".woff2", ".exe":
		return true
	}
	return false
}

// binaryMedia checks the header of local media and bounded Git blobs. Oversize
// media blobs in Git exceed the scan budget and are excluded by suffix only.
func binaryMedia(view *repoview.View, file repoview.File) bool {
	if !mediaFile(file.Path) {
		return false
	}
	var header []byte
	var err error
	switch {
	case view.Kind == "worktree":
		header, err = worktreeHeader(view.Repo, file.Path)
	case file.Size > maxFileBytes:
		return true // Git cannot return only the header of a blob.
	default:
		header, err = view.Read(file.Path, maxFileBytes)
	}
	if err != nil || bytes.HasPrefix(header, []byte{0xff, 0xfe}) || bytes.HasPrefix(header, []byte{0xfe, 0xff}) {
		return false // UTF-16 text also contains NUL bytes.
	}
	return bytes.IndexByte(header[:min(mediaHeaderBytes, len(header))], 0) >= 0
}

func worktreeHeader(repo, rel string) ([]byte, error) {
	if err := repopath.CheckRegular(repo, rel); err != nil {
		return nil, err
	}
	file, err := os.OpenInRoot(repo, filepath.FromSlash(rel))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, mediaHeaderBytes))
}
