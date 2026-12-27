// File: internal/ui/rowwidget.go
package ui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/widget"
)

// rowTapWidget wraps a history-list row so right-click (context
// menu) and double-click (copy) work per row (Phase 3). widget.List
// offers no position→index API and no secondary-tap hook, so each
// row carries its own index (rebound on every UpdateItem) and
// forwards taps: primary taps select via the list (deepest-match
// tap dispatch means the pin button/checkbox inside still win
// their own taps), secondary taps open the context menu, and
// double taps copy.
type rowTapWidget struct {
	widget.BaseWidget
	content fyne.CanvasObject
	index   int

	onTap       func(int)
	onSecondary func(int, *fyne.PointEvent)
	onDouble    func(int)
}

func newRowTapWidget(content fyne.CanvasObject, hl *HistoryList) *rowTapWidget {
	r := &rowTapWidget{content: content}
	r.ExtendBaseWidget(r)
	r.onTap = func(idx int) {
		if hl.list != nil {
			hl.list.Select(widget.ListItemID(idx))
		}
	}
	r.onSecondary = func(idx int, ev *fyne.PointEvent) {
		hl.showRowContextMenu(idx, ev)
	}
	r.onDouble = func(idx int) {
		if hl.selectionMode {
			return
		}
		if hl.onDoubleTap != nil {
			hl.onDoubleTap(idx)
		}
	}
	return r
}

// Tapped forwards primary taps to list selection, preserving the
// behavior previously provided by the list's internal item widget.
func (r *rowTapWidget) Tapped(_ *fyne.PointEvent) {
	if r.onTap != nil {
		r.onTap(r.index)
	}
}

// TappedSecondary opens the row context menu.
func (r *rowTapWidget) TappedSecondary(ev *fyne.PointEvent) {
	if r.onSecondary != nil {
		r.onSecondary(r.index, ev)
	}
}

// DoubleTapped copies the row's item (Phase 3).
func (r *rowTapWidget) DoubleTapped(_ *fyne.PointEvent) {
	if r.onDouble != nil {
		r.onDouble(r.index)
	}
}

func (r *rowTapWidget) CreateRenderer() fyne.WidgetRenderer {
	return &rowTapRenderer{r: r}
}

type rowTapRenderer struct{ r *rowTapWidget }

func (rd *rowTapRenderer) Layout(size fyne.Size) {
	if rd.r.content != nil {
		rd.r.content.Resize(size)
		rd.r.content.Move(fyne.NewPos(0, 0))
	}
}

func (rd *rowTapRenderer) MinSize() fyne.Size {
	if rd.r.content == nil {
		return fyne.NewSize(0, 0)
	}
	return rd.r.content.MinSize()
}

func (rd *rowTapRenderer) Refresh() {
	if rd.r.content != nil {
		rd.r.content.Refresh()
	}
}

func (rd *rowTapRenderer) BackgroundColor() color.Color { return color.Transparent }

func (rd *rowTapRenderer) Objects() []fyne.CanvasObject {
	if rd.r.content == nil {
		return nil
	}
	return []fyne.CanvasObject{rd.r.content}
}

func (rd *rowTapRenderer) Destroy() {}
