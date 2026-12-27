// File: internal/ui/tooltip.go
package ui

import (
	"image/color"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"
)

// tooltipWidget wraps a button and shows a hint popup after a short
// hover delay (Phase 3). Fyne 2.8 has no built-in tooltip widget;
// buttons keep their labels/icons, the wrapper only adds the hint.
// The wrapped button remains reachable via the caller's original
// *widget.Button reference, so existing state handling is unchanged.
type tooltipWidget struct {
	widget.BaseWidget
	button *widget.Button
	hint   string

	timer    *time.Timer
	popup    *widget.PopUp
	hoverPos fyne.Position
}

func withTooltip(button *widget.Button, hint string) *tooltipWidget {
	t := &tooltipWidget{button: button, hint: hint}
	t.ExtendBaseWidget(t)
	return t
}

func (t *tooltipWidget) MouseIn(ev *desktop.MouseEvent) {
	t.hoverPos = ev.AbsolutePosition
	t.stopTimer()
	if t.hint == "" {
		return
	}
	t.timer = time.AfterFunc(500*time.Millisecond, func() {
		fyne.Do(func() { t.showHint() })
	})
}

func (t *tooltipWidget) MouseMoved(ev *desktop.MouseEvent) {
	t.hoverPos = ev.AbsolutePosition
}

func (t *tooltipWidget) MouseOut() {
	t.stopTimer()
	t.hideHint()
}

func (t *tooltipWidget) stopTimer() {
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
}

func (t *tooltipWidget) hideHint() {
	if t.popup != nil {
		t.popup.Hide()
		t.popup = nil
	}
}

func (t *tooltipWidget) showHint() {
	if t.popup != nil || t.hint == "" {
		return
	}
	app := fyne.CurrentApp()
	if app == nil {
		return
	}
	canvas := app.Driver().CanvasForObject(t)
	if canvas == nil {
		return
	}
	p := widget.NewPopUp(container.NewPadded(widget.NewLabel(t.hint)), canvas)
	p.Resize(p.MinSize())
	// Below the button at the hover point; the popup clamps itself
	// to the canvas if that overflows.
	p.ShowAtPosition(fyne.NewPos(t.hoverPos.X, t.hoverPos.Y+t.Size().Height))
	// A tap (click) elsewhere dismisses via the popup's own handling;
	// hovering out hides it in MouseOut.
	t.popup = p
}

func (t *tooltipWidget) CreateRenderer() fyne.WidgetRenderer {
	return &tooltipRenderer{t: t}
}

// Destroy stops the pending hint timer.
func (t *tooltipWidget) Destroy() {
	t.stopTimer()
	t.hideHint()
}

type tooltipRenderer struct{ t *tooltipWidget }

func (tr *tooltipRenderer) Layout(size fyne.Size) {
	if tr.t.button != nil {
		tr.t.button.Resize(size)
		tr.t.button.Move(fyne.NewPos(0, 0))
	}
}

func (tr *tooltipRenderer) MinSize() fyne.Size {
	if tr.t.button == nil {
		return fyne.NewSize(0, 0)
	}
	return tr.t.button.MinSize()
}

func (tr *tooltipRenderer) Refresh() {
	if tr.t.button != nil {
		tr.t.button.Refresh()
	}
}

func (tr *tooltipRenderer) BackgroundColor() color.Color { return color.Transparent }

func (tr *tooltipRenderer) Objects() []fyne.CanvasObject {
	if tr.t.button == nil {
		return nil
	}
	return []fyne.CanvasObject{tr.t.button}
}

func (tr *tooltipRenderer) Destroy() {}
