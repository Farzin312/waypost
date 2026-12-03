package guard

import (
	"bytes"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Farzin312/waypost/internal/config"
)

var secretPatterns = []struct {
	kind   string
	prefix string
	re     *regexp.Regexp
}{
	{"private key", "PRIVATE KEY", regexp.MustCompile(`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----`)},
	{"AWS access key", "", regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{"GitHub token", "gh", regexp.MustCompile(`\b(?:gh[posur]_[A-Za-z0-9]{36}|github_pat_[A-Za-z0-9_]{50,})\b`)},
	{"Stripe secret key", "sk_live_", regexp.MustCompile(`\bsk_live_[A-Za-z0-9]{18,}\b`)},
	{"Anthropic API key", "sk-ant-", regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{32,}\b`)},
	{"OpenAI API key", "sk-", regexp.MustCompile(`\bsk-(?:proj-[A-Za-z0-9_-]{32,}|[A-Za-z0-9]{32,})\b`)},
	{"database credential", "://", regexp.MustCompile(`(?i)\b(?:postgres(?:ql)?|mysql|mariadb|mongodb(?:\+srv)?|redis(?:s)?|mssql):\/\/[^\s"'\x60<>]+`)},
}

var (
	unsafe         = regexp.MustCompile(`\bdangerouslySetInnerHTML\b|\.\s*(?:innerHTML|outerHTML)\s*(?:\+=|=(?:[^=>]|$))|\.\s*insertAdjacentHTML\s*\(|\bdocument\s*\.\s*write\s*\(|\beval\s*\(|\bnew\s+Function\s*\(`)
	query          = regexp.MustCompile(`(?:\.\s*(?:query|execute|raw|\$queryRawUnsafe|\$executeRawUnsafe)|\bsql)\s*\(\s*`)
	statement      = regexp.MustCompile(`(?i)^\s*(?:SELECT|INSERT|UPDATE|DELETE)\b`)
	interpolation  = regexp.MustCompile(`\$\{[^}]+\}`)
	fString        = regexp.MustCompile(`(?i)^(?:fr?|rf)(?:'''|"""|'|")`)
	fInterpolation = regexp.MustCompile(`\{[^{}\n]+\}`)
	client         = regexp.MustCompile(`^(?:\s|//[^\n]*(?:\n|$)|/\*[^*]*(?:\*+[^*/][^*]*)*\*+/)*(?:'use client'|"use client")(?:\s|;|$)`)
	env            = regexp.MustCompile(`\bprocess\s*\.\s*env\b`)
	envProperty    = regexp.MustCompile(`^\s*(?:\.\s*([A-Za-z_$][\w$]*)|\[\s*(?:'([A-Za-z_$][\w$]*)'|"([A-Za-z_$][\w$]*)")\s*\])`)
)

func (s *scanner) scanSecurity(rel string, raw []byte, p config.SecurityGuardConfig) {
	if config.BoolVal(p.Secrets, true) {
		occurrence := 0
		for _, pattern := range secretPatterns {
			if pattern.prefix != "" && !bytes.Contains(raw, []byte(pattern.prefix)) {
				continue
			}
			for _, span := range pattern.re.FindAllIndex(raw, -1) {
				if pattern.kind == "database credential" && !hasDatabasePassword(string(raw[span[0]:span[1]])) || securityAllowed(raw, span[0]) {
					continue
				}
				occurrence++
				s.add(HardcodedSecret, rel, sourceLine(raw, span[0]), strconv.Itoa(occurrence), "possible hardcoded "+pattern.kind)
			}
		}
	}
	ext := strings.ToLower(path.Ext(rel))
	if inDir(rel, "docs", "documentation") || !slices.Contains([]string{".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts", ".vue", ".svelte", ".html", ".py"}, ext) {
		return
	}
	code := scriptCode(raw, ext == ".py")
	if config.BoolVal(p.UnsafeSinks, true) {
		for _, span := range unsafe.FindAllIndex(code, -1) {
			if securityAllowed(raw, span[0]) {
				continue
			}
			match := code[span[0]:span[1]]
			if bytes.HasPrefix(match, []byte("eval")) {
				prefix := code[:span[0]]
				line := bytes.TrimRight(prefix[bytes.LastIndexByte(prefix, '\n')+1:], " \t\r\v\f")
				if len(line) > 0 && line[len(line)-1] == '.' {
					continue
				}
			}
			subject := strings.Join(strings.Fields(string(match)), "")
			s.add(UnsafeSink, rel, sourceLine(raw, span[0]), subject, "unsafe HTML or dynamic code sink")
		}
	}
	if config.BoolVal(p.SQLInterpolation, true) {
		for _, call := range query.FindAllIndex(code, -1) {
			// Literal contents are blank in code. Find the first argument in raw.
			open := bytes.IndexByte(raw[call[0]:call[1]], '(') + call[0]
			start := open + 1
			for start < len(raw) && bytes.ContainsRune([]byte(" \t\r\n"), rune(raw[start])) {
				start++
			}
			body, bodyStart := interpolatedSQLArgument(raw, start, ext == ".py")
			if !statement.Match(body) || securityAllowed(raw, call[0]) || securityAllowed(raw, start) {
				continue
			}
			expressions := interpolation
			if ext == ".py" {
				expressions = fInterpolation
			}
			for _, span := range expressions.FindAllIndex(body, -1) {
				offset := bodyStart + span[0]
				if (ext == ".py" && doubledBrace(body, span[0])) || (ext != ".py" && escaped(raw, offset)) || securityAllowed(raw, offset) {
					continue
				}
				subject := strings.Join(strings.Fields(string(body[span[0]:span[1]])), "")
				s.add(SQLInterpolation, rel, sourceLine(raw, offset), subject, "interpolated SQL argument; use bound parameters")
			}
		}
	}
	if config.BoolVal(p.ClientEnvLeak, true) && client.Match(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})) {
		for _, span := range env.FindAllIndex(code, -1) {
			property := envProperty.FindSubmatch(raw[span[1]:])
			if property == nil {
				continue
			}
			name := string(bytes.Join(property[1:], nil))
			if name == "NODE_ENV" || strings.HasPrefix(name, "NEXT_PUBLIC_") || strings.HasPrefix(name, "EXPO_PUBLIC_") || strings.HasPrefix(name, "VITE_") || securityAllowed(raw, span[0]) {
				continue
			}
			s.add(ClientEnvLeak, rel, sourceLine(raw, span[0]), name, "private environment variable referenced by a client module")
		}
	}
}

func interpolatedSQLArgument(raw []byte, start int, python bool) ([]byte, int) {
	if start >= len(raw) {
		return nil, 0
	}
	quoteStart, width := start, 1
	if python {
		prefix := fString.Find(raw[start:])
		if prefix == nil {
			return nil, 0
		}
		width = len(bytes.TrimLeft(prefix, "fFrR"))
		quoteStart += len(prefix) - width
	} else if raw[start] != '`' {
		return nil, 0
	}
	end := quotedEnd(raw, quoteStart, width)
	bodyStart := quoteStart + width
	if end-width < bodyStart {
		return nil, 0
	}
	return raw[bodyStart : end-width], bodyStart
}

func doubledBrace(body []byte, start int) bool {
	i := start
	for i > 0 && body[i-1] == '{' {
		i--
	}
	return (start-i)%2 != 0
}

func hasDatabasePassword(secret string) bool {
	connection, err := url.Parse(secret)
	if err != nil || connection.Hostname() == "" {
		return false
	}
	password, present := connection.User.Password()
	if !present || password == "" || strings.ContainsAny(password, "${}<>") {
		return false
	}
	switch strings.ToLower(password) {
	case "password", "pass", "passwd", "pwd", "changeme", "change-me", "example", "placeholder", "yourpassword", "your_password", "your-password", "db_password", "postgres", "root", "xxxxx", "redacted":
		return false
	}
	return true
}

func sourceLine(raw []byte, offset int) int {
	return bytes.Count(raw[:offset], []byte("\n")) + 1
}

var allowSecurity = regexp.MustCompile(`(?://|#|/\*|--|<!--).*\bwaypost-security:allow\b`)

func securityAllowed(raw []byte, offset int) bool {
	start := bytes.LastIndexByte(raw[:offset], '\n') + 1
	stop := len(raw)
	if n := bytes.IndexByte(raw[offset:], '\n'); n >= 0 {
		stop = offset + n
	}
	if allowSecurity.Match(raw[start:stop]) {
		return true
	}
	if start > 0 {
		prev := bytes.LastIndexByte(raw[:start-1], '\n') + 1
		return allowSecurity.Match(raw[prev : start-1])
	}
	return false
}

func escaped(raw []byte, i int) bool {
	start := i
	for i > 0 && raw[i-1] == '\\' {
		i--
	}
	return (start-i)%2 != 0
}

func quotedEnd(raw []byte, start, width int) int {
	quote := raw[start : start+width]
	for i := start + width; i < len(raw); i++ {
		if bytes.HasPrefix(raw[i:], quote) && !escaped(raw, i) {
			return i + width
		}
	}
	return len(raw)
}

// scriptCode blanks comments and literals while retaining byte offsets.
func scriptCode(raw []byte, python bool) []byte {
	code := bytes.Clone(raw)
	for i := 0; i < len(raw); {
		end := i
		switch {
		case raw[i] == '\'' || raw[i] == '"' || raw[i] == '`':
			width := 1
			if python && i+2 < len(raw) && raw[i] == raw[i+1] && raw[i] == raw[i+2] {
				width = 3
			}
			end = quotedEnd(raw, i, width)
		case python && raw[i] == '#' || bytes.HasPrefix(raw[i:], []byte("//")):
			end = len(raw)
			if n := bytes.IndexByte(raw[i:], '\n'); n >= 0 {
				end = i + n
			}
		case bytes.HasPrefix(raw[i:], []byte("/*")):
			end = len(raw)
			if n := bytes.Index(raw[i+2:], []byte("*/")); n >= 0 {
				end = i + 2 + n + 2
			}
		default:
			i++
			continue
		}
		for j := i; j < end; j++ {
			if raw[j] != '\n' {
				code[j] = ' '
			}
		}
		i = end
	}
	return code
}
