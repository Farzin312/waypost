package video

import (
	"errors"
	"fmt"
	"strings"
)

// sheetPathParts is a path as it was written: the folder it starts from, every
// step from there, and the file.
type sheetPathParts struct {
	anchor string
	steps  []string
	name   string
}

// splitSheetPath cleans nothing, because a step before ".." can be a link. The
// rules are an argument, so each system can check both. On Windows a path can
// start from a drive, a share, the current drive or the current folder of a
// drive. Device paths such as \\.\ and \\?\ skip the usual rules and are refused.
func splitSheetPath(path string, windows bool) (sheetPathParts, error) {
	separators, root := "/", "/"
	if windows {
		separators, root = `\/`, `\`
	}
	separator := func(c rune) bool { return strings.ContainsRune(separators, c) }
	rooted := func(s string) bool { return s != "" && separator(rune(s[0])) }

	parts, rest := sheetPathParts{anchor: "."}, path
	switch {
	case windows && len(path) > 1 && rooted(path) && rooted(path[1:]):
		host, afterHost := cutAny(path[2:], separators)
		share, afterShare := cutAny(afterHost, separators)
		if host == "" || host == "." || host == "?" || share == "" || afterShare == "" {
			return parts, fmt.Errorf(`%q is not a file on a share, as in \\host\share\sheet.png`, path)
		}
		parts.anchor, rest = `\\`+host+`\`+share+`\`, afterShare
	case windows && len(path) > 1 && path[1] == ':' && strings.ContainsRune("abcdefghijklmnopqrstuvwxyz", rune(path[0]|0x20)):
		parts.anchor, rest = path[:2]+".", path[2:]
		if rooted(rest) {
			parts.anchor = path[:2] + root
		}
	case rooted(path):
		parts.anchor = root
	}
	// A colon names a hidden stream of another file, and \??\ is a device path.
	if windows && strings.ContainsAny(rest, ":?") {
		return parts, fmt.Errorf("%q has a character that no Windows file name can hold", path)
	}
	last := strings.LastIndexAny(rest, separators) + 1
	parts.steps, parts.name = strings.FieldsFunc(rest[:last], separator), rest[last:]
	if parts.name == "" || parts.name == "." || parts.name == ".." {
		return parts, errors.New("the path needs a file name")
	}
	return parts, nil
}

func cutAny(s, separators string) (before, after string) {
	if i := strings.IndexAny(s, separators); i >= 0 {
		return s[:i], s[i+1:]
	}
	return s, ""
}
