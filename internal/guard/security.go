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
	env            = regexp.MustCompile(`\b(?:process|import\s*\.\s*meta)\s*\??\.\s*env\b`)
	envTarget      = regexp.MustCompile(`(\})(?:\s*:\s*[\w$.<>\[\] ]+)?\s*=\s*$`)
	envBinding     = regexp.MustCompile(`^\s*([A-Za-z_$][\w$]*)\s*(?:[:=]|$)`)
	envQuoted      = regexp.MustCompile(`^\s*(?:'([A-Za-z_$][\w$]*)'|"([A-Za-z_$][\w$]*)")\s*:`)
	publicSecret   = regexp.MustCompile(`^(?:NEXT_PUBLIC|EXPO_PUBLIC|VITE|REACT_APP|NUXT_PUBLIC|GATSBY|PUBLIC)_(?:[A-Z0-9]+_)*(?:SECRET(?:_KEY|_TOKEN)?|PASSWORD|PRIVATE_KEY|SERVICE_ROLE(?:_KEY|_SECRET)?|SERVICE_KEY)(?:_(?:LIVE|TEST|PROD|PRODUCTION|STAGING|PREVIEW|DEV|DEVELOPMENT|V?[0-9]+))?$`)
	// openAuth is a check that returns early when its expected credential is not set.
	openAuth    = regexp.MustCompile(`\b(?:const|let|var)\s+(\w+)\s*(?::[^=\n]+)?=\s*process\s*\??\.\s*env\s*\??\.\s*((?:[A-Z0-9]+_)*(?:TOKEN|SECRET|PASSWORD|KEY)(?:_[A-Z0-9]+)*)\b[^;\n]*;?\s*if\s*\(\s*!\s*(\w+)\s*\)\s*(?:\{\s*)?return\s*(?:;|\}|true\b|next\s*\(\s*\)|\n)`)
	openReturn  = regexp.MustCompile(`\breturn[ \t]*(?:[;}\n]|//|true\b|next\b)`)
	refusal     = regexp.MustCompile(`(?i)\b(?:throw|return|new|status\s*\()[^;=\n]*(?:\b40[13]\b|unauthori[sz]ed|forbidden)|\bstatus(?:code)?\s*=\s*40[13]\b`)
	envProperty = regexp.MustCompile(`^\s*(?:\??\.\s*([A-Za-z_$][\w$]*)|(?:\?\.\s*)?\[\s*(?:'([A-Za-z_$][\w$]*)'|"([A-Za-z_$][\w$]*)")\s*\])`)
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
	if ext != ".py" {
		for _, m := range openAuth.FindAllSubmatchIndex(code, -1) {
			expected, name := string(code[m[2]:m[3]]), string(code[m[4]:m[5]])
			// A returned string is blank in code, so read the return in raw.
			if expected == string(code[m[6]:m[7]]) && openReturn.Match(raw[m[7]:min(m[1]+1, len(raw))]) && refusesMismatch(raw, code, m[7], expected) &&
				!securityAllowed(raw, m[0]) && !securityAllowed(raw, m[6]) {
				s.add(AuthFailsOpen, rel, sourceLine(raw, m[6]), name, "this check lets every request through when "+name+" is not set; refuse the request instead")
			}
		}
	}
	if !config.BoolVal(p.ClientEnvLeak, true) {
		return
	}
	isClient := client.Match(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}))
	for _, read := range envReads(raw, code) {
		if securityAllowed(raw, read.offset) {
			continue
		}
		line := sourceLine(raw, read.offset)
		if publicSecret.MatchString(read.name) {
			// The bundler copies a public variable into the browser from any module.
			s.add(PublicEnvSecret, rel, line, read.name, read.name+" is copied into the browser bundle; rename it and read it on the server")
		} else if isClient && read.process && !publicEnv(read.name) {
			s.add(ClientEnvLeak, rel, line, read.name, "private environment variable referenced by a client module")
		}
	}
}

// refusesMismatch tells whether the block that continues at start compares the
// expected value and refuses. A client that only sends a token does neither.
func refusesMismatch(raw, code []byte, start int, expected string) bool {
	end := start
	for depth := 0; end < len(code); end++ {
		if code[end] == '{' {
			depth++
		} else if code[end] == '}' {
			if depth--; depth < 0 {
				break
			}
		}
	}
	compares := regexp.MustCompile(`(?i:equal|compare|verif|valid|check)\w*\s*\([^;]*\b` + expected + `\b|[!=]==?\s*\+?\s*` + expected + `\b|\b` + expected + `\s*[!=]==?`)
	return compares.Match(code[start:end]) && refusal.Match(raw[start:end])
}

type envRead struct {
	name    string
	offset  int
	process bool // process.env and not import.meta.env
}

// envReads finds variables read as a property or by destructuring.
func envReads(raw, code []byte) []envRead {
	var out []envRead
	for _, span := range env.FindAllIndex(code, -1) {
		process := code[span[0]] == 'p'
		if property := envProperty.FindSubmatch(raw[span[1]:]); property != nil {
			out = append(out, envRead{string(bytes.Join(property[1:], nil)), span[0], process})
			continue
		}
		const maxPattern = 8 << 10
		near := max(0, span[0]-200)
		target := envTarget.FindSubmatchIndex(code[near:span[0]])
		if target == nil {
			continue
		}
		end := near + target[2]
		for i, depth := end-1, 0; i >= max(0, end-maxPattern); i-- {
			if c := code[i]; c == ')' || c == ']' || c == '}' {
				depth++
			} else if c == '{' && depth == 0 {
				out = append(out, envBindings(raw, code, i+1, end, process)...)
				break
			} else if c == '(' || c == '[' || c == '{' {
				depth--
			}
		}
	}
	return out
}

// envBindings lists the variables of a destructuring pattern. A comma inside a
// default value or its type arguments does not start another one.
func envBindings(raw, code []byte, start, end int, process bool) (out []envRead) {
	item, depth, fallback := start, 0, false
	finish := func(stop int) {
		binding := envBinding.FindSubmatchIndex(code[item:stop])
		if binding == nil {
			binding = envQuoted.FindSubmatchIndex(raw[item:stop])
		}
		for i := 2; i < len(binding); i += 2 {
			if binding[i] >= 0 {
				out = append(out, envRead{string(raw[item+binding[i] : item+binding[i+1]]), item + binding[i], process})
			}
		}
		item, fallback = stop+1, false
	}
	for i := start; i < end; i++ {
		switch code[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case '=':
			fallback = fallback || depth == 0
		case '<':
			// pick<A, B>() has type arguments. width < 600 is a comparison.
			if fallback && depth == 0 {
				i = typeArgumentsEnd(code, i, end)
			}
		case ',':
			if depth == 0 {
				finish(i)
			}
		}
	}
	finish(end)
	return out
}

// typeArgumentsEnd returns the closing > of the type arguments of a call that
// open at start, or start when it is a comparison.
func typeArgumentsEnd(code []byte, start, end int) int {
	depth := 0
	for i := start; i < end; i++ {
		switch code[i] {
		case '<', '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case '>':
			if code[i-1] == '=' {
				continue // The arrow of a function type.
			}
			if depth--; depth == 0 {
				if i+1 < end && code[i+1] == '(' {
					return i
				}
				return start
			}
		case '=', '?':
			if depth == 1 && code[i+1] != '>' {
				return start
			}
		case ';':
			if depth == 1 {
				return start
			}
		}
		if depth <= 0 {
			return start
		}
	}
	return start
}

func publicEnv(name string) bool {
	return name == "NODE_ENV" || strings.HasPrefix(name, "NEXT_PUBLIC_") || strings.HasPrefix(name, "EXPO_PUBLIC_") || strings.HasPrefix(name, "VITE_")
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
var commentLine = regexp.MustCompile(`^\s*(?:\{\s*)?(?://|#|/\*|\*|--|<!--)`)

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
		// A comment line covers the line below. A comment after code covers its own line.
		prev := bytes.LastIndexByte(raw[:start-1], '\n') + 1
		return commentLine.Match(raw[prev:start-1]) && allowSecurity.Match(raw[prev:start-1])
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

// scriptCode blanks comments and literals while retaining byte offsets. The
// expressions of a template literal are code.
func scriptCode(raw []byte, python bool) []byte {
	code := bytes.Clone(raw)
	var open []int // Braces inside each open template expression.
	// template blanks literal text up to an expression or the closing backtick.
	template := func(start, i int) int {
		for ; i < len(raw); i++ {
			if raw[i] == '\\' {
				i++
			} else if raw[i] == '`' {
				i++
				break
			} else if bytes.HasPrefix(raw[i:], []byte("${")) {
				open = append(open, 0)
				i += 2
				break
			}
		}
		i = min(i, len(raw))
		blankBytes(code, start, i)
		return i
	}
	for i := 0; i < len(raw); {
		end := i
		switch last := len(open) - 1; {
		case raw[i] == '`' && !python:
			i = template(i, i+1)
			continue
		case last >= 0 && raw[i] == '}' && open[last] == 0:
			open = open[:last]
			i = template(i, i+1)
			continue
		case last >= 0 && raw[i] == '{':
			open[last]++
			i++
			continue
		case last >= 0 && raw[i] == '}':
			open[last]--
			i++
			continue
		case python && (bytes.HasPrefix(raw[i:], []byte("'''")) || bytes.HasPrefix(raw[i:], []byte(`"""`))):
			end = quotedEnd(raw, i, 3)
		case raw[i] == '\'' || raw[i] == '"':
			end = lineStringEnd(raw, i)
		case python && raw[i] == '#' || !python && bytes.HasPrefix(raw[i:], []byte("//")):
			end = len(raw)
			if n := bytes.IndexByte(raw[i:], '\n'); n >= 0 {
				end = i + n
			}
		case !python && bytes.HasPrefix(raw[i:], []byte("/*")):
			end = len(raw)
			if n := bytes.Index(raw[i+2:], []byte("*/")); n >= 0 {
				end = i + 2 + n + 2
			}
		default:
			i++
			continue
		}
		blankBytes(code, i, end)
		i = end
	}
	return code
}

// lineStringEnd stops at the line end, so an apostrophe in markup hides one line at most.
func lineStringEnd(raw []byte, start int) int {
	for i := start + 1; i < len(raw); i++ {
		switch raw[i] {
		case '\\':
			i++
		case '\n':
			return i
		case raw[start]:
			return i + 1
		}
	}
	return len(raw)
}
