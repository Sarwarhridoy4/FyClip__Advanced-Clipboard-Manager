// File: internal/clipboard/search.go
package clipboard

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"
)

// SearchOptions contains search configuration
type SearchOptions struct {
	CaseSensitive bool // Case-sensitive search
	RegexEnabled  bool // Enable regex matching
	FuzzyEnabled  bool // Enable fuzzy matching
}

const (
	regexMaxInputLen = 10000
)

// DefaultSearchOptions returns default search options
func DefaultSearchOptions() *SearchOptions {
	return &SearchOptions{
		CaseSensitive: false,
		RegexEnabled:  false,
		FuzzyEnabled:  false,
	}
}

// regexCache stores compiled regex patterns for performance
// regexOrder tracks insertion order for LRU eviction when full.
var (
	regexCacheMu  sync.RWMutex
	regexCache    = make(map[string]*regexp.Regexp)
	regexOrder    []string
	regexCacheMax = 128
)

// ClearRegexCache clears the regex cache (useful for testing)
func ClearRegexCache() {
	regexCacheMu.Lock()
	defer regexCacheMu.Unlock()
	regexCache = make(map[string]*regexp.Regexp)
	regexOrder = nil
}

// evictOldestRegex removes the least-recently-added entry from the cache.
// Caller must hold regexCacheMu.
func evictOldestRegexLocked() {
	if len(regexOrder) == 0 {
		return
	}
	oldest := regexOrder[0]
	regexOrder = regexOrder[1:]
	delete(regexCache, oldest)
}

// SearchItem searches an item with the given query and options.
//
// Matching semantics (B6): the lower-cased cache (searchContent) is only
// used for case-insensitive substring search. Case-sensitive substring,
// fuzzy and regex modes run against the item's original content —
// previously everything ran against the lowered cache, so
// case-sensitive search could never distinguish "Foo" from "foo" and a
// regex like "[A-Z]+" could never match upper-case text.
func SearchItem(item *Item, query string, opts *SearchOptions) bool {
	if query == "" {
		return true
	}
	if item == nil || item.Content == "" {
		return false
	}
	if opts == nil {
		opts = DefaultSearchOptions()
	}

	if opts.RegexEnabled {
		return searchWithRegex(item.Content, query)
	}

	if opts.FuzzyEnabled {
		if opts.CaseSensitive {
			return searchWithFuzzy(item.Content, query, true)
		}
		// Case-insensitive fuzzy runs on the cached lowered content:
		// previously it re-lowercased every item's full content per
		// search, undoing the searchContent cache (P4).
		lowered := item.SearchContent()
		if lowered == "" {
			item.PrepareForSearch()
			lowered = item.SearchContent()
		}
		return searchWithFuzzyLowered(lowered, strings.ToLower(query))
	}

	// Default: substring search.
	if opts.CaseSensitive {
		return searchWithSubstring(item.Content, query, true)
	}

	// Case-insensitive: use the cached lower-cased content (built at
	// capture/load time; built lazily here only for items constructed
	// without it, e.g. in tests).
	lowered := item.SearchContent()
	if lowered == "" {
		item.PrepareForSearch()
		lowered = item.SearchContent()
	}
	return searchWithSubstring(lowered, query, false)
}

// searchWithSubstring performs a basic substring search.
//
// In case-insensitive mode the caller must pass already-lower-cased
// content (SearchItem passes the item's cached searchContent); only the
// (short) query is lower-cased here. This keeps the common path to a
// single strings.Contains with no per-item content copy and no
// byte-offset slicing that could split a UTF-8 rune (B9).
func searchWithSubstring(content, query string, caseSensitive bool) bool {
	if len(query) == 0 {
		return true
	}
	if caseSensitive {
		return strings.Contains(content, query)
	}
	return strings.Contains(content, strings.ToLower(query))
}

// truncateRunesSafeBytes truncates s to at most maxBytes bytes without
// splitting a multi-byte UTF-8 sequence (B9).
func truncateRunesSafeBytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	s = s[:maxBytes]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// searchWithRegex performs regex-based search against content as-is
// (original case — see SearchItem). Matching runs outside the cache
// lock so concurrent searches do not serialise on the cache.
func searchWithRegex(content, pattern string) bool {
	if len(pattern) > 1000 {
		return strings.Contains(content, pattern)
	}

	// Fast path: cache hit under a read lock.
	regexCacheMu.RLock()
	re, exists := regexCache[pattern]
	regexCacheMu.RUnlock()
	if exists {
		return re.MatchString(truncateRunesSafeBytes(content, regexMaxInputLen))
	}

	if err := validateRegexPattern(pattern); err != nil {
		return strings.Contains(content, pattern)
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		// If regex is invalid, fall back to substring search
		return strings.Contains(content, pattern)
	}

	regexCacheMu.Lock()
	if existing, ok := regexCache[pattern]; ok {
		re = existing
	} else {
		if len(regexCache) >= regexCacheMax {
			evictOldestRegexLocked()
		}
		regexCache[pattern] = compiled
		regexOrder = append(regexOrder, pattern)
		re = compiled
	}
	regexCacheMu.Unlock()

	return re.MatchString(truncateRunesSafeBytes(content, regexMaxInputLen))
}

var nestedQuantifierRegex = regexp.MustCompile(`\([^)]*[+*][^)]*\)[+*]`)

func validateRegexPattern(pattern string) error {
	if nestedQuantifierRegex.MatchString(pattern) {
		return fmt.Errorf("regex pattern contains nested quantifier which may cause catastrophic backtracking")
	}
	return nil
}

// searchWithFuzzy performs fuzzy matching (subsequence-based).
// content/query must already share the same case folding.
func searchWithFuzzy(content, query string, caseSensitive bool) bool {
	if !caseSensitive {
		// Only reached for items without a lowered cache entry path;
		// SearchItem's insensitive path uses searchWithFuzzyLowered.
		content = strings.ToLower(content)
		query = strings.ToLower(query)
	}
	return searchWithFuzzyLowered(content, query)
}

// searchWithFuzzyLowered matches an already-case-folded query against
// already-case-folded content (or original-case for sensitive mode).
func searchWithFuzzyLowered(content, query string) bool {
	if strings.Contains(content, query) {
		return true
	}
	return isSubsequence(query, content)
}

// ValidateSearchPattern reports whether pattern is usable as a regex
// search: not over-long, no nested quantifiers, and compilable. The
// UI calls this so an invalid pattern is surfaced as an error instead
// of silently degrading to substring matches that look like
// "no results" (U5).
func ValidateSearchPattern(pattern string) error {
	if len(pattern) > 1000 {
		return fmt.Errorf("pattern too long (max 1000 bytes)")
	}
	if err := validateRegexPattern(pattern); err != nil {
		return err
	}
	_, err := regexp.Compile(pattern)
	return err
}

// isSubsequence checks if query is a subsequence of text
func isSubsequence(query, text string) bool {
	if len(query) == 0 {
		return true
	}
	// Convert query to rune slice once to avoid allocations in loop
	q := []rune(query)
	qIdx := 0
	for _, ch := range text {
		if qIdx < len(q) && ch == q[qIdx] {
			qIdx++
			if qIdx == len(q) {
				return true
			}
		}
	}
	return false
}

// SearchHistoryItem searches an item for history display
func SearchHistoryItem(item *Item, query string) bool {
	// Default search without options (substring, case-insensitive)
	opts := DefaultSearchOptions()
	return SearchItem(item, query, opts)
}
