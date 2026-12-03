package outdated

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

type pathVersion struct {
	path, version string
}

func shadowedWaypost(dir string, runner toolRunner) []ToolNote {
	var found []pathVersion
	var files []os.FileInfo
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		if entry == "" || !filepath.IsAbs(entry) {
			continue
		}
		candidate := filepath.Join(entry, "waypost")
		bin, err := exec.LookPath(candidate)
		if err != nil {
			continue
		}
		info, err := os.Stat(bin)
		if err != nil || slices.ContainsFunc(files, func(other os.FileInfo) bool { return os.SameFile(info, other) }) {
			continue
		}
		files = append(files, info)
		found = append(found, pathVersion{path: bin})
	}
	if len(found) < 2 {
		return nil
	}
	var latest pathVersion
	for i := range found {
		v := &found[i]
		raw, _, err := runner(dir, v.path, "--version")
		fields := strings.Fields(string(raw))
		if err != nil || len(fields) < 2 || fields[0] != "waypost" {
			continue
		}
		v.version = fields[1]
		if semverParts(strings.TrimPrefix(v.version, "v")) == nil {
			v.version = ""
			continue
		}
		if latest.version == "" || updateKind(latest.version, v.version) != "unknown" {
			latest = *v
		}
	}
	var notes []ToolNote
	for i, v := range found {
		if v.version == "" || updateKind(v.version, latest.version) == "unknown" {
			continue
		}
		detail := fmt.Sprintf("older waypost %s at %s on PATH; %s at %s", v.version, v.path, latest.version, latest.path)
		if i == 0 {
			detail = fmt.Sprintf("PATH selects older waypost %s at %s ahead of %s at %s", v.version, v.path, latest.version, latest.path)
		}
		notes = append(notes, ToolNote{Tool: "waypost", Detail: detail})
	}
	return notes
}
