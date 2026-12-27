package setup

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/verify"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The configured GGUF file follows the downloaded commit's.
func TestModelDownloadRemembersTheCommitsGGUFFile(t *testing.T) {
	file := "m-new.gguf"
	w := newModelWorld(t)
	w.entries["org/m"] = verify.CatalogEntry{Alias: "org/m", Revisions: []verify.CatalogRevision{
		{ServiceType: "llama_cpp", HFRepo: "org/m-GGUF", HFRevision: curSHA, GGUFFile: &file, Status: "current", SizeBytes: 1},
	}}
	w.cfg.Provider.Engine, w.cfg.Provider.GGUFFile = "llama_cpp", "m-old.gguf"
	if err := w.run(t, "download"); err != nil {
		t.Fatal(err)
	}
	if got := w.cfg.Provider; got.GGUFFile != file || got.HFRepo != "org/m-GGUF" {
		t.Errorf("remembered %s of %s, want %s of org/m-GGUF", got.GGUFFile, got.HFRepo, file)
	}
}

// The list has one heading, then one line for each snapshot, by alias.
func TestModelListHasOneLineForEachSnapshotUnderOneHeading(t *testing.T) {
	w := newModelWorld(t)
	other := w.entries["org/other"]
	other.Alias = "a/first"
	w.entries["a/first"] = other
	delete(w.entries, "org/other")
	w.weights(t, "org/m", curSHA, 10)
	w.weights(t, "org/m", accSHA, 10)
	w.weights(t, "org/other", oldSHA, 10)
	if err := w.run(t, "list"); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range strings.Split(strings.TrimSpace(w.out.String()), "\n") {
		f := strings.Fields(l)
		got = append(got, f[0]+" "+f[1])
	}
	want := []string{"MODEL COMMIT", "a/first " + oldSHA, "org/m " + curSHA, "org/m " + accSHA}
	if !slices.Equal(got, want) {
		t.Errorf("list has %q, want %q\n%s", got, want, w.out.String())
	}
}

func TestRevisionReposFallsBackToTheEntrysOwnRepo(t *testing.T) {
	repo, none := "org/m-weights", ""
	revs := []verify.CatalogRevision{
		{ServiceType: "vllm", HFRepo: "org/m"}, {ServiceType: "vllm", HFRepo: "org/m"}, {ServiceType: "llama_cpp", HFRepo: "org/m-GGUF"},
	}
	for _, tc := range []struct {
		name  string
		entry verify.CatalogEntry
		want  []string
	}{
		{"the revisions' repos, each once", verify.CatalogEntry{HFRepo: &repo, Revisions: revs}, []string{"org/m"}},
		{"no revisions", verify.CatalogEntry{HFRepo: &repo}, []string{repo}},
		{"an empty repo", verify.CatalogEntry{HFRepo: &none}, nil},
		{"no repo", verify.CatalogEntry{}, nil},
	} {
		if got := revisionRepos(tc.entry, "vllm"); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestSnapshotSizeAddsUpEveryFile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a"), "123")
	writeFile(t, filepath.Join(dir, "sub", "b"), "4567")
	if got := snapshotSize(dir); got != 7 {
		t.Errorf("size %d, want 7", got)
	}
	if got := snapshotSize(filepath.Join(dir, "missing")); got != 0 {
		t.Errorf("size of a missing snapshot %d, want 0", got)
	}
}

func TestHumanBytes(t *testing.T) {
	for n, want := range map[int64]string{
		1_500: "1.5 kB", 999_999: "1000.0 kB", 1_000_000: "1.0 MB", 2_500_000: "2.5 MB", 1_000_000_000: "1.0 GB", 2_500_000_000: "2.5 GB",
	} {
		if got := humanBytes(n); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", n, got, want)
		}
	}
}

// What verify measures: the commit it is asked for, else the one the client
// serves, else the live one on disk, the current one first.
func TestModelVerifyChoosesTheCommitToMeasure(t *testing.T) {
	cur := verify.CatalogRevision{ServiceType: "vllm", HFRepo: "org/m", HFRevision: curSHA, Status: "current"}
	acc := verify.CatalogRevision{ServiceType: "vllm", HFRepo: "org/m", HFRevision: accSHA, Status: "accepted"}
	gguf := verify.CatalogRevision{ServiceType: "llama_cpp", HFRepo: "org/m", HFRevision: oldSHA, Status: "current"}
	for _, tc := range []struct {
		name    string
		revs    []verify.CatalogRevision
		cached  []string // commits of org/m
		served  string
		args    []string
		want    string
		wantErr string
	}{
		{name: "the one asked for, not the served one", revs: []verify.CatalogRevision{cur, acc}, cached: []string{curSHA, accSHA}, served: accSHA, args: []string{"--revision", curSHA}, want: "org/m@" + curSHA},
		{name: "only the accepted one is on disk", revs: []verify.CatalogRevision{acc, cur}, cached: []string{accSHA}, want: "org/m@" + accSHA},
		{name: "both, the current one last", revs: []verify.CatalogRevision{acc, cur}, cached: []string{accSHA, curSHA}, want: "org/m@" + curSHA},
		{name: "both, the current one first", revs: []verify.CatalogRevision{cur, acc}, cached: []string{accSHA, curSHA}, want: "org/m@" + curSHA},
		{name: "only another engine's is on disk", revs: []verify.CatalogRevision{cur, gguf}, cached: []string{oldSHA}, wantErr: "org/m is not in "},
		{name: "the one asked for is not on disk", revs: []verify.CatalogRevision{cur}, args: []string{"--revision", accSHA}, wantErr: "org/m at " + accSHA + " is not in "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newModelWorld(t)
			w.entries["org/m"] = verify.CatalogEntry{Alias: "org/m", Revisions: tc.revs}
			w.cfg.Provider.HFRevision = tc.served
			for _, sha := range tc.cached {
				w.cache(t, "org/m", sha, "")
				w.answers[sha] = verify.StatusVerified
			}
			err := w.run(t, append([]string{"verify"}, tc.args...)...)
			if tc.wantErr != "" {
				if err == nil || !strings.HasPrefix(err.Error(), tc.wantErr) || len(w.verified) != 0 {
					t.Errorf("err %v after asking %v, want %q and nothing asked", err, w.verified, tc.wantErr)
				}
				return
			}
			if err != nil || !slices.Equal(w.verified, []string{tc.want}) {
				t.Errorf("asked %v, %v; want %s", w.verified, err, tc.want)
			}
		})
	}
}

// Another alias is measured in its own repo, whatever repo the configured
// model comes from; a commit the catalog no longer lists has no status.
func TestModelVerifyLooksInTheRepoOfTheModelItIsGiven(t *testing.T) {
	for _, tc := range []struct{ alias, repo string }{{"org/m", "org/m-weights"}, {"org/other", "org/other"}} {
		w := newModelWorld(t)
		w.cfg.Provider.HFRepo = "org/m-weights"
		sha := strings.Repeat("d", 40)
		w.cache(t, tc.repo, sha, "")
		w.answers[sha] = verify.StatusVerified
		if err := w.run(t, "verify", tc.alias, "--revision", sha); err != nil {
			t.Fatalf("%s: %v", tc.alias, err)
		}
		if !strings.HasSuffix(w.out.String(), "\nverified\n") {
			t.Errorf("%s: output %q, want a plain verified for a commit that is not live", tc.alias, w.out.String())
		}
	}
}

// An accepted commit whose files do not match is a failure, not "accepted".
func TestModelVerifyOfAnAcceptedCommitThatDoesNotMatch(t *testing.T) {
	w := newModelWorld(t)
	w.cache(t, "org/m", accSHA, "")
	w.answers[accSHA] = verify.StatusFailed
	err := w.run(t, "verify", "--revision", accSHA)
	if err == nil || strings.Contains(w.out.String(), "verified") || !strings.Contains(w.out.String(), "does not match") {
		t.Errorf("err %v, output %q; want a mismatch", err, w.out.String())
	}
}

// The disk check of a download uses the size of the commit it downloads.
func TestTheSpaceCheckUsesTheChosenCommitsSize(t *testing.T) {
	w := newRevisionWorld(t)
	entry := revisionEntry()
	entry.Revisions[0].SizeBytes = 5 * sizedGB // the current one; the accepted one is 50 GB
	var got [][]string
	fakeFetch(t, 10*sizedGB, &got)
	pending, err := planRevision(t.Context(), vllmConfig(""), "org/m", "vllm", entry, w.hub, Streams{Out: &w.out})
	if err != nil || pending == nil {
		t.Fatalf("planRevision = %v, pending %v", err, pending != nil)
	}
	if err := pending(t.Context()); err != nil || len(got) != 1 {
		t.Errorf("with 10 GB free for 5 GB: err %v, downloads %v; want one", err, got)
	}
}

// startRevision reads the real catalog, and saves the choice when it is given
// a config file.
func TestTheStartPinsTheCatalogsCommitAndSavesIt(t *testing.T) {
	plat := revisionPlatform(t)
	for _, saved := range []bool{true, false} {
		w := newRevisionWorld(t)
		t.Setenv("HF_HUB_CACHE", w.hub)
		w.cache(t, "org/m", curSHA, "")
		cfg := vllmConfig("")
		cfg.Provider.URL = plat.URL
		path := ""
		if saved {
			path = filepath.Join(t.TempDir(), "config.yaml")
		}
		if err := startRevision(path, &w.out)(t.Context(), cfg); err != nil {
			t.Fatalf("saved %v: %v", saved, err)
		}
		if cfg.Provider.HFRevision != curSHA {
			t.Errorf("saved %v: hf_revision %q, want %s", saved, cfg.Provider.HFRevision, curSHA)
		}
		if saved {
			if onDisk, err := config.Load(path); err != nil || onDisk.Provider.HFRevision != curSHA {
				t.Errorf("the choice was not saved: %v", err)
			}
		}
	}
}
