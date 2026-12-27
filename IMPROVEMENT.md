# FyClip — UI/UX & Performance Improvement Report

> **Scan date:** 2026-12-27 · **Base commit:** `757deea` (`production`) · **Scope:** static audit of the whole
> Go/Fyne codebase (`main.go`, `internal/{app,clipboard,config,ui,tray,update,platform,metrics,logger,errors}`,
> build/docs at repo root). No runtime profiling was captured for this pass — every finding cites source
> evidence (`file:line`) and includes the benchmark/measurement needed to prove the fix. Treat impact
> estimates below as *to-be-measured*, not measured numbers.
>
> **Relation to existing docs:** [`PERFORMANCE_SUGGESTIONS.md`](PERFORMANCE_SUGGESTIONS.md) already delivered
> 13 optimisations (sort.Slice in `trimHistory`/`updateFiltered`, gzip pooling, dirty-flag save,
> regex LRU, `FilteredSeq`/`Iter`, allocation-free substring search, …). This file does **not** repeat
> those. It covers (a) UI/UX, which that doc doesn't address, and (b) *new* performance issues found
> after those fixes — including a few places where earlier "fixes" created or left behind problems (§3).

> **Status update (2026-12-27):** the §2 correctness bugs **B1–B10 are fixed** (focus-stealer goroutine
> removed, Pause/Resume toggle, dirty-flag generation tracking for pin/copy-count/bulk ops, one-pass
> `BulkDelete`/`DeleteMultiple`, read-pure `GetItem`/`GetSelected` with LRU touched in `SetSelected`,
> case-sensitive + regex search against original content, single shared `ForcedVariantTheme` with the
> choice persisted to config, preview image/info overlap, UTF-8-safe truncation, settings/date-dialog
> fixes), with regression tests and a `Tests` CI workflow.
>
> **Status update 2 — documentation pass (2026-12-27, PR #116 working branch):** README, CHANGELOG,
> PERFORMANCE_SUGGESTIONS.md updated to match the merged code (hotkey = F1/tray, theme persisted,
> config fields that are defined-but-unwired flagged, debounce/regex-cache descriptions corrected,
> benchmark baseline labelled as such). Cheap copy-only subsets folded in: in-app About/Features dialogs
> no longer claim a global Ctrl+Shift+V hotkey or syntax highlighting, and the About version is
> single-sourced from `internal/version`. The §3 UI/UX redesign items (U1–U12) and the larger §4
> performance redesigns (P1 event-driven monitoring, P6/P8 storage/thumbnail pipeline) remain open
> roadmap items — only their cheap, bug-adjacent subsets landed with the §2 fixes.
>
> **Status update 3 — §3/§4 implementation pass (2026-12-27, PR #117):** U1–U12 and P1–P12 are
> implemented (toolbar collapse + More menu, persisted window geometry + StartMinimized, two-line
> rows with thumbnails/category/meta + empty states, debounced search with wired Aa/regex/fuzzy
> options and inline regex errors, plain-text preview default + file actions, type-to-filter Quick
> Panel, real Settings dialog bound to `config.json` with live apply, status-bar feedback + Undo,
> ID-resolved tray items, adaptive monitor backoff with bytes.Equal change detection, incremental
> pinnedCount, bounded DisplayText/preview, async thumbnails, light save validation + BestSpeed,
> precompiled category regexes, direct-write copy path, dead `CheckMemoryPressure`/`ItemPool`
> removed, corrupt-history quarantine). Remaining Phase-3 items only: true event-driven
> monitoring / real global hotkey (per-platform hooks), content-addressed image blob storage,
> right-click row context menus and double-click-to-copy. §8 checklist items are covered by the
> new regression tests + benchmarks (`remaining_fixes_test.go`, `BenchmarkBulkDelete1000`,
> `BenchmarkDisplayText80_10MB`, …) except the manual idle-profile measurement (needs a desktop).
>
> **Status update 4 — Phase 3 implementation (2026-12-27, PR #118):** the remaining roadmap bets
> landed. Event-driven monitoring: `wl-paste --watch` FIFO (Wayland), XFixes selection-owner events
> (X11/cgo), `WM_CLIPBOARDUPDATE` (Windows), NSPasteboard `changeCount` polling (macOS/cgo) — with a
> 30 s safety tick and the adaptive poller as fallback. Real global hotkey Ctrl+Shift+V
> (`internal/hotkey`: X11 grab, `RegisterHotKey`, Carbon) behind a persisted Settings toggle;
> pure-Wayland sessions fall back to F1/tray and the log says so. Content-addressed image blobs
> (`~/.fyclip/blobs/`, SHA-256 keys, encrypted at rest, pruned on save) + streaming
> JSON→gzip→chunked-AEAD save with legacy-format load/migration. Leftover smalls also done:
> right-click row context menu, double-click-to-copy, button tooltips, persisted search-mode
> options, `auto_save_interval` wiring, geometry saved on tray Quit, live split-orientation
> switching on resize. New tests: `blob_stream_test.go` (blob round-trip/dedup, stream
> tamper/truncation, legacy load+migrate, prune, debounce wiring, shutdown idempotence) and a CI
> cross-compile step for the Windows/macOS platform packages. Still needs a real desktop (§8):
> runtime verification of the Wayland/macOS/Windows watchers + hotkey and the idle `strace`
> profile; the macOS cgo paths are not compile-checked by CI (no Mac runner). Also fixed en route:
> double-`Shutdown` panic on tray Quit (channel closed twice).

---

## 1. Executive summary

FyClip's core engine is in decent shape: hash-indexed history, encrypted + gzipped atomic storage,
debounced saves/updates, and a tested `internal/clipboard` package. The problems are overwhelmingly at
the **edges**: a crowded toolbar, a focus-stealing keyboard hack, dead features whose backend exists
but whose UI/ wiring doesn't, and hot paths that run *constantly while idle* (clipboard polling) or
*on every row render* (list) rather than rarely.

**Top 10 actions, in order:**

| # | Action | Type | Effort |
|---|--------|------|--------|
| 1 | Fix the 100 ms focus-stealing goroutine in `window.go:172` (leaks forever, fights the Search entry) | Bug / UX / Perf | S |
| 2 | Fix `Pause` button: both branches pause 5 min, it can never resume (`toolbar.go:482`) | Bug / UX | XS |
| 3 | Fix missing `dirty=true` in `TogglePin`/`BulkPin`/`BulkUnpin`/`incrementCopyCount` — pin & copy-count changes can silently never persist (`manager.go:968,1088,1130,1650`) | Bug / data loss | XS |
| 4 | Fix `BulkDelete` stale-index corruption + O(n·k) (`manager.go:1070`); replace `DeleteMultiple`'s leftover O(n²) bubble sort (`manager.go:~1770`) | Bug / Perf | S |
| 5 | Stop mutating `LastAccessed` inside `GetItem`/`GetSelected` **under a read lock** (`manager.go:918,936`) — data race + makes every list render a write | Bug / Perf | S |
| 6 | Make clipboard monitoring event-driven or adaptive; today it fork/execs up to 5 helpers + SHA-256s the full clipboard **every 300 ms, forever** (`monitor.go:147,182`, `native.go`) | Perf / battery | M–L |
| 7 | Collapse the 15-button, 3-row toolbar (`toolbar.go:72–110`) into one row + overflow/"More" menu, add tooltips & shortcut hints | UX | M |
| 8 | Actually *use* existing assets: show image **thumbnails in the list** (they're generated & stored, never drawn — `list.go:153`), surface **Category/Tags** (computed, never shown — `item.go:262`), expose **Regex/Fuzzy/Case** search toggles (implemented in `manager.go:841–873`, zero UI callers), wire **`OpenFileLocation`** (`manager.go:1402`, zero UI callers) | UX | M |
| 9 | Wire up the dead config: `MonitoringInterval`, `StartMinimized`, `EnableNotifications`, `AutoSaveInterval`, `PauseDuration` (`config/config.go:12–20`) are defined/validated but consumed nowhere; theme choice in `toolbar.go:246` is likewise never persisted | UX / correctness | M |
| 10 | Kill per-render waste: `DisplayText(80)` sanitises the *entire* item to show 80 runes (`item.go:99`), preview parses markdown twice and JSON-sniffs 3× (`preview.go:151–180`), `GetFiltered()` copies the whole history for tray/quick-panel/single-item lookups (`manager.go:878`) despite `FilteredSeq` existing unused | Perf | S–M |

---

## 2. Bugs found during the scan (fix before any polish)

These are not matters of taste — each is a concrete defect with a likely user-visible symptom.

| # | Bug | Evidence | Symptom |
|---|-----|----------|---------|
| B1 | **Focus-stealer goroutine never exits and fights text entry.** A ticker refocuses the hidden `KeyHandler` every 100 ms whenever focus is anything else. | `internal/ui/window.go:162–188` (`setupKeyHandler`) | Clicking the Search entry (or any entry/dialog field) can lose focus ~10×/s — typed characters may be swallowed/misrouted; goroutine also leaks for the app's lifetime (no stop channel tied to `Manager.Shutdown`). |
| B2 | **Pause button can never resume.** Both branches call `PauseMonitoringFor(5*time.Minute)`. | `internal/ui/toolbar.go:482–492` (`onPause`) | Label flips to "Resume" (`refreshToggleLabels`, `toolbar.go:124`) but clicking it re-pauses for another 5 minutes. User must wait it out. |
| B3 | **Pin / copy-count changes may not persist.** `saveHistoryNow` no-ops when `dirty==false` (`manager.go:261`), but `dirty` is only set in `AddItem` (`:354`), `removeAtIndex` (`:382`) and `ClearUnpinned` (`:1059`). `TogglePin` (`:968`), `BulkPin/BulkUnpin/BulkTogglePin`, `TogglePinMultiple`, and `incrementCopyCount` (`:1650`) mutate `history` without setting it — yet their callers dutifully call `SaveHistory()`. | `manager.go:261,354,382,968,1059,1088–1170,1650` | Pin an item, quit without copying anything else, restart → pin gone. Copy an item (increments `CopyCount`) → count lost. Intermittent, hence hard to report. |
| B4 | **`BulkDelete` deletes the wrong items.** It looks up `idIndexMap[id]`, calls `removeAtIndex`, then reuses the *same stale map* for the next id. `removeAtIndex` shifts all following indices and only records them in `modifiedIndices`; the map is not rebuilt until the next `ensureIndicesUpToDate()` — which `BulkDelete` never calls. | `manager.go:1070–1093`, `removeAtIndex:366–390`, `rebuildModifiedIndices:209` | Multi-select delete can delete unselected neighbours or index out of range after the slice shrinks. Same latent issue in `DeleteMultiple` (`:1758`, which at least resolves via `filtered` each round but still uses the stale map). |
| B5 | **Data race: mutation under `RLock`.** `GetItem`/`GetSelected` hold `RLock` yet write `history[idx].LastAccessed`. Concurrent renders/searches race with each other. | `manager.go:918–952` | `go test -race` should flag it; also defeats lock-free concurrent reads and makes LRU meaningless — *scrolling/rendering* (not copying) marks items "accessed", so `trimHistory` evicts by render order, not use. |
| B6 | **Case-sensitive search doesn't search case-sensitively.** `SearchItem` searches only the lower-cased `searchContent` cache; the case-sensitive path does `strings.Contains(loweredContent, query)`. | `internal/clipboard/search.go:60–99`, `item.go:84` | "Case sensitive" toggle (when wired up) silently fails for any upper-case query. Regex mode has the same flaw: patterns match against lowered text, so `[A-Z]` never matches. |
| B7 | **Theme button always reads "System".** `updateThemeButton` type-asserts to an interface with an *unexported* method `variant()` (`toolbar.go:188`); neither `forcedVariantTheme` (defined twice — `app/app.go:30` and `toolbar.go:24`) has that method (they have `Variant()` + a `variant` field), and unexported methods can't be satisfied across packages anyway. | `toolbar.go:171–210`, `app/app.go:28–42` | After choosing Dark/Light the button reverts to "System" on next refresh. Compounded by **theme never being persisted** (`setTheme`, `toolbar.go:246`, never touches `ConfigManager`), so the choice is lost on restart despite `config.Theme` existing (`config.go:17`). |
| B8 | **Preview image + info overlap.** `showImage` shows both the markdown info scroll *and* the image, both inside one `container.NewStack`. | `preview.go:400–452`, stack built `:92` | Image and metadata text drawn on top of each other. |
| B9 | **Byte-slicing can split UTF-8.** `QuickPanel.truncate` does `s[:77]`; `searchWithRegex` does `content[:10000]`; `searchWithSubstring` slices `content[i:i+len(qLower)]` at arbitrary byte offsets. | `quickpanel.go:145`, `search.go:104,97` | Mojibake / replacement runes for non-ASCII clipboard content in quick panel & regex search. |
| B10 | **`onPause`-style copy-paste elsewhere:** settings dialog falls back to "1000" when the current limit (possibly shrunk by memory-pressure logic) isn't one of 100/500/1000, silently misreporting state. | `toolbar.go:845–870` (`onSettings`) | Minor, but symptomatic of state being re-derived in the UI instead of read from the manager. |

---

## 3. UI/UX findings

### U1 — Toolbar: 15 labelled buttons in 3 rows is the app's biggest UX problem · **P0/P1**

*Evidence:* `toolbar.go:72–110` builds row 1 as a 6-column grid and row 2 as a **9-column grid**
(Copy, Pin, Pinned Only, Pause, Delete, Clear | Snippets, Theme, Sort, Filter, Settings, Export,
Refresh, Backup, Restore), plus a third bulk-select row that appears/disappears. At the default
900×600 window (`app/app.go:99`) each row-2 button is ~95 px wide — labels truncate, targets shrink,
and the whole control block eats roughly a quarter of the window height before content starts.

Also: duplicate icons that don't distinguish actions — `CalendarIcon` for both Sort and Filter,
`DocumentSaveIcon` for both Export and Backup (`toolbar.go:79–88`); `ConfirmIcon` (a checkmark) for
Pin, `RadioButtonIcon` (empty circle) for "Pinned Only"/unpin — neither reads as "pin"; `FolderOpenIcon`
for Snippets. Toggle buttons *change their own label* ("Pinned Only"↔"Show All", "Sort Date"↔
"Order: Date", "Filter Date"↔"Date Filter: ON", "Pause"↔"Resume" — `toolbar.go:115–168`), so the
toolbar visibly reflows every time state flips, and "ON" state is conveyed by label text + importance
colour only.

*Fix (concrete):*
1. One primary row with the 5 actions users do 90% of the time — **Copy, Pin, Delete, Search-focus,
   Quick Panel** — as icon+label buttons. Everything else (Export, Backup, Restore, Snippets,
   Settings, Filter-by-date, Refresh, Clear) goes behind a single **"More ▾"** popup menu (pattern
   already used for Theme at `toolbar.go:231`) and/or the existing main-menu items in `window.go:195`.
2. Give every button a **tooltip with its shortcut** (`widget.Button` supports hover via Fyne's
   tooltip handling in v2.8; at minimum suffix labels betrays nothing — menus at `window.go:195`
   should carry `Shortcut` fields, currently none do). Today there is not a single tooltip in `internal/ui`.
3. Use stateful controls for toggles instead of relabelling buttons: `widget.Check`/segmented
   control for Pinned-only, Sort-by-date; a pause button that shows remaining pause time
   ("Paused · 4:32 — Resume"). Stable labels = no layout shift.
4. Reserve `widget.HighImportance` for the single destructive/primary action in context (e.g.
   Delete inside selection mode), not as a generic "this filter is on" indicator.
5. Pick a real pin icon (Fyne has no pin; use a custom bundled SVG or `theme.ContentAddIcon`/
   star) and *one* icon per concept; stop reusing Calendar/DocumentSave.
6. Long-term: make Export/Backup/Restore live under File menu + toolbar overflow; keep Refresh —
   or delete it (see U8: a manual Refresh button should never be necessary; today `onRefresh`
   `toolbar.go:940` exists because updates are debounced 200 ms and users can't tell if the app is stale).

*Effort:* M (layout + menu restructure, no backend change). *Impact:* high — this is the first thing every user sees.

### U2 — Layout is fixed, unforgiving, and not remembered · **P1**

*Evidence:* `window.go:134` — `HSplit` hard-coded at offset 0.5; window hard-coded 900×600
(`app.go:99`); About/Features/Update dialogs are `SetFixedSize(true)` at 480×620/550×650/450×300
(`dialogs.go:41,316`, `update_dialogs.go:61,158,274`); nothing persists window size, split offset,
or last-selected item (no `Preferences()` usage anywhere in the repo).

*Fix:*
- Persist size + split offset via `app.Preferences()` (or the existing `ConfigManager`) on
  resize/split-drag (debounced), restore on start. Honour the already-defined-but-unused
  `StartMinimized` config (`config.go:16`).
- Collapse the preview on narrow windows: below ~700 px width, show list full-width and preview as a
  bottom sheet/popover, or `container.NewVSplit`. Fyne `widget.List` + `HSplit` at 0.5 on a
  small laptop/VM wastes half the screen on a pane that is often just "_Select an item…_".
- Let dialogs size to content (`MinSize`) instead of `SetFixedSize`; the Features dialog
  (`dialogs.go:317`) will clip on small screens / large text scaling. Keep `SetFixedSize` only
  where a fixed aspect truly matters.

### U3 — Keyboard model is powerful but undiscoverable and partly fictional · **P1**

*Evidence:*
- Shortcuts exist (`window.go:261–320`: Ctrl+C/F/B/R/A, Delete, F1) but **none are shown** in menus
  or tooltips — no shortcut labels anywhere.
- The Features dialog advertises a "**global hotkey (Ctrl+Shift+V)**" (`dialogs.go:376`) and the
  About dialog "Global Hotkey Quick Panel" (`dialogs.go:91`), but the implementation is a
  window-local F1 shortcut (`window.go:90,301`). There is no global-hotkey registration in the
  codebase. Users will try it from another app, conclude it's broken, and file bugs.
- `Space` copies the item when not in selection mode (`window.go:83`) — surprising, and it steals
  Space from scrolling/buttons. `Enter` copies, `Ctrl+C` copies, double-click does nothing
  (no `OnDoubleTapped` on the list), and there is **no right-click context menu** on list rows
  (`list.go` has none) — so Copy/Pin/Delete/Export/Open-location require hunting through the toolbar.
- The B1 focus hack exists precisely because keyboard handling was bolted onto a hidden widget
  instead of Fyne canvas shortcuts / the list's own focus. Fix the mechanism (canvas-level
  shortcuts + list focus handling, see `window.go:128–160`) and the hack — plus its typing breakage — goes away.
- After any search/filter change, `updateFiltered` resets `selectedIndex = -1` (`manager.go:~520`),
  so pressing Enter right after searching yields "No item selected!" (`toolbar.go:324`). Select the
  first match instead, or restore the nearest previously-selected item by ID.

*Fix:* add shortcut hints to menus/tooltips + a "Keyboard shortcuts" entry (reuse Features dialog
pattern); implement a real global hotkey per platform or **correct the copy/docs to say F1-while-focused**;
add double-click/tap on a row = copy (and close Quick Panel semantics); add row context menu
(Copy, Copy as plain text/HTML — backend exists: `manager.go:1212,1222` — Pin, Delete, Export,
Open File Location); remove Space-to-copy or keep it only in selection-toggle mode where it already
makes sense. Consider `Ctrl+Enter` = copy & close window (the Ditto/ClipMenu mental model).

### U4 — The history list wastes the data it already computes · **P1**

*Evidence:* `list.go:153–273` renders every row as: [pin/radio icon] [type icon] [one-line text] [time].
Concretely missing:
- **Image thumbnails.** `GenerateThumbnail` (`item.go:415`) runs at capture (`monitor.go:334`) and at
  load (`storage.go:227`), `Item.Thumbnail` is persisted, `GetDisplayImage(forList=true)` exists
  (`item.go:170`) — and the list *never calls it*. Images show a generic `FileImageIcon` and
  "PNG Image (15:04:05)". Generating thumbnails and not showing them is both a UX waste and pure cost (§4 P6).
- **Category / tags / type chips.** `AutoDetectCategory()` tags every item Links/Code/Images/Files/…,
  `Tags`/`AddTag` exist (`item.go:262–345`) — none are displayed or filterable anywhere in the UI.
- **Absolute date & size.** Rows show only relative "3h ago" (`item.go:241`), which goes stale while
  the window sits open (nothing ticks it), and `CopyCount` is cryptically appended as "x3"
  (`list.go:270`). For files, size is only in the preview.
- **Pin affordance.** Empty radio-circle vs checkmark (`list.go:227`) does not read as pin/unpin;
  pinned items are (by design) grouped first (`manager.go:454`), but nothing in the row explains why
  order looks non-chronological when Sort-by-date is off.
- **Empty states.** Zero items / zero search hits render a blank list. Preview shows a placeholder,
  but the list itself needs "No matches for 'xyz' — Clear search" / "Copy something to get started".
- Rows are single-line labels: long URLs/code are tail-truncated at 80 runes with no middle-elision,
  no tooltip with full text.

*Fix:* two-line row template (standard Fyne `widget.List` template): 40×40 thumbnail-or-icon slot,
bold first line (title/first line), secondary line (relative time · absolute date on hover ·
size · category chip · ×N copies), pin button top-right with a real pin/star icon and tooltip.
Add type/category filter chips above the list (Text/Images/Files/Code/Links…) — the backend
categorisation already exists. Render an empty-state placeholder object when `GetFilteredCount()==0`
(switch list content via `container.NewStack`).

### U5 — Search: backend is ahead of the UI, and the entry is hostile · **P1**

*Evidence:*
- `SearchBar` is an entry + clear button (`search.go:17–70`). It fires `SetSearch` on **every
  keystroke** (`:31,50`) → full `updateFiltered()` scan of up to 1000 items (each lazily lower-casing
  content on first search, §4 P4) → 200 ms-debounced full UI refresh. No debounce in the entry itself,
  no result count, no matched-text highlighting, no "regex/fuzzy/case" controls — although
  `ToggleRegexSearch/ToggleFuzzySearch/ToggleCaseSensitive` exist (`manager.go:841–873`) with
  **zero UI callers**.
- Search results reset selection (U3) and the status bar's "Showing: N" (`status.go:33`) is the only
  feedback that filtering happened.
- Regex/fuzzy errors silently fall back to substring (`search.go:115–123`) — an invalid regex looks
  like "no results" rather than "bad pattern".

*Fix:* debounce 120–150 ms in `SearchBar` (cancel prior timer); show `N results` inline and a
clear-filter chip row when query/pinned-only/date filters are active (so filters are visible &
removable, not hidden state); add a small options popover (Aa / `.*` / fuzzy toggles, persisted);
highlight matches in preview (RichText segments) if cheap; surface regex compile errors in the
status bar instead of silent fallback.

### U6 — Preview pane: powerful, confused, and bypassing the manager · **P2**

*Evidence:*
- `setMarkdown` is called **twice** per text preview (`preview.go:176,180`) — full markdown parse ×2
  (§4 P5). The `cachedMarkdown` field (`:71`) is written nowhere/never read for the hit path.
- Plain text is silently re-interpreted as Markdown/JSON/code (`preview.go:151–180`): a copied
  password/log line containing `*`, `` ` `` or leading `#` renders differently from what was copied;
  "JSON (Pretty)" and "GO Code" banners are injected into the user's content. Users copying config
  snippets will get surprising rendering. At minimum make this a toggle ("Render as Markdown"),
  defaulting to plain text for `TypeText`.
- The preview's own Copy button (`preview.go:86–94`) and the Snippets "Use" button
  (`toolbar.go:742–757`) write via `fyne.CurrentApp().Clipboard()` directly — bypassing
  `Manager.CopyToClipboard` (no `CopyCount`/`LastAccessed` update, no programmatic-copy suppression
  hash, no `lastCopied`, no size validation). Route both through the manager.
- `showImage` overlaps info+image (B8), hides the copy button for images (inconsistent), and
  base64-decodes the full image on the UI refresh path before `ValidateImage` (see §4 P5); the
  single-entry `cachedImageData` cache thrashes when arrow-keying through images.
- File previews show metadata but no actions — although `Manager.OpenFileLocation` (`manager.go:1402`)
  exists with platform openers, it has **no UI caller**. Add "Open containing folder" + "Copy path"
  buttons. Similarly `CopyToClipboardAsHTML` is implemented but unreachable from the UI (U3).
- No word-wrap toggle / font-size / "copy as plain text" escape hatch for huge items; a 10 MB text
  item is markdown-parsed whole (see P5 — cap preview at e.g. 256 KB with "show more").

### U7 — Quick Panel: not global, not searchable, byte-truncated · **P1/P2**

*Evidence:* `quickpanel.go:34–122` — shows first 15 filtered items in a fixed 420 px popup,
↑/↓ + Enter/Esc (good), but: only reachable while FyClip is focused (F1/tray, U3); **no typing to
filter** inside the panel (the whole point of a quick-paste launcher); height formula `len*40+60`
for <5 items can clip; selected row indicated by colour alone (`theme.ColorNamePrimary` fill,
`:75`) with no focus ring/text weight change; `truncate` byte-slices (B9); it snapshots
`q.items = GetFiltered()` (full copy, P7) at open, so it goes stale if the clipboard changes while open.

*Fix:* make the panel a search-as-you-type launcher (entry at top filtering the same `SearchItem`
path, debounce as U5); size popup from `canvas.Size()` clamped (min(560, 90% width)); show type
icon + relative time per row (reuse U4 row template); document honestly until a real global hotkey
lands (platform hooks: X11/Wayland/`wl-paste --watch`, Windows `RegisterHotKey`, macOS Carbon —
sizeable, so phase it, §6).

### U8 — Dialogs & settings: a settings UI that doesn't set the settings · **P1**

*Evidence:*
- Settings dialog exposes exactly one option — max history 100/500/1000 (`toolbar.go:845`) —
  while `internal/config` defines seven fields (§1 #9) and `Manager` has its own separate
  `maxHistoryItems` + search/sort/date state. Two sources of truth, neither fully surfaced; theme
  (toolbar) never reaches config (B7); `StartMinimized`/`EnableNotifications`/intervals never reach runtime.
- Snippet editor uses single-line `widget.NewEntry` for multi-line template content
  (`toolbar.go:778`), has no Edit button (only Add/Delete/Use), deleting a snippet re-opens the
  whole dialog by recursing `t.onSnippets()` (`toolbar.go:~770`) stacking dialogs, and adding a
  snippet doesn't refresh the list behind it.
- Date-filter dialog silently clears the filter on parse error (`toolbar.go:435–482`:
  `parseDateRange` returns zero,zero on error → "Date filter cleared") and silently swaps
  from/to. No validation message, no date picker, free-text `YYYY-MM-DD` only.
- Backup/Restore dialogs do file I/O inline in callbacks (export writes synchronously on UI
 thread path via `backupMgr.ExportBackup` in the save-dialog callback, `toolbar.go:1020ff`) —
  large encrypted exports will freeze the dialog. Show progress (pattern exists in
  `update_dialogs.go`) and run off-thread with `fyne.Do` back.
- About dialog loads its icon from a **relative filesystem path**
  `internal/app/assets/icon.png` (`dialogs.go:47`) — broken when installed (cwd ≠ repo); the app
  icon is already embedded in `app/app.go:23` but not shared with `ui`. Embed once, pass it in.
- Version string is hard-coded in **three** places (`internal/version/version.go:6`,
  `dialogs.go:27`, `window.go:247`) plus stale tech claims in About ("Go 1.21+", "Fyne v2.7+",
  `dialogs.go:156`) vs `go.mod` (Go 1.26.1, Fyne v2.8.5). Single-source via `internal/version`.

*Fix:* build a real Settings dialog bound to `ConfigManager` (theme, start-minimised, notifications
on/off, monitoring interval, pause duration, max history as entry+slider with validation via
`config/validation.go`, which already exists), persist on change, apply live (monitor interval →
`Monitor` needs a setter/`Reset`); give snippets a multi-line entry (`widget.NewMultiLineEntry`),
Edit, and in-place list refresh; validate dates inline with an error label (reuse
`parseDateRange` returning an error).

### U9 — Feedback: OS notifications for everything, undo for nothing · **P2**

*Evidence:* 66 `ShowNotification` calls in `toolbar.go` alone — pin, pause, sort, copy, delete,
export, refresh… each spawns an OS-level notification (`dialogs.go:207`). They're transient,
unqueueable, un-dismissable from the app, and they fire for no-ops ("Clipboard history refreshed!").
Meanwhile destructive actions — Delete (no confirm), Clear (confirm, but no undo), BulkDelete
(confirm) — offer no undo toast, the pattern clipboard tools live or die by. Errors use the same
channel as successes (`OnError` → "Error" notification, `app.go:127`), indistinguishable at a glance.

*Fix:* reserve OS notifications for background events (update available, backup done, monitor
error). Everything else → the in-app status bar (`status.go`) with transient text, or Fyne dialogs
for errors. Add **Undo** (soft-delete: keep removed items in a trash buffer for ~10 s / until next
action, restore by ID) for Delete/Clear/BulkDelete — manager support is easy now that bulk ops are
ID-based. Honour `EnableNotifications` (U8) in `ShowNotification`'s one implementation.

### U10 — Tray & status bar understate state · **P2**

*Evidence:* tray "Recent" shows 5 items as `DisplayText(40)` text with `[PINNED]` prefix
(`tray.go:116–145`), no icons, stale index captured in the closure (`index := i` then
`CopyToClipboard(index)` — index into *filtered* at build time; if a new copy arrives before the
user clicks, the wrong item copies — same class as B4). Status bar (`status.go:33`) shows
total/pinned/showing/last-copied-clock-time but not paused-until, active filters, or storage size.
`GetStats` rescans all history to count pinned on every refresh (§4 P7).

*Fix:* tray items capture **item ID**, resolve at click time; show type icon/text like U4 rows;
status bar gains filter chips + "Paused 12:30 remaining" + a storage-size readout
(`storage.GetPath` size) — users of a 1000-item/50 MB-image history will ask "why is ~/.fyclip huge?".

### U11 — Accessibility & visual consistency · **P2**

- No tooltips, no shortcut hints, icon-only buttons in list/preview (pin, copy) with no labels for
  screen readers; Fyne tooltips/labels should be added wherever `widget.NewButtonWithIcon("", …)`.
- Selection in Quick Panel and "filter ON" states are colour/label-only (U1/U7).
- Emoji are used as iconography in dialogs (`dialogs.go`: ✨👨‍💻📄🔧 — rendering varies by platform
  font; some Linux setups show tofu). Prefer theme icons, as the surrounding code already does.
- Terminology drifts: "Pinned Only" vs "Favorites" (Features dialog) vs "Show All"; "Sort Date" vs
  "Order: Date"; "Filter Date" vs "Date Filter: ON"; "Clear" (history) vs "Clear" (date dialog) vs
  selection "None". Pick one term per concept (pin, filter, clear) and use it in button, menu,
  dialog, notification, README and Features guide alike.
- No dark/light *content* contrast check for the forced-variant theme; custom theme duplicated in
  two packages (B7) — consolidate into `internal/ui/theme.go` (or `internal/app`) with one
  `ForcedVariant(variant)` constructor + exported accessor so the toolbar can read state reliably.

### U12 — First-run, empty, and failure states are missing · **P2**

- First run: blank list, placeholder preview, 15-button toolbar — no onboarding hint ("Copy anything
  and it will appear here · Press F1 for quick paste"), no sample/pinned example.
- Corrupt/incompatible storage: `NewManager` returns error → app prints to stderr and exits
  (`app.go:142`, `main.go`) — no recovery dialog ("history file unreadable — Start fresh / Keep backup").
  Given `Load` already validates items (`storage.go:238`), a quarantined-backup-and-start-empty path is cheap insurance.
- Starting minimized (U2/U8) + tray-only presence should be *discoverable*: first-run notification via tray.

---

## 4. Performance findings

> Hot-path principle: clipboard apps are idle 99% of the time. Cost = **idle cost** (polling,
> timers, renders) × forever + **interaction cost** (search, scroll, preview, save) × frequency.
> Most findings below are idle-cost or per-render-cost that better algorithms remove entirely.

### P1 — Clipboard polling: fork/exec + full-content hashing every 300 ms, forever · **P0 (battery/CPU)**

*Evidence:* `monitorLoop` ticks at 300 ms (750 ms on GNOME/Wayland+`wl-paste`, `monitor.go:16–46,147`).
Each tick, `checkClipboard` (`:182`) calls `ReadText()`; if empty, `ReadImage()` (PNG attempt, then
JPEG attempt — `native.go:391,400/444,453`); if empty, `ReadHTML()`, then `ReadFilePaths()`.
On Linux/X11/Wayland each read is a **fresh external process** (`wl-paste`/`xclip -o …`), so an idle
clipboard costs up to **~5 fork/execs per tick ≈ 16 processes/sec**, plus `sha256.Sum256(data)` over the
full text/image bytes in every `handle*` (`monitor.go:224,290,362…`) *before* the unchanged-check —
i.e. the hash is recomputed over up to 10 MB text / 50 MB image at 3.3 Hz even when nothing changed.
The code already knows Wayland polling "can cause visible stutter/flicker" (`monitor.go:37`) —
throttling to 750 ms mitigates symptoms, not cause. In-process backends (Windows/macOS via
`golang.design/x/clipboard`) avoid execs but still read + hash full content per tick.

*Fix, in increasing ambition:*
1. **Cheap change-detection first:** query only *targets/mime-types or a sequence number* per tick
   (`wl-paste --list-types`, X11 selection owner, Windows `GetClipboardSequenceNumber` via
   `golang.org/x/sys/windows`); only read+hash payloads when that token changes. If text is
   unchanged, don't probe image/html/file at all in the same tick — today empty-text triggers 4 extra reads.
2. **Adaptive interval:** back off when idle & window hidden/tray-only (300 ms → 1 s → 2 s …, reset
   to fast on focus/activity); respect user-facing `MonitoringInterval` config once wired (U8).
   Pause polling entirely while `IsPaused()` (currently `checkClipboard` returns early *after*
   acquiring locks but the ticker still runs — fine — but ensure no native reads happen while paused; they don't today, keep it that way and also skip the ticker wakeups).
3. **Event-driven where available:** `wl-paste --watch` / persistent `xclip` watcher process;
   XCB/Wayland native events; Windows `AddClipboardFormatListener`. One watcher process + events
   replaces thousands of execs. This is the correct end-state; (1) is the 80% win.
4. Hash with a cheaper rolling compare for the unchanged case: keep last payload bytes for text
   (≤10 MB) and `bytes.Equal` first (memcmp ≪ SHA-256), hash only on add. For images, compare
   length + sampled hash before full hash.

*Measure:* idle CPU (`top`/`pidstat` over 60 s), `strace -f -c -e execve` count/sec on Linux,
`ticks with zero clipboard changes` benchmark. Target: ~0 execs/sec and <0.1% CPU idle on Linux.

### P2 — `GetItem`/`GetSelected` mutate under `RLock`, called per rendered row · **P0**

*Evidence:* B5. Every `updateItem` (`list.go:181`) and preview refresh calls these; each does an
`idIndexMap` lookup and a write to `history[idx].LastAccessed` — under a *read* lock, so concurrent
row renders race, and `RLock`'s parallelism is void. Worse, merely *displaying* an item (scrolling
the list!) marks it used, so `trimHistory`'s LRU (`manager.go:404`) evicts essentially by
list position. `GetStats` similarly rescans (`:1447`).

*Fix:* reads must not mutate. Update `LastAccessed` only on genuine use — `CopyToClipboard`,
pin toggle, preview *settle* (debounced, and arguably not even then). If LRU-on-view is wanted,
do it on selection change (`onItemSelected`), taking the write lock once, not per-row. Make
`GetItem` a pure `RLock` copy. Add `pinnedCount` maintained incrementally on pin/unpin/add/remove
(rows then O(1) stats); `CheckMemoryPressure` is dead code with no callers (grep: definition only,
`manager.go:533`) — either call it from the monitor/save path (without holding `mu` during
`ReadMemStats`/`runtime.GC()`, `:550,641,656`, which today would stall all manager ops) or delete it;
its irreversible `maxHistoryItems` shrink (never restored at level 0) is a UX trap either way.

### P3 — Bulk removal is O(n·k) and incorrect; a bubble sort survived the migration · **P0/P1**

*Evidence:* `removeAtIndex` shifts the slice (`append(s[:i], s[i+1:]…)`), then *loops over every
following index* marking `modifiedIndices` (`manager.go:366–390`) — O(n) per removal. `BulkDelete`
calls it k times → O(n·k) map writes, plus B4's stale-map bug. `trimHistory` already collects
removal indices and removes descending (good pattern, `manager.go:404–452`) but still goes through
the same O(n) path per item. `DeleteMultiple` (`manager.go:1758`) sorts indices with a hand-rolled
**O(n²) bubble sort** — the exact pattern `PERFORMANCE_SUGGESTIONS.md` eliminated elsewhere — and
comment says "reverse order" while sorting ascending.

*Fix:* one-pass rebuild for bulk paths: build a `map[string]bool` (or `map[int]bool` over history
indices) of IDs to remove, then `history = history[:0]`-style filter into the reused backing array
in O(n), rebuild index maps once (`buildIndexMaps`, already O(n)), set `dirty` once. Use it in
`BulkDelete`, `DeleteMultiple`, `trimHistory`. Replace bubble sort with `sort.Ints` meanwhile
(one-line). This also fixes B4 by construction. Benchmark: `BenchmarkBulkDelete1000` (add; cf. §5).

### P4 — Search path: per-keystroke, per-item repeated work · **P1**

*Evidence:* `SearchBar.OnChanged` → `SetSearch` → `updateFiltered` (full scan) per keystroke.
Inside the scan (`manager.go:454`): `unpinned` slice allocated every call even when `sortByDate`
is off; the `match` closure calls `startOfDay/endOfDay` *per item*; `SearchItem` lazily calls
`PrepareForSearch()` (full `strings.ToLower(content)` copy) mutating the item under lock on first
search — so the first keystroke after startup lower-cases the entire history (1000 × up to 10 MB).
Then per item: substring mode does `strings.ToLower(query)` **per item** (`search.go:96`) and an
O(n·m) byte-offset `EqualFold` scan (`:97–101`) — despite `searchContent` *already being lower-cased*,
making plain `strings.Contains(searchContent, qLower)` (SIMD, O(n)) correct and far faster; fuzzy
mode does `strings.ToLower(content)` + `ToLower(query)` **per item** (`search.go:152`), undoing the cache;
regex mode takes a **write** lock (`regexCacheMu.Lock`, `search.go:111`) for the whole match and
byte-truncates content (B9). Case-sensitive mode is broken (B6).

*Fix:* precompute `searchContent` at capture/load (`AddItem`, `loadHistory` — off the keystroke
path; `Item` copies by value already propagate the string header). Hoist query normalisation out
of the per-item call (pass a prepared query struct). Hoist `startOfDay/endOfDay` out of the loop.
Reuse a scratch slice for `unpinned` (like `filtered` already does, `manager.go:493`). Use
`strings.Contains` on the cached lowered content for the default mode; keep `EqualFold` scan only
for genuinely case-sensitive search against *original* content. Cache-hit path in regex should take
`RLock` and compile outside the lock. Debounce in UI (U5). Benchmarks exist
(`BenchmarkUpdateFilteredSearch1000`, ~104 µs) — extend with case-insensitive & fuzzy variants and
a 10 MB-content item, plus `b.ReportAllocs()` scrutiny of allocations/op (should approach ~0–2).

### P5 — Preview & list rendering re-read/re-parse whole items · **P1**

*Evidence (preview):* `showText` calls `isJSON` (full `json.Unmarshal` into `RawMessage`), then
`isCodeContent` (calls `isJSON` again + `strings.Split(content,"\n")` allocating every line +
~16 `strings.Contains` full scans), then `detectCodeLanguage` (`isJSON` a **third** time +
`strings.ToLower(content)` full copy + ~20 full scans) — on up to 10 MB of text, on the UI thread —
then `setMarkdown` **twice** (`preview.go:176,180`), each doing two `ReplaceAll` passes +
`ParseMarkdown`. `escapeMarkdown` is 9 sequential `ReplaceAll` passes (`:37`). `showImage`
base64-decodes the entire image (`preview.go:~425`) before validating config.

*Evidence (list):* `updateItem` → `DisplayText(80)` (`item.go:99`) runs `sanitizeDisplayText`
over **every rune of the item** (Builder + control-char filtering) and materialises `[]rune(text)`
for the full string, to display 80 runes. Called for every visible row on every refresh
(`list.go:266`), tray (`DisplayText(40)`), quick panel. `TimeAgo()` + `fmt.Sprintf` per row too.

*Fix:*
- `DisplayText`: iterate runes but **stop after maxLen+buffer** runes emitted (sanitise lazily,
  early-exit). Same for tray/quick-panel. Cache the sanitised preview string on the item
  (invalidated on mutation — items are effectively immutable once added except pin/count).
- Preview: sniff once — single pass returning `(kind, lang)`; cap sniffing input to first 8–16 KB;
  validate JSON with `json.Decoder` token peek or `Valid()` (`encoding/json.Valid` is cheaper than
  Unmarshal-to-interface). Build final markdown in a `strings.Builder`, call `setMarkdown` **once**.
  Truncate preview content at ~512 KB with a "truncated — Copy for full content" footer.
  Decode image header (`ValidateImage`/`DecodeConfig`, already exists `item.go:~540`) before base64 decode.
- Cache `detectCodeLanguage`/`isCode` verdict on the item at capture time (alongside
  `AutoDetectCategory`, which already sniffs at `AddItem`) instead of per-selection.

### P6 — Images: thumbnail cost paid synchronously, benefit never shown · **P1**

*Evidence:* `GenerateThumbnail` (`item.go:415`) fully decodes the image, then nearest-neighbour
resizes with per-pixel `img.At()` interface calls — invoked synchronously in the monitor
(`monitor.go:334`, blocks the monitor loop; next clipboard change waits) and, for legacy items,
for **every image at startup** inside `Storage.Load` (`storage.go:227`), delaying first paint.
`CompressImage` duplicates the same loop (`item.go:545`). Thumbnail strings are then persisted in
JSON (base64-in-JSON inflation) and saved on *every* history save.

*Fix:* generate thumbnails **asynchronously** (worker goroutine/`errgroup` after `AddItem`
returns; monitor never blocks); lazy-generate on first list display and backfill-save debounced;
use `golang.org/x/image/draw` (`ApproxBiLinear`) instead of hand loop; skip if already ≤150 px
(via `DecodeConfig` first); don't re-encode-and-base64 the full-size image path in preview —
cache decoded `fyne.Resource` in an LRU keyed by item ID (preview cache exists but is single-entry,
`preview.go:69`, and keyed by the huge base64 string itself — key by ID/hash). And per U4, actually
*display* thumbnails in rows — otherwise delete the whole thumbnail pipeline (storage + CPU) until needed.

### P7 — Whole-history copies for tiny needs; full refreshes for single-row changes · **P1**

*Evidence:* `GetFiltered()` (`manager.go:878`) allocates and copies `[]Item` (1000 entries) for:
tray recent-5 (`tray.go:116`), quick panel first-15 (`quickpanel.go:39`), and `onQuickPaste`
(`window.go:395`) which needs exactly one item by ID (loop + `CopyToClipboard(i)` — a
`FindIndexByID` + copy exists). `FilteredSeq`/`Iter()` were added precisely to avoid this
(`manager.go:889–907`) and have **zero callers** outside tests. Symmetrically, `MainWindow.Refresh`
(`window.go:369`) refreshes list+preview+toolbar+status on every debounced update (200 ms);
`ToggleSelection`/checkbox/pin each call full `list.Refresh()` (`list.go:112,214,243`) instead of
`RefreshItem(id)`; `moveSelection` refreshes list *and* preview even when selection didn't move
(at bounds). `GetStats` O(n) scan feeds the status bar every refresh (P2).

*Fix:* add `GetFilteredN(n)`, `GetItemByID(id) (Item,int,bool)`; migrate tray/quick-panel/window
callers to `FilteredSeq` or N-limited variants. Use `widget.List.RefreshItem` for pin/checkbox/
selection toggles; `moveSelection` early-return + only refresh old/new rows. Split `Refresh` into
`RefreshList/RefreshPreview/RefreshChrome` so a pin toggle doesn't re-render markdown.
`onUpdate` debounce already exists (200 ms, `manager.go:1479`) — keep, but note typing in search
still triggers it per debounce window; with U5 debounce this composes fine.

### P8 — Storage save: validate-everything +marshal-everything per debounced write · **P1/P2**

*Evidence:* every save (`storage.go:252`) runs `validateItems` → `ValidateItem` per item, which
runs `utf8.ValidString` over the *full* content and HTML of *every* item (`validation.go:42–80`) —
O(total bytes) on each save — then `json.Marshal` of the entire history (base64 images included),
`gzip` at `DefaultCompression` (`storage.go:33`), AES-GCM seal, full-file write + rename. The
250 ms debounce (`manager.go:1511`) coalesces bursts, but a steady copy stream (or the B3 fix
making pin/copy-count actually save) re-marshals gigabytes cumulatively. `compress()` also copies
the buffer into a fresh slice (`storage.go:377`). `Load` does `strings.TrimLeft(string(decompressedData), …)`
— a full copy of the plaintext just to peek at the first byte (`storage.go:214`); use `bytes.TrimLeft`.

*Fix:*
- Validate at ingress only (`AddItem`/capture — already done); on save, validate *shape* (count/ID/type)
  or trust internal invariants (`validateItemsLight`). Never re-scan UTF-8 for items that passed at capture.
- Consider `gzip.BestSpeed` for image-heavy histories (base64 of PNG/JPEG barely compresses; CPU
  saved ≫ size cost) — measure both on a realistic fixture; or store image payloads as files
  (content-addressed under `~/.fyclip/blobs/<hash>`) referenced from JSON, so a text copy doesn't
  rewrite 40 MB of images. Bigger redesign — phase it (§6), but it's the real ceiling on save cost.
- Stream marshal→gzip→encrypt→file with pooled buffers instead of materialising each stage
  (`json.Encoder` into the gzip writer into a counting writer; encrypt via `cipher.NewGCM` +
  `io` pipeline or segment encryptor). At minimum reuse `buf` backing via `compressBufPool` like
  the existing writer pool.
- `Load`: move `EnsureThumbnail` backfill off the startup path (P6).

### P9 — Capture path: regex recompilation & full-content sniffing per item · **P2**

*Evidence:* `AutoDetectCategory` (`item.go:262`) runs `regexp.MatchString` (**compiles the pattern
every call**) three times (`:361,369,397`), `isJSON` unmarshals into `interface{}` (allocates the
whole value tree for large JSON), and `isCodeSnippet` does ~20 `strings.Contains` over the full
10 MB content — all per captured item, on the monitor goroutine. `MainWindow`'s search path
inherits preview's sniffers (P5), duplicating `isJSON`/`isCodeContent` logic in two packages
(`item.go:340,408` vs `preview.go:240,335`) with *different* heuristics — categories and preview
can disagree about the same item.

*Fix:* package-level precompiled `var emailRe = regexp.MustCompile(…)` (3 lines); sniff only the
first 4 KB + length/prefix gates (email/phone/URL/path are prefix/short-string phenomena);
`json.Valid` instead of Unmarshal; one shared classifier in `clipboard` used by both category and
preview (store result on item — see P5). This work is on the capture hot path: every copy pays it.

### P10 — Copy-to-clipboard path copies-then-wipes up to 50 MB · **P2**

*Evidence:* `copyItemToClipboard` (`manager.go:1300ff`) allocates a full copy of the content,
`defer wipeSensitiveData(content)` — which does **3× `crypto/rand.Read` over the whole buffer** plus
a zero pass (`storage.go:313`) — then writes. For a 10 MB text that's 40 MB of memory traffic to copy
& wipe data whose original still sits in `history` anyway (the "wipe" protects only the transient
copy, which the GC would reclaim; and Go strings in the history slice are never wiped). Similarly
`clipboardWriteHash` SHA-256s the content again per copy.

*Fix:* write the existing string/bytes directly (`[]byte(item.Content)` conversion already copies
once for `WriteText` consumers — audit per-backend; `golang.design/x/clipboard.WriteText(string)`
takes a string). If wiping is a genuine requirement for *sensitive* items, gate it behind the
sensitive-content detector (`sensitive.go`) and single zero-pass; don't rand-fill 50 MB on every copy.
Reuse the item's stored `Hash` for images (already done) and text where available.

### P11 — Dead/duplicate code carrying runtime cost · **P2**

- `CheckMemoryPressure` (P2): no callers; if revived, move `ReadMemStats` outside `mu` and drop
  forced `runtime.GC()` under lock.
- `ItemPool` (`pool.go:37`): `AddItem` gets a pooled item, copies it **by value** into `history`,
  and never returns the pooled object; `removeAtIndex` returns a *copy* to the pool. Pool just churns
  allocations and its `Put` misses fields (`LastAccessed`, `Category`, `Tags` not reset — latent
  cross-item leakage). Delete the pool or use `[]*Item` consistently (history is already `[]Item`
  with `filtered []*Item` pointing into it — note: appends to `history` can reallocate and invalidate
  `filtered` pointers until next `updateFiltered`; audit that invariant while here).
- `DeleteMultiple`/`TogglePinMultiple`/`BulkCopy`/`OpenFileLocation`/`FilteredSeq`/`Iter`:
  implemented, essentially no UI callers. Either wire them (U3/U6) or remove; dead code still costs
  review + compile + confusion.
- Duplicated `forcedVariantTheme` ×2 (B7), duplicated `formatFileSize` ×2 (`item.go:222`,
  `preview.go:380`), duplicated `isJSON`/code detection (P9), `stripHTMLTags` vs
  `stripHTMLForSearch` near-copies (`item.go:213`, `monitor.go:466`). Consolidate; each dedup is
  also a consistency fix.

### P12 — Startup latency · **P2**

*Evidence:* `app.New()` (`app.go:57`) does config load → Fyne app → window → `NewManager`
(snippets load + full history decrypt/decompress/unmarshal/validate + thumbnail backfill +
index build + monitor start) → UI build → tray, all before `ShowAndRun`. With a large history
(images), first paint waits on crypto + JSON + image decode (P6/P8). No splash/progress.

*Fix:* lazy/async thumbnail backfill (P6); build index maps during load (already) but defer
`PrepareForSearch`/`searchContent` fully to capture-time (P4) so load doesn't lower-case everything;
consider showing the window with a loading row and hydrating the list when ready
(`fyne.Do` refresh pattern already used in `app.go:108`). Measure cold start with 1000-item
fixture incl. 50 images.

---

## 5. Benchmarks & measurements to add (so fixes are provable)

Existing: `BenchmarkUpdateFilteredSearch1000` (~104 µs), `BenchmarkAddItemWithDuplicateScan1000`
(~430 µs), `BenchmarkStorageSave1000` (~4.1 ms) in
`internal/clipboard/perf_bench_test.go`. Add, next to them:

| Benchmark / measure | Covers | Target |
|---|---|---|
| `BenchmarkSearchCaseInsensitive1000`, `…Fuzzy1000`, `…With10MBItem` | P4 | allocs/op ≈ 0–2; no per-item `ToLower` |
| `BenchmarkDisplayText80_10MB`, `BenchmarkSanitizeDisplayText` | P5 | O(80), not O(len) — time flat vs content size |
| `BenchmarkBulkDelete1000`, `BenchmarkDeleteMultiple1000`, `BenchmarkTrimHistory1000` | P3, B4 | linear; no goroutine-stale-map bugs (add correctness test too) |
| `BenchmarkAddItemAutoDetect` (email / 10 MB text / JSON) | P9 | flat vs content size beyond 4 KB sample |
| `BenchmarkStorageLoad1000Images` (with missing thumbnails) | P6/P12 | no thumbnail work on load path |
| Race run: `go test -race ./...` in CI | P2/B5 | clean (today's `GetItem` mutation should fail it) |
| Idle profile: 60 s `pprof` + `strace -c -e execve` while idle on Linux | P1 | ≈0 execs/s; <0.1% CPU idle |
| Preview render bench (10 MB text / JSON / HTML) | P5 | single markdown parse; sniff ≤16 KB |

Suggested CI gate: run benchmarks with `-benchmem` on PRs touching `internal/clipboard` and compare
against the table in `PERFORMANCE_SUGGESTIONS.md` (fail on >10% regression in the three headline benches).

---

## 6. Proposed shape of the fixed UI (sketch)

```
┌──────────────────────────────────────────────────────────────────────┐
│ 🔍 Search history…                          [Aa] [.*] [~]  [✕]     │  ← search + options popover + result count
│ [Type: All▾] [Pinned ☑] [Sort: Newest▾] [📅 Date▾]   42 results    │  ← visible, removable filter chips
├───────────────────────────────┬──────────────────────────────────────┤
│ ▸ [thumb] Design mockup.png   │  PNG Image · 2.3 MB · 2026-12-27    │
│     Image · 3h ago · ×4  📌   │  ┌──────────────────────────────┐    │
│ ▸ [T] func main() { … }       │  │            image             │    │
│     Code · 5h ago             │  └──────────────────────────────┘    │
│ ▸ [↗] https://example.com/…   │  [Copy] [Export] [Open folder]     │
│     Links · yesterday         │                                      │
├───────────────────────────────┴──────────────────────────────────────┤
│ ⧉ Copy  📌 Pin  🗑 Delete │ ⏸ Paused 4:32 │ ⋯ More               │  ← ONE toolbar row
│ Total 128 · Pinned 12 · Showing 42 · Last copied 14:02             │
└──────────────────────────────────────────────────────────────────────┘
Right-click row → Copy · Copy as plain text · Copy as HTML · Pin · Export · Open location · Delete
Double-click row → Copy (and close if Quick Panel)   ·   F1 → Quick Panel (type to filter)
```

---

## 7. Roadmap

**Phase 0 — correctness quick wins (days).** B1 focus hack removal (use canvas shortcuts/list focus),
B2 pause/resume, B3 `dirty` audit (set it in *every* mutator — best enforced by routing all saves
through a single `markDirtyLocked()` helper + a test that pin-then-save-then-reload round-trips),
B4/P3 one-pass bulk delete (fixes bug + perf together), P2 read-purity + incremental `pinnedCount`,
B9 rune-safe truncation, `sort.Ints` in `DeleteMultiple`. Ship with regression tests
(race detector on, bulk-delete correctness, pin persistence).

**Phase 1 — UI structure (1–2 weeks).** U1 toolbar collapse + tooltips/shortcut hints,
U4 list rows (thumbnails, category chip, two-line rows) + empty states, U5 search debounce +
options popover + result count, U6 preview single-parse + manager-routed copy + file actions,
U8 real Settings (wire config), U9 status-bar feedback + Undo for delete/clear, B7/B8 fixes,
single-source version + embedded icon. Copy pass: fix "global hotkey" claims until real (U3/U7).

**Phase 2 — hot-path performance (1–2 weeks).** P1 change-detection-first monitoring + adaptive
interval, P4 search hoisting/precompute, P5 bounded DisplayText/preview sniffing, P6 async
thumbnails with `x/image/draw`, P7 `GetFilteredN`/`RefreshItem`, P8 light validation on save +
`bytes.TrimLeft` + compression-level measurement, P9 precompiled regexes + shared classifier,
P10 copy-path audit, P11 dead-code removal. Gate each on its §5 benchmark.

**Phase 3 — bigger bets (roadmap, separately scoped).** True event-driven clipboard monitoring +
real global hotkey (per-platform), Quick Panel as type-to-filter launcher (U7), content-addressed
image blob storage (P8), snippet edit/share, i18n via Fyne translations (no l10n hooks exist today),
persisted window/split/search options (U2).

*Implemented in PR #118 (see Status update 4) except snippet share + i18n, which remain roadmap
items; runtime verification of the platform watchers/hotkey still needs a desktop (§8).*

---

## 8. Verification checklist (manual QA for the above)

- [ ] Typing in Search never loses focus; arrows still navigate list; Enter copies first match.
- [ ] Pause → button shows countdown → Resume works immediately; tray shows state.
- [ ] Pin item → restart → still pinned. Copy item ×3 → restart → ×3 preserved.
- [ ] Multi-select delete of 50 mixed items deletes exactly those (pinned skipped), others intact.
- [ ] Search: case-sensitive `Foo` ≠ `foo`; invalid regex shows error; fuzzy finds subsequence.
- [ ] 10 MB text item: list scrolls smoothly, preview opens <~100 ms, no multi-MB markdown parse.
- [ ] Screenshot/image item: thumbnail visible in list; preview shows image XOR info, not both.
- [ ] Idle 60 s on Linux: `strace` shows ~0 `wl-paste`/`xclip` execs; CPU ≈ 0. (Phase 3: the event-driven watcher should make this hold on Wayland and X11 alike — verify.)
- [ ] Theme Dark → restart → still Dark, button reads "Dark".
- [ ] Narrow window (~480 px): no horizontal clipping; preview reachable; dialogs usable.
- [ ] Empty history & no-search-results states explain themselves with a clear-filter action.
- [ ] `go test -race ./...` clean; headline benchmarks not regressed >10%.
- [ ] `Ctrl+Shift+V` opens the Quick Panel from another app (X11 / XWayland / Windows / macOS); F1 still works while focused; disabling it in Settings sticks across restart.
- [ ] Image item copied → restart → preview shows it and Copy still pastes the image (blob store); a pre-Phase-3 history file still loads and migrates its images to blobs on first save.
- [ ] `~/.fyclip/blobs/` disk usage stays bounded after deleting image items (prune on save).

---

## Appendix A — Files scanned

`main.go` · `internal/app/{app,single_instance*}.go` · `internal/clipboard/{manager,monitor,native,item,storage,search,snippet,backup,exclusion,sensitive,validation,pool,perf_bench_test}.go` ·
`internal/ui/{window,toolbar,list,preview,quickpanel,search,status,dialogs,update_dialogs}.go` ·
`internal/config/{config,validation}.go` · `internal/tray/tray.go` ·
`internal/update/checker.go` (skimmed) · `go.mod` · `PERFORMANCE_SUGGESTIONS.md` · `README.md` (claims cross-checked).

## Appendix B — Already good; keep

Encrypted (AES-256-GCM) + gzipped, atomically-renamed storage with size limits (`storage.go`);
hash-indexed O(1) duplicate/ID lookups; debounced save (250 ms) and UI update (200 ms) dispatchers;
monitor-side hash dedup incl. programmatic-copy suppression; Wayland-aware polling throttle;
preview image cache + "already rendered" guard (`preview.go:124`); validation at capture;
existing benchmark suite and the 13 optimisations already landed per `PERFORMANCE_SUGGESTIONS.md`.
