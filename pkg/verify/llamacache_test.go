package verify

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMeasureGGUFShardPrefix(t *testing.T) {
	dir := t.TempDir()
	repo := "Qwen/Qwen2.5-7B-Instruct-GGUF"
	write := func(name string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("Qwen_Qwen2.5-7B-Instruct-GGUF_qwen-Q4_K_M-00001-of-00002.gguf")
	write("Qwen_Qwen2.5-7B-Instruct-GGUF_qwen-Q4_K_M-00002-of-00002.gguf")
	write("Qwen_Qwen2.5-7B-Instruct-GGUF_qwen-Q8_0.gguf")

	files, err := measureGGUF(dir, repo, "qwen-Q4_K_M.gguf")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("files = %+v", files)
	}
	if files[0].HashMethod != "full" || files[0].Name == "" {
		t.Fatalf("measurement = %+v", files[0])
	}
}

func TestMeasureGGUFHuggingFaceName(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gpt-oss-20b-MXFP4.gguf"), []byte("weights"), 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := measureGGUF(dir, "ggml-org/gpt-oss-20b-GGUF", "gpt-oss-20b-MXFP4.gguf")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name != "gpt-oss-20b-MXFP4.gguf" {
		t.Fatalf("files = %+v", files)
	}
}

func TestResolveGGUFSnapshot(t *testing.T) {
	hub := t.TempDir()
	t.Setenv("HF_HUB_CACHE", hub)
	snap := filepath.Join(hub, "models--ggml-org--gpt-oss-20b-GGUF", "snapshots", "abc123")
	if err := os.MkdirAll(snap, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(hub, "models--ggml-org--gpt-oss-20b-GGUF", "refs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(snap, "gpt-oss-20b-MXFP4.gguf"), []byte("w"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hub, "models--ggml-org--gpt-oss-20b-GGUF", "refs", "main"), []byte("abc123\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := resolveGGUFSnapshot("ggml-org/gpt-oss-20b-GGUF", "")
	if err != nil {
		t.Fatal(err)
	}
	if got != snap {
		t.Fatalf("snapshot = %s", got)
	}
}

// writeFiles creates each named file, folders included, under root.
func writeFiles(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, name := range names {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// Full-precision GGUFs above about 25B parameters are split and usually sit in
// a folder (unsloth's BF16/): the snapshot holds no GGUF at its top level.
func TestResolveGGUFSnapshotWithTheGGUFInAFolder(t *testing.T) {
	hub := t.TempDir()
	t.Setenv("HF_HUB_CACHE", hub)
	repoDir := filepath.Join(hub, "models--unsloth--Qwen3-30B-A3B-Instruct-2507-GGUF")
	snap := filepath.Join(repoDir, "snapshots", "eea7b2be")
	writeFiles(t, snap, "BF16/Qwen3-30B-A3B-Instruct-2507-BF16-00001-of-00002.gguf")
	got, err := resolveGGUFSnapshot("unsloth/Qwen3-30B-A3B-Instruct-2507-GGUF", "eea7b2be")
	if err != nil {
		t.Fatal(err)
	}
	if got != snap {
		t.Fatalf("snapshot = %s, want %s", got, snap)
	}
}

// The names reported must be the manifest's: relative to the snapshot, folder
// included. Another folder's files and the top-level quants are not the build.
func TestMeasureGGUFInAFolderNamesFilesAsTheManifestDoes(t *testing.T) {
	snap := t.TempDir()
	writeFiles(t, snap,
		"BF16/Model-BF16-00001-of-00002.gguf",
		"BF16/Model-BF16-00002-of-00002.gguf",
		"F16/Model-F16-00001-of-00002.gguf",
		"Model-Q4_K_M.gguf",
	)
	files, err := measureGGUF(snap, "org/Model-GGUF", "BF16/Model-BF16-00001-of-00002.gguf")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range files {
		names = append(names, f.Name)
	}
	want := []string{"BF16/Model-BF16-00001-of-00002.gguf", "BF16/Model-BF16-00002-of-00002.gguf"}
	if len(names) != len(want) || names[0] != want[0] || names[1] != want[1] {
		t.Fatalf("names = %v, want %v", names, want)
	}
}

// A split file named by its first shard (the catalog's rule) is every shard.
func TestMeasureGGUFNamedByItsFirstShardTakesEveryShard(t *testing.T) {
	snap := t.TempDir()
	writeFiles(t, snap,
		"qwen2.5-7b-instruct-fp16-00001-of-00002.gguf",
		"qwen2.5-7b-instruct-fp16-00002-of-00002.gguf",
		"qwen2.5-7b-instruct-q4_k_m.gguf",
	)
	files, err := measureGGUF(snap, "Qwen/Qwen2.5-7B-Instruct-GGUF", "qwen2.5-7b-instruct-fp16-00001-of-00002.gguf")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[1].Name != "qwen2.5-7b-instruct-fp16-00002-of-00002.gguf" {
		t.Fatalf("files = %+v", files)
	}
}

// The hub cache stores each file as a link to its blob: the size reported is
// the blob's, not the link's.
func TestMeasureGGUFReportsTheLinkedFilesSize(t *testing.T) {
	snap := t.TempDir()
	writeFiles(t, snap, "blobs/abc")
	if err := os.Symlink(filepath.Join(snap, "blobs", "abc"), filepath.Join(snap, "model.gguf")); err != nil {
		t.Skip("symlinks unavailable: ", err) //nolint:forbidigo // Windows without developer mode cannot create symlinks
	}
	files, err := measureGGUF(snap, "org/m-GGUF", "model.gguf")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Size != int64(len("blobs/abc")) {
		t.Fatalf("files = %+v, want one file of %d bytes", files, len("blobs/abc"))
	}
}
