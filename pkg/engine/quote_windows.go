//go:build windows

package engine

import (
	"regexp"
	"strings"
)

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_+=:./\\-]+$`)

// PowerShell reads these curly quotes as single quotes too.
var singleQuotes = strings.NewReplacer("'", "''", "\u2018", "\u2018\u2018", "\u2019", "\u2019\u2019", "\u201a", "\u201a\u201a", "\u201b", "\u201b\u201b")

// quote is s as one PowerShell argument, in single quotes unless it is plain.
// shortcut: PowerShell only, the shell the Windows install uses; cmd.exe
// quotes differently.
func quote(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return "'" + singleQuotes.Replace(s) + "'"
}

// quoteProgram is quote for the program at the start of a command, which
// PowerShell runs from a string only after &.
func quoteProgram(s string) string {
	if q := quote(s); q != s {
		return "& " + q
	}
	return s
}
