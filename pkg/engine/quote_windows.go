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

// assignEnv is one PowerShell environment assignment. The value is always
// single-quoted: unquoted, = and + are operators, and $(...) runs.
func assignEnv(name, value string) string {
	return "$env:" + name + "='" + singleQuotes.Replace(value) + "'"
}

// formatDisplay runs each assignment, then the command. PowerShell has no
// NAME=value prefix; a statement ends at the semicolon.
func formatDisplay(assignments []string, command string) string {
	if len(assignments) == 0 {
		return command
	}
	if command == "" {
		return strings.Join(assignments, "; ")
	}
	return strings.Join(assignments, "; ") + "; " + command
}
