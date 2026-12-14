package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repoview"
)

// Limits for the files one agent loads. Claude Code follows four import hops.
const (
	maxInstructionFiles = 32
	maxInstructionBytes = 1 << 20
	maxImportDepth      = 4
)

var (
	hiddenMarkdown    = regexp.MustCompile(`(?s)<!--.*?-->`)
	markdownFence     = regexp.MustCompile("^(`{3,}|~{3,})[^`]*$")
	markdownCodeSpan  = regexp.MustCompile("`+[^`]+`+")
	prepareMention    = regexp.MustCompile(`\bwaypost\s+prepare\b`)
	instructionImport = regexp.MustCompile(`(?:^|\s)@(\S+)`)
)

// projectInstructionWarnings reports agent entrypoints that miss the project's
// setup command. It reads working files under the project root only, including
// Git-ignored ones, because local agents load those too. It never writes.
func projectInstructionWarnings(view *repoview.View) []string {
	if view == nil || view.Kind != "worktree" || !view.Files[config.ConfigFileName].Regular() {
		return nil
	}
	root, err := os.OpenRoot(view.Repo)
	if err != nil {
		return []string{"Could not inspect project agent instructions. Check access to the project directory."}
	}
	defer root.Close()

	var warnings []string
	agents, _, err := readInstruction(root, "AGENTS.md", repopath.MaxPolicyBytes)
	if err != nil || !prepareMention.MatchString(visibleMarkdown(agents)) {
		// Planning is read-only and explains when --apply could not help.
		if _, _, err := planAgentsPointer(view.Repo, true); err != nil {
			warnings = append(warnings, "No usable waypost prepare entry. "+err.Error()+".")
		} else {
			warnings = append(warnings, "AGENTS.md has no waypost prepare entry. Run waypost prepare --apply to add it and keep existing instructions.")
		}
	}

	// Claude Code skips AGENTS.md by default when any of these exist, and loads
	// all of them, so one import is enough.
	claude := []string{"CLAUDE.md", ".claude/CLAUDE.md", "CLAUDE.local.md"}
	if !loadsAgents(root, claude) {
		warnings = append(warnings, entrypointWarning(root, claude)...)
	}
	if names := geminiContextFiles(root); names == nil {
		gemini := []string{"GEMINI.md"}
		if !loadsAgents(root, gemini) {
			warnings = append(warnings, entrypointWarning(root, gemini)...)
		}
	} else if !loadsAgents(root, names) {
		warnings = append(warnings, "Gemini context.fileName in .gemini/settings.json does not load AGENTS.md. Add \"AGENTS.md\" to that list and keep the existing names.")
	}
	return warnings
}

// entrypointWarning explains how to fix the first entrypoint that exists.
func entrypointWarning(root *os.Root, names []string) []string {
	for _, name := range names {
		if _, err := root.Lstat(filepath.FromSlash(name)); err != nil {
			continue
		}
		line := "@" + strings.Repeat("../", strings.Count(name, "/")) + "AGENTS.md"
		if _, _, err := readInstruction(root, name, maxInstructionBytes); err != nil {
			return []string{name + " is not a readable file inside this project under 1 MiB. Use a regular file with a line containing " + line + "."}
		}
		return []string{name + " does not load AGENTS.md. Add a line with " + line + " and keep existing instructions. A link or a sentence alone does not load it."}
	}
	return nil
}

// geminiContextFiles returns the project's context.fileName, a string or a list
// of strings. It returns nil when that is unset or invalid.
func geminiContextFiles(root *os.Root) []string {
	raw, _, err := readInstruction(root, ".gemini/settings.json", maxInstructionBytes)
	var settings map[string]any
	if err != nil || json.Unmarshal(raw, &settings) != nil {
		return nil
	}
	context, _ := settings["context"].(map[string]any)
	values, ok := context["fileName"].([]any)
	if !ok {
		values = []any{context["fileName"]}
	}
	var names []string
	for _, value := range values {
		name, ok := value.(string)
		if !ok || name == "" {
			return nil
		}
		names = append(names, path.Clean(name))
	}
	return names
}

// loadsAgents follows Markdown imports, one hop per pass, until a file is
// AGENTS.md or carries the setup command itself.
func loadsAgents(root *os.Root, files []string) bool {
	agents, _ := root.Stat("AGENTS.md")
	seen, budget := map[string]bool{}, maxInstructionBytes
	for depth := 0; depth <= maxImportDepth; depth++ {
		// Check every name first, so the file limit cannot hide AGENTS.md.
		if slices.Contains(files, "AGENTS.md") {
			return true
		}
		var imports []string
		for _, name := range files {
			if seen[name] || len(seen) == maxInstructionFiles || !strings.EqualFold(path.Ext(name), ".md") || !repopath.Valid(name) {
				continue
			}
			seen[name] = true
			raw, info, err := readInstruction(root, name, budget)
			if err != nil {
				continue
			}
			budget -= len(raw)
			text := visibleMarkdown(raw)
			if os.SameFile(info, agents) || prepareMention.MatchString(text) {
				return true
			}
			imports = append(imports, markdownImports(path.Dir(name), text)...)
		}
		files = imports
	}
	return false
}

// markdownImports returns relative @path imports outside code, resolved from dir.
func markdownImports(dir, text string) []string {
	var imports []string
	fence := ""
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		mark := markdownFence.FindStringSubmatch(line)
		if fence != "" {
			if mark != nil && mark[1] == line && strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if mark != nil {
			fence = mark[1]
			continue
		}
		// Keep one backtick so text beside a code span does not become an import.
		line = markdownCodeSpan.ReplaceAllString(line, "`")
		for _, match := range instructionImport.FindAllStringSubmatch(line, -1) {
			target, _, _ := strings.Cut(strings.TrimRight(match[1], ".,;:!?)"), "#")
			if target != "" && !path.IsAbs(target) {
				imports = append(imports, path.Join(dir, target))
			}
		}
	}
	return imports
}

func visibleMarkdown(raw []byte) string {
	return hiddenMarkdown.ReplaceAllString(string(raw), "")
}

// readInstruction reads a bounded regular file. It follows links inside root
// only, because os.Root rejects any path that escapes the project.
func readInstruction(root *os.Root, rel string, limit int) ([]byte, fs.FileInfo, error) {
	name := filepath.FromSlash(rel)
	// Check before opening too, because opening a pipe can block.
	info, err := root.Stat(name)
	if err != nil {
		return nil, nil, err
	}
	invalid := fmt.Errorf("%q is not a bounded regular file", rel)
	if !info.Mode().IsRegular() {
		return nil, nil, invalid
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	if info, err = file.Stat(); err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > int64(limit) {
		return nil, nil, invalid
	}
	raw, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, nil, err
	}
	if len(raw) > limit {
		return nil, nil, invalid
	}
	return raw, info, nil
}

// checkCIRoot rejects an explicit starter workflow where GitHub would ignore
// it. Nested repositories, worktrees and folders without Git are allowed.
func checkCIRoot(dir string) error {
	project, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if project, err = filepath.EvalSymlinks(project); err != nil {
		return err
	}
	for current := project; ; current = filepath.Dir(current) {
		if _, err := os.Lstat(filepath.Join(current, ".git")); err == nil {
			if current == project {
				return nil
			}
			return fmt.Errorf("--ci needs the Git root because GitHub ignores workflows in subdirectories. Omit --ci here and run waypost verify --dir %q from a workflow in %q", filepath.ToSlash(strings.TrimPrefix(project, current+string(filepath.Separator))), current)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if current == filepath.Dir(current) {
			return nil
		}
	}
}
