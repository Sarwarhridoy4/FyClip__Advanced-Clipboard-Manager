// File: internal/ui/status.go
package ui

import (
	"fmt"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/clipboard"
)

// StatusBar displays application status: counts, active filters,
// paused-remaining time, storage size, transient feedback messages
// (U9) and an Undo button after destructive actions (U9).
type StatusBar struct {
	manager *clipboard.Manager
	label   *widget.Label
	undoBtn *widget.Button
	root    *fyne.Container

	mu               sync.Mutex
	transient        string
	transientTimer   *time.Timer
	undoTimer        *time.Timer
	onUndo           func() int
	refreshFn        func()
}

// NewStatusBar creates a new status bar.
func NewStatusBar(manager *clipboard.Manager) *StatusBar {
	sb := &StatusBar{
		manager: manager,
		label:   widget.NewLabel(""),
	}
	sb.undoBtn = widget.NewButtonWithIcon("Undo", theme.ViewRefreshIcon(), func() {
		sb.hideUndo()
		if sb.onUndo != nil {
			sb.onUndo()
		}
		if sb.refreshFn != nil {
			sb.refreshFn()
		}
	})
	sb.undoBtn.Importance = widget.HighImportance
	sb.undoBtn.Hide()
	sb.root = container.NewBorder(nil, nil, nil, sb.undoBtn, sb.label)
	return sb
}

// SetUndoHandler registers the callback invoked by the Undo button;
// it should restore the last deletion and return the restored count.
func (sb *StatusBar) SetUndoHandler(fn func() int) {
	sb.onUndo = fn
}

// SetRefreshHandler registers a callback to re-render the whole UI
// after an undo.
func (sb *StatusBar) SetRefreshHandler(fn func()) {
	sb.refreshFn = fn
}

// Build returns the status widget.
func (sb *StatusBar) Build() fyne.CanvasObject {
	sb.Refresh()
	return sb.root
}

// Refresh updates the status display. A transient message (U9
// replacement for OS notifications on foreground actions) takes
// precedence while it is showing.
func (sb *StatusBar) Refresh() {
	sb.mu.Lock()
	msg := sb.transient
	sb.mu.Unlock()
	if msg != "" {
		sb.label.SetText(msg)
		return
	}
	sb.label.SetText(sb.statsText())
}

// statsText builds the steady-state status line (U10).
func (sb *StatusBar) statsText() string {
	total, pinned, filtered, lastCopied := sb.manager.GetStats()

	lastTime := "Never"
	if !lastCopied.IsZero() {
		lastTime = lastCopied.Format("15:04:05")
	}

	text := fmt.Sprintf(
		"Total: %d | Pinned: %d | Showing: %d | Last copied: %s",
		total, pinned, filtered, lastTime,
	)
	if summary := sb.manager.FilterSummary(); summary != "" {
		text += " | Filters: " + summary
	}
	if rem := sb.manager.MonitorPausedRemaining(); rem > 0 {
		text += fmt.Sprintf(" | Paused: %s remaining", formatRemaining(rem))
	}
	if size := sb.manager.StorageSize(); size > 0 {
		text += " | Storage: " + clipboard.FormatFileSize(size)
	}
	return text
}

// formatRemaining renders a duration as M:SS for the status bar.
func formatRemaining(d time.Duration) string {
	d = d.Round(time.Second)
	mins := int(d / time.Minute)
	secs := int(d % time.Minute / time.Second)
	return fmt.Sprintf("%d:%02d", mins, secs)
}

// SetTransient shows a short-lived feedback message, replacing the
// steady-state text until it expires (U9).
func (sb *StatusBar) SetTransient(message string) {
	sb.mu.Lock()
	sb.transient = message
	if sb.transientTimer != nil {
		sb.transientTimer.Stop()
	}
	sb.transientTimer = time.AfterFunc(4*time.Second, func() {
		sb.mu.Lock()
		show := sb.transient != ""
		sb.transient = ""
		sb.mu.Unlock()
		if show {
			fyne.Do(func() { sb.Refresh() })
		}
	})
	sb.mu.Unlock()
	// Called from manager callbacks on arbitrary goroutines.
	fyne.Do(func() { sb.label.SetText(message) })
}

// ShowUndo reveals the Undo button for undoWindow (U9), then hides
// it unless a new deletion re-arms it.
func (sb *StatusBar) ShowUndo() {
	fyne.Do(func() {
		sb.undoBtn.Show()
		sb.mu.Lock()
		if sb.undoTimer != nil {
			sb.undoTimer.Stop()
		}
		sb.undoTimer = time.AfterFunc(30*time.Second, func() {
			fyne.Do(func() { sb.hideUndo() })
		})
		sb.mu.Unlock()
	})
}

func (sb *StatusBar) hideUndo() {
	sb.mu.Lock()
	if sb.undoTimer != nil {
		sb.undoTimer.Stop()
		sb.undoTimer = nil
	}
	sb.mu.Unlock()
	sb.undoBtn.Hide()
}

// undoHook bridges toolbar delete actions to the status bar's Undo
// button (registered by MainWindow).
var undoHook func()

// SetUndoHook registers the function ShowUndoButton calls.
func SetUndoHook(hook func()) {
	undoHook = hook
}

// ShowUndoButton reveals the status-bar Undo button, if wired.
func ShowUndoButton() {
	if undoHook != nil {
		undoHook()
	}
}
