# FyClip Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [2.10.1] - 2026-12-30

### Added
- **RPM Package**: Releases now include an RPM package (`fyclip-<version>-1.<arch>.rpm`) for Fedora/RHEL-family distros, built by the new `build-rpm.sh` (with `fyclip.spec`) in the Linux release workflow alongside the .deb and AppImage; the workflow also ISA-verifies the RPM binary like the others

## [2.10.0] - 2026-12-30

### Added
- **Image Download (PNG/JPEG)**: Image previews now have a Download button in the preview header that saves the image as PNG or JPEG (after the same format choice as Export), instead of having to go through the toolbar's More → Export menu

### Fixed
- **Image Export Reliability**: Export/download now encode directly to the save dialog's writer instead of reopening the chosen path (which could fail on Windows while the dialog held the file open); JPEG exports flatten transparency onto white instead of black; GIF clipboard images can now be decoded for export

## [2.9.1] - 2026-12-30

### Fixed
- **AppImage File Name**: The AppImage is now named `FyClip.AppImage` (application name only) instead of `fyclip_<version>_<arch>.AppImage`, per AppImageHub naming rules — version/architecture suffixes are rejected there and the stable name works across releases
- **Windows Console Window**: The Windows build is now a GUI-subsystem binary (`-H=windowsgui`), so launching FyClip shows only the GUI — no cmd/console window opens beside it (log output is no longer visible on Windows)
- **Windows Taskbar Icon**: The Windows exe now embeds the app icon and version info (goversioninfo-generated `.syso` from `versioninfo.json`), so the taskbar, Alt-Tab, and Explorer show the FyClip icon instead of the default Go icon; `icon.ico` was regenerated from `icon.png` with all standard sizes (16–256px, previously 32px only)

## [2.9.0] - 2026-12-29

### Added
- **Quick Paste Overlay**: Replaced modal quick-paste dialog with a larger floating popup overlay
  - Shows up to 15 recent items instead of 9
  - Opens centered at top of window like Windows+V
  - Keyboard navigation: ↑↓ to move, Enter to select, Esc to close
  - Selected item is highlighted with primary theme color
- **Quick Paste from System Tray**: Added Quick Paste option to system tray menu for fast access while app is running
- **Equal-Width Toolbar Buttons**: Toolbar rows now use grid layout so buttons share equal width
- **Simplified Date Filtering**: Replaced custom calendar widget with straightforward From/To date inputs in YYYY-MM-DD format

### Fixed
- **Misaligned Buttons**: Bottom toolbar buttons are now laid out in an equal-width grid spanning the full window width instead of clustering at natural widths on the left with dead space trailing; the per-row pin button is anchored to the trailing edge of every history row (previously its position wandered with the length of the title/meta text); the preview pane's copy button is aligned to the right edge of the header row (its spacer was an empty container that expanded nowhere, so the button hugged the "Render rich text" checkbox)
- Fixed release binaries refusing to start on pre-Haswell CPUs ("CPU ISA level is lower than required"): the release workflow now builds on Ubuntu 22.04 (baseline x86-64) instead of `ubuntu-latest` (26.04, which marks cgo binaries x86-64-v3), pins `GOAMD64=v1` / `-march=x86-64`, `build.sh` no longer bundles glibc into the AppImage, and CI verifies with `readelf` that no release binary or bundled library requires above x86-64-v1.
- **Quick Paste Keyboard Handling**: Navigation keys no longer fall through to main list when quick paste popup is open
- **Clipboard Image Limits**: Reject oversized image dimensions before thumbnail generation and preview decoding
- **Bounded Clipboard Reads**: Limit Linux clipboard subprocess output and reject oversized monitored text, image, and HTML payloads
- **Backup Validation**: Validate backup versions, checksums, item counts, and item contents before restore
- **Stored Item Validation**: Validate restored items and stored history records before using or saving them
- **Update Download Safety**: Restrict release URLs and redirects to approved HTTPS GitHub hosts, cap download and extraction sizes, and reject unsafe archive paths
- **Update Integrity**: Require and verify the SHA-256 digest published for a release asset before installation
- **Regex Cache Limits**: Bound regex pattern length and cache growth
- **Linux Packaging**: Correct hicolor icon paths and install only screenshots that exist in the source tree
- **Build Version Metadata**: Pass version and build-time values through the correct Go linker variable names

### Security
- Keep legacy storage encryption keys intact instead of replacing them without re-encrypting the saved history
- Create update downloads in private temporary directories and extract archives without following unsafe paths
- Bound reads for history, snippets, backup files, and release metadata

## [2.8.0] - 2026-12-27

### Added
- **Tests CI Workflow**: New `Tests` workflow (`go vet`, build, `go test` under Xvfb, targeted race-detector runs) on pull requests to `production` — previously no checks ran for `production` PRs
- **Documentation Updates**: README/CHANGELOG/`PERFORMANCE_SUGGESTIONS.md`/`IMPROVEMENT.md` brought in line with the merged fixes; in-app About/Features dialogs no longer advertise a global Ctrl+Shift+V hotkey (Quick Panel is F1-while-focused or tray) and single-source the app version from `internal/version`

#### Audit follow-up — UI/UX & performance (IMPROVEMENT.md §3/§4, PR #117)
- **Real Settings Dialog**: Theme, start-minimized, OS notifications, monitoring interval, pause duration and history limit — persisted to `config.json`, applied live, and now actually consumed at startup (`MaxHistoryItems` was previously ignored; `PauseDuration` default is now 5m, matching the old hardcoded button behavior)
- **Undo for Deletions**: Delete, Clear History and bulk delete keep a 30-second trash buffer with a status-bar **Undo** button
- **Quick Panel Type-to-Filter**: The panel is now a launcher — type to filter, ↑↓ navigate, Enter paste, Esc close; size clamped to the window; rows show relative time
- **Richer History Rows**: Two-line rows with the item thumbnail (generated in the background), category, absolute date, size and copy count; empty/no-match states explain themselves
- **Search Upgrades**: 150 ms debounce, inline result count, `Aa` options popover wiring case-sensitive/regex/fuzzy modes (previously engine-only), invalid regexes report an inline error
- **Preview**: Plain-text rendering by default with a "Render rich text" toggle (JSON pretty-print/code banners are opt-in); file items gain **Open folder** and **Copy path** actions; snippet/preview copies route through the manager
- **Toolbar Collapse**: One primary row (Copy, Pin, Delete, Pinned Only, Pause, Quick Panel, Select, More) with everything else in the More menu; toggle labels are stable (state shown by icon/importance); menu items show their shortcuts
- **Window Memory**: Size and list/preview split offset persist across restarts; `StartMinimized` starts tray-only; narrow windows stack list over preview; About/Features dialogs are resizable; embedded app icon in About
- **Status Bar Feedback**: Everyday actions report transiently in the status bar instead of firing OS notifications (gated by the new notifications setting for background events); status shows active filters, paused-remaining time and storage size
- **Snippet Editor**: Multi-line content entry, Edit support, in-place list refresh (no more dialog recursion)
- **Corrupt History Recovery**: An unreadable history file is quarantined to `clipboard_history.json.corrupt-<timestamp>` and the app starts empty instead of exiting
- **Adaptive Monitoring**: Polling backs off from the base interval to 2 s while idle (instant reset on change) with `bytes.Equal` change detection before hashing; saves use shape-only validation and gzip BestSpeed; category detection uses precompiled regexes on a 4 KB sample
- **Dead Code Removed**: `CheckMemoryPressure` (no callers; ran GC under the manager lock) and the `ItemPool` (objects never returned, fields left stale) are deleted

#### Phase 3 — event-driven monitoring, global hotkey, blob storage (PR #118)
- **Event-Driven Clipboard Monitoring**: clipboard changes are now detected by platform events where available — `wl-paste --watch` (Wayland), XFixes selection-owner events (X11), `WM_CLIPBOARDUPDATE` (Windows), NSPasteboard `changeCount` (macOS) — instead of polling reads. A 30 s safety tick guards against missed events; adaptive polling (300 ms → 2 s) remains as the fallback, and no clipboard reads happen while paused
- **Global Hotkey Ctrl+Shift+V**: the Quick Panel now opens from any application (X11 grab, `RegisterHotKey`, or Carbon on macOS), toggleable in Settings (persisted). Best-effort: on a pure-Wayland session the grab may be unavailable, in which case F1-while-focused and the tray menu still work — the log says which happened
- **Image Blob Storage**: image payloads moved out of the history JSON into content-addressed, encrypted blobs under `~/.fyclip/blobs/` (keyed by SHA-256). Unchanged images are never rewritten on save; unreferenced blobs are pruned automatically; backups still export self-contained inline images
- **Streaming Saves**: history writes stream JSON → gzip → chunked AES-GCM → temp file → atomic rename (peak extra memory ≈ one 64 KiB chunk) instead of materialising the whole history several times over. The new `FCLIPENC` format still loads; pre-upgrade single-shot history files load via the legacy path and migrate on first save
- **Row Context Menu & Double-Click Copy**: right-clicking a history row offers Copy, Pin/Unpin, Copy Path (files) and Delete; double-clicking copies the row
- **Smaller Leftovers**: button tooltips, persisted search-mode options (Aa/regex/fuzzy), list/preview split now switches orientation live on resize, window geometry also saved on tray Quit, and `auto_save_interval` is finally wired (config + Settings, default 5 s) with flush-on-shutdown retained

### Fixed
- **Double-Shutdown Panic**: tray Quit followed by app exit called `Manager.Shutdown` twice, closing the shutdown channel a second time (panic). Shutdown is now idempotent via `sync.Once`
- **Tray Stale-Index Copy**: Tray recent items captured the filtered index at menu-build time, so a new copy arriving before the click pasted the wrong item; items are now resolved by ID at click time
- **Quick Panel Arrow Navigation**: `Navigate` called `List.Select`, which fires `OnSelected` and pasted+closed the panel on the first arrow press
- **Selection After Search**: Searching reset selection to -1, so Enter yielded "No item selected!"; selection is now preserved by item ID or falls back to the first match (Space no longer copies outside selection mode; `Ctrl+Enter` copies and hides)
- **Reversed Date Range**: From-after-To now reports an error instead of silently swapping bounds
- **Backup/Restore Freeze**: Exports/imports run off the UI thread with a progress dialog
- **Audit Bug Fixes (IMPROVEMENT.md §2, PR #115)**: Pin/copy-count changes are now reliably persisted (dirty-flag generation tracking); `BulkDelete`/`DeleteMultiple` remove exactly the selected items in one pass instead of deleting through a stale index map; `GetItem`/`GetSelected` no longer mutate state under a read lock (data race, and scrolling counted as LRU use); case-sensitive and regex search now match against the original-case content; the Pause button actually resumes monitoring; the toolbar theme choice is detected correctly and persisted to `config.json`; image preview no longer overlays info text on the image; Unicode-unsafe byte truncation fixed in search and the Quick Panel
- **Keyboard Focus**: Removed the 100ms focus-stealing goroutine and `FocusLost` self-refocus that swallowed characters typed into the Search entry; keyboard focus is restored explicitly after a list selection
- **Date Filter Validation**: Malformed `YYYY-MM-DD` input now shows an error instead of silently clearing the filter; the Settings dialog offers the actual current history limit instead of defaulting to 1000

## [2.3.0] - 2026-07-13

### Added
- **Calendar Date Sorting**: Sort clipboard history by calendar date from the toolbar or View menu
- **Date Range Filtering**: Filter history by exact date or date range using a custom selectable calendar picker
  - Open the date picker from the toolbar `Filter Date` button
  - Click once to set start date, click again to set end date
  - Apply filters to show only history from selected range
  - Pinned items remain on top while unpinned items are filtered by date
- **Date Filter UI State**: Toolbar button shows active state when a date filter is applied

### Fixed
- **Tray Icon Persistence**: Re-apply tray icon when the system tray menu is rebuilt to prevent icon from disappearing on some Linux desktops
- **Storage Migration**: Fixed undeclared `newKey` variable in storage key migration path
- **Calendar Month Navigation**: Month/year header now updates correctly when navigating between months in the date picker

## [2.2.3] - 2026-07-04

### Fixed
- **DBus Tray Menu Error**: Fixed "wire format error: input has a null char('\000') in string" in StatusNotifierItem menu
  - Strip null bytes from `DisplayText()` output before passing to system tray menu items

### Added
- **Preview Panel Timestamp**: Show copied item date/time in preview pane for all item types
  - Text, HTML/code, and file preview panes now display "Copied: YYYY-MM-DD HH:MM:SS"
  - Image preview already had this; consistent display across all types

## [2.2.2] - 2026-04-30

### Changed
- Updated release metadata and packaging version references across the project
- Refreshed embedded application version to `2.2.2`

## [2.2.1] - 2026-04-04

### Fixed
- **Notification Crash**: Fixed crash when showing notification if command exits quickly (nil pointer dereference)
- **False Duplicate Detection**: Fixed false "already running" detection when lock file contains PID of different system process
- **Stale Lock Detection**: Improved stale lock file detection on Linux by validating /proc/PID/exe symlink exists

## [2.2.0] - 2026-03-31

### Added
- **Snap Store Support**: Added Snap package configuration for Ubuntu Snap Store
  - Created `snap/snapcraft.yaml` with complete metadata and dependencies
  - Added desktop entry file and application icon for snap package
  - Included 5 application screenshots for Snap Store listing
  - Added `SNAP_STORE_SUBMISSION.md` with build and publish instructions
  - Updated `.gitignore` to exclude `*.snap` build artifacts
  - Updated `readme.md` with Snap installation instructions

## [2.2.0] - 2026-03-25

### Fixed
- **Update Checker**: Fixed update checker to read version from embedded version.go file instead of FyneApp.toml
  - Created `internal/version/version.go` file that gets generated during build with version embedded
  - Updated `main.go` to use version from `internal/version` package
  - Updated `internal/ui/update_dialogs.go` to use version from `internal/version` package
  - Updated `build.sh` to generate `version.go` file with version embedded during build process
  - Version comparison now uses exact string matching instead of semantic version parsing
  - Shows "You are using the latest version!" when current version matches GitHub tag
  - Shows "Update Available!" when versions don't match
  - Fixed issue where installed Debian package showed version as "dev" instead of actual version
- **Update Installation**: Fixed update installation not showing logs or completing
  - Installation commands now capture output instead of sending to stdout/stderr
  - Added installation progress dialog with real-time log display
  - Fixed window reference issue causing popup to disappear
  - Added `GetOutput()` method to retrieve captured installation logs
  - Updated `installDeb()` to use `pkexec` (graphical sudo) for password prompt in UI
  - Updated `installExe()`, `installMsi()`, `installDmg()`, `installZip()` to capture output
  - Added logging to track download and installation progress

### Added
- **Single Instance Protection**: Prevents multiple FyClip instances from running simultaneously
  - Uses lock file mechanism to detect existing instances
  - Lock file location: `~/.local/share/FyClip/.fyclip.lock` (Linux), `%LOCALAPPDATA%/FyClip/` (Windows), `~/Library/Application Support/FyClip/` (macOS)
  - Automatically handles stale lock files from crashed instances
  - Shows system notification when another instance is already running
    - Linux: Critical urgency notification via `shownotification`
    - Windows: PowerShell toast notification
    - macOS: `osascript` notification

### Performance
- **Image Thumbnails**: Added 150x150px thumbnails for efficient memory usage
  - List view displays thumbnails instead of full images
  - Preview pane shows full images when requested
  - Generates thumbnails automatically for captured images
  - Backward compatibility: auto-generates thumbnails for existing items on load
  - Expected: 50-80% memory reduction for image-heavy clipboard history
- **Storage Compression**: Added gzip compression before encryption
  - Compresses JSON data before AES-256-GCM encryption
  - Decompresses after decryption on load
  - Backward compatibility: handles both compressed and uncompressed data
  - Expected: 30-60% reduction in storage file size
- **JSON Optimization**: Removed indentation whitespace from saved JSON
  - Changed from `json.MarshalIndent()` to `json.Marshal()`
  - Expected: ~10-15% additional reduction in storage file size
- **Channel Buffer Optimization**: Reduced update channel buffer from 100 to 10
  - Updates are debounced anyway, so smaller buffer is sufficient
  - Minor memory reduction for channel buffers

## [2.1.3] - 2026-03-24

### Added
- **Auto Update Feature**: Check for and install application updates automatically
  - GitHub release detection for checking latest version
  - Automatic download of platform-specific packages
  - Terminal commands: `fyclip --check-update` and `fyclip --update`
  - UI integration: Help menu "Check for Updates" option
  - Feature guide documentation
  - Supports Linux (.deb, .AppImage), Windows (.exe, .msi), macOS (.dmg)

## [2.1.2] - 2026-03-24

### Added
- **Theme Support**: Light, Dark, and System theme modes with centered popup selection
  - Toggle between Light, Dark, and System (follows OS) themes
  - Theme selection popup centered on window for better UX

### Fixed
- **HTML Preview**: Auto-detect HTML content and display as code block
  - Added fast HTML detection in clipboard monitor
  - Any content starting with `<` followed by a letter is detected as HTML
  - HTML content displays as code block in preview pane using `showCode()` function
- **Unused Function Warning**: Exported `clearRegexCache` to `ClearRegexCache` for test usage
- **Race Condition**: Fixed thread-safety issue in `searchWithRegex` by using single lock with defer
- **Unused Theme Select**: Removed unused `onThemeSelect` method and incomplete dropdown code
- **Theme Popup Position**: Centered theme selection popup menu on the window

### Performance
- **Object Pool Integration**: Added sync.Pool for Item reuse to reduce GC pressure
- **Regex Cache**: Compiled regex patterns cached for faster repeated searches
- **Fuzzy Search Optimization**: Optimized subsequence matching with reduced allocations

## [2.1.1] - 2026-03-24

### Added
- **Bulk Operations**: Multi-select clipboard items with checkboxes
  - Toggle selection mode via toolbar button
  - Bulk delete (skips pinned items)
  - Bulk pin/unpin functionality
  - Select all/none options

- **Keyboard Navigation**: Enhanced keyboard shortcuts
  - Arrow keys for navigation
  - Enter to copy, Delete to delete
  - Space to toggle selection or copy
  - Escape to exit selection mode
  - Home/End to jump to top/bottom
  - F1 for quick panel

- **Smart Categories & Tags**: Automatic content categorization
  - Auto-detection based on content patterns:
    - URLs → "Links"
    - Emails → "Contacts"
    - Phone numbers → "Contacts"
    - Code snippets → "Code"
    - File paths → "Files"
    - JSON → "Data"
    - Images → "Images"
    - HTML → "Web"
  - Manual tag support (AddTag, RemoveTag, HasTag)

- **Quick Panel**: Global hotkey quick access popup (Ctrl+Shift+V)

- **Snippets/Templates**: Text templates with variables
  - Support for {{date}}, {{time}}, {{datetime}}, {{year}}, {{month}}, {{day}}, {{clipboard}}

- **Pattern Exclusion**: Regex, app, and size-based content filtering

- **Hash Maps**: O(1) duplicate detection and item lookup

- **Encrypted Backup**: Password-protected backup with AES-256-GCM

- **Rich Text/HTML**: Capture and preserve HTML clipboard content

- **File History**: Track files copied from file manager

- **Enhanced Search**: Regex, case-sensitive, and fuzzy matching

- **Sensitive Data Detection**: Auto-detect credit cards, SSN, API keys

- **Structured Logging**: slog-based logging with file rotation

- **Graceful Shutdown**: Context-based shutdown with hooks

- **System Tray**: Recent items submenu, Clear History action

- **Preview Enhancements**: JSON pretty-printing, file info display

### Changed
- Improved clipboard monitoring performance
- Enhanced search functionality
- Better item deduplication

### Fixed
- Fixed unused write warnings in test files (improved test coverage)
- Added missing field assertions in TestItemIDField, TestItemJSONFields, and TestItemCopyCount
- Resolved import metadata issue with internal/ui package (gopls cache)
- Updated .gitignore with proper build artifact patterns
- Synced dependencies in go.sum

### Performance
- **Object Pool Integration**: Added sync.Pool for Item reuse to reduce GC pressure
- **Regex Cache**: Compiled regex patterns cached for faster repeated searches
- **Fuzzy Search Optimization**: Optimized subsequence matching with reduced allocations

---

## [Previous Versions]

See the [release tags](https://github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/tags) for version history.
