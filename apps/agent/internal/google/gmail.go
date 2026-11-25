package google

import (
	"context"
	"encoding/base64"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/tz"
)

// Gmail: search, read, thread, draft. Read-only plus drafts by design: neo never sends.

// GmailBase is the Gmail API root for the signed-in user.
const GmailBase = "https://gmail.googleapis.com/gmail/v1/users/me"

const searchDetailConcurrency = 5

// MessageSummary is one search hit.
type MessageSummary struct {
	ID       string `json:"id"`
	ThreadID string `json:"threadId"`
	Date     string `json:"date"`
	From     string `json:"from"`
	To       string `json:"to"`
	Subject  string `json:"subject"`
	Snippet  string `json:"snippet"`
	Unread   bool   `json:"unread"`
}

// MessageFull is a message with its body.
type MessageFull struct {
	MessageSummary
	Cc          string   `json:"cc"`
	Body        string   `json:"body"`
	Attachments []string `json:"attachments"`
}

// Header is one Gmail payload header.
type Header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Part is a Gmail payload (MIME) node.
type Part struct {
	MimeType string    `json:"mimeType"`
	Filename string    `json:"filename"`
	Headers  []Header  `json:"headers"`
	Body     *PartBody `json:"body"`
	Parts    []*Part   `json:"parts"`
}

// PartBody carries a part's base64url data (absent for attachments).
type PartBody struct {
	Data         string `json:"data"`
	AttachmentID string `json:"attachmentId"`
}

// Message is a Gmail API message resource.
type Message struct {
	ID       string `json:"id"`
	ThreadID string `json:"threadId"`
	// InternalDate is epoch ms, which Gmail sends as a string.
	InternalDate any      `json:"internalDate"`
	LabelIDs     []string `json:"labelIds"`
	Snippet      string   `json:"snippet"`
	Payload      *Part    `json:"payload"`
}

func header(p *Part, name string) string {
	if p == nil {
		return ""
	}
	for _, h := range p.Headers {
		if strings.EqualFold(h.Name, name) {
			return h.Value
		}
	}
	return ""
}

// FormatDate renders Gmail's internalDate like toLocaleString("en-CA", {dateStyle:
// "medium", timeStyle: "short"}) in Toronto: "Sep 21, 2025, 12:00 p.m.".
func FormatDate(internalDate any) string {
	if !truthy(internalDate) {
		return ""
	}
	ms := jsNum(internalDate)
	if ms != ms || ms > 8.64e15 || ms < -8.64e15 {
		return "Invalid Date"
	}
	t := time.UnixMilli(int64(ms)).In(tz.Loc)
	return t.Format("Jan 2, 2006, 3:04 ") + meridiem(t)
}

// meridiem is en-CA's "a.m."/"p.m.".
func meridiem(t time.Time) string {
	if t.Hour() < 12 {
		return "a.m."
	}
	return "p.m."
}

var numericEntity = regexp.MustCompile(`&#(\d+);`)

// DecodeEntities decodes the HTML entities Gmail leaves in snippets.
func DecodeEntities(s string) string {
	s = strings.ReplaceAll(s, "&nbsp;", " ")
	s = strings.ReplaceAll(s, "&amp;", "&")
	s = strings.ReplaceAll(s, "&lt;", "<")
	s = strings.ReplaceAll(s, "&gt;", ">")
	s = strings.ReplaceAll(s, "&quot;", `"`)
	s = strings.ReplaceAll(s, "&#39;", "'")
	s = strings.ReplaceAll(s, "&#x27;", "'")
	return numericEntity.ReplaceAllStringFunc(s, func(m string) string {
		n, err := strconv.ParseInt(m[2:len(m)-1], 10, 64)
		if err != nil || n > 0x10FFFF {
			// String.fromCodePoint throws here; keep the text rather than fail the request.
			return m
		}
		return string(rune(n))
	})
}

var (
	reStyleScript = regexp.MustCompile(`(?i)<style[\s\S]*?</style>|<script[\s\S]*?</script>`)
	reBlockEnd    = regexp.MustCompile(`(?i)<br\s*/?>|</p>|</div>|</tr>|</li>|</h[1-6]>`)
	reTag         = regexp.MustCompile(`<[^>]+>`)
	reTrailingWS  = regexp.MustCompile(`[ \t]+\n`)
	reManyNL      = regexp.MustCompile(`\n{3,}`)
	reCRLF        = regexp.MustCompile(`\r\n`)
)

// HTMLToText strips an HTML body to readable text.
func HTMLToText(html string) string {
	s := reStyleScript.ReplaceAllString(html, "")
	s = reBlockEnd.ReplaceAllString(s, "\n")
	s = reTag.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "&nbsp;", " ")
	s = strings.ReplaceAll(s, "&amp;", "&")
	s = strings.ReplaceAll(s, "&lt;", "<")
	s = strings.ReplaceAll(s, "&gt;", ">")
	s = strings.ReplaceAll(s, "&quot;", `"`)
	s = strings.ReplaceAll(s, "&#39;", "'")
	s = reTrailingWS.ReplaceAllString(s, "\n")
	s = reManyNL.ReplaceAllString(s, "\n\n")
	return jsTrim(s)
}

// decodeBase64URL is Buffer.from(s, "base64url"): lenient about alphabet, padding and
// stray characters, stopping at the first '='.
func decodeBase64URL(s string) []byte {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '=':
			i = len(s)
		case c == '+':
			b.WriteByte('-')
		case c == '/':
			b.WriteByte('_')
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
			b.WriteByte(c)
		}
	}
	clean := b.String()
	if len(clean)%4 == 1 {
		clean = clean[:len(clean)-1]
	}
	out, _ := base64.RawURLEncoding.DecodeString(clean)
	return out
}

// ExtractBody walks a Gmail payload tree; prefers text/plain, falls back to stripped
// text/html. Collects attachment names.
func ExtractBody(payload *Part) (body string, attachments []string) {
	var plain, html strings.Builder
	attachments = []string{}
	var walk func(p *Part)
	walk = func(p *Part) {
		if p == nil {
			return
		}
		if p.Filename != "" {
			attachments = append(attachments, p.Filename)
		}
		data := ""
		if p.Body != nil && p.Body.Data != "" {
			data = utf8Lossy(decodeBase64URL(p.Body.Data))
		}
		if p.MimeType == "text/plain" && data != "" && p.Filename == "" {
			plain.WriteString(data)
		} else if p.MimeType == "text/html" && data != "" && p.Filename == "" {
			html.WriteString(data)
		}
		for _, c := range p.Parts {
			walk(c)
		}
	}
	walk(payload)
	body = jsTrim(plain.String())
	if body == "" {
		body = HTMLToText(html.String())
	}
	return reCRLF.ReplaceAllString(body, "\n"), attachments
}

// Summarize reads the headers, unread flag and Toronto date off a message.
func Summarize(m *Message) MessageSummary {
	unread := false
	for _, l := range m.LabelIDs {
		if l == "UNREAD" {
			unread = true
		}
	}
	return MessageSummary{
		ID:       m.ID,
		ThreadID: m.ThreadID,
		Date:     FormatDate(m.InternalDate),
		From:     header(m.Payload, "From"),
		To:       header(m.Payload, "To"),
		Subject:  header(m.Payload, "Subject"),
		Snippet:  DecodeEntities(m.Snippet),
		Unread:   unread,
	}
}

// RawOptions describe a draft.
type RawOptions struct {
	To         string
	Subject    string
	Body       string
	Cc         string
	InReplyTo  string
	References string
}

var reNewlines = regexp.MustCompile(`[\r\n]+`)

// BuildRaw is the RFC 2822 message, base64url-encoded, as Gmail's drafts.create wants it.
func BuildRaw(o RawOptions) string {
	lines := []string{"To: " + o.To}
	if o.Cc != "" {
		lines = append(lines, "Cc: "+o.Cc)
	}
	lines = append(lines, "Subject: "+reNewlines.ReplaceAllString(o.Subject, " "))
	if o.InReplyTo != "" {
		refs := o.References
		if refs == "" {
			refs = o.InReplyTo
		}
		lines = append(lines, "In-Reply-To: "+o.InReplyTo, "References: "+jsTrim(refs))
	}
	lines = append(lines,
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"Content-Transfer-Encoding: 8bit",
		"",
		o.Body,
	)
	return base64.RawURLEncoding.EncodeToString([]byte(strings.Join(lines, "\r\n")))
}

// mapConcurrent runs fn over values with at most n in flight, keeping order. The first
// error wins (the rest still finish, as Promise.all's did).
func mapConcurrent[T, U any](values []T, n int, fn func(T) (U, error)) ([]U, error) {
	results := make([]U, len(values))
	var (
		mu       sync.Mutex
		next     int
		firstErr error
		wg       sync.WaitGroup
	)
	worker := func() {
		defer wg.Done()
		for {
			mu.Lock()
			i := next
			next++
			stop := firstErr != nil
			mu.Unlock()
			if i >= len(values) || stop {
				return
			}
			r, err := fn(values[i])
			mu.Lock()
			if err != nil && firstErr == nil {
				firstErr = err
			}
			results[i] = r
			mu.Unlock()
		}
	}
	for range min(n, len(values)) {
		wg.Add(1)
		go worker()
	}
	wg.Wait()
	return results, firstErr
}

// Gmail reads mail and writes drafts.
type Gmail struct {
	auth *Auth
	// Base is the API root (tests point it at an httptest server).
	Base string
}

// NewGmail is Gmail on the signed-in account.
func NewGmail(auth *Auth) *Gmail { return &Gmail{auth: auth, Base: GmailBase} }

// Search lists messages matching a Gmail query (max clamped to 1..25).
func (g *Gmail) Search(ctx context.Context, q string, max int) ([]MessageSummary, error) {
	n := maxInt(1, min(25, max))
	var list struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	if err := g.auth.API(ctx, "GET", g.Base+"/messages?"+params{{"q", q}, {"maxResults", strconv.Itoa(n)}}.String(), nil, &list); err != nil {
		return nil, err
	}
	ids := make([]string, len(list.Messages))
	for i, m := range list.Messages {
		ids[i] = m.ID
	}
	qs := "format=metadata&metadataHeaders=From&metadataHeaders=To&metadataHeaders=Subject&metadataHeaders=Date"
	// Gmail enforces a per-user concurrent request limit. A search can return 25
	// messages, so do not fan every metadata request out at once.
	msgs, err := mapConcurrent(ids, searchDetailConcurrency, func(id string) (*Message, error) {
		var m Message
		err := g.auth.API(ctx, "GET", fmt.Sprintf("%s/messages/%s?%s", g.Base, id, qs), nil, &m)
		return &m, err
	})
	if err != nil {
		return nil, err
	}
	out := make([]MessageSummary, len(msgs))
	for i, m := range msgs {
		out[i] = Summarize(m)
	}
	return out, nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func truncate(body string, max int, tail func(over int) string) string {
	if l := utf16Len(body); l > max {
		return sliceUTF16(body, max) + tail(l-max)
	}
	return body
}

func full(m *Message, max int, tail func(int) string) MessageFull {
	body, attachments := ExtractBody(m.Payload)
	return MessageFull{
		MessageSummary: Summarize(m),
		Cc:             header(m.Payload, "Cc"),
		Body:           truncate(body, max, tail),
		Attachments:    attachments,
	}
}

// ReadMaxChars is how much of a message body Read returns.
const ReadMaxChars = 12_000

// Read fetches one message with its body (at most maxChars UTF-16 units; 0 means ReadMaxChars).
func (g *Gmail) Read(ctx context.Context, id string, maxChars int) (MessageFull, error) {
	if maxChars == 0 {
		maxChars = ReadMaxChars
	}
	var m Message
	if err := g.auth.API(ctx, "GET", g.Base+"/messages/"+encodeURIComponent(id)+"?format=full", nil, &m); err != nil {
		return MessageFull{}, err
	}
	return full(&m, maxChars, func(over int) string { return fmt.Sprintf("\n…[truncated %d chars]", over) }), nil
}

// ThreadMaxChars is how much of each message body Thread returns.
const ThreadMaxChars = 3000

// ThreadTotalMaxChars caps the combined body length returned by Thread.
const ThreadTotalMaxChars = 12_000

var (
	reOnWroteSingle = regexp.MustCompile(`(?i)^On .+ wrote:\s*$`)
	reOnWroteStart  = regexp.MustCompile(`(?i)^On .+$`)
	reWroteOnly     = regexp.MustCompile(`(?i)^wrote:\s*$`)
)

// stripQuotedReply removes trailing quoted reply chains ("On ... wrote:" headers and
// trailing ">" quote blocks) while preserving messages that consist only of quotes.
func stripQuotedReply(body string) string {
	lines := strings.Split(body, "\n")
	cut := len(lines)
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if reOnWroteSingle.MatchString(trimmed) {
			cut = i
			break
		}
		if i+1 < len(lines) && reOnWroteStart.MatchString(trimmed) && reWroteOnly.MatchString(strings.TrimSpace(lines[i+1])) {
			cut = i
			break
		}
	}
	if cut < len(lines) && strings.TrimSpace(strings.Join(lines[:cut], "\n")) != "" {
		lines = lines[:cut]
	}
	end := len(lines)
	for end > 0 {
		trimmed := strings.TrimSpace(lines[end-1])
		if trimmed == "" || strings.HasPrefix(trimmed, ">") {
			end--
			continue
		}
		break
	}
	if end > 0 && end < len(lines) {
		// Only trim if at least one trailing line was actually a ">" quote.
		hasQuote := false
		for _, l := range lines[end:] {
			if strings.HasPrefix(strings.TrimSpace(l), ">") {
				hasQuote = true
				break
			}
		}
		if hasQuote {
			lines = lines[:end]
		}
	}
	return jsTrim(strings.Join(lines, "\n"))
}

// Thread fetches every message in a thread (each body at most maxCharsPerMessage; 0 means ThreadMaxChars),
// stripping trailing quoted reply chains and capping total body output to ThreadTotalMaxChars
// (allocating budget to newest messages first, with an omission footer if older messages were dropped).
func (g *Gmail) Thread(ctx context.Context, id string, maxCharsPerMessage int) ([]MessageFull, error) {
	if maxCharsPerMessage == 0 {
		maxCharsPerMessage = ThreadMaxChars
	}
	var t struct {
		Messages []*Message `json:"messages"`
	}
	if err := g.auth.API(ctx, "GET", g.Base+"/threads/"+encodeURIComponent(id)+"?format=full", nil, &t); err != nil {
		return nil, err
	}
	all := make([]MessageFull, 0, len(t.Messages))
	for _, m := range t.Messages {
		if m == nil {
			m = &Message{}
		}
		body, attachments := ExtractBody(m.Payload)
		body = stripQuotedReply(body)
		all = append(all, MessageFull{
			MessageSummary: Summarize(m),
			Cc:             header(m.Payload, "Cc"),
			Body:           truncate(body, maxCharsPerMessage, func(int) string { return "…" }),
			Attachments:    attachments,
		})
	}
	// Allocate the 12,000-char total budget newest messages first.
	keptRev := make([]MessageFull, 0, len(all))
	total := 0
	for i := len(all) - 1; i >= 0; i-- {
		m := all[i]
		n := utf16Len(m.Body)
		if len(keptRev) == 0 && n > ThreadTotalMaxChars {
			m.Body = truncate(m.Body, ThreadTotalMaxChars, func(int) string { return "…" })
			keptRev = append(keptRev, m)
			total = ThreadTotalMaxChars
			continue
		}
		if total+n > ThreadTotalMaxChars {
			break
		}
		keptRev = append(keptRev, m)
		total += n
	}
	omitted := len(all) - len(keptRev)
	out := make([]MessageFull, len(keptRev))
	for i := range keptRev {
		out[i] = keptRev[len(keptRev)-1-i]
	}
	if omitted > 0 && len(out) > 0 {
		out[len(out)-1].Body += fmt.Sprintf("\n…[%d older message(s) omitted]", omitted)
	}
	return out, nil
}

// DraftOptions is what POST /email/drafts takes.
type DraftOptions struct {
	To               string
	Subject          string
	Body             string
	Cc               string
	ReplyToMessageID string
}

// DraftResult is the created draft.
type DraftResult struct {
	DraftID   string `json:"draftId"`
	MessageID string `json:"messageId"`
	ThreadID  string `json:"threadId"`
	URL       string `json:"url"`
}

var reRe = regexp.MustCompile(`(?i)^re:`)

// Draft creates a draft (never sends). When replying, threads it under the original message.
func (g *Gmail) Draft(ctx context.Context, o DraftOptions) (DraftResult, error) {
	var inReplyTo, references, threadID string
	subject := o.Subject
	if o.ReplyToMessageID != "" {
		var orig Message
		u := g.Base + "/messages/" + encodeURIComponent(o.ReplyToMessageID) +
			"?format=metadata&metadataHeaders=Message-ID&metadataHeaders=References&metadataHeaders=Subject"
		if err := g.auth.API(ctx, "GET", u, nil, &orig); err != nil {
			return DraftResult{}, err
		}
		inReplyTo = header(orig.Payload, "Message-ID")
		var refs []string
		for _, r := range []string{header(orig.Payload, "References"), inReplyTo} {
			if r != "" {
				refs = append(refs, r)
			}
		}
		references = strings.Join(refs, " ")
		threadID = orig.ThreadID
		if os := header(orig.Payload, "Subject"); subject == "" && os != "" {
			if reRe.MatchString(os) {
				subject = os
			} else {
				subject = "Re: " + os
			}
		}
	}
	raw := BuildRaw(RawOptions{To: o.To, Cc: o.Cc, Subject: subject, Body: o.Body, InReplyTo: inReplyTo, References: references})
	type draftMessage struct {
		Raw      string `json:"raw"`
		ThreadID string `json:"threadId,omitempty"`
	}
	var d struct {
		ID      string `json:"id"`
		Message struct {
			ID       string `json:"id"`
			ThreadID string `json:"threadId"`
		} `json:"message"`
	}
	body := map[string]any{"message": draftMessage{Raw: raw, ThreadID: threadID}}
	if err := g.auth.API(ctx, "POST", g.Base+"/drafts", body, &d); err != nil {
		return DraftResult{}, err
	}
	return DraftResult{
		DraftID:   d.ID,
		MessageID: d.Message.ID,
		ThreadID:  d.Message.ThreadID,
		URL:       "https://mail.google.com/mail/u/0/#drafts?compose=" + d.Message.ID,
	}, nil
}

// ModifyScope lets the board archive mail.
const ModifyScope = "https://www.googleapis.com/auth/gmail.modify"

// CanArchive is whether Hanz granted the scope Archive needs.
func (g *Gmail) CanArchive() bool { return g.auth.Has(ModifyScope) }

// Archive takes a conversation out of the inbox, as Gmail's archive button does: the
// whole thread when threadID is known, else just the message.
func (g *Gmail) Archive(ctx context.Context, messageID, threadID string) error {
	body := map[string]any{"removeLabelIds": []string{"INBOX"}}
	if threadID != "" {
		return g.auth.API(ctx, "POST", g.Base+"/threads/"+encodeURIComponent(threadID)+"/modify", body, nil)
	}
	return g.auth.API(ctx, "POST", g.Base+"/messages/"+encodeURIComponent(messageID)+"/modify", body, nil)
}
