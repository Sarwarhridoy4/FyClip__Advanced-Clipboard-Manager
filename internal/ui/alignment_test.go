// File: internal/ui/alignment_test.go
//
// Regression tests for button alignment (2.9.0): the toolbar rows
// must span the full width with equal-width buttons, the history
// row pin button must anchor to the trailing edge of every row,
// and the preview copy button must align to the right edge of the
// preview header. All three previously misaligned: an HBox packed
// the toolbar buttons at natural widths on the left, the pin
// button followed the title text (its x depended on text length),
// and the preview "spacer" was an empty HBox that expanded nowhere.
package ui

import (
	"math"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/clipboard"
)

func alignmentManager(t *testing.T) *clipboard.Manager {
	t.Helper()
	mgr, err := clipboard.NewManager(clipboard.Config{
		StoragePath: filepath.Join(t.TempDir(), "test_storage"),
	})
	if err != nil {
		t.Skipf("NewManager unavailable in this environment: %v", err)
	}
	t.Cleanup(func() { mgr.Shutdown() })
	return mgr
}

// assertRowSpansWidth checks that obj's children form a single row
// of equal-width cells spanning obj's full width (within px).
func assertRowSpansFullWidth(t *testing.T, row fyne.CanvasObject, wantCells int) {
	t.Helper()
	c, ok := row.(*fyne.Container)
	if !ok {
		t.Fatalf("row is %T, want *fyne.Container", row)
	}
	if len(c.Objects) != wantCells {
		t.Fatalf("row has %d cells, want %d", len(c.Objects), wantCells)
	}
	width := row.Size().Width
	minW, maxW := float32(1e9), float32(0)
	for i, cell := range c.Objects {
		if !cell.Visible() {
			t.Errorf("cell %d is hidden", i)
			continue
		}
		w := cell.Size().Width
		if w < minW {
			minW = w
		}
		if w > maxW {
			maxW = w
		}
	}
	if maxW-minW > 1 {
		t.Errorf("cell widths differ by %vpx (min %v, max %v), want equal widths", maxW-minW, minW, maxW)
	}
	last := c.Objects[wantCells-1]
	if right := last.Position().X + last.Size().Width; math.Abs(float64(right-width)) > 1 {
		t.Errorf("last cell right edge = %v, row width = %v, want the row spanned edge to edge", right, width)
	}
	if first := c.Objects[0]; math.Abs(float64(first.Position().X)) > 1 {
		t.Errorf("first cell starts at x=%v, want 0", first.Position().X)
	}
}

func TestToolbarButtonsAlignedFullWidth(t *testing.T) {
	app := test.NewApp()
	window := app.NewWindow("test")
	mgr := alignmentManager(t)

	tb := NewToolbar(window, app, mgr, nil)
	root := tb.Build()
	rootContainer, ok := root.(*fyne.Container)
	if !ok || len(rootContainer.Objects) < 2 {
		t.Fatalf("toolbar root is %T with %d objects, want VBox of 2 rows", root, len(rootContainer.Objects))
	}
	row1 := rootContainer.Objects[0]

	root.Resize(fyne.NewSize(800, 200))
	assertRowSpansFullWidth(t, row1, 8)

	// The bulk row stays hidden outside selection mode...
	if tb.bulkRow == nil || tb.bulkRow.Visible() {
		t.Fatal("bulk row should start hidden")
	}
	// ...and spans the full width, equal-width, in selection mode.
	tb.SetSelectionModeActive(true)
	root.Resize(fyne.NewSize(810, 200))
	assertRowSpansFullWidth(t, tb.bulkRow, 5)

	tb.SetSelectionModeActive(false)
	if tb.bulkRow.Visible() {
		t.Error("bulk row should hide again when selection mode ends")
	}
}

func TestHistoryRowPinButtonAtTrailingEdge(t *testing.T) {
	app := test.NewApp()
	window := app.NewWindow("test")
	mgr := alignmentManager(t)

	hl := NewHistoryList(mgr, nil, app, window)
	obj := hl.createTemplate()
	tw, ok := obj.(*rowTapWidget)
	if !ok {
		t.Fatalf("template is %T, want *rowTapWidget", obj)
	}
	padded, ok := tw.content.(*fyne.Container)
	if !ok || len(padded.Objects) == 0 {
		t.Fatalf("row content is %T, want padded container", tw.content)
	}
	row, ok := padded.Objects[0].(*fyne.Container)
	if !ok {
		t.Fatalf("row is %T, want *fyne.Container", padded.Objects[0])
	}

	obj.Resize(fyne.NewSize(600, 64))
	if len(row.Objects) < 5 {
		t.Fatalf("row has %d objects, want [checkbox thumb texts spacer pin]", len(row.Objects))
	}
	pinBtn := row.Objects[4]
	right := pinBtn.Position().X + pinBtn.Size().Width
	if math.Abs(float64(right-row.Size().Width)) > 1 {
		t.Errorf("pin button right edge = %v, row width = %v, want pin anchored to the trailing edge", right, row.Size().Width)
	}
}

func TestPreviewCopyButtonAtTrailingEdge(t *testing.T) {
	mgr := alignmentManager(t)
	pp := NewPreviewPane(mgr, nil)
	pp.renderRichCheck.Show()
	pp.copyBtn.Show()

	pp.container.Resize(fyne.NewSize(500, 300))
	header := pp.container.Objects[0]
	right := pp.copyBtn.Position().X + pp.copyBtn.Size().Width
	if math.Abs(float64(right-header.Size().Width)) > 1 {
		t.Errorf("copy button right edge = %v, header width = %v, want copy aligned to the trailing edge", right, header.Size().Width)
	}
}
