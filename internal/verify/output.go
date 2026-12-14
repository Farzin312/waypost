package verify

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// cappedBuffer bounds captured command output in memory while preserving both
// the initial head and rolling tail so error summaries at the end are retained.
type cappedBuffer struct {
	mu        sync.Mutex
	headLimit int
	tailLimit int
	head      []byte
	tail      []byte
	dropped   int64
}

func newCappedBuffer(totalLimit int) *cappedBuffer {
	if totalLimit < 256 {
		totalLimit = 256
	}
	headLimit := totalLimit / 4
	tailLimit := totalLimit - headLimit
	return &cappedBuffer{
		headLimit: headLimit,
		tailLimit: tailLimit,
	}
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	origLen := len(p)
	if len(b.head) < b.headLimit {
		need := b.headLimit - len(b.head)
		if len(p) <= need {
			b.head = append(b.head, p...)
			return origLen, nil
		}
		b.head = append(b.head, p[:need]...)
		p = p[need:]
	}

	// Append remaining bytes into rolling tail window of size tailLimit.
	if len(p) >= b.tailLimit {
		b.dropped += int64(len(b.tail) + len(p) - b.tailLimit)
		b.tail = append(b.tail[:0], p[len(p)-b.tailLimit:]...)
		return origLen, nil
	}
	overflow := len(b.tail) + len(p) - b.tailLimit
	if overflow > 0 {
		b.dropped += int64(overflow)
		copy(b.tail, b.tail[overflow:])
		b.tail = b.tail[:len(b.tail)-overflow]
	}
	b.tail = append(b.tail, p...)
	return origLen, nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dropped == 0 {
		out := make([]byte, 0, len(b.head)+len(b.tail))
		out = append(out, b.head...)
		out = append(out, b.tail...)
		return string(out)
	}
	marker := fmt.Sprintf("\n... [%d bytes omitted] ...\n", b.dropped)
	out := make([]byte, 0, len(b.head)+len(marker)+len(b.tail))
	out = append(out, b.head...)
	out = append(out, marker...)
	out = append(out, b.tail...)
	return string(out)
}

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9\-._~+/]+=*`),
	regexp.MustCompile(`\b(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{16,}\b`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9\-_]{16,}\b`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`(?i)\b([A-Z0-9_]*(?:TOKEN|SECRET|PASSWORD|API_KEY|PRIVATE_KEY)[A-Z0-9_]*\s*[=:]\s*)(?:"[^"\r\n]*"|'[^'\r\n]*'|[^\s'"]+)`),
}

// RedactAndTrim strips likely credentials from command excerpts and bounds length,
// keeping both head and tail when truncated so trailing failure traces stay visible.
func RedactAndTrim(raw string, maxBytes int) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for _, re := range secretPatterns {
		s = re.ReplaceAllStringFunc(s, func(match string) string {
			if strings.HasPrefix(strings.ToLower(match), "bearer ") {
				return match[:7] + "[REDACTED]"
			}
			if idx := strings.IndexAny(match, "=:"); idx > 0 {
				return match[:idx+1] + "[REDACTED]"
			}
			return "[REDACTED]"
		})
	}
	if maxBytes > 0 && len(s) > maxBytes {
		const sep = "\n... [truncated] ...\n"
		if maxBytes <= len(sep)+16 {
			return s[:maxBytes] + "... [truncated]"
		}
		avail := maxBytes - len(sep)
		headLen := avail / 3
		tailLen := avail - headLen
		s = strings.TrimRight(s[:headLen], "\r\n ") + sep + strings.TrimLeft(s[len(s)-tailLen:], "\r\n ")
	}
	return s
}
