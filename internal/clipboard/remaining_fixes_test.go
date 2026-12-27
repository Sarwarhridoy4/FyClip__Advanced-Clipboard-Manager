// File: internal/clipboard/remaining_fixes_test.go
//
// Regression tests for the §3/§4 follow-up fixes (IMPROVEMENT.md):
// incremental pinnedCount (P2), Undo for destructive actions (U9),
// selection restore/first-match (U3), bounded DisplayText (P5),
// GetFilteredN/GetItemByID (P7), corrupt-history quarantine (U12),
// and the direct-write copy path (P10/U6).
package clipboard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestPinnedCountMaintainedIncrementally(t *testing.T) {
	m := newBugfixTestManager(t)
	ids := addTestContents(t, m, "one", "two", "three")

	stats := func() (total, pinned int) {
		total, pinned, _, _ = m.GetStats()
		return total, pinned
	}
	if total, pinned := stats(); total != 3 || pinned != 0 {
		t.Fatalf("initial stats total=%d pinned=%d, want 3/0", total, pinned)
	}

	// Pin via TogglePin (by filtered index).
	m.TogglePin(m.FindIndexByID(ids["one"]))
	if _, pinned := stats(); pinned != 1 {
		t.Fatalf("after TogglePin pinned=%d, want 1", pinned)
	}

	// Bulk pin two more, then unpin one.
	m.BulkPin([]string{ids["two"], ids["three"]})
	if _, pinned := stats(); pinned != 3 {
		t.Fatalf("after BulkPin pinned=%d, want 3", pinned)
	}
	m.BulkUnpin([]string{ids["two"]})
	if _, pinned := stats(); pinned != 2 {
		t.Fatalf("after BulkUnpin pinned=%d, want 2", pinned)
	}

	// TogglePinMultiple flips "two" (unpinned->pinned) and "three"
	// (pinned->unpinned): net count unchanged.
	m.updateFiltered()
	m.TogglePinMultiple([]int{m.FindIndexByID(ids["two"]), m.FindIndexByID(ids["three"])})
	if _, pinned := stats(); pinned != 2 {
		t.Fatalf("after TogglePinMultiple pinned=%d, want 2", pinned)
	}

	// Deleting an unpinned item must not change the count; deleting
	// must be blocked for pinned, so unpin then delete.
	m.Delete(m.FindIndexByID(ids["three"]))
	if total, pinned := stats(); total != 2 || pinned != 2 {
		t.Fatalf("after Delete total=%d pinned=%d, want 2/2", total, pinned)
	}
}

func TestUndoDeleteRestoresBulkDelete(t *testing.T) {
	m := newBugfixTestManager(t)
	ids := addTestContents(t, m, "A", "B", "C", "D")

	if n := m.BulkDelete([]string{ids["B"], ids["D"]}); n != 2 {
		t.Fatalf("BulkDelete removed %d, want 2", n)
	}
	if got := filteredContents(m); !equalStrings(got, []string{"A", "C"}) {
		t.Fatalf("after delete contents=%v, want [A C]", got)
	}
	if !m.HasUndoableDelete() {
		t.Fatal("expected undoable delete after BulkDelete")
	}

	if n := m.UndoDelete(); n != 2 {
		t.Fatalf("UndoDelete restored %d, want 2", n)
	}
	got := filteredContents(m)
	if len(got) != 4 {
		t.Fatalf("after undo contents=%v, want 4 items", got)
	}
	for _, want := range []string{"A", "B", "C", "D"} {
		found := false
		for _, c := range got {
			if c == want {
				found = true
			}
		}
		if !found {
			t.Errorf("after undo %q missing from %v", want, got)
		}
	}
	if m.HasUndoableDelete() {
		t.Fatal("trash should be cleared after undo")
	}
}

func TestUndoDeleteRestoresClearUnpinned(t *testing.T) {
	m := newBugfixTestManager(t)
	ids := addTestContents(t, m, "keep", "gone1", "gone2")
	m.BulkPin([]string{ids["keep"]})

	m.ClearUnpinned()
	if got := filteredContents(m); !equalStrings(got, []string{"keep"}) {
		t.Fatalf("after clear contents=%v, want [keep]", got)
	}
	if n := m.UndoDelete(); n != 2 {
		t.Fatalf("UndoDelete restored %d, want 2", n)
	}
	if got := filteredContents(m); len(got) != 3 {
		t.Fatalf("after undo contents=%v, want 3 items", got)
	}
	_, pinned, _, _ := m.GetStats()
	if pinned != 1 {
		t.Fatalf("after undo pinned=%d, want 1", pinned)
	}
}

func TestUndoDeleteExpires(t *testing.T) {
	m := newBugfixTestManager(t)
	addTestContents(t, m, "only")
	m.Delete(0)

	// Backdate the deletion beyond the undo window.
	m.mu.Lock()
	m.lastDeletedAt = time.Now().Add(-undoWindow - time.Second)
	m.mu.Unlock()

	if m.HasUndoableDelete() {
		t.Fatal("expired deletion should not be undoable")
	}
	if n := m.UndoDelete(); n != 0 {
		t.Fatalf("UndoDelete on expired trash restored %d, want 0", n)
	}
}

func TestSelectionRestoredOrFirstMatchAfterSearch(t *testing.T) {
	m := newBugfixTestManager(t)
	addTestContents(t, m, "alpha", "beta", "gamma")

	m.SetSearch("beta")
	item, ok := m.GetSelected()
	if !ok {
		t.Fatal("expected a selection after searching (first match)")
	}
	if item.Content != "beta" {
		t.Fatalf("selected %q after search, want beta (first/only match)", item.Content)
	}

	// Selection survives a filter change that keeps the item.
	m.SetSearch("a") // matches alpha, beta, gamma (all contain 'a'... beta yes, gamma yes)
	item, ok = m.GetSelected()
	if !ok || item.Content != "beta" {
		t.Fatalf("selection after widening search = %q ok=%v, want beta preserved", item.Content, ok)
	}

	// No matches: selection clears.
	m.SetSearch("zzz-no-match")
	if idx := m.GetSelectedIndex(); idx != -1 {
		t.Fatalf("selectedIndex=%d with no matches, want -1", idx)
	}
}

func TestGetFilteredNAndGetItemByID(t *testing.T) {
	m := newBugfixTestManager(t)
	ids := addTestContents(t, m, "n1", "n2", "n3", "n4", "n5")

	if got := m.GetFilteredN(2); len(got) != 2 {
		t.Fatalf("GetFilteredN(2) len=%d, want 2", len(got))
	}
	if got := m.GetFilteredN(100); len(got) != 5 {
		t.Fatalf("GetFilteredN(100) len=%d, want 5", len(got))
	}
	if got := m.GetFilteredN(0); len(got) != 0 {
		t.Fatalf("GetFilteredN(0) len=%d, want 0", len(got))
	}

	item, idx, ok := m.GetItemByID(ids["n3"])
	if !ok || item.Content != "n3" || idx != 2 {
		t.Fatalf("GetItemByID(n3)=(%q,%d,%v), want (n3,2,true)", item.Content, idx, ok)
	}
	if _, _, ok := m.GetItemByID("no-such-id"); ok {
		t.Fatal("GetItemByID for unknown ID should miss")
	}
}

func TestFilterSummary(t *testing.T) {
	m := newBugfixTestManager(t)
	if s := m.FilterSummary(); s != "" {
		t.Fatalf("empty summary expected, got %q", s)
	}
	m.SetSearch("hello")
	m.SetPinnedOnly(true)
	s := m.FilterSummary()
	if !strings.Contains(s, "hello") || !strings.Contains(s, "pinned only") {
		t.Fatalf("summary %q should mention query and pinned-only", s)
	}
}

func TestDisplayTextBounded(t *testing.T) {
	// Semantics preserved from the pre-P5 implementation.
	cases := []struct{ in, want string }{
		{"  hello\n\nworld  ", "hello world"},
		{"Line1\nLine2\r\nLine3", "Line1 Line2 Line3"},
		{"a\x00b\x01c", "abc"},
	}
	for _, tc := range cases {
		item := Item{Type: TypeText, Content: tc.in}
		if got := item.DisplayText(50); got != tc.want {
			t.Errorf("DisplayText(%q)=%q, want %q", tc.in, got, tc.want)
		}
	}

	// Huge content: bounded work, valid UTF-8, ellipsis, rune cap.
	huge := Item{Type: TypeText, Content: strings.Repeat("héllo wörld ", 800000)} // ~10 MB
	got := huge.DisplayText(80)
	if !utf8.ValidString(got) {
		t.Fatalf("DisplayText produced invalid UTF-8: %q", got)
	}
	if n := len([]rune(got)); n != 80 {
		t.Fatalf("DisplayText rune count=%d, want 80 (%q)", n, got)
	}
	if !strings.HasSuffix(got, "...") {
		t.Fatalf("DisplayText should end with ..., got %q", got)
	}
}

func TestCopyTextToClipboardRejectsOversized(t *testing.T) {
	m := newBugfixTestManager(t)
	big := strings.Repeat("x", MaxClipboardTextSize+1)
	if err := m.CopyTextToClipboard(big); err == nil {
		t.Fatal("expected error for oversized CopyTextToClipboard")
	}
}

func TestStorageQuarantineCorruptHistory(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStorage(dir)
	if err != nil {
		t.Fatalf("NewStorage: %v", err)
	}
	items := makeBenchmarkItems(3)
	if _, err := s.Save(items); err != nil {
		t.Fatalf("Save: %v", err)
	}
	// Corrupt the file.
	if err := os.WriteFile(s.GetPath(), []byte("not-encrypted-data"), 0600); err != nil {
		t.Fatalf("corrupt: %v", err)
	}
	if _, err := s.Load(); err == nil {
		t.Fatal("Load of corrupt history should fail")
	}
	quarantined, err := s.Quarantine()
	if err != nil {
		t.Fatalf("Quarantine: %v", err)
	}
	if _, err := os.Stat(quarantined); err != nil {
		t.Fatalf("quarantined file missing: %v", err)
	}
	loaded, err := s.Load()
	if err != nil || len(loaded) != 0 {
		t.Fatalf("Load after quarantine = %d items, err=%v; want 0/nil", len(loaded), err)
	}
}

func TestManagerQuarantinesCorruptHistoryOnStartup(t *testing.T) {
	base := t.TempDir()
	storagePath := filepath.Join(base, "test_storage")

	m, err := NewManager(Config{StoragePath: storagePath})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	m.AddItem(Item{Type: TypeText, Content: "durable"})
	m.mu.RLock()
	snapshot := append([]Item(nil), m.history...)
	m.mu.RUnlock()
	if _, err := m.storage.Save(snapshot); err != nil {
		t.Fatalf("seed save: %v", err)
	}
	m.Shutdown()

	// Corrupt the history file, then restart: manager must start
	// empty (quarantining the bad file) instead of failing (U12).
	historyPath := filepath.Join(base, "test_storage", ".fyclip", "clipboard_history.json") // NewStorage appends .fyclip to the base path
	if err := os.WriteFile(historyPath, []byte("garbage"), 0600); err != nil {
		t.Fatalf("corrupt: %v", err)
	}

	m2, err := NewManager(Config{StoragePath: storagePath})
	if err != nil {
		t.Fatalf("NewManager after corruption should recover, got: %v", err)
	}
	defer m2.Shutdown()
	if total, _, _, _ := m2.GetStats(); total != 0 {
		t.Fatalf("history after quarantine total=%d, want 0", total)
	}
	matches, _ := filepath.Glob(historyPath + ".corrupt-*")
	if len(matches) != 1 {
		t.Fatalf("expected one quarantined file, got %v", matches)
	}
}
