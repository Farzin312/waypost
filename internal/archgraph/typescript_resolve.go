package archgraph

import (
	"path"
	"path/filepath"
	"strings"
)

func resolveTSImport(fromFile, spec string, tc *tsAliasConfig, fileSet map[string]bool) string {
	// Strip query/hash suffixes (e.g. ?raw).
	if len(spec) > 0 {
		if idx := strings.IndexAny(spec[1:], "?#"); idx >= 0 {
			spec = spec[:idx+1]
		}
	}
	if spec == "" {
		return ""
	}

	var candidates []string
	if strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") {
		dir := filepath.ToSlash(filepath.Dir(fromFile))
		joined := filepath.ToSlash(filepath.Clean(filepath.Join(dir, spec)))
		if !strings.HasPrefix(joined, "../") && joined != ".." {
			candidates = append(candidates, joined)
		}
	} else if tc != nil {
		// Try tsconfig paths aliases first. TypeScript reads them relative to an
		// inherited baseUrl. Bundlers and TypeScript without baseUrl read them
		// relative to the config that declares them, so try that next.
		var declared []string
		add := func(m tsPathMapping, target string) {
			if joined := path.Join(m.baseURL, target); !outsideRoot(joined) {
				candidates = append(candidates, joined)
			}
			if joined := path.Join(m.configDir, target); m.configDir != m.baseURL && !outsideRoot(joined) {
				declared = append(declared, joined)
			}
		}
		for _, m := range tc.paths {
			if m.hasStar {
				if strings.HasPrefix(spec, m.prefix) && strings.HasSuffix(spec, m.suffix) && len(spec) >= len(m.prefix)+len(m.suffix) {
					matched := spec[len(m.prefix) : len(spec)-len(m.suffix)]
					for _, t := range m.targets {
						add(m, strings.Replace(t, "*", matched, 1))
					}
				}
			} else if spec == m.prefix {
				for _, t := range m.targets {
					add(m, t)
				}
			}
		}
		candidates = append(candidates, declared...)
		// Fallback to baseUrl lookup if no alias matched (skipping bare scoped external packages unless file exists).
		if len(candidates) == 0 && tc.baseURL != "" {
			joined := filepath.ToSlash(filepath.Clean(filepath.Join(tc.baseURL, spec)))
			if !strings.HasPrefix(joined, "../") && joined != ".." {
				candidates = append(candidates, joined)
			}
		}
	}

	for _, base := range candidates {
		if file := resolveTSFile(strings.TrimPrefix(base, "./"), fileSet); file != "" {
			return file
		}
	}
	return ""
}

func outsideRoot(p string) bool { return p == ".." || strings.HasPrefix(p, "../") }

func resolveTSFile(base string, fileSet map[string]bool) string {
	if fileSet[base] {
		return base
	}
	// ESM TypeScript imports often write `./foo.js` to reference `./foo.ts` / `./foo.tsx`.
	for _, jsExt := range []string{".js", ".jsx", ".mjs", ".cjs"} {
		if stem, ok := strings.CutSuffix(base, jsExt); ok {
			for _, tsExt := range []string{".ts", ".tsx", ".mts", ".cts"} {
				if fileSet[stem+tsExt] {
					return stem + tsExt
				}
			}
		}
	}
	tsExts := []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".mts", ".cts", ".d.ts"}
	for _, suffix := range []string{"", "/index"} {
		for _, ext := range tsExts {
			if fileSet[base+suffix+ext] {
				return base + suffix + ext
			}
		}
	}
	return ""
}
