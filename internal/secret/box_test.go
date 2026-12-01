package secret

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMasterKeyGenerated0600AndReusable(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "")
	dir := t.TempDir()
	box, err := NewFromEnvironment(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "master.key")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %04o", info.Mode().Perm())
	}
	encrypted, err := box.Encrypt("key", []byte("plaintext"))
	if err != nil {
		t.Fatal(err)
	}
	decrypted, err := box.Decrypt("key", encrypted)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decrypted, []byte("plaintext")) {
		t.Fatalf("decrypted = %q", decrypted)
	}
	reopened, err := NewFromEnvironment(dir)
	if err != nil {
		t.Fatal(err)
	}
	decrypted, err = reopened.Decrypt("key", encrypted)
	if err != nil || string(decrypted) != "plaintext" {
		t.Fatalf("reopened decrypt = %q err=%v", decrypted, err)
	}
}

func TestCiphertextTamperFails(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "deterministic-test-key")
	box, err := NewFromEnvironment(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := box.Encrypt("settings", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	encrypted[len(encrypted)-1] ^= 0xff
	if _, err := box.Decrypt("settings", encrypted); err == nil {
		t.Fatal("tampered ciphertext decrypted")
	}
}

func TestMasterKeyBase64Validation(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "base64:not-valid")
	if _, err := NewFromEnvironment(t.TempDir()); err == nil {
		t.Fatal("invalid base64 key accepted")
	}
}

// TestLoadOrCreateKeyConcurrent reproduces the first-start race: many
// processes/goroutines find no master.key and exactly one wins O_EXCL. Every
// caller must end up with the same 32-byte key instead of reading the winner's
// zero-length file and reporting it as corrupt.
func TestLoadOrCreateKeyConcurrent(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "")
	path := filepath.Join(t.TempDir(), "master.key")

	const workers = 32
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		keys    [][]byte
		failure error
	)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			key, err := loadOrCreateKey(path)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if failure == nil {
					failure = err
				}
				return
			}
			keys = append(keys, key)
		}()
	}
	close(start)
	wg.Wait()

	if failure != nil {
		t.Fatalf("loadOrCreateKey failed: %v", failure)
	}
	if len(keys) != workers {
		t.Fatalf("successful calls = %d, want %d", len(keys), workers)
	}
	for i, key := range keys {
		if len(key) != 32 {
			t.Fatalf("key %d length = %d, want 32", i, len(key))
		}
		if !bytes.Equal(key, keys[0]) {
			t.Fatalf("key %d differs from the first key", i)
		}
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %04o, want 0600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("master.key is not valid base64: %v", err)
	}
	if !bytes.Equal(decoded, keys[0]) {
		t.Fatal("file content does not match the key returned to callers")
	}
}

// TestLoadOrCreateKeyWaitForSlowWriter covers the loser path directly: the
// file already exists (O_EXCL will fail) and is empty, then becomes valid.
func TestLoadOrCreateKeyWaitForSlowWriter(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "")
	path := filepath.Join(t.TempDir(), "master.key")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want := bytes.Repeat([]byte{0x5a}, 32)
	go func() {
		time.Sleep(60 * time.Millisecond)
		_ = os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(want)+"\n"), 0o600)
	}()
	got, err := loadOrCreateKey(path)
	if err != nil {
		t.Fatalf("loadOrCreateKey: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("did not pick up the key written by the other process")
	}
}

// TestLoadOrCreateKeyCorruptFailsFast guards the opposite direction: a
// complete-looking but corrupt key must not be polled for 2s or replaced.
func TestLoadOrCreateKeyCorruptFailsFast(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "")
	path := filepath.Join(t.TempDir(), "master.key")
	corrupt := strings.Repeat("!", masterKeyEncodedLen) + "\n"
	if err := os.WriteFile(path, []byte(corrupt), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := loadOrCreateKey(path)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("corrupt master.key accepted")
	}
	if !strings.Contains(err.Error(), "master.key is invalid") {
		t.Fatalf("error = %v, want the invalid-key message", err)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("corrupt key waited %s; must fail fast", elapsed)
	}
}

// TestLoadOrCreateKey44ByteNoNewline pins the boundary that regressed in the
// first remediation round: 32 random bytes base64-encode to exactly 44
// characters, so a key file without the writer's trailing newline is a
// complete key and must never be treated as a torn write (which would leave
// encryption silently disabled). The same test asserts that encryption really
// works with that file, so a silent downgrade cannot pass unnoticed.
func TestLoadOrCreateKey44ByteNoNewline(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "")
	dir := t.TempDir()
	path := filepath.Join(dir, "master.key")
	want := bytes.Repeat([]byte{0x2b}, 32)
	encoded := base64.StdEncoding.EncodeToString(want)
	if len(encoded) != masterKeyEncodedLen {
		t.Fatalf("encoded length = %d, want %d", len(encoded), masterKeyEncodedLen)
	}
	if err := os.WriteFile(path, []byte(encoded), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != masterKeyEncodedLen {
		t.Fatalf("file size = %d, want %d (no trailing newline)", info.Size(), masterKeyEncodedLen)
	}

	start := time.Now()
	got, err := loadOrCreateKey(path)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("loadOrCreateKey on a 44-byte key: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("44-byte key not read back verbatim")
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("44-byte key took %s; must not enter the 2s poll", elapsed)
	}

	// Encryption availability: the same file must yield a working Box.
	box, err := NewFromEnvironment(dir)
	if err != nil {
		t.Fatalf("NewFromEnvironment: %v", err)
	}
	ciphertext, err := box.Encrypt("settings", []byte("plaintext"))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	plaintext, err := box.Decrypt("settings", ciphertext)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(plaintext, []byte("plaintext")) {
		t.Fatalf("round trip = %q", plaintext)
	}
}

// TestLoadOrCreateKeyCorruptFailsFast44Byte is the 44-byte counterpart of
// TestLoadOrCreateKeyCorruptFailsFast: content that reaches the length of a
// complete key without a trailing newline but does not decode to 32 bytes
// must be reported as corrupt immediately, not polled for 2s.
func TestLoadOrCreateKeyCorruptFailsFast44Byte(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "")
	path := filepath.Join(t.TempDir(), "master.key")
	corrupt := strings.Repeat("!", masterKeyEncodedLen) // 44 chars, no newline
	if err := os.WriteFile(path, []byte(corrupt), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := loadOrCreateKey(path)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("corrupt 44-byte master.key accepted")
	}
	if !strings.Contains(err.Error(), "master.key is invalid") {
		t.Fatalf("error = %v, want the invalid-key message", err)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("corrupt 44-byte key waited %s; must fail fast", elapsed)
	}
}
