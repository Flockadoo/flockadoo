package verify

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/testenv/fakeplatform"
)

const cachedRepo = "org/M-GGUF"

// hubWith is a hub cache holding files under cachedRepo's folder; a ref file
// holds the commit it names.
func hubWith(t *testing.T, refs map[string]string, files ...string) (repoDir string) {
	t.Helper()
	hub := t.TempDir()
	t.Setenv("HF_HUB_CACHE", hub)
	repoDir = filepath.Join(hub, HFRepoToCacheDir(cachedRepo))
	writeFiles(t, repoDir, files...)
	for ref, commit := range refs {
		writeFiles(t, repoDir, "refs/"+ref)
		writeFile(t, filepath.Join(repoDir, "refs"), ref, commit)
	}
	return repoDir
}

// Without a pinned commit both lookups take refs/main, else the only snapshot
// that holds the model, and never guess between two.
func TestAnUnpinnedModelIsFoundInTheHubCache(t *testing.T) {
	lookups := map[string]func() (string, error){
		"config.json": func() (string, error) { return ResolveHFModelRoot("", cachedRepo, "") },
		"m.gguf":      func() (string, error) { return resolveGGUFSnapshot(cachedRepo, "") },
	}
	for weights, find := range lookups {
		for _, tc := range []struct {
			name    string
			refs    map[string]string
			files   []string
			want    string // the snapshot, or
			wantErr string
		}{
			{name: "refs/main of two", refs: map[string]string{"main": "bbb\n"}, files: []string{"snapshots/aaa/" + weights, "snapshots/bbb/" + weights}, want: "bbb"},
			{name: "the only one with the model", files: []string{"snapshots/aaa/README.md", "snapshots/bbb/" + weights, "snapshots/notes"}, want: "bbb"},
			{name: "refs/main without its snapshot", refs: map[string]string{"main": "ccc"}, files: []string{"snapshots/aaa/" + weights}, want: "aaa"},
			{name: "an empty refs/main", refs: map[string]string{"main": "\n"}, files: []string{"snapshots/aaa/" + weights}, want: "aaa"},
			{name: "two", files: []string{"snapshots/aaa/" + weights, "snapshots/bbb/" + weights}, wantErr: "multiple "},
			{name: "none with the model", files: []string{"snapshots/aaa/README.md"}, wantErr: "no "},
			{name: "not downloaded", wantErr: "no "},
		} {
			repoDir := hubWith(t, tc.refs, tc.files...)
			got, err := find()
			if tc.wantErr != "" {
				if err == nil || got != "" || !strings.HasPrefix(err.Error(), tc.wantErr) {
					t.Errorf("%s, %s: %q, %v; want an error starting %q", weights, tc.name, got, err, tc.wantErr)
				}
				continue
			}
			if want := filepath.Join(repoDir, "snapshots", tc.want); err != nil || got != want {
				t.Errorf("%s, %s: %q, %v; want %q", weights, tc.name, got, err, want)
			}
		}
	}
}

func TestARefNamesASnapshotThatHoldsTheModel(t *testing.T) {
	repoDir := hubWith(t, map[string]string{"empty": "", "gone": "ccc", "main": "aaa"}, "snapshots/aaa/m.gguf")
	for ref, want := range map[string]string{"main": filepath.Join(repoDir, "snapshots", "aaa"), "empty": "", "gone": "", "none": ""} {
		if got, err := ggufSnapshot(repoDir, ref); got != want || (err == nil) != (want != "") {
			t.Errorf("%s: %q, %v; want %q", ref, got, err, want)
		}
	}
}

func TestOnlyAGGUFFileMakesAGGUFFolder(t *testing.T) {
	for file, want := range map[string]bool{"README.md": false, "x.gguf/README.md": false, "BF16/M.GGUF": true} {
		dir := t.TempDir()
		writeFiles(t, dir, file)
		if got := dirHasGGUF(dir); got != want {
			t.Errorf("%s: %v, want %v", file, got, want)
		}
	}
}

// llama.cpp's flat cache has no folders: a file the catalog names in one is
// found by its cache name.
func TestAFileNamedInAFolderIsFoundInTheFlatCache(t *testing.T) {
	const cached = "org_M-GGUF_M-BF16-00001-of-00001.gguf"
	for name, files := range map[string][]string{"no folder": {cached}, "a file of the folder's name": {cached, "BF16"}} {
		dir := t.TempDir()
		writeFiles(t, dir, files...)
		stats, err := ggufStats(dir, cachedRepo, "BF16/M-BF16-00001-of-00001.gguf")
		if _, ok := stats["M-BF16-00001-of-00001.gguf"]; err != nil || !ok || len(stats) != 1 {
			t.Errorf("%s: %v, %v; want the one file", name, stats, err)
		}
	}
}

func TestAGGUFThatIsNotThereIsAnError(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, "other.gguf")
	for _, tc := range []struct{ repo, file, want string }{
		{cachedRepo, "m.gguf", "no GGUF for m.gguf in " + dir},
		{"", "m.gguf", "llama.cpp catalog row needs hf_repo and gguf_file"},
		{cachedRepo, "", "llama.cpp catalog row needs hf_repo and gguf_file"},
	} {
		if stats, err := ggufStats(dir, tc.repo, tc.file); err == nil || err.Error() != tc.want {
			t.Errorf("%q in %q: %v, %v; want %q", tc.file, tc.repo, stats, err, tc.want)
		}
	}
}

// listed is a catalog holding entries, without a server.
func listed(entries ...CatalogEntry) *Catalog {
	c := NewCatalog("", "", "")
	for _, e := range entries {
		c.entries[e.Alias] = e
	}
	return c
}

func TestWhereALlamaCppModelIsMeasured(t *testing.T) {
	repo, file, cache := cachedRepo, "m.gguf", t.TempDir()
	t.Setenv("LLAMA_CACHE", cache)
	entry := CatalogEntry{Alias: "org/m", HFRepo: &repo, GGUFFile: &file}
	rootFor := func(override string) string {
		t.Helper()
		root, err := NewVerifier(listed(entry), nil, "llama_cpp", override).resolveLlamaRoot(entry)
		if err != nil {
			t.Fatal(err)
		}
		return root
	}
	repoDir := hubWith(t, nil, "snapshots/aaa/m.gguf")
	if got, want := rootFor(""), filepath.Join(repoDir, "snapshots", "aaa"); got != want {
		t.Errorf("downloaded with hf: %s, want %s", got, want)
	}
	if got := rootFor(cache); got != cache {
		t.Errorf("with a folder of its own: %s, want %s", got, cache)
	}
	hubWith(t, nil)
	if got := rootFor(""); got != cache {
		t.Errorf("not in the hub cache: %s, want llama.cpp's %s", got, cache)
	}
}

func TestALlamaCppModelIsMeasuredByItsGGUF(t *testing.T) {
	hubWith(t, nil, "snapshots/aaa/m.gguf", "snapshots/aaa/other.gguf")
	repo, file := cachedRepo, " m.gguf "
	plat := fakeplatform.New(t, "k")
	plat.Set(http.MethodPost, "/api/provider/verify-model", fakeplatform.JSON(http.StatusOK, map[string]string{"verification_status": "verified"}))
	v := NewVerifier(listed(CatalogEntry{ID: "e1", Alias: "org/m", HFRepo: &repo, GGUFFile: &file}), NewServerClient(plat.URL, "k"), "llama_cpp", "")
	if status, err := v.Check(t.Context(), "org/m"); err != nil || status != StatusVerified {
		t.Fatalf("Check = %q, %v; want verified", status, err)
	}
	var body verifyModelRequest
	if err := json.Unmarshal(plat.Requests(http.MethodPost, "/api/provider/verify-model")[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Files) != 1 || body.Files[0].Name != "m.gguf" || body.Files[0].HashMethod != "full" {
		t.Errorf("measured %+v, want the catalog's file in full", body.Files)
	}
	if got := ggufName(CatalogEntry{}); got != "" {
		t.Errorf("a row without a GGUF names %q", got)
	}
}

func TestTheCatalogRowNamesTheRepoAndRef(t *testing.T) {
	blank, repo, ref := "  ", " org/other ", " main "
	for _, tc := range []struct {
		entry     CatalogEntry
		repo, ref string
	}{
		{CatalogEntry{}, "org/m", ""},
		{CatalogEntry{HFRepo: &blank, HFRef: &blank}, "org/m", ""},
		{CatalogEntry{HFRepo: &repo, HFRef: &ref}, "org/other", "main"},
	} {
		if got := hfRepoForCatalog("org/m", tc.entry); got != tc.repo {
			t.Errorf("repo %q, want %q", got, tc.repo)
		}
		if got := hfRefForCatalog(tc.entry); got != tc.ref {
			t.Errorf("ref %q, want %q", got, tc.ref)
		}
	}
}

func TestOnlyWeightsAndTheirSettingsAreMeasured(t *testing.T) {
	names := []string{
		"config.json", "model-00001-of-00002.safetensors", "pytorch_model-00001-of-00002.bin", "model.bin",
		"pytorch_model.bin.index.json", "model.safetensors.index.json", "training_args.bin", "optimizer.bin", ".DS_Store",
	}
	if got := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return !isManifestFile(n) }); !slices.Equal(got, names[:4]) {
		t.Errorf("measured %v, want %v", got, names[:4])
	}
}

// The largest header the format allows is read, so a file that ends before it
// does is cut short, not too large.
func TestTheLargestSafetensorsHeaderIsAllowed(t *testing.T) {
	path := writeBytes(t, "m.safetensors", []byte{0x00, 0xe1, 0xf5, 0x05, 0, 0, 0, 0}) // 100,000,000
	if _, err := FileHash(path, "safetensors_header"); err == nil || !strings.HasPrefix(err.Error(), "truncated safetensors header") {
		t.Errorf("err %v, want a truncated header", err)
	}
}
