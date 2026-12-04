//go:build !windows

package engine

import (
	"regexp"
	"strings"
)

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// quote is s as one word of a POSIX shell: as it is when nothing in it means
// anything to the shell, else in single quotes, inside which nothing does.
func quote(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// quoteProgram is quote for the program at the start of a command.
func quoteProgram(s string) string { return quote(s) }

// assignEnv is one environment assignment for a POSIX shell.
func assignEnv(name, value string) string {
	return name + "=" + quote(value)
}

// formatDisplay puts assignments in front of the command. The shell applies
// them to that command and no other.
func formatDisplay(assignments []string, command string) string {
	if len(assignments) == 0 {
		return command
	}
	return strings.Join(append(assignments, command), " ")
}
