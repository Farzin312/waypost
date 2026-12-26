package archgraph

import (
	"go/parser"
	"go/token"
	"path"
	"strconv"
	"strings"
)

type goModuleInfo struct {
	dirRel     string
	modulePath string
}

func goModulePath(src []byte) string {
	for line := range strings.SplitSeq(string(src), "\n") {
		line, _, _ = strings.Cut(line, "//")
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "module" {
			return strings.Trim(fields[1], `"`)
		}
	}
	return ""
}

func extractGoImports(relFile string, src []byte) []parsedRef {
	fset := token.NewFileSet()
	file, _ := parser.ParseFile(fset, relFile, src, parser.ImportsOnly)
	if file == nil {
		return nil
	}
	refs := make([]parsedRef, 0, len(file.Imports))
	for _, imp := range file.Imports {
		if imp.Path == nil {
			continue
		}
		val, err := strconv.Unquote(imp.Path.Value)
		if err != nil || val == "" {
			continue
		}
		line := fset.PositionFor(imp.Pos(), false).Line
		refs = append(refs, parsedRef{line: line, spec: val})
	}
	return refs
}

func resolveGoPackage(from, spec string, modules []goModuleInfo, packages map[string][]string) string {
	// A nested module can share its module name with another fixture or module.
	// Prefer the importer's enclosing module when both names resolve.
	target := ""
	bestModuleLen, bestDirLen := 0, 0
	for _, mod := range modules {
		if len(mod.modulePath) < bestModuleLen {
			break
		}
		sub, ok := strings.CutPrefix(spec, mod.modulePath)
		if !ok || (sub != "" && !strings.HasPrefix(sub, "/")) {
			continue
		}
		dir := path.Join(mod.dirRel, strings.TrimPrefix(sub, "/"))
		if len(packages[dir]) == 0 {
			continue
		}
		enclosing := 0
		if mod.dirRel == "." || strings.HasPrefix(from, mod.dirRel+"/") {
			enclosing = len(mod.dirRel)
		}
		if target == "" || enclosing > bestDirLen {
			target = dir
			bestModuleLen, bestDirLen = len(mod.modulePath), enclosing
		}
	}
	return target
}
