package memory

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

// jsSpace is JavaScript's whitespace set for String.prototype.trim and \s.
func jsSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// jsTrim is String.prototype.trim.
func jsTrim(s string) string { return strings.TrimFunc(s, jsSpace) }

// utf16Len is a JavaScript string's length.
func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

// argmax is the integer probability key with the highest probability (lowest
// index wins a tie, as JS iterates integer keys ascending), else round(fallback).
func argmax(probs map[string]float64, fallback float64) int {
	type kv struct {
		i int
		p float64
	}
	var ks []kv
	for k, p := range probs {
		f, err := strconv.ParseFloat(k, 64)
		if err != nil || f != math.Trunc(f) || math.IsInf(f, 0) {
			continue
		}
		ks = append(ks, kv{int(f), p})
	}
	sort.Slice(ks, func(a, b int) bool { return ks[a].i < ks[b].i })
	best, bestP := -1, -1.0
	for _, e := range ks {
		if e.p > bestP {
			bestP, best = e.p, e.i
		}
	}
	if best >= 0 {
		return best
	}
	return int(math.Floor(fallback + 0.5))
}
