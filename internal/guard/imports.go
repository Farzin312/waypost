package guard

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/repoview"
)

const (
	dataImportWarn  = 2 << 20
	dataImportLimit = 10 << 20
)

var importedJSON = regexp.MustCompile(`(?:\bfrom|\bimport|\brequire)\s*\(?\s*["']([^"'\n]+\.(?:json|geojson))["']`)

// scanDataImports finds modules that import a large data file as code. Every
// program, test and type check that reaches such a module loads all of it.
func (s *scanner) scanDataImports(view *repoview.View, ignored func(string) bool) {
	large := false
	data := make(map[string][]string) // By file name.
	for _, rel := range view.Paths() {
		if ext := path.Ext(rel); (ext == ".json" || ext == ".geojson") && view.Files[rel].Regular() {
			data[path.Base(rel)] = append(data[path.Base(rel)], rel)
			large = large || view.Files[rel].Size > dataImportWarn
		}
	}
	if !large {
		return
	}
	for _, rel := range view.Paths() {
		if !slices.Contains([]string{".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts", ".vue", ".svelte"}, path.Ext(rel)) ||
			!view.Files[rel].Regular() || ignored(rel) || excluded(rel) || testFile(rel) {
			continue
		}
		raw, err := view.Read(rel, maxFileBytes)
		if err != nil {
			continue // The file scan reports it.
		}
		matches := importedJSON.FindAllSubmatchIndex(raw, -1)
		if len(matches) == 0 {
			continue
		}
		scripted := scriptCode(raw, false)
		for _, m := range matches {
			// Comments and strings are blank in scripted.
			target := importedFile(rel, string(raw[m[2]:m[3]]), data)
			if scripted[m[0]] == ' ' || target == "" || view.Files[target].Size <= dataImportWarn || securityAllowed(raw, m[0]) {
				continue
			}
			code, size := DataImportWarn, view.Files[target].Size
			if size > dataImportLimit && raw[m[2]] == '.' { // An alias may point elsewhere.
				code = DataImportLimit
			}
			s.add(code, rel, sourceLine(raw, m[0]), target, fmt.Sprintf("imports %s (%d MiB), so every test and type check that reaches this module loads it; read it at run time or split it", target, size>>20))
		}
	}
}

// importedFile resolves a relative path, or an alias such as @/data/x.json by
// the part after its first segment. It gives up on an alias that fits two files.
func importedFile(from, spec string, data map[string][]string) (target string) {
	files := data[path.Base(spec)]
	if strings.HasPrefix(spec, ".") {
		if target = path.Join(path.Dir(from), spec); slices.Contains(files, target) {
			return target
		}
		return ""
	}
	_, rest, _ := strings.Cut(spec, "/")
	if !strings.Contains(rest, "/") {
		return ""
	}
	for _, file := range files {
		if strings.HasSuffix("/"+file, "/"+rest) {
			if target != "" {
				return ""
			}
			target = file
		}
	}
	return target
}
