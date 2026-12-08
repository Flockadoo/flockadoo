package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// releaseWorld runs scripts/release.sh with a fake git and go. The fake git
// fails "commit" the way real git does when there is nothing to commit.
func releaseWorld(t *testing.T, env ...string) (out string, err error, calls string) {
	t.Helper()
	_, run, log := scriptWorld(t, map[string]string{
		"git": `case "$1" in
  diff) [ -z "$DIRTY" ] ;;
  rev-parse) if [ "$2" = HEAD ]; then echo "${HEAD_SHA:-aaa}"; else echo "${MAIN_SHA:-aaa}"; fi ;;
  commit) echo "nothing to commit, working tree clean"; exit 1 ;;
esac`,
		"go": `[ -z "$NO_ENTRY" ]`,
	})
	out, err = run(env, filepath.Join(repoRoot, "scripts", "release.sh"), "1.2.3")
	return out, err, log()
}

// The changelog is merged through a pull request before the release, so the
// script tags main as it is and commits nothing.
func TestTheReleaseScriptTagsMergedMain(t *testing.T) {
	out, err, calls := releaseWorld(t)
	if err != nil {
		t.Fatalf("%v\n%s\ncalls:\n%s", err, out, calls)
	}
	if !strings.Contains(calls, "git tag v1.2.3") || !strings.Contains(calls, "git push origin v1.2.3") {
		t.Errorf("no tag pushed; calls:\n%s", calls)
	}
	if strings.Contains(calls, "git commit") || strings.Contains(calls, "git add") {
		t.Errorf("the script committed; calls:\n%s", calls)
	}
}

// (negative) Nothing is tagged when the changelog has no entry, has edits the
// tag would not hold, or HEAD is not origin/main.
func TestTheReleaseScriptRefuses(t *testing.T) {
	for name, env := range map[string][]string{
		"no changelog entry":          {"NO_ENTRY=1"},
		"uncommitted changelog edits": {"DIRTY=1"},
		"HEAD is not origin/main":     {"HEAD_SHA=bbb"},
	} {
		out, err, calls := releaseWorld(t, env...)
		if err == nil || strings.Contains(calls, "git tag") || strings.Contains(calls, "git push") {
			t.Errorf("%s: err = %v, calls:\n%s\noutput:\n%s", name, err, calls, out)
		}
	}
}
