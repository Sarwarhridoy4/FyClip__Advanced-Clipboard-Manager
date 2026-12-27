// File: internal/clipboard/search_test.go
package clipboard

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClearRegexCache(t *testing.T) {
	// First, populate the cache by doing a regex search
	item := &Item{
		Content: "test content",
	}
	opts := &SearchOptions{
		RegexEnabled: true,
	}

	// This should add a regex to the cache
	SearchItem(item, "test", opts)

	// Verify cache is not empty by checking if regex was compiled
	// (we can't directly check cache contents, but we can verify the function runs)

	// Clear the cache
	ClearRegexCache()

	// If we reach here without panic, the function works
	// The function is also tested indirectly by other search tests
}

func TestSearchItem(t *testing.T) {
	tests := []struct {
		name    string
		item    *Item
		query   string
		opts    *SearchOptions
		want    bool
	}{
		{
			name: "empty query returns true",
			item: &Item{Content: "test"},
			query: "",
			opts:  DefaultSearchOptions(),
			want:  true,
		},
		{
			name: "substring match",
			item: &Item{Content: "hello world"},
			query: "world",
			opts:  DefaultSearchOptions(),
			want:  true,
		},
		{
			name: "substring no match",
			item: &Item{Content: "hello world"},
			query: "foo",
			opts:  DefaultSearchOptions(),
			want:  false,
		},
		{
			name: "case insensitive",
			item: &Item{Content: "Hello World"},
			query: "hello",
			opts:  &SearchOptions{CaseSensitive: false},
			want:  true,
		},
		{
			// B6: case-sensitive search runs against the original
			// content, so "hello" must NOT match "Hello World".
			name:  "case sensitive - different case does not match",
			item:  &Item{Content: "Hello World"},
			query: "hello",
			opts:  &SearchOptions{CaseSensitive: true},
			want:  false,
		},
		{
			name:  "case sensitive - exact case matches",
			item:  &Item{Content: "Hello World"},
			query: "Hello",
			opts:  &SearchOptions{CaseSensitive: true},
			want:  true,
		},
		{
			name:  "regex matches original case",
			item:  &Item{Content: "Hello World"},
			query: "[A-Z][a-z]+",
			opts:  &SearchOptions{RegexEnabled: true},
			want:  true,
		},
		{
			name: "regex match",
			item: &Item{Content: "test123abc"},
			query: "\\d+",
			opts:  &SearchOptions{RegexEnabled: true},
			want:  true,
		},
		{
			name: "fuzzy match",
			item: &Item{Content: "hello world"},
			query: "hlo",
			opts:  &SearchOptions{FuzzyEnabled: true},
			want:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SearchItem(tt.item, tt.query, tt.opts)
			if got != tt.want {
				t.Errorf("SearchItem() = %v, want %v", got, tt.want)
			}
		})
	}

	// Clear cache after tests
	ClearRegexCache()
}

func TestSearchWithRegexInvalidPattern(t *testing.T) {
	item := &Item{Content: "test content"}
	opts := &SearchOptions{RegexEnabled: true}

	// Invalid regex should fall back to substring search
	result := SearchItem(item, "[invalid", opts)
	// The pattern "[invalid" is invalid, so it should fall back to substring search
	// Since "content" doesn't contain "[invalid", this should be false
	if result != false {
		t.Errorf("SearchItem() with invalid regex = %v, want false", result)
	}

	ClearRegexCache()
}

// TestSearchUnicodeSafety covers B9: multi-byte content must survive
// case-insensitive search and regex-input truncation without producing
// invalid UTF-8.
func TestSearchUnicodeSafety(t *testing.T) {
	item := &Item{Content: "Café — naïve résumé 日本語テスト"}
	if !SearchItem(item, "CAFÉ", DefaultSearchOptions()) {
		t.Errorf("case-insensitive unicode substring search should match")
	}
	if !SearchItem(item, "日本語", DefaultSearchOptions()) {
		t.Errorf("unicode substring search should match")
	}

	long := &Item{Content: strings.Repeat("é", 6000)} // 12000 bytes, 6000 runes
	if !SearchItem(long, "é+", &SearchOptions{RegexEnabled: true}) {
		t.Errorf("regex search over truncated unicode content should match")
	}
	if got := truncateRunesSafeBytes(strings.Repeat("é", 100), 101); len(got) > 101 {
		t.Errorf("truncateRunesSafeBytes exceeded limit: %d bytes", len(got))
	} else if !utf8.ValidString(got) {
		t.Errorf("truncateRunesSafeBytes produced invalid UTF-8: %q", got)
	}
	ClearRegexCache()
}

func TestSearchHistoryItem(t *testing.T) {
	item := &Item{Content: "test content"}
	query := "test"

	result := SearchHistoryItem(item, query)
	if !result {
		t.Errorf("SearchHistoryItem() = %v, want true", result)
	}

	// Test with non-matching query
	result = SearchHistoryItem(item, "nonexistent")
	if result {
		t.Errorf("SearchHistoryItem() = %v, want false", result)
	}

	ClearRegexCache()
}
