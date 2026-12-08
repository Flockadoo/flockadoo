package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// scriptWorld runs a shell script with HOME in a temporary directory and
// fake commands first on PATH. Each fake logs its name and arguments.
func scriptWorld(t *testing.T, fakes map[string]string) (home string, run func(env []string, args ...string) (string, error), calls func() string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the shell scripts run on Linux and macOS only") //nolint:forbidigo // platform-specific: bash scripts
	}
	home = t.TempDir()
	bin := t.TempDir()
	log := filepath.Join(bin, "calls")
	for name, body := range fakes {
		script := "#!/bin/bash\necho \"" + name + " $*\" >> \"" + log + "\"\n" + body + "\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	run = func(env []string, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bash", args...)
		cmd.Env = append([]string{"HOME=" + home, "TMPDIR=" + home, "PATH=" + bin + ":/usr/bin:/bin"}, env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	calls = func() string {
		raw, _ := os.ReadFile(log)
		return string(raw)
	}
	return home, run, calls
}

// The image's binary is the one that runs, and a config that exists is the
// operator's.
func TestTheContainerKeepsItsBinaryAndItsConfig(t *testing.T) {
	home, run, calls := scriptWorld(t, map[string]string{"flockadoo": "", "curl": "exit 1", "sudo": "exit 1"})
	cfg := filepath.Join(home, ".config", "flockadoo", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := run([]string{"PROVIDER_API_KEY=k", "PROVIDER_MODEL=m"}, filepath.Join(repoRoot, "scripts", "entrypoint.sh"), "true")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := calls(); got != "" {
		t.Fatalf("with a config present the entrypoint ran:\n%s", got)
	}
}

func TestTheContainerWritesAConfigWhenThereIsNone(t *testing.T) {
	_, run, calls := scriptWorld(t, map[string]string{"flockadoo": "", "curl": "exit 1", "sudo": "exit 1"})
	script := filepath.Join(repoRoot, "scripts", "entrypoint.sh")
	if out, err := run([]string{"PROVIDER_API_KEY=k", "PROVIDER_MODEL=m", "PROVIDER_TYPE=llama_cpp"}, script, "true"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := calls()
	for _, want := range []string{"flockadoo setup --yes --no-start", "--api-key k", "--engine llama_cpp", "--llm-url http://127.0.0.1:8081", "--port 8080", "--model m"} {
		if !strings.Contains(got, want) {
			t.Errorf("setup call %q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "curl") || strings.Contains(got, "sudo") {
		t.Errorf("the entrypoint downloaded or used sudo:\n%s", got)
	}
	if _, err := run(nil, script, "true"); err == nil {
		t.Error("no API key and no config must fail")
	}
}

// A download that cannot be checked is not installed.
func TestTheInstallerStopsWithoutChecksums(t *testing.T) {
	_, run, calls := scriptWorld(t, map[string]string{
		"curl": `case "$*" in
  *api.github.com*) echo '"tag_name": "v999.0.0"' ;;
  *checksums.txt*) exit 22 ;;
  *) : > flockadoo.zip ;;
esac`,
		"unzip": "", "sudo": "", "flockadoo": "",
	})
	out, err := run(nil, filepath.Join(repoRoot, "scripts", "install.sh"))
	if err == nil || strings.Contains(calls(), "sudo") {
		t.Fatalf("err = %v, calls:\n%s\noutput:\n%s", err, calls(), out)
	}
}

// Minimal Ubuntu images have no unzip, so the installer unpacks the tar.gz
// with tar, which every Linux and macOS has.
func TestTheInstallerUsesTheTarGzNotUnzip(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "flockadoo-linux-amd64"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	tgz := filepath.Join(src, "flockadoo-linux-amd64.tar.gz")
	if out, err := exec.CommandContext(t.Context(), "tar", "-czf", tgz, "-C", src, "flockadoo-linux-amd64").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	raw, err := os.ReadFile(tgz)
	if err != nil {
		t.Fatal(err)
	}
	good := fmt.Sprintf("%x", sha256.Sum256(raw))
	for name, sum := range map[string]string{"matching checksum": good, "wrong checksum": strings.Repeat("0", 64)} {
		t.Run(name, func(t *testing.T) {
			sums := filepath.Join(t.TempDir(), "checksums.txt")
			if err := os.WriteFile(sums, []byte(sum+"  flockadoo-linux-amd64.tar.gz\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			_, run, calls := scriptWorld(t, map[string]string{
				"uname": `if [ "$1" = "-s" ]; then echo Linux; else echo x86_64; fi`,
				"curl": `case "$*" in
  *checksums.txt*) cp "` + sums + `" "$3" ;;
  *flockadoo-linux-amd64.tar.gz*) cp "` + tgz + `" "$2" ;;
  *) exit 22 ;;
esac`,
				// sudo mv only succeeds when tar unpacked the binary.
				"sudo":      `if [ "$1" = mv ]; then [ -x "$2" ] || exit 9; fi`,
				"unzip":     "exit 127",
				"flockadoo": "",
			})
			out, err := run([]string{"FLOCKADOO_SKIP_SETUP=1", "PROVIDER_API_KEY=k"}, filepath.Join(repoRoot, "scripts", "install.sh"))
			got := calls()
			if strings.Contains(got, "unzip") {
				t.Errorf("the installer called unzip:\n%s", got)
			}
			installed := strings.Contains(got, "sudo mv flockadoo-linux-amd64 /usr/local/bin/flockadoo")
			if sum == good && (err != nil || !installed) {
				t.Errorf("err = %v, output:\n%s\ncalls:\n%s", err, out, got)
			}
			if sum != good && (err == nil || installed) {
				t.Errorf("a mismatched download was installed: err = %v, calls:\n%s", err, got)
			}
		})
	}
}

// The other two installers cannot run here, so their text is checked.
func TestEveryInstallerChecksTheDownload(t *testing.T) {
	for file, check := range map[string]struct{ has, lacks string }{
		"scripts/windows-install.ps1": {"Get-FileHash", "continuing without verification"},
		"Dockerfile":                  {"sha256sum -c", "install.sh"},
	} {
		raw, err := os.ReadFile(filepath.Join(repoRoot, file))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), check.has) || strings.Contains(string(raw), check.lacks) {
			t.Errorf("%s: want %q and no %q", file, check.has, check.lacks)
		}
	}
}

// install.sh needs only tar, which every Linux and macOS has; minimal Ubuntu
// images have no unzip. The zips stay: installed updaters and Windows use them.
func TestTheReleasePublishesATarGzForEachUnixPlatform(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	yml := strings.ReplaceAll(string(raw), "\r\n", "\n") // a Windows checkout has CRLF line endings
	for _, p := range []string{"linux-amd64", "linux-arm64", "darwin-arm64"} {
		for _, want := range []string{
			"tar -czf flockadoo-" + p + ".tar.gz flockadoo-" + p + "\n", // built
			"build/flockadoo-" + p + ".tar.gz\n",                        // published
			"build/flockadoo-" + p + ".zip\n",                           // still published
		} {
			if !strings.Contains(yml, want) {
				t.Errorf("release.yml lacks %q", want)
			}
		}
	}
	if !strings.Contains(yml, "sha256sum *.zip flockadoo-*.tar.gz > checksums.txt") {
		t.Error("checksums.txt does not cover the tar.gz files")
	}
}

// Intel Macs are not supported (README), so none is released or installed.
func TestIntelMacsAreRefusedAndNotReleased(t *testing.T) {
	_, run, calls := scriptWorld(t, map[string]string{
		"uname": `if [ "$1" = "-s" ]; then echo Darwin; else echo x86_64; fi`,
		"curl":  "exit 1", "sudo": "", "flockadoo": "",
	})
	out, err := run(nil, filepath.Join(repoRoot, "scripts", "install.sh"))
	if err == nil || !strings.Contains(out, "Intel Macs are not supported") {
		t.Errorf("err = %v, output:\n%s\ncalls:\n%s", err, out, calls())
	}
	raw, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "darwin-amd64") {
		t.Error("the release still builds an Intel Mac binary")
	}
}
