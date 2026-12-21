package archgraph

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"gopkg.in/yaml.v3"
)

// nodePackage is a workspace member. Package managers link it into node_modules,
// so an import by name reaches repository source without a tsconfig alias.
type nodePackage struct {
	dir     string
	name    string
	exports map[string][]string // Subpath to targets, in declaration order. Nil without the field.
	entries []string
}

type nodeWorkspace struct {
	root     string
	packages map[string]nodePackage
}

type nodeWorkspaces struct {
	list []nodeWorkspace // Innermost first.
	// dependencies holds the declared versions of each package directory.
	dependencies map[string]map[string]string
}

// nodeManifest keeps fields raw. Tools give several of them more than one shape.
type nodeManifest map[string]json.RawMessage

// paths reads a string or a list of strings.
func (m nodeManifest) paths(field string) []string {
	var one string
	var list []string
	if json.Unmarshal(m[field], &one) == nil && one != "" {
		return []string{one}
	}
	if json.Unmarshal(m[field], &list) != nil {
		return nil
	}
	return list
}

func (m nodeManifest) dependencies() map[string]string {
	all := make(map[string]string)
	for _, field := range []string{"peerDependencies", "devDependencies", "optionalDependencies", "dependencies"} {
		var group map[string]string
		if json.Unmarshal(m[field], &group) == nil {
			maps.Copy(all, group)
		}
	}
	return all
}

func loadNodeWorkspaces(manifests []string, read func(string, int) ([]byte, error)) (nodeWorkspaces, []string) {
	parsed := make(map[string]nodeManifest)
	patterns := make(map[string][]string)
	broken := make(map[string]error)
	slices.Sort(manifests) // package.json sorts before pnpm-workspace.yaml, which takes precedence.
	for _, rel := range manifests {
		dir := path.Dir(rel)
		raw, err := read(rel, maxSourceFileBytes)
		if err != nil {
			broken[rel] = err
			continue
		}
		if path.Base(rel) == "pnpm-workspace.yaml" {
			var doc struct{ Packages []string }
			if err := yaml.Unmarshal(raw, &doc); err != nil {
				broken[rel] = err
			} else if doc.Packages != nil {
				patterns[dir] = doc.Packages
			}
			continue
		}
		var manifest nodeManifest
		if err := json.Unmarshal(raw, &manifest); err != nil {
			broken[rel] = err
			continue
		}
		parsed[dir] = manifest
		var object struct{ Packages []string }
		if list := manifest.paths("workspaces"); list != nil {
			patterns[dir] = list
		} else if json.Unmarshal(manifest["workspaces"], &object) == nil {
			patterns[dir] = object.Packages
		}
	}
	workspaces := nodeWorkspaces{dependencies: make(map[string]map[string]string)}
	var problems []string
	for root, globs := range patterns {
		ws := nodeWorkspace{root: root, packages: make(map[string]nodePackage)}
		for _, rel := range manifests {
			dir := path.Dir(rel)
			if path.Base(rel) != "package.json" || dir == root || !workspaceMember(root, dir, globs) {
				continue
			}
			if err := broken[rel]; err != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", rel, err))
				continue
			}
			manifest := parsed[dir]
			workspaces.dependencies[dir] = manifest.dependencies()
			var name string
			_ = json.Unmarshal(manifest["name"], &name)
			if _, exists := ws.packages[name]; name == "" || exists {
				continue
			}
			pkg := nodePackage{dir: dir, name: name, exports: exportTargets(manifest["exports"])}
			for _, field := range []string{"source", "module", "main", "types", "typings"} {
				pkg.entries = append(pkg.entries, manifest.paths(field)...)
			}
			ws.packages[name] = pkg
		}
		if manifest := parsed[root]; manifest != nil {
			workspaces.dependencies[root] = manifest.dependencies()
		}
		workspaces.list = append(workspaces.list, ws)
	}
	slices.SortFunc(workspaces.list, func(a, b nodeWorkspace) int {
		if n := len(b.root) - len(a.root); n != 0 {
			return n
		}
		return strings.Compare(a.root, b.root)
	})
	return workspaces, problems
}

func workspaceMember(root, dir string, patterns []string) bool {
	rel := dir
	if root != "." {
		var ok bool
		if rel, ok = strings.CutPrefix(dir, root+"/"); !ok {
			return false
		}
	}
	member := false
	for _, pattern := range patterns {
		glob, exclude := strings.CutPrefix(pattern, "!")
		for _, option := range expandBraces(glob, 64) {
			if compmap.MatchGlob(strings.TrimSuffix(strings.TrimPrefix(option, "./"), "/"), rel) {
				member = !exclude
			}
		}
	}
	return member
}

// expandBraces lists the options of {a,b} groups, up to limit patterns.
func expandBraces(glob string, limit int) []string {
	open := strings.IndexByte(glob, '{')
	if open < 0 || limit <= 1 {
		return []string{glob}
	}
	depth, start := 0, open+1
	var options []string
	for i := open; i < len(glob); i++ {
		switch c := glob[i]; {
		case c == '{':
			depth++
		case c == ',' && depth == 1, c == '}' && depth == 1:
			options = append(options, glob[start:i])
			start = i + 1
			if c == ',' {
				continue
			}
			var out []string
			for _, option := range options {
				if len(out) >= limit {
					break
				}
				out = append(out, expandBraces(glob[:open]+option+glob[i+1:], limit-len(out))...)
			}
			return out
		case c == '}':
			depth--
		}
	}
	return []string{glob}
}

// exportTargets flattens conditions. Which one applies depends on the bundler,
// so the resolver takes the first target that is source in this repository.
// A key without targets blocks its subpath.
func exportTargets(raw json.RawMessage) map[string][]string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	leaves := func(raw json.RawMessage) []string {
		runtime, declarations := exportLeaves(raw, 0)
		return append(runtime, declarations...)
	}
	keys, values, err := orderedObject(raw)
	if err != nil || !slices.ContainsFunc(keys, func(key string) bool { return strings.HasPrefix(key, ".") }) {
		return map[string][]string{".": leaves(raw)}
	}
	out := make(map[string][]string)
	for i, key := range keys {
		out[key] = leaves(values[i])
	}
	return out
}

// exportLeaves separates type declarations, which matter only when no runtime
// target is source.
func exportLeaves(raw json.RawMessage, depth int) (runtime, declarations []string) {
	if depth > 8 {
		return nil, nil
	}
	var leaf string
	if json.Unmarshal(raw, &leaf) == nil {
		if leaf == "" { // null blocks a subpath
			return nil, nil
		}
		return []string{leaf}, nil
	}
	var items []json.RawMessage
	var conditions []string
	if json.Unmarshal(raw, &items) != nil {
		conditions, items, _ = orderedObject(raw)
	}
	for i, item := range items {
		code, types := exportLeaves(item, depth+1)
		if conditions != nil && (conditions[i] == "types" || strings.HasPrefix(conditions[i], "types@")) {
			code, types = nil, append(code, types...)
		}
		runtime, declarations = append(runtime, code...), append(declarations, types...)
	}
	return runtime, declarations
}

func orderedObject(raw json.RawMessage) (keys []string, values []json.RawMessage, err error) {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return nil, nil, errors.New("not an object")
	}
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return nil, nil, err
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, nil, err
		}
		keys, values = append(keys, token.(string)), append(values, value)
	}
	return keys, values, nil
}

// resolveWorkspaceImport maps a bare package import to repository source. Only
// the innermost workspace around the importer counts: it installs its own
// packages, and an outer member can share a name with one of them.
func resolveWorkspaceImport(from, spec string, workspaces nodeWorkspaces, fileSet map[string]bool) string {
	if spec == "" || strings.HasPrefix(spec, ".") || strings.HasPrefix(spec, "/") {
		return ""
	}
	parts := strings.SplitN(spec, "/", 3)
	name, sub := parts[0], strings.Join(parts[1:], "/")
	if strings.HasPrefix(spec, "@") {
		if len(parts) < 2 {
			return ""
		}
		name, sub = parts[0]+"/"+parts[1], strings.Join(parts[2:], "/")
	}
	name = workspaces.linked(from, name)
	for _, ws := range workspaces.list {
		if ws.root != "." && !strings.HasPrefix(from, ws.root+"/") {
			continue
		}
		pkg, ok := ws.packages[name]
		if !ok {
			return ""
		}
		for _, target := range pkg.targets(sub) {
			for _, candidate := range sourceCandidates(pkg.dir, target) {
				if file := resolveTSFile(candidate, fileSet); file != "" {
					return file
				}
			}
		}
		return ""
	}
	return ""
}

// linked follows the version that the importing package declares. An alias or a
// remote source takes the name away from the workspace, and workspace:other@*
// gives it to another member.
func (w nodeWorkspaces) linked(from, name string) string {
	for dir := path.Dir(from); ; dir = path.Dir(dir) {
		if declared, ok := w.dependencies[dir][name]; ok {
			if rest, ok := strings.CutPrefix(declared, "workspace:"); ok {
				if at := strings.LastIndexByte(rest, '@'); at > 0 {
					return rest[:at]
				}
				return name
			}
			for _, remote := range []string{"npm:", "jsr:", "http:", "https:", "git:", "git+", "git@", "github:", "gitlab:", "bitbucket:"} {
				if strings.HasPrefix(declared, remote) {
					return ""
				}
			}
			return name
		}
		if dir == "." {
			return name
		}
	}
}

func (p nodePackage) targets(sub string) []string {
	key := "."
	if sub != "" {
		key = "./" + sub
	}
	targets, exported := p.exports[key]
	if !exported {
		// The most specific pattern wins, as in Node.
		var best, matched string
		for pattern := range p.exports {
			prefix, suffix, star := strings.Cut(pattern, "*")
			if !star || len(key) < len(prefix)+len(suffix) || !strings.HasPrefix(key, prefix) || !strings.HasSuffix(key, suffix) {
				continue
			}
			bestPrefix, _, _ := strings.Cut(best, "*")
			if best == "" || len(prefix) > len(bestPrefix) || len(prefix) == len(bestPrefix) && len(pattern) > len(best) {
				best, matched = pattern, key[len(prefix):len(key)-len(suffix)]
			}
		}
		if best != "" {
			for _, target := range p.exports[best] {
				targets = append(targets, strings.ReplaceAll(target, "*", matched))
			}
		}
	}
	// Node refuses a path that exports leaves out or blocks.
	if p.exports != nil && len(targets) == 0 {
		return nil
	}
	targets = slices.Clone(targets)
	// An exported path can name build output that is not in the repository.
	if sub != "" {
		return append(targets, sub, "src/"+sub)
	}
	for _, entry := range p.entries {
		if entry != "" {
			targets = append(targets, entry)
		}
	}
	return append(targets, "src/index", "index")
}

// sourceCandidates also tries src for an entry that names untracked build output.
func sourceCandidates(dir, target string) []string {
	target = path.Clean(target)
	if target == ".." || strings.HasPrefix(target, "../") || path.IsAbs(target) {
		return nil
	}
	out := []string{path.Join(dir, target)}
	first, rest, nested := strings.Cut(target, "/")
	if nested && (first == "dist" || first == "build" || first == "lib" || first == "out") {
		rest = strings.TrimSuffix(rest, ".d.ts")
		for _, format := range []string{"esm/", "cjs/", "es/", "types/"} {
			rest = strings.TrimPrefix(rest, format)
		}
		out = append(out, path.Join(dir, "src", rest))
	}
	return out
}
