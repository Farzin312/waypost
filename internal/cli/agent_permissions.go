package cli

import (
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/repoview"
)

const agentSettingsPath = ".claude/settings.json"

// anyCode holds commands whose arguments can run arbitrary code.
var anyCode = map[string]bool{
	"*": true, "bash": true, "sh": true, "zsh": true, "env": true, "eval": true, "sudo": true, "xargs": true,
	"node": true, "npm": true, "npx": true, "pnpm": true, "yarn": true, "bun": true, "bunx": true, "deno": true, "tsx": true,
	"python": true, "python3": true, "uv": true, "uvx": true, "pip": true, "ruby": true, "perl": true, "php": true, "make": true,
	"poetry": true, "pipenv": true,
}

// codeSubcommands run the command that follows them.
var codeSubcommands = map[string][]string{
	"npm": {"exec", "x"}, "pnpm": {"exec", "dlx"}, "yarn": {"exec", "dlx"}, "bun": {"x", "run"}, "deno": {"run", "eval"}, "uv": {"run"},
	"poetry": {"run"}, "pipenv": {"run"},
}

// commandWrappers run their first argument.
var commandWrappers = []string{"env", "sudo", "xargs", "npx", "bunx", "uvx"}

// permissionWarnings names shared settings that let an agent run anything
// without asking. Personal settings.local.json files are not repository policy.
func permissionWarnings(view *repoview.View) []string {
	raw, ok, err := view.Lookup(agentSettingsPath, compmap.MaxStaticDiscoveryBytes)
	if !ok {
		return nil
	}
	var settings struct {
		Permissions struct {
			Allow       []string `json:"allow"`
			DefaultMode string   `json:"defaultMode"`
		} `json:"permissions"`
	}
	if err == nil {
		err = json.Unmarshal(raw, &settings)
	}
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", agentSettingsPath, err)}
	}
	var out []string
	if settings.Permissions.DefaultMode == "bypassPermissions" {
		out = append(out, agentSettingsPath+" turns off permission prompts for everyone who opens this repository")
	}
	var broad []string
	for _, rule := range settings.Permissions.Allow {
		if allowsAnyCode(rule) {
			broad = append(broad, rule)
		}
	}
	if len(broad) > 0 {
		out = append(out, fmt.Sprintf("%s allows any code through %s, name the exact scripts instead", agentSettingsPath, strings.Join(broad, ", ")))
	}
	return out
}

func allowsAnyCode(rule string) bool {
	rule = strings.TrimSpace(rule)
	if rule == "Bash" {
		return true
	}
	command, ok := strings.CutPrefix(rule, "Bash(")
	if !ok {
		return false
	}
	command = strings.TrimSpace(strings.TrimSuffix(command, ")"))
	if command == "*" || command == ":*" {
		return true
	}
	for _, wildcard := range []string{":*", " *", "*"} {
		if bin, ok := strings.CutSuffix(command, wildcard); ok {
			return runsAnyCode(strings.Fields(bin))
		}
	}
	return false
}

// runsAnyCode reports a command whose open arguments still choose the code:
// "node *" and "node -e *" do, "node scripts/check.mjs *" does not.
func runsAnyCode(words []string) bool {
	if len(words) == 0 {
		return true
	}
	bin := path.Base(words[0])
	if !anyCode[bin] {
		return false
	}
	args := slices.DeleteFunc(slices.Clone(words[1:]), func(word string) bool {
		return strings.HasPrefix(word, "-") || bin == "env" && strings.Contains(word, "=")
	})
	if len(args) > 0 && slices.Contains(codeSubcommands[bin], args[0]) {
		return runsAnyCode(args[1:])
	}
	return len(args) == 0 || slices.Contains(commandWrappers, bin) && runsAnyCode(args)
}
