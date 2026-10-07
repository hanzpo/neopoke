package matrix

import (
	"regexp"
	"strconv"
	"strings"
)

// fence is a private-use sentinel for extracted code fences.
const fence = "\uE000"

var (
	reFence    = regexp.MustCompile("```(\\w*)\\n?([\\s\\S]*?)```")
	reCode     = regexp.MustCompile("`([^`]+)`")
	reStrong   = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	reEm       = regexp.MustCompile(`(^|[^*])\*([^*]+)\*`)
	reLink     = regexp.MustCompile(`\[([^\]]+)\]\((https?:[^)]+)\)`)
	reFenceRef = regexp.MustCompile(fence + `(\d+)` + fence)
)

func escapeHTML(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// MdToHTML is a tiny markdown -> HTML for Matrix formatted_body (code, bold, italic,
// inline code, links). Output matches the TS renderer byte for byte.
func MdToHTML(md string) string {
	var fences []string
	s := replaceSubmatchFunc(reFence, md, func(m []string) string {
		lang, code := m[1], m[2]
		attr := ""
		if lang != "" {
			attr = ` class="language-` + lang + `"`
		}
		fences = append(fences, "<pre><code"+attr+">"+escapeHTML(strings.TrimSuffix(code, "\n"))+"</code></pre>")
		return fence + strconv.Itoa(len(fences)-1) + fence
	})
	s = escapeHTML(s)
	s = reCode.ReplaceAllString(s, "<code>${1}</code>")
	s = reStrong.ReplaceAllString(s, "<strong>${1}</strong>")
	s = reEm.ReplaceAllString(s, "${1}<em>${2}</em>")
	s = reLink.ReplaceAllString(s, `<a href="${2}">${1}</a>`)
	s = strings.ReplaceAll(s, "\n", "<br/>")
	s = replaceSubmatchFunc(reFenceRef, s, func(m []string) string {
		i, err := strconv.Atoi(m[1])
		if err != nil || i >= len(fences) {
			return "undefined" // what the JS template would print
		}
		return fences[i]
	})
	return s
}

// replaceSubmatchFunc is String.prototype.replace(re, fn) with capture groups.
func replaceSubmatchFunc(re *regexp.Regexp, s string, fn func([]string) string) string {
	var b strings.Builder
	last := 0
	for _, idx := range re.FindAllStringSubmatchIndex(s, -1) {
		b.WriteString(s[last:idx[0]])
		groups := make([]string, len(idx)/2)
		for g := range groups {
			if idx[2*g] >= 0 {
				groups[g] = s[idx[2*g]:idx[2*g+1]]
			}
		}
		b.WriteString(fn(groups))
		last = idx[1]
	}
	b.WriteString(s[last:])
	return b.String()
}
