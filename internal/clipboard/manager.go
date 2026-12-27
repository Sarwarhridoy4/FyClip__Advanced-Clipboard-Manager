// File: internal/clipboard/manager.go
package clipboard

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"iter"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	MaxHistoryItems = 1000
	UpdateDebounce  = 200 * time.Millisecond
	SaveDebounce    = 250 * time.Millisecond

	// Shutdown timeout for graceful shutdown
	ShutdownTimeout = 10 * time.Second

	// Security limits for clipboard content
	MaxClipboardTextSize  = 10 * 1024 * 1024 // 10MB max text content
	MaxClipboardImageSize = 50 * 1024 * 1024 // 50MB max image content
	MaxClipboardPathSize  = 4096             // 4KB max file path length
)

// AddItemResult describes the result of adding a clipboard item.
type AddItemResult struct {
	Added          bool
	MovedDuplicate bool
}

// ShutdownHook is a function that runs during shutdown
type ShutdownHook func(ctx context.Context) error

// Manager handles clipboard history and operations
type Manager struct {
	mu         sync.RWMutex
	ctx        context.Context
	cancel     context.CancelFunc
	history    []Item
	filtered   []*Item // Changed to pointers to reduce memory copies
	storage    *Storage
	snippets   *SnippetManager
	exclusions *ExclusionManager
	native     *NativeClipboard
	monitor    *Monitor
	backup     *BackupManager

	// Shutdown hooks
	shutdownHooks []ShutdownHook

	// Index maps for O(1) lookups
	hashIndexMap map[string]int // hash+type -> index in history
	idIndexMap   map[string]int // id -> index in history

	// Differential tracking for optimized index updates
	indexNeedsFullRebuild bool         // Flag to track if full rebuild is needed
	modifiedIndices       map[int]bool // Track which indices have been modified

	// dirty indicates history has changed since the last successful save.
	dirty bool
	// saveGen is incremented on every change to history. saveHistoryNow
	// snapshots it before saving and only clears dirty if no change
	// happened while the save was in flight, so a concurrent mutation
	// can never be silently dropped by a completed save (B3).
	saveGen uint64

	selectedIndex   int
	searchQuery     string
	searchOptions   *SearchOptions
	showPinnedOnly  bool
	sortByDate      bool
	dateFrom        time.Time
	dateTo          time.Time
	filterByDate    bool
	lastCopied      time.Time
	maxHistoryItems int
	pauseDuration   time.Duration // default pause length (config, U8)

	updateChan   chan struct{}
	saveChan     chan struct{}
	shutdownChan chan struct{}
	running      bool

	// pinnedCount is maintained incrementally (and recomputed by
	// buildIndexMaps) so GetStats is O(1) instead of rescanning history.
	pinnedCount int

	// lastDeleted holds items removed by the most recent
	// Delete/ClearUnpinned/BulkDelete/DeleteMultiple so the UI can
	// offer Undo (U9). Expires after undoWindow.
	lastDeleted   []Item
	lastDeletedAt time.Time

	// thumbWG tracks background thumbnail generation goroutines so
	// Shutdown can wait for them.
	thumbWG sync.WaitGroup

	// saveDebounceNs is the debounced-save delay (auto_save_interval
	// config, Phase 3). Defaults to SaveDebounce; the app layer sets
	// it from config. Atomic: read by the save dispatcher goroutine.
	saveDebounceNs atomic.Int64

	// shutdownOnce makes Shutdown idempotent (tray Quit and the app
	// Run defer both call it; a second close(shutdownChan) would
	// panic).
	shutdownOnce sync.Once

	// Callbacks
	onUpdate func()
	onError  func(error)
	onInfo   func(string)
}

// Config holds manager configuration
type Config struct {
	StoragePath string
	OnUpdate    func()
	OnError     func(error)
	OnInfo      func(string)
}

// NewManager creates a new clipboard manager
func NewManager(cfg Config) (*Manager, error) {
	ctx, cancel := context.WithCancel(context.Background())

	storage, err := NewStorage(cfg.StoragePath)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("failed to create storage: %w", err)
	}

	native, err := NewNativeClipboard()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("failed to initialize clipboard: %w", err)
	}

	m := &Manager{
		ctx:                   ctx,
		cancel:                cancel,
		storage:               storage,
		snippets:              NewSnippetManager(storage),
		exclusions:            NewExclusionManager(),
		native:                native,
		backup:                NewBackupManager(storage),
		hashIndexMap:          make(map[string]int),
		idIndexMap:            make(map[string]int),
		indexNeedsFullRebuild: false,
		modifiedIndices:       make(map[int]bool),
		selectedIndex:         -1,
		updateChan:            make(chan struct{}, 10), // Reduced from 100 - updates are debounced
		saveChan:              make(chan struct{}, 1),
		shutdownChan:          make(chan struct{}),
		running:               true,
		maxHistoryItems:       MaxHistoryItems,
		searchOptions:         DefaultSearchOptions(),
		onUpdate:              cfg.OnUpdate,
		onError:               cfg.OnError,
		onInfo:                cfg.OnInfo,
	}

	m.saveDebounceNs.Store(SaveDebounce.Nanoseconds())

	// Load snippets
	if err := m.snippets.LoadSnippets(); err != nil {
		// Log but don't fail - snippets are optional
		if cfg.OnError != nil {
			cfg.OnError(fmt.Errorf("failed to load snippets: %w", err))
		}
	}

	// Load history. A corrupt/unreadable history file must not brick
	// the app (U12): quarantine it aside and start empty.
	if err := m.loadHistory(); err != nil {
		if qerr := m.quarantineHistory(err); qerr != nil {
			return nil, fmt.Errorf("failed to load history: %w", err)
		}
	}

	// Start update dispatcher
	go m.updateDispatcher()
	go m.saveDispatcher()

	// Create and start monitor
	m.monitor = NewMonitor(m, native)
	m.monitor.Start()

	return m, nil
}

// loadHistory loads history from storage
func (m *Manager) loadHistory() error {
	items, err := m.storage.Load()
	if err != nil {
		return err
	}

	// Pre-build the lower-cased search cache here, at load time, rather
	// than lazily on the first keystroke (see SearchItem).
	for i := range items {
		items[i].PrepareForSearch()
	}

	var thumbBackfill []string
	for _, it := range items {
		if it.Type == TypeImage && it.Thumbnail == "" && (it.ImageData != "" || it.ImageBlobKey != "") {
			thumbBackfill = append(thumbBackfill, it.ID)
		}
	}

	m.mu.Lock()
	m.history = items
	m.buildIndexMaps()
	// History now matches disk exactly.
	m.dirty = false
	m.saveGen++
	m.mu.Unlock()

	m.updateFiltered()
	// Thumbnail backfill happens off the startup path (P6/P12):
	// Storage.Load no longer generates them synchronously.
	for _, id := range thumbBackfill {
		m.scheduleThumbnailByID(id)
	}
	return nil
}

// quarantineHistory renames a corrupt history file aside and resets
// in-memory state to an empty history (U12). The original error is
// reported via OnError so the user learns what happened; nothing is
// silently discarded — the quarantined file stays on disk.
func (m *Manager) quarantineHistory(loadErr error) error {
	quarantined, err := m.storage.Quarantine()
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.history = nil
	m.buildIndexMaps()
	m.selectedIndex = -1
	m.dirty = false
	m.saveGen++
	m.mu.Unlock()
	m.updateFiltered()
	if m.onError != nil {
		m.onError(fmt.Errorf("history file was unreadable (%v); moved to %s and started with an empty history", loadErr, quarantined))
	}
	return nil
}

// scheduleThumbnailByID regenerates a missing thumbnail for the item
// with the given ID in the background (P6). The monitor and startup
// paths must never block on thumbnail generation.
func (m *Manager) scheduleThumbnailByID(id string) {
	m.mu.RLock()
	var snap Item
	found := false
	if idx, exists := m.idIndexMap[id]; exists && idx < len(m.history) {
		snap = m.history[idx]
		found = true
	}
	m.mu.RUnlock()
	if !found {
		return
	}
	// Blob-backed items resolve through the store; inline items
	// decode from base64 (both via ImageBytes).
	data, err := m.ImageBytes(&snap)
	if err != nil || len(data) == 0 {
		return
	}
	m.scheduleThumbnailBytes(id, data)
}

// scheduleThumbnailBytes generates the thumbnail for id from raw
// image bytes in the background and stores it back by ID, marking
// history dirty so the debounced save persists it.
func (m *Manager) scheduleThumbnailBytes(id string, data []byte) {
	if id == "" || len(data) == 0 {
		return
	}
	m.thumbWG.Add(1)
	go func() {
		defer m.thumbWG.Done()
		select {
		case <-m.ctx.Done():
			return
		default:
		}
		thumb := GenerateThumbnailFromBytes(data)
		if thumb == "" {
			return
		}
		m.mu.Lock()
		m.ensureIndicesUpToDate()
		if pos, ok := m.idIndexMap[id]; ok && m.history[pos].Thumbnail == "" {
			m.history[pos].Thumbnail = thumb
			m.markDirtyLocked()
			m.mu.Unlock()
			m.queueSaveHistory()
			m.triggerUpdate()
			return
		}
		m.mu.Unlock()
	}()
}

// buildIndexMaps rebuilds the hash and ID index maps from history
func (m *Manager) buildIndexMaps() {
	m.hashIndexMap = make(map[string]int, len(m.history))
	m.idIndexMap = make(map[string]int, len(m.history))
	m.pinnedCount = 0
	for i, item := range m.history {
		if item.Pinned {
			m.pinnedCount++
		}
		// Create composite key with type for hash to handle same content different types
		hashKey := item.Hash + ":" + strconv.Itoa(int(item.Type))
		m.hashIndexMap[hashKey] = i
		m.idIndexMap[item.ID] = i
	}
	// Reset differential tracking after full rebuild
	m.indexNeedsFullRebuild = false
	m.modifiedIndices = make(map[int]bool)
}

// rebuildModifiedIndices performs differential index rebuild for only modified indices
func (m *Manager) rebuildModifiedIndices() {
	if m.indexNeedsFullRebuild {
		m.buildIndexMaps()
		return
	}

	if len(m.modifiedIndices) == 0 {
		return // No changes to rebuild
	}

	// Rebuild only the modified indices
	for index := range m.modifiedIndices {
		if index >= len(m.history) {
			continue // Index no longer valid
		}
		item := m.history[index]
		hashKey := item.Hash + ":" + strconv.Itoa(int(item.Type))
		m.hashIndexMap[hashKey] = index
		m.idIndexMap[item.ID] = index
	}

	// Clear the modified indices tracking
	m.modifiedIndices = make(map[int]bool)
}

// ensureIndicesUpToDate ensures that index maps are up to date before operations that depend on them
func (m *Manager) ensureIndicesUpToDate() {
	m.rebuildModifiedIndices()
}

// queueSaveHistory schedules a debounced save of history.
func (m *Manager) queueSaveHistory() {
	if !m.running {
		return
	}

	select {
	case m.saveChan <- struct{}{}:
	default:
		// Save already queued.
	}
}

// saveHistory persists history to storage (internal)
func (m *Manager) saveHistory() {
	m.queueSaveHistory()
}

// markDirtyLocked records that history changed and must be persisted.
// Caller must hold m.mu (write lock). Every mutator of history must call
// this — a mutation that skips it can be silently dropped by
// saveHistoryNow's dirty check (B3).
func (m *Manager) markDirtyLocked() {
	m.dirty = true
	m.saveGen++
}

// saveHistoryNow writes a snapshot to storage immediately.
func (m *Manager) saveHistoryNow() {
	m.mu.RLock()
	if !m.dirty {
		m.mu.RUnlock()
		return
	}
	items := make([]Item, len(m.history))
	copy(items, m.history)
	gen := m.saveGen
	m.mu.RUnlock()

	migrations, err := m.storage.Save(items)
	if err != nil {
		if m.onError != nil {
			m.onError(fmt.Errorf("failed to save history: %w", err))
		}
		return
	}

	m.mu.Lock()
	// Apply blob migrations to the live items (the save only saw a
	// snapshot): drop the in-memory base64 now that the bytes are
	// content-addressed on disk (Phase 3).
	for i := range m.history {
		if mig, ok := migrations[m.history[i].ID]; ok && m.history[i].ImageData != "" {
			m.history[i].ImageBlobKey = mig.Key
			m.history[i].ImageSize = mig.Size
			m.history[i].ImageData = ""
		}
	}
	// Only clear dirty if nothing changed while the save was in flight;
	// otherwise the newer change would never be persisted.
	if m.saveGen == gen {
		m.dirty = false
	}
	m.mu.Unlock()
}

// SaveHistory is a public method to force save history
func (m *Manager) SaveHistory() {
	m.saveHistory()
}

// ReloadHistory reloads history from storage
func (m *Manager) ReloadHistory() error {
	return m.loadHistory()
}

// AddItem adds a new item to history
func (m *Manager) AddItem(item Item) AddItemResult {
	if ValidateItem(&item) != nil {
		return AddItemResult{}
	}
	if item.Content == "" && item.ImageData == "" && item.ImageBlobKey == "" {
		return AddItemResult{}
	}

	// Generate hash if not provided
	if item.Hash == "" {
		if item.Type == TypeText {
			hash := sha256.Sum256([]byte(item.Content))
			item.Hash = hex.EncodeToString(hash[:])
		} else {
			hash := sha256.Sum256([]byte(item.ImageData))
			item.Hash = hex.EncodeToString(hash[:])
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Ensure indices are up to date before lookups
	m.ensureIndicesUpToDate()

	// Create composite key with type for hash
	hashKey := item.Hash + ":" + strconv.Itoa(int(item.Type))

	// Check for duplicate at end (last item check)
	if len(m.history) > 0 {
		last := m.history[len(m.history)-1]
		lastHashKey := last.Hash + ":" + strconv.Itoa(int(last.Type))
		if lastHashKey == hashKey {
			return AddItemResult{}
		}
	}

	// O(1) lookup for existing duplicate using hashIndexMap
	movedDuplicate := false
	if idx, exists := m.hashIndexMap[hashKey]; exists {
		// Remove the existing item
		m.removeAtIndex(idx)
		movedDuplicate = true
	}

	// Add new item. History is []Item values (not pointers), so the
	// old sync.Pool dance — get a pooled pointer, copy it into the
	// slice, never return the pooled object — only churned
	// allocations (P11). Plain value copy instead.
	newItem := item
	newItem.ID = fmt.Sprintf("%d", time.Now().UnixNano())
	if newItem.Timestamp.IsZero() {
		newItem.Timestamp = time.Now()
	}

	// Auto-detect category based on content
	newItem.AutoDetectCategory()

	// Pre-build the lower-cased search cache at capture time so the
	// first search does not lower-case the entire history (see SearchItem).
	newItem.PrepareForSearch()

	needThumbnail := newItem.Type == TypeImage && newItem.Thumbnail == "" && newItem.ImageData != ""

	// Add to history
	newIndex := len(m.history)
	m.history = append(m.history, newItem)
	if newItem.Pinned {
		m.pinnedCount++
	}

	// Mark differential index update needed
	m.modifiedIndices[newIndex] = true
	m.markDirtyLocked()

	// Trim unpinned items
	m.trimHistory()
	m.lastCopied = time.Now()

	if needThumbnail {
		// Background generation: the capture path (monitor goroutine)
		// must not block on image decode/resize (P6).
		if raw, err := base64.StdEncoding.DecodeString(newItem.ImageData); err == nil {
			m.scheduleThumbnailBytes(newItem.ID, raw)
		}
	}

	return AddItemResult{
		Added:          true,
		MovedDuplicate: movedDuplicate,
	}
}

// removeAtIndex removes an item at the given index and updates index maps
// Caller must hold the lock
func (m *Manager) removeAtIndex(idx int) {
	if idx < 0 || idx >= len(m.history) {
		return
	}

	item := m.history[idx]
	if item.Pinned {
		m.pinnedCount--
	}

	// Remove from index maps
	hashKey := item.Hash + ":" + strconv.Itoa(int(item.Type))
	delete(m.hashIndexMap, hashKey)
	delete(m.idIndexMap, item.ID)

	// Remove from history
	m.history = append(m.history[:idx], m.history[idx+1:]...)
	m.markDirtyLocked()

	// Mark all indices from the removal point onward as modified
	// This is necessary because all subsequent indices shift by 1
	for i := idx; i < len(m.history); i++ {
		m.modifiedIndices[i] = true
	}
}

// trimHistory keeps only the most recently used MaxHistoryItems unpinned items (LRU)
func (m *Manager) trimHistory() {
	// First, ensure all items have LastAccessed set (for backward compatibility)
	now := time.Now()
	for i := range m.history {
		if m.history[i].LastAccessed.IsZero() {
			// For existing items without LastAccessed, use creation timestamp as approximation
			if !m.history[i].Timestamp.IsZero() {
				m.history[i].LastAccessed = m.history[i].Timestamp
			} else {
				m.history[i].LastAccessed = now
			}
		}
	}

	// Count unpinned items
	unpinnedCount := 0
	for _, item := range m.history {
		if !item.Pinned {
			unpinnedCount++
		}
	}

	// If we're within limits, no trimming needed
	if unpinnedCount <= m.maxHistoryItems {
		return
	}

	// Collect unpinned items with their indices for sorting by LRU
	type itemWithIndex struct {
		index int
		item  *Item
	}

	var unpinnedItems []itemWithIndex
	for i := range m.history {
		if !m.history[i].Pinned {
			unpinnedItems = append(unpinnedItems, itemWithIndex{index: i, item: &m.history[i]})
		}
	}

	// Sort by LastAccessed ascending (oldest first = least recently used)
	sort.Slice(unpinnedItems, func(i, j int) bool {
		return unpinnedItems[i].item.LastAccessed.Before(unpinnedItems[j].item.LastAccessed)
	})

	// Remove excess items (least recently used first), in descending index order
	// so that earlier removals do not shift the indices of items yet to be removed.
	itemsToRemove := unpinnedCount - m.maxHistoryItems
	removeIndices := make([]int, 0, itemsToRemove)
	for i := 0; i < itemsToRemove && i < len(unpinnedItems); i++ {
		removeIndices = append(removeIndices, unpinnedItems[i].index)
	}
	sort.Ints(removeIndices)
	for i := len(removeIndices) - 1; i >= 0; i-- {
		m.removeAtIndex(removeIndices[i])
	}
}

// updateFiltered updates the filtered list based on search
func (m *Manager) updateFiltered() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.updateFilteredLocked()
}

// updateFilteredLocked rebuilds m.filtered. Caller must hold m.mu
// (write lock). Bulk operations use it to rebuild the filtered view
// before releasing the lock, so readers never observe filtered
// pointers into a history slice that has already shifted.
func (m *Manager) updateFilteredLocked() {
	// Remember the previously selected item by ID so a filter change
	// keeps the user's place; if it vanished, fall back to the first
	// match instead of leaving selection at -1 (U3: Enter right after
	// searching used to yield "No item selected!").
	prevSelectedID := ""
	if m.selectedIndex >= 0 && m.selectedIndex < len(m.filtered) && m.filtered[m.selectedIndex] != nil {
		prevSelectedID = m.filtered[m.selectedIndex].ID
	}

	query := m.searchQuery
	searchOpts := m.searchOptions
	sortByDate := m.sortByDate
	filterByDate := m.filterByDate

	// Hoist day-boundary computation out of the per-item match closure.
	var fromBound, toBound time.Time
	if filterByDate {
		if !m.dateFrom.IsZero() {
			fromBound = startOfDay(m.dateFrom)
		}
		if !m.dateTo.IsZero() {
			toBound = endOfDay(m.dateTo)
		}
	}

	match := func(item *Item) bool {
		if query != "" && !SearchItem(item, query, searchOpts) {
			return false
		}
		if filterByDate {
			itemDate := item.Timestamp
			if !fromBound.IsZero() && itemDate.Before(fromBound) {
				return false
			}
			if !toBound.IsZero() && itemDate.After(toBound) {
				return false
			}
		}
		return true
	}

	var unpinned []*Item
	for i := range m.history {
		item := &m.history[i]
		if item.Pinned {
			continue
		}
		if m.showPinnedOnly {
			continue
		}
		if match(item) {
			unpinned = append(unpinned, item)
		}
	}

	if sortByDate {
		sort.Slice(unpinned, func(i, j int) bool {
			return unpinned[i].Timestamp.After(unpinned[j].Timestamp)
		})
	}

	// Reuse filtered slice capacity
	if cap(m.filtered) < len(m.history) {
		m.filtered = make([]*Item, 0, len(m.history))
	} else {
		m.filtered = m.filtered[:0]
	}
	for i := range m.history {
		item := &m.history[i]
		if !item.Pinned {
			continue
		}
		if match(item) {
			m.filtered = append(m.filtered, item)
		}
	}
	for _, item := range unpinned {
		m.filtered = append(m.filtered, item)
	}

	m.selectedIndex = -1
	if len(m.filtered) > 0 {
		if prevSelectedID != "" {
			for i, it := range m.filtered {
				if it.ID == prevSelectedID {
					m.selectedIndex = i
					break
				}
			}
		}
		if m.selectedIndex < 0 {
			m.selectedIndex = 0
		}
	}
}

func startOfDay(t time.Time) time.Time {
	year, month, day := t.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, t.Location())
}

func endOfDay(t time.Time) time.Time {
	return startOfDay(t).Add(24 * time.Hour).Add(-time.Nanosecond)
}

// SetPinnedOnly controls whether only pinned items are shown.
func (m *Manager) SetPinnedOnly(enabled bool) {
	m.mu.Lock()
	m.showPinnedOnly = enabled
	m.mu.Unlock()

	m.updateFiltered()
	m.triggerUpdate()
}

// TogglePinnedOnly toggles pinned-only filtering and returns the new state.
func (m *Manager) TogglePinnedOnly() bool {
	m.mu.Lock()
	m.showPinnedOnly = !m.showPinnedOnly
	enabled := m.showPinnedOnly
	m.mu.Unlock()

	m.updateFiltered()
	m.triggerUpdate()
	return enabled
}

// IsPinnedOnly returns whether pinned-only filter is enabled.
func (m *Manager) IsPinnedOnly() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.showPinnedOnly
}

// ToggleSortByDate toggles calendar date sorting and returns the new state.
func (m *Manager) ToggleSortByDate() bool {
	m.mu.Lock()
	m.sortByDate = !m.sortByDate
	enabled := m.sortByDate
	m.mu.Unlock()

	m.updateFiltered()
	m.triggerUpdate()
	return enabled
}

// SetSortByDate sets calendar date sorting.
func (m *Manager) SetSortByDate(enabled bool) {
	m.mu.Lock()
	m.sortByDate = enabled
	m.mu.Unlock()

	m.updateFiltered()
	m.triggerUpdate()
}

// IsSortByDate returns whether calendar date sorting is enabled.
func (m *Manager) IsSortByDate() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.sortByDate
}

// SetDateFilter sets a date range filter.
// Pass zero time values to clear the filter.
func (m *Manager) SetDateFilter(from, to time.Time) {
	m.mu.Lock()
	if from.IsZero() && to.IsZero() {
		m.filterByDate = false
		m.dateFrom = time.Time{}
		m.dateTo = time.Time{}
	} else {
		if !from.IsZero() && !to.IsZero() && from.After(to) {
			from, to = to, from
		}
		m.filterByDate = true
		m.dateFrom = from
		m.dateTo = to
	}
	m.mu.Unlock()

	m.updateFiltered()
	m.triggerUpdate()
}

// GetDateFilter returns the current date filter range and whether it is active.
func (m *Manager) GetDateFilter() (from, to time.Time, active bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.dateFrom, m.dateTo, m.filterByDate
}

// ClearDateFilter removes any active date filter.
func (m *Manager) ClearDateFilter() {
	m.SetDateFilter(time.Time{}, time.Time{})
}

// IsDateFilterActive returns whether a date filter is currently applied.
func (m *Manager) IsDateFilterActive() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.filterByDate
}

// SetMaxHistory updates the max number of unpinned items retained.
func (m *Manager) SetMaxHistory(limit int) bool {
	if limit <= 0 {
		return false
	}

	m.mu.Lock()
	m.maxHistoryItems = limit
	m.trimHistory()
	m.mu.Unlock()

	m.updateFiltered()
	m.saveHistory()
	m.triggerUpdate()
	return true
}

// GetMaxHistory returns the configured max unpinned history count.
func (m *Manager) GetMaxHistory() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.maxHistoryItems
}

// PauseMonitoringFor pauses clipboard capture for the specified duration.
func (m *Manager) PauseMonitoringFor(d time.Duration) {
	if m.monitor == nil {
		return
	}
	m.monitor.PauseFor(d)
}

// ResumeMonitoring resumes clipboard capture immediately.
func (m *Manager) ResumeMonitoring() {
	if m.monitor == nil {
		return
	}
	m.monitor.Resume()
}

// IsMonitoringPaused reports whether capture is paused.
func (m *Manager) IsMonitoringPaused() bool {
	if m.monitor == nil {
		return false
	}
	return m.monitor.IsPaused()
}

// SetMonitorInterval updates the clipboard polling interval (U8
// settings). Non-positive values are ignored.
func (m *Manager) SetMonitorInterval(d time.Duration) {
	if m.monitor != nil && d > 0 {
		m.monitor.SetInterval(d)
	}
}

// MonitorPausedRemaining returns how long monitoring stays paused
// (0 when not paused), for the status bar / tray (U1/U10).
func (m *Manager) MonitorPausedRemaining() time.Duration {
	if m.monitor == nil {
		return 0
	}
	return m.monitor.PausedRemaining()
}

// GetBackupManager returns the backup manager
func (m *Manager) GetBackupManager() *BackupManager {
	return m.backup
}

// SearchQuery returns the current search query (for empty-state text).
func (m *Manager) SearchQuery() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.searchQuery
}

// SetPauseDuration sets the default pause length used by
// PauseMonitoringDefault (wired from config PauseDuration, U8).
func (m *Manager) SetPauseDuration(d time.Duration) {
	if d <= 0 {
		return
	}
	m.mu.Lock()
	m.pauseDuration = d
	m.mu.Unlock()
}

// GetPauseDuration returns the default pause length.
func (m *Manager) GetPauseDuration() time.Duration {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.pauseDuration <= 0 {
		return 5 * time.Minute
	}
	return m.pauseDuration
}

// PauseMonitoringDefault pauses capture for the configured default
// duration (5 minutes unless set from config).
func (m *Manager) PauseMonitoringDefault() {
	m.PauseMonitoringFor(m.GetPauseDuration())
}

// SetSearch updates the search query
func (m *Manager) SetSearch(query string) {
	m.mu.Lock()
	m.searchQuery = query
	m.mu.Unlock()

	m.updateFiltered()
	m.triggerUpdate()
}

// SetSearchOptions updates the search options
func (m *Manager) SetSearchOptions(opts *SearchOptions) {
	m.mu.Lock()
	m.searchOptions = opts
	m.mu.Unlock()

	m.updateFiltered()
	m.triggerUpdate()
}

// GetSearchOptions returns the current search options
func (m *Manager) GetSearchOptions() *SearchOptions {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.searchOptions
}

// ToggleRegexSearch toggles regex search mode
func (m *Manager) ToggleRegexSearch() bool {
	m.mu.Lock()
	m.searchOptions.RegexEnabled = !m.searchOptions.RegexEnabled
	enabled := m.searchOptions.RegexEnabled
	m.mu.Unlock()

	m.updateFiltered()
	m.triggerUpdate()
	return enabled
}

// ToggleCaseSensitive toggles case-sensitive search
func (m *Manager) ToggleCaseSensitive() bool {
	m.mu.Lock()
	m.searchOptions.CaseSensitive = !m.searchOptions.CaseSensitive
	enabled := m.searchOptions.CaseSensitive
	m.mu.Unlock()

	m.updateFiltered()
	m.triggerUpdate()
	return enabled
}

// ToggleFuzzySearch toggles fuzzy search mode
func (m *Manager) ToggleFuzzySearch() bool {
	m.mu.Lock()
	m.searchOptions.FuzzyEnabled = !m.searchOptions.FuzzyEnabled
	enabled := m.searchOptions.FuzzyEnabled
	m.mu.Unlock()

	m.updateFiltered()
	m.triggerUpdate()
	return enabled
}

// GetFiltered returns the filtered items (thread-safe)
func (m *Manager) GetFiltered() []Item {
	m.mu.RLock()
	defer m.mu.RUnlock()

	items := make([]Item, len(m.filtered))
	for i, p := range m.filtered {
		items[i] = *p
	}
	return items
}

// FilteredSeq iterates over filtered items without copying the slice.
// The yielded Items are snapshots valid at iteration time; do not mutate
// the returned Item values and expect them to reflect live state.
func (m *Manager) FilteredSeq(yield func(Item) bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, p := range m.filtered {
		if !yield(*p) {
			return
		}
	}
}

// Iter returns an iter.Seq[Item] over filtered items for zero-copy,
// range-over-func style iteration (Go 1.23+). Equivalent to FilteredSeq
// but usable with `for item := range m.Iter() { ... }`.
func (m *Manager) Iter() iter.Seq[Item] {
	return m.FilteredSeq
}

// GetFilteredN returns at most the first n filtered items (P7):
// tray (5) and the quick panel (15) previously copied the entire
// []Item history for a handful of rows.
func (m *Manager) GetFilteredN(n int) []Item {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if n < 0 || n > len(m.filtered) {
		n = len(m.filtered)
	}
	items := make([]Item, n)
	for i := 0; i < n; i++ {
		items[i] = *m.filtered[i]
	}
	return items
}

// GetItemByID returns a filtered item and its filtered index by ID,
// resolving at call time so callers never act on a stale index (U10).
func (m *Manager) GetItemByID(id string) (Item, int, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for i, it := range m.filtered {
		if it.ID == id {
			return *it, i, true
		}
	}
	return Item{}, -1, false
}

// FilterSummary describes the currently active filters in one line
// for the status bar (U10), or "" when nothing is filtering.
func (m *Manager) FilterSummary() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var parts []string
	if m.searchQuery != "" {
		parts = append(parts, fmt.Sprintf("search %q", m.searchQuery))
	}
	if m.showPinnedOnly {
		parts = append(parts, "pinned only")
	}
	if m.filterByDate {
		parts = append(parts, "date filter")
	}
	if m.sortByDate {
		parts = append(parts, "sorted by date")
	}
	joined := ""
	for i, part := range parts {
		if i > 0 {
			joined += " · "
		}
		joined += part
	}
	return joined
}

// StorageSize returns the on-disk size of the encrypted history
// file in bytes, or 0 when it cannot be stated (U10).
// ImageBytes returns the raw image bytes for an item, resolving
// blob-backed items through the storage blob store (Phase 3).
func (m *Manager) ImageBytes(item *Item) ([]byte, error) {
	if m == nil || m.storage == nil {
		return nil, fmt.Errorf("storage unavailable")
	}
	return m.storage.ImageBytes(item)
}

func (m *Manager) StorageSize() int64 {
	fi, err := os.Stat(m.storage.GetPath())
	if err != nil {
		return 0
	}
	return fi.Size()
}

// GetFilteredCount returns the count of filtered items
func (m *Manager) GetFilteredCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.filtered)
}

// GetItem returns an item by index (thread-safe).
//
// It deliberately does NOT update LastAccessed: a pure read must not
// mutate shared state (doing so under RLock is a data race, and it made
// merely rendering/scrolling a row count as "using" the item for LRU
// eviction). LRU timestamps are updated on genuine use instead:
// SetSelected (user picked the item) and CopyToClipboard via
// incrementCopyCount. See B5 in IMPROVEMENT.md.
func (m *Manager) GetItem(index int) (Item, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if index < 0 || index >= len(m.filtered) {
		return Item{}, false
	}

	return *m.filtered[index], true
}

// GetSelected returns the currently selected item. Like GetItem, it is
// a pure read and does not mutate LastAccessed (B5).
func (m *Manager) GetSelected() (Item, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.selectedIndex < 0 || m.selectedIndex >= len(m.filtered) {
		return Item{}, false
	}

	return *m.filtered[m.selectedIndex], true
}

// GetSelectedIndex returns the selected index
func (m *Manager) GetSelectedIndex() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.selectedIndex
}

// SetSelected sets the selected index and records the access time
// used for LRU eviction. Selection is a genuine user action (click or
// arrow key), unlike rendering a row, so this is the right place to
// touch LastAccessed — under the write lock it already holds (B5).
func (m *Manager) SetSelected(index int) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.selectedIndex = index

	if index < 0 || index >= len(m.filtered) {
		return
	}
	m.ensureIndicesUpToDate()
	if idx, exists := m.idIndexMap[m.filtered[index].ID]; exists {
		m.history[idx].UpdateLastAccessed()
	}
}

// TogglePin toggles the pin status of an item
func (m *Manager) TogglePin(index int) bool {
	m.mu.Lock()

	if index < 0 || index >= len(m.filtered) {
		m.mu.Unlock()
		return false
	}

	// Ensure indices are up to date before lookups
	m.ensureIndicesUpToDate()

	targetID := m.filtered[index].ID

	// O(1) lookup using idIndexMap
	idx, exists := m.idIndexMap[targetID]
	if !exists {
		m.mu.Unlock()
		return false
	}

	m.history[idx].Pinned = !m.history[idx].Pinned
	if m.history[idx].Pinned {
		m.pinnedCount++
	} else {
		m.pinnedCount--
	}
	m.markDirtyLocked()

	m.mu.Unlock()

	m.updateFiltered()
	m.triggerUpdate()

	return true
}

// FindIndexByID finds the current index of an item by its ID in the filtered list
func (m *Manager) FindIndexByID(id string) int {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for i, item := range m.filtered {
		if item.ID == id {
			return i
		}
	}
	return -1
}

// Delete removes an item
func (m *Manager) Delete(index int) error {
	m.mu.Lock()

	if index < 0 || index >= len(m.filtered) {
		m.mu.Unlock()
		return fmt.Errorf("invalid index")
	}

	// Ensure indices are up to date before lookups
	m.ensureIndicesUpToDate()

	targetItem := m.filtered[index]
	if targetItem.Pinned {
		m.mu.Unlock()
		return fmt.Errorf("cannot delete pinned items")
	}

	// O(1) lookup using idIndexMap
	idx, exists := m.idIndexMap[targetItem.ID]
	if !exists {
		m.mu.Unlock()
		return fmt.Errorf("item not found")
	}

	m.lastDeleted = []Item{*targetItem}
	m.lastDeletedAt = time.Now()
	m.removeAtIndex(idx)

	m.selectedIndex = -1
	m.mu.Unlock()

	m.updateFiltered()
	m.triggerUpdate()

	return nil
}

// ClearUnpinned removes all unpinned items
func (m *Manager) ClearUnpinned() {
	m.mu.Lock()

	var pinned []Item
	var removed []Item
	for _, item := range m.history {
		if item.Pinned {
			pinned = append(pinned, item)
		} else {
			removed = append(removed, item)
		}
	}
	if len(removed) > 0 {
		m.lastDeleted = removed
		m.lastDeletedAt = time.Now()
	}

	m.history = pinned
	m.markDirtyLocked()
	m.buildIndexMaps()
	m.selectedIndex = -1
	m.mu.Unlock()

	m.updateFiltered()
	m.triggerUpdate()
}

// deleteByIDsLocked removes every unpinned item whose ID is in removeSet
// in a single O(n) pass over history, then rebuilds the index maps once.
//
// Caller must hold m.mu (write lock).
//
// This replaces the previous loop of removeAtIndex calls, which was both
// O(n·k) and incorrect: removeAtIndex shifts all following indices, so
// the next idIndexMap lookup pointed at the wrong item (B4).
func (m *Manager) deleteByIDsLocked(removeSet map[string]bool) int {
	if len(removeSet) == 0 {
		return 0
	}

	deleted := 0
	var removed []Item
	kept := m.history[:0]
	for _, item := range m.history {
		if removeSet[item.ID] && !item.Pinned {
			deleted++
			removed = append(removed, item)
			continue
		}
		kept = append(kept, item)
	}
	// Clear the tail so removed items (potentially large strings) are
	// not retained by the backing array beyond the new length.
	for i := len(kept); i < len(m.history); i++ {
		m.history[i] = Item{}
	}
	m.history = kept

	if deleted > 0 {
		m.selectedIndex = -1
		m.markDirtyLocked()
		m.lastDeleted = removed
		m.lastDeletedAt = time.Now()
		m.buildIndexMaps()
	}
	return deleted
}

// undoWindow is how long a deletion stays undoable (U9).
const undoWindow = 30 * time.Second

// UndoDelete restores the items removed by the most recent
// Delete/ClearUnpinned/BulkDelete/DeleteMultiple, if still within
// undoWindow. Returns the number of items restored.
func (m *Manager) UndoDelete() int {
	m.mu.Lock()
	if len(m.lastDeleted) == 0 || time.Since(m.lastDeletedAt) > undoWindow {
		m.mu.Unlock()
		return 0
	}
	m.ensureIndicesUpToDate()
	restored := m.lastDeleted
	m.lastDeleted = nil
	m.lastDeletedAt = time.Time{}
	count := 0
	for _, item := range restored {
		if _, exists := m.idIndexMap[item.ID]; exists {
			continue
		}
		m.history = append(m.history, item)
		count++
	}
	if count == 0 {
		m.mu.Unlock()
		return 0
	}
	m.trimHistory()
	m.buildIndexMaps()
	m.markDirtyLocked()
	m.updateFilteredLocked()
	m.mu.Unlock()
	m.queueSaveHistory()
	m.triggerUpdate()
	return count
}

// HasUndoableDelete reports whether UndoDelete would restore anything.
func (m *Manager) HasUndoableDelete() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.lastDeleted) > 0 && time.Since(m.lastDeletedAt) <= undoWindow
}

// BulkDelete removes multiple items by their IDs
// Returns the count of successfully deleted items
func (m *Manager) BulkDelete(ids []string) int {
	removeSet := make(map[string]bool, len(ids))
	for _, id := range ids {
		removeSet[id] = true
	}

	m.mu.Lock()
	deleted := m.deleteByIDsLocked(removeSet)
	if deleted > 0 {
		// Rebuild filtered while still holding the lock so readers
		// never see filtered pointers into the shifted history.
		m.updateFilteredLocked()
	}
	m.mu.Unlock()

	if deleted > 0 {
		m.triggerUpdate()
	}

	return deleted
}

// BulkPin pins multiple items by their IDs
// Returns the count of successfully pinned items
func (m *Manager) BulkPin(ids []string) int {
	m.mu.Lock()
	m.ensureIndicesUpToDate()
	pinned := 0

	for _, id := range ids {
		// O(1) lookup using idIndexMap
		idx, exists := m.idIndexMap[id]
		if !exists {
			continue
		}

		if !m.history[idx].Pinned {
			m.history[idx].Pinned = true
			m.pinnedCount++
			pinned++
		}
	}

	if pinned > 0 {
		m.markDirtyLocked()
	}
	m.mu.Unlock()

	if pinned > 0 {
		m.updateFiltered()
		m.triggerUpdate()
	}

	return pinned
}

// BulkUnpin unpins multiple items by their IDs
// Returns the count of successfully unpinned items
func (m *Manager) BulkUnpin(ids []string) int {
	m.mu.Lock()
	m.ensureIndicesUpToDate()
	unpinned := 0

	for _, id := range ids {
		// O(1) lookup using idIndexMap
		idx, exists := m.idIndexMap[id]
		if !exists {
			continue
		}

		if m.history[idx].Pinned {
			m.history[idx].Pinned = false
			m.pinnedCount--
			unpinned++
		}
	}

	if unpinned > 0 {
		m.markDirtyLocked()
	}
	m.mu.Unlock()

	if unpinned > 0 {
		m.updateFiltered()
		m.triggerUpdate()
	}

	return unpinned
}

// BulkTogglePin toggles pin status for multiple items
// Returns the count of items that were toggled
func (m *Manager) BulkTogglePin(ids []string) int {
	m.mu.Lock()
	m.ensureIndicesUpToDate()
	toggled := 0

	for _, id := range ids {
		// O(1) lookup using idIndexMap
		idx, exists := m.idIndexMap[id]
		if !exists {
			continue
		}

		m.history[idx].Pinned = !m.history[idx].Pinned
		if m.history[idx].Pinned {
			m.pinnedCount++
		} else {
			m.pinnedCount--
		}
		toggled++
	}

	if toggled > 0 {
		m.markDirtyLocked()
	}
	m.mu.Unlock()

	if toggled > 0 {
		m.updateFiltered()
		m.triggerUpdate()
	}

	return toggled
}

// BulkCopy copies multiple items to clipboard sequentially
// Returns the count of successfully copied items
func (m *Manager) BulkCopy(indices []int) int {
	copied := 0

	for _, index := range indices {
		if err := m.CopyToClipboard(index); err == nil {
			copied++
		}
	}

	return copied
}

// CopyToClipboard copies an item to the system clipboard
func (m *Manager) CopyToClipboard(index int) error {
	item, ok := m.GetItem(index)
	if !ok {
		return fmt.Errorf("invalid index")
	}

	return m.copyItemToClipboard(&item, false)
}

// CopyToClipboardAsHTML copies an item to clipboard as HTML (if available)
func (m *Manager) CopyToClipboardAsHTML(index int) error {
	item, ok := m.GetItem(index)
	if !ok {
		return fmt.Errorf("invalid index")
	}

	return m.copyItemToClipboard(&item, true)
}

// CopyToClipboardAsPlainText copies an item to clipboard as plain text
func (m *Manager) CopyToClipboardAsPlainText(index int) error {
	item, ok := m.GetItem(index)
	if !ok {
		return fmt.Errorf("invalid index")
	}

	return m.copyItemToClipboard(&item, false)
}

// CopyTextToClipboard writes raw text to the system clipboard with
// programmatic-copy suppression, without adding a history item.
// Used by the Snippets "Use" action, the preview fallback and
// "Copy path" (U6) — previously those wrote via the Fyne clipboard
// directly, bypassing suppression so the monitor re-captured them.
func (m *Manager) CopyTextToClipboard(text string) error {
	if len(text) > MaxClipboardTextSize {
		return fmt.Errorf("content exceeds maximum size limit (%d bytes)", MaxClipboardTextSize)
	}
	if m.monitor != nil {
		sum := sha256.Sum256([]byte(text))
		m.monitor.SetProgrammaticHash(hex.EncodeToString(sum[:]))
	}
	return m.native.WriteText([]byte(text))
}

// validateClipboardContent validates content size limits for security
func (m *Manager) validateClipboardContent(item *Item) error {
	switch item.Type {
	case TypeText:
		if len(item.Content) > MaxClipboardTextSize {
			return fmt.Errorf("clipboard content exceeds maximum size limit (%d bytes)", MaxClipboardTextSize)
		}
	case TypeHTML:
		if len(item.Content) > MaxClipboardTextSize || len(item.HTMLContent) > MaxClipboardTextSize {
			return fmt.Errorf("clipboard content exceeds maximum size limit (%d bytes)", MaxClipboardTextSize)
		}
	case TypeImage:
		// Inline payloads are size-checked here; blob payloads are
		// capped by BlobStore.Get at resolve time.
		if len(item.ImageData) > MaxClipboardImageSize {
			return fmt.Errorf("clipboard image exceeds maximum size limit (%d bytes)", MaxClipboardImageSize)
		}
		if item.ImageData == "" && item.ImageBlobKey == "" {
			return fmt.Errorf("image item has no image data")
		}
	case TypeFile:
		if item.FileInfo != nil && len(item.FileInfo.Path) > MaxClipboardPathSize {
			return fmt.Errorf("file path exceeds maximum length limit (%d characters)", MaxClipboardPathSize)
		}
	}
	return nil
}

func (m *Manager) clipboardWriteHash(item *Item, _ bool) string {
	if item == nil {
		return ""
	}

	switch item.Type {
	case TypeText:
		// Item.Hash is already SHA-256(Content) from capture time;
		// reuse it instead of re-hashing up to 10 MB per copy (P10).
		if item.Hash != "" {
			return item.Hash
		}
		sum := sha256.Sum256([]byte(item.Content))
		return hex.EncodeToString(sum[:])
	case TypeHTML:
		if item.Hash != "" {
			return item.Hash
		}
		sum := sha256.Sum256([]byte(item.Content))
		return hex.EncodeToString(sum[:])
	case TypeImage:
		if item.Hash != "" {
			return item.Hash
		}
		if data, err := m.ImageBytes(item); err == nil {
			sum := sha256.Sum256(data)
			return hex.EncodeToString(sum[:])
		}
		return ""
	case TypeFile:
		if item.FileInfo == nil {
			return ""
		}
		sum := sha256.Sum256([]byte(item.FileInfo.Path))
		return hex.EncodeToString(sum[:])
	default:
		return ""
	}
}

// secureCopyToMonitor safely notifies the monitor about a programmatic copy
// without passing the clipboard content itself through monitor state.
func (m *Manager) secureCopyToMonitor(item *Item, asHTML bool) {
	if m.monitor == nil {
		return
	}

	if hash := m.clipboardWriteHash(item, asHTML); hash != "" {
		m.monitor.SetProgrammaticHash(hash)
	}
}

// copyItemToClipboard is the internal method for copying items
func (m *Manager) copyItemToClipboard(item *Item, asHTML bool) error {
	// Validate content size limits for security
	if err := m.validateClipboardContent(item); err != nil {
		return fmt.Errorf("clipboard content validation failed: %w", err)
	}

	// Securely notify monitor about programmatic copy (without exposing content)
	m.secureCopyToMonitor(item, asHTML)

	m.mu.Lock()
	m.lastCopied = time.Now()
	m.mu.Unlock()

	// Write the item's own strings directly (P10). This previously
	// copied up to 50 MB, then "securely wiped" the copy with 3x
	// crypto/rand passes + a zero pass — protecting only a transient
	// duplicate while the original stayed in history anyway, at
	// ~40 MB of memory traffic per 10 MB copy.
	switch item.Type {
	case TypeText:
		if err := m.native.WriteText([]byte(item.Content)); err != nil {
			return err
		}
	case TypeHTML:
		if asHTML && item.HasHTML() {
			if err := m.native.WriteHTML(item.HTMLContent, item.Content); err != nil {
				return err
			}
		} else if err := m.native.WriteText([]byte(item.Content)); err != nil {
			return err
		}
	case TypeImage:
		data, err := m.ImageBytes(item)
		if err != nil {
			return fmt.Errorf("failed to load image data: %w", err)
		}
		if err := m.native.WriteImageBytes(data); err != nil {
			return err
		}
	case TypeFile:
		if item.FileInfo != nil {
			if err := validateFilePath(item.FileInfo.Path); err != nil {
				return fmt.Errorf("file path validation failed: %w", err)
			}
			if err := m.native.WriteFilePaths([]string{item.FileInfo.Path}); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unsupported item type")
	}

	m.incrementCopyCount(item.ID)
	m.saveHistory()
	m.triggerUpdate()
	return nil
}

// validateFilePath validates a file path for security
func validateFilePath(path string) error {
	// Check for directory traversal attempts
	if strings.Contains(path, "..") {
		return fmt.Errorf("directory traversal detected in path: %s", path)
	}

	// Check for absolute paths only (relative paths are safer)
	if !filepath.IsAbs(path) {
		return fmt.Errorf("relative paths not allowed: %s", path)
	}

	// Check for suspicious characters
	if strings.ContainsAny(path, "<>|;&$`") {
		return fmt.Errorf("suspicious characters in path: %s", path)
	}

	// Verify the path exists and is accessible
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return fmt.Errorf("path does not exist: %s", path)
	}

	return nil
}

// OpenFileLocation opens the file location in the system file manager
func (m *Manager) OpenFileLocation(index int) error {
	item, ok := m.GetItem(index)
	if !ok {
		return fmt.Errorf("invalid index")
	}

	if !item.IsFile() || item.FileInfo == nil {
		return fmt.Errorf("item is not a file")
	}

	path := item.FileInfo.Path
	// Get directory path
	dirPath := path
	if !item.FileInfo.IsDirectory {
		// Get the directory containing the file
		dirPath = filepath.Dir(path)
	}

	// Resolve and validate the final directory path
	absDirPath, err := filepath.Abs(dirPath)
	if err != nil {
		return fmt.Errorf("invalid file path: %w", err)
	}

	// Validate the directory path before executing command
	if err := validateFilePath(absDirPath); err != nil {
		return fmt.Errorf("invalid file path: %w", err)
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "linux":
		cmd = exec.Command("xdg-open", absDirPath)
	case "darwin":
		cmd = exec.Command("open", absDirPath)
	case "windows":
		cmd = exec.Command("explorer", absDirPath)
	default:
		return fmt.Errorf("unsupported platform")
	}

	return cmd.Start()
}

// GetStats returns statistics about the clipboard
func (m *Manager) GetStats() (total, pinned, filtered int, lastCopied time.Time) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	total = len(m.history)
	pinned = m.pinnedCount
	filtered = len(m.filtered)
	lastCopied = m.lastCopied

	return
}

// triggerUpdate signals that the UI should be updated
func (m *Manager) triggerUpdate() {
	if !m.running {
		return
	}

	select {
	case m.updateChan <- struct{}{}:
	default:
		// Channel full, update already queued
	}
}

// updateDispatcher handles debounced UI updates
func (m *Manager) updateDispatcher() {
	var timer *time.Timer

	for {
		select {
		case <-m.updateChan:
			// Drain channel
			for len(m.updateChan) > 0 {
				<-m.updateChan
			}

			// Reset debounce timer
			if timer != nil {
				timer.Stop()
			}
			timer = time.AfterFunc(UpdateDebounce, func() {
				if m.running && m.onUpdate != nil {
					m.onUpdate()
				}
			})

		case <-m.shutdownChan:
			if timer != nil {
				timer.Stop()
			}
			return
		}
	}
}

// saveDispatcher coalesces frequent save requests into fewer disk writes.
func (m *Manager) saveDispatcher() {
	var (
		timer  *time.Timer
		timerC <-chan time.Time
	)

	resetTimer := func() {
		if timer == nil {
			timer = time.NewTimer(m.saveDebounce())
			timerC = timer.C
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(m.saveDebounce())
		timerC = timer.C
	}

	for {
		select {
		case <-m.saveChan:
			for len(m.saveChan) > 0 {
				<-m.saveChan
			}
			resetTimer()

		case <-timerC:
			m.saveHistoryNow()
			timerC = nil

		case <-m.shutdownChan:
			if timer != nil {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			}
			flush := false
			select {
			case <-m.saveChan:
				flush = true
			default:
			}
			for len(m.saveChan) > 0 {
				<-m.saveChan
				flush = true
			}
			if flush {
				m.saveHistoryNow()
			}
			return
		}
	}
}

// saveDebounce returns the current debounced-save delay.
func (m *Manager) saveDebounce() time.Duration {
	if ns := m.saveDebounceNs.Load(); ns > 0 {
		return time.Duration(ns)
	}
	return SaveDebounce
}

// SetAutoSaveInterval sets the debounced-save delay from the
// auto_save_interval config (Phase 3; previously defined-but-unwired).
// Values are clamped to a sane range; a clean Shutdown always
// flushes pending saves regardless of the interval.
func (m *Manager) SetAutoSaveInterval(d time.Duration) {
	if d < 100*time.Millisecond {
		d = 100 * time.Millisecond
	}
	if d > 10*time.Minute {
		d = 10 * time.Minute
	}
	m.saveDebounceNs.Store(d.Nanoseconds())
}

// Shutdown stops the manager gracefully with timeout. Safe to call
// more than once (tray Quit + app Run defer): only the first call
// runs; later calls are no-ops.
func (m *Manager) Shutdown() {
	m.shutdownOnce.Do(m.shutdown)
}

func (m *Manager) shutdown() {
	m.mu.Lock()
	m.running = false
	m.mu.Unlock()

	// Cancel context to stop all goroutines
	if m.cancel != nil {
		m.cancel()
	}
	m.thumbWG.Wait()

	// Stop the monitor
	if m.monitor != nil {
		m.monitor.Stop()
	}

	// Run shutdown hooks with timeout
	ctx, cancel := context.WithTimeout(context.Background(), ShutdownTimeout)
	defer cancel()

	m.runShutdownHooks(ctx)

	// Close channels
	close(m.shutdownChan)

	// Final save
	m.saveHistoryNow()
}

// runShutdownHooks executes all registered shutdown hooks
func (m *Manager) runShutdownHooks(ctx context.Context) {
	m.mu.RLock()
	hooks := make([]ShutdownHook, len(m.shutdownHooks))
	copy(hooks, m.shutdownHooks)
	m.mu.RUnlock()

	for _, hook := range hooks {
		if hook == nil {
			continue
		}
		if err := hook(ctx); err != nil {
			// Log error but continue with other hooks
			if m.onError != nil {
				m.onError(fmt.Errorf("shutdown hook error: %w", err))
			}
		}
	}
}

// AddShutdownHook adds a function to be called during shutdown
func (m *Manager) AddShutdownHook(hook ShutdownHook) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shutdownHooks = append(m.shutdownHooks, hook)
}

// RemoveShutdownHook removes a shutdown hook by index
func (m *Manager) RemoveShutdownHook(index int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if index >= 0 && index < len(m.shutdownHooks) {
		m.shutdownHooks = append(m.shutdownHooks[:index], m.shutdownHooks[index+1:]...)
	}
}

// ClearShutdownHooks removes all shutdown hooks
func (m *Manager) ClearShutdownHooks() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shutdownHooks = nil
}

// GetContext returns the manager's context
func (m *Manager) GetContext() context.Context {
	return m.ctx
}

func (m *Manager) incrementCopyCount(itemID string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Ensure indices are up to date before lookups
	m.ensureIndicesUpToDate()

	// O(1) lookup using idIndexMap
	if idx, exists := m.idIndexMap[itemID]; exists {
		m.history[idx].CopyCount++
		m.history[idx].UpdateLastAccessed() // Update LRU timestamp
		m.markDirtyLocked()
	}
}

func (m *Manager) notifyInfo(message string) {
	if m.onInfo != nil {
		m.onInfo(message)
	}
}

// GetSnippets returns all snippets
func (m *Manager) GetSnippets() []Snippet {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.snippets.GetSnippets()
}

// GetSnippetByAbbreviation returns a snippet by its abbreviation
func (m *Manager) GetSnippetByAbbreviation(abbr string) (Snippet, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.snippets.GetSnippetByAbbreviation(abbr)
}

// AddSnippet adds a new snippet
func (m *Manager) AddSnippet(snippet Snippet) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snippets.AddSnippet(snippet)
}

// UpdateSnippet updates an existing snippet
func (m *Manager) UpdateSnippet(snippet Snippet) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snippets.UpdateSnippet(snippet)
}

// DeleteSnippet deletes a snippet
func (m *Manager) DeleteSnippet(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snippets.DeleteSnippet(id)
}

// ExpandSnippet expands template variables in content
func (m *Manager) ExpandSnippet(content string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	// Get current clipboard content if available
	clipContent := ""
	if len(m.history) > 0 {
		clipContent = m.history[0].Content
	}
	return m.snippets.ExpandSnippet(content, clipContent)
}

// ExpandSnippetWithClipboard expands template variables with provided clipboard content
func (m *Manager) ExpandSnippetWithClipboard(content string, clipboardContent string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.snippets.ExpandSnippet(content, clipboardContent)
}

// GetExclusionRules returns all exclusion rules
func (m *Manager) GetExclusionRules() []ExclusionRule {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.exclusions.GetRules()
}

// AddExclusionRule adds a new exclusion rule
func (m *Manager) AddExclusionRule(rule ExclusionRule) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.exclusions.AddRule(rule)
}

// RemoveExclusionRule removes an exclusion rule
func (m *Manager) RemoveExclusionRule(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.exclusions.RemoveRule(id)
}

// UpdateExclusionRule updates an exclusion rule
func (m *Manager) UpdateExclusionRule(rule ExclusionRule) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.exclusions.UpdateRule(rule)
}

// ShouldExcludeContent checks if content should be excluded
func (m *Manager) ShouldExcludeContent(content string, contentSize int, appName string) (bool, string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.exclusions.ShouldExclude(content, contentSize, appName)
}

// DeleteMultiple deletes multiple items by their indices in the filtered list
// Returns the number of items successfully deleted
func (m *Manager) DeleteMultiple(indices []int) int {
	if len(indices) == 0 {
		return 0
	}

	m.mu.Lock()
	// Resolve filtered indices to item IDs first, then delete by ID in
	// one pass. The previous implementation bubble-sorted the indices
	// (O(n²)) and deleted one-by-one through a stale idIndexMap, which
	// both wasted time and could delete the wrong items (B4).
	removeSet := make(map[string]bool, len(indices))
	seen := make(map[int]bool, len(indices))
	for _, idx := range indices {
		if seen[idx] {
			continue
		}
		seen[idx] = true

		if idx < 0 || idx >= len(m.filtered) {
			continue
		}

		targetItem := m.filtered[idx]
		if targetItem.Pinned {
			continue
		}
		removeSet[targetItem.ID] = true
	}

	deleted := m.deleteByIDsLocked(removeSet)
	if deleted > 0 {
		m.updateFilteredLocked()
	}
	m.mu.Unlock()

	if deleted > 0 {
		m.queueSaveHistory()
		m.triggerUpdate()
	}

	return deleted
}

// TogglePinMultiple toggles the pin status of multiple items
// Returns the number of items successfully toggled
func (m *Manager) TogglePinMultiple(indices []int) int {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(indices) == 0 {
		return 0
	}

	m.ensureIndicesUpToDate()
	toggled := 0
	seen := make(map[int]bool)
	for _, idx := range indices {
		// Skip duplicates
		if seen[idx] {
			continue
		}
		seen[idx] = true

		if idx < 0 || idx >= len(m.filtered) {
			continue
		}

		histIdx, exists := m.idIndexMap[m.filtered[idx].ID]
		if !exists {
			continue
		}

		m.history[histIdx].Pinned = !m.history[histIdx].Pinned
		if m.history[histIdx].Pinned {
			m.pinnedCount++
		} else {
			m.pinnedCount--
		}
		toggled++
	}

	if toggled > 0 {
		m.markDirtyLocked()
		m.queueSaveHistory()
	}

	return toggled
}

// ValidateItem validates an item before adding
func (m *Manager) ValidateItem(item *Item) error {
	return ValidateItem(item)
}
