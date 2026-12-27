// File: internal/ui/bugfix_test.go
//
// Regression tests for IMPROVEMENT.md §2 UI bugs: B1 (focus-stealing
// key handler), B2 (Pause could never resume), B7 (theme detection),
// B9 (UTF-8-unsafe truncation) and the date-filter parse error path.
package ui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/clipboard"
)

// B7: themeNameForTheme must recognise the shared ForcedVariantTheme
// concrete type (the old code asserted an unexported-method interface
// that no theme satisfied, so it always reported "System").
func TestThemeNameForTheme(t *testing.T) {
	if got := themeNameForTheme(NewForcedVariantTheme(theme.VariantDark)); got != "Dark" {
		t.Errorf("forced dark: got %q, want Dark", got)
	}
	if got := themeNameForTheme(NewForcedVariantTheme(theme.VariantLight)); got != "Light" {
		t.Errorf("forced light: got %q, want Light", got)
	}
	if got := themeNameForTheme(theme.DefaultTheme()); got != "System" {
		t.Errorf("default theme: got %q, want System", got)
	}
	if got := themeNameForTheme(nil); got != "System" {
		t.Errorf("nil theme: got %q, want System", got)
	}
}

// B9: QuickPanel.truncate must be rune-safe.
func TestQuickPanelTruncateUnicode(t *testing.T) {
	q := &QuickPanel{}
	got := q.truncate(strings.Repeat("é", 100))
	if !utf8.ValidString(got) {
		t.Fatalf("truncate produced invalid UTF-8: %q", got)
	}
	if n := len([]rune(got)); n != 80 {
		t.Fatalf("truncate rune count = %d, want 80 (got %q)", n, got)
	}
}

// Date filter: malformed input is an error, not a silent clear.
func TestParseDateRange(t *testing.T) {
	if _, _, err := parseDateRange("2026-13-40", ""); err == nil {
		t.Error("invalid from-date: expected error, got nil")
	}
	if _, _, err := parseDateRange("", "not-a-date"); err == nil {
		t.Error("invalid to-date: expected error, got nil")
	}

	from, to, err := parseDateRange("2026-01-02", "2026-03-04")
	if err != nil {
		t.Fatalf("valid range: unexpected error %v", err)
	}
	if from.Format("2006-01-02") != "2026-01-02" || to.Format("2006-01-02") != "2026-03-04" {
		t.Errorf("valid range parsed as %v..%v", from, to)
	}

	from, to, err = parseDateRange("", "")
	if err != nil || !from.IsZero() || !to.IsZero() {
		t.Errorf("empty range: got %v..%v err=%v, want zero/zero/nil", from, to, err)
	}
}

// B2: the Pause button toggles. The first click pauses, the second
// resumes (both branches previously paused for five minutes).
func TestToolbarOnPauseToggles(t *testing.T) {
	mgr, err := clipboard.NewManager(clipboard.Config{
		StoragePath: filepath.Join(t.TempDir(), "test_storage"),
	})
	if err != nil {
		t.Skipf("NewManager unavailable in this environment: %v", err)
	}
	defer mgr.Shutdown()

	tb := NewToolbar(nil, nil, mgr, nil)

	tb.onPause()
	if !mgr.IsMonitoringPaused() {
		t.Fatal("after first onPause: expected monitoring paused")
	}

	tb.onPause()
	if mgr.IsMonitoringPaused() {
		t.Fatal("after second onPause: expected monitoring resumed (B2)")
	}
}

// B1: losing focus must not steal focus back. The key handler used to
// refocus itself in FocusLost (plus a 100 ms ticker goroutine), which
// broke typing in the Search entry.
func TestKeyHandlerFocusLostDoesNotStealFocus(t *testing.T) {
	app := test.NewApp()
	window := app.NewWindow("test")

	entry := widget.NewEntry()
	window.SetContent(entry)
	window.Resize(entry.MinSize())

	mw := &MainWindow{window: window}
	kh := &KeyHandler{mw: mw}
	kh.ExtendBaseWidget(kh)

	window.Canvas().Focus(kh)
	window.Canvas().Focus(entry)
	if window.Canvas().Focused() != entry {
		t.Skip("test driver did not focus the entry; cannot exercise FocusLost")
	}

	kh.FocusLost()

	if got := window.Canvas().Focused(); got != entry {
		t.Fatalf("FocusLost stole focus: focused=%T, want the entry (B1)", got)
	}
}

// U8: a reversed date range is an error, not a silent swap.
func TestParseDateRangeReversedIsError(t *testing.T) {
	if _, _, err := parseDateRange("2026-03-04", "2026-01-02"); err == nil {
		t.Error("reversed range: expected error, got nil")
	}
}

// U9: foreground feedback routes to the status-bar hook instead of
// firing an OS notification for every action.
func TestShowNotificationRoutesToStatusHook(t *testing.T) {
	var got string
	SetStatusMessageHook(func(message string) { got = message })
	defer SetStatusMessageHook(nil)

	ShowNotification(nil, "hello status")
	if got != "hello status" {
		t.Fatalf("status hook received %q, want %q", got, "hello status")
	}
}

// U8: pausing uses the configured duration, not a hardcoded 5 minutes.
func TestToolbarOnPauseUsesConfiguredDuration(t *testing.T) {
	mgr, err := clipboard.NewManager(clipboard.Config{
		StoragePath: filepath.Join(t.TempDir(), "test_storage"),
	})
	if err != nil {
		t.Skipf("NewManager unavailable in this environment: %v", err)
	}
	defer mgr.Shutdown()

	mgr.SetPauseDuration(42 * time.Second)
	tb := NewToolbar(nil, nil, mgr, nil)
	tb.onPause()
	rem := mgr.MonitorPausedRemaining()
	if rem <= 40*time.Second || rem > 42*time.Second {
		t.Fatalf("remaining pause = %v, want ~42s (configured)", rem)
	}
}
