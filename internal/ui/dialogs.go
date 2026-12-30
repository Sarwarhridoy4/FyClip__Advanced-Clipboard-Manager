// File: internal/ui/dialogs.go
package ui

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif" // Register GIF decoder (clipboard images may be GIF)
	"image/jpeg"
	_ "image/jpeg" // Register decoder
	"image/png"
	_ "image/png" // Register decoder
	"io"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/clipboard"
	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/version"
)

// appCopyright is displayed in the About dialog. The app version itself
// is single-sourced from internal/version (see ShowAboutDialog).
const appCopyright = "© 2024-2026"

func getContactEmail() string {
	if email := os.Getenv("FYCLIP_CONTACT_EMAIL"); email != "" {
		return email
	}
	return "contact@example.com"
}

// ShowAboutDialog displays a professional about dialog with enhanced styling
func ShowAboutDialog(window fyne.Window, app fyne.App) {
	aboutWindow := app.NewWindow("About FyClip")
	aboutWindow.Resize(fyne.NewSize(480, 620))
	// Not fixed-size (U2): let it adapt to screen / text scaling.

	// Embedded app icon registered by the app layer; the previous
	// relative-path load broke whenever cwd was not the repo (U8).
	iconRes := appIconResource
	if iconRes == nil {
		iconRes = theme.FyneLogo()
	}
	appIconResource := iconRes
	appIcon := widget.NewIcon(appIconResource)
	appIcon.Resize(fyne.NewSize(80, 80))

	// Title with larger font
	title := widget.NewLabel("FyClip")
	title.Alignment = fyne.TextAlignCenter
	title.TextStyle = fyne.TextStyle{Bold: true}

	// Tagline
	tagline := widget.NewLabel("Advanced Clipboard Manager")
	tagline.Alignment = fyne.TextAlignCenter
	tagline.TextStyle.Italic = true

	// Version info
	versionLabel := widget.NewLabel(fmt.Sprintf("Version %s", version.Version))
	versionLabel.Alignment = fyne.TextAlignCenter
	versionLabel.TextStyle = fyne.TextStyle{Bold: true}

	// Main separator
	separator1 := widget.NewSeparator()

	// Description with better formatting
	descLabel := widget.NewLabel("A modular, high-performance clipboard manager\nbuilt with Go and Fyne.")
	descLabel.Alignment = fyne.TextAlignCenter
	descLabel.Wrapping = fyne.TextWrapWord

	// Features section with icons
	featuresTitle := widget.NewLabel("✨ Features")
	featuresTitle.Alignment = fyne.TextAlignCenter
	featuresTitle.TextStyle = fyne.TextStyle{Bold: true}

	// Create icon-based feature list
	featureList := container.NewVBox()
	featureItems := []struct {
		icon  fyne.Resource
		text string
	}{
		{theme.ContentCopyIcon(), "Clipboard History"},
		{theme.FileTextIcon(), "Rich Text/HTML Support"},
		{theme.FolderIcon(), "File Path History"},
		{theme.ConfirmIcon(), "Encrypted Storage"},
		{theme.DocumentCreateIcon(), "Snippets & Templates"},
		{theme.SearchIcon(), "Quick Panel (F1 / tray)"},
	}

	for _, item := range featureItems {
		icon := widget.NewIcon(item.icon)
		icon.Resize(fyne.NewSize(16, 16))
		label := widget.NewLabel(item.text)
		row := container.NewHBox(icon, widget.NewLabel(" "), label)
		featureList.Add(row)
	}

	// Wrap features in a card
	featuresCard := widget.NewCard("", "", container.NewPadded(featureList))

	// Developer section
	separator2 := widget.NewSeparator()
	devTitle := widget.NewLabel("👨‍💻 Developer")
	devTitle.Alignment = fyne.TextAlignCenter
	devTitle.TextStyle = fyne.TextStyle{Bold: true}

	devName := widget.NewLabel("Sarwar Hossain")
	devName.Alignment = fyne.TextAlignCenter
	devName.TextStyle = fyne.TextStyle{Bold: true}

	// Contact links with icons
	githubIcon := widget.NewIcon(theme.InfoIcon())
	githubIcon.Resize(fyne.NewSize(16, 16))
	githubLink := widget.NewHyperlink("GitHub", nil)
	_ = githubLink.SetURLFromString("https://github.com/Sarwarhridoy4")
	githubLink.Alignment = fyne.TextAlignCenter

	emailIcon := widget.NewIcon(theme.MailSendIcon())
	emailIcon.Resize(fyne.NewSize(16, 16))
	emailLink := widget.NewHyperlink("Email", nil)
	_ = emailLink.SetURLFromString("mailto:" + getContactEmail())
	emailLink.Alignment = fyne.TextAlignCenter

	contactBox := container.NewHBox(
		layout.NewSpacer(),
		container.NewHBox(githubIcon, githubLink),
		widget.NewLabel("   |   "),
		container.NewHBox(emailIcon, emailLink),
		layout.NewSpacer(),
	)

	// License and copyright
	separator3 := widget.NewSeparator()
	licenseLabel := widget.NewLabel("📄 MIT License")
	licenseLabel.Alignment = fyne.TextAlignCenter
	licenseLabel.TextStyle = fyne.TextStyle{Italic: true}

	copyrightLabel := widget.NewLabel(fmt.Sprintf("© %s Sarwar Hossain. All rights reserved.", appCopyright))
	copyrightLabel.Alignment = fyne.TextAlignCenter

	// Technology stack with icons
	techTitle := widget.NewLabel("Built With")
	techTitle.Alignment = fyne.TextAlignCenter
	techTitle.TextStyle = fyne.TextStyle{Bold: true}

	techList := container.NewVBox()
	techItems := []struct {
		icon  fyne.Resource
		text string
	}{
		{theme.FileTextIcon(), "Go (see go.mod)"},
		{theme.FyneLogo(), "Fyne v2"},
		{theme.ConfirmIcon(), "AES-256-GCM Encryption"},
	}

	for _, item := range techItems {
		icon := widget.NewIcon(item.icon)
		icon.Resize(fyne.NewSize(16, 16))
		label := widget.NewLabel(item.text)
		label.Alignment = fyne.TextAlignLeading
		row := container.NewHBox(icon, widget.NewLabel(" "), label)
		techList.Add(row)
	}

	// Wrap tech stack in a card
	techCard := widget.NewCard("", "", container.NewPadded(techList))

	// Close button
	closeBtn := widget.NewButton("Close", func() {
		aboutWindow.Close()
	})
	closeBtn.Importance = widget.HighImportance

	// Main content - organized with proper spacing
	content := container.NewVBox(
		container.NewHBox(layout.NewSpacer(), appIcon, layout.NewSpacer()),
		container.NewPadded(title),
		tagline,
		versionLabel,
		separator1,
		descLabel,
		container.NewPadded(featuresTitle),
		container.NewPadded(featuresCard),
		separator2,
		container.NewPadded(devTitle),
		devName,
		contactBox,
		separator3,
		container.NewPadded(techTitle),
		techCard,
		separator3,
		licenseLabel,
		copyrightLabel,
		container.NewPadded(closeBtn),
	)

	// Scroll container for smaller screens
	scrollContent := container.NewScroll(content)
	scrollContent.SetMinSize(fyne.NewSize(480, 620))

	aboutWindow.SetContent(scrollContent)
	aboutWindow.CenterOnScreen()
	aboutWindow.Show()
}

// notificationsEnabled gates OS-level notifications (config
// EnableNotifications, wired in U8). Defaults to enabled.
var notificationsEnabled atomic.Bool

func init() {
	notificationsEnabled.Store(true)
}

// SetNotificationsEnabled enables/disables OS notifications (U9).
// In-app status-bar feedback is unaffected.
func SetNotificationsEnabled(enabled bool) {
	notificationsEnabled.Store(enabled)
}

// NotificationsEnabled reports the current OS-notification gate.
func NotificationsEnabled() bool {
	return notificationsEnabled.Load()
}

// statusMessageHook, when set (by MainWindow), receives foreground
// feedback such as "Item pinned!" and shows it transiently in the
// status bar instead of firing an OS notification for every click
// (U9). Background events (update available, errors from the app
// layer) still use OS notifications via SendNotification directly.
var statusMessageHook func(string)

// SetStatusMessageHook registers the in-app feedback sink.
func SetStatusMessageHook(hook func(string)) {
	statusMessageHook = hook
}

// ShowNotification shows transient feedback. With a status hook
// registered (normal app operation) the message goes to the status
// bar; otherwise it falls back to an OS notification, gated by
// SetNotificationsEnabled.
func ShowNotification(app fyne.App, message string) {
	if statusMessageHook != nil {
		statusMessageHook(message)
		return
	}
	if !notificationsEnabled.Load() {
		return
	}
	if app != nil {
		app.SendNotification(&fyne.Notification{
			Title:   "FyClip",
			Content: message,
		})
	}
}

// appIconResource is the embedded application icon, registered by
// the app layer (U8). The About dialog previously loaded it from a
// relative filesystem path, which broke when installed.
var appIconResource fyne.Resource

// SetAppIconResource registers the embedded app icon for dialogs.
func SetAppIconResource(res fyne.Resource) {
	appIconResource = res
}

// ShowPopup displays a temporary popup message
func ShowPopup(window fyne.Window, message string, duration time.Duration) {
	if window == nil || window.Canvas() == nil {
		return
	}

	popupContent := widget.NewCard("", "", widget.NewLabel(message))
	popup := widget.NewPopUp(popupContent, window.Canvas())

	contentPos := window.Content().Position()
	popupPos := contentPos.Add(fyne.NewPos(10, 40))
	popup.Move(popupPos)
	popup.Resize(fyne.NewSize(200, 60))
	popup.Show()

	time.AfterFunc(duration, func() {
		fyne.Do(func() {
			popup.Hide()
		})
	})
}

// ShowImageFormatDialog shows a dialog to select the image format (PNG/JPEG)
func ShowImageFormatDialog(window fyne.Window, callback func(format string, err error)) {
	selectedFormat := "png" // Default to PNG

	radio := widget.NewRadioGroup([]string{"PNG", "JPEG"}, func(s string) {
		if s == "JPEG" {
			selectedFormat = "jpeg"
		} else {
			selectedFormat = "png"
		}
	})
	radio.SetSelected("PNG") // Set initial selection

	dialog.ShowCustomConfirm(
		"Select Image Format",
		"Save",
		"Cancel",
		radio,
		func(confirmed bool) {
			if confirmed {
				callback(selectedFormat, nil)
			} else {
				callback("", fmt.Errorf("format selection cancelled"))
			}
		},
		window,
	)
}

// SaveImageToWriter encodes an image item to w in the requested
// format ("png" or "jpeg"/"jpg"). Bytes are resolved via the
// manager so blob-backed items (Phase 3) export correctly.
// Writing through the caller's writer (e.g. a file-save dialog's
// URIWriteCloser) avoids reopening the chosen path with os.Create,
// which could fail on Windows while the dialog holds it open.
func SaveImageToWriter(mgr *clipboard.Manager, item clipboard.Item, w io.Writer, format string) error {
	if item.Type != clipboard.TypeImage {
		return fmt.Errorf("no image data available")
	}
	if mgr == nil {
		return fmt.Errorf("no image data available")
	}
	data, err := mgr.ImageBytes(&item)
	if err != nil {
		return fmt.Errorf("failed to load image: %w", err)
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("failed to decode image format: %w", err)
	}

	switch strings.ToLower(format) {
	case "png":
		if err := png.Encode(w, img); err != nil {
			return fmt.Errorf("failed to encode PNG: %w", err)
		}
	case "jpeg", "jpg":
		if err := jpeg.Encode(w, flattenOnWhite(img), &jpeg.Options{Quality: 95}); err != nil {
			return fmt.Errorf("failed to encode JPEG: %w", err)
		}
	default:
		return fmt.Errorf("unsupported format: %s", format)
	}
	return nil
}

// SaveImage saves an image item to a file path in the requested
// format. Prefer SaveImageToWriter when a writer is already open.
func SaveImage(mgr *clipboard.Manager, item clipboard.Item, filename, format string) error {
	file, err := os.Create(filename)
	if err != nil {
		return fmt.Errorf("failed to create file: %w", err)
	}
	defer file.Close()
	return SaveImageToWriter(mgr, item, file, format)
}

// flattenOnWhite composites an image onto an opaque white
// background for JPEG encoding (JPEG has no transparency; Go's
// encoder would otherwise render transparent pixels black).
// Opaque images are returned unchanged.
func flattenOnWhite(src image.Image) image.Image {
	if o, ok := src.(interface{ Opaque() bool }); ok && o.Opaque() {
		return src
	}
	bounds := src.Bounds()
	dst := image.NewRGBA(bounds)
	draw.Draw(dst, bounds, &image.Uniform{color.White}, image.Point{}, draw.Src)
	draw.Draw(dst, bounds, src, bounds.Min, draw.Over)
	return dst
}

// ShowFeaturesDialog displays a professional dialog with feature descriptions
func ShowFeaturesDialog(window fyne.Window, app fyne.App) {
	featuresWindow := app.NewWindow("Features Guide")
	featuresWindow.Resize(fyne.NewSize(550, 650))
	// Not fixed-size (U2): the old fixed 550x650 dialog clipped on
	// small screens / large text scaling.

	// Title with styling
	title := widget.NewLabel("FyClip Features Guide")
	title.Alignment = fyne.TextAlignCenter
	title.TextStyle = fyne.TextStyle{Bold: true}

	// Main separator
	separator := widget.NewSeparator()

	// Features list with icons and descriptions
	features := []struct {
		icon        fyne.Resource
		name        string
		description string
	}{
		{
			icon:        theme.ContentCopyIcon(),
			name:        "Clipboard History",
			description: "Automatically captures and stores all clipboard content (text, images, HTML, files). Access your history anytime from the main window or the Quick Panel (F1 while FyClip is focused, or from the system tray).",
		},
		{
			icon:        theme.ConfirmIcon(),
			name:        "Pin/Unpin Items",
			description: "Pin important items to keep them at the top of your history. Pinned items are never automatically cleared.",
		},
		{
			icon:        theme.RadioButtonIcon(),
			name:        "Pinned Only Filter",
			description: "Toggle between showing all items or only pinned favorites. Quickly access your most important clipboard entries.",
		},
		{
			icon:        theme.MediaPauseIcon(),
			name:        "Pause Monitoring",
			description: "Temporarily pause clipboard monitoring for 5 minutes (click Resume to resume immediately). Useful when copying sensitive information you don't want stored.",
		},
		{
			icon:        theme.SearchIcon(),
			name:        "Search",
			description: "Search through your clipboard history by content. Quickly find specific items you copied earlier.",
		},
		{
			icon:        theme.FileIcon(),
			name:        "Preview Pane",
			description: "View detailed preview of selected items. Supports text (with automatic JSON pretty-printing and code detection), images, HTML, and file information.",
		},
		{
			icon:        theme.DocumentSaveIcon(),
			name:        "Export",
			description: "Export selected items to files. Text items are saved as .txt files, images can be saved as PNG or JPEG.",
		},
		{
			icon:        theme.DocumentCreateIcon(),
			name:        "Snippets",
			description: "Create and manage text snippets for quick insertion. Use abbreviations for faster access.\n\nTemplate Variables:\n• {{date}} - Current date (YYYY-MM-DD)\n• {{time}} - Current time (HH:MM:SS)\n• {{datetime}} - Full date and time\n• {{year}} - Current year\n• {{month}} - Current month (01-12)\n• {{day}} - Current day (01-31)\n• {{clipboard}} - Current clipboard content\n\nTo use: Click Snippets button in toolbar, select a snippet, and click Use to copy to clipboard.",
		},
		{
			icon:        theme.SearchReplaceIcon(),
			name:        "Quick Panel",
			description: "Access clipboard history quickly: press F1 while FyClip is focused, or choose Quick Paste from the system tray. Use ↑/↓ to move and Enter to paste.",
		},
		{
			icon:        theme.DeleteIcon(),
			name:        "Clear History",
			description: "Clear all unpinned items from history. Pinned items are preserved for future use.",
		},
		{
			icon:        theme.ViewRefreshIcon(),
			name:        "Refresh",
			description: "Manually refresh the clipboard history list. Useful if items aren't updating automatically.",
		},
		{
			icon:        theme.DownloadIcon(),
			name:        "Auto Update",
			description: "Check for the latest release and, if one is available, download and install it from Help > Check for Updates in the menu bar. Terminal equivalents: 'fyclip --check-update' to check for updates and 'fyclip --update' to download and install the latest version.",
		},
	}

	// Create feature cards with icons
	var featureCardList []fyne.CanvasObject
	for _, f := range features {
		// Feature icon
		icon := widget.NewIcon(f.icon)
		icon.Resize(fyne.NewSize(18, 18))

		// Feature name
		nameLabel := widget.NewLabel(f.name)
		nameLabel.TextStyle = fyne.TextStyle{Bold: true}
		nameLabel.Wrapping = fyne.TextWrapOff

		// Feature description
		descLabel := widget.NewLabel(f.description)
		descLabel.Wrapping = fyne.TextWrapWord

		// Use grid layout for horizontal arrangement: icon | name | description
		gridContent := container.NewGridWithRows(1,
			icon,
			container.NewPadded(nameLabel),
			descLabel,
		)

		// Wrap in a card for professional look
		card := widget.NewCard("", "", container.NewPadded(gridContent))
		featureCardList = append(featureCardList, card)
	}

	// Close button
	closeBtn := widget.NewButton("Close", func() {
		featuresWindow.Close()
	})
	closeBtn.Importance = widget.HighImportance

	// Main content
	content := container.NewVBox(
		title,
		separator,
	)
	for _, card := range featureCardList {
		content.Add(card)
	}
	content.Add(container.NewPadded(closeBtn))

	// Scroll container for smaller screens
	scrollContent := container.NewScroll(content)
	scrollContent.SetMinSize(fyne.NewSize(550, 650))

	featuresWindow.SetContent(scrollContent)
	featuresWindow.CenterOnScreen()
	featuresWindow.Show()
}
