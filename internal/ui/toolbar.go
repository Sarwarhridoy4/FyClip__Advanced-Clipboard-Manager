// File: internal/ui/toolbar.go
package ui

import (
	"fmt"
	"image/color"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/clipboard"
)

// ForcedVariantTheme wraps the default theme but forces a specific
// variant (light or dark) instead of following system preference.
//
// This is the single shared definition (B7): it previously existed in
// both internal/app and internal/ui, and the toolbar tried to detect
// it via an interface with an unexported method that neither copy
// satisfied — so the theme button always read "System". Detection now
// asserts this concrete type (see themeNameForTheme).
type ForcedVariantTheme struct {
	fyne.Theme
	variant fyne.ThemeVariant
}

// NewForcedVariantTheme returns a ForcedVariantTheme for the variant.
func NewForcedVariantTheme(variant fyne.ThemeVariant) ForcedVariantTheme {
	return ForcedVariantTheme{
		Theme:   theme.DefaultTheme(),
		variant: variant,
	}
}

// Color overrides the default Color method to return colors for the forced variant.
func (f ForcedVariantTheme) Color(name fyne.ThemeColorName, variant fyne.ThemeVariant) color.Color {
	return f.Theme.Color(name, f.variant)
}

// Variant returns the forced theme variant.
func (f ForcedVariantTheme) Variant() fyne.ThemeVariant {
	return f.variant
}

// themeNameForTheme maps the app's current theme to "Light", "Dark" or
// "System". Only an explicit ForcedVariantTheme counts as Light/Dark;
// the default theme follows the OS and reports "System" regardless of
// the variant it currently resolves to.
func themeNameForTheme(current fyne.Theme) string {
	if forced, ok := current.(ForcedVariantTheme); ok {
		switch forced.Variant() {
		case theme.VariantLight:
			return "Light"
		case theme.VariantDark:
			return "Dark"
		}
	}
	return "System"
}

// Toolbar provides action buttons.
type Toolbar struct {
	window  fyne.Window
	app     fyne.App
	manager *clipboard.Manager
	list    *HistoryList

	container      *fyne.Container
	bulkRow        *fyne.Container
	favoritesBtn   *widget.Button
	pauseBtn       *widget.Button
	selectModeBtn   *widget.Button
	bulkDeleteBtn  *widget.Button
	bulkPinBtn     *widget.Button
	bulkUnpinBtn   *widget.Button
	bulkSelectAll  *widget.Button
	bulkClearSel   *widget.Button
	themeBtn       *widget.Button
	themeMenu      *fyne.Menu
	sortBtn        *widget.Button
	dateFilterBtn  *widget.Button

	// onQuickPanel, if set, opens the quick panel (set by MainWindow).
	onQuickPanel func()
	// onSettingsApply, if set, persists settings to config (app
	// layer). The toolbar still applies live effects itself.
	onSettingsApply func(SettingsValues) error

	// onThemeChanged, if set, is called with "Light"/"Dark"/"System"
	// whenever the user picks a theme, so the app layer can persist
	// the choice to config (B7). Set via MainWindow.SetThemeChangeHandler.
	onThemeChanged func(themeName string)
}

// NewToolbar creates a new toolbar.
func NewToolbar(window fyne.Window, app fyne.App, manager *clipboard.Manager, list *HistoryList) *Toolbar {
	return &Toolbar{
		window:  window,
		app:     app,
		manager: manager,
		list:    list,
	}
}

// Build creates the toolbar widget.
//
// One primary row with the everyday actions (Copy, Pin, Delete,
// Pinned Only, Pause, Quick Panel, Select, More) plus a bulk row
// that appears in selection mode (U1). Everything else lives behind
// the "More" menu instead of two further grid rows of buttons whose
// labels truncated at the default window size.
//
// Both rows use an equal-width grid layout: every button gets the
// same cell width and height and the row spans the full window
// width. (An HBox left-packed the buttons at their natural widths,
// leaving a ragged row with dead space trailing at wide window
// sizes.)
func (t *Toolbar) Build() fyne.CanvasObject {
	copyBtn := widget.NewButtonWithIcon("Copy", theme.ContentCopyIcon(), t.onCopy)
	pinBtn := widget.NewButtonWithIcon("Pin", theme.ConfirmIcon(), t.onPin)
	deleteBtn := widget.NewButtonWithIcon("Delete", theme.DeleteIcon(), t.onDelete)
	t.favoritesBtn = widget.NewButtonWithIcon("Pinned Only", theme.RadioButtonIcon(), t.onFavorites)
	t.pauseBtn = widget.NewButtonWithIcon("Pause", theme.MediaPauseIcon(), t.onPause)
	quickBtn := widget.NewButtonWithIcon("Quick Panel", theme.SearchIcon(), func() {
		if t.onQuickPanel != nil {
			t.onQuickPanel()
		}
	})
	t.selectModeBtn = widget.NewButtonWithIcon("Select", theme.CheckButtonIcon(), t.onToggleSelectMode)
	moreBtn := widget.NewButtonWithIcon("More", theme.MenuIcon(), t.onMoreClicked)

	// Kept for state display helpers; not in the primary row (U1).
	t.themeBtn = widget.NewButtonWithIcon("Theme", theme.ColorPaletteIcon(), t.onThemeButtonClicked)
	t.createThemeMenu()
	t.sortBtn = widget.NewButtonWithIcon("Sort by Date", theme.CalendarIcon(), t.onToggleSortDate)
	t.dateFilterBtn = widget.NewButtonWithIcon("Filter by Date", theme.CalendarIcon(), t.onFilterByDate)

	t.bulkSelectAll = widget.NewButtonWithIcon("All", theme.MenuIcon(), t.onSelectAll)
	t.bulkClearSel = widget.NewButtonWithIcon("None", theme.CancelIcon(), t.onClearSelection)
	t.bulkPinBtn = widget.NewButtonWithIcon("Pin", theme.ConfirmIcon(), t.onBulkPin)
	t.bulkUnpinBtn = widget.NewButtonWithIcon("Unpin", theme.RadioButtonIcon(), t.onBulkUnpin)
	t.bulkDeleteBtn = widget.NewButtonWithIcon("Delete", theme.DeleteIcon(), t.onBulkDelete)
	t.bulkSelectAll.Hide()
	t.bulkClearSel.Hide()
	t.bulkPinBtn.Hide()
	t.bulkUnpinBtn.Hide()
	t.bulkDeleteBtn.Hide()

	row1 := container.NewGridWithColumns(8,
		withTooltip(copyBtn, "Copy selected item (Enter)"),
		withTooltip(pinBtn, "Pin or unpin the selected item"),
		withTooltip(deleteBtn, "Delete the selected item (Del)"),
		withTooltip(t.favoritesBtn, "Show pinned items only"),
		withTooltip(t.pauseBtn, "Pause or resume monitoring"),
		withTooltip(quickBtn, "Quick Paste panel (F1)"),
		withTooltip(t.selectModeBtn, "Multi-select mode"),
		withTooltip(moreBtn, "More actions"),
	)
	// The bulk row is hidden as a whole outside selection mode
	// (SetSelectionModeActive toggles it), so the grid never has to
	// lay out hidden buttons.
	t.bulkRow = container.NewGridWithColumns(5,
		t.bulkSelectAll, t.bulkClearSel, t.bulkPinBtn, t.bulkUnpinBtn, t.bulkDeleteBtn)
	t.bulkRow.Hide()
	row2 := t.bulkRow

	t.container = container.NewVBox(row1, row2)
	t.refreshToggleLabels()
	return t.container
}

// SetQuickPanelHandler registers the quick-panel opener (U1).
func (t *Toolbar) SetQuickPanelHandler(fn func()) {
	t.onQuickPanel = fn
}

// onMoreClicked shows the overflow menu (U1). Built fresh each time
// so state labels (sort/date/theme) are current.
func (t *Toolbar) onMoreClicked() {
	if t.window == nil {
		return
	}
	sortLabel := "Sort by Date: Off"
	if t.manager.IsSortByDate() {
		sortLabel = "Sort by Date: On"
	}
	filterLabel := "Filter by Date: Off"
	if t.manager.IsDateFilterActive() {
		filterLabel = "Filter by Date: On"
	}
	themeLabel := "Theme"
	if t.app != nil && t.app.Settings() != nil {
		themeLabel = "Theme: " + themeNameForTheme(t.app.Settings().Theme())
	}

	menu := fyne.NewMenu("",
		fyne.NewMenuItem("Export selected item", t.onExport),
		fyne.NewMenuItem("Backup", t.onBackup),
		fyne.NewMenuItem("Restore", t.onRestore),
		fyne.NewMenuItem("Snippets", t.onSnippets),
		fyne.NewMenuItemSeparator(),
		fyne.NewMenuItem(sortLabel, t.onToggleSortDate),
		fyne.NewMenuItem(filterLabel, t.onFilterByDate),
		fyne.NewMenuItem(themeLabel, t.onThemeButtonClicked),
		fyne.NewMenuItemSeparator(),
		fyne.NewMenuItem("Settings", t.onSettings),
		fyne.NewMenuItem("Refresh", t.onRefresh),
		fyne.NewMenuItem("Clear history (unpinned)", t.onClear),
	)

	popup := widget.NewPopUpMenu(menu, t.window.Canvas())
	popup.Resize(popup.MinSize())
	winSize := t.window.Canvas().Size()
	menuSize := popup.MinSize()
	popup.ShowAtPosition(fyne.NewPos(
		(winSize.Width-menuSize.Width)/2,
		(winSize.Height-menuSize.Height)/2,
	))
}

func (t *Toolbar) refreshToggleLabels() {
	if t.favoritesBtn != nil {
		// Stable label (U1): state is conveyed by icon + importance,
		// not by relabelling the button and reflowing the toolbar.
		t.favoritesBtn.SetText("Pinned Only")
		if t.manager.IsPinnedOnly() {
			t.favoritesBtn.SetIcon(theme.ConfirmIcon())
			t.favoritesBtn.Importance = widget.HighImportance
		} else {
			t.favoritesBtn.SetIcon(theme.RadioButtonIcon())
			t.favoritesBtn.Importance = widget.LowImportance
		}
		t.favoritesBtn.Refresh()
	}
	if t.pauseBtn != nil {
		if t.manager.IsMonitoringPaused() {
			t.pauseBtn.SetText("Resume")
			t.pauseBtn.SetIcon(theme.MediaPlayIcon())
		} else {
			t.pauseBtn.SetText("Pause")
			t.pauseBtn.SetIcon(theme.MediaPauseIcon())
		}
	}
}

// Refresh updates dynamic toolbar labels.
func (t *Toolbar) Refresh() {
	t.refreshToggleLabels()
	t.updateSortButton()
	t.updateDateFilterButton()
	t.updateThemeButton()
}

// updateDateFilterButton updates the date filter button appearance based on current state
func (t *Toolbar) updateDateFilterButton() {
	if t.dateFilterBtn == nil {
		return
	}

	t.dateFilterBtn.SetText("Filter by Date")
	if t.manager.IsDateFilterActive() {
		t.dateFilterBtn.Importance = widget.HighImportance
	} else {
		t.dateFilterBtn.Importance = widget.LowImportance
	}
	t.dateFilterBtn.Refresh()
}

// updateSortButton updates the sort button appearance based on current state
func (t *Toolbar) updateSortButton() {
	if t.sortBtn == nil {
		return
	}

	t.sortBtn.SetText("Sort by Date")
	if t.manager.IsSortByDate() {
		t.sortBtn.Importance = widget.HighImportance
	} else {
		t.sortBtn.Importance = widget.LowImportance
	}
	t.sortBtn.Refresh()
}

// updateThemeButton updates the theme button text and icon based on current theme
func (t *Toolbar) updateThemeButton() {
	if t.app == nil {
		return
	}

	settings := t.app.Settings()
	if settings == nil {
		return
	}

	selected := themeNameForTheme(settings.Theme())

	if t.themeBtn != nil {
		t.themeBtn.SetText(selected)
		t.updateThemeButtonIcon(selected)
	}
}

// createThemeMenu creates the theme selection menu with icons
func (t *Toolbar) createThemeMenu() {
		if t.window == nil {
		return
	}

	// Create menu items - use available icons
	systemItem := fyne.NewMenuItem("System (Follow OS)", func() { t.setTheme("System") })
	systemItem.Icon = theme.ComputerIcon()

	darkItem := fyne.NewMenuItem("Dark", func() { t.setTheme("Dark") })
	darkItem.Icon = theme.VisibilityIcon()

	lightItem := fyne.NewMenuItem("Light", func() { t.setTheme("Light") })
	lightItem.Icon = theme.ColorPaletteIcon()

	t.themeMenu = fyne.NewMenu("", systemItem, darkItem, lightItem)
}

// onThemeButtonClicked shows the theme popup menu
func (t *Toolbar) onThemeButtonClicked() {
	if t.themeMenu != nil && t.window != nil {
		// Create a popup menu
		popup := widget.NewPopUpMenu(t.themeMenu, t.window.Canvas())

		// Position popup at center of window
		windowSize := t.window.Canvas().Size()
		menuSize := popup.MinSize()
		centerPos := fyne.NewPos(
			(windowSize.Width-menuSize.Width)/2,
			(windowSize.Height-menuSize.Height)/2,
		)
		popup.ShowAtPosition(centerPos)
	}
}

// setTheme sets the application theme
func (t *Toolbar) setTheme(themeName string) {
	if t.app == nil {
		return
	}

	settings := t.app.Settings()
	if settings == nil {
		return
	}

	switch themeName {
	case "Light":
		settings.SetTheme(NewForcedVariantTheme(theme.VariantLight))
		ShowNotification(t.app, "Theme set to Light")
	case "Dark":
		settings.SetTheme(NewForcedVariantTheme(theme.VariantDark))
		ShowNotification(t.app, "Theme set to Dark")
	case "System":
		// Reset to default theme to follow system preference
		settings.SetTheme(theme.DefaultTheme())
		ShowNotification(t.app, "Theme set to System (follows OS)")
	default:
		return
	}

	// Persist the choice (via the app layer) so it survives restart (B7).
	if t.onThemeChanged != nil {
		t.onThemeChanged(themeName)
	}

	// Update button appearance
	t.updateThemeButtonIcon(themeName)
	if t.themeBtn != nil {
		t.themeBtn.SetText(themeName)
	}
}

// updateThemeButtonIcon updates the theme button icon based on current selection
func (t *Toolbar) updateThemeButtonIcon(themeName string) {
	if t.themeBtn == nil {
		return
	}

	var icon fyne.Resource
	switch themeName {
	case "Light":
		icon = theme.ColorPaletteIcon()
	case "Dark":
		icon = theme.VisibilityIcon()
	default:
		icon = theme.ComputerIcon()
	}

	t.themeBtn.SetIcon(icon)
}



// SetSelectionModeActive updates the toolbar UI based on selection mode state
func (t *Toolbar) SetSelectionModeActive(active bool) {
	if active {
		t.selectModeBtn.SetText("Cancel")
		t.bulkSelectAll.Show()
		t.bulkClearSel.Show()
		t.bulkPinBtn.Show()
		t.bulkUnpinBtn.Show()
		t.bulkDeleteBtn.Show()
		if t.bulkRow != nil {
			t.bulkRow.Show()
		}
	} else {
		t.selectModeBtn.SetText("Select")
		t.bulkSelectAll.Hide()
		t.bulkClearSel.Hide()
		t.bulkPinBtn.Hide()
		t.bulkUnpinBtn.Hide()
		t.bulkDeleteBtn.Hide()
		if t.bulkRow != nil {
			t.bulkRow.Hide()
		}
	}
}

// onCopy handles copy button.
func (t *Toolbar) onCopy() {
	index := t.manager.GetSelectedIndex()
	if index < 0 {
		ShowNotification(t.app, "No item selected!")
		return
	}

	if err := t.manager.CopyToClipboard(index); err != nil {
		ShowNotification(t.app, fmt.Sprintf("Copy failed: %v", err))
		return
	}

	ShowNotification(t.app, "Copied to clipboard!")
}

// onPin handles pin button.
func (t *Toolbar) onPin() {
	index := t.manager.GetSelectedIndex()
	if index < 0 {
		ShowNotification(t.app, "No item selected!")
		return
	}

	item, ok := t.manager.GetItem(index)
	if !ok {
		ShowNotification(t.app, "Failed to get item!")
		return
	}

	currentlyPinned := item.Pinned

	// Use FindIndexByID to get the current index to avoid stale index issues
	currentIndex := t.manager.FindIndexByID(item.ID)
	if currentIndex < 0 {
		ShowNotification(t.app, "Item not found!")
		return
	}

	if t.manager.TogglePin(currentIndex) {
		t.manager.SaveHistory()
		if currentlyPinned {
			ShowNotification(t.app, "Item unpinned!")
		} else {
			ShowNotification(t.app, "Item pinned!")
		}
		if t.list != nil {
			t.list.Refresh()
		}
	} else {
		ShowNotification(t.app, "Failed to toggle pin!")
	}
}

func (t *Toolbar) onFavorites() {
	enabled := t.manager.TogglePinnedOnly()
	if t.list != nil {
		t.list.UnselectAll()
		t.list.Refresh()
	}
	t.refreshToggleLabels()
	if enabled {
		ShowNotification(t.app, "Showing pinned items only")
	} else {
		ShowNotification(t.app, "Showing all items")
	}
}

func (t *Toolbar) onToggleSortDate() {
	t.manager.ToggleSortByDate()
	if t.list != nil {
		t.list.UnselectAll()
		t.list.Refresh()
	}
	t.updateSortButton()
	if t.manager.IsSortByDate() {
		ShowNotification(t.app, "Sorted by calendar date")
	} else {
		ShowNotification(t.app, "Default order restored")
	}
}

func (t *Toolbar) onFilterByDate() {
	if t.window == nil {
		return
	}

	from, to, _ := t.manager.GetDateFilter()
	fromEntry := widget.NewEntry()
	toEntry := widget.NewEntry()
	fromEntry.SetPlaceHolder("YYYY-MM-DD")
	toEntry.SetPlaceHolder("YYYY-MM-DD")
	if !from.IsZero() {
		fromEntry.SetText(from.Format("2006-01-02"))
	}
	if !to.IsZero() {
		toEntry.SetText(to.Format("2006-01-02"))
	}

	errLabel := widget.NewLabel("")
	errLabel.Hide()

	applyBtn := widget.NewButton("Apply", func() {
		from, to, err := parseDateRange(fromEntry.Text, toEntry.Text)
		if err != nil {
			// Previously a parse error silently cleared the filter
			// and reported "Date filter cleared". Surface it instead.
			errLabel.SetText("Invalid date — please use YYYY-MM-DD")
			errLabel.Show()
			ShowNotification(t.app, "Invalid date format (expected YYYY-MM-DD)")
			return
		}
		errLabel.Hide()
		if from.IsZero() && to.IsZero() {
			t.manager.ClearDateFilter()
			ShowNotification(t.app, "Date filter cleared")
		} else {
			t.manager.SetDateFilter(from, to)
			ShowNotification(t.app, fmt.Sprintf("Filtering %s to %s", from.Format("2006-01-02"), to.Format("2006-01-02")))
		}
		if t.list != nil {
			t.list.UnselectAll()
			t.list.Refresh()
		}
		t.updateDateFilterButton()
	})

	clearBtn := widget.NewButton("Clear", func() {
		t.manager.ClearDateFilter()
		fromEntry.SetText("")
		toEntry.SetText("")
		if t.list != nil {
			t.list.UnselectAll()
			t.list.Refresh()
		}
		t.updateDateFilterButton()
		ShowNotification(t.app, "Date filter cleared")
	})

	fromRow := container.NewGridWithColumns(2, widget.NewLabel("From:"), fromEntry)
	toRow := container.NewGridWithColumns(2, widget.NewLabel("To:"), toEntry)
	buttons := container.NewHBox(applyBtn, clearBtn)
	content := container.NewVBox(
		widget.NewLabel("Enter dates as YYYY-MM-DD"),
		errLabel,
		fromRow,
		toRow,
		buttons,
	)

	dialog.ShowCustom("Filter by Date Range", "Close", content, t.window)
	t.updateDateFilterButton()
}

// parseDateRange parses the YYYY-MM-DD from/to entries. An empty entry
// yields a zero time (open-ended bound); a malformed entry is an error
// so the caller can tell the user instead of silently clearing the
// filter.
func parseDateRange(fromText, toText string) (time.Time, time.Time, error) {
	var from, to time.Time
	var err error
	if fromText != "" {
		from, err = time.Parse("2006-01-02", fromText)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid from date %q: %w", fromText, err)
		}
	}
	if toText != "" {
		to, err = time.Parse("2006-01-02", toText)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid to date %q: %w", toText, err)
		}
	}
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		return time.Time{}, time.Time{}, fmt.Errorf("from date %s is after to date %s", from.Format("2006-01-02"), to.Format("2006-01-02"))
	}
	return from, to, nil
}

func (t *Toolbar) onPause() {
	// B2: both branches previously paused for 5 minutes, so once
	// paused the "Resume" button could never actually resume.
	if t.manager.IsMonitoringPaused() {
		t.manager.ResumeMonitoring()
		ShowNotification(t.app, "Clipboard monitoring resumed")
	} else {
		t.manager.PauseMonitoringDefault()
		ShowNotification(t.app, "Clipboard monitoring paused (see status bar for remaining time)")
	}
	t.refreshToggleLabels()
}

// onDelete handles delete button.
func (t *Toolbar) onDelete() {
	index := t.manager.GetSelectedIndex()
	if index < 0 {
		ShowNotification(t.app, "No item selected!")
		return
	}

	if err := t.manager.Delete(index); err != nil {
		ShowNotification(t.app, err.Error())
		return
	}

	t.manager.SaveHistory()
	if t.list != nil {
		t.list.UnselectAll()
		t.list.Refresh()
	}
	ShowNotification(t.app, "Item deleted")
	ShowUndoButton()
}

// onClear handles clear button.
func (t *Toolbar) onClear() {
	dialog.ShowConfirm(
		"Clear History",
		"Are you sure you want to clear all unpinned items?",
		func(confirmed bool) {
			if !confirmed {
				return
			}

			t.manager.ClearUnpinned()
			t.manager.SaveHistory()
			if t.list != nil {
				t.list.UnselectAll()
				t.list.Refresh()
			}
			ShowNotification(t.app, "History cleared")
			ShowUndoButton()
		},
		t.window,
	)
}

// onToggleSelectMode toggles multi-select mode
func (t *Toolbar) onToggleSelectMode() {
	if t.list == nil {
		return
	}

	currentMode := t.list.IsSelectionMode()
	newMode := !currentMode
	t.list.SetSelectionMode(newMode)

	if newMode {
		ShowNotification(t.app, "Selection mode enabled - click items to select")
	} else {
		ShowNotification(t.app, "Selection mode disabled")
	}

	t.SetSelectionModeActive(newMode)
	t.list.Refresh()
}

// onSelectAll selects all visible items
func (t *Toolbar) onSelectAll() {
	if t.list == nil {
		return
	}
	t.list.SelectAll()
	count := t.list.GetSelectedCount()
	ShowNotification(t.app, fmt.Sprintf("%d items selected", count))
}

// onClearSelection clears the current selection
func (t *Toolbar) onClearSelection() {
	if t.list == nil {
		return
	}
	t.list.ClearSelection()
	ShowNotification(t.app, "Selection cleared")
}

// onBulkPin pins all selected items
func (t *Toolbar) onBulkPin() {
	if t.list == nil {
		return
	}

	ids := t.list.GetSelectedIDs()
	if len(ids) == 0 {
		ShowNotification(t.app, "No items selected!")
		return
	}

	count := t.manager.BulkPin(ids)
	t.manager.SaveHistory()
	t.list.ClearSelection()
	t.list.Refresh()
	ShowNotification(t.app, fmt.Sprintf("%d items pinned", count))
}

// onBulkUnpin unpins all selected items
func (t *Toolbar) onBulkUnpin() {
	if t.list == nil {
		return
	}

	ids := t.list.GetSelectedIDs()
	if len(ids) == 0 {
		ShowNotification(t.app, "No items selected!")
		return
	}

	count := t.manager.BulkUnpin(ids)
	t.manager.SaveHistory()
	t.list.ClearSelection()
	t.list.Refresh()
	ShowNotification(t.app, fmt.Sprintf("%d items unpinned", count))
}

// onBulkDelete deletes all selected items
func (t *Toolbar) onBulkDelete() {
	if t.list == nil {
		return
	}

	ids := t.list.GetSelectedIDs()
	if len(ids) == 0 {
		ShowNotification(t.app, "No items selected!")
		return
	}

	dialog.ShowConfirm(
		"Delete Selected Items",
		fmt.Sprintf("Are you sure you want to delete %d selected items? (Pinned items will be skipped)", len(ids)),
		func(confirmed bool) {
			if !confirmed {
				return
			}

			count := t.manager.BulkDelete(ids)
			t.manager.SaveHistory()
			t.list.ClearSelection()
			t.list.Refresh()
			ShowNotification(t.app, fmt.Sprintf("%d items deleted", count))
			ShowUndoButton()
		},
		t.window,
	)
}

// onSnippets opens snippets management dialog (U8): in-place list
// refresh (previously delete recursed into a fresh dialog, stacking
// windows), Edit support, and a multi-line content editor.
func (t *Toolbar) onSnippets() {
	var selectedIndex = -1
	snippets := t.manager.GetSnippets()

	infoLabel := widget.NewLabel("Snippets - Manage your text templates")
	infoLabel.Alignment = fyne.TextAlignCenter

	varLabel := widget.NewLabel("Variables: {{date}} {{time}} {{datetime}} {{clipboard}} {{year}} {{month}} {{day}}")
	varLabel.Alignment = fyne.TextAlignCenter
	varLabel.Wrapping = fyne.TextWrapWord
	varLabel.TextStyle.Italic = true

	previewTitle := widget.NewLabel("")
	previewTitle.TextStyle.Bold = true
	previewContent := widget.NewLabel("")
	previewContent.Wrapping = fyne.TextWrapWord
	previewCard := widget.NewCard("", "", container.NewVBox(previewTitle, previewContent))

	list := widget.NewList(
		func() int { return len(snippets) },
		func() fyne.CanvasObject {
			return widget.NewLabel("")
		},
		func(id widget.ListItemID, item fyne.CanvasObject) {
			if id < len(snippets) {
				s := snippets[id]
				title := s.Title
				if s.Abbreviation != "" {
					title = title + " (" + s.Abbreviation + ")"
				}
				if s.IsSystem {
					title = title + " [System]"
				}
				item.(*widget.Label).SetText(title)
			}
		},
	)

	reload := func() {
		snippets = t.manager.GetSnippets()
		selectedIndex = -1
		previewTitle.SetText("")
		previewContent.SetText("")
		list.Refresh()
	}

	list.OnSelected = func(id widget.ListItemID) {
		selectedIndex = int(id)
		if id >= 0 && id < len(snippets) {
			s := snippets[id]
			titleText := s.Title
			if s.Abbreviation != "" {
				titleText = s.Title + " (" + s.Abbreviation + ")"
			}
			previewTitle.SetText(titleText)
			clipboardContent := ""
			if fyne.CurrentApp() != nil && fyne.CurrentApp().Clipboard() != nil {
				clipboardContent = fyne.CurrentApp().Clipboard().Content()
			}
			previewContent.SetText(t.manager.ExpandSnippetWithClipboard(s.Content, clipboardContent))
		}
	}

	useBtn := widget.NewButton("Use", func() {
		if selectedIndex < 0 || selectedIndex >= len(snippets) {
			ShowNotification(t.app, "No snippet selected!")
			return
		}
		s := snippets[selectedIndex]
		clipboardContent := ""
		if fyne.CurrentApp() != nil && fyne.CurrentApp().Clipboard() != nil {
			clipboardContent = fyne.CurrentApp().Clipboard().Content()
		}
		expanded := t.manager.ExpandSnippetWithClipboard(s.Content, clipboardContent)
		// Via the manager (U6): programmatic-copy suppression applies.
		if err := t.manager.CopyTextToClipboard(expanded); err != nil {
			ShowNotification(t.app, fmt.Sprintf("Copy failed: %v", err))
			return
		}
		ShowNotification(t.app, "Snippet copied to clipboard!")
	})

	addBtn := widget.NewButton("Add", func() {
		t.showSnippetEditor(nil, reload)
	})

	editBtn := widget.NewButton("Edit", func() {
		if selectedIndex < 0 || selectedIndex >= len(snippets) {
			ShowNotification(t.app, "No snippet selected!")
			return
		}
		s := snippets[selectedIndex]
		if s.IsSystem {
			ShowNotification(t.app, "System snippets cannot be edited!")
			return
		}
		existing := s
		t.showSnippetEditor(&existing, reload)
	})

	deleteBtn := widget.NewButton("Delete", func() {
		if selectedIndex < 0 || selectedIndex >= len(snippets) {
			ShowNotification(t.app, "No snippet selected!")
			return
		}
		s := snippets[selectedIndex]

		if s.IsSystem {
			ShowNotification(t.app, "Cannot delete system snippet!")
			return
		}

		dialog.ShowConfirm("Delete Snippet", "Are you sure you want to delete \""+s.Title+"\"?", func(confirmed bool) {
			if !confirmed {
				return
			}
			if err := t.manager.DeleteSnippet(s.ID); err != nil {
				ShowNotification(t.app, "Failed to delete snippet!")
				return
			}
			ShowNotification(t.app, "Snippet deleted!")
			reload()
		}, t.window)
	})

	buttonBox := container.NewHBox(useBtn, addBtn, editBtn, deleteBtn)

	content := container.NewVBox(
		infoLabel,
		varLabel,
		widget.NewSeparator(),
		container.NewMax(list),
		widget.NewSeparator(),
		previewCard,
		buttonBox,
	)

	dialog.ShowCustom("Snippets", "Close", content, t.window)
}

// showSnippetEditor adds (existing == nil) or edits a snippet in a
// dialog with a multi-line content entry (U8), then calls onSaved so
// the parent list refreshes in place.
func (t *Toolbar) showSnippetEditor(existing *clipboard.Snippet, onSaved func()) {
	titleEntry := widget.NewEntry()
	titleEntry.PlaceHolder = "Snippet title (e.g., Email Signature)"

	// Multi-line content editor (U8): previously a single-line entry.
	contentEntry := widget.NewMultiLineEntry()
	contentEntry.PlaceHolder = "Snippet content - Use variables like {{date}}, {{clipboard}}, etc."
	contentEntry.Resize(fyne.NewSize(420, 140))

	abbrEntry := widget.NewEntry()
	abbrEntry.PlaceHolder = "Short abbreviation (optional, e.g., sig)"

	categoryEntry := widget.NewEntry()
	categoryEntry.PlaceHolder = "Category (optional, e.g., General)"

	dialogTitle := "Add Snippet"
	if existing != nil {
		dialogTitle = "Edit Snippet"
		titleEntry.SetText(existing.Title)
		contentEntry.SetText(existing.Content)
		abbrEntry.SetText(existing.Abbreviation)
		categoryEntry.SetText(existing.Category)
	}

	form := container.NewVBox(
		widget.NewLabel("Title:"),
		titleEntry,
		widget.NewLabel("Abbreviation:"),
		abbrEntry,
		widget.NewLabel("Category:"),
		categoryEntry,
		widget.NewLabel("Content:"),
		contentEntry,
	)

	dialog.ShowCustomConfirm(dialogTitle, "Save", "Cancel", form, func(confirmed bool) {
		if !confirmed {
			return
		}

		if strings.TrimSpace(titleEntry.Text) == "" {
			ShowNotification(t.app, "Title is required!")
			return
		}
		if strings.TrimSpace(contentEntry.Text) == "" {
			ShowNotification(t.app, "Content is required!")
			return
		}

		if existing != nil {
			updated := *existing
			updated.Title = titleEntry.Text
			updated.Content = contentEntry.Text
			updated.Abbreviation = abbrEntry.Text
			updated.Category = categoryEntry.Text
			if err := t.manager.UpdateSnippet(updated); err != nil {
				ShowNotification(t.app, "Failed to save snippet!")
				return
			}
			ShowNotification(t.app, "Snippet updated!")
		} else {
			snippet := clipboard.Snippet{
				Title:        titleEntry.Text,
				Content:      contentEntry.Text,
				Abbreviation: abbrEntry.Text,
				Category:     categoryEntry.Text,
			}
			if err := t.manager.AddSnippet(snippet); err != nil {
				ShowNotification(t.app, "Failed to save snippet!")
				return
			}
			ShowNotification(t.app, "Snippet saved!")
		}
		if onSaved != nil {
			onSaved()
		}
	}, t.window)
}

// onSettings opens the real settings dialog (U8), bound to the
// persisted config: theme, start-minimised, notifications, monitor
// interval, pause duration and the history limit. Values persist via
// the app-layer handler (if registered) and apply live immediately.
func (t *Toolbar) onSettings() {
	// Current values: app-layer provider wins, manager/toolbar
	// state fills the gaps (older installs / tests).
	vals := SettingsValues{
		Theme:               themeNameForTheme(theme.DefaultTheme()),
		MaxHistory:          t.manager.GetMaxHistory(),
		MonitoringIntervalMS: 500,
		PauseSeconds:        int(t.manager.GetPauseDuration().Seconds()),
		EnableNotifications: true,
		AutoSaveSeconds:     5,
		GlobalHotkey:        true,
	}
	if t.app != nil && t.app.Settings() != nil {
		vals.Theme = themeNameForTheme(t.app.Settings().Theme())
	}
	if settingsProvider != nil {
		if provided, ok := settingsProvider(); ok {
			vals = provided
		}
	}

	// Theme
	themeRadio := widget.NewRadioGroup([]string{"System", "Dark", "Light"}, nil)
	themeRadio.SetSelected(vals.Theme)

	// Max history (presets + the actual current value, B10)
	options := []string{"100", "500", "1000"}
	current := strconv.Itoa(vals.MaxHistory)
	found := false
	for _, o := range options {
		if o == current {
			found = true
			break
		}
	}
	if !found {
		options = append(options, current)
	}
	historyRadio := widget.NewRadioGroup(options, nil)
	historyRadio.SetSelected(current)

	startMinChk := widget.NewCheck("Start minimized (tray only)", nil)
	startMinChk.SetChecked(vals.StartMinimized)

	notifChk := widget.NewCheck("Show OS notifications for background events", nil)
	notifChk.SetChecked(vals.EnableNotifications)

	intervalEntry := widget.NewEntry()
	intervalEntry.SetText(strconv.Itoa(vals.MonitoringIntervalMS))

	pauseEntry := widget.NewEntry()
	pauseEntry.SetText(strconv.Itoa(vals.PauseSeconds))

	autoSaveEntry := widget.NewEntry()
	autoSaveEntry.SetText(strconv.Itoa(vals.AutoSaveSeconds))

	hotkeyChk := widget.NewCheck("Global hotkey Ctrl+Shift+V — Quick Panel from any app", nil)
	hotkeyChk.SetChecked(vals.GlobalHotkey)

	errLabel := widget.NewLabel("")
	errLabel.Hide()

	form := container.NewVBox(
		widget.NewLabel("Theme"),
		themeRadio,
		widget.NewSeparator(),
		widget.NewLabel("Maximum unpinned history items"),
		historyRadio,
		widget.NewSeparator(),
		startMinChk,
		notifChk,
		widget.NewLabel("Clip monitoring interval (milliseconds, 100–10000)"),
		intervalEntry,
		widget.NewLabel("Pause duration when pausing (seconds, 1–86400)"),
		pauseEntry,
		widget.NewLabel("Auto-save delay (seconds, 1–300)"),
		autoSaveEntry,
		hotkeyChk,
		errLabel,
	)

	dialog.ShowCustomConfirm("Settings", "Save", "Cancel", form, func(confirmed bool) {
		if !confirmed {
			return
		}

		limit, err := strconv.Atoi(historyRadio.Selected)
		if err != nil || limit <= 0 {
			errLabel.SetText("Invalid history limit")
			errLabel.Show()
			return
		}
		intervalMS, err := strconv.Atoi(strings.TrimSpace(intervalEntry.Text))
		if err != nil || intervalMS < 100 || intervalMS > 10000 {
			errLabel.SetText("Monitoring interval must be 100–10000 ms")
			errLabel.Show()
			return
		}
		pauseSecs, err := strconv.Atoi(strings.TrimSpace(pauseEntry.Text))
		if err != nil || pauseSecs < 1 || pauseSecs > 86400 {
			errLabel.SetText("Pause duration must be 1–86400 seconds")
			errLabel.Show()
			return
		}
		autoSecs, err := strconv.Atoi(strings.TrimSpace(autoSaveEntry.Text))
		if err != nil || autoSecs < 1 || autoSecs > 300 {
			errLabel.SetText("Auto-save delay must be 1–300 seconds")
			errLabel.Show()
			return
		}

		newVals := SettingsValues{
			Theme:                themeRadio.Selected,
			StartMinimized:       startMinChk.Checked,
			EnableNotifications:  notifChk.Checked,
			MonitoringIntervalMS: intervalMS,
			PauseSeconds:         pauseSecs,
			MaxHistory:           limit,
			AutoSaveSeconds:      autoSecs,
			GlobalHotkey:         hotkeyChk.Checked,
		}
		if newVals.Theme == "" {
			newVals.Theme = vals.Theme
		}

		// Persist first (app layer); abort visibly on failure.
		if t.onSettingsApply != nil {
			if err := t.onSettingsApply(newVals); err != nil {
				errLabel.SetText(fmt.Sprintf("Could not save settings: %v", err))
				errLabel.Show()
				return
			}
		}

		// Apply live.
		if !t.manager.SetMaxHistory(limit) {
			errLabel.SetText("Invalid history limit")
			errLabel.Show()
			return
		}
		t.manager.SetMonitorInterval(time.Duration(intervalMS) * time.Millisecond)
		t.manager.SetPauseDuration(time.Duration(pauseSecs) * time.Second)
		t.manager.SetAutoSaveInterval(time.Duration(autoSecs) * time.Second)
		SetNotificationsEnabled(notifChk.Checked)
		if newVals.Theme != vals.Theme {
			t.setTheme(newVals.Theme)
		} else {
			t.updateThemeButton()
		}

		ShowNotification(t.app, "Settings saved")
	}, t.window)
}

func (t *Toolbar) onExport() {
	item, ok := t.manager.GetSelected()
	if !ok {
		ShowNotification(t.app, "No item selected!")
		return
	}

	switch item.Type {
	case clipboard.TypeText:
		t.exportText(item)
	case clipboard.TypeImage:
		t.exportImage(item)
	default:
		ShowNotification(t.app, "Unsupported item type")
	}
}

func (t *Toolbar) exportText(item clipboard.Item) {
	suggested := fmt.Sprintf("clipboard_%s.txt", time.Now().Format("20060102_150405"))
	fileSaveDialog := dialog.NewFileSave(func(writer fyne.URIWriteCloser, err error) {
		if err != nil || writer == nil {
			return
		}
		defer writer.Close()

		if _, err := writer.Write([]byte(item.Content)); err != nil {
			ShowNotification(t.app, fmt.Sprintf("Export failed: %v", err))
			return
		}
		ShowNotification(t.app, "Text exported")
	}, t.window)
	fileSaveDialog.SetFileName(suggested)
	fileSaveDialog.Show()
}

func (t *Toolbar) exportImage(item clipboard.Item) {
	ShowImageFormatDialog(t.window, func(selectedFormat string, err error) {
		if err != nil {
			return
		}

		defaultExtension := ".png"
		if selectedFormat == "jpeg" {
			defaultExtension = ".jpeg"
		}
		suggestedFilename := fmt.Sprintf("image_%s%s", time.Now().Format("20060102_150405"), defaultExtension)

		fileSaveDialog := dialog.NewFileSave(func(writer fyne.URIWriteCloser, err error) {
			if err != nil || writer == nil {
				return
			}
			defer writer.Close()

			filename := writer.URI().Path()
			if !strings.HasSuffix(strings.ToLower(filename), ".png") &&
				!strings.HasSuffix(strings.ToLower(filename), ".jpg") &&
				!strings.HasSuffix(strings.ToLower(filename), ".jpeg") {
				filename += defaultExtension
			}

			formatToSave := selectedFormat
			ext := strings.ToLower(filepath.Ext(filename))
			switch ext {
			case ".jpg", ".jpeg":
				formatToSave = "jpeg"
			case ".png":
				formatToSave = "png"
			}

			if err := SaveImage(t.manager, item, filename, formatToSave); err != nil {
				ShowNotification(t.app, fmt.Sprintf("Export failed: %v", err))
				return
			}
			ShowNotification(t.app, fmt.Sprintf("Saved as %s", filepath.Base(filename)))
		}, t.window)
		fileSaveDialog.SetFileName(suggestedFilename)
		fileSaveDialog.Show()
	})
}

// onRefresh handles refresh button.
func (t *Toolbar) onRefresh() {
	if t.list != nil {
		t.list.Refresh()
	}
	ShowNotification(t.app, "Clipboard history refreshed!")
}

// onBackup handles backup button - exports clipboard history to a backup file
func (t *Toolbar) onBackup() {
	backupMgr := t.manager.GetBackupManager()
	if backupMgr == nil {
		ShowNotification(t.app, "Backup manager not available")
		return
	}

	// Create password entry
	passwordEntry := widget.NewPasswordEntry()
	passwordEntry.PlaceHolder = "Optional password for encryption"

	// Create confirm password entry
	confirmPasswordEntry := widget.NewPasswordEntry()
	confirmPasswordEntry.PlaceHolder = "Confirm password"

	// Create checkbox for encryption
	encryptCheck := widget.NewCheck("Encrypt backup with password", nil)

	// Create form content
	formContent := container.NewVBox(
		widget.NewLabel("Export clipboard history to a backup file."),
		widget.NewSeparator(),
		encryptCheck,
		widget.NewLabel("Password:"),
		passwordEntry,
		widget.NewLabel("Confirm Password:"),
		confirmPasswordEntry,
	)

	// Show dialog
	dialog.ShowCustomConfirm("Backup Clipboard History", "Export", "Cancel", formContent, func(confirmed bool) {
		if !confirmed {
			return
		}

		password := ""
		if encryptCheck.Checked {
			password = passwordEntry.Text
			if password != confirmPasswordEntry.Text {
				ShowNotification(t.app, "Passwords do not match!")
				return
			}
			if password == "" {
				ShowNotification(t.app, "Password cannot be empty when encryption is enabled!")
				return
			}
		}

		// Show file save dialog
		suggested := fmt.Sprintf("fyclip_backup_%s.json", time.Now().Format("20060102_150405"))
		if encryptCheck.Checked {
			suggested = fmt.Sprintf("fyclip_backup_%s.enc", time.Now().Format("20060102_150405"))
		}

		fileSaveDialog := dialog.NewFileSave(func(writer fyne.URIWriteCloser, err error) {
			if err != nil || writer == nil {
				return
			}
			defer writer.Close()

			path := writer.URI().Path()
			// Off-thread with progress (U8): a large encrypted export
			// used to freeze the UI thread.
			progress := dialog.NewCustomWithoutButtons("Creating backup...", container.NewVBox(
				widget.NewLabel("Creating encrypted backup, please wait..."),
				widget.NewProgressBarInfinite(),
			), t.window)
			progress.Show()
			go func() {
				exportErr := backupMgr.ExportBackup(path, password)
				fyne.Do(func() {
					progress.Hide()
					if exportErr != nil {
						ShowNotification(t.app, fmt.Sprintf("Backup failed: %v", exportErr))
						return
					}
					ShowNotification(t.app, "Backup created successfully!")
				})
			}()
		}, t.window)
		fileSaveDialog.SetFileName(suggested)
		fileSaveDialog.Show()
	}, t.window)
}

// onRestore handles restore button - imports clipboard history from a backup file
func (t *Toolbar) onRestore() {
	backupMgr := t.manager.GetBackupManager()
	if backupMgr == nil {
		ShowNotification(t.app, "Backup manager not available")
		return
	}

	// Show file open dialog
	fileOpenDialog := dialog.NewFileOpen(func(reader fyne.URIReadCloser, err error) {
		if err != nil || reader == nil {
			return
		}
		defer reader.Close()

		path := reader.URI().Path()

		// Try to get backup info first
		info, err := backupMgr.GetBackupInfo(path)
		if err != nil {
			ShowNotification(t.app, fmt.Sprintf("Failed to read backup: %v", err))
			return
		}

		// Check if encrypted
		isEncrypted := info.Version == "encrypted"

		// Create password entry
		passwordEntry := widget.NewPasswordEntry()
		passwordEntry.PlaceHolder = "Enter password if backup is encrypted"

		// Create merge checkbox
		mergeCheck := widget.NewCheck("Merge with existing history (uncheck to replace)", nil)
		mergeCheck.SetChecked(true)

		// Create form content
		formContent := container.NewVBox(
			widget.NewLabel(fmt.Sprintf("Restore from backup file: %s", filepath.Base(path))),
			widget.NewLabel(fmt.Sprintf("Backup date: %s", info.Timestamp.Format("2006-01-02 15:04:05"))),
			widget.NewLabel(fmt.Sprintf("Items in backup: %d", len(info.Items))),
			widget.NewSeparator(),
		)

		if isEncrypted {
			formContent.Add(widget.NewLabel("This backup is encrypted. Enter password:"))
			formContent.Add(passwordEntry)
		}

		formContent.Add(mergeCheck)

		// Show confirmation dialog
		dialog.ShowCustomConfirm("Restore Clipboard History", "Restore", "Cancel", formContent, func(confirmed bool) {
			if !confirmed {
				return
			}

			password := ""
			if isEncrypted {
				password = passwordEntry.Text
				if password == "" {
					ShowNotification(t.app, "Password required for encrypted backup!")
					return
				}
			}

			merge := mergeCheck.Checked

			// Off-thread with progress (U8).
			progress := dialog.NewCustomWithoutButtons("Restoring backup...", container.NewVBox(
				widget.NewLabel("Restoring backup, please wait..."),
				widget.NewProgressBarInfinite(),
			), t.window)
			progress.Show()
			go func() {
				restoreErr := backupMgr.ImportBackup(path, password, merge)
				if restoreErr == nil {
					restoreErr = t.manager.ReloadHistory()
				}
				fyne.Do(func() {
					progress.Hide()
					if restoreErr != nil {
						ShowNotification(t.app, fmt.Sprintf("Restore failed: %v", restoreErr))
						return
					}
					if t.list != nil {
						t.list.UnselectAll()
						t.list.Refresh()
					}
					if merge {
						ShowNotification(t.app, "Backup merged successfully!")
					} else {
						ShowNotification(t.app, "Backup restored successfully!")
					}
				})
			}()
		}, t.window)
	}, t.window)

	fileOpenDialog.SetFilter(storage.NewExtensionFileFilter([]string{".json", ".enc"}))
	fileOpenDialog.Show()
}
