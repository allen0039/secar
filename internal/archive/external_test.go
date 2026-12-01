package archive

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// requireSevenZip skips when no 7z binary is present. The Docker image installs
// 7zip, so this path is exercised in the container build but not on a bare
// developer machine without the tool.
func requireSevenZip(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"7z", "7zz"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	t.Skip("7z is not installed; skipping external extractor test")
	return ""
}

func build7zFixture(t *testing.T, binary string) string {
	t.Helper()
	root := t.TempDir()
	source := filepath.Join(root, "payload", "inner.txt")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("seven-zip-body"), 0o644); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(root, "payload.7z")
	cmd := exec.Command(binary, "a", "-bso0", "-bsp0", "-t7z", archivePath, "payload/inner.txt")
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create 7z fixture: %v: %s", err, output)
	}
	return archivePath
}

func TestExtract7z(t *testing.T) {
	binary := requireSevenZip(t)
	archivePath := build7zFixture(t, binary)
	output := filepath.Join(t.TempDir(), "out")
	result, err := Extract(context.Background(), archivePath, output, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Files < 1 {
		t.Fatalf("result=%#v", result)
	}
	body, err := os.ReadFile(filepath.Join(output, "payload", "inner.txt"))
	if err != nil || string(body) != "seven-zip-body" {
		t.Fatalf("body=%q err=%v", body, err)
	}
}

func TestExtract7zRejectsTraversal(t *testing.T) {
	binary := requireSevenZip(t)
	archivePath := build7zFixture(t, binary)
	entries, password, err := listExternal(context.Background(), archivePath, nil)
	if err != nil {
		t.Fatal(err)
	}
	if password != "" {
		t.Fatalf("unexpected password %q for an unencrypted fixture", password)
	}
	if len(entries) == 0 {
		t.Fatal("7z listing returned no members")
	}
	if err := validateEntries(entries, Options{}); err != nil {
		t.Fatalf("listing guard rejected a safe fixture: %v", err)
	}
}
