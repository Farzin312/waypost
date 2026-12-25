package agentgov

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repoview"
)

var harnessCodes = []string{"claude_dead_deny_rule", "codex_dead_agent_setting", "agent_tools_format", "skill_arg_placeholder"}

// harnessFindings maps "subject message" by code and fails on a blocking one.
func harnessFindings(t *testing.T, r Report) map[string][]string {
	t.Helper()
	out := make(map[string][]string)
	for _, f := range r.Findings {
		if slices.Contains(harnessCodes, f.Code) {
			if !f.Advisory {
				t.Errorf("%s blocks: %+v", f.Code, f)
			}
			out[f.Code] = append(out[f.Code], f.Subject+" "+f.Message)
		}
	}
	return out
}

func evaluate(t *testing.T, root string, cfg *config.Config) Report {
	t.Helper()
	return Scan(worktree(t, root)).Evaluate(cfg, nil, time.Now(), nil)
}

func denySettings(t *testing.T, rules ...string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"permissions": map[string]any{"deny": rules}})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestClaudeDeadDenyRules(t *testing.T) {
	const unprotected, redundant, readCovers = "leaves its target unprotected", "is dead and redundant", "already blocks the Read, Edit and Write tools"
	for _, tc := range []struct {
		name, settings string
		want           []string // a phrase for each finding, in order of the rule
	}{
		{"uncovered", denySettings(t, "Write(./.env*)", "Edit(./.env)"), []string{unprotected}},
		{"legacy tool", denySettings(t, "MultiEdit(src/**)"), []string{unprotected}},
		{"covered", denySettings(t, "Write(./lib/**)", "Edit(./lib/**)"), []string{redundant}},
		{"covered by an earlier rule", denySettings(t, "Edit(a)", "MultiEdit(a)", "Write(a)"), []string{redundant, redundant}},
		{"covered by Read", denySettings(t, "Write(a)", "Read(a)"), []string{readCovers}},
		{"different spelling is not covered", denySettings(t, "Write(./a)", "Edit(a)"), []string{unprotected}},
		{"parentheses in the path", denySettings(t, "Write(app/(site)/**)", "Edit(app/(site)/**)"), []string{redundant}},
		{"repeated rule", denySettings(t, "Write(a)", "Write(a)"), []string{unprotected}},
		{"mixed entries", `{"permissions":{"deny":[1,null,{"a":1},"Write(a)"]}}`, []string{unprotected}},

		{"whole tool", denySettings(t, "Write", "Write(*)", "MultiEdit", "MultiEdit(*)", "Write()"), nil},
		{"live rules", denySettings(t, "Edit(a)", "Read(a)", "Bash(Write(a))", "mcp__x__Write(a)", "NotWrite(a)"), nil},
		{"allow list", `{"permissions":{"allow":["Write(a)"],"ask":["Write(a)"]}}`, nil},
		{"other case", `{"Permissions":{"deny":["Write(a)"]},"permissions":{"Deny":["Write(a)"]}}`, nil},
		{"no permissions", `{}`, nil},
		{"wrong types", `{"permissions":{"deny":"Write(a)"}}`, nil},
		{"permissions list", `{"permissions":["Write(a)"]}`, nil},
		{"not an object", `["Write(a)"]`, nil},
		{"malformed", `{"permissions":{"deny":["Write(a)"]}`, nil},
		{"empty", ``, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			put(t, root, ".claude/settings.json", tc.settings)
			i := Scan(worktree(t, root))
			r := i.Evaluate(nil, nil, time.Now(), nil)
			got := harnessFindings(t, r)["claude_dead_deny_rule"]
			if len(got) != len(tc.want) || i.HasInventory() != (len(tc.want) > 0) || r.Incomplete {
				t.Fatalf("got %q, inventory %t, incomplete %t", got, i.HasInventory(), r.Incomplete)
			}
			for n, want := range tc.want {
				if !strings.HasPrefix(got[n], ".claude/settings.json ") || !strings.Contains(got[n], want) {
					t.Errorf("finding %q lacks %q", got[n], want)
				}
			}
		})
	}
}

func TestClaudeLocalSettings(t *testing.T) {
	root := t.TempDir()
	// The deny lists merge, but the shared file must stand without a local one.
	put(t, root, ".claude/settings.json", denySettings(t, "Edit(shared)", "Write(local)"))
	put(t, root, ".claude/settings.local.json", denySettings(t, "Write(shared)", "Edit(local)"))
	got := harnessFindings(t, evaluate(t, root, nil))["claude_dead_deny_rule"]
	if len(got) != 2 || !strings.HasPrefix(got[0], ".claude/settings.json Write(local)") || !strings.Contains(got[0], "unprotected") ||
		!strings.HasPrefix(got[1], ".claude/settings.local.json Write(shared)") || !strings.Contains(got[1], "redundant") {
		t.Fatalf("got %q", got)
	}

	root = t.TempDir()
	put(t, root, "shared.json", denySettings(t, "Write(a)"))
	link(t, root, ".claude/settings.json", "../shared.json")
	if got := harnessFindings(t, evaluate(t, root, nil)); len(got) != 0 {
		t.Fatalf("read through a symlink: %q", got)
	}
}

func TestCodexSandboxMode(t *testing.T) {
	for _, tc := range []struct {
		name, toml string
		want       bool
	}{
		{"plain", "name = \"a\"\nsandbox_mode = \"read-only\"\n", true},
		{"no final newline", "sandbox_mode='read-only'", true},
		{"spaces, comment and CRLF", "# note\r\n\r\n  sandbox_mode   =   \"read-only\" # why\r\n", true},
		{"byte order mark", "\uFEFFsandbox_mode = 'x'\n", true},
		{"quoted key", "\"sandbox_mode\" = \"read-only\"\n", true},
		{"after instructions", "developer_instructions = \"\"\"\n[table]\nIt's # fine\n\"\"\"\nsandbox_mode = \"read-only\"\n", true},
		{"after literal instructions", "developer_instructions = '''\nC:\\ \"\"\"\n'''\nsandbox_mode = \"read-only\"\n", true},
		{"after quotes at the end of a string", "a = \"\"\"say \"hi\"\"\"\"\"\nsandbox_mode = \"x\"\n", true},
		{"after escaped quotes", "a = \"\"\"x \\\"\"\" y\"\"\"\nb = \"\\\"\"\nsandbox_mode = \"x\"\n", true},
		{"after an array over several lines", "a = [\n  [1, 2], # ]\n  \"]\",\n]\nsandbox_mode = \"x\"\n", true},
		{"after an inline table", "a = { b = \"}\", c = [1] }\nsandbox_mode = \"x\"\n", true},

		{"instructions", "developer_instructions = \"\"\"\nsandbox_mode = \"read-only\"\n\"\"\"\n", false},
		{"literal instructions", "developer_instructions = '''\nsandbox_mode = \"read-only\"\n'''\n", false},
		{"instructions with an escaped quote", "a = \"\"\"\n\\\"\"\"\nsandbox_mode = \"x\"\n\"\"\"\n", false},
		{"comment", "# sandbox_mode = \"read-only\"\nname = \"a\" # sandbox_mode = 1\n", false},
		{"table", "name = \"a\"\n[profile]\nsandbox_mode = \"read-only\"\n", false},
		{"array of tables", "[[profile]]\nsandbox_mode = \"read-only\"\n", false},
		{"inline table", "a = { sandbox_mode = \"x\" }\n", false},
		{"inside an array", "a = [\n\"\"\"\nsandbox_mode = 1\n\"\"\"\n]\n", false},
		{"dotted key", "sandbox_mode.x = 1\nprofile.sandbox_mode = 1\n", false},
		{"longer key", "sandbox_mode_note = 1\nmy_sandbox_mode = 1\n", false},
		{"value", "name = \"sandbox_mode\"\n", false},
		{"unclosed string", "sandbox_mode = \"read-only\"\na = \"\"\"\n", false},
		{"unclosed array", "sandbox_mode = \"read-only\"\na = [\n", false},
		{"not TOML", "sandbox_mode = \"read-only\"\n???\n", false},
		{"not UTF-8", "sandbox_mode = \"read-only\"\n# \xff\n", false},
		{"empty", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			put(t, root, ".codex/agents/critic.toml", tc.toml)
			i := Scan(worktree(t, root))
			got := harnessFindings(t, i.Evaluate(nil, nil, time.Now(), nil))["codex_dead_agent_setting"]
			if len(got) > 1 || (len(got) == 1) != tc.want || i.HasInventory() != tc.want {
				t.Fatalf("got %q, inventory %t", got, i.HasInventory())
			}
			if tc.want && (!strings.Contains(got[0], "inherits the sandbox of its parent session") || strings.Contains(got[0], "read_only")) {
				t.Fatalf("message %q", got[0])
			}
		})
	}
}

func TestCodexReadOnlyAgent(t *testing.T) {
	root := t.TempDir()
	const agents = "agents_policy: {mode: enforce}\nagents:\n  - {id: critic, kind: invariant, purpose: context-isolation, read_only: true}\n  - {id: writer, kind: invariant, purpose: context-isolation}\n"
	cfg := loadPolicy(t, root, agents)
	for _, id := range []string{"critic", "writer"} {
		put(t, root, ".agents/agents/"+id+".md", skill(id, "Inspect files.", "tools: [Read]\n", "Body\n"))
		put(t, root, ".codex/agents/"+id+".toml", "sandbox_mode = \"read-only\"\n")
	}
	put(t, root, ".codex/agents/nested/critic.toml", "sandbox_mode = \"read-only\"\n")
	put(t, root, ".codex/config.toml", "sandbox_mode = \"read-only\"\n")
	i := Scan(worktree(t, root))
	head := i.Evaluate(cfg, nil, time.Now(), nil)
	got := harnessFindings(t, head)["codex_dead_agent_setting"]
	if len(got) != 2 || !strings.Contains(got[0], "agent critic is read_only in policy, but Codex does not enforce that") || strings.Contains(got[1], "read_only") {
		t.Fatalf("got %q", got)
	}
	// Verification merges both policy floors by fingerprint.
	other := *cfg
	other.Agents = slices.Clone(cfg.Agents)
	other.Agents[0].ReadOnly = false
	base := i.Evaluate(cfg, nil, time.Now(), &other)
	prints := func(r Report) (out []string) {
		for _, f := range r.Findings {
			out = append(out, f.Fingerprint)
		}
		return out
	}
	if !reflect.DeepEqual(prints(head), prints(base)) {
		t.Fatalf("floors disagree: %+v\n%+v", head.Findings, base.Findings)
	}
}

func TestAgentToolsFormat(t *testing.T) {
	for _, tc := range []struct {
		name, tools            string
		format, invalid, parse bool
	}{
		{"flow list", "tools: [Read, Grep, Glob]\n", false, false, true},
		{"block list", "tools:\n  - Read\n  - Grep\n", false, false, true},
		{"string", "tools: Read, Grep, Glob\n", true, false, true},
		{"one tool", "tools: Read\n", true, false, true},
		{"string that writes", "tools: Read, Write\n", true, true, true},
		{"list that writes", "tools: [Read, Write]\n", false, true, true},
		{"absent", "", false, true, true},
		{"other field", "tools: [Read]\ndisallowedTools: Write, Edit\n", false, false, true},
		{"wrong type", "tools: 1\n", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			cfg := loadPolicy(t, root, "agents_policy: {mode: enforce}\nagents:\n  - {id: audit, kind: invariant, purpose: context-isolation, read_only: true}\n")
			put(t, root, ".agents/agents/audit.md", skill("audit", "Inspect files.", tc.tools, "Body\n"))
			r := evaluate(t, root, cfg)
			harnessFindings(t, r)
			if has(r, "agent_tools_format", "agent:audit") != tc.format || has(r, "agent_tools", "agent:audit") != tc.invalid || has(r, "invalid_definition", "") == tc.parse {
				t.Fatalf("findings %+v", r.Findings)
			}
		})
	}
	root := t.TempDir()
	put(t, root, ".agents/skills/helper/SKILL.md", skill("helper", "Help.", "allowed-tools: Read, Grep\n", "Body\n"))
	if r := evaluate(t, root, nil); has(r, "agent_tools_format", "") {
		t.Fatalf("a skill has no tools list: %+v", r.Findings)
	}
}

func TestSkillArgPlaceholder(t *testing.T) {
	const f = "```"
	for _, tc := range []struct{ name, body, want string }{
		{"inline", "Run `awk '{print $1}'`.", "$1"},
		{"whole span", "Use `$0`.", "$0"},
		{"price in code", "Costs `$5`.", "$5"},
		{"several, sorted and distinct", "`$2 $0` then `$2`\n\n" + f + "sh\necho $1\n" + f, "$0 $1 $2"},
		{"end of a sentence", "`pay $5.`, `$6,` and `$7,12`", "$5 $6 $7"},
		{"tilde fence", "~~~\n$3\n~~~", "$3"},
		{"blank line in a fence", f + "\na\n\n$3\n" + f, "$3"},
		{"longer fence", "````md\n" + f + "\n" + f + "\n$4\n````", "$4"},
		{"fence in a list", "- " + f + "sh\n  echo $1\n  " + f + "\n- costs $5", "$1"},
		{"fence in a quote", "> " + f + "\n> $1\n> " + f + "\n> costs $5", "$1"},
		{"unclosed fence", f + "\n$1", "$1"},
		{"double backticks", "``a ` $1``", "$1"},
		{"span over two lines", "`foo\n$1` costs $5 and `bar`", "$1"},
		{"three capitals", "`FOO$1`", "$1"},
		{"tilde line in a backtick fence", f + "\n~~~\n$1\n" + f + "\ncosts $5", "$1"},

		{"prose", "It costs $5, or $1 each.", ""},
		{"escaped", "`\\$0` and\n\n" + f + "\n\\$1\n" + f, ""},
		{"longer numbers", "`$10 $25 $100`", ""},
		{"decimal and thousands", "`$1.50 $0.10 $1,000 $2,500.00`", ""},
		{"identifier", "`$1a $2_x $3B`", ""},
		{"process id", "`$$1`", ""},
		{"capitals", "`US$5 ID$1 A$2`", ""},
		{"other variables", "`$ARGUMENTS $x ${1} $? $`", ""},
		{"prose between spans", "`a` costs $5 and `b`", ""},
		{"prose after a fence", f + "\na\n" + f + "\n$5", ""},
		{"stray backtick in a paragraph", "a ` b\n\ncosts $5\n\nc ` d", ""},
		{"stray backtick in a list", "- a ` b\n- costs $5\n- c ` d", ""},
		{"stray backtick in a heading", "# a ` b\ncosts $5 ` c", ""},
		{"stray backtick in a table", "| a ` |\n| $5 |\n| ` |", ""},
		{"escaped backticks", "\\`costs $5\\`", ""},
		{"unequal runs", "``costs $5`", ""},
		{"quoted fence ends with the quote", "> " + f + "\n> a\n\ncosts $5", ""},
		{"backtick info is no fence", f + "a`b\n\ncosts $5", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := strings.Join(argPlaceholders(tc.body), " "); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			for _, hint := range []bool{false, true} {
				root, extra := t.TempDir(), ""
				if hint {
					extra = "argument-hint: '[file]'\n"
				}
				put(t, root, ".agents/skills/helper/SKILL.md", strings.ReplaceAll(skill("helper", "Help with `$9`.", extra, tc.body+"\n"), "\n", "\r\n"))
				got := harnessFindings(t, evaluate(t, root, nil))["skill_arg_placeholder"]
				if want := tc.want != "" && !hint; len(got) > 1 || (len(got) == 1) != want {
					t.Fatalf("hint %t: got %q", hint, got)
				}
				if len(got) == 1 && (!strings.Contains(got[0], strings.ReplaceAll(tc.want, " ", ", ")+" in code") || !strings.Contains(got[0], `\$N`)) {
					t.Fatalf("message %q", got[0])
				}
			}
		})
	}
	root := t.TempDir()
	put(t, root, ".agents/agents/audit.md", skill("audit", "Inspect files.", "tools: [Read]\n", "`$1`\n"))
	put(t, root, ".agents/skills/broken/SKILL.md", skill("other", "Help.", "", "`$1`\n"))
	put(t, root, ".agents/skills/broken/references/a.md", "`$1`\n")
	if got := harnessFindings(t, evaluate(t, root, nil)); len(got) != 0 {
		t.Fatalf("only a valid SKILL.md takes arguments: %q", got)
	}
}

// Hostile text must not make the scan quadratic.
func TestHarnessScanIsBounded(t *testing.T) {
	start := time.Now()
	for _, unit := range []string{"\\`` ", "- ", "> ", "`", "$1", "A$1", "\"", "a=[", "\\"} {
		text := strings.Repeat(unit, maxDefinitionBytes/len(unit))
		argPlaceholders(text)
		argPlaceholders("~~~\n" + text)
		tomlTopLevelKeys(text)
		tomlTopLevelKeys("a = " + text)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("took %s", took)
	}
}

func TestHarnessChecksNeverBlock(t *testing.T) {
	root := t.TempDir()
	policy := func(mode string) *config.Config {
		return loadPolicy(t, root, "agents_policy: {mode: "+mode+"}\nskills:\n  - {id: helper, source: repo, kind: invariant}\nagents:\n  - {id: audit, kind: invariant, purpose: context-isolation, read_only: true}\n")
	}
	put(t, root, ".agents/skills/helper/SKILL.md", skill("helper", "Help.", "", "`$1`\n"))
	put(t, root, ".agents/agents/audit.md", skill("audit", "Inspect files.", "tools: Read, Grep\n", "Body\n"))
	put(t, root, ".claude/settings.json", denySettings(t, "Write(a)"))
	put(t, root, ".codex/agents/audit.toml", "sandbox_mode = \"read-only\"\n")
	for _, mode := range []string{"warn", "ratchet", "enforce"} {
		r := evaluate(t, root, policy(mode))
		got := harnessFindings(t, r)
		for _, code := range harnessCodes {
			if len(got[code]) != 1 {
				t.Errorf("%s: %s = %q", mode, code, got[code])
			}
			if baselineCode(code) {
				t.Errorf("%s can enter a baseline", code)
			}
		}
		if r.Blocking != 0 || r.Incomplete || len(r.CurrentBaseline().Entries) != 0 {
			t.Errorf("%s: %d blocking, incomplete %t, %+v", mode, r.Blocking, r.Incomplete, r.Findings)
		}
	}

	// A commit gives the same answer as the working tree.
	git(t, root, "init")
	git(t, root, "add", ".")
	git(t, root, "commit", "-m", "harness")
	store := repoview.NewStore(root)
	defer store.Close()
	view, err := store.Commit("HEAD")
	if err != nil {
		t.Fatal(err)
	}
	cfg := policy("enforce")
	if a, b := evaluate(t, root, cfg), Scan(view).Evaluate(cfg, nil, time.Now(), nil); !reflect.DeepEqual(a, b) {
		t.Fatalf("working = %+v\ncommit = %+v", a, b)
	}
}

func TestHarnessReadBudget(t *testing.T) {
	root := t.TempDir()
	put(t, root, ".claude/settings.json", denySettings(t, "Write(a)")+strings.Repeat(" ", maxDefinitionBytes))
	put(t, root, ".codex/agents/big.toml", "sandbox_mode = 'x'\n#"+strings.Repeat("x", maxDefinitionBytes))
	r := evaluate(t, root, loadPolicy(t, root, "agents_policy: {mode: enforce}\n"))
	got := harnessFindings(t, r)
	for _, code := range []string{"claude_dead_deny_rule", "codex_dead_agent_setting"} {
		if len(got[code]) != 1 || !strings.Contains(got[code][0], "not checked") {
			t.Errorf("%s = %q", code, got[code])
		}
	}
	if r.Blocking != 0 || r.Incomplete {
		t.Fatalf("an unread advisory input blocks: %+v", r)
	}

	i := &Inventory{view: worktree(t, root), remaining: 10}
	put(t, root, ".claude/settings.json", denySettings(t, "Write(a)"))
	i.view = worktree(t, root)
	i.scanHarness()
	if i.remaining != 10 || len(i.findings) != 1 || !strings.Contains(i.findings[0].Message, "not checked") {
		t.Fatalf("spent beyond the budget: %d left, %+v", i.remaining, i.findings)
	}
}
