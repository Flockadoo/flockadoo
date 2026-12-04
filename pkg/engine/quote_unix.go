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
