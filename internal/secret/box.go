package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var ErrUnavailable = errors.New("encryption key unavailable")

var (
	errKeyMissing    = errors.New("master.key does not exist")
	errKeyIncomplete = errors.New("master.key is incomplete")
	errKeyInvalid    = errors.New("master.key is invalid; move it aside and restart to generate a new key")
)

const (
	// master.key holds base64 of a 32-byte key, i.e. exactly 44 characters.
	// Writers emit those 44 characters plus a trailing newline (45 bytes on
	// disk); readers accept either form. Only content that is shorter than the
	// 44 characters once trimmed is treated as a partially written file.
	masterKeyEncodedLen = 44
	// masterKeyWaitInterval/masterKeyWaitTimeout bound how long a loser of the
	// O_EXCL creation race waits for the winner to finish writing.
	masterKeyWaitInterval = 10 * time.Millisecond
	masterKeyWaitTimeout  = 2 * time.Second
)

// Box encrypts settings with AES-256-GCM. Plaintext never leaves this package
// through logging; callers receive ciphertext suitable for a BLOB column.
type Box struct {
	aead cipher.AEAD
}

func NewFromEnvironment(dataDir string) (*Box, error) {
	if raw := strings.TrimSpace(os.Getenv("MGB_MASTER_KEY")); raw != "" {
		key, err := parseKey(raw)
		if err != nil {
			return nil, err
		}
		return newBox(key)
	}
	key, err := loadOrCreateKey(filepath.Join(dataDir, "master.key"))
	if err != nil {
		return nil, err
	}
	return newBox(key)
}

func parseKey(raw string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("MGB_MASTER_KEY is empty")
	}
	if strings.HasPrefix(raw, "base64:") {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(raw, "base64:"))
		if err != nil {
			return nil, errors.New("MGB_MASTER_KEY has invalid base64")
		}
		if len(decoded) != 32 {
			return nil, errors.New("MGB_MASTER_KEY base64 value must decode to 32 bytes")
		}
		return decoded, nil
	}
	if len(raw) == 64 {
		if decoded, err := hex.DecodeString(raw); err == nil {
			return decoded, nil
		}
	}
	sum := sha256.Sum256([]byte(raw))
	return sum[:], nil
}

// loadOrCreateKey returns the key stored at path, creating it when absent.
//
// Concurrent first starts are expected (for example two `mgbd migrate`
// processes on the same fresh data directory). Only one process wins the
// O_EXCL creation; the losers must wait for the winner to finish writing
// instead of reading a zero-length file and declaring the key corrupt. A file
// that is present but genuinely corrupt still fails fast, so a damaged key is
// never silently replaced by a new one.
func loadOrCreateKey(path string) ([]byte, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create key directory: %w", err)
	}
	key, err := readKeyFile(path)
	switch {
	case err == nil:
		return key, nil
	case errors.Is(err, errKeyMissing):
		created, createErr := createKeyFile(path)
		if createErr == nil {
			return created, nil
		}
		if !os.IsExist(createErr) {
			return nil, createErr
		}
		// Lost the creation race: the winner owns the file and is writing it.
		return awaitKeyFile(path, "another process created master.key")
	case errors.Is(err, errKeyIncomplete):
		return awaitKeyFile(path, "master.key is still being written")
	default:
		return nil, err
	}
}

// readKeyFile classifies the file at path as usable, missing, or still being
// written. A non-empty file that is long enough but does not decode to a
// 32-byte key is reported as corrupt immediately (errKeyInvalid).
func readKeyFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errKeyMissing
		}
		return nil, fmt.Errorf("read master.key: %w", err)
	}
	trimmed := strings.TrimSpace(string(data))
	if len(trimmed) < masterKeyEncodedLen {
		// Empty (just created), or a prefix of the "<base64>\n" that the
		// writer emits: keep waiting. 44 characters without the trailing
		// newline is already a complete key and must not land here.
		return nil, errKeyIncomplete
	}
	decoded, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil || len(decoded) != 32 {
		return nil, errKeyInvalid
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, fmt.Errorf("secure master.key permissions: %w", err)
	}
	return decoded, nil
}

// awaitKeyFile polls path until another process finishes writing a valid key.
// Corrupt content fails immediately; only an incomplete file is retried, and
// the wait is bounded so a stuck writer cannot block startup forever.
func awaitKeyFile(path, reason string) ([]byte, error) {
	deadline := time.Now().Add(masterKeyWaitTimeout)
	for {
		key, err := readKeyFile(path)
		switch {
		case err == nil:
			return key, nil
		case errors.Is(err, errKeyIncomplete):
			// keep waiting
		case errors.Is(err, errKeyMissing):
			// The winner removed a failed write; that is a real error.
			return nil, fmt.Errorf("master.key disappeared while waiting: %w", err)
		default:
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf(
				"master.key exists but was not completed within %s (%s); if the file is corrupt, move it aside and restart",
				masterKeyWaitTimeout, reason)
		}
		time.Sleep(masterKeyWaitInterval)
	}
}

// createKeyFile atomically claims path with O_EXCL and writes a new key. A
// failed write or sync removes the partial file so the directory is not left
// permanently poisoned.
func createKeyFile(path string) ([]byte, error) {
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("generate master.key: %w", err)
	}
	encoded := base64.StdEncoding.EncodeToString(key)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return nil, err
		}
		return nil, fmt.Errorf("create master.key: %w", err)
	}
	if _, err := file.WriteString(encoded + "\n"); err != nil {
		file.Close()
		removePartialKeyFile(path)
		return nil, fmt.Errorf("write master.key: %w", err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		removePartialKeyFile(path)
		return nil, fmt.Errorf("sync master.key: %w", err)
	}
	if err := file.Close(); err != nil {
		removePartialKeyFile(path)
		return nil, fmt.Errorf("close master.key: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		removePartialKeyFile(path)
		return nil, fmt.Errorf("chmod master.key: %w", err)
	}
	return key, nil
}

func removePartialKeyFile(path string) {
	// Best effort: the file is ours (we won O_EXCL), so nothing else wrote it.
	_ = os.Remove(path)
}

func newBox(key []byte) (*Box, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("initialize cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("initialize GCM: %w", err)
	}
	return &Box{aead: aead}, nil
}

func (b *Box) Encrypt(key string, plaintext []byte) ([]byte, error) {
	if b == nil || b.aead == nil {
		return nil, ErrUnavailable
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}
	return b.aead.Seal(nonce, nonce, plaintext, []byte(key)), nil
}

func (b *Box) Decrypt(key string, ciphertext []byte) ([]byte, error) {
	if b == nil || b.aead == nil {
		return nil, ErrUnavailable
	}
	if len(ciphertext) < b.aead.NonceSize() {
		return nil, errors.New("encrypted value is truncated")
	}
	nonce, body := ciphertext[:b.aead.NonceSize()], ciphertext[b.aead.NonceSize():]
	plaintext, err := b.aead.Open(nil, nonce, body, []byte(key))
	if err != nil {
		return nil, errors.New("encrypted value authentication failed")
	}
	return plaintext, nil
}
