# FyClip Performance Improvement Suggestions

This document proposes concrete performance optimizations for FyClip, organized by impact and effort. Each suggestion references the relevant source files and line numbers, and ties back to the existing benchmarks documented in `README.md`.

## Current Baseline (from README.md)

| Benchmark | ns/op | B/op | allocs/op | Status |
|---|---|---|---|---|
| `BenchmarkUpdateFilteredSearch1000` | ~104,000 | 255 | 5 | Implemented (sort.Slice) |
| `BenchmarkAddItemWithDuplicateScan1000` | ~430,000 | ~158,500 | ~1,400 | Implemented (sort.Slice + batch removal) |
| `BenchmarkStorageSave1000` | ~4,100,000 | ~540,000 | ~2,030 | Implemented (gzip pool + dirty flag) |

Measured with `go test -bench '.' -benchmem -count=3 ./internal/clipboard` on Linux/Pentium G4560.
The `AddItem` and `Storage.Save` benchmarks dominate cost and allocation. Implemented changes target those paths first.

---

## Implemented Changes

### 1. trimHistory — O(n²) bubble sort → sort.Slice + descending-index removal ✅

**File:** `internal/clipboard/manager.go` (`trimHistory`, ~line 392)

`trimHistory` previously sorted all unpinned items with a nested loop (O(n²)) and looked up each item's current index by scanning all history (O(n) per removal). Now uses `sort.Slice` by `LastAccessed` ascending, collects removal indices, sorts them, and removes from highest to lowest so earlier removals don't shift later indices.

**Impact:** `BenchmarkAddItemWithDuplicateScan1000` improved ~5.3x (2.15ms → ~0.43ms).

### 2. updateFiltered — O(n²) bubble sort → sort.Slice ✅

**File:** `internal/clipboard/manager.go` (`updateFiltered`, ~line 493)

When `sortByDate` is enabled, unpinned items are now sorted with `sort.Slice` instead of a bubble sort. Sorts descending (newest first) to match the original behavior and existing tests.

**Impact:** O(n log n) date sort; faster UI refresh on search/filter changes with date sorting enabled.

### 3. gzip buffer pooling ✅

**File:** `internal/clipboard/storage.go` (`compress`, `decompress`)

Added `gzipWriterPool` and `gzipReaderPool` (`sync.Pool`) to reuse `*gzip.Writer`/`*gzip.Reader` across save/load cycles instead of allocating new ones each call. Writers are reset and returned to the pool after use.

**Impact:** `BenchmarkStorageSave1000` allocation dropped from 1,292,749 B/op to ~540,000 B/op (~59% less).

### 4. Dirty-flag save skip ✅

**File:** `internal/clipboard/manager.go`

Added a `dirty bool` field on `Manager`. Set to `true` in `AddItem`, `removeAtIndex`, and `ClearUnpinned`. `saveHistoryNow` now returns early when `dirty` is false, skipping the marshal/gzip/AES-encrypt/write cycle when nothing changed since the last save. The flag is reset to `false` after a successful save.

**Impact:** `saveHistoryNow` becomes a no-op during idle periods with no clipboard changes.

### 5. Regex cache LRU eviction ✅

**File:** `internal/clipboard/search.go`

Added `regexOrder []string` tracking insertion order. When the cache reaches 128 entries, the oldest entry is evicted (`evictOldestRegexLocked`) instead of discarding the entire map with `regexCache = make(...)`.

**Impact:** No more cache-thrash recompilation spikes when many distinct patterns are used.

### 6. memoryPressureCheck frequency ✅

**File:** `internal/clipboard/manager.go` (`CheckMemoryPressure`)

Base interval increased 30s → 60s; under pressure interval 10s → 20s. Reduces `runtime.ReadMemStats` calls (which force a GC scan) for long-running sessions.

### 7. FilteredSeq range-over-func ✅

**File:** `internal/clipboard/manager.go` (`FilteredSeq`)

Added `FilteredSeq(yield func(Item) bool)` alongside the existing `GetFiltered()`. Iterates filtered items under `RLock` without allocating a copy of the slice. Callers that only need to read can use `FilteredSeq` to avoid the `[]Item` copy.

---

## Remaining / Not Implemented

### Thumbnail skip-if-exists (already present) ✅

`Item.EnsureThumbnail()` (`item.go:184-188`) already skips regeneration when `Thumbnail != ""`. Thumbnails are persisted in the JSON serialization, so they survive restarts. No change needed.

### os.Stat in validateFilePath (intentionally kept)

`validateFilePath` (`manager.go`) retains its `os.Stat` safety check. Files can be deleted between clipboard capture and paste/preview, so re-validation is a deliberate defense-in-depth measure, not a performance bug.

### bytes.Builder/strings.Builder audit (already compliant)

`stripHTMLForSearch`, `sanitizeDisplayText`, `escapeHTML`, and `escapeMarkdown` all already use `strings.Builder`. No remaining `+=` string concatenation in hot paths.

### Defer non-critical saves until idle (not implemented)

The debounced save dispatcher (`manager.go`, ~line 1493) already coalesces saves with a 250ms debounce. Aggressive idle-based deferral (1–2s) was not implemented because it risks losing recent clipboard changes on unexpected exit.

### pprof confirmation

Baseline profiling commands from the original suggestions remain valid:

```bash
go test -bench . -benchmem ./internal/clipboard
go test -cpuprofile cpu.prof -memprofile mem.prof -bench . ./internal/clipboard
go tool pprof cpu.prof
```

---

## Additional Implemented Changes (Go 1.26.1)

### 8. iter.Seq support ✅

**File:** `internal/clipboard/manager.go` (`Iter`)

Added `Iter() iter.Seq[Item]` alongside `FilteredSeq`. Uses Go 1.23+ `iter` package (now available with Go 1.26.1) for zero-copy, range-over-func style iteration: `for item := range m.Iter() { ... }`. Delegates to `FilteredSeq` to avoid code duplication.

### 9. Regex search: goroutine removal ✅

**File:** `internal/clipboard/search.go` (`searchWithRegex`)

Removed the per-match goroutine+channel+`context.WithTimeout` allocation. Since input is capped at 10,000 chars and patterns are validated for nested quantifiers, `re.MatchString(content)` is called directly. Eliminates one context, one channel, one goroutine, and one select per regex match.

### 10. Case-insensitive substring search without allocation ✅

**File:** `internal/clipboard/search.go` (`searchWithSubstring`)

Case-insensitive mode no longer calls `strings.ToLower(content)` (which allocated a full copy of the search content). Instead lowercases the small query once and scans content with `strings.EqualFold` per position.

### 11. updateFiltered — single slice reset ✅

**File:** `internal/clipboard/manager.go` (`updateFiltered`)

Removed the duplicate `m.filtered = m.filtered[:0]` reset. The slice capacity is now ensured once before appending pinned + unpinned items.

### 12. SafeString — avoid double string conversion ✅

**File:** `internal/clipboard/validation.go` (`SafeString`)

Uses `utf8.Valid(data)` instead of `utf8.ValidString(string(data))`, avoiding a `[]byte`→`string` conversion solely for UTF-8 validation.

---

## Additional Implemented Changes (IMPROVEMENT.md audit follow-up, PR #115)

Supersedes/fixes items 10–11 in part. No new benchmark numbers were recorded for these (the `Tests`
workflow runs correctness + race tests, not benchmarks — re-measure with the commands at the top of
this file on your hardware; the baseline table above remains the reference).

### 14. One-pass bulk delete — O(n), replaces O(n·k) + stale-index loop ✅

**File:** `internal/clipboard/manager.go` (`deleteByIDsLocked`, `BulkDelete`, `DeleteMultiple`)

Bulk removal previously called `removeAtIndex` per item: each call shifts the slice and marks every
following index modified (O(n) per removal), and the next `idIndexMap` lookup used stale indices, so
multi-delete could remove the wrong items (IMPROVEMENT.md B4). Now IDs are collected into a set and
history is filtered in a single pass reusing the backing array, with one index rebuild. `DeleteMultiple`'s
leftover O(n²) bubble sort is gone. `updateFilteredLocked` lets bulk ops rebuild the filtered view
before releasing the lock.

### 15. Read-pure item access — no per-render mutation ✅

**File:** `internal/clipboard/manager.go` (`GetItem`, `GetSelected`, `SetSelected`)

`GetItem`/`GetSelected` previously wrote `LastAccessed` (plus a map lookup) on *every* call — i.e. per
rendered list row — mutating shared state under a read lock (B5). Reads are now pure copies; the LRU
timestamp is touched only on genuine use: selection (`SetSelected`, write lock) and copy
(`incrementCopyCount`).

### 16. Search cache pre-built at capture/load; substring = one `strings.Contains` ✅

**Files:** `internal/clipboard/manager.go` (`AddItem`, `loadHistory`), `internal/clipboard/search.go`

The lower-cased `searchContent` cache is now built in `AddItem`/`loadHistory` instead of lazily on the
first keystroke (which lower-cased the whole history then). Case-insensitive substring search is a
single `strings.Contains(loweredContent, strings.ToLower(query))` — replacing the per-position
`EqualFold` byte-slicing scan from item 10 (which could also split UTF-8 runes). Case-sensitive, fuzzy
and regex modes now correctly run against the original-case content (item 10's approach searched the
lowered cache, breaking case-sensitive matching, B6).

### 17. Regex cache: read-lock fast path, match outside the lock, UTF-8-safe truncation ✅

**File:** `internal/clipboard/search.go` (`searchWithRegex`, `truncateRunesSafeBytes`)

Cache hits take `RLock` and `MatchString` runs after unlocking (previously a write lock was held for
the whole match, serialising searches). Input truncation to 10,000 bytes now backs off to a valid
UTF-8 boundary instead of slicing mid-rune.

### 18. `updateFiltered` — day boundaries hoisted out of the match closure ✅

**File:** `internal/clipboard/manager.go` (`updateFilteredLocked`)

`startOfDay`/`endOfDay` were recomputed for every item on every filter pass; they are now computed
once per pass when a date filter is active.

### 19. Save generation counter — dirty flag can't be lost mid-save ✅

**File:** `internal/clipboard/manager.go` (`markDirtyLocked`, `saveHistoryNow`)

Completes item 4's dirty-flag design: every mutator (including pin/copy-count paths that previously
skipped setting `dirty`, B3) goes through `markDirtyLocked()`, and `saveHistoryNow` only clears
`dirty` if the generation is unchanged since its snapshot — a change made during the save stays dirty
and is persisted by the next save.

### 20. Preview renders markdown once; quick-paste resolves by ID ✅

**Files:** `internal/ui/preview.go` (`showText`), `internal/ui/window.go` (`onQuickPaste`)

Text preview previously called `setMarkdown` (full parse) twice per selection; the footer is now
appended before the single parse. `onQuickPaste` previously copied the entire filtered history via
`GetFiltered()` to find one item; it now uses `FindIndexByID`.

### 21. Adaptive monitor polling + bytes.Equal change detection ✅ (P1)

**File:** `internal/clipboard/monitor.go`

The 300ms fixed ticker is now a timer with backoff: while the clipboard is unchanged the interval
grows ×1.5 per tick up to 2s (base interval is config-driven via `SetInterval`), and any change
resets it instantly. `checkClipboard` compares payloads with `bytes.Equal` against the last-seen
bytes per kind before any SHA-256 is computed, and an unchanged text clipboard skips the
image/HTML/file probes entirely (previously an empty text read triggered up to 4 subprocess reads
per tick). No native reads happen while paused; the loop also wakes at the base interval during a
pause only to notice resume. Event-driven monitoring (`wl-paste --watch`, XCB events,
`AddClipboardFormatListener`) remains the Phase-3 end state — see `IMPROVEMENT.md` §7.

### 22. Bounded DisplayText + preview sniff/render caps ✅ (P5)

**Files:** `internal/clipboard/item.go` (`displayTextBounded`), `internal/ui/preview.go`

`DisplayText(80)` now stops emitting after 80 runes instead of sanitising the whole item and
materialising `[]rune(content)` per row render. Preview detection runs on a 16KB sample and
rendering caps at 512KB (full content still available via Copy).

### 23. Async thumbnails everywhere ✅ (P6/P12)

**Files:** `internal/clipboard/manager.go` (`scheduleThumbnail`), `storage.go`, `monitor.go`

Thumbnail generation moved off both hot paths: the monitor no longer decodes/resizes synchronously
at capture, and `Storage.Load` no longer backfills thumbnails during startup. The manager spawns a
background goroutine per missing thumbnail (capture-time and load-time backfill), stores the result
by ID, marks dirty, and the debounced save persists it. Shutdown waits for in-flight generations.

### 24. Light save validation + gzip BestSpeed + bytes.TrimLeft ✅ (P8)

**File:** `internal/clipboard/storage.go`

Saves now run shape-only validation (count, unique IDs, type range): full per-item UTF-8 validation
already ran at capture (`AddItem`) and still runs at `Load` for data from disk. Load peeks at the
first JSON byte with `bytes.TrimLeft` instead of copying the whole plaintext to a string. gzip
level is `BestSpeed` (base64 image payloads barely compress).

### 25. Precompiled category regexes + sampled classification ✅ (P9)

**File:** `internal/clipboard/item.go`

Email/phone/file-path patterns compiled once at init instead of per capture; code-snippet
indicators scan only the first 4KB; `isJSON` uses `json.Valid` instead of materialising the value
tree (bracket-shape heuristic beyond 64KB).

### 26. Direct-write copy path + stored-hash reuse ✅ (P10)

**File:** `internal/clipboard/manager.go` (`copyItemToClipboard`, `clipboardWriteHash`)

Copies no longer allocate a full-content duplicate and wipe it with 3×crypto/rand passes; the
item's own strings are written directly (the history retains the original anyway). The
programmatic-copy suppression hash reuses the capture-time `Item.Hash` (identical algorithm)
instead of re-hashing up to 50MB per copy.

### 27. Incremental pinnedCount + dead-code removal ✅ (P2/P11)

**Files:** `internal/clipboard/manager.go`, deleted `pool.go`

`GetStats` no longer rescans history to count pinned items (`pinnedCount` maintained on every
pin/unpin/add/remove and recomputed by `buildIndexMaps`). Deleted: `CheckMemoryPressure` +
helpers (no callers; forced `runtime.GC()` under the manager lock and irreversibly shrank
`maxHistoryItems`) and `ItemPool` (`AddItem` copied the pooled pointer by value into history and
never returned it; `Put` missed field resets). `GenerateThumbnail`/`CompressImage` now share one
`resizeNearest`; the UI preview uses the exported `clipboard.FormatFileSize`.

### Still open (Phase 3, see IMPROVEMENT.md §7)

True event-driven clipboard monitoring and a real global hotkey (per-platform), content-addressed
image blob storage under `~/.fyclip/blobs/` (so a text copy doesn't rewrite image bytes), and
streaming marshal→gzip→encrypt on save. Idle cost today is ~0.5 polls/sec at the 2s backoff cap
(down from 3.3Hz + full-content hashing).

---

## Suggested Priority Order (status)

1. ✅ `trimHistory` sort.Slice + batch removal — biggest win for `AddItem` under load
2. ✅ `updateFiltered` sort.Slice — easy win for date-sorted UI
3. ✅ Thumbnail skip-if-exists — already present in `EnsureThumbnail`
4. ✅ Dirty-flag save skip — biggest win for `Storage.Save`
5. ✅ gzip buffer pool — lower alloc rate
6. ✅ Regex cache LRU — stable search latency
7. ✅ memoryPressureCheck interval — lower background CPU overhead
8. ✅ FilteredSeq — zero-copy filtered iteration
9. ✅ `Iter() iter.Seq[Item]` — idiomatic Go 1.23+ zero-copy iteration
10. ✅ Regex search goroutine removal — lower per-match allocation
11. ✅ Case-insensitive substring without `strings.ToLower(content)` — lower alloc in search
12. ✅ `updateFiltered` single slice reset — minor alloc reduction
13. ✅ `SafeString` `utf8.Valid(data)` — avoids `[]byte`→`string` conversion
14. ✅ One-pass bulk delete (`deleteByIDsLocked`) — O(n) + fixes stale-index deletions
15. ✅ Read-pure `GetItem`/`GetSelected` — no per-render write/map lookup, race-free reads
16. ✅ Search cache pre-built at capture/load; case-insensitive search = one `strings.Contains`
17. ✅ Regex cache RLock fast path + match outside lock + UTF-8-safe truncation
18. ✅ `updateFiltered` day-boundary hoist
19. ✅ Save generation counter (`markDirtyLocked`) — pin/copy-count persistence, no lost dirty flag
20. ✅ Preview single markdown parse; `onQuickPaste` by-ID lookup (no full-history copy)
21. ✅ Adaptive monitor backoff + `bytes.Equal` change detection before hashing
22. ✅ Bounded `DisplayText` (stops at maxLen runes); preview sniff ≤16KB / render ≤512KB
23. ✅ Async thumbnail generation (capture + load backfill); Load never decodes images
24. ✅ Light save validation; gzip BestSpeed; `bytes.TrimLeft` on load
25. ✅ Precompiled category regexes; 4KB classify sample; `json.Valid`
26. ✅ Direct-write copy path (no copy+wipe); stored-hash reuse for suppression
27. ✅ Incremental `pinnedCount`; dead `CheckMemoryPressure`/`ItemPool` removed
28. ✅ Content-addressed image blobs (`~/.fyclip/blobs/`, SHA-256 keys) — unchanged images are never rewritten per save; the history JSON carries keys only; unreferenced blobs pruned on save
29. ✅ Streaming save pipeline (JSON → gzip → chunked AEAD → temp file → rename) — peak memory ≈ one 64 KiB chunk instead of whole-history copies; legacy-format histories still load and migrate
30. ✅ Event-driven clipboard watching (`wl-paste --watch` / XFixes / `WM_CLIPBOARDUPDATE` / NSPasteboard `changeCount`) — zero payload reads while idle (was ≥0.5 Hz even after adaptive backoff), 30 s safety tick, adaptive polling as fallback
31. ✅ Configurable save debounce (`auto_save_interval`, default 5 s, clamped; flush on clean shutdown) + idempotent `Shutdown`

---

## Files Modified

- `internal/clipboard/manager.go` — `AddItem` (dirty flag), `trimHistory` (sort.Slice), `updateFiltered` (sort.Slice + single reset), `removeAtIndex` (dirty flag), `ClearUnpinned` (dirty flag), `saveHistoryNow` (dirty skip), `CheckMemoryPressure` (intervals), `FilteredSeq` (new), `Iter` (new)
- `internal/clipboard/storage.go` — `compress` (gzip pool), `decompress` (gzip pool), pool declarations
- `internal/clipboard/search.go` — regex cache with `regexOrder` eviction; `searchWithRegex` (goroutine removal, RLock fast path, match outside the lock, UTF-8-safe truncation); `searchWithSubstring` (lowered-cache `strings.Contains`)
- `internal/clipboard/validation.go` — `SafeString` (`utf8.Valid(data)`)
- `internal/clipboard/manager.go` (follow-up) — `deleteByIDsLocked`/`BulkDelete`/`DeleteMultiple` one-pass filter; pure `GetItem`/`GetSelected` + LRU touch in `SetSelected`; `updateFilteredLocked` (day-boundary hoist); `markDirtyLocked` + save generation counter; `PrepareForSearch` in `AddItem`/`loadHistory`
- `internal/ui/preview.go` / `internal/ui/window.go` (follow-up) — single markdown parse in `showText`; `onQuickPaste` via `FindIndexByID`
- `internal/clipboard/blob.go` / `streamcrypto.go` / `storage.go` (Phase 3) — content-addressed blob store; chunked-AEAD streaming writer/reader; streaming `Save`/`Load` with legacy fallback; blob migration + prune in `Save`
- `internal/clipboard/watch_*.go` / `internal/hotkey/` (Phase 3) — per-platform event watchers (wl FIFO, XFixes, Win32 listener, NSPasteboard changeCount) and the global-hotkey package behind the monitor's event-driven mode
