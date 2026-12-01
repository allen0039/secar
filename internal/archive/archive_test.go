package archive

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeZip(t *testing.T, path string, members map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	writer := zip.NewWriter(file)
	for name, body := range members {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestExtractZipMembers(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "SSIS-001.zip")
	writeZip(t, source, map[string]string{
		"SSIS-001/SSIS-001.mp4":     "video-bytes",
		"SSIS-001/subtitle/chs.ass": "subs",
	})
	output := filepath.Join(root, "out")
	result, err := Extract(context.Background(), source, output, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Files != 2 || result.Bytes == 0 || result.Method != "go-zip" {
		t.Fatalf("result=%#v", result)
	}
	body, err := os.ReadFile(filepath.Join(output, "SSIS-001.mp4"))
	if err != nil || string(body) != "video-bytes" {
		t.Fatalf("body=%q err=%v", body, err)
	}
}

func TestExtractZipRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "evil.zip")
	writeZip(t, source, map[string]string{"../../escape.txt": "nope"})
	_, err := Extract(context.Background(), source, filepath.Join(root, "out"), Options{})
	if !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("err=%v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "escape.txt")); statErr == nil {
		t.Fatal("traversal member was written outside the output directory")
	}
}

func TestExtractZipHonorsTotalSizeLimit(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "bomb.zip")
	writeZip(t, source, map[string]string{
		"a.bin": strings.Repeat("a", 1024),
		"b.bin": strings.Repeat("b", 1024),
	})
	_, err := Extract(context.Background(), source, filepath.Join(root, "out"), Options{MaxTotalBytes: 1500})
	if !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("err=%v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "out")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("output directory exists after a failed extraction: %v", statErr)
	}
	staging, globErr := filepath.Glob(filepath.Join(root, ".mgb-extract-*"))
	if globErr != nil {
		t.Fatal(globErr)
	}
	if len(staging) != 0 {
		t.Fatalf("staging directories were left behind: %v", staging)
	}
}

func TestExtractZipRejectsSingleLayerTraversal(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "evil.zip")
	writeZip(t, source, map[string]string{"../escape.txt": "nope"})
	_, err := Extract(context.Background(), source, filepath.Join(root, "out"), Options{})
	if !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("err=%v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "escape.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("traversal member was written: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(root, "out")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("output directory exists after rejection: %v", statErr)
	}
}

func TestExtractZipRejectsSymlinkMember(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "links.zip")
	file, err := os.Create(source)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	header := &zip.FileHeader{Name: "SSIS-001/link", Method: zip.Store}
	header.SetMode(os.ModeSymlink | 0o777)
	entry, err := writer.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("/etc/passwd")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = Extract(context.Background(), source, filepath.Join(root, "out"), Options{})
	if !errors.Is(err, ErrSymlinkMember) {
		t.Fatalf("err=%v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "out")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("output directory exists after symlink rejection: %v", statErr)
	}
}

func TestValidateNamesRejectsTraversalAndOversize(t *testing.T) {
	if err := validateNames([]string{"../escape.txt"}, Options{}); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("validateNames err=%v", err)
	}
	if err := validateNames([]string{"a/b/c.mp4"}, Options{}); err != nil {
		t.Fatalf("validateNames rejected a safe member: %v", err)
	}
	if err := validateNames([]string{"a", "b"}, Options{MaxFiles: 1}); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("validateNames max files err=%v", err)
	}
	if err := validateEntries([]externalEntry{{Name: "link", Symlink: true}}, Options{}); !errors.Is(err, ErrSymlinkMember) {
		t.Fatalf("validateEntries symlink err=%v", err)
	}
	if err := validateEntries([]externalEntry{{Name: "big", Size: 11}}, Options{MaxTotalBytes: 10}); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("validateEntries size err=%v", err)
	}
}

// fakeSevenZip installs a fake `7z` ahead of the real tool. listing controls
// stdout for `7z l`; exitCode controls whether listing succeeds. Any attempt to
// extract touches marker so the test can prove fail-closed behavior.
func fakeSevenZip(t *testing.T, listing string, exitCode int) string {
	t.Helper()
	dir := t.TempDir()
	marker := filepath.Join(dir, "extract-called")
	script := filepath.Join(dir, "7z")
	body := "#!/bin/sh\n" +
		"if [ \"$1\" = \"l\" ]; then\n" +
		"  cat <<'EOF'\n" + listing + "EOF\n" +
		"  exit " + fmt.Sprint(exitCode) + "\n" +
		"fi\n" +
		"touch " + marker + "\n" +
		"exit 1\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return marker
}

func TestExtractExternalFailsClosedWhenListingFails(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "payload.rar")
	if err := os.WriteFile(source, []byte("not really rar"), 0o644); err != nil {
		t.Fatal(err)
	}
	marker := fakeSevenZip(t, "cannot open encrypted archive\n", 1)
	_, err := Extract(context.Background(), source, filepath.Join(root, "out"), Options{})
	if !errors.Is(err, ErrEncrypted) {
		t.Fatalf("err=%v", err)
	}
	if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("extractor ran after the member listing failed")
	}
	if _, statErr := os.Stat(filepath.Join(root, "out")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("output directory was created after the listing failed")
	}
}

func TestExtractExternalRejectsListedSymlink(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "payload.7z")
	if err := os.WriteFile(source, []byte("not really 7z"), 0o644); err != nil {
		t.Fatal(err)
	}
	listing := "Path = " + source + "\nType = 7z\n\n" +
		"Path = payload/link\nType = File\nAttributes = lrwxrwxrwx\n" +
		"Symbolic Link = /etc/passwd\n\n" +
		"Path = payload/inner.txt\nType = File\nSize = 5\nAttributes = ....A\n\n"
	marker := fakeSevenZip(t, listing, 0)
	_, err := Extract(context.Background(), source, filepath.Join(root, "out"), Options{})
	if !errors.Is(err, ErrSymlinkMember) {
		t.Fatalf("err=%v", err)
	}
	if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("extractor ran with a listed symlink member")
	}
}

func TestCollectSkipsFreshAndNonArchive(t *testing.T) {
	root := t.TempDir()
	writeZip(t, filepath.Join(root, "done.zip"), map[string]string{"a.txt": "a"})
	writeZip(t, filepath.Join(root, "nested", "done.rar"), map[string]string{"a.txt": "a"})
	if err := os.WriteFile(filepath.Join(root, "readme.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeZip(t, filepath.Join(root, "busy.zip"), map[string]string{"a.txt": "a"})
	now := time.Now()
	if err := os.Chtimes(filepath.Join(root, "busy.zip"), now, now); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-2 * time.Hour)
	for _, name := range []string{"done.zip", filepath.Join("nested", "done.rar")} {
		if err := os.Chtimes(filepath.Join(root, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	candidates, err := Collect(root, 10*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 2 {
		t.Fatalf("candidates=%#v", candidates)
	}
	for _, candidate := range candidates {
		if strings.HasSuffix(candidate.Path, "busy.zip") {
			t.Fatal("a recently modified archive must not be collected")
		}
	}
}

func TestExtractRejectsUnsupportedKind(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "plain.txt")
	if err := os.WriteFile(source, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Extract(context.Background(), source, filepath.Join(root, "out"), Options{}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err=%v", err)
	}
}

func TestResolveMember(t *testing.T) {
	root := t.TempDir()
	if _, err := resolveMember(root, "a/b/c.mp4"); err != nil {
		t.Fatalf("valid member rejected: %v", err)
	}
	for _, bad := range []string{"../x", "/abs/x", `C:\abs\x`, "a/../../x", "", "a\x00b"} {
		if _, err := resolveMember(root, bad); !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("member %q accepted: %v", bad, err)
		}
	}
}

func TestExitKind(t *testing.T) {
	cases := map[string]error{
		"ok":                nil,
		"password_required": ErrEncrypted,
		"no_extractor":      ErrNoExtractor,
		"symlink_member":    ErrSymlinkMember,
		"unsafe_path":       ErrUnsafePath,
		"limit_exceeded":    ErrLimitExceeded,
		"canceled":          context.Canceled,
		"timeout":           context.DeadlineExceeded,
		"failed":            errors.New("boom"),
	}
	for want, err := range cases {
		if got := ExitKind(err); got != want {
			t.Fatalf("ExitKind(%v)=%s want %s", err, got, want)
		}
	}
}

func TestCommitStagingPreflightsAllConflicts(t *testing.T) {
	root := t.TempDir()
	staging := filepath.Join(root, "staging")
	output := filepath.Join(root, "out")
	if err := os.MkdirAll(staging, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(output, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "a.txt"), []byte("new a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "b.txt"), []byte("new b"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(output, "b.txt"), []byte("existing b"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := commitStaging(staging, output, Options{}); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("commitStaging err=%v, want ErrUnsafePath", err)
	}
	if _, err := os.Stat(filepath.Join(output, "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("conflicting merge partially moved a.txt: %v", err)
	}
	if body, err := os.ReadFile(filepath.Join(output, "b.txt")); err != nil || string(body) != "existing b" {
		t.Fatalf("existing b.txt changed: body=%q err=%v", body, err)
	}
}

func TestSevenZipArgsUsesEmptyPasswordAndTerminator(t *testing.T) {
	args := sevenZipArgs("archive.7z", "out", "")
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "-p-") {
		t.Fatalf("args=%v, want -p- for an empty password", args)
	}
	if len(args) < 2 || args[len(args)-2] != "--" || args[len(args)-1] != "archive.7z" {
		t.Fatalf("args=%v, want -- immediately before the archive path", args)
	}
}
