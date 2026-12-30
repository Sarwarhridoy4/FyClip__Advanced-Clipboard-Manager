// File: internal/ui/export_test.go
//
// Tests for image export/download encoding (PNG/JPEG): the
// preview Download button and the toolbar Export both route
// through SaveImageToWriter.
package ui

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/clipboard"
)

// exportTestItem builds an inline (non-blob) image item: left half
// opaque red, right half fully transparent.
func exportTestItem(t *testing.T) clipboard.Item {
	t.Helper()
	src := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			if x < 8 {
				src.SetNRGBA(x, y, color.NRGBA{R: 255, A: 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatalf("encode fixture PNG: %v", err)
	}
	return clipboard.Item{
		ID:        "export-test-image",
		Type:      clipboard.TypeImage,
		ImageData: base64.StdEncoding.EncodeToString(buf.Bytes()),
	}
}

func pixelRGB(img image.Image, x, y int) (r, g, b int) {
	rr, gg, bb, _ := img.At(x, y).RGBA()
	return int(rr >> 8), int(gg >> 8), int(bb >> 8)
}

func TestSaveImageToWriterPNG(t *testing.T) {
	mgr := alignmentManager(t)
	item := exportTestItem(t)

	var buf bytes.Buffer
	if err := SaveImageToWriter(mgr, item, &buf, "png"); err != nil {
		t.Fatalf("SaveImageToWriter png: %v", err)
	}
	img, format, err := image.Decode(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("decode exported PNG: %v", err)
	}
	if format != "png" {
		t.Fatalf("format = %q, want png", format)
	}
	if w, h := img.Bounds().Dx(), img.Bounds().Dy(); w != 16 || h != 16 {
		t.Fatalf("size = %dx%d, want 16x16", w, h)
	}
	if r, g, b := pixelRGB(img, 2, 8); r < 200 || g > 55 || b > 55 {
		t.Fatalf("opaque red pixel = (%d,%d,%d), want roughly (255,0,0)", r, g, b)
	}
}

func TestSaveImageToWriterJPEGFlattensTransparency(t *testing.T) {
	mgr := alignmentManager(t)
	item := exportTestItem(t)

	var buf bytes.Buffer
	if err := SaveImageToWriter(mgr, item, &buf, "JPEG"); err != nil {
		t.Fatalf("SaveImageToWriter JPEG: %v", err)
	}
	img, format, err := image.Decode(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("decode exported JPEG: %v", err)
	}
	if format != "jpeg" {
		t.Fatalf("format = %q, want jpeg", format)
	}
	// Fully transparent right half must flatten onto white, not
	// the black Go's JPEG encoder would produce from alpha=0.
	if r, g, b := pixelRGB(img, 12, 8); r < 230 || g < 230 || b < 230 {
		t.Fatalf("transparent pixel flattened to (%d,%d,%d), want near-white", r, g, b)
	}
	if r, g, b := pixelRGB(img, 2, 8); r < 180 || g > 100 || b > 100 {
		t.Fatalf("opaque red pixel = (%d,%d,%d), want roughly red", r, g, b)
	}
}

func TestSaveImageToWriterRejectsBadInput(t *testing.T) {
	mgr := alignmentManager(t)
	item := exportTestItem(t)

	var buf bytes.Buffer
	if err := SaveImageToWriter(mgr, item, &buf, "gif"); err == nil {
		t.Error("unsupported output format gif: expected error, got nil")
	}
	textItem := clipboard.Item{ID: "t", Type: clipboard.TypeText, Content: "hello"}
	if err := SaveImageToWriter(mgr, textItem, &buf, "png"); err == nil {
		t.Error("text item: expected error, got nil")
	}
}

func TestSaveImageToPath(t *testing.T) {
	mgr := alignmentManager(t)
	item := exportTestItem(t)

	path := filepath.Join(t.TempDir(), "out.png")
	if err := SaveImage(mgr, item, path, "png"); err != nil {
		t.Fatalf("SaveImage: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() == 0 {
		t.Fatalf("saved file stat = %v, err = %v; want non-empty file", info, err)
	}
}
