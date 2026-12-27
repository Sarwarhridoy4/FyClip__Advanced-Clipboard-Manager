package clipboard

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func makeBenchmarkItems(n int) []Item {
	items := make([]Item, 0, n)
	now := time.Now()
	for i := 0; i < n; i++ {
		items = append(items, Item{
			ID:        fmt.Sprintf("%d", i),
			Type:      TypeText,
			Content:   fmt.Sprintf("Clip %d %s", i, strings.Repeat("text ", 8)),
			Timestamp: now.Add(-time.Duration(i) * time.Second),
			Pinned:    i%10 == 0,
			Hash:      fmt.Sprintf("hash-%d", i),
		})
	}
	return items
}

func BenchmarkUpdateFilteredSearch1000(b *testing.B) {
	m := &Manager{
		history:      makeBenchmarkItems(1000),
		hashIndexMap: make(map[string]int, 1000),
		idIndexMap:   make(map[string]int, 1000),
		searchOptions: DefaultSearchOptions(),
	}
	// Build index maps
	for i, item := range m.history {
		m.hashIndexMap[item.Hash+":"+strconv.Itoa(int(item.Type))] = i
		m.idIndexMap[item.ID] = i
	}
	m.searchQuery = "clip 99"
	
	for b.Loop() {
		m.updateFiltered()
	}
}

func BenchmarkAddItemWithDuplicateScan1000(b *testing.B) {
	m := &Manager{
		history:        makeBenchmarkItems(1000),
		hashIndexMap:   make(map[string]int, 1000),
		idIndexMap:     make(map[string]int, 1000),
		modifiedIndices: make(map[int]bool),
		maxHistoryItems: 1000,
	}
	// Build index maps
	for i, item := range m.history {
		m.hashIndexMap[item.Hash+":"+strconv.Itoa(int(item.Type))] = i
		m.idIndexMap[item.ID] = i
	}

	
	for i := 0; b.Loop(); i++ {
		item := Item{
			Type:    TypeText,
			Content: fmt.Sprintf("new clip %d", i),
			Hash:    fmt.Sprintf("new-hash-%d", i),
		}
		m.AddItem(item)
		if len(m.history) > 1000 {
			m.history = m.history[len(m.history)-1000:]
			// Rebuild index maps after truncation
			m.hashIndexMap = make(map[string]int, 1000)
			m.idIndexMap = make(map[string]int, 1000)
			for j, it := range m.history {
				m.hashIndexMap[it.Hash+":"+strconv.Itoa(int(it.Type))] = j
				m.idIndexMap[it.ID] = j
			}
		}
	}
}

func BenchmarkStorageSave1000(b *testing.B) {
	dir := b.TempDir()
	s, err := NewStorage(dir)
	if err != nil {
		b.Fatalf("new storage: %v", err)
	}
	items := makeBenchmarkItems(1000)
	_ = filepath.Join(dir, "noop")

	
	for b.Loop() {
		if _, err := s.Save(items); err != nil {
			b.Fatalf("save: %v", err)
		}
	}
}

func makeBenchmarkManager(items []Item) *Manager {
	m := &Manager{
		history:         items,
		hashIndexMap:    make(map[string]int, len(items)),
		idIndexMap:      make(map[string]int, len(items)),
		modifiedIndices: make(map[int]bool),
		searchOptions:   DefaultSearchOptions(),
		maxHistoryItems: 1000,
	}
	m.buildIndexMaps()
	return m
}

func BenchmarkSearchCaseInsensitive1000(b *testing.B) {
	m := makeBenchmarkManager(makeBenchmarkItems(1000))
	for i := range m.history {
		m.history[i].PrepareForSearch()
	}
	m.searchQuery = "CLIP 99"
	b.ReportAllocs()
	for b.Loop() {
		m.updateFiltered()
	}
}

func BenchmarkSearchFuzzy1000(b *testing.B) {
	m := makeBenchmarkManager(makeBenchmarkItems(1000))
	for i := range m.history {
		m.history[i].PrepareForSearch()
	}
	m.searchOptions = &SearchOptions{FuzzyEnabled: true}
	m.searchQuery = "clp9"
	b.ReportAllocs()
	for b.Loop() {
		m.updateFiltered()
	}
}

func BenchmarkDisplayText80_10MB(b *testing.B) {
	item := Item{Type: TypeText, Content: strings.Repeat("hello world ", 900000)}
	b.ReportAllocs()
	for b.Loop() {
		_ = item.DisplayText(80)
	}
}

func BenchmarkBulkDelete1000(b *testing.B) {
	base := makeBenchmarkItems(1000)
	m := makeBenchmarkManager(base)
	var ids []string
	for i := 0; i < 1000; i += 2 {
		ids = append(ids, fmt.Sprintf("%d", i))
	}
	b.ReportAllocs()
	for b.Loop() {
		m.history = append([]Item(nil), base...)
		m.buildIndexMaps()
		m.BulkDelete(ids)
	}
}

func BenchmarkDeleteMultiple1000(b *testing.B) {
	base := makeBenchmarkItems(1000)
	m := makeBenchmarkManager(base)
	var indices []int
	for i := 0; i < 500; i++ {
		indices = append(indices, i)
	}
	b.ReportAllocs()
	for b.Loop() {
		m.history = append([]Item(nil), base...)
		m.buildIndexMaps()
		m.updateFiltered()
		m.DeleteMultiple(indices)
	}
}

func BenchmarkAddItemAutoDetect(b *testing.B) {
	email := Item{Type: TypeText, Content: "someone@example.com"}
	longText := Item{Type: TypeText, Content: strings.Repeat("plain prose without markers ", 300000)}
	b.Run("email", func(b *testing.B) {
		for b.Loop() {
			it := email
			it.Category = ""
			it.AutoDetectCategory()
		}
	})
	b.Run("10MB-text", func(b *testing.B) {
		for b.Loop() {
			it := longText
			it.Category = ""
			it.AutoDetectCategory()
		}
	})
}

func BenchmarkStorageLoad100(b *testing.B) {
	dir := b.TempDir()
	s, err := NewStorage(dir)
	if err != nil {
		b.Fatalf("new storage: %v", err)
	}
	if _, err := s.Save(makeBenchmarkItems(100)); err != nil {
		b.Fatalf("seed save: %v", err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.Load(); err != nil {
			b.Fatalf("load: %v", err)
		}
	}
}
