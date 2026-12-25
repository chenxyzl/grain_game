// Package wordfilter provides a lock-free, hot-reloadable Aho-Corasick automaton
// for sensitive-word blocking (character/guild names) and masking (chat/player mail),
// with full-width ASCII folding, case folding, and obfuscation separator skipping.
package wordfilter

import (
	"bufio"
	"io"
	"strings"
	"sync/atomic"
	"unicode"
)

const (
	DefaultMaskRune rune = '*'

	fullWidthStart  rune = 0xFF01
	fullWidthEnd    rune = 0xFF5E
	fullWidthOffset rune = 0xFEE0
	ideographicSp   rune = 0x3000
	commentPrefix        = "#"
)

// defaultSeedWords provides a minimal baseline dictionary loaded at startup before
// external dictionary/table reload is invoked.
var defaultSeedWords = []string{
	"gmadmin",
	"systemofficial",
	"badword",
	"cheattool",
}

type acNode struct {
	children map[rune]int
	fail     int
	matchLen int // length (in normalized runes) of the longest matched sensitive word ending at this node
}

// Automaton is an immutable Aho-Corasick finite automaton safe for lock-free concurrent reads.
type Automaton struct {
	nodes    []acNode
	wordList []string
	maskRune rune
}

var defaultFilter atomic.Pointer[Automaton]

func init() {
	defaultFilter.Store(New(defaultSeedWords))
}

// Default returns the active global immutable wordfilter Automaton.
func Default() *Automaton {
	return defaultFilter.Load()
}

// Reload atomically builds a new Automaton from words and publishes it as the global Default.
func Reload(words []string) *Automaton {
	next := New(words)
	defaultFilter.Store(next)
	return next
}

// ReloadFromReader loads one sensitive word per line (ignoring empty lines and '#' comments)
// and atomically replaces the global Default Automaton.
func ReloadFromReader(r io.Reader) (*Automaton, error) {
	scanner := bufio.NewScanner(r)
	var words []string
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, commentPrefix) {
			continue
		}
		words = append(words, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return Reload(words), nil
}

// NormalizeRune folds full-width ASCII and uppercase letters to canonical lowercase runes.
func NormalizeRune(r rune) rune {
	if r == ideographicSp {
		return ' '
	}
	if r >= fullWidthStart && r <= fullWidthEnd {
		r -= fullWidthOffset
	}
	return unicode.ToLower(r)
}

// NormalizeName produces a canonical lowercased, full-width-folded, trimmed name key
// suitable for case-insensitive and full-width-insensitive uniqueness indexes.
func NormalizeName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		b.WriteRune(NormalizeRune(r))
	}
	return b.String()
}

func isNoiseRune(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	switch r {
	case '-', '_', '.', '*', '~', '·', '•', '|', '/', '\\', ',', '!', '?', '@', '#', '$', '%', '^', '&', '+', '=':
		return true
	default:
		return false
	}
}

func normalizeWordRunes(word string) []rune {
	var out []rune
	for _, r := range word {
		nr := NormalizeRune(r)
		if isNoiseRune(nr) {
			continue
		}
		out = append(out, nr)
	}
	return out
}

// New compiles an immutable Aho-Corasick Automaton from words.
func New(words []string) *Automaton {
	nodes := []acNode{{children: make(map[rune]int)}}
	seen := make(map[string]struct{}, len(words))
	var kept []string

	for _, raw := range words {
		runes := normalizeWordRunes(raw)
		if len(runes) == 0 {
			continue
		}
		key := string(runes)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		kept = append(kept, key)

		cur := 0
		for _, r := range runes {
			next, ok := nodes[cur].children[r]
			if !ok {
				next = len(nodes)
				nodes = append(nodes, acNode{children: make(map[rune]int)})
				nodes[cur].children[r] = next
			}
			cur = next
		}
		if len(runes) > nodes[cur].matchLen {
			nodes[cur].matchLen = len(runes)
		}
	}

	// Build BFS failure links and propagate longest suffix match lengths.
	queue := make([]int, 0, len(nodes))
	for _, child := range nodes[0].children {
		nodes[child].fail = 0
		queue = append(queue, child)
	}
	for head := 0; head < len(queue); head++ {
		u := queue[head]
		for r, v := range nodes[u].children {
			f := nodes[u].fail
			for f != 0 {
				if _, ok := nodes[f].children[r]; ok {
					break
				}
				f = nodes[f].fail
			}
			if nextFail, ok := nodes[f].children[r]; ok {
				nodes[v].fail = nextFail
			} else {
				nodes[v].fail = 0
			}
			if nodes[nodes[v].fail].matchLen > nodes[v].matchLen {
				nodes[v].matchLen = nodes[nodes[v].fail].matchLen
			}
			queue = append(queue, v)
		}
	}

	return &Automaton{
		nodes:    nodes,
		wordList: kept,
		maskRune: DefaultMaskRune,
	}
}

// WordCount returns the number of compiled sensitive words in the automaton.
func (a *Automaton) WordCount() int {
	if a == nil {
		return 0
	}
	return len(a.wordList)
}

type normChar struct {
	r       rune
	origIdx int
}

func (a *Automaton) scan(orig []rune) (spans [][2]int) {
	if a == nil || len(a.nodes) <= 1 || len(orig) == 0 {
		return nil
	}
	stream := make([]normChar, 0, len(orig))
	for i, r := range orig {
		nr := NormalizeRune(r)
		if isNoiseRune(nr) {
			continue
		}
		stream = append(stream, normChar{r: nr, origIdx: i})
	}
	if len(stream) == 0 {
		return nil
	}
	state := 0
	for pos, nc := range stream {
		for state != 0 {
			if _, ok := a.nodes[state].children[nc.r]; ok {
				break
			}
			state = a.nodes[state].fail
		}
		if next, ok := a.nodes[state].children[nc.r]; ok {
			state = next
		}
		if mLen := a.nodes[state].matchLen; mLen > 0 {
			startPos := pos - mLen + 1
			if startPos < 0 {
				startPos = 0
			}
			spans = append(spans, [2]int{stream[startPos].origIdx, nc.origIdx})
		}
	}
	return spans
}

// Contains reports whether text contains any sensitive word (block mode).
func (a *Automaton) Contains(text string) bool {
	if a == nil || len(a.nodes) <= 1 || text == "" {
		return false
	}
	return len(a.scan([]rune(text))) > 0
}

// Mask replaces all matched sensitive spans (including interleaved obfuscation separators) with '*'.
func (a *Automaton) Mask(text string) string {
	if a == nil || len(a.nodes) <= 1 || text == "" {
		return text
	}
	orig := []rune(text)
	spans := a.scan(orig)
	if len(spans) == 0 {
		return text
	}
	mask := a.maskRune
	if mask == 0 {
		mask = DefaultMaskRune
	}
	for _, sp := range spans {
		for i := sp[0]; i <= sp[1] && i < len(orig); i++ {
			orig[i] = mask
		}
	}
	return string(orig)
}
