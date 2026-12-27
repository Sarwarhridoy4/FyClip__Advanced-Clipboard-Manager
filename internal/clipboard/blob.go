// File: internal/clipboard/blob.go
package clipboard

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// BlobStore is content-addressed storage for large payloads (image
// bytes) under ~/.fyclip/blobs/ (Phase 3). An item's JSON record
// carries only the blob key (the SHA-256 hex of the plaintext), so
// the history file stays small and unchanged images are never
// rewritten on every debounced save — previously each image was
// base64-inlined into the JSON and the whole history was
// re-marshalled, re-gzipped and re-encrypted on every save.
//
// Blobs are encrypted with the same AES-256-GCM scheme as the
// history file (nonce-prefixed single-shot), so at-rest protection
// is unchanged.
type BlobStore struct {
	dir string
	key []byte
}

// validBlobKey reports whether key looks like a SHA-256 hex digest.
// This doubles as path-traversal protection: keys come from the
// history file, which is user-writable.
func validBlobKey(key string) bool {
	if len(key) != 64 {
		return false
	}
	for _, c := range key {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// NewBlobStore opens (creating if needed) the blob directory.
func NewBlobStore(dir string, key []byte) (*BlobStore, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create blob directory: %w", err)
	}
	return &BlobStore{dir: dir, key: key}, nil
}

// Dir returns the blob directory path.
func (b *BlobStore) Dir() string { return b.dir }

func (b *BlobStore) path(key string) string {
	return filepath.Join(b.dir, key)
}

// Put stores data under its content hash and returns the key.
// Storing identical content twice is a stat hit (no rewrite).
// Callers must serialize writers (Storage.Save holds s.mu).
func (b *BlobStore) Put(data []byte) (string, error) {
	sum := sha256.Sum256(data)
	key := hex.EncodeToString(sum[:])
	path := b.path(key)
	if _, err := os.Stat(path); err == nil {
		return key, nil
	}
	enc, err := encrypt(data, b.key)
	if err != nil {
		return "", fmt.Errorf("failed to encrypt blob: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, enc, 0600); err != nil {
		return "", fmt.Errorf("failed to write blob: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("failed to store blob: %w", err)
	}
	return key, nil
}

// Get loads and decrypts the blob for key. The plaintext is capped
// at MaxImageSize; encrypted size is plaintext + nonce + tag.
func (b *BlobStore) Get(key string) ([]byte, error) {
	if !validBlobKey(key) {
		return nil, fmt.Errorf("invalid blob key %q", key)
	}
	f, err := os.Open(b.path(key))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	enc, err := io.ReadAll(io.LimitReader(f, MaxImageSize+4096))
	if err != nil {
		return nil, fmt.Errorf("failed to read blob: %w", err)
	}
	if len(enc) > MaxImageSize+1024 {
		return nil, fmt.Errorf("blob exceeds maximum size")
	}
	data, err := decrypt(enc, b.key)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt blob: %w", err)
	}
	return data, nil
}

// Exists reports whether a blob file is present.
func (b *BlobStore) Exists(key string) bool {
	if !validBlobKey(key) {
		return false
	}
	_, err := os.Stat(b.path(key))
	return err == nil
}

// Deletekey removes a blob by key; a missing blob is not an error.
func (b *BlobStore) Delete(key string) error {
	if !validBlobKey(key) {
		return fmt.Errorf("invalid blob key %q", key)
	}
	if err := os.Remove(b.path(key)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// DeleteRaw removes any entry named name from the blob directory
// (garbage collection also clears orphaned temp files). name must
// be a plain filename, not a path.
func (b *BlobStore) DeleteRaw(name string) error {
	if name == "" || strings.ContainsRune(name, os.PathSeparator) {
		return fmt.Errorf("invalid blob name %q", name)
	}
	if err := os.Remove(filepath.Join(b.dir, name)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Keys lists the filenames currently in the blob directory.
func (b *BlobStore) Keys() []string {
	entries, err := os.ReadDir(b.dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.Type().IsRegular() {
			names = append(names, e.Name())
		}
	}
	return names
}

// ClearAll removes every blob (history wipe).
func (b *BlobStore) ClearAll() error {
	if err := os.RemoveAll(b.dir); err != nil {
		return err
	}
	return os.MkdirAll(b.dir, 0700)
}
