// Package fts builds FTS5 queries for the memory and history stores.
package fts

import (
	"regexp"
	"strings"
)

var stop = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`the and for that this with you your are was have has not but can what how why when does did its it's
		about just like from into than then them they will would should could there here also some any all one out get got make made
		want need know think thing things yeah okay lol btw say said talk talked discuss discussed week last ago earlier yesterday remember`) {
		stop[w] = true
	}
}

var (
	wordRe = regexp.MustCompile(`[a-z0-9][a-z0-9'+#.-]{2,}`)
	trimRe = regexp.MustCompile(`^[.'-]+|[.'-]+$`)
)

// Query returns words of 3+ chars, minus chatter, quoted and OR-joined for an
// FTS5 MATCH; "" when nothing usable. max caps the word count (12 in callers).
func Query(text string, max int) string {
	seen := map[string]bool{}
	var words []string
	for _, w := range wordRe.FindAllString(strings.ToLower(text), -1) {
		if seen[w] {
			continue
		}
		seen[w] = true
		w = trimRe.ReplaceAllString(w, "")
		if len(w) < 3 || stop[w] {
			continue
		}
		words = append(words, w)
		if len(words) == max {
			break
		}
	}
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = `"` + strings.ReplaceAll(w, `"`, "") + `"`
	}
	return strings.Join(out, " OR ")
}
