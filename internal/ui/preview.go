package ui

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/clipboard"
)

func escapeHTML(s string) string {
	var buf strings.Builder
	for _, r := range s {
		switch r {
		case '<':
			buf.WriteString("&lt;")
		case '>':
			buf.WriteString("&gt;")
		case '&':
			buf.WriteString("&amp;")
		case '"':
			buf.WriteString("&quot;")
		case '\'':
			buf.WriteString("&#39;")
		default:
			buf.WriteRune(r)
		}
	}
	return buf.String()
}

func escapeMarkdown(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "`", "\\`")
	s = strings.ReplaceAll(s, "*", "\\*")
	s = strings.ReplaceAll(s, "_", "\\_")
	s = strings.ReplaceAll(s, "#", "\\#")
	s = strings.ReplaceAll(s, "[", "\\[")
	s = strings.ReplaceAll(s, "]", "\\]")
	s = strings.ReplaceAll(s, "(", "\\(")
	s = strings.ReplaceAll(s, ")", "\\)")
	return s
}

const (
	// previewSniffCap bounds the content scanned for JSON/code
	// detection; previewRenderCap bounds what is rendered at all
	// (P5/U6). Full content is always available via Copy.
	previewSniffCap  = 16 * 1024
	previewRenderCap = 512 * 1024
)

// PreviewPane displays preview of selected item
type PreviewPane struct {
	manager *clipboard.Manager
	window  fyne.Window // for save dialogs (image download)
	text    *widget.RichText
	label   *widget.Label // For plain text display
	scroll  *container.Scroll
	image   *canvas.Image
	copyBtn *widget.Button
	// downloadBtn saves the previewed image as PNG/JPEG; only
	// shown for image items.
	downloadBtn *widget.Button
	container   *fyne.Container

	// renderRich false = show TypeText items as plain text (U6
	// default): no markdown reinterpretation, no injected banners.
	renderRichCheck *widget.Check
	renderRich      bool

	fileActions *fyne.Container
	openBtn     *widget.Button
	copyPathBtn *widget.Button

	rawText string

	lastItemID   string
	lastItemType clipboard.ItemType
	hasSelection bool
	currentID    string

	// Cache for the decoded preview image, keyed by item ID (was
	// keyed by the multi-MB base64 string itself, and single-entry
	// so arrow-keying through images thrashed it — U6).
	cachedImageID       string
	cachedImageResource fyne.Resource

	// Cache for markdown content to avoid repeated parsing
	cachedMarkdown string
}

// sniffSample returns at most previewSniffCap bytes for detection
// (P5), cut on a UTF-8 boundary.
func sniffSample(content string) string {
	if len(content) <= previewSniffCap {
		return content
	}
	s := content[:previewSniffCap]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// capPreview truncates content for rendering and reports whether it
// was truncated (P5/U6).
func capPreview(content string) (string, bool) {
	if len(content) <= previewRenderCap {
		return content, false
	}
	s := content[:previewRenderCap]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s, true
}

// NewPreviewPane creates a new preview pane. window may be nil
// (tests); the image download button then does nothing.
func NewPreviewPane(manager *clipboard.Manager, window fyne.Window) *PreviewPane {
	pp := &PreviewPane{
		manager: manager,
		window:  window,
	}

	// Markdown-capable rich text
	pp.text = pp.newMarkdownText("_Select an item to preview..._")

	pp.scroll = container.NewVScroll(pp.text)
	pp.scroll.Hide()

	// Label for plain text display (used for HTML)
	pp.label = widget.NewLabel("")
	pp.label.Wrapping = fyne.TextWrapWord
	pp.label.Hide()

	pp.image = canvas.NewImageFromResource(theme.BrokenImageIcon())
	pp.image.FillMode = canvas.ImageFillContain
	pp.image.Hide()

	pp.copyBtn = widget.NewButtonWithIcon("", theme.ContentCopyIcon(), func() {
		if pp.rawText == "" {
			return
		}
		// Route through the manager when the previewed item is still
		// the selected one, so copy-count, LRU timestamp and
		// programmatic-copy suppression are applied consistently.
		// (Previously this wrote the Fyne clipboard directly and
		// bypassed all of that.)
		if pp.manager != nil && pp.lastItemID != "" {
			if idx := pp.manager.GetSelectedIndex(); idx >= 0 {
				if item, ok := pp.manager.GetItem(idx); ok && item.ID == pp.lastItemID {
					_ = pp.manager.CopyToClipboard(idx)
					return
				}
			}
		}
		if pp.manager != nil {
			// Direct manager write with suppression (U6); the old
			// Fyne-clipboard write bypassed it and the monitor
			// re-captured the copy as a "new" item.
			_ = pp.manager.CopyTextToClipboard(pp.rawText)
		}
	})
	pp.copyBtn.Importance = widget.LowImportance
	pp.copyBtn.Hide()

	// Image download (PNG/JPEG via the shared format dialog);
	// shown only while an image item is previewed.
	pp.downloadBtn = widget.NewButtonWithIcon("Download", theme.DownloadIcon(), pp.onDownloadImage)
	pp.downloadBtn.Importance = widget.LowImportance
	pp.downloadBtn.Hide()

	// "Render rich text" toggle (U6): off (default) shows text items
	// verbatim as plain text; on restores JSON pretty-print / code
	// detection banners.
	pp.renderRich = false
	pp.renderRichCheck = widget.NewCheck("Render rich text", func(checked bool) {
		pp.renderRich = checked
		pp.forceRefresh()
	})
	pp.renderRichCheck.Hide()

	// File actions (U6): OpenFileLocation existed with no UI caller.
	pp.openBtn = widget.NewButtonWithIcon("Open folder", theme.FolderOpenIcon(), func() {
		if pp.manager == nil || pp.currentID == "" {
			return
		}
		if idx := pp.manager.FindIndexByID(pp.currentID); idx >= 0 {
			_ = pp.manager.OpenFileLocation(idx)
		}
	})
	pp.copyPathBtn = widget.NewButtonWithIcon("Copy path", theme.ContentCopyIcon(), func() {
		if pp.manager == nil || pp.rawText == "" {
			return
		}
		_ = pp.manager.CopyTextToClipboard(pp.rawText)
	})
	pp.fileActions = container.NewHBox(pp.openBtn, pp.copyPathBtn)
	pp.fileActions.Hide()

	pp.container = container.NewBorder(
		container.NewHBox(pp.renderRichCheck, layoutSpacer(), pp.fileActions, pp.downloadBtn, pp.copyBtn),
		nil,
		nil,
		nil,
		container.NewStack(pp.scroll, pp.label, pp.image),
	)

	pp.showPlaceholder()
	return pp
}

// Build returns the preview widget
func (pp *PreviewPane) Build() fyne.CanvasObject {
	return pp.container
}

// Refresh updates the preview
func (pp *PreviewPane) Refresh() {
	item, ok := pp.manager.GetSelected()
	if !ok {
		if !pp.hasSelection {
			return
		}
		pp.clear()
		return
	}

	if pp.hasSelection && item.ID == pp.lastItemID && item.Type == pp.lastItemType {
		return
	}

	switch item.Type {
	case clipboard.TypeText:
		pp.showText(item)
	case clipboard.TypeImage:
		pp.showImage(item)
	case clipboard.TypeHTML:
		pp.showCode(item)
	case clipboard.TypeFile:
		pp.showFile(item)
	}
}

// showText renders a text item. By default (U6) it shows the content
// verbatim as plain text — previously text was silently
// reinterpreted as Markdown/JSON/code, so a copied password or log
// line containing `*` or `#` rendered differently from the original.
// Rich rendering (JSON pretty-print, code banners) is opt-in via the
// "Render rich text" toggle.
func (pp *PreviewPane) showText(item clipboard.Item) {
	pp.image.Hide()
	pp.fileActions.Hide()
	pp.downloadBtn.Hide()
	pp.copyBtn.Show()
	pp.renderRichCheck.Show()

	pp.rawText = item.Content

	if !pp.renderRich {
		pp.scroll.Hide()
		pp.label.Show()
		body, _ := capPreview(item.Content)
		pp.label.SetText(body)
		pp.label.Wrapping = fyne.TextWrapWord
		pp.label.Refresh()
		pp.markRendered(item)
		return
	}

	pp.label.Hide()
	pp.scroll.Show()

	// Detect on a bounded sample (P5), render capped content.
	sample := sniffSample(item.Content)
	content := item.Content
	if isJSON(sample) && len(content) == len(sample) {
		if prettyJSON, err := json.MarshalIndent(json.RawMessage(content), "", "  "); err == nil {
			content = string(prettyJSON)
			content = "**JSON (Pretty)**\n\n```json\n" + escapeMarkdown(content) + "\n```"
		}
	} else if isCodeContent(sample) {
		// Detect language and wrap in code block
		lang := detectCodeLanguage(sample)
		if lang != "" {
			content = "**" + strings.ToUpper(lang) + " Code**\n\n```" + lang + "\n" + escapeMarkdown(content) + "\n```"
		} else {
			content = "**Code**\n\n```\n" + escapeMarkdown(content) + "\n```"
		}
	}

	// Cap the rendered body (P5): a 10 MB item is not markdown-parsed
	// whole. The full content remains available via Copy.
	if body, truncated := capPreview(content); truncated {
		content = body + "\n\n*(preview truncated — use Copy for the full content)*"
	}

	// Append the footer first, then parse markdown once. This
	// previously called setMarkdown twice, paying a full markdown
	// parse for a discarded intermediate render.
	content += fmt.Sprintf("\n---\n\n*Copied: %s*", item.Timestamp.Format("2006-01-02 15:04:05"))

	pp.setMarkdown(content)

	pp.scroll.Show()
	pp.scroll.ScrollToTop()
	pp.markRendered(item)
}

// showCode renders HTML content as code block
func (pp *PreviewPane) showCode(item clipboard.Item) {
	pp.image.Hide()
	pp.label.Hide()
	pp.fileActions.Hide()
	pp.downloadBtn.Hide()
	pp.renderRichCheck.Hide()
	pp.scroll.Show()
	pp.copyBtn.Show()

	pp.rawText = item.Content

	// Show HTML as code block (capped, P5)
	htmlBody, truncated := capPreview(item.HTMLContent)
	content := "```html\n" + escapeHTML(htmlBody) + "\n```"
	if truncated {
		content += "\n\n*(preview truncated — use Copy for the full content)*"
	}

	content += fmt.Sprintf("\n---\n\n*Copied: %s*", item.Timestamp.Format("2006-01-02 15:04:05"))

	pp.setMarkdown(content)

	pp.scroll.ScrollToTop()
	pp.markRendered(item)
}

func (pp *PreviewPane) showFile(item clipboard.Item) {
	pp.image.Hide()
	pp.label.Hide()
	pp.downloadBtn.Hide()
	pp.renderRichCheck.Hide()
	pp.scroll.Show()
	pp.copyBtn.Show()
	pp.fileActions.Show()

	if item.FileInfo == nil {
		pp.setMarkdown("**File**\n\nNo file information available")
		pp.scroll.Show()
		pp.markRendered(item)
		return
	}

	fi := item.FileInfo
	fileType := "File"
	if fi.IsDirectory {
		fileType = "Directory"
	}

	content := fmt.Sprintf("**%s: %s**\n\n", fileType, escapeMarkdown(fi.Name))
	content += fmt.Sprintf("Path: `%s`\n", escapeMarkdown(fi.Path))
	content += fmt.Sprintf("Size: %s\n", clipboard.FormatFileSize(fi.Size))
	content += fmt.Sprintf("Modified: %s\n", fi.ModTime.Format("2006-01-02 15:04:05"))
	content += fmt.Sprintf("Copied: %s\n", item.Timestamp.Format("2006-01-02 15:04:05"))
	content += "\n---\n\n*Copy to clipboard: copies file path*"

	pp.rawText = fi.Path
	pp.setMarkdown(content)

	pp.scroll.Show()
	pp.scroll.ScrollToTop()
	pp.markRendered(item)
}

// isJSON checks if a string is valid JSON
func isJSON(s string) bool {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") && !strings.HasPrefix(s, "[") {
		return false
	}
	var js json.RawMessage
	return json.Unmarshal([]byte(s), &js) == nil
}

// detectCodeLanguage attempts to detect the programming language from content.
// Callers pass a sniff-bounded sample (P5); re-sampled defensively.
func detectCodeLanguage(content string) string {
	content = strings.TrimSpace(sniffSample(content))

	// Check for JSON
	if isJSON(content) {
		return "json"
	}

	// Check for common patterns
	lowerContent := strings.ToLower(content)

	// Go
	if strings.Contains(content, "package ") && strings.Contains(content, "func ") {
		return "go"
	}

	// Python
	if strings.Contains(content, "def ") && strings.Contains(content, ":") && !strings.Contains(content, "{") {
		return "python"
	}

	// JavaScript/TypeScript
	if strings.Contains(content, "const ") || strings.Contains(content, "let ") || strings.Contains(content, "function ") {
		if strings.Contains(content, ": string") || strings.Contains(content, ": number") || strings.Contains(content, "interface ") {
			return "typescript"
		}
		return "javascript"
	}

	// Java
	if strings.Contains(content, "public class ") || strings.Contains(content, "private ") {
		return "java"
	}

	// C/C++
	if strings.Contains(content, "#include<") || strings.Contains(content, "#include ") {
		return "cpp"
	}

	// Rust
	if strings.Contains(content, "fn main()") || strings.Contains(content, "let mut ") {
		return "rust"
	}

	// HTML
	if strings.Contains(content, "<html") || strings.Contains(content, "<!DOCTYPE") || strings.Contains(content, "<div") {
		return "html"
	}

	// CSS
	if strings.Contains(content, "{") && (strings.Contains(lowerContent, "color:") || strings.Contains(lowerContent, "margin:") || strings.Contains(lowerContent, "padding:")) {
		return "css"
	}

	// SQL
	if strings.Contains(lowerContent, "select ") || strings.Contains(lowerContent, "insert ") || strings.Contains(lowerContent, "update ") || strings.Contains(lowerContent, "create table") {
		return "sql"
	}

	// Bash/Shell
	if strings.HasPrefix(content, "#!") || strings.Contains(content, "#!/bin/bash") || strings.Contains(content, "#!/bin/sh") {
		return "bash"
	}

	// YAML
	if strings.Contains(content, "---") || (strings.Contains(content, ":") && !strings.Contains(content, "{") && !strings.Contains(content, ";")) {
		if strings.Contains(content, "  - ") {
			return "yaml"
		}
	}

	// Markdown
	if strings.Contains(content, "```") || strings.Contains(content, "[**") {
		return "markdown"
	}

	return ""
}

// isCodeContent checks if the content appears to be code
func isCodeContent(content string) bool {
	content = sniffSample(content)
	// If it's JSON, treat as code
	if isJSON(content) {
		return true
	}

	content = strings.TrimSpace(content)

	// Check for common code patterns
	codeIndicators := []string{
		"func ",
		"function ",
		"const ",
		"let ",
		"var ",
		"class ",
		"def ",
		"public ",
		"private ",
		"import ",
		"package ",
		"#include",
		"#!/bin",
		"select ",
		"from ",
		"where ",
	}

	for _, indicator := range codeIndicators {
		if strings.Contains(content, indicator) {
			return true
		}
	}

	// Check for multiple semicolons on single line (common in code)
	lines := strings.Split(content, "\n")
	for _, line := range lines {
		if strings.Count(line, ";") >= 2 {
			return true
		}
		// Check for arrow functions or lambda
		if strings.Contains(line, "=>") {
			return true
		}
		// Check for typical code brackets
		if strings.Contains(line, "{") && strings.Contains(line, "}") {
			return true
		}
	}

	return false
}

// showImage displays image preview
func (pp *PreviewPane) showImage(item clipboard.Item) {
	pp.copyBtn.Hide()
	pp.label.Hide()
	pp.scroll.Hide()
	pp.renderRichCheck.Hide()
	pp.fileActions.Hide()
	pp.downloadBtn.Hide() // shown again below on successful render
	pp.rawText = ""

	if item.ImageData == "" && item.ImageBlobKey == "" {
		pp.clear()
		return
	}

	// Use cached image if available (keyed by item ID, U6)
	if pp.cachedImageID == item.ID && pp.cachedImageResource != nil {
		pp.image.Resource = pp.cachedImageResource
		pp.image.Show()
		pp.downloadBtn.Show()
		pp.image.Refresh()
		pp.markRendered(item)
		return
	}

	// Resolve through the manager: blob-backed items have no inline
	// base64 any more (Phase 3).
	imageBytes, err := pp.manager.ImageBytes(&item)
	if err != nil {
		pp.showImageError(item, "Failed to load image data")
		return
	}

	if _, err := clipboard.ValidateImage(imageBytes); err != nil {
		pp.showImageError(item, "Invalid image format")
		return
	}

	// B8: show ONLY the image here. This previously also showed the
	// markdown info scroll, so image and text were drawn on top of
	// each other inside the same Stack container. (The cache-hit path
	// above already behaved this way; scroll stays hidden from the
	// top of showImage.) Format/size metadata remains available via
	// the item's CopyCount/size in the list row tooltip/future work —
	// correctness of the visual is the priority.
	pp.scroll.Hide()

	// Cache the image resource
	pp.cachedImageID = item.ID
	pp.cachedImageResource = fyne.NewStaticResource("preview", imageBytes)
	pp.image.Resource = pp.cachedImageResource
	pp.image.Show()
	pp.downloadBtn.Show()
	pp.image.Refresh()
	pp.markRendered(item)
}

// onDownloadImage saves the previewed image item to a file in
// PNG or JPEG format (chosen via the shared format dialog, same
// as the toolbar's Export). The item is resolved by ID at click
// time so a history change cannot download the wrong image.
func (pp *PreviewPane) onDownloadImage() {
	if pp.window == nil || pp.manager == nil || pp.currentID == "" {
		return
	}
	idx := pp.manager.FindIndexByID(pp.currentID)
	if idx < 0 {
		return
	}
	item, ok := pp.manager.GetItem(idx)
	if !ok || item.Type != clipboard.TypeImage {
		return
	}

	ShowImageFormatDialog(pp.window, func(selectedFormat string, err error) {
		if err != nil {
			return
		}
		defaultExtension := ".png"
		if selectedFormat == "jpeg" {
			defaultExtension = ".jpeg"
		}
		suggested := fmt.Sprintf("image_%s%s", time.Now().Format("20060102_150405"), defaultExtension)
		fileSave := dialog.NewFileSave(func(writer fyne.URIWriteCloser, err error) {
			if err != nil || writer == nil {
				return
			}
			defer writer.Close()
			formatToSave := selectedFormat
			switch strings.ToLower(filepath.Ext(writer.URI().Path())) {
			case ".jpg", ".jpeg":
				formatToSave = "jpeg"
			case ".png":
				formatToSave = "png"
			}
			if err := SaveImageToWriter(pp.manager, item, writer, formatToSave); err != nil {
				ShowNotification(fyne.CurrentApp(), fmt.Sprintf("Download failed: %v", err))
				return
			}
			ShowNotification(fyne.CurrentApp(), "Image downloaded")
		}, pp.window)
		fileSave.SetFileName(suggested)
		fileSave.Show()
	})
}

// showImageError displays an error for image preview
func (pp *PreviewPane) showImageError(item clipboard.Item, errMsg string) {
	pp.copyBtn.Hide()
	pp.label.Hide()
	pp.scroll.Hide()
	pp.renderRichCheck.Hide()
	pp.fileActions.Hide()
	pp.downloadBtn.Hide()
	pp.rawText = ""

	info := fmt.Sprintf(
		"**Image Error**\n\nCopied: %s\nSize: ~%d bytes\n\n❌ %s",
		item.Timestamp.Format("2006-01-02 15:04:05"),
		item.Size(),
		errMsg,
	)

	pp.setMarkdown(info)
	pp.scroll.Show()
	pp.scroll.ScrollToTop()
	pp.image.Hide()
	pp.markRendered(item)
}

// clear clears the preview
func (pp *PreviewPane) clear() {
	pp.rawText = ""
	pp.copyBtn.Hide()
	pp.downloadBtn.Hide()
	pp.hasSelection = false
	pp.lastItemID = ""
	pp.currentID = ""
	pp.renderRichCheck.Hide()
	pp.fileActions.Hide()
	pp.showPlaceholder()
	pp.image.Hide()
	pp.label.Hide()
	// Clear caches
	pp.cachedImageID = ""
	pp.cachedImageResource = nil
	pp.cachedMarkdown = ""
}

func (pp *PreviewPane) showPlaceholder() {
	pp.label.Hide()
	pp.setMarkdown("_Select an item to preview..._")
	pp.scroll.Show()
	pp.scroll.ScrollToTop()
}

func (pp *PreviewPane) setMarkdown(markdown string) {
	normalized := strings.ReplaceAll(markdown, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")

	// Force update - don't use cache for HTML content
	pp.text.Segments = nil
	pp.text.ParseMarkdown(normalized)
	pp.text.Refresh()
}

func (pp *PreviewPane) newMarkdownText(markdown string) *widget.RichText {
	normalized := strings.ReplaceAll(markdown, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	rt := widget.NewRichTextFromMarkdown(normalized)
	rt.Wrapping = fyne.TextWrapWord
	return rt
}

func (pp *PreviewPane) markRendered(item clipboard.Item) {
	pp.lastItemID = item.ID
	pp.lastItemType = item.Type
	pp.hasSelection = true
	pp.currentID = item.ID
}

// forceRefresh re-renders the current selection (used when the
// render-mode toggle flips).
func (pp *PreviewPane) forceRefresh() {
	pp.lastItemID = ""
	pp.Refresh()
}

// layoutSpacer is the expanding spacer in the preview header row:
// it pushes the trailing copy/file-action buttons to the pane's
// right edge. (This used to return an empty HBox, which expanded
// nowhere — the copy button hugged the "Render rich text" checkbox
// mid-row instead of aligning to the edge.)
func layoutSpacer() fyne.CanvasObject {
	return layout.NewSpacer()
}
