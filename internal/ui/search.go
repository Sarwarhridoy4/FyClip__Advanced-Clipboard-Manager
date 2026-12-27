// File: internal/ui/search.go
package ui

import (
	"fmt"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/clipboard"
)

// Preference keys for persisted search-mode options (Phase 3).
const (
	prefSearchCase  = "search_case_sensitive"
	prefSearchRegex = "search_regex_enabled"
	prefSearchFuzzy = "search_fuzzy_enabled"
)

// SearchBar provides search functionality (U5): debounced input,
// inline result count, search-mode options (case-sensitive / regex /
// fuzzy — previously implemented in the manager with zero UI
// callers), and regex validation errors surfaced instead of silently
// degrading to substring matches.
type SearchBar struct {
	manager  *clipboard.Manager
	list     *HistoryList
	entry    *widget.Entry
	clearBtn *widget.Button
	optsBtn  *widget.Button
	countLbl *widget.Label
	errLbl   *widget.Label
	root     *fyne.Container

	debounce *time.Timer
}

// NewSearchBar creates a new search bar.
func NewSearchBar(manager *clipboard.Manager, list *HistoryList) *SearchBar {
	sb := &SearchBar{
		manager: manager,
		list:    list,
	}
	sb.restoreOptions()

	sb.entry = widget.NewEntry()
	sb.entry.SetPlaceHolder("Search clipboard history... (Ctrl+F)")
	sb.entry.OnChanged = sb.onSearchChanged
	sb.entry.OnSubmitted = func(string) {
		sb.stopDebounce()
		sb.applySearch(sb.entry.Text)
	}

	sb.clearBtn = widget.NewButtonWithIcon("", theme.ContentClearIcon(), func() {
		sb.stopDebounce()
		sb.entry.SetText("")
		sb.applySearch("")
		if sb.list != nil {
			sb.list.UnselectAll()
		}
	})
	sb.clearBtn.Importance = widget.LowImportance

	sb.optsBtn = widget.NewButtonWithIcon("Aa", theme.MenuIcon(), sb.showOptions)
	sb.optsBtn.Importance = widget.LowImportance

	sb.countLbl = widget.NewLabel("")
	sb.countLbl.TextStyle.Italic = true

	sb.errLbl = widget.NewLabel("")
	sb.errLbl.Hide()

	row := container.NewBorder(nil, nil, sb.countLbl, container.NewHBox(
		withTooltip(sb.optsBtn, "Search options"),
		withTooltip(sb.clearBtn, "Clear search"),
	), sb.entry)
	sb.root = container.NewVBox(sb.errLbl, row)

	return sb
}

// restoreOptions loads persisted search-mode toggles into the
// manager (Phase 3: previously reset to defaults every restart).
func (sb *SearchBar) restoreOptions() {
	prefs := searchPreferences()
	if prefs == nil {
		return
	}
	opts := sb.manager.GetSearchOptions()
	if opts == nil {
		opts = clipboard.DefaultSearchOptions()
	}
	opts.CaseSensitive = prefs.Bool(prefSearchCase, false)
	opts.RegexEnabled = prefs.Bool(prefSearchRegex, false)
	opts.FuzzyEnabled = prefs.Bool(prefSearchFuzzy, false)
	sb.manager.SetSearchOptions(opts)
}

// saveOptions persists the current search-mode toggles.
func (sb *SearchBar) saveOptions() {
	prefs := searchPreferences()
	if prefs == nil {
		return
	}
	opts := sb.manager.GetSearchOptions()
	if opts == nil {
		return
	}
	prefs.SetBool(prefSearchCase, opts.CaseSensitive)
	prefs.SetBool(prefSearchRegex, opts.RegexEnabled)
	prefs.SetBool(prefSearchFuzzy, opts.FuzzyEnabled)
}

func searchPreferences() fyne.Preferences {
	if app := fyne.CurrentApp(); app != nil {
		return app.Preferences()
	}
	return nil
}

// Build returns the search widget.
func (sb *SearchBar) Build() fyne.CanvasObject {
	sb.Refresh()
	return sb.root
}

// Refresh updates the result count and the options-button state;
// called on every UI refresh so counts stay live as history changes.
func (sb *SearchBar) Refresh() {
	if sb.countLbl != nil {
		sb.countLbl.SetText(fmt.Sprintf("%d results", sb.manager.GetFilteredCount()))
	}
	if sb.optsBtn != nil {
		opts := sb.manager.GetSearchOptions()
		active := opts != nil && (opts.CaseSensitive || opts.RegexEnabled || opts.FuzzyEnabled)
		if active {
			sb.optsBtn.Importance = widget.HighImportance
		} else {
			sb.optsBtn.Importance = widget.LowImportance
		}
		sb.optsBtn.Refresh()
	}
}

func (sb *SearchBar) stopDebounce() {
	if sb.debounce != nil {
		sb.debounce.Stop()
		sb.debounce = nil
	}
}

// onSearchChanged debounces keystrokes by 150 ms (U5) instead of
// running a full history scan per keystroke.
func (sb *SearchBar) onSearchChanged(query string) {
	sb.stopDebounce()
	sb.debounce = time.AfterFunc(150*time.Millisecond, func() {
		fyne.Do(func() { sb.applySearch(query) })
	})
}

// applySearch validates (regex), applies the query, and updates the
// result count + error label.
func (sb *SearchBar) applySearch(query string) {
	opts := sb.manager.GetSearchOptions()
	if opts != nil && opts.RegexEnabled && query != "" {
		if err := clipboard.ValidateSearchPattern(query); err != nil {
			sb.errLbl.SetText(fmt.Sprintf("Invalid regex: %v", err))
			sb.errLbl.Show()
			sb.root.Refresh()
		} else {
			sb.errLbl.Hide()
		}
	} else {
		sb.errLbl.Hide()
	}
	sb.manager.SetSearch(query)
	if sb.list != nil {
		sb.list.UnselectAll()
		sb.list.Refresh()
	}
	sb.Refresh()
}

// showOptions pops up the search-mode toggles (U5): case-sensitive,
// regex and fuzzy matching, wired to the manager options that
// previously had no UI callers.
func (sb *SearchBar) showOptions() {
	opts := sb.manager.GetSearchOptions()
	if opts == nil {
		opts = clipboard.DefaultSearchOptions()
	}

	caseChk := widget.NewCheck("Case-sensitive (Aa)", nil)
	caseChk.SetChecked(opts.CaseSensitive)
	caseChk.OnChanged = func(checked bool) {
		cur := sb.manager.GetSearchOptions()
		cur.CaseSensitive = checked
		sb.manager.SetSearchOptions(cur)
		sb.saveOptions()
		sb.applySearch(sb.entry.Text)
	}

	regexChk := widget.NewCheck("Regex (.*)", nil)
	regexChk.SetChecked(opts.RegexEnabled)
	regexChk.OnChanged = func(checked bool) {
		cur := sb.manager.GetSearchOptions()
		cur.RegexEnabled = checked
		sb.manager.SetSearchOptions(cur)
		sb.saveOptions()
		sb.applySearch(sb.entry.Text)
	}

	fuzzyChk := widget.NewCheck("Fuzzy (subsequence)", nil)
	fuzzyChk.SetChecked(opts.FuzzyEnabled)
	fuzzyChk.OnChanged = func(checked bool) {
		cur := sb.manager.GetSearchOptions()
		cur.FuzzyEnabled = checked
		sb.manager.SetSearchOptions(cur)
		sb.saveOptions()
		sb.applySearch(sb.entry.Text)
	}

	content := container.NewVBox(
		widget.NewLabel("Search options"),
		caseChk,
		regexChk,
		fuzzyChk,
	)
	if fyne.CurrentApp() == nil {
		return
	}
	canvas := fyne.CurrentApp().Driver().CanvasForObject(sb.optsBtn)
	if canvas == nil {
		return
	}
	popup := widget.NewPopUp(container.NewPadded(content), canvas)
	size := popup.MinSize()
	pos := sb.optsBtn.Position()
	popup.Resize(fyne.NewSize(size.Width+16, size.Height+16))
	popup.ShowAtPosition(fyne.NewPos(pos.X, pos.Y+sb.optsBtn.Size().Height))
}

// Focus sets focus to the search entry.
func (sb *SearchBar) Focus(window fyne.Window) {
	if sb.entry != nil && window != nil {
		window.Canvas().Focus(sb.entry)
	}
}

// Clear clears the search input.
func (sb *SearchBar) Clear() {
	sb.stopDebounce()
	if sb.entry != nil {
		sb.entry.SetText("")
	}
	sb.applySearch("")
}
