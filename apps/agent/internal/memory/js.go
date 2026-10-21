package memory

import (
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
