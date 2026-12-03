package guard

import (
	"bytes"
	"path"
	"regexp"
	"strings"
)

func realEnvFile(name string) bool {
	switch name {
	case ".env", ".env.local", ".env.development", ".env.staging", ".env.production", ".env.prod":
		return true
	}
	return false
}

func envTemplate(name string) bool {
	stem, suffix := strings.TrimSuffix(name, path.Ext(name)), path.Ext(name)
	switch suffix {
	case ".example", ".sample", ".template":
		return stem == ".env" || strings.HasPrefix(stem, ".env.")
	}
	return false
}

var envKey = regexp.MustCompile(`^[ \t]*(?:export[ \t]+)?([A-Za-z_][A-Za-z0-9_]*)[ \t]*=`)

type envTemplates map[string]map[string]map[string]bool

func (templates envTemplates) add(rel string, raw []byte) {
	dir := path.Dir(rel)
	if templates[dir] == nil {
		templates[dir] = make(map[string]map[string]bool)
	}
	keys := make(map[string]bool)
	for line := range bytes.SplitSeq(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}), []byte{'\n'}) {
		if match := envKey.FindSubmatch(line); match != nil {
			keys[string(match[1])] = true
		}
	}
	templates[dir][rel] = keys
}

func (s *scanner) scanEnvTemplateDrift(templates envTemplates) {
	for _, siblings := range templates {
		if len(siblings) < 2 {
			continue
		}
		allKeys := make(map[string]bool)
		for _, keys := range siblings {
			for key := range keys {
				allKeys[key] = true
			}
		}
		for rel, keys := range siblings {
			for key := range allKeys {
				if !keys[key] {
					s.add(EnvTemplateDrift, rel, 0, key, "missing "+key+" declared in a sibling dotenv template")
				}
			}
		}
	}
}
