package scheduler

import (
	"strconv"
	"strings"
	"unicode/utf16"
)

const (
	outputPerRun = 2_000
	historyTotal = 12_000
)

// u16 is a string as JavaScript sees it, so lengths and slices count UTF-16 units.
type u16 []uint16

func toU16(s string) u16     { return utf16.Encode([]rune(s)) }
func (u u16) String() string { return string(utf16.Decode(u)) }

// tailUTF16 is JavaScript's s.slice(-n).
func tailUTF16(s string, n int) string {
	if len(s) <= n {
		return s // a string's UTF-16 length never exceeds its byte length
	}
	u := toU16(s)
	if len(u) <= n {
		return s
	}
	return u[len(u)-n:].String()
}

// headUTF16 is JavaScript's s.slice(0, n) for n >= 0.
func headUTF16(s string, n int) string {
	if n <= 0 {
		return ""
	}
	u := toU16(s)
	if len(u) <= n {
		return s
	}
	return u[:n].String()
}

func lenUTF16(s string) int { return len(toU16(s)) }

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

// FormatScheduleHistory renders recent runs with bounded captured stdout/stderr,
// newest first (the order given). Ported from scheduler/history.ts, which the
// manager extension still uses.
func FormatScheduleHistory(runs []*Run) string {
	if len(runs) == 0 {
		return "no runs"
	}
	result := ""
	resultLen := 0
	for _, run := range runs {
		header := "#" + strconv.FormatInt(run.ID, 10) + " [" + run.Status + "] " + run.ScheduledFor
		if run.Error != nil && *run.Error != "" {
			header += " — " + *run.Error
		}
		captured := ""
		if run.Output != nil {
			if raw := jsTrim(*run.Output); raw != "" {
				captured = tailUTF16(raw, outputPerRun)
			}
		}
		block := ""
		if result != "" {
			block = "\n"
		}
		block += header
		if captured != "" {
			block += "\noutput (stdout/stderr):\n" + captured
		}
		blockLen := lenUTF16(block)
		if resultLen+blockLen > historyTotal {
			remaining := historyTotal - resultLen
			if remaining > 40 {
				result += headUTF16(block, remaining-14) + "\n…[truncated]"
			}
			break
		}
		result += block
		resultLen += blockLen
	}
	return result
}
