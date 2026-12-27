// File: internal/clipboard/storage.go
package clipboard

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
	"sync"

	"golang.org/x/crypto/pbkdf2"
)

const historyFileName = "clipboard_history.json"
const encryptionKeyFileName = "encryption.key" // New constant
const maxStoredHistoryBytes = 256 << 20
const maxHistoryItems = 100000

// PBKDF2 parameters for secure key derivation
const (
	pbkdf2Iterations = 100000 // High iteration count for security
	pbkdf2KeyLen     = 32     // AES-256 key length
	saltLen          = 16     // Salt length in bytes
)

// gzipWriterPool reuses gzip writers to avoid reallocating internal
// compression buffers on every compress/decompress cycle.
var (
	gzipWriterPool = sync.Pool{
		New: func() interface{} {
			// BestSpeed (P8): history is mostly base64 images, which
			// barely compress; trading a few % size for much less CPU
			// per debounced save. Load accepts any gzip level.
			w, err := gzip.NewWriterLevel(new(bytes.Buffer), gzip.BestSpeed)
			if err != nil {
				panic(err)
			}
			return w
		},
	}
	gzipReaderPool = sync.Pool{
		New: func() interface{} {
			return &gzip.Reader{}
		},
	}
)

// Storage handles persistence of clipboard history
type Storage struct {
	mu       sync.RWMutex
	filePath string
	key      []byte // New field for encryption key
	blobs    *BlobStore
}

// NewStorage creates a new storage instance
func NewStorage(basePath string) (*Storage, error) {
	if basePath == "" {
		homeDir, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("failed to get home directory: %w", err)
		}
		basePath = homeDir
	}

	// Create directory if it doesn't exist
	configDir := filepath.Join(basePath, ".fyclip")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create config directory: %w", err)
	}

	s := &Storage{
		filePath: filepath.Join(configDir, historyFileName),
	}

	// --- Encryption Key Handling ---
	keyPath := filepath.Join(configDir, encryptionKeyFileName)
	key, err := loadOrCreateKey(keyPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load or create encryption key: %w", err)
	}
	s.key = key
	// --- End Encryption Key Handling ---

	blobs, err := NewBlobStore(filepath.Join(configDir, "blobs"), key)
	if err != nil {
		return nil, fmt.Errorf("failed to open blob store: %w", err)
	}
	s.blobs = blobs

	return s, nil
}

// deriveKeyFromPassword derives a secure encryption key using PBKDF2
func deriveKeyFromPassword(password []byte, salt []byte) []byte {
	return pbkdf2.Key(password, salt, pbkdf2Iterations, pbkdf2KeyLen, sha256.New)
}

// loadOrCreateKey loads the encryption key from path or creates a new one
// Uses secure key derivation with PBKDF2 for new installations
// Maintains backward compatibility with existing hex-encoded keys
func loadOrCreateKey(keyPath string) ([]byte, error) {
	saltPath := keyPath + ".salt"

	if _, err := os.Stat(keyPath); os.IsNotExist(err) {
		// Key file does not exist, create a new one with secure derivation
		// Use system entropy as a pseudo-password for automatic key generation
		systemEntropy := make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, systemEntropy); err != nil {
			return nil, fmt.Errorf("failed to generate system entropy: %w", err)
		}

		// Generate a random salt
		salt := make([]byte, saltLen)
		if _, err := io.ReadFull(rand.Reader, salt); err != nil {
			return nil, fmt.Errorf("failed to generate salt: %w", err)
		}

		// Derive key using PBKDF2
		key := deriveKeyFromPassword(systemEntropy, salt)
		// Save salt first (needed for key derivation)
		if err := os.WriteFile(saltPath, salt, 0600); err != nil {
			return nil, fmt.Errorf("failed to save salt: %w", err)
		}

		// Save system entropy (pseudo-password) for key derivation
		if err := os.WriteFile(keyPath, systemEntropy, 0600); err != nil {
			return nil, fmt.Errorf("failed to save encryption key: %w", err)
		}

		return key, nil
	} else if err != nil {
		return nil, fmt.Errorf("failed to stat encryption key file: %w", err)
	}

	// Key file exists, check if it's the new format (with salt) or old format
	if _, err := os.Stat(saltPath); err == nil {
		// New format with salt - load and derive
		salt, err := os.ReadFile(saltPath)
		if err != nil {
			return nil, fmt.Errorf("failed to read salt file: %w", err)
		}

		systemEntropy, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("failed to read key file: %w", err)
		}

		// Derive the key using PBKDF2
		key := deriveKeyFromPassword(systemEntropy, salt)
		return key, nil
	} else {
		// Old format - load directly (backward compatibility)
		encodedKey, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("failed to read encryption key file: %w", err)
		}
		key, err := hex.DecodeString(string(encodedKey))
		if err != nil {
			return nil, fmt.Errorf("failed to decode encryption key: %w", err)
		}
		if len(key) != 32 {
			return nil, fmt.Errorf("invalid encryption key length: %d bytes, expected 32", len(key))
		}

		return key, nil
	}
}

// Load reads clipboard history from disk. Files written by the
// streaming saver (Phase 3 chunked-AEAD header) are decoded as a
// stream; older single-shot files take the legacy whole-buffer path.
func (s *Storage) Load() ([]Item, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	f, err := os.Open(s.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return []Item{}, nil
		}
		return nil, fmt.Errorf("failed to read history file: %w", err)
	}
	defer f.Close()

	br := bufio.NewReader(f)
	if head, perr := br.Peek(streamHeaderSize); perr == nil && bytes.Equal(head, streamHeader) {
		return s.loadStreaming(br)
	}

	encryptedData, err := io.ReadAll(io.LimitReader(br, maxStoredHistoryBytes+1))
	if err != nil {
		return nil, fmt.Errorf("failed to read history file: %w", err)
	}
	if len(encryptedData) > maxStoredHistoryBytes {
		return nil, fmt.Errorf("history file exceeds size limit")
	}

	// Decrypt data
	decryptedData, err := decrypt(encryptedData, s.key)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt history: %w", err)
	}

	// Decompress data if compressed
	decompressedData, err := decompress(decryptedData)
	if err != nil {
		// If decompression fails, try using the data as-is (for backward compatibility)
		decompressedData = decryptedData
	}
	if len(decompressedData) > maxStoredHistoryBytes {
		return nil, fmt.Errorf("decompressed history exceeds size limit")
	}

	if len(decompressedData) == 0 {
		return nil, fmt.Errorf("empty decrypted data")
	}

	trimmed := bytes.TrimLeft(decompressedData, " \t\n\r")
	if len(trimmed) > 0 && trimmed[0] != '{' && trimmed[0] != '[' {
		return nil, fmt.Errorf("decrypted data does not appear to be JSON")
	}

	var items []Item
	if err := json.Unmarshal(decompressedData, &items); err != nil {
		return nil, fmt.Errorf("failed to parse history file: %w", err)
	}

	if err := validateItems(items); err != nil {
		return nil, fmt.Errorf("invalid history data: %w", err)
	}

	// Thumbnails for legacy items are backfilled by the manager in
	// the background after load (P6/P12) — Load stays off the image
	// decode path so first paint doesn't wait on it.
	return items, nil
}

// loadStreaming decodes a chunked-AEAD + gzip history stream
// without materialising the whole file in memory.
func (s *Storage) loadStreaming(br *bufio.Reader) ([]Item, error) {
	dr, err := newDecryptReader(br, s.key)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt history: %w", err)
	}
	gz, err := gzip.NewReader(dr)
	if err != nil {
		return nil, fmt.Errorf("failed to decompress history: %w", err)
	}
	defer gz.Close()

	lr := &limitedCounterReader{r: gz, remaining: maxStoredHistoryBytes}
	var items []Item
	if err := json.NewDecoder(lr).Decode(&items); err != nil {
		return nil, fmt.Errorf("failed to parse history file: %w", err)
	}
	if lr.exceeded {
		return nil, fmt.Errorf("decompressed history exceeds size limit")
	}
	if err := validateItems(items); err != nil {
		return nil, fmt.Errorf("invalid history data: %w", err)
	}
	return items, nil
}

func validateItems(items []Item) error {
	if len(items) > maxHistoryItems {
		return fmt.Errorf("history contains too many items")
	}
	for i, item := range items {
		if item.ID == "" {
			return fmt.Errorf("item %d has empty ID", i)
		}
		if item.Type < TypeText || item.Type > TypeFile {
			return fmt.Errorf("item %d has invalid type: %d", i, item.Type)
		}
		if err := ValidateItem(&item); err != nil {
			return fmt.Errorf("item %d: %w", i, err)
		}
	}
	return nil
}

// validateItemsLight checks only the structural invariants the saver
// relies on (P8). Full per-item validation (UTF-8 scan of every byte
// of every item) already ran at capture time in AddItem and at Load
// for data coming from disk; re-running it on every debounced save
// made each save O(total history bytes).
func validateItemsLight(items []Item) error {
	if len(items) > maxHistoryItems {
		return fmt.Errorf("history contains too many items")
	}
	seen := make(map[string]struct{}, len(items))
	for i, item := range items {
		if item.ID == "" {
			return fmt.Errorf("item %d has empty ID", i)
		}
		if _, dup := seen[item.ID]; dup {
			return fmt.Errorf("item %d has duplicate ID %q", i, item.ID)
		}
		seen[item.ID] = struct{}{}
		if item.Type < TypeText || item.Type > TypeFile {
			return fmt.Errorf("item %d has invalid type: %d", i, item.Type)
		}
	}
	return nil
}

// BlobMigration records one item's move to blob storage during Save.
type BlobMigration struct {
	Key  string
	Size int64
}

// Save writes clipboard history to disk as a stream
// (JSON → gzip → chunked-AEAD → temp file → atomic rename), so peak
// memory is one encryption chunk rather than several copies of the
// whole history. Inline image data is migrated to the blob store
// first; the returned map (item ID → migration) lets the caller
// free the in-memory base64 copies on its live items.
func (s *Storage) Save(items []Item) (map[string]BlobMigration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := validateItemsLight(items); err != nil {
		return nil, fmt.Errorf("refusing to save invalid history: %w", err)
	}

	migrations, err := s.migrateImagesToBlobs(items)
	if err != nil {
		return nil, err
	}

	tempFile := s.filePath + ".tmp"
	f, err := os.OpenFile(tempFile, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return nil, fmt.Errorf("failed to create temp file: %w", err)
	}
	fail := func(err error) (map[string]BlobMigration, error) {
		f.Close()
		os.Remove(tempFile)
		return nil, err
	}

	enc, err := newEncryptWriter(f, s.key)
	if err != nil {
		return fail(fmt.Errorf("failed to initialize encryption: %w", err))
	}
	gz := gzipWriterPool.Get().(*gzip.Writer)
	gz.Reset(enc)
	jerr := json.NewEncoder(gz).Encode(items)
	gerr := gz.Close()
	gzipWriterPool.Put(gz)
	if jerr != nil {
		enc.Close()
		return fail(fmt.Errorf("failed to marshal history: %w", jerr))
	}
	if gerr != nil {
		enc.Close()
		return fail(fmt.Errorf("failed to compress history: %w", gerr))
	}
	if err := enc.Close(); err != nil {
		return fail(fmt.Errorf("failed to encrypt history: %w", err))
	}
	_ = f.Sync()
	if err := f.Close(); err != nil {
		os.Remove(tempFile)
		return nil, fmt.Errorf("failed to close temp file: %w", err)
	}

	// Atomic rename
	if err := os.Rename(tempFile, s.filePath); err != nil {
		os.Remove(tempFile) // Cleanup
		return nil, fmt.Errorf("failed to rename temp file: %w", err)
	}

	s.pruneBlobsLocked(items)
	return migrations, nil
}

// migrateImagesToBlobs moves inline base64 image payloads into the
// blob store, rewriting the (caller-owned snapshot) items to carry
// the blob key instead. Undecodable base64 is left inline rather
// than blocking every future save. Caller must hold s.mu.
func (s *Storage) migrateImagesToBlobs(items []Item) (map[string]BlobMigration, error) {
	var migrations map[string]BlobMigration
	for i := range items {
		it := &items[i]
		if it.Type != TypeImage || it.ImageData == "" {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(it.ImageData)
		if err != nil {
			continue
		}
		key, err := s.blobs.Put(raw)
		if err != nil {
			return nil, fmt.Errorf("failed to store image blob for item %s: %w", it.ID, err)
		}
		it.ImageBlobKey = key
		it.ImageSize = int64(len(raw))
		it.ImageData = ""
		if migrations == nil {
			migrations = make(map[string]BlobMigration)
		}
		migrations[it.ID] = BlobMigration{Key: key, Size: int64(len(raw))}
	}
	return migrations, nil
}

// pruneBlobsLocked deletes blobs no longer referenced by items
// (plus orphaned temp files). Caller must hold s.mu.
func (s *Storage) pruneBlobsLocked(items []Item) {
	if s.blobs == nil {
		return
	}
	keep := make(map[string]struct{})
	for _, it := range items {
		if it.ImageBlobKey != "" {
			keep[it.ImageBlobKey] = struct{}{}
		}
	}
	for _, name := range s.blobs.Keys() {
		if _, ok := keep[name]; !ok {
			_ = s.blobs.DeleteRaw(name)
		}
	}
}

// ImageBytes returns the raw image bytes for an item: decoded from
// inline base64 when present, otherwise loaded from the blob store.
func (s *Storage) ImageBytes(item *Item) ([]byte, error) {
	if item == nil {
		return nil, fmt.Errorf("nil item")
	}
	if item.ImageData != "" {
		return base64.StdEncoding.DecodeString(item.ImageData)
	}
	if item.ImageBlobKey != "" {
		if s.blobs == nil {
			return nil, fmt.Errorf("blob store unavailable")
		}
		return s.blobs.Get(item.ImageBlobKey)
	}
	return nil, fmt.Errorf("item has no image data")
}

// ResolveImageData expands a blob-backed item back to inline
// base64 (for self-contained backup exports). A missing blob is an
// error: silently exporting an image-less item would lose the
// image on restore.
func (s *Storage) ResolveImageData(item *Item) error {
	if item == nil || item.ImageBlobKey == "" || item.ImageData != "" {
		return nil
	}
	raw, err := s.blobs.Get(item.ImageBlobKey)
	if err != nil {
		return fmt.Errorf("failed to load blob for item %s: %w", item.ID, err)
	}
	item.ImageData = base64.StdEncoding.EncodeToString(raw)
	item.ImageSize = int64(len(raw))
	item.ImageBlobKey = ""
	return nil
}

// Quarantine renames the history file aside (suffix .corrupt-<unix>)
// so a fresh history can start without destroying the evidence.
// Returns the quarantine path. A missing file is not an error.
func (s *Storage) Quarantine() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(s.filePath); os.IsNotExist(err) {
		return s.filePath, nil
	}
	quarantined := fmt.Sprintf("%s.corrupt-%d", s.filePath, time.Now().Unix())
	if err := os.Rename(s.filePath, quarantined); err != nil {
		return "", fmt.Errorf("failed to quarantine history file: %w", err)
	}
	return quarantined, nil
}

// GetPath returns the storage file path
func (s *Storage) GetPath() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.filePath
}

// GetDir returns the directory path for storage
func (s *Storage) GetDir() string {
	return filepath.Dir(s.filePath)
}

// Clear removes all stored history (history file and blobs)
func (s *Storage) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.Remove(s.filePath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove history file: %w", err)
	}
	if s.blobs != nil {
		if err := s.blobs.ClearAll(); err != nil {
			return fmt.Errorf("failed to clear blob store: %w", err)
		}
	}

	return nil
}

// encrypt encrypts data using AES-256 GCM.
// The nonce is prepended to the ciphertext.
func encrypt(plaintext []byte, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}

	ciphertext := gcm.Seal(nonce, nonce, plaintext, nil)
	return ciphertext, nil
}

// decrypt decrypts data using AES-256 GCM.
// The nonce is read from the beginning of the ciphertext.
func decrypt(ciphertext []byte, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	nonceSize := gcm.NonceSize()
	if len(ciphertext) < nonceSize {
		return nil, fmt.Errorf("ciphertext too short")
	}

	nonce, encryptedMessage := ciphertext[:nonceSize], ciphertext[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, encryptedMessage, nil)
	if err != nil {
		return nil, err
	}
	return plaintext, nil
}

// compress compresses data using gzip
// Returns the original data if compression fails (for safety)
func compress(data []byte) []byte {
	buf := new(bytes.Buffer)
	writer := gzipWriterPool.Get().(*gzip.Writer)
	writer.Reset(buf)

	if _, err := writer.Write(data); err != nil {
		gzipWriterPool.Put(writer)
		return data
	}

	if err := writer.Close(); err != nil {
		gzipWriterPool.Put(writer)
		return data
	}

	result := make([]byte, buf.Len())
	copy(result, buf.Bytes())
	gzipWriterPool.Put(writer)
	return result
}

// decompress decompresses gzip data
// Returns original data if decompression fails (for backward compatibility)
func decompress(data []byte) ([]byte, error) {
	// Check if data is gzip compressed (magic number)
	if len(data) < 2 || data[0] != 0x1f || data[1] != 0x8b {
		return data, fmt.Errorf("not gzip compressed")
	}

	reader := gzipReaderPool.Get().(*gzip.Reader)
	if err := reader.Reset(bytes.NewReader(data)); err != nil {
		gzipReaderPool.Put(reader)
		return data, err
	}
	defer gzipReaderPool.Put(reader)

	return io.ReadAll(io.LimitReader(reader, maxStoredHistoryBytes+1))
}
