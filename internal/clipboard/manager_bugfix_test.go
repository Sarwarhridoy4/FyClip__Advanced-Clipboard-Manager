// File: internal/clipboard/manager_bugfix_test.go
//
// Regression tests for the bugs catalogued in IMPROVEMENT.md §2
// (B3 dirty-flag persistence, B4 bulk-delete correctness, B5
// read-purity of GetItem/GetSelected).
package clipboard

import (
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func newBugfixTestManager(t *testing.T) *Manager {
	t.Helper()

	cfg := Config{
		StoragePath: filepath.Join(t.TempDir(), "test_storage"),
		OnUpdate:    func() {},
		OnError:     func(err error) {},
		OnInfo:      func(message string) {},
	}
	m, err := NewManager(cfg)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	t.Cleanup(m.Shutdown)
	return m
}

func managerIsDirty(m *Manager) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.dirty
}

// addTestContents adds one text item per content string (updating the
// filtered view after each, like the monitor does) and returns a
// content -> ID map.
func addTestContents(t *testing.T, m *Manager, contents ...string) map[string]string {
	t.Helper()

	for _, c := range contents {
		if result := m.AddItem(Item{Type: TypeText, Content: c}); !result.Added {
			t.Fatalf("AddItem(%q) was not added", c)
		}
		m.updateFiltered()
		// Item IDs are UnixNano timestamps; space adds out so rapid
		// successive adds cannot collide on coarse clocks.
		time.Sleep(time.Millisecond)
	}

	ids := make(map[string]string, len(contents))
	for _, item := range m.GetFiltered() {
		ids[item.Content] = item.ID
	}
	return ids
}

func filteredContents(m *Manager) []string {
	items := m.GetFiltered()
	contents := make([]string, 0, len(items))
	for _, item := range items {
		contents = append(contents, item.Content)
	}
	return contents
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// B3: TogglePin mutated history without setting dirty, so
// saveHistoryNow skipped the write and the pin was lost on restart.
func TestTogglePinPersistsAfterSave(t *testing.T) {
	m := newBugfixTestManager(t)
	addTestContents(t, m, "pin me")

	// Establish a clean, persisted baseline.
	m.saveHistoryNow()
	if managerIsDirty(m) {
		t.Fatal("expected clean state after saveHistoryNow")
	}

	if !m.TogglePin(0) {
		t.Fatal("TogglePin(0) returned false")
	}
	if !managerIsDirty(m) {
		t.Fatal("TogglePin did not mark history dirty (B3)")
	}

	m.saveHistoryNow()
	items, err := m.storage.Load()
	if err != nil {
		t.Fatalf("storage.Load: %v", err)
	}
	if len(items) != 1 || !items[0].Pinned {
		t.Fatalf("expected persisted pinned item, got %+v", items)
	}
}

// B3: BulkPin likewise never set dirty.
func TestBulkPinPersistsAfterSave(t *testing.T) {
	m := newBugfixTestManager(t)
	ids := addTestContents(t, m, "one", "two")

	m.saveHistoryNow()
	if managerIsDirty(m) {
		t.Fatal("expected clean state after saveHistoryNow")
	}

	if n := m.BulkPin([]string{ids["one"]}); n != 1 {
		t.Fatalf("BulkPin deleted-count = %d, want 1", n)
	}
	if !managerIsDirty(m) {
		t.Fatal("BulkPin did not mark history dirty (B3)")
	}

	m.saveHistoryNow()
	items, err := m.storage.Load()
	if err != nil {
		t.Fatalf("storage.Load: %v", err)
	}
	for _, item := range items {
		if item.Content == "one" && !item.Pinned {
			t.Error("BulkPin change was not persisted")
		}
	}
}

// B4: BulkDelete used a stale idIndexMap across removeAtIndex calls
// and could delete the wrong items. It must remove exactly the
// requested IDs.
func TestBulkDeleteRemovesExactlySelectedIDs(t *testing.T) {
	m := newBugfixTestManager(t)
	ids := addTestContents(t, m, "A", "B", "C", "D", "E")

	if n := m.BulkDelete([]string{ids["B"], ids["D"]}); n != 2 {
		t.Fatalf("BulkDelete returned %d, want 2", n)
	}
	if !managerIsDirty(m) {
		t.Fatal("BulkDelete did not mark history dirty")
	}
	if got, want := filteredContents(m), []string{"A", "C", "E"}; !equalStrings(got, want) {
		t.Fatalf("after BulkDelete: got %v, want %v", got, want)
	}

	// DeleteMultiple by filtered index must be exact too (it shared
	// the stale-index bug and kept an O(n²) bubble sort).
	m.saveHistoryNow()
	if n := m.DeleteMultiple([]int{0, 2}); n != 2 { // A and E in [A C E]
		t.Fatalf("DeleteMultiple returned %d, want 2", n)
	}
	if !managerIsDirty(m) {
		t.Fatal("DeleteMultiple did not mark history dirty (B3)")
	}
	if got, want := filteredContents(m), []string{"C"}; !equalStrings(got, want) {
		t.Fatalf("after DeleteMultiple: got %v, want %v", got, want)
	}
}

// B5: GetItem/GetSelected must be pure reads. They previously wrote
// LastAccessed under a read lock (data race, and scrolling counted as
// "use" for LRU). SetSelected is the legitimate place that touches it.
func TestGetItemAndGetSelectedDoNotMutateLastAccessed(t *testing.T) {
	m := newBugfixTestManager(t)
	addTestContents(t, m, "touchy")

	known := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	m.mu.Lock()
	m.history[0].LastAccessed = known
	m.selectedIndex = 0 // set directly: SetSelected intentionally touches
	m.mu.Unlock()

	if _, ok := m.GetItem(0); !ok {
		t.Fatal("GetItem(0) not found")
	}
	if _, ok := m.GetSelected(); !ok {
		t.Fatal("GetSelected not found")
	}

	m.mu.RLock()
	got := m.history[0].LastAccessed
	m.mu.RUnlock()
	if !got.Equal(known) {
		t.Fatalf("reads mutated LastAccessed: got %v, want %v (B5)", got, known)
	}

	// Selection is a genuine user action and should touch it.
	m.SetSelected(0)
	m.mu.RLock()
	got = m.history[0].LastAccessed
	m.mu.RUnlock()
	if !got.After(known) {
		t.Fatalf("SetSelected should update LastAccessed, still %v", got)
	}
}

// TestConcurrentReadsRaceFree hammers the read paths from many
// goroutines while another goroutine selects items. Run under
// `go test -race` this catches the B5 regression (mutation of
// LastAccessed under RLock) even though it is benign single-threaded.
func TestConcurrentReadsRaceFree(t *testing.T) {
	m := newBugfixTestManager(t)
	addTestContents(t, m, "alpha", "beta", "gamma")
	m.SetSelected(0)

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				_, _ = m.GetItem(0)
				_, _ = m.GetSelected()
				_ = m.GetFilteredCount()
				_ = m.FindIndexByID("nonexistent")
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			m.SetSelected(i % 3)
		}
	}()
	wg.Wait()
}
