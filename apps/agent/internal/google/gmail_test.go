package google

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func b64(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func TestDecodeEntitiesNamedAndNumeric(t *testing.T) {
	if got := DecodeEntities("don&#39;t &amp; won&#x27;t &#8217;"); got != "don't & won't ’" {
		t.Fatalf("%q", got)
	}
	// Out of range code points stay as written (TS threw a RangeError).
	if got := DecodeEntities("&#99999999;"); got != "&#99999999;" {
		t.Fatalf("%q", got)
	}
}

func TestExtractBodyPrefersPlainAndListsAttachments(t *testing.T) {
	payload := &Part{
		MimeType: "multipart/mixed",
		Parts: []*Part{
			{MimeType: "multipart/alternative", Parts: []*Part{
				{MimeType: "text/plain", Body: &PartBody{Data: b64("hello\r\nplain")}},
				{MimeType: "text/html", Body: &PartBody{Data: b64("<p>hello <b>html</b></p>")}},
			}},
			{MimeType: "application/pdf", Filename: "syllabus.pdf", Body: &PartBody{AttachmentID: "x"}},
		},
	}
	body, att := ExtractBody(payload)
	if body != "hello\nplain" {
		t.Fatalf("%q", body)
	}
	if len(att) != 1 || att[0] != "syllabus.pdf" {
		t.Fatalf("%v", att)
	}
}

func TestExtractBodyFallsBackToStrippedHTML(t *testing.T) {
	body, att := ExtractBody(&Part{MimeType: "text/html", Body: &PartBody{Data: b64("<div>Hi<br>there &amp; you</div><style>x{}</style>")}})
	if body != "Hi\nthere & you" {
		t.Fatalf("%q", body)
	}
	if att == nil || len(att) != 0 {
		t.Fatalf("attachments should be an empty list, got %#v", att)
	}
}

func TestExtractBodyFromRealJSON(t *testing.T) {
	// A text/plain part that is also a named attachment is not the body.
	raw := `{"mimeType":"multipart/mixed","parts":[
		{"mimeType":"text/plain","filename":"notes.txt","body":{"data":"` + b64("attached") + `"}},
		{"mimeType":"text/plain","filename":"","body":{"data":"` + b64("  first ") + `"}},
		{"mimeType":"text/plain","body":{"data":"` + b64("second\r\n") + `"}}]}`
	var p Part
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	body, att := ExtractBody(&p)
	if body != "first second" || len(att) != 1 || att[0] != "notes.txt" {
		t.Fatalf("%q %v", body, att)
	}
	body, att = ExtractBody(nil)
	if body != "" || len(att) != 0 {
		t.Fatalf("%q %v", body, att)
	}
}

func TestDecodeBase64URLIsLenientLikeBuffer(t *testing.T) {
	// Expected values printed by Node's Buffer.from(s, "base64url").
	cases := map[string]string{
		"aGVsbG8+Pz8/":  "hello>???",
		"aGVsbG8-Pz8_":  "hello>???",
		"aGV sbG8=junk": "hello",
		"aGVsbG8":       "hello",
	}
	for in, want := range cases {
		if got := string(decodeBase64URL(in)); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
	if got := utf8Lossy([]byte{0x68, 0xff, 0xe2, 0x82, 0x41}); got != "h��A" {
		t.Errorf("lossy: %q", got)
	}
}

func TestHTMLToTextCollapsesWhitespaceAndEntities(t *testing.T) {
	if got := HTMLToText("<h1>T</h1>\n\n\n<p>a&nbsp;b</p>"); got != "T\n\na b" {
		t.Fatalf("%q", got)
	}
	if got := HTMLToText("<SCRIPT>x()</SCRIPT>a  \t\n<BR/>b<li>c</LI>&quot;&#39;&lt;&gt;"); got != "a\n\nbc\n\"'<>" {
		t.Fatalf("%q", got)
	}
}

func TestBuildRawProducesThreadedRFC2822(t *testing.T) {
	raw, err := base64.RawURLEncoding.DecodeString(BuildRaw(RawOptions{To: "a@b.c", Subject: "Re: hi\nx", Body: "yo", InReplyTo: "<m1@x>"}))
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if !regexp.MustCompile(`^To: a@b\.c\r\nSubject: Re: hi x\r\nIn-Reply-To: <m1@x>\r\nReferences: <m1@x>\r\n`).MatchString(s) {
		t.Fatalf("%q", s)
	}
	if !strings.HasSuffix(s, "\r\n\r\nyo") {
		t.Fatalf("%q", s)
	}
}

func TestBuildRawFull(t *testing.T) {
	raw, _ := base64.RawURLEncoding.DecodeString(BuildRaw(RawOptions{To: "a@b.c", Cc: "d@e.f", Subject: "S\r\n\r\nT", Body: "héllo", InReplyTo: "<m2@x>", References: " <m1@x> <m2@x> "}))
	want := "To: a@b.c\r\nCc: d@e.f\r\nSubject: S T\r\nIn-Reply-To: <m2@x>\r\nReferences: <m1@x> <m2@x>\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\nhéllo"
	if string(raw) != want {
		t.Fatalf("%q", raw)
	}
	// No reply: no threading headers, and References alone is ignored.
	raw, _ = base64.RawURLEncoding.DecodeString(BuildRaw(RawOptions{To: "x", Subject: "s", Body: "b", References: "<r>"}))
	if strings.Contains(string(raw), "References") || strings.Contains(string(raw), "Cc:") {
		t.Fatalf("%q", raw)
	}
}

func TestSummarizeReadsHeadersUnreadAndTorontoDate(t *testing.T) {
	s := Summarize(&Message{
		ID: "1", ThreadID: "t", InternalDate: "1758470400000", LabelIDs: []string{"UNREAD", "INBOX"}, Snippet: "s",
		Payload: &Part{Headers: []Header{{Name: "From", Value: "X <x@y>"}, {Name: "Subject", Value: "Sub"}}},
	})
	if s.From != "X <x@y>" || s.Subject != "Sub" || !s.Unread {
		t.Fatalf("%+v", s)
	}
	if !regexp.MustCompile(`2025|2026`).MatchString(s.Date) {
		t.Fatal(s.Date)
	}
	if s.To != "" {
		t.Fatal(s.To)
	}
}

func TestFormatDateMatchesNode(t *testing.T) {
	// Expected values printed by Node 26.
	cases := []struct {
		in   any
		want string
	}{
		{"1758470400000", "Sep 21, 2025, 12:00 p.m."},
		{float64(1767632580000), "Jan 5, 2026, 12:03 p.m."},
		{"1772953200000", "Mar 8, 2026, 3:00 a.m."},
		{nil, ""},
		{"", ""},
		{"0", "Dec 31, 1969, 7:00 p.m."},
		{"nope", "Invalid Date"},
	}
	for _, c := range cases {
		if got := FormatDate(c.in); got != c.want {
			t.Errorf("%v: got %q want %q", c.in, got, c.want)
		}
	}
}

// fakeGoogle is an httptest server plus an Auth whose token is already valid.
func fakeAuth(t *testing.T, h http.Handler) (*Auth, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewAuth(secretsDir(t, time.Now().Add(time.Hour)), Options{Client: srv.Client(), NoRetryDelay: true}), srv
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("content-type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func TestSearchBoundsConcurrentDetailRequests(t *testing.T) {
	var mu sync.Mutex
	active, peak := 0, 0
	ids := make([]map[string]string, 13)
	for i := range ids {
		ids[i] = map[string]string{"id": string(rune('a' + i))}
	}
	auth, srv := fakeAuth(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("authorization") != "Bearer access" {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/messages" {
			if r.URL.RawQuery != "q=in%3Ainbox&maxResults=13" {
				t.Errorf("list query %q", r.URL.RawQuery)
			}
			writeJSON(w, map[string]any{"messages": ids})
			return
		}
		mu.Lock()
		active++
		peak = max(peak, active)
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		mu.Lock()
		active--
		mu.Unlock()
		id := strings.TrimPrefix(r.URL.Path, "/messages/")
		writeJSON(w, map[string]any{"id": id, "threadId": "thread-" + id, "payload": map[string]any{"headers": []any{}}})
	}))
	g := NewGmail(auth)
	g.Base = srv.URL
	msgs, err := g.Search(context.Background(), "in:inbox", len(ids))
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != len(ids) {
		t.Fatal(len(msgs))
	}
	for i, m := range msgs {
		if m.ID != ids[i]["id"] || m.ThreadID != "thread-"+ids[i]["id"] {
			t.Fatalf("order lost at %d: %+v", i, m)
		}
	}
	if peak > 5 {
		t.Fatalf("expected at most five concurrent detail requests, saw %d", peak)
	}
	if peak <= 1 {
		t.Fatal("detail requests should still run concurrently")
	}
}

func TestSearchClampsMax(t *testing.T) {
	var queries []string
	auth, srv := fakeAuth(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		writeJSON(w, map[string]any{})
	}))
	g := NewGmail(auth)
	g.Base = srv.URL
	for _, n := range []int{0, 100} {
		msgs, err := g.Search(context.Background(), "a b", n)
		if err != nil || msgs == nil || len(msgs) != 0 {
			t.Fatal(msgs, err)
		}
	}
	if queries[0] != "q=a+b&maxResults=1" || queries[1] != "q=a+b&maxResults=25" {
		t.Fatal(queries)
	}
}

func TestReadAndThreadTruncate(t *testing.T) {
	long := strings.Repeat("é", 20)
	msg := map[string]any{
		"id": "m/1", "threadId": "t1", "snippet": "a &amp; b",
		"payload": map[string]any{"mimeType": "text/plain", "headers": []any{map[string]any{"name": "cc", "value": "c@d"}}, "body": map[string]any{"data": b64(long)}},
	}
	var paths []string
	auth, srv := fakeAuth(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.EscapedPath()+"?"+r.URL.RawQuery)
		if strings.HasPrefix(r.URL.Path, "/threads/") {
			writeJSON(w, map[string]any{"messages": []any{msg, msg}})
			return
		}
		writeJSON(w, msg)
	}))
	g := NewGmail(auth)
	g.Base = srv.URL
	m, err := g.Read(context.Background(), "m/1", 5)
	if err != nil {
		t.Fatal(err)
	}
	if m.Body != "ééééé\n…[truncated 15 chars]" || m.Cc != "c@d" || m.Snippet != "a & b" {
		t.Fatalf("%+v", m)
	}
	if paths[0] != "/messages/m%2F1?format=full" {
		t.Fatal(paths[0])
	}
	m, _ = g.Read(context.Background(), "m", 0)
	if m.Body != long {
		t.Fatal(m.Body)
	}
	th, err := g.Thread(context.Background(), "t1", 3)
	if err != nil || len(th) != 2 || th[1].Body != "ééé…" {
		t.Fatal(th, err)
	}
	out, _ := marshalJS(th[0])
	want := `{"id":"m/1","threadId":"t1","date":"","from":"","to":"","subject":"","snippet":"a & b","unread":false,"cc":"c@d","body":"ééé…","attachments":[]}`
	if string(out) != want {
		t.Fatalf("%q\n%q", out, want)
	}
}

func TestDraftThreadsReplies(t *testing.T) {
	var posted map[string]any
	auth, srv := fakeAuth(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/messages/orig":
			writeJSON(w, map[string]any{"id": "orig", "threadId": "th9", "payload": map[string]any{"headers": []any{
				map[string]any{"name": "Message-Id", "value": "<m2@x>"},
				map[string]any{"name": "References", "value": "<m1@x>"},
				map[string]any{"name": "Subject", "value": "Lunch?"},
			}}})
		case r.Method == "POST" && r.URL.Path == "/drafts":
			if r.Header.Get("content-type") != "application/json" {
				t.Errorf("content-type %q", r.Header.Get("content-type"))
			}
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &posted)
			writeJSON(w, map[string]any{"id": "d1", "message": map[string]any{"id": "msg1", "threadId": "th9"}})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	}))
	g := NewGmail(auth)
	g.Base = srv.URL
	d, err := g.Draft(context.Background(), DraftOptions{To: "a@b", Body: "sure", ReplyToMessageID: "orig"})
	if err != nil {
		t.Fatal(err)
	}
	if d != (DraftResult{DraftID: "d1", MessageID: "msg1", ThreadID: "th9", URL: "https://mail.google.com/mail/u/0/#drafts?compose=msg1"}) {
		t.Fatalf("%+v", d)
	}
	m := posted["message"].(map[string]any)
	if m["threadId"] != "th9" {
		t.Fatal(m)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(m["raw"].(string))
	if !strings.HasPrefix(string(raw), "To: a@b\r\nSubject: Re: Lunch?\r\nIn-Reply-To: <m2@x>\r\nReferences: <m1@x> <m2@x>\r\n") {
		t.Fatalf("%q", raw)
	}

	// A fresh draft has no threadId at all.
	if _, err := g.Draft(context.Background(), DraftOptions{To: "a@b", Subject: "hi", Body: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := posted["message"].(map[string]any)["threadId"]; ok {
		t.Fatal("threadId should be omitted")
	}
}

func TestDraftKeepsExistingRePrefix(t *testing.T) {
	var raw string
	auth, srv := fakeAuth(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			writeJSON(w, map[string]any{"threadId": "t", "payload": map[string]any{"headers": []any{map[string]any{"name": "Subject", "value": "RE: x"}}}})
			return
		}
		var p struct{ Message struct{ Raw string } }
		_ = json.NewDecoder(r.Body).Decode(&p)
		raw = p.Message.Raw
		writeJSON(w, map[string]any{"id": "d"})
	}))
	g := NewGmail(auth)
	g.Base = srv.URL
	if _, err := g.Draft(context.Background(), DraftOptions{To: "a", Body: "b", ReplyToMessageID: "o"}); err != nil {
		t.Fatal(err)
	}
	dec, _ := base64.RawURLEncoding.DecodeString(raw)
	if !strings.HasPrefix(string(dec), "To: a\r\nSubject: RE: x\r\nMIME") {
		t.Fatalf("%q", dec)
	}
}

func TestThreadCapsTotalCharsAndStripsQuotedReplies(t *testing.T) {
	mkMsg := func(id, body string) map[string]any {
		return map[string]any{
			"id": id, "threadId": "th1",
			"payload": map[string]any{"mimeType": "text/plain", "headers": []any{}, "body": map[string]any{"data": b64(body)}},
		}
	}
	msgs := []any{
		mkMsg("m1", strings.Repeat("a", 3000)),
		mkMsg("m2", strings.Repeat("b", 3000)),
		mkMsg("m3", strings.Repeat("c", 3000)),
		mkMsg("m4", strings.Repeat("d", 3000)),
		mkMsg("m5", strings.Repeat("e", 3000)),
		mkMsg("m6", "Latest reply!\n\nOn Tue, Nov 24, 2026 at 5:00 PM Alice wrote:\n> old quoted text\n> more quote"),
	}
	auth, srv := fakeAuth(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"messages": msgs})
	}))
	g := NewGmail(auth)
	g.Base = srv.URL
	th, err := g.Thread(context.Background(), "th1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(th) != 4 {
		t.Fatalf("expected 4 newest messages within 12k budget, got %d", len(th))
	}
	if th[0].ID != "m3" || th[3].ID != "m6" {
		t.Fatalf("unexpected ids: %s .. %s", th[0].ID, th[len(th)-1].ID)
	}
	if strings.Contains(th[3].Body, "old quoted text") || strings.Contains(th[3].Body, "Alice wrote:") {
		t.Fatalf("quoted reply was not stripped: %q", th[3].Body)
	}
	if !strings.Contains(th[3].Body, "Latest reply!") || !strings.Contains(th[3].Body, "2 older message(s) omitted") {
		t.Fatalf("expected newest body and omission footer, got %q", th[3].Body)
	}
}
