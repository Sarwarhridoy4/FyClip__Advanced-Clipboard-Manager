package ui

import (
	"fmt"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/clipboard"
)

// filterEntry is a search entry that intercepts the navigation keys
// so ↑/↓/Enter/Escape drive the panel even while the entry has
// focus (typing filters, arrows navigate — the launcher model, U7).
type filterEntry struct {
	*widget.Entry
	onUp     func()
	onDown   func()
	onEnter  func()
	onEscape func()
}

func (e *filterEntry) TypedKey(key *fyne.KeyEvent) {
	switch key.Name {
	case fyne.KeyUp:
		if e.onUp != nil {
			e.onUp()
		}
		return
	case fyne.KeyDown:
		if e.onDown != nil {
			e.onDown()
		}
		return
	case fyne.KeyEscape:
		if e.onEscape != nil {
			e.onEscape()
		}
		return
	case fyne.KeyEnter:
		if e.onEnter != nil {
			e.onEnter()
		}
		return
	}
	e.Entry.TypedKey(key)
}

// QuickPanel is the type-to-filter quick-paste launcher (U7):
// type to filter, ↑/↓ to navigate, Enter to paste, Esc to close.
// Reachable via F1 while FyClip is focused, or Quick Paste in the
// tray. (There is no global hotkey registration; docs say so.)
type QuickPanel struct {
	manager    *clipboard.Manager
	window     fyne.Window
	popup      *widget.PopUp
	visible    bool
	onSelect   func(item clipboard.Item)
	allItems   []clipboard.Item
	items      []clipboard.Item
	list       *widget.List
	selectedID widget.ListItemID
	entry      *filterEntry
	infoLabel  *widget.Label
	debounce   *time.Timer
}

func NewQuickPanel(manager *clipboard.Manager, window fyne.Window, onSelect func(item clipboard.Item)) *QuickPanel {
	return &QuickPanel{
		manager:  manager,
		window:   window,
		onSelect: onSelect,
	}
}

const quickPanelMaxItems = 15

func (q *QuickPanel) Show() {
	if q.visible {
		return
	}

	// Snapshot once at open (was a full-history copy per Show via
	// GetFiltered; still a snapshot, but taken once and reused for
	// every keystroke instead of refiltering the manager).
	q.allItems = q.manager.GetFiltered()
	q.selectedID = 0

	q.list = widget.NewList(
		func() int { return len(q.items) },
		func() fyne.CanvasObject {
			bg := canvas.NewRectangle(nil)
			return container.NewStack(
				bg,
				container.NewHBox(
					widget.NewLabel(""),
					widget.NewLabel(""),
				),
			)
		},
		func(id widget.ListItemID, item fyne.CanvasObject) {
			if id >= len(q.items) {
				return
			}
			itm := q.items[id]
			stack := item.(*fyne.Container)
			bg := stack.Objects[0].(*canvas.Rectangle)
			row := stack.Objects[1].(*fyne.Container)
			prefix := row.Objects[0].(*widget.Label)
			label := row.Objects[1].(*widget.Label)

			text := fmt.Sprintf("%s — %s", itm.DisplayText(60), itm.TimeAgo())
			if itm.Pinned {
				text = "★ " + text
			}
			label.SetText(q.truncate(text))
			if id == q.selectedID {
				bg.FillColor = theme.Color(theme.ColorNamePrimary)
				bg.Show()
				prefix.SetText("▸")
				label.TextStyle.Bold = true
			} else {
				bg.Hide()
				prefix.SetText("")
				label.TextStyle.Bold = false
			}
			label.Refresh()
		},
	)
	q.list.OnSelected = func(id widget.ListItemID) {
		q.selectItem(id)
		q.Hide()
	}

	q.infoLabel = widget.NewLabel("")
	q.infoLabel.Alignment = fyne.TextAlignCenter
	q.infoLabel.TextStyle.Italic = true

	q.entry = &filterEntry{Entry: widget.NewEntry()}
	q.entry.SetPlaceHolder("Type to filter clipboard history...")
	q.entry.OnChanged = func(query string) {
		if q.debounce != nil {
			q.debounce.Stop()
		}
		q.debounce = time.AfterFunc(120*time.Millisecond, func() {
			fyne.Do(func() { q.applyFilter(query) })
		})
	}
	q.entry.OnSubmitted = func(string) { q.SelectCurrent() }
	q.entry.onUp = func() { q.Navigate(-1) }
	q.entry.onDown = func() { q.Navigate(1) }
	q.entry.onEnter = func() { q.SelectCurrent() }
	q.entry.onEscape = func() { q.Hide() }

	q.applyFilter("")

	content := container.NewBorder(
		container.NewVBox(q.entry, widget.NewSeparator()),
		q.infoLabel,
		nil, nil,
		q.list,
	)

	// Size from the canvas, clamped (U7): previously a fixed
	// 420px popup whose height formula could clip short lists.
	canvasSize := q.window.Canvas().Size()
	width := float32(560)
	if canvasSize.Width > 0 && canvasSize.Width*0.9 < width {
		width = canvasSize.Width * 0.9
	}
	if width < 300 {
		width = 300
	}
	height := float32(len(q.items))*40 + 110
	if height < 150 {
		height = 150
	}
	if canvasSize.Height > 0 && canvasSize.Height*0.85 < height {
		height = canvasSize.Height * 0.85
	}

	popup := widget.NewPopUp(content, q.window.Canvas())
	popup.Resize(fyne.NewSize(width, height))

	x := float32(0)
	if canvasSize.Width > width {
		x = (canvasSize.Width - width) / 2
	}
	y := float32(40)
	popup.ShowAtPosition(fyne.NewPos(x, y))

	q.popup = popup
	q.visible = true

	q.window.Canvas().Focus(q.entry)
}

// applyFilter filters the open-time snapshot locally (case-insensitive
// substring over content, display text and category) and shows the
// first quickPanelMaxItems matches.
func (q *QuickPanel) applyFilter(query string) {
	query = strings.TrimSpace(strings.ToLower(query))
	var matched []clipboard.Item
	for _, it := range q.allItems {
		if query == "" ||
			strings.Contains(strings.ToLower(it.Content), query) ||
			strings.Contains(strings.ToLower(it.DisplayText(80)), query) ||
			strings.Contains(strings.ToLower(it.Category), query) {
			matched = append(matched, it)
		}
	}
	if len(matched) > quickPanelMaxItems {
		q.items = matched[:quickPanelMaxItems]
	} else {
		q.items = matched
	}
	q.selectedID = 0
	if q.list != nil {
		q.list.Refresh()
	}
	if q.infoLabel != nil {
		if len(matched) == 0 {
			q.infoLabel.SetText("No matches — Esc to close")
		} else {
			q.infoLabel.SetText(fmt.Sprintf("↑↓ navigate • Enter paste • Esc close • %d matches", len(matched)))
		}
	}
	if q.popup != nil {
		h := float32(len(q.items))*40 + 110
		if h < 150 {
			h = 150
		}
		if cs := q.window.Canvas().Size(); cs.Height > 0 && cs.Height*0.85 < h {
			h = cs.Height * 0.85
		}
		q.popup.Resize(fyne.NewSize(q.popup.Size().Width, h))
	}
}

func (q *QuickPanel) Hide() {
	if !q.visible {
		return
	}
	q.visible = false
	if q.debounce != nil {
		q.debounce.Stop()
		q.debounce = nil
	}
	if q.popup != nil {
		q.popup.Hide()
		q.popup = nil
	}
}

func (q *QuickPanel) Toggle() {
	if q.visible {
		q.Hide()
	} else {
		q.Show()
	}
}

func (q *QuickPanel) IsVisible() bool {
	return q.visible
}

func (q *QuickPanel) selectItem(index int) {
	if index < 0 || index >= len(q.items) {
		return
	}
	item := q.items[index]
	if q.onSelect != nil {
		q.onSelect(item)
	}
}

func (q *QuickPanel) truncate(s string) string {
	// Rune-based truncation (B9): byte-slicing could split a
	// multi-byte UTF-8 sequence and render replacement characters.
	runes := []rune(s)
	if len(runes) > 80 {
		return string(runes[:77]) + "..."
	}
	return s
}

func (q *QuickPanel) Navigate(delta int) {
	if !q.visible || q.list == nil || len(q.items) == 0 {
		return
	}
	newIndex := int(q.selectedID) + delta
	if newIndex < 0 {
		newIndex = 0
	} else if newIndex >= len(q.items) {
		newIndex = len(q.items) - 1
	}
	q.selectedID = widget.ListItemID(newIndex)
	// NOTE: deliberately not q.list.Select(): List.Select fires
	// OnSelected, which would paste+close the panel on every arrow
	// press. selectedID drives the highlight via Refresh.
	q.list.Refresh()
}

func (q *QuickPanel) SelectCurrent() {
	if !q.visible || q.list == nil {
		return
	}
	q.selectItem(int(q.selectedID))
	q.Hide()
}

func (q *QuickPanel) HandleKeyEvent(key *fyne.KeyEvent) bool {
	if !q.visible {
		return false
	}
	switch key.Name {
	case fyne.KeyDown:
		q.Navigate(1)
		return true
	case fyne.KeyUp:
		q.Navigate(-1)
		return true
	case fyne.KeyEnter, fyne.KeyTab:
		q.SelectCurrent()
		return true
	case fyne.KeyEscape:
		q.Hide()
		return true
	}
	return false
}
