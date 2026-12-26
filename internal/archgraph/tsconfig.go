package archgraph

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/repoview"
)

type tsAliasConfig struct {
	baseDir string
	baseURL string
	paths   []tsPathMapping
}

type tsPathMapping struct {
	pattern string
	prefix  string
	suffix  string
	hasStar bool
	baseURL string
	// configDir holds the tsconfig that declares the mapping.
	configDir string
	targets   []string
}

type tsConfigLoader struct {
	view         *repoview.View
	read         func(string, int) ([]byte, error)
	repo         string
	ignore       []string
	allowedFiles map[string]bool
}

func tsConfigPriority(name string) int {
	switch name {
	case "tsconfig.json":
		return 0
	case "tsconfig.base.json":
		return 1
	default:
		return 2
	}
}

func (l tsConfigLoader) load(rel string, chain []string) (tsAliasConfig, error) {
	if len(chain) >= 24 || slices.Contains(chain, rel) {
		return tsAliasConfig{}, fmt.Errorf("tsconfig extends cycle or depth limit at %s", rel)
	}
	if !validRepoPath(rel) || compmap.MatchAnyGlob(l.ignore, rel) || (l.allowedFiles != nil && !l.allowedFiles[rel]) {
		return tsAliasConfig{}, fmt.Errorf("tsconfig extends references unavailable file %q", rel)
	}
	read := l.read
	if read == nil {
		read = func(rel string, max int) ([]byte, error) {
			return compmap.ReadBoundedRegularFile(l.repo, filepath.Join(l.repo, rel), max)
		}
	}
	var doc struct {
		Extends         json.RawMessage `json:"extends"`
		CompilerOptions struct {
			BaseURL *string             `json:"baseUrl"`
			Paths   map[string][]string `json:"paths"`
		} `json:"compilerOptions"`
	}
	if l.view == nil || !l.view.CachedParse(rel, "ts-alias-config", &doc) {
		raw, err := read(rel, maxSourceFileBytes)
		if err != nil {
			return tsAliasConfig{}, err
		}
		if err := json.Unmarshal(cleanJSONC(raw), &doc); err != nil {
			return tsAliasConfig{}, err
		}
		if l.view != nil {
			l.view.CacheParse(rel, "ts-alias-config", doc)
		}
	}

	var parents []string
	if len(doc.Extends) > 0 {
		var single string
		if err := json.Unmarshal(doc.Extends, &single); err == nil {
			parents = []string{single}
		} else if err := json.Unmarshal(doc.Extends, &parents); err != nil {
			return tsAliasConfig{}, fmt.Errorf("invalid extends: %w", err)
		}
	}

	out := tsAliasConfig{baseDir: path.Dir(rel)}
	paths := make(map[string]tsPathMapping)
	for _, parent := range parents {
		if !strings.HasPrefix(parent, "./") && !strings.HasPrefix(parent, "../") {
			continue
		}
		name := path.Join(out.baseDir, parent)
		ancestry := append(chain, rel)
		// A suffix such as .base is part of a common TS config basename.
		if !strings.HasSuffix(name, ".json") && l.allowedFiles != nil && !l.allowedFiles[name] {
			name += ".json"
		}
		tc, err := l.load(name, ancestry)
		if errors.Is(err, os.ErrNotExist) && !strings.HasSuffix(name, ".json") {
			tc, err = l.load(name+".json", ancestry)
		}
		if err != nil {
			return tsAliasConfig{}, fmt.Errorf("extends %q: %w", parent, err)
		}
		if tc.baseURL != "" {
			out.baseURL = tc.baseURL
		}
		for _, mapping := range tc.paths {
			paths[mapping.pattern] = mapping
		}
	}
	if doc.CompilerOptions.BaseURL != nil {
		out.baseURL = path.Join(out.baseDir, filepath.ToSlash(*doc.CompilerOptions.BaseURL))
	}
	for pattern, targets := range doc.CompilerOptions.Paths {
		prefix, suffix, hasStar := strings.Cut(pattern, "*")
		paths[pattern] = tsPathMapping{pattern: pattern, prefix: prefix, suffix: suffix, hasStar: hasStar, targets: targets, baseURL: out.baseDir, configDir: out.baseDir}
	}
	for _, mapping := range paths {
		if out.baseURL != "" {
			mapping.baseURL = out.baseURL
		}
		out.paths = append(out.paths, mapping)
	}
	sort.Slice(out.paths, func(i, j int) bool {
		a, b := out.paths[i], out.paths[j]
		if a.hasStar != b.hasStar {
			return !a.hasStar
		}
		if len(a.prefix) != len(b.prefix) {
			return len(a.prefix) > len(b.prefix)
		}
		return a.pattern < b.pattern
	})
	return out, nil
}

func cleanJSONC(raw []byte) []byte {
	lexer := jsLexer{src: string(raw), line: 1}
	clean := make([]byte, 0, len(raw))
	for lexer.pos < len(raw) {
		start := lexer.pos
		if lexer.skipComment() {
			clean = append(clean, ' ')
			continue
		}
		if raw[start] == '"' {
			lexer.quoted('"')
		} else {
			lexer.pos++
		}
		clean = append(clean, raw[start:lexer.pos]...)
	}
	lexer = jsLexer{src: string(clean), line: 1}
	out := make([]byte, 0, len(clean))
	for lexer.pos < len(clean) {
		start := lexer.pos
		if clean[start] == '"' {
			lexer.quoted('"')
		} else {
			lexer.pos++
			if clean[start] == ',' {
				rest := bytes.TrimLeft(clean[lexer.pos:], " \t\r\n")
				if len(rest) > 0 && (rest[0] == '}' || rest[0] == ']') {
					continue
				}
			}
		}
		out = append(out, clean[start:lexer.pos]...)
	}
	return out
}

func matchingTSConfig(relFile string, configs []tsAliasConfig) *tsAliasConfig {
	for i := range configs {
		dir := configs[i].baseDir
		if dir == "." || strings.HasPrefix(relFile, dir+"/") {
			return &configs[i]
		}
	}
	return nil
}
