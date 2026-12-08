// Command relnotes prints one version's entry from CHANGELOG.md, which is that
// release's notes on GitHub. The release workflow runs it before it builds, so
// a tag with no entry stops there instead of going out with another version's
// notes. Run it from the repository root:
//
//	go run ./internal/tools/relnotes 0.51.1 > notes.md
package main

import (
	"fmt"
	"os"
	"strings"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./internal/tools/relnotes X.Y.Z")
		os.Exit(2)
	}
	raw, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		fmt.Fprintln(os.Stderr, "relnotes:", err)
		os.Exit(1)
	}
	out, err := notes(string(raw), strings.TrimPrefix(os.Args[1], "v"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "relnotes:", err)
		os.Exit(1)
	}
	fmt.Print(out)
}

// notes is the text under "## [version]", up to the next version's heading.
func notes(changelog, version string) (string, error) {
	var body []string
	in := false
	for _, line := range strings.Split(changelog, "\n") {
		if strings.HasPrefix(line, "## [") {
			if in {
				break
			}
			in = strings.HasPrefix(line, "## ["+version+"]")
			continue
		}
		if in {
			body = append(body, line)
		}
	}
	text := strings.TrimSpace(strings.Join(body, "\n"))
	if text == "" {
		return "", fmt.Errorf("CHANGELOG.md has no entry for %s; add one before tagging", version)
	}
	return text + "\n", nil
}
