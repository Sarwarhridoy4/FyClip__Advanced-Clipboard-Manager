// File: internal/clipboard/monitor.go
package clipboard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const defaultMonitorInterval = 300 * time.Millisecond
const waylandHelperInterval = 750 * time.Millisecond

// watchSafetyInterval is the backstop wakeup period while an
// event-driven watcher is active (Phase 3): events drive captures,
// this only guards against a missed event.
const watchSafetyInterval = 30 * time.Second

// maxIdleInterval caps the adaptive backoff while the clipboard is
// unchanged (P1): idle polling drops from 3.3 Hz to 0.5 Hz, and any
// change resets to the base interval immediately.
const maxIdleInterval = 2 * time.Second

// Monitor watches the clipboard for changes
type Monitor struct {
	manager  *Manager
	native   *NativeClipboard
	interval time.Duration

	mu            sync.RWMutex
	lastTextHash  string
	lastImageHash string
	lastHTMLHash  string
	lastFileHash  string

	// Last payload bytes per kind. checkClipboard compares with
	// bytes.Equal (memcmp) before paying for a SHA-256 over up to
	// 50 MB of unchanged content every tick (P1).
	lastTextBytes  []byte
	lastImageBytes []byte
	lastHTMLBytes  []byte
	lastFilesKey   string
	baseInterval   time.Duration

	programmaticCopy bool
	programmaticHash string
	pausedUntil      time.Time

	stopChan     chan struct{}
	running      bool
	restartCount int
}

// NewMonitor creates a new clipboard monitor
func NewMonitor(manager *Manager, native *NativeClipboard) *Monitor {
	interval := defaultMonitorInterval

	// When running on GNOME Wayland without native clipboard integration (fallback to `wl-paste`),
	// aggressive polling can cause visible stutter/flicker. Throttle slightly in that case.
	if os.Getenv("XDG_SESSION_TYPE") == "wayland" && native != nil && native.Backend() == "wl-clipboard" {
		interval = waylandHelperInterval
	}

	return &Monitor{
		manager:      manager,
		native:       native,
		interval:     interval,
		baseInterval: interval,
		stopChan:     make(chan struct{}),
	}
}

// Start begins monitoring the clipboard
func (m *Monitor) Start() {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return
	}
	m.running = true
	m.mu.Unlock()

	go m.monitorLoop()
}

// Stop stops monitoring the clipboard
func (m *Monitor) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.running {
		return
	}

	m.running = false
	select {
	case <-m.stopChan:
	default:
		close(m.stopChan)
	}
}

// IsRunning returns whether the monitor is running
func (m *Monitor) IsRunning() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.running
}

// PauseFor pauses clipboard capture for the provided duration.
func (m *Monitor) PauseFor(d time.Duration) {
	if d <= 0 {
		return
	}
	m.mu.Lock()
	m.pausedUntil = time.Now().Add(d)
	m.mu.Unlock()
}

// Resume clears any active monitor pause.
func (m *Monitor) Resume() {
	m.mu.Lock()
	m.pausedUntil = time.Time{}
	m.mu.Unlock()
}

// IsPaused reports whether monitoring is currently paused.
func (m *Monitor) IsPaused() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return !m.pausedUntil.IsZero() && time.Now().Before(m.pausedUntil)
}

// SetInterval updates the base polling interval (U8 settings). The
// adaptive backoff still applies on top while idle.
func (m *Monitor) SetInterval(d time.Duration) {
	if d <= 0 {
		return
	}
	m.mu.Lock()
	m.baseInterval = d
	m.interval = d
	m.mu.Unlock()
}

// PausedRemaining returns the remaining pause duration, or 0.
func (m *Monitor) PausedRemaining() time.Duration {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.pausedUntil.IsZero() {
		return 0
	}
	if rem := time.Until(m.pausedUntil); rem > 0 {
		return rem
	}
	return 0
}

// SetProgrammaticHash marks the next clipboard change using its content hash.
func (m *Monitor) SetProgrammaticHash(hash string) {
	if hash == "" {
		return
	}

	m.mu.Lock()
	m.programmaticCopy = true
	m.programmaticHash = hash
	m.mu.Unlock()

	time.AfterFunc(200*time.Millisecond, func() {
		m.mu.Lock()
		m.programmaticCopy = false
		m.programmaticHash = ""
		m.mu.Unlock()
	})
}

// SetProgrammaticCopy marks the next clipboard change as programmatic.
// It hashes without mutating the caller's slice (P10: the previous
// wipe wrote crypto-random over the caller's buffer as a side effect).
func (m *Monitor) SetProgrammaticCopy(data []byte) {
	hash := sha256.Sum256(data)
	m.SetProgrammaticHash(hex.EncodeToString(hash[:]))
}

// monitorLoop drives clipboard capture. Phase 3: when the platform
// offers an event-driven watcher (wl-paste --watch, XFixes
// selection-owner events, WM_CLIPBOARDUPDATE, NSPasteboard
// changeCount), captures happen on events plus a 30s safety tick.
// Otherwise it falls back to adaptive polling: 300ms base backing
// off to 2s while idle, resetting on any change (P1). While paused
// no native reads happen at all; wakeups are aligned to the pause
// expiry so capture resumes promptly.
func (m *Monitor) monitorLoop() {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("Panic in monitor loop: %v", r)
			m.mu.Lock()
			restartCount := m.restartCount
			m.restartCount++
			running := m.running
			m.mu.Unlock()

			// Limit restart attempts to prevent infinite loop
			if running && restartCount < 3 {
				time.Sleep(1 * time.Second)
				go m.monitorLoop()
			} else {
				log.Printf("Monitor loop stopped after %d panic restarts", restartCount)
			}
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	events := make(chan struct{}, 1)
	poke := func() {
		select {
		case events <- struct{}{}:
		default:
		}
	}
	var watching atomic.Bool
	stopWatch, ok := m.native.WatchChanges(ctx, poke, func() {
		if watching.Swap(false) {
			log.Printf("clipboard monitor: event watcher exited, falling back to polling")
		}
		poke()
	})
	if ok {
		watching.Store(true)
		log.Printf("clipboard monitor: event-driven mode")
	} else {
		log.Printf("clipboard monitor: polling mode (no event watcher available)")
	}
	if stopWatch != nil {
		defer stopWatch()
	}

	baseInterval := func() time.Duration {
		m.mu.RLock()
		defer m.mu.RUnlock()
		return m.baseInterval
	}

	// Seed last-seen state from the current clipboard immediately
	// (the pre-Phase-3 loop did this on its first tick).
	if !m.IsPaused() {
		m.checkClipboard()
	}

	current := baseInterval()
	timer := time.NewTimer(current)
	defer timer.Stop()
	resetTimer := func(d time.Duration) {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(d)
	}
	delay := func(changed bool) time.Duration {
		base := baseInterval()
		if m.IsPaused() {
			if rem := m.PausedRemaining(); rem > 0 && rem < base {
				return rem
			}
			return base
		}
		if watching.Load() {
			return watchSafetyInterval
		}
		if changed {
			current = base
		} else if current < base {
			current = base
		} else {
			// Adaptive backoff while idle (P1): 300ms -> ... -> 2s.
			current = current * 3 / 2
			if current > maxIdleInterval {
				current = maxIdleInterval
			}
			if base > current {
				current = base
			}
		}
		return current
	}

	for {
		select {
		case <-events:
			if m.IsPaused() {
				resetTimer(delay(false))
				continue
			}
			changed := m.checkClipboard()
			resetTimer(delay(changed))

		case <-timer.C:
			if m.IsPaused() {
				resetTimer(delay(false))
				continue
			}
			changed := m.checkClipboard()
			resetTimer(delay(changed))

		case <-m.stopChan:
			return
		}
	}
}

// checkClipboard checks for clipboard changes and reports whether
// the clipboard payload changed (drives adaptive backoff, P1).
// Unchanged payloads are detected with bytes.Equal against the last
// seen bytes before any hashing; an unchanged text clipboard also
// skips the image/HTML/file probes entirely.
func (m *Monitor) checkClipboard() bool {
	m.mu.RLock()
	isProgrammatic := m.programmaticCopy
	programmaticHash := m.programmaticHash
	pausedUntil := m.pausedUntil
	m.mu.RUnlock()

	if isProgrammatic {
		return false
	}

	if !pausedUntil.IsZero() {
		if time.Now().Before(pausedUntil) {
			return false
		}
		m.mu.Lock()
		m.pausedUntil = time.Time{}
		m.mu.Unlock()
	}

	// Try reading text first
	if textData := m.native.ReadText(); len(textData) > 0 {
		if len(textData) > MaxContentSize {
			return false
		}
		m.mu.RLock()
		unchanged := m.lastTextBytes != nil && bytes.Equal(m.lastTextBytes, textData)
		m.mu.RUnlock()
		if unchanged {
			return false
		}
		m.handleText(textData, programmaticHash)
		return true
	}

	// Try reading image
	if imageData, imageType := m.native.ReadImage(); len(imageData) > 0 {
		if len(imageData) > MaxImageSize {
			return false
		}
		m.mu.RLock()
		unchanged := m.lastImageBytes != nil && bytes.Equal(m.lastImageBytes, imageData)
		m.mu.RUnlock()
		if unchanged {
			return false
		}
		m.handleImage(imageData, imageType, programmaticHash)
		return true
	}

	// Try reading HTML
	if htmlData := m.native.ReadHTML(); len(htmlData) > 0 {
		if len(htmlData) > MaxContentSize {
			return false
		}
		m.mu.RLock()
		unchanged := m.lastHTMLBytes != nil && bytes.Equal(m.lastHTMLBytes, htmlData)
		m.mu.RUnlock()
		if unchanged {
			return false
		}
		m.handleHTML(htmlData, programmaticHash)
		return true
	}

	// Try reading file paths
	if filePaths := m.native.ReadFilePaths(); len(filePaths) > 0 {
		key := strings.Join(filePaths, "|")
		m.mu.RLock()
		unchanged := m.lastFilesKey != "" && m.lastFilesKey == key
		m.mu.RUnlock()
		if unchanged {
			return false
		}
		m.handleFiles(filePaths, programmaticHash)
		return true
	}

	return false
}

// handleText processes text clipboard content
func (m *Monitor) handleText(data []byte, programmaticHash string) {
	content := SafeString(data)
	if len(content) == 0 {
		return
	}

	// Check if content looks like HTML - auto-detect HTML
	if looksLikeHTML(content) {
		m.handleHTML(data, programmaticHash)
		return
	}

	hash := sha256.Sum256(data)
	hashStr := hex.EncodeToString(hash[:])

	m.mu.Lock()
	lastHash := m.lastTextHash
	m.mu.Unlock()

	if hashStr == programmaticHash {
		// We wrote this ourselves: remember the bytes so later ticks
		// take the cheap bytes.Equal path instead of re-hashing.
		m.mu.Lock()
		m.lastTextBytes = append(m.lastTextBytes[:0], data...)
		m.mu.Unlock()
		return
	}
	if hashStr == lastHash {
		return
	}

	m.mu.Lock()
	m.lastTextHash = hashStr
	m.lastTextBytes = append(m.lastTextBytes[:0], data...)
	m.lastImageHash = "" // Clear image hash when text is copied
	m.lastImageBytes = nil
	m.lastHTMLBytes = nil
	m.lastFilesKey = ""
	m.mu.Unlock()

	item := Item{
		Type:    TypeText,
		Content: content,
		Hash:    hashStr,
	}

	result := m.manager.AddItem(item)
	if result.Added {
		if result.MovedDuplicate {
			m.manager.notifyInfo("Duplicate item moved to latest")
		}
		m.manager.saveHistory()
		m.manager.updateFiltered()
		m.manager.triggerUpdate()
	}
}

// looksLikeHTML checks if the content appears to be HTML
// Uses a fast, lightweight check for common HTML tag patterns
func looksLikeHTML(content string) bool {
	content = strings.TrimSpace(content)
	if len(content) < 3 {
		return false
	}
	// Must start with <
	if content[0] != '<' {
		return false
	}
	// Check if it starts with common HTML patterns
	if strings.HasPrefix(content, "<html") ||
		strings.HasPrefix(content, "<!DOCTYPE") ||
		strings.HasPrefix(content, "<!--") {
		return true
	}
	// Check for single tags like <div>, <span>, <p>, <a>, <img>, etc.
	// Just check if first char is < and second is a letter
	if content[1] >= 'a' && content[1] <= 'z' {
		return true
	}
	return false
}

// handleImage processes image clipboard content
func (m *Monitor) handleImage(data []byte, imageType, programmaticHash string) {
	if len(data) == 0 {
		return
	}

	hash := sha256.Sum256(data)
	hashStr := hex.EncodeToString(hash[:])

	m.mu.Lock()
	lastHash := m.lastImageHash
	m.mu.Unlock()

	if hashStr == programmaticHash {
		m.mu.Lock()
		m.lastImageBytes = append(m.lastImageBytes[:0], data...)
		m.mu.Unlock()
		return
	}
	if hashStr == lastHash {
		return
	}

	m.mu.Lock()
	m.lastImageHash = hashStr
	m.lastImageBytes = append(m.lastImageBytes[:0], data...)
	m.lastTextHash = "" // Clear text hash when image is copied
	m.lastTextBytes = nil
	m.lastHTMLHash = "" // Clear HTML hash when image is copied
	m.lastHTMLBytes = nil
	m.lastFileHash = "" // Clear file hash when image is copied
	m.lastFilesKey = ""
	m.mu.Unlock()

	// Encode image data to base64
	base64Data := base64.StdEncoding.EncodeToString(data)

	// No synchronous thumbnail here (P6): Manager.AddItem schedules
	// background generation, so the monitor loop never blocks on
	// image decode/resize.
	item := Item{
		Type:      TypeImage,
		Content:   fmt.Sprintf("Image (%d bytes)", len(data)),
		ImageData: base64Data,
		ImageSize: int64(len(data)),
		ImageType: imageType,
		Hash:      hashStr,
	}

	result := m.manager.AddItem(item)
	if result.Added {
		if result.MovedDuplicate {
			m.manager.notifyInfo("Duplicate item moved to latest")
		}
		m.manager.saveHistory()
		m.manager.updateFiltered()
		m.manager.triggerUpdate()
	}
}

// handleHTML processes HTML clipboard content
func (m *Monitor) handleHTML(data []byte, programmaticHash string) {
	if len(data) == 0 {
		return
	}

	htmlContent := SafeString(data)
	if len(htmlContent) == 0 {
		return
	}

	hash := sha256.Sum256(data)
	hashStr := hex.EncodeToString(hash[:])

	m.mu.Lock()
	lastHash := m.lastHTMLHash
	m.mu.Unlock()

	if hashStr == programmaticHash {
		m.mu.Lock()
		m.lastHTMLBytes = append(m.lastHTMLBytes[:0], data...)
		m.mu.Unlock()
		return
	}
	if hashStr == lastHash {
		return
	}

	m.mu.Lock()
	m.lastHTMLHash = hashStr
	m.lastHTMLBytes = append(m.lastHTMLBytes[:0], data...)
	m.lastTextHash = ""  // Clear text hash when HTML is copied
	m.lastTextBytes = nil
	m.lastImageHash = "" // Clear image hash when HTML is copied
	m.lastImageBytes = nil
	m.lastFileHash = ""  // Clear file hash when HTML is copied
	m.lastFilesKey = ""
	m.mu.Unlock()

	// Extract plain text from HTML for searchability
	plainText := stripHTMLForSearch(htmlContent)

	item := Item{
		Type:        TypeHTML,
		Content:     plainText,
		HTMLContent: htmlContent,
		Hash:        hashStr,
	}

	result := m.manager.AddItem(item)
	if result.Added {
		if result.MovedDuplicate {
			m.manager.notifyInfo("Duplicate item moved to latest")
		}
		m.manager.saveHistory()
		m.manager.updateFiltered()
		m.manager.triggerUpdate()
	}
}

// handleFiles processes file path clipboard content
func (m *Monitor) handleFiles(filePaths []string, programmaticHash string) {
	if len(filePaths) == 0 {
		return
	}

	// Create a combined hash for all file paths
	combinedPaths := strings.Join(filePaths, "|")
	hash := sha256.Sum256([]byte(combinedPaths))
	hashStr := hex.EncodeToString(hash[:])

	m.mu.Lock()
	lastHash := m.lastFileHash
	m.mu.Unlock()

	if hashStr == programmaticHash {
		m.mu.Lock()
		m.lastFilesKey = combinedPaths
		m.mu.Unlock()
		return
	}
	if hashStr == lastHash {
		return
	}

	m.mu.Lock()
	m.lastFileHash = hashStr
	m.lastFilesKey = combinedPaths
	m.lastTextHash = ""  // Clear text hash when files are copied
	m.lastTextBytes = nil
	m.lastImageHash = "" // Clear image hash when files are copied
	m.lastImageBytes = nil
	m.lastHTMLHash = ""  // Clear HTML hash when files are copied
	m.lastHTMLBytes = nil
	m.mu.Unlock()

	// Get info for the first file
	fileInfo, err := getFileInfo(filePaths[0])
	if err != nil {
		log.Printf("Failed to get file info: %v", err)
		return
	}

	// Create content description from all files
	content := fmt.Sprintf("%d file(s)", len(filePaths))
	if len(filePaths) == 1 {
		content = fileInfo.Name
	}

	item := Item{
		Type:     TypeFile,
		Content:  content,
		FileInfo: fileInfo,
		Hash:     hashStr,
	}

	result := m.manager.AddItem(item)
	if result.Added {
		if result.MovedDuplicate {
			m.manager.notifyInfo("Duplicate item moved to latest")
		}
		m.manager.saveHistory()
		m.manager.updateFiltered()
		m.manager.triggerUpdate()
	}
}

// stripHTMLForSearch extracts plain text from HTML for search indexing
func stripHTMLForSearch(html string) string {
	var result strings.Builder
	inTag := false
	for _, r := range html {
		if r == '<' {
			inTag = true
		} else if r == '>' {
			inTag = false
			result.WriteRune(' ') // Replace tags with space
		} else if !inTag {
			result.WriteRune(r)
		}
	}
	return strings.TrimSpace(result.String())
}
