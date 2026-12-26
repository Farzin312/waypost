package gitdiff

import (
	"bytes"
	"path/filepath"
	"strings"
)

// ParseNameStatusZ parses NUL-delimited `git diff -M --name-status -z` output,
// preserving literal non-ASCII/special path bytes and BOTH sides of renames/copies.
func ParseNameStatusZ(out []byte) []Change {
	var changes []Change
	tokens := bytes.Split(out, []byte{0})
	for i := 0; i < len(tokens); {
		status := string(tokens[i])
		if status == "" {
			i++
			continue
		}
		code := string(status[0])
		switch code {
		case "R", "C":
			if i+2 < len(tokens) {
				changes = append(changes, Change{
					Status:  code,
					OldPath: filepath.ToSlash(string(tokens[i+1])),
					Path:    filepath.ToSlash(string(tokens[i+2])),
				})
				i += 3
			} else {
				i = len(tokens)
			}
		default:
			if i+1 < len(tokens) {
				changes = append(changes, Change{
					Status: code,
					Path:   filepath.ToSlash(string(tokens[i+1])),
				})
				i += 2
			} else {
				i = len(tokens)
			}
		}
	}
	return changes
}

// ParseNameStatus parses line-delimited `git diff -M --name-status` output.
func ParseNameStatus(out string) []Change {
	var changes []Change
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 2 || len(fields[0]) == 0 {
			continue
		}
		code := string(fields[0][0])
		switch code {
		case "R", "C":
			if len(fields) >= 3 {
				changes = append(changes, Change{
					Status:  code,
					OldPath: filepath.ToSlash(fields[1]),
					Path:    filepath.ToSlash(fields[2]),
				})
			}
		default:
			changes = append(changes, Change{
				Status: code,
				Path:   filepath.ToSlash(fields[1]),
			})
		}
	}
	return changes
}
