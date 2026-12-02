package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// clientPackage writes a client archive in the release format.
func clientPackage(t *testing.T, dir, version, plat string) string {
	t.Helper()
	files := map[string]string{"ael": "#!/bin/sh\necho new\n", "THIRD_PARTY_NOTICES.txt": "notices\n", "README.md": "# AEL client\n"}
	type pf struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
	}
	meta := map[string]any{"version": version, "build": "test", "commit": strings.Repeat("a", 40), "kind": "client", "platform": plat, "protocols": map[string]int{"api": 1, "skill": 1, "cli_output": 1}}
	list := []pf{}
	for _, name := range []string{"ael", "THIRD_PARTY_NOTICES.txt", "README.md"} {
		sum := sha256.Sum256([]byte(files[name]))
		list = append(list, pf{name, hex.EncodeToString(sum[:]), int64(len(files[name]))})
	}
	meta["files"] = list
	raw, _ := json.Marshal(meta)
	files["package.json"] = string(raw)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range []string{"README.md", "THIRD_PARTY_NOTICES.txt", "ael", "package.json"} {
		mode := int64(0o644)
		if name == "ael" {
			mode = 0o755
		}
		tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(files[name])), Typeflag: tar.TypeReg})
		tw.Write([]byte(files[name]))
	}
	tw.Close()
	gz.Close()
	p := filepath.Join(dir, "ael-client-"+version+"-"+plat+".tar.gz")
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUpgradeFromLocalPackage(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "bin", "ael")
	os.MkdirAll(filepath.Dir(exe), 0o755)
	os.WriteFile(exe, []byte("old"), 0o755)
	run := func(probeVersion string, args ...string) (string, string, int) {
		var out, errb bytes.Buffer
		env := &Env{Dir: dir, Stdout: &out, Stderr: &errb, Getenv: func(string) string { return "" }, Executable: exe,
			Probe: func(string) (string, error) { return probeVersion, nil }}
		code := Run(env, args)
		return out.String(), errb.String(), code
	}
	pkg := clientPackage(t, dir, "0.3.9", platform())

	out, errs, code := run("0.3.9", "upgrade", "--from", pkg, "--check")
	if code != 0 || !strings.Contains(out, "0.3.9") {
		t.Fatalf("check: %d %q %q", code, out, errs)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Fatal("--check must not replace anything")
	}
	if _, errs, code := run("0.0.1", "upgrade", "--from", pkg); code == 0 || !strings.Contains(errs, "nothing was replaced") {
		t.Fatalf("a binary reporting the wrong version is refused: %s", errs)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Fatal("refused upgrade must keep the old binary")
	}
	out, _, code = run("0.3.9", "upgrade", "--from", pkg)
	if code != 0 || !strings.Contains(out, "publisher not verified") {
		t.Fatalf("upgrade: %d %s", code, out)
	}
	if b, _ := os.ReadFile(exe); !strings.Contains(string(b), "echo new") {
		t.Fatal("binary not replaced")
	}
	if b, _ := os.ReadFile(exe + ".previous"); string(b) != "old" {
		t.Fatal("previous binary must be kept")
	}
	other := clientPackage(t, t.TempDir(), "0.3.9", "plan9-arm")
	if _, errs, code := run("0.3.9", "upgrade", "--from", other); code == 0 {
		t.Fatalf("wrong platform must be refused: %s", errs)
	}
	if _, errs, code := run("0.3.9", "upgrade", "--from", pkg, "--version", "0.4.0"); code == 0 || !strings.Contains(errs, "wanted 0.4.0") {
		t.Fatalf("version mismatch: %s", errs)
	}
}

func TestUpgradeNotice(t *testing.T) {
	w := newWorld(t)
	w.h.Version, w.h.RecommendedClient = "9.0.0", "9.0.0"
	w.ok("", "init", "--server", w.serverURL, "--project", "demo")
	noticed = false
	_, errs, _ := w.run("dev", "", "task", "list")
	if !strings.Contains(errs, "推荐客户端 9.0.0") {
		t.Fatalf("notice: %q", errs)
	}
	_, errs, _ = w.run("dev", "", "task", "list")
	if strings.Contains(errs, "推荐客户端") {
		t.Fatal("notice only once per process")
	}
	out := w.ok("", "version", "--check")
	if !strings.Contains(out, "推荐客户端 9.0.0：运行 ael upgrade") {
		t.Fatalf("version --check: %s", out)
	}
}
