// File: internal/ui/window.go
package ui

import (
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"

	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/clipboard"
	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/version"
)

// MainWindow represents the main application window
type MainWindow struct {
	window     fyne.Window
	app        fyne.App
	manager    *clipboard.Manager
	quickPanel *QuickPanel

	list        *HistoryList
	preview     *PreviewPane
	toolbar     *Toolbar
	search      *SearchBar
	status      *StatusBar
	keyHandler  *KeyHandler
	split       *container.Split
	splitOffset float64
}

// KeyHandler is a hidden widget that captures keyboard shortcuts
type KeyHandler struct {
	widget.BaseWidget
	mw *MainWindow
}

// FocusGained is called when the widget gains focus
func (kh *KeyHandler) FocusGained() {}

// FocusLost is called when the widget loses focus.
//
// Deliberately a no-op (B1): previously this immediately refocused the
// key handler, which fought every other widget for focus — clicking
// into the Search entry lost focus again within a frame and typed
// characters were swallowed. Focus is instead returned to the key
// handler explicitly after a list selection (see onItemSelected), and
// canvas shortcuts (Ctrl+C/F/…, F1) work regardless of focus.
func (kh *KeyHandler) FocusLost() {}

// TypedKey handles keyboard input
func (kh *KeyHandler) TypedKey(key *fyne.KeyEvent) {
	if kh.mw.quickPanel != nil && kh.mw.quickPanel.IsVisible() {
		handled := kh.mw.quickPanel.HandleKeyEvent(key)
		if handled {
			return
		}
	}

	switch key.Name {
	case fyne.KeyDown:
		kh.mw.moveSelection(1)
	case fyne.KeyUp:
		kh.mw.moveSelection(-1)
	case fyne.KeyEnter:
		if kh.mw.toolbar != nil {
			kh.mw.toolbar.onCopy()
		}
	case fyne.KeyDelete:
		if kh.mw.toolbar != nil {
			kh.mw.toolbar.onDelete()
		}
	case fyne.KeyEscape:
		if kh.mw.list != nil && kh.mw.list.IsSelectionMode() {
			kh.mw.list.SetSelectionMode(false)
			if kh.mw.toolbar != nil {
				kh.mw.toolbar.SetSelectionModeActive(false)
			}
		}
	case fyne.KeySpace:
		// Space toggles multi-selection in selection mode only (U3).
		// It previously copied the item otherwise, which stole Space
		// from scrolling/buttons and surprised users.
		if kh.mw.list != nil && kh.mw.list.IsSelectionMode() {
			idx := kh.mw.manager.GetSelectedIndex()
			if idx >= 0 {
				kh.mw.list.ToggleSelection(idx)
			}
		}
	case fyne.KeyHome:
		kh.mw.moveToTop()
	case fyne.KeyEnd:
		kh.mw.moveToBottom()
	case fyne.KeyF1:
		if kh.mw.quickPanel != nil {
			kh.mw.quickPanel.Show()
		}
	}
}

// TypedRune handles character input
func (kh *KeyHandler) TypedRune(r rune) {
	// Not used
}

// Tapped is required by Tappable interface but we don't use it
func (kh *KeyHandler) Tapped(_ *fyne.PointEvent) {}

// CreateRenderer is required by Widget interface
func (kh *KeyHandler) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(fyne.NewContainer())
}

// NewMainWindow creates a new main window
func NewMainWindow(window fyne.Window, app fyne.App, manager *clipboard.Manager) *MainWindow {
	mw := &MainWindow{
		window:      window,
		app:         app,
		manager:     manager,
		splitOffset: 0.5,
	}

	// Create components
	mw.list = NewHistoryList(manager, mw.onItemSelected, app, window)
	mw.preview = NewPreviewPane(manager)
	mw.toolbar = NewToolbar(window, app, manager, mw.list)
	mw.search = NewSearchBar(manager, mw.list)
	mw.status = NewStatusBar(manager)

	// Create quick panel
	mw.quickPanel = NewQuickPanel(manager, window, mw.onQuickPaste)

	// Feedback routing (U9): foreground messages go to the status
	// bar transiently instead of OS notifications; deletions arm
	// the status-bar Undo button.
	SetStatusMessageHook(func(message string) {
		mw.status.SetTransient(message)
	})
	mw.status.SetUndoHandler(func() int {
		return mw.manager.UndoDelete()
	})
	mw.status.SetRefreshHandler(mw.Refresh)
	SetUndoHook(func() {
		mw.status.ShowUndo()
	})
	mw.toolbar.SetQuickPanelHandler(func() {
		mw.quickPanel.Show()
	})

	return mw
}

// SetSplitOffset sets the persisted list/preview split offset (U2).
func (mw *MainWindow) SetSplitOffset(offset float64) {
	if offset <= 0 || offset >= 1 {
		return
	}
	mw.splitOffset = offset
	if mw.split != nil {
		mw.split.SetOffset(offset)
	}
}

// SplitOffset returns the current list/preview split offset (U2).
func (mw *MainWindow) SplitOffset() float64 {
	if mw.split != nil {
		return mw.split.Offset()
	}
	return mw.splitOffset
}

// Build constructs the UI layout
func (mw *MainWindow) Build() fyne.CanvasObject {
	// Split between list and preview. On narrow windows stack them
	// vertically instead of squeezing both panes side by side (U2).
	var split *container.Split
	if mw.window != nil && mw.window.Canvas() != nil && mw.window.Canvas().Size().Width > 0 && mw.window.Canvas().Size().Width < 700 {
		split = container.NewVSplit(
			mw.list.Build(),
			mw.preview.Build(),
		)
	} else {
		split = container.NewHSplit(
			mw.list.Build(),
			mw.preview.Build(),
		)
	}
	split.SetOffset(mw.splitOffset)
	mw.split = split

	// Main layout
	content := container.NewBorder(
		mw.search.Build(),
		container.NewVBox(
			mw.toolbar.Build(),
			mw.status.Build(),
		),
		nil,
		nil,
		split,
	)

	// Setup keyboard shortcuts
	mw.setupShortcuts()

	// Setup key handler for keyboard shortcuts
	mw.setupKeyHandler()

	return content
}

// setupKeyHandler creates and focuses the key handler widget.
//
// B1: this previously also spawned a goroutine ticking every 100 ms
// that forcibly refocused the key handler whenever anything else held
// focus. That stole focus from the Search entry (breaking typing),
// burned a timer for the app's entire lifetime, and could never exit.
// Keyboard navigation is now restored explicitly on list selection
// (onItemSelected), and modifier shortcuts are canvas shortcuts that
// do not depend on this widget holding focus.
func (mw *MainWindow) setupKeyHandler() {
	kh := &KeyHandler{mw: mw}
	kh.ExtendBaseWidget(kh)
	mw.keyHandler = kh

	// Focus the key handler so it initially receives keyboard events.
	if mw.window != nil && mw.window.Canvas() != nil {
		mw.window.Canvas().Focus(kh)
	}
}

// setupShortcuts sets up the menu and keyboard shortcuts
func (mw *MainWindow) setupShortcuts() {
	// Edit menu items
	copyItem := fyne.NewMenuItem("Copy", func() {
		if mw.toolbar != nil {
			mw.toolbar.onCopy()
		}
	})

	deleteItem := fyne.NewMenuItem("Delete", func() {
		if mw.toolbar != nil {
			mw.toolbar.onDelete()
		}
	})

	searchItem := fyne.NewMenuItem("Search", func() {
		if mw.search != nil {
			mw.search.Focus(mw.window)
		}
	})

	backupItem := fyne.NewMenuItem("Backup", func() {
		if mw.toolbar != nil {
			mw.toolbar.onBackup()
		}
	})

	restoreItem := fyne.NewMenuItem("Restore", func() {
		if mw.toolbar != nil {
			mw.toolbar.onRestore()
		}
	})

	copyItem.Shortcut = &desktop.CustomShortcut{KeyName: fyne.KeyC, Modifier: fyne.KeyModifierShortcutDefault}
	deleteItem.Shortcut = &desktop.CustomShortcut{KeyName: fyne.KeyDelete}
	searchItem.Shortcut = &desktop.CustomShortcut{KeyName: fyne.KeyF, Modifier: fyne.KeyModifierShortcutDefault}
	backupItem.Shortcut = &desktop.CustomShortcut{KeyName: fyne.KeyB, Modifier: fyne.KeyModifierShortcutDefault}
	restoreItem.Shortcut = &desktop.CustomShortcut{KeyName: fyne.KeyR, Modifier: fyne.KeyModifierShortcutDefault}

	editMenu := fyne.NewMenu("Edit", copyItem, deleteItem, searchItem, backupItem, restoreItem)

	// View menu items
	quickPanelItem := fyne.NewMenuItem("Quick Paste", func() {
		if mw.quickPanel != nil {
			mw.quickPanel.Toggle()
		}
	})
	sortByDateItem := fyne.NewMenuItem("Sort by Date", func() {
		if mw.toolbar != nil {
			mw.toolbar.onToggleSortDate()
		}
	})
	quickPanelItem.Shortcut = &desktop.CustomShortcut{KeyName: fyne.KeyF1}

	viewMenu := fyne.NewMenu("View", quickPanelItem, sortByDateItem)

	// Help menu items
	featuresItem := fyne.NewMenuItem("Features", func() {
		ShowFeaturesDialog(mw.window, mw.app)
	})

	updateItem := fyne.NewMenuItem("Check for Updates", func() {
		ShowUpdateDialog(mw.window, mw.app, version.Version)
	})

	aboutItem := fyne.NewMenuItem("About", func() {
		ShowAboutDialog(mw.window, mw.app)
	})

	helpMenu := fyne.NewMenu("Help", featuresItem, updateItem, aboutItem)

	mainMenu := fyne.NewMainMenu(editMenu, viewMenu, helpMenu)
	mw.window.SetMainMenu(mainMenu)

	// Register keyboard shortcuts
	// Copy: Ctrl+C
	copyShortcut := &desktop.CustomShortcut{KeyName: fyne.KeyC, Modifier: fyne.KeyModifierShortcutDefault}
	mw.window.Canvas().AddShortcut(copyShortcut, func(shortcut fyne.Shortcut) {
		if mw.toolbar != nil {
			mw.toolbar.onCopy()
		}
	})

	// Delete: Delete key
	deleteShortcut := &desktop.CustomShortcut{KeyName: fyne.KeyDelete}
	mw.window.Canvas().AddShortcut(deleteShortcut, func(shortcut fyne.Shortcut) {
		if mw.toolbar != nil {
			mw.toolbar.onDelete()
		}
	})

	// Search: Ctrl+F
	searchShortcut := &desktop.CustomShortcut{KeyName: fyne.KeyF, Modifier: fyne.KeyModifierShortcutDefault}
	mw.window.Canvas().AddShortcut(searchShortcut, func(shortcut fyne.Shortcut) {
		if mw.search != nil {
			mw.search.Focus(mw.window)
		}
	})

	// Backup: Ctrl+B
	backupShortcut := &desktop.CustomShortcut{KeyName: fyne.KeyB, Modifier: fyne.KeyModifierShortcutDefault}
	mw.window.Canvas().AddShortcut(backupShortcut, func(shortcut fyne.Shortcut) {
		if mw.toolbar != nil {
			mw.toolbar.onBackup()
		}
	})

	// Restore: Ctrl+R
	restoreShortcut := &desktop.CustomShortcut{KeyName: fyne.KeyR, Modifier: fyne.KeyModifierShortcutDefault}
	mw.window.Canvas().AddShortcut(restoreShortcut, func(shortcut fyne.Shortcut) {
		if mw.toolbar != nil {
			mw.toolbar.onRestore()
		}
	})

	// Quick Paste: F1
	quickPasteShortcut := &desktop.CustomShortcut{KeyName: fyne.KeyF1}
	mw.window.Canvas().AddShortcut(quickPasteShortcut, func(shortcut fyne.Shortcut) {
		if mw.quickPanel != nil {
			mw.quickPanel.Show()
		}
	})

	// Copy & hide: Ctrl+Enter (quick-paste mental model, U3)
	copyHideShortcut := &desktop.CustomShortcut{KeyName: fyne.KeyEnter, Modifier: fyne.KeyModifierShortcutDefault}
	mw.window.Canvas().AddShortcut(copyHideShortcut, func(shortcut fyne.Shortcut) {
		if mw.toolbar != nil {
			mw.toolbar.onCopy()
		}
		if mw.window != nil {
			mw.window.Hide()
		}
	})

	// Select All: Ctrl+A
	selectAllShortcut := &desktop.CustomShortcut{KeyName: fyne.KeyA, Modifier: fyne.KeyModifierShortcutDefault}
	mw.window.Canvas().AddShortcut(selectAllShortcut, func(shortcut fyne.Shortcut) {
		if mw.list != nil {
			mw.list.SelectAll()
			count := mw.list.GetSelectedCount()
			ShowNotification(mw.app, fmt.Sprintf("%d items selected", count))
		}
	})
}

// moveSelection moves the selection up or down
func (mw *MainWindow) moveSelection(direction int) {
	current := mw.manager.GetSelectedIndex()
	count := mw.manager.GetFilteredCount()
	if count == 0 {
		return
	}

	newIndex := current + direction
	if newIndex < 0 {
		newIndex = 0
	} else if newIndex >= count {
		newIndex = count - 1
	}
	if newIndex == current {
		return // at bounds: no refresh churn (P7)
	}

	mw.manager.SetSelected(newIndex)
	if mw.list != nil {
		if current >= 0 {
			mw.list.RefreshItem(current)
		}
		mw.list.RefreshItem(newIndex)
	}
	if mw.preview != nil {
		mw.preview.Refresh()
	}
}

// moveToTop moves selection to the first item
func (mw *MainWindow) moveToTop() {
	if mw.manager.GetFilteredCount() == 0 || mw.manager.GetSelectedIndex() == 0 {
		return
	}
	mw.manager.SetSelected(0)
	if mw.list != nil {
		mw.list.RefreshItem(0)
	}
	if mw.preview != nil {
		mw.preview.Refresh()
	}
}

// moveToBottom moves selection to the last item
func (mw *MainWindow) moveToBottom() {
	count := mw.manager.GetFilteredCount()
	if count > 0 && mw.manager.GetSelectedIndex() != count-1 {
		mw.manager.SetSelected(count - 1)
		if mw.list != nil {
			mw.list.RefreshItem(count - 1)
		}
		if mw.preview != nil {
			mw.preview.Refresh()
		}
	}
}

// Refresh updates all UI components
func (mw *MainWindow) Refresh() {
	if mw.list != nil {
		mw.list.Refresh()
	}
	if mw.preview != nil {
		mw.preview.Refresh()
	}
	if mw.toolbar != nil {
		mw.toolbar.Refresh()
	}
	if mw.status != nil {
		mw.status.Refresh()
	}
	if mw.search != nil {
		mw.search.Refresh()
	}
}

// onItemSelected handles item selection
func (mw *MainWindow) onItemSelected(index int) {
	mw.manager.SetSelected(index)
	if mw.preview != nil {
		mw.preview.Refresh()
	}
	// Return keyboard focus to the key handler after a mouse/touch
	// selection so arrow-key navigation keeps working — without
	// stealing focus from text entries the way the old 100 ms ticker
	// goroutine did (B1).
	if mw.keyHandler != nil && mw.window != nil && mw.window.Canvas() != nil {
		mw.window.Canvas().Focus(mw.keyHandler)
	}
}

// onQuickPaste handles quick paste from the panel
func (mw *MainWindow) onQuickPaste(item clipboard.Item) {
	// Resolve by ID at click time instead of copying the whole
	// filtered history to find one index.
	if idx := mw.manager.FindIndexByID(item.ID); idx >= 0 {
		_ = mw.manager.CopyToClipboard(idx)
	}
}

// SetThemeChangeHandler registers a callback invoked with "Light",
// "Dark" or "System" whenever the user picks a theme in the toolbar.
// The app layer uses it to persist the choice to config (B7).
func (mw *MainWindow) SetThemeChangeHandler(handler func(themeName string)) {
	if mw.toolbar != nil {
		mw.toolbar.onThemeChanged = handler
	}
}

// SettingsValues carries the full settings-dialog state (U8) from
// the toolbar to the app layer, which persists it to config and
// applies live effects.
type SettingsValues struct {
	Theme              string
	StartMinimized     bool
	EnableNotifications bool
	MonitoringIntervalMS int
	PauseSeconds       int
	MaxHistory         int
}

// SetSettingsHandler registers the app-layer settings applier.
func (mw *MainWindow) SetSettingsHandler(handler func(SettingsValues) error) {
	if mw.toolbar != nil {
		mw.toolbar.onSettingsApply = handler
	}
}

// GetSettingsValues returns current settings for prefilling the
// dialog; filled by the app layer via SetSettingsProvider.
var settingsProvider func() (SettingsValues, bool)

// SetSettingsProvider registers the current-settings source.
func SetSettingsProvider(provider func() (SettingsValues, bool)) {
	settingsProvider = provider
}

// ShowQuickPanel shows the quick paste panel
func (mw *MainWindow) ShowQuickPanel() {
	if mw.quickPanel != nil {
		mw.quickPanel.Show()
	}
}
