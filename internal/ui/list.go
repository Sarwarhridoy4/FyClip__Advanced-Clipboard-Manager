// File: internal/ui/list.go
package ui

import (
	"encoding/base64"
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/clipboard"
)

// HistoryList displays the clipboard history.
//
// Rows are two-line (U4): a 40px thumbnail/type-icon slot, a bold-ish
// title line (first line of content, bounded DisplayText), and a
// meta line with category, absolute date, relative time and size —
// the data the backend already computes, previously discarded.
type HistoryList struct {
	manager    *clipboard.Manager
	list       *widget.List
	onSelected func(int)
	app        fyne.App
	window     fyne.Window

	// Multi-select support
	selectionMode bool
	selectedIDs   map[string]bool

	// onDoubleTap, if set, copies the double-clicked row (Phase 3).
	onDoubleTap func(int)

	emptyBox  *fyne.Container
	emptyText *widget.Label

	// Decoded thumbnail resources keyed by item ID. Thumbnails are
	// ~150px JPEGs; decoding per row update would burn CPU while
	// scrolling, so cache by ID (thumbnails are immutable per item).
	thumbCache map[string]fyne.Resource
}

// NewHistoryList creates a new history list.
func NewHistoryList(manager *clipboard.Manager, onSelected func(int), app fyne.App, window fyne.Window) *HistoryList {
	hl := &HistoryList{
		manager:       manager,
		onSelected:    onSelected,
		app:           app,
		window:        window,
		selectionMode: false,
		selectedIDs:   make(map[string]bool),
		thumbCache:    make(map[string]fyne.Resource),
	}

	hl.list = widget.NewList(
		func() int {
			return hl.manager.GetFilteredCount()
		},
		func() fyne.CanvasObject {
			return hl.createTemplate()
		},
		func(id widget.ListItemID, obj fyne.CanvasObject) {
			hl.updateItem(id, obj)
		},
	)

	hl.list.OnSelected = func(id widget.ListItemID) {
		if hl.selectionMode {
			// In selection mode, toggle selection instead of selecting
			hl.ToggleSelection(id)
		} else if hl.onSelected != nil {
			hl.onSelected(id)
		}
	}

	hl.emptyText = widget.NewLabel("")
	hl.emptyText.Wrapping = fyne.TextWrapWord
	hl.emptyText.Alignment = fyne.TextAlignCenter
	hl.emptyBox = container.NewCenter(hl.emptyText)

	return hl
}

// Build returns the list widget (with an empty-state overlay, U4/U12).
func (hl *HistoryList) Build() fyne.CanvasObject {
	hl.updateEmptyState()
	return container.NewStack(hl.list, hl.emptyBox)
}

// updateEmptyState swaps between the list and the explanatory
// empty-state message.
func (hl *HistoryList) updateEmptyState() {
	if hl.emptyBox == nil {
		return
	}
	if hl.manager.GetFilteredCount() == 0 {
		if q := hl.manager.SearchQuery(); q != "" {
			hl.emptyText.SetText(fmt.Sprintf("No matches for %q.\nClear the search to see all history.", q))
		} else {
			hl.emptyText.SetText("No clipboard history yet.\nCopy something and it will appear here.\nPress F1 (while FyClip is focused) or use Quick Paste from the tray.")
		}
		hl.emptyBox.Show()
		hl.list.Hide()
	} else {
		hl.emptyBox.Hide()
		hl.list.Show()
	}
}

// Refresh updates the list.
func (hl *HistoryList) Refresh() {
	hl.updateEmptyState()
	if hl.list != nil {
		hl.list.Refresh()
	}
}

// RefreshItem re-renders a single row (P7) instead of the whole list.
func (hl *HistoryList) RefreshItem(index int) {
	if hl.list != nil && index >= 0 {
		hl.list.RefreshItem(widget.ListItemID(index))
	}
}

// SetOnDoubleTap registers the double-click-to-copy handler (Phase 3).
func (hl *HistoryList) SetOnDoubleTap(fn func(int)) {
	hl.onDoubleTap = fn
}

// UnselectAll clears selection
func (hl *HistoryList) UnselectAll() {
	if hl.list != nil {
		hl.list.UnselectAll()
	}
}

// SetSelectionMode enables or disables multi-select mode.
func (hl *HistoryList) SetSelectionMode(enabled bool) {
	hl.selectionMode = enabled
	if !enabled {
		hl.ClearSelection()
	}
	if hl.list != nil {
		hl.list.Refresh()
	}
}

// IsSelectionMode returns whether multi-select mode is enabled.
func (hl *HistoryList) IsSelectionMode() bool {
	return hl.selectionMode
}

// ToggleSelection toggles the selection state of an item.
func (hl *HistoryList) ToggleSelection(index int) {
	item, ok := hl.manager.GetItem(index)
	if !ok {
		return
	}

	if hl.selectedIDs[item.ID] {
		delete(hl.selectedIDs, item.ID)
	} else {
		hl.selectedIDs[item.ID] = true
	}

	hl.RefreshItem(index)
}

// GetSelectedIDs returns all selected item IDs.
func (hl *HistoryList) GetSelectedIDs() []string {
	ids := make([]string, 0, len(hl.selectedIDs))
	for id := range hl.selectedIDs {
		ids = append(ids, id)
	}
	return ids
}

// GetSelectedCount returns the number of selected items.
func (hl *HistoryList) GetSelectedCount() int {
	return len(hl.selectedIDs)
}

// ClearSelection clears all selected items.
func (hl *HistoryList) ClearSelection() {
	hl.selectedIDs = make(map[string]bool)
	if hl.list != nil {
		hl.list.Refresh()
	}
}

// SelectAll selects all visible items.
func (hl *HistoryList) SelectAll() {
	count := hl.manager.GetFilteredCount()
	for i := 0; i < count; i++ {
		item, ok := hl.manager.GetItem(i)
		if ok {
			hl.selectedIDs[item.ID] = true
		}
	}
	if hl.list != nil {
		hl.list.Refresh()
	}
}

// createTemplate creates the two-line list item template (U4):
// [checkbox] [thumb/type icon 40px] [title / meta] [spacer] [pin]
// The spacer absorbs the slack so the pin button is pinned to the
// row's trailing edge on every row — without it the button sat
// immediately after the texts container and its x position wandered
// with the length of the title/meta text.
func (hl *HistoryList) createTemplate() fyne.CanvasObject {
	checkBox := widget.NewCheck("", nil)
	checkBox.Hide() // Hidden unless selection mode

	thumbIcon := widget.NewIcon(theme.FileTextIcon())
	thumbIcon.Resize(fyne.NewSize(40, 40))

	titleLabel := widget.NewLabel("Template")
	metaLabel := widget.NewLabel("")
	metaLabel.TextStyle.Italic = true

	pinBtn := widget.NewButtonWithIcon("", theme.RadioButtonIcon(), nil)
	pinBtn.Importance = widget.LowImportance

	texts := container.NewVBox(titleLabel, metaLabel)
	row := container.NewHBox(checkBox, thumbIcon, texts, layout.NewSpacer(), pinBtn)

	// Wrap so secondary/double taps reach the row (Phase 3).
	return newRowTapWidget(container.NewPadded(row), hl)
}

// thumbnailResource returns the decoded thumbnail for an image item,
// generating and caching it on first use, or nil when unavailable
// (thumbnail still being generated in the background, P6).
func (hl *HistoryList) thumbnailResource(item clipboard.Item) fyne.Resource {
	if res, ok := hl.thumbCache[item.ID]; ok {
		return res
	}
	thumb := item.GetDisplayImage(true)
	if thumb == "" {
		return nil
	}
	data, err := base64.StdEncoding.DecodeString(thumb)
	if err != nil || len(data) == 0 {
		return nil
	}
	res := fyne.NewStaticResource("thumb_"+item.ID, data)
	hl.thumbCache[item.ID] = res
	return res
}

// updateItem updates a list item with data.
func (hl *HistoryList) updateItem(index int, obj fyne.CanvasObject) {
	item, ok := hl.manager.GetItem(index)
	if !ok {
		return
	}

	var root *fyne.Container
	if tw, isRow := obj.(*rowTapWidget); isRow {
		tw.index = index
		root, _ = tw.content.(*fyne.Container)
	} else {
		root, _ = obj.(*fyne.Container)
	}
	if root == nil || len(root.Objects) == 0 {
		return
	}
	row, ok := root.Objects[0].(*fyne.Container)
	if !ok || len(row.Objects) < 5 {
		return
	}
	// Row layout: [0] checkbox, [1] thumb/type icon, [2] texts VBox,
	// [3] spacer (pushes the pin button to the trailing edge),
	// [4] pin button.
	checkBox := row.Objects[0].(*widget.Check)
	thumbIcon := row.Objects[1].(*widget.Icon)
	texts := row.Objects[2].(*fyne.Container)
	pinBtn := row.Objects[4].(*widget.Button)
	if len(texts.Objects) < 2 {
		return
	}
	titleLabel := texts.Objects[0].(*widget.Label)
	metaLabel := texts.Objects[1].(*widget.Label)

	// Checkbox (selection mode only)
	if hl.selectionMode {
		checkBox.Show()
		checkBox.SetChecked(hl.selectedIDs[item.ID])
		currentIndex := index
		checkBox.OnChanged = func(checked bool) {
			current, ok := hl.manager.GetItem(currentIndex)
			if ok {
				if checked {
					hl.selectedIDs[current.ID] = true
				} else {
					delete(hl.selectedIDs, current.ID)
				}
			}
			hl.RefreshItem(currentIndex)
		}
	} else {
		checkBox.Hide()
	}

	// Pin button: star when pinned so pinned grouping reads clearly (U4/U11)
	if item.Pinned {
		pinBtn.SetIcon(theme.ConfirmIcon())
	} else {
		pinBtn.SetIcon(theme.RadioButtonIcon())
	}
	if hl.selectionMode {
		pinBtn.Hide()
	} else {
		pinBtn.Show()
	}
	itemID := item.ID
	pinBtn.OnTapped = func() {
		currentIndex := hl.manager.FindIndexByID(itemID)
		if currentIndex >= 0 {
			if hl.manager.TogglePin(currentIndex) {
				hl.manager.SaveHistory()
				hl.Refresh()
			}
		}
	}

	// Thumbnail or type icon (U4: thumbnails are generated, stored —
	// and now actually shown)
	switch item.Type {
	case clipboard.TypeImage:
		if res := hl.thumbnailResource(item); res != nil {
			thumbIcon.SetResource(res)
		} else {
			thumbIcon.SetResource(theme.FileImageIcon())
		}
	case clipboard.TypeText:
		thumbIcon.SetResource(preferredDocIcon())
	case clipboard.TypeHTML:
		thumbIcon.SetResource(theme.FileTextIcon())
	case clipboard.TypeFile:
		thumbIcon.SetResource(theme.FolderOpenIcon())
	default:
		thumbIcon.SetResource(theme.FileIcon())
	}
	thumbIcon.Refresh()

	titleLabel.SetText(item.DisplayText(80))

	category := item.Category
	if category == "" {
		category = item.Type.String()
	}
	meta := fmt.Sprintf("%s · %s · %s · %s",
		category,
		item.Timestamp.Format("2006-01-02 15:04"),
		item.TimeAgo(),
		clipboard.FormatFileSize(int64(item.Size())),
	)
	if item.CopyCount > 0 {
		meta += fmt.Sprintf(" · ×%d copies", item.CopyCount)
	}
	metaLabel.SetText(meta)
}

// showRowContextMenu shows the per-row actions menu (Phase 3):
// Copy, Pin/Unpin, Copy Path (files) and Delete (undoable). All
// actions resolve the item by ID at click time, so a history
// change between the right-click and the click cannot act on the
// wrong row.
func (hl *HistoryList) showRowContextMenu(index int, ev *fyne.PointEvent) {
	item, ok := hl.manager.GetItem(index)
	if !ok {
		return
	}
	// Select the row first (standard desktop behavior).
	if hl.list != nil {
		hl.list.Select(widget.ListItemID(index))
	}
	itemID := item.ID
	resolveIndex := func() int { return hl.manager.FindIndexByID(itemID) }

	items := []*fyne.MenuItem{
		fyne.NewMenuItem("Copy", func() {
			if idx := resolveIndex(); idx >= 0 {
				if err := hl.manager.CopyToClipboard(idx); err != nil {
					ShowNotification(hl.app, "Copy failed: "+err.Error())
				}
			}
		}),
	}
	pinLabel := "Pin"
	if item.Pinned {
		pinLabel = "Unpin"
	}
	items = append(items, fyne.NewMenuItem(pinLabel, func() {
		if idx := resolveIndex(); idx >= 0 && hl.manager.TogglePin(idx) {
			hl.manager.SaveHistory()
			hl.Refresh()
		}
	}))
	if item.Type == clipboard.TypeFile && item.FileInfo != nil {
		path := item.FileInfo.Path
		items = append(items, fyne.NewMenuItem("Copy Path", func() {
			_ = hl.manager.CopyTextToClipboard(path)
		}))
	}
	items = append(items, fyne.NewMenuItemSeparator())
	if item.Pinned {
		items = append(items, fyne.NewMenuItem("Delete (pinned — unpin first)", nil))
	} else {
		items = append(items, fyne.NewMenuItem("Delete", func() {
			if idx := resolveIndex(); idx >= 0 {
				_ = hl.manager.Delete(idx)
			}
		}))
	}

	if ev == nil || hl.app == nil {
		return
	}
	canvas := hl.app.Driver().CanvasForObject(hl.list)
	if canvas == nil {
		return
	}
	popup := widget.NewPopUpMenu(fyne.NewMenu("", items...), canvas)
	popup.ShowAtPosition(ev.AbsolutePosition)
}

func preferredDocIcon() fyne.Resource {
	if res := theme.FileTextIcon(); res != nil {
		return res
	}
	return theme.DocumentIcon()
}
