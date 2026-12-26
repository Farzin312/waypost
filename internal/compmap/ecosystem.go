package compmap

import (
	"bufio"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/Farzin312/waypost/internal/repoview"
	"gopkg.in/yaml.v3"
)

// DiscoveredSkill describes a local AAIF SKILL.md discovered under .agents/skills/
// without executing any code.
type DiscoveredSkill struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	Description string `json:"description,omitempty"`
}

// EcosystemInfo summarizes detected agent standards and verification tooling in the repo.
type EcosystemInfo struct {
	HasAgentsMD         bool              `json:"has_agents_md"`
	HasClaudeMD         bool              `json:"has_claude_md"`
	HasBounds           bool              `json:"has_bounds"`
	HasGitleaks         bool              `json:"has_gitleaks"`
	HasGitHubWorkflows  bool              `json:"has_github_workflows"`
	PackageManager      string            `json:"package_manager,omitempty"`
	DiscoveredSkills    []DiscoveredSkill `json:"discovered_skills,omitempty"`
	DuplicateSkillPaths []string          `json:"duplicate_skill_paths,omitempty"`
}

// DetectPackageManager inspects lockfiles statically without running any tool.
func DetectPackageManager(absRepo string) string {
	switch {
	case fileExists(filepath.Join(absRepo, "pnpm-lock.yaml")):
		return "pnpm"
	case fileExists(filepath.Join(absRepo, "bun.lock")) || fileExists(filepath.Join(absRepo, "bun.lockb")):
		return "bun"
	case fileExists(filepath.Join(absRepo, "yarn.lock")):
		return "yarn"
	case fileExists(filepath.Join(absRepo, "package-lock.json")):
		return "npm"
	case fileExists(filepath.Join(absRepo, "package.json")):
		return "npm"
	default:
		return ""
	}
}

func inspectEcosystem(absRepo string) EcosystemInfo {
	info := EcosystemInfo{
		HasAgentsMD:        fileExists(filepath.Join(absRepo, "AGENTS.md")),
		HasClaudeMD:        fileExists(filepath.Join(absRepo, "CLAUDE.md")),
		HasBounds:          dirExists(filepath.Join(absRepo, ".bounds")),
		HasGitleaks:        fileExists(filepath.Join(absRepo, ".gitleaks.toml")),
		HasGitHubWorkflows: dirExists(filepath.Join(absRepo, ".github", "workflows")),
		PackageManager:     DetectPackageManager(absRepo),
	}

	// Discover AAIF local skills under .agents/skills/*/SKILL.md (bounded, inside-repo only).
	agentsSkillsDir := filepath.Join(absRepo, ".agents", "skills")
	agentsSkillNames := make(map[string]bool)
	if entries, err := os.ReadDir(agentsSkillsDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			skillMD := filepath.Join(agentsSkillsDir, e.Name(), "SKILL.md")
			raw, err := ReadBoundedRegularFile(absRepo, skillMD, MaxStaticDiscoveryBytes)
			if err != nil {
				continue
			}
			name, desc := parseSkillFrontmatterBytes(raw)
			if name == "" {
				name = e.Name()
			}
			agentsSkillNames[e.Name()] = true
			info.DiscoveredSkills = append(info.DiscoveredSkills, DiscoveredSkill{
				Name:        name,
				Path:        filepath.ToSlash(filepath.Join(".agents", "skills", e.Name(), "SKILL.md")),
				Description: desc,
			})
		}
		sort.Slice(info.DiscoveredSkills, func(i, j int) bool {
			return info.DiscoveredSkills[i].Name < info.DiscoveredSkills[j].Name
		})
	}

	// Detect duplicate non-symlink skill directories in .claude/skills/ when .agents/skills/ exists.
	if len(agentsSkillNames) > 0 {
		claudeSkillsDir := filepath.Join(absRepo, ".claude", "skills")
		if entries, err := os.ReadDir(claudeSkillsDir); err == nil {
			for _, e := range entries {
				full := filepath.Join(claudeSkillsDir, e.Name())
				linfo, err := os.Lstat(full)
				if err != nil {
					continue
				}
				if linfo.Mode()&os.ModeSymlink != 0 {
					continue
				}
				if linfo.IsDir() && agentsSkillNames[e.Name()] {
					info.DuplicateSkillPaths = append(info.DuplicateSkillPaths, ".claude/skills/"+e.Name())
				}
			}
			sort.Strings(info.DuplicateSkillPaths)
		}
	}

	return info
}

func parseSkillFrontmatterBytes(raw []byte) (name, description string) {
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	if !sc.Scan() || strings.TrimSpace(sc.Text()) != "---" {
		return "", ""
	}
	var lines []string
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "---" {
			break
		}
		lines = append(lines, line)
		if len(lines) > 80 {
			break
		}
	}
	var fm struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(strings.Join(lines, "\n")), &fm); err != nil {
		return "", ""
	}
	desc := strings.TrimSpace(fm.Description)
	if len(desc) > 140 {
		desc = desc[:137] + "..."
	}
	return strings.TrimSpace(fm.Name), desc
}

// detectComponentCycles finds any dependency cycles among components (including self-cycles) using 3-color DFS.
func detectComponentCycles(comps []Component) []string {
	adj := make(map[string][]string, len(comps))
	for _, c := range comps {
		adj[c.ID] = c.DependsOn
	}
	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := make(map[string]int, len(comps))
	var cycles []string
	seenCycle := make(map[string]bool)

	var dfs func(u string, stack []string)
	dfs = func(u string, stack []string) {
		color[u] = gray
		stack = append(stack, u)
		for _, v := range adj[u] {
			if _, exists := adj[v]; !exists {
				continue
			}
			switch color[v] {
			case gray:
				for i, node := range stack {
					if node == v {
						cyc := strings.Join(append(append([]string(nil), stack[i:]...), v), " -> ")
						if !seenCycle[cyc] {
							seenCycle[cyc] = true
							cycles = append(cycles, "component dependency cycle detected: "+cyc)
						}
						break
					}
				}
			case white:
				dfs(v, stack)
			}
		}
		color[u] = black
	}

	for _, c := range comps {
		if color[c.ID] == white {
			dfs(c.ID, nil)
		}
	}
	sort.Strings(cycles)
	return cycles
}

func nonEmptyStr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return strings.TrimSpace(s)
}

func inspectViewEcosystem(v *repoview.View) EcosystemInfo {
	info := EcosystemInfo{
		HasAgentsMD: v.Files["AGENTS.md"].Regular(),
		HasClaudeMD: v.Files["CLAUDE.md"].Regular(),
		HasGitleaks: v.Files[".gitleaks.toml"].Regular(),
	}
	for _, m := range []struct{ file, name string }{{"pnpm-lock.yaml", "pnpm"}, {"yarn.lock", "yarn"}, {"bun.lock", "bun"}, {"bun.lockb", "bun"}, {"package-lock.json", "npm"}, {"package.json", "npm"}} {
		if v.Files[m.file].Regular() {
			info.PackageManager = m.name
			break
		}
	}
	for _, rel := range v.Paths() {
		if strings.HasPrefix(rel, ".bounds/") {
			info.HasBounds = true
		}
		if strings.HasPrefix(rel, ".github/workflows/") {
			info.HasGitHubWorkflows = true
		}
		if !strings.HasPrefix(rel, ".agents/skills/") || strings.Count(rel, "/") != 3 || path.Base(rel) != "SKILL.md" {
			continue
		}
		raw, err := v.Read(rel, MaxStaticDiscoveryBytes)
		if err != nil {
			continue
		}
		name, description := parseSkillFrontmatterBytes(raw)
		folder := path.Base(path.Dir(rel))
		info.DiscoveredSkills = append(info.DiscoveredSkills, DiscoveredSkill{Name: nonEmptyStr(name, folder), Path: rel, Description: description})
		if v.Files[path.Join(".claude/skills", folder, "SKILL.md")].Regular() {
			info.DuplicateSkillPaths = append(info.DuplicateSkillPaths, path.Join(".claude/skills", folder))
		}
	}
	return info
}

func ViewPackageManager(view *repoview.View, dir, fallback string) string {
	var pkg struct{ PackageManager string }
	if raw, err := view.Read(path.Join(dir, "package.json"), MaxStaticDiscoveryBytes); err == nil && json.Unmarshal(raw, &pkg) != nil {
		pkg.PackageManager = ""
	}
	return PackageManagerFor(view, dir, pkg.PackageManager, fallback)
}

// PackageManagerFor checks a parsed manifest declaration, then local locks,
// then the workspace default. Only known runner names can enter a command.
func PackageManagerFor(view *repoview.View, dir, declared, fallback string) string {
	manager, _, _ := strings.Cut(declared, "@")
	if slices.Contains([]string{"npm", "pnpm", "yarn", "bun"}, manager) {
		return manager
	}
	for _, item := range []struct{ file, manager string }{
		{"pnpm-lock.yaml", "pnpm"}, {"yarn.lock", "yarn"}, {"bun.lock", "bun"}, {"bun.lockb", "bun"}, {"package-lock.json", "npm"}, {"npm-shrinkwrap.json", "npm"},
	} {
		if view.Files[path.Join(dir, item.file)].Regular() {
			return item.manager
		}
	}
	if fallback != "" {
		return fallback
	}
	return "npm"
}
