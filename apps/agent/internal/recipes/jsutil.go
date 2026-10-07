package recipes

// JavaScript semantics the recipes leaned on (Date parsing, String(), ??, truthiness,
// encodeURIComponent, URLSearchParams, toFixed, \s), reproduced so stored keys and
// visible text come out the same as from the TS.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/settings"
)

// ws is JavaScript's \s (Go's \s is ASCII only).
const ws = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

var wsRun = regexp.MustCompile(ws + `+`)

func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// jsTrim is String.prototype.trim.
func jsTrim(s string) string { return strings.TrimFunc(s, isJSSpace) }

// collapse is s.replace(/\s+/g, " ").
func collapse(s string) string { return wsRun.ReplaceAllString(s, " ") }

// encodeURIComponent escapes everything except A-Z a-z 0-9 - _ . ! ~ * ' ( ).
func encodeURIComponent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// formEncode is the application/x-www-form-urlencoded serializer URLSearchParams
// uses: alnum and *-._ stay, space is +, the rest is percent-encoded.
func formEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("*-._", c) >= 0:
			b.WriteByte(c)
		case c == ' ':
			b.WriteByte('+')
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// searchParams serializes ordered pairs like URLSearchParams.toString().
func searchParams(pairs [][2]string) string {
	parts := make([]string, len(pairs))
	for i, p := range pairs {
		parts[i] = formEncode(p[0]) + "=" + formEncode(p[1])
	}
	return strings.Join(parts, "&")
}

var isoDateRe = regexp.MustCompile(`^([+-]\d{6}|\d{4})(?:-(\d{2})(?:-(\d{2}))?)?(?:T(\d{2}):(\d{2})(?::(\d{2})(?:\.(\d+))?)?(Z|[+-]\d{2}:\d{2})?)?$`)

// Formats V8's legacy parser accepts that show up in feeds and APIs. Without a zone
// they are local time, as in JS.
var legacyLayouts = []string{
	time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST",
	"Mon, 02 Jan 2006 15:04 -0700", "Mon, 02 Jan 2006", "Mon Jan 02 2006 15:04:05 GMT-0700", time.RFC850, time.ANSIC,
	"January 2, 2006", "Jan 2, 2006", "January 2, 2006 15:04:05", "Jan 2, 2006 15:04:05", "2 January 2006", "2 Jan 2006",
	"2006-01-02 15:04:05", "2006-01-02 15:04", "2006/01/02", "01/02/2006", "2006-01-02T15:04:05.000-0700", "2006-01-02T15:04:05-0700",
}

// jsDate parses s as `new Date(s)` would; ok is false for Invalid Date.
func jsDate(s string) (time.Time, bool) {
	if m := isoDateRe.FindStringSubmatch(s); m != nil {
		year, _ := strconv.Atoi(m[1])
		num := func(x string, def int) int {
			if x == "" {
				return def
			}
			n, _ := strconv.Atoi(x)
			return n
		}
		mo, d, h, mi, sec := num(m[2], 1), num(m[3], 1), num(m[4], 0), num(m[5], 0), num(m[6], 0)
		if mo < 1 || mo > 12 || d < 1 || d > 31 || h > 24 || mi > 59 || sec > 59 || (h == 24 && (mi != 0 || sec != 0)) {
			return time.Time{}, false
		}
		ms := 0
		if m[7] != "" {
			f := (m[7] + "00")[:3]
			ms, _ = strconv.Atoi(f)
		}
		loc := time.UTC
		if m[4] != "" && m[8] == "" {
			loc = time.Local // date-time without an offset is local time
		}
		t := time.Date(year, time.Month(mo), d, h, mi, sec, ms*int(time.Millisecond), loc)
		if m[8] != "" && m[8] != "Z" {
			sign := 1
			if m[8][0] == '-' {
				sign = -1
			}
			oh, _ := strconv.Atoi(m[8][1:3])
			om, _ := strconv.Atoi(m[8][4:6])
			t = t.Add(-time.Duration(sign*(oh*60+om)) * time.Minute)
		}
		return t, true
	}
	str := jsTrim(s)
	for _, layout := range legacyLayouts {
		if t, err := time.ParseInLocation(layout, str, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// jsNumberDate is new Date(n) for a millisecond time value.
func jsNumberDate(ms float64) (time.Time, bool) {
	if math.IsNaN(ms) || math.IsInf(ms, 0) || math.Abs(ms) > 8.64e15 {
		return time.Time{}, false
	}
	return time.UnixMilli(int64(ms)).UTC(), true
}

// isoString is toISOString for a parsed date.
func isoString(t time.Time) string { return db.ISO(t) }

// jsString is String(x) for decoded JSON; a missing value is "undefined".
func jsString(x any, present bool) string {
	if !present {
		return "undefined"
	}
	return settings.JSString(x)
}

// coalesce is a ?? b ?? ...: the first value that is neither null nor undefined.
func coalesce(vals ...any) any {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

// truthy is JavaScript truthiness for decoded JSON.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0 && !math.IsNaN(x)
	case int:
		return x != 0
	case string:
		return x != ""
	}
	return true
}

// obj is v as an object (nil when it is not one).
func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// arr is v as an array (nil when it is not one).
func arr(v any) []any {
	a, _ := v.([]any)
	return a
}

// get walks object keys like a?.b?.c; nil when any step is missing.
func get(v any, keys ...string) any {
	for _, k := range keys {
		m := obj(v)
		if m == nil {
			return nil
		}
		v = m[k]
	}
	return v
}

// str is a string value, or "" for anything else.
func str(v any) string {
	s, _ := v.(string)
	return s
}

// strOr is String(v ?? def).
func strOr(v any, def string) string {
	if v == nil {
		return def
	}
	return settings.JSString(v)
}

// toFixed is Number.prototype.toFixed: ties go to the larger magnitude, on the exact
// binary value.
func toFixed(x float64, digits int) string {
	if math.IsNaN(x) {
		return "NaN"
	}
	if x < 0 {
		return "-" + toFixed(-x, digits)
	}
	f := new(big.Float).SetPrec(2000).SetFloat64(x)
	f.Mul(f, new(big.Float).SetPrec(2000).SetFloat64(math.Pow10(digits)))
	f.Add(f, big.NewFloat(0.5))
	n, _ := f.Int(nil) // truncates toward zero == floor for positives
	s := n.String()
	if digits == 0 {
		return s
	}
	for len(s) <= digits {
		s = "0" + s
	}
	return s[:len(s)-digits] + "." + s[len(s)-digits:]
}

// jsRound is Math.round (halves toward +Infinity).
func jsRound(x float64) float64 { return math.Floor(x + 0.5) }

// marshal is JSON.stringify for our ordered structs: no HTML escaping.
func marshal(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return bytes.TrimRight(b.Bytes(), "\n")
}

// kv is one entry of an ordered JSON object.
type kv struct {
	K string
	V any
}

// ordered is a JSON object that keeps its key order, as JS objects do.
type ordered []kv

// MarshalJSON writes the keys in order.
func (o ordered) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, e := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(marshal(e.K))
		b.WriteByte(':')
		b.Write(marshal(e.V))
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// utf16Len counts UTF-16 code units, JS's string length.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}
