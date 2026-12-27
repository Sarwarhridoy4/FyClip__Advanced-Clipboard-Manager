// File: internal/clipboard/blob_stream_test.go
//
// Tests for Phase 3 storage: content-addressed image blobs,
// chunked-AEAD streaming save/load, legacy-format compatibility,
// blob garbage collection, auto-save interval wiring, and
// idempotent Shutdown.
package clipboard

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBlobStorePutGetRoundTrip(t *testing.T) {
	dir := t.TempDir()
	bs, err := NewBlobStore(dir, make([]byte, 32))
	if err != nil {
		t.Fatalf("NewBlobStore: %v", err)
	}
	data := []byte("fake png bytes \x89PNG")
	key, err := bs.Put(data)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if !validBlobKey(key) {
		t.Fatalf("key %q is not a sha256 hex key", key)
	}
	got, err := bs.Get(key)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("Get round-trip mismatch: %q != %q", got, data)
	}

	// Same content → same key, still one file (no rewrite).
	key2, err := bs.Put(data)
	if err != nil {
		t.Fatalf("Put again: %v", err)
	}
	if key2 != key {
		t.Fatalf("dedup: key changed %q -> %q", key, key2)
	}
	if keys := bs.Keys(); len(keys) != 1 {
		t.Fatalf("expected 1 blob file, got %d (%v)", len(keys), keys)
	}

	// On-disk blob is ciphertext, not the plaintext.
	raw, err := os.ReadFile(filepath.Join(dir, key))
	if err != nil {
		t.Fatalf("read blob file: %v", err)
	}
	if bytes.Contains(raw, data) {
		t.Fatal("blob stored in plaintext")
	}
}

func TestBlobStoreRejectsBadKeys(t *testing.T) {
	bs, err := NewBlobStore(t.TempDir(), make([]byte, 32))
	if err != nil {
		t.Fatalf("NewBlobStore: %v", err)
	}
	for _, bad := range []string{"../etc/passwd", "xyz", "", "ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789"} {
		if _, err := bs.Get(bad); err == nil {
			t.Errorf("Get(%q) succeeded, want error", bad)
		}
	}
	missing := "0000000000000000000000000000000000000000000000000000000000000000"
	if _, err := bs.Get(missing); err == nil {
		t.Error("Get(missing) succeeded, want error")
	}
	if bs.Exists(missing) {
		t.Error("Exists(missing) = true")
	}
}

func streamRoundTrip(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	ew, err := newEncryptWriter(&buf, make([]byte, 32))
	if err != nil {
		t.Fatalf("newEncryptWriter: %v", err)
	}
	if _, err := ew.Write(data); err != nil {
		t.Fatalf("encrypt Write: %v", err)
	}
	if err := ew.Close(); err != nil {
		t.Fatalf("encrypt Close: %v", err)
	}
	dr, err := newDecryptReader(&buf, make([]byte, 32))
	if err != nil {
		t.Fatalf("newDecryptReader: %v", err)
	}
	out, err := io.ReadAll(dr)
	if err != nil {
		t.Fatalf("decrypt read: %v", err)
	}
	return out
}

func TestStreamCryptoRoundTripSizes(t *testing.T) {
	sizes := []int{0, 1, streamChunkSize - 1, streamChunkSize, streamChunkSize + 1, 200_000}
	for _, size := range sizes {
		data := make([]byte, size)
		for i := range data {
			data[i] = byte(i * 31 % 251)
		}
		got := streamRoundTrip(t, data)
		if !bytes.Equal(got, data) {
			t.Errorf("size %d: round-trip mismatch (%d bytes back)", size, len(got))
		}
	}
}

func TestStreamCryptoTamperAndTruncation(t *testing.T) {
	data := bytes.Repeat([]byte("hello-stream-"), 5000)
	var buf bytes.Buffer
	ew, err := newEncryptWriter(&buf, make([]byte, 32))
	if err != nil {
		t.Fatalf("newEncryptWriter: %v", err)
	}
	if _, err := ew.Write(data); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := ew.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	enc := buf.Bytes()

	// Tamper with a ciphertext byte → authentication must fail.
	tampered := append([]byte{}, enc...)
	tampered[len(tampered)-10] ^= 0xFF
	dr, err := newDecryptReader(bytes.NewReader(tampered), make([]byte, 32))
	if err != nil {
		t.Fatalf("newDecryptReader(tampered): %v", err)
	}
	if _, err := io.ReadAll(dr); err == nil {
		t.Error("tampered stream decrypted without error")
	}

	// Truncated stream → error, not silent partial data.
	trunc := enc[:len(enc)/2]
	dr, err = newDecryptReader(bytes.NewReader(trunc), make([]byte, 32))
	if err != nil {
		t.Fatalf("newDecryptReader(truncated): %v", err)
	}
	if _, err := io.ReadAll(dr); err == nil {
		t.Error("truncated stream decrypted without error")
	}

	// Wrong key → error.
	dr, err = newDecryptReader(bytes.NewReader(enc), append(make([]byte, 31), 9))
	if err != nil {
		t.Fatalf("newDecryptReader(wrong key): %v", err)
	}
	if _, err := io.ReadAll(dr); err == nil {
		t.Error("wrong-key stream decrypted without error")
	}
}

func testImageItem(id string, raw []byte) Item {
	return Item{
		ID:        id,
		Type:      TypeImage,
		Content:   "Image",
		ImageData: base64.StdEncoding.EncodeToString(raw),
		ImageType: "png",
		Timestamp: time.Now(),
	}
}

func TestStorageBlobMigrationRoundTrip(t *testing.T) {
	s, err := NewStorage(t.TempDir())
	if err != nil {
		t.Fatalf("NewStorage: %v", err)
	}
	raw := []byte("\x89PNG\r\n\x1a\n fake pixel data 0123456789")
	items := []Item{
		testImageItem("img1", raw),
		{ID: "txt1", Type: TypeText, Content: "hello", Timestamp: time.Now()},
	}

	migrations, err := s.Save(items)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, ok := migrations["img1"]; !ok {
		t.Fatalf("expected img1 migration, got %v", migrations)
	}
	if _, ok := migrations["txt1"]; ok {
		t.Fatal("text item should not migrate")
	}

	loaded, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(loaded) != 2 {
		t.Fatalf("loaded %d items, want 2", len(loaded))
	}
	img := loaded[0]
	if img.ImageData != "" {
		t.Errorf("loaded image still inline (%d chars)", len(img.ImageData))
	}
	if img.ImageBlobKey == "" {
		t.Fatal("loaded image has no blob key")
	}
	if img.ImageSize != int64(len(raw)) {
		t.Errorf("ImageSize = %d, want %d", img.ImageSize, len(raw))
	}
	got, err := s.ImageBytes(&img)
	if err != nil {
		t.Fatalf("ImageBytes: %v", err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatalf("image bytes mismatch: %q != %q", got, raw)
	}
	if keys := s.blobs.Keys(); len(keys) != 1 {
		t.Fatalf("expected 1 blob on disk, got %v", keys)
	}

	// Second save of blob-backed items: nothing to migrate, still loads.
	migrations, err = s.Save(loaded)
	if err != nil {
		t.Fatalf("second Save: %v", err)
	}
	if len(migrations) != 0 {
		t.Fatalf("second save migrated %v, want none", migrations)
	}
}

func TestStorageLegacyFormatStillLoadsAndMigrates(t *testing.T) {
	s, err := NewStorage(t.TempDir())
	if err != nil {
		t.Fatalf("NewStorage: %v", err)
	}
	raw := []byte("legacy image bytes")
	items := []Item{testImageItem("img1", raw)}

	// Write a legacy single-shot file exactly as old versions did.
	jsonData, err := json.Marshal(items)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	enc, err := encrypt(compress(jsonData), s.key)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if err := os.WriteFile(s.filePath, enc, 0600); err != nil {
		t.Fatalf("write legacy file: %v", err)
	}

	loaded, err := s.Load()
	if err != nil {
		t.Fatalf("Load(legacy): %v", err)
	}
	if len(loaded) != 1 || loaded[0].ImageData != items[0].ImageData {
		t.Fatalf("legacy load mismatch: %+v", loaded)
	}

	// Saving migrates it forward.
	if _, err := s.Save(loaded); err != nil {
		t.Fatalf("Save after legacy load: %v", err)
	}
	loaded2, err := s.Load()
	if err != nil {
		t.Fatalf("Load after migration: %v", err)
	}
	if loaded2[0].ImageBlobKey == "" || loaded2[0].ImageData != "" {
		t.Fatalf("not migrated after save: %+v", loaded2[0])
	}
	got, err := s.ImageBytes(&loaded2[0])
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("migrated bytes mismatch: err=%v got=%q", err, got)
	}
}

func TestStoragePrunesUnreferencedBlobs(t *testing.T) {
	s, err := NewStorage(t.TempDir())
	if err != nil {
		t.Fatalf("NewStorage: %v", err)
	}
	raw := []byte("prune me")
	if _, err := s.Save([]Item{testImageItem("img1", raw)}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if keys := s.blobs.Keys(); len(keys) != 1 {
		t.Fatalf("expected 1 blob, got %v", keys)
	}
	// Saving an empty history (image deleted) must collect the blob.
	if _, err := s.Save([]Item{}); err != nil {
		t.Fatalf("Save empty: %v", err)
	}
	if keys := s.blobs.Keys(); len(keys) != 0 {
		t.Fatalf("blob not pruned: %v", keys)
	}
	// Clear() also wipes the blob store directory contents.
	if _, err := s.Save([]Item{testImageItem("img2", raw)}); err != nil {
		t.Fatalf("Save img2: %v", err)
	}
	if err := s.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if keys := s.blobs.Keys(); len(keys) != 0 {
		t.Fatalf("blobs remain after Clear: %v", keys)
	}
}

func TestManagerAutoSaveIntervalWiring(t *testing.T) {
	m := newBugfixTestManager(t)
	if got := m.saveDebounce(); got != SaveDebounce {
		t.Fatalf("default debounce = %v, want %v", got, SaveDebounce)
	}
	m.SetAutoSaveInterval(2 * time.Second)
	if got := m.saveDebounce(); got != 2*time.Second {
		t.Fatalf("debounce after set = %v, want 2s", got)
	}
	// Clamps: absurdly small values cannot busy-loop the saver.
	m.SetAutoSaveInterval(0)
	if got := m.saveDebounce(); got != 100*time.Millisecond {
		t.Fatalf("debounce clamp = %v, want 100ms", got)
	}
}

func TestManagerShutdownIdempotent(t *testing.T) {
	m := newBugfixTestManager(t)
	// Tray Quit + app Run defer both call Shutdown; the second call
	// must be a no-op (previously: panic on double channel close).
	m.Shutdown()
	m.Shutdown()
}
