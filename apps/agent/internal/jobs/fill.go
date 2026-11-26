package jobs

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/cdp"
)

// The Job Form Autofill extension's scripts (github.com/hanzpo/job-form-autofill,
// extension/content.js and shared/), copied unchanged; shim.js and ariel.js adapt
// them to a page driven over CDP. Refresh them by copying the files again.
//
//go:embed autofill/shim.js autofill/schema.js autofill/values.js autofill/classify.js autofill/content.js autofill/ariel.js
var autofillFS embed.FS

func bundle() string {
	var b strings.Builder
	for _, f := range []string{"shim.js", "schema.js", "values.js", "classify.js", "content.js", "ariel.js"} {
		src, _ := autofillFS.ReadFile("autofill/" + f)
		b.Write(src)
		b.WriteString("\n;\n")
	}
	return b.String()
}

// Tabs is what the filler needs of the browser view: who holds a tab.
type Tabs interface {
	Hold(tab, by, label string) bool
	Release(tab, by string)
	HanzHas(tab string) bool
}

// Filler fills applications in the box's Chrome. Each job gets a tab the filler keeps
// for it, marked in the browser view, so Hanz can take it over to review and submit.
// It never submits anything.
type Filler struct {
	Store  *Store
	Chrome *cdp.Browser
	Tabs   Tabs
	// Jev posts one classifier request; nil fills by the extension's rules alone.
	Jev     func(ctx context.Context, body json.RawMessage) (json.RawMessage, error)
	Changed func()
	// NoAccounts stops at a Workday sign-up instead of making an account.
	NoAccounts bool
	// Reviewer checks and corrects each fill with Claude; nil keeps the first pass.
	Reviewer *Reviewer

	slotsOnce sync.Once
	slots     chan struct{}
}

// Report is what a fill did, saved on the job.
type Report struct {
	At         string    `json:"at"`
	URL        string    `json:"url"`
	Classifier string    `json:"classifier"`
	Steps      []string  `json:"steps"`
	Rows       []FillRow `json:"rows"`
	Filled     int       `json:"filled"`
	Check      int       `json:"check"`
	Needs      int       `json:"needs"`
}

// FillRow is one form field and what became of it.
type FillRow struct {
	Label      string   `json:"label"`
	Required   bool     `json:"required"`
	Status     string   `json:"status"`
	Key        string   `json:"key"`
	Value      string   `json:"value"`
	Confidence *float64 `json:"confidence"`
	Reason     string   `json:"reason"`
}

// Start moves the job to filling and fills it in the background.
func (f *Filler) Start(id int64) (*Job, error) {
	if f.Chrome == nil {
		return nil, errors.New("no browser to fill in")
	}
	p, err := f.Store.Profile()
	if err != nil {
		return nil, err
	}
	if p.Fields["email"] == "" && p.Files["resume"].Name == "" {
		return nil, errors.New("fill in your profile first")
	}
	j, err := f.Store.Move(id, Filling, "", map[string]any{"fill_error": ""})
	if err != nil {
		return nil, err
	}
	f.slotsOnce.Do(func() {
		if f.slots == nil {
			f.slots = make(chan struct{}, 2)
		}
	})
	go func() {
		f.slots <- struct{}{}
		defer func() { <-f.slots }()
		limit := 4 * time.Minute
		if f.Reviewer != nil {
			limit = 25 * time.Minute
		}
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		report, tab, err := f.fill(ctx, j, p)
		set := map[string]any{"tab": tab}
		if report != nil {
			if report.Rows == nil {
				report.Rows = []FillRow{}
			}
			b, _ := json.Marshal(report)
			set["fill_report"] = string(b)
		}
		if err != nil {
			if tab != "" {
				f.Tabs.Release(tab, fmt.Sprintf("job:%d", j.ID))
			}
			set["fill_error"] = err.Error()
			if _, merr := f.Store.Move(j.ID, FillFailed, err.Error(), set); merr != nil {
				log.Printf("[jobs] #%d: %v (then %v)", j.ID, err, merr)
			}
		} else {
			note := fmt.Sprintf("filled %d, %d to check, %d need you", report.Filled, report.Check, report.Needs)
			if _, merr := f.Store.Move(j.ID, Review, note, set); merr != nil {
				log.Printf("[jobs] #%d review: %v", j.ID, merr)
			}
			if tab != "" {
				f.Tabs.Hold(tab, fmt.Sprintf("job:%d", j.ID), "Ready to review: "+j.Company)
			}
		}
		if f.Changed != nil {
			f.Changed()
		}
	}()
	return j, nil
}

// applyURL is where a job's application form is.
func applyURL(j *Job) string {
	u, err := url.Parse(j.URL)
	if err != nil {
		return j.URL
	}
	p := strings.TrimRight(u.Path, "/")
	switch j.ATS {
	case "lever":
		if !strings.HasSuffix(p, "/apply") {
			u.Path = p + "/apply"
		}
	case "ashby":
		if !strings.HasSuffix(p, "/application") {
			u.Path = p + "/application"
		}
	}
	return u.String()
}

func (f *Filler) fill(ctx context.Context, j *Job, p Profile) (*Report, string, error) {
	report := &Report{At: time.Now().UTC().Format(time.RFC3339)}
	step := func(s string, a ...any) { report.Steps = append(report.Steps, fmt.Sprintf(s, a...)) }
	tab := j.Tab
	stray := false
	if tab != "" {
		if t, err := f.Chrome.Tab(ctx, tab); err != nil {
			tab = ""
		} else if f.Tabs.HanzHas(tab) {
			return nil, tab, errors.New("you have this tab; hand it back to fill it again")
		} else {
			stray = site(t.URL) != site(j.URL) && site(t.URL) != site(applyURL(j))
		}
	}
	if tab == "" {
		t, err := f.Chrome.OpenBehind(ctx, applyURL(j))
		if err != nil {
			return nil, "", err
		}
		tab = t.ID
		step("opened %s", applyURL(j))
	} else if stray {
		step("the tab had left the application; opening %s in it", applyURL(j))
	} else {
		step("filling the page the tab is on")
	}
	f.Tabs.Hold(tab, fmt.Sprintf("job:%d", j.ID), "Filling in "+j.Company)
	conn, err := f.Chrome.Attach(ctx, tab)
	if err != nil {
		return nil, tab, err
	}
	defer conn.Close()
	if stray {
		if err := conn.Call(ctx, "Page.navigate", map[string]any{"url": applyURL(j)}, nil); err != nil {
			return nil, tab, err
		}
		time.Sleep(time.Second)
	}
	check := func() error {
		if f.Tabs.HanzHas(tab) {
			return errors.New("stopped: you took the tab over")
		}
		return ctx.Err()
	}
	load := func() error {
		for {
			if err := check(); err != nil {
				return err
			}
			var ready bool
			if conn.Eval(ctx, `document.readyState === "complete" && !!document.body`, &ready) == nil && ready {
				return nil
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	inject := func() error {
		var has bool
		conn.Eval(ctx, `typeof __arielScan === "function"`, &has)
		if has {
			return nil
		}
		return conn.Eval(ctx, bundle(), nil)
	}
	if err := load(); err != nil {
		return report, tab, err
	}
	if err := inject(); err != nil {
		return report, tab, err
	}

	host := ""
	if u, err := url.Parse(j.URL); err == nil {
		host = u.Hostname()
	}
	if j.ATS == "workday" {
		account, err := f.Store.Account(host)
		if err != nil {
			return report, tab, err
		}
		for i := 0; ; i++ {
			if err := check(); err != nil {
				return report, tab, err
			}
			if i > 40 {
				return report, tab, errors.New("Workday never got to the application form")
			}
			var got string
			conn.Eval(ctx, fmt.Sprintf("__arielWorkday(%s, %t)", jsonOf(account), account != nil), &got)
			switch got {
			case "form":
				step("on the application form")
			case "need-account":
				if f.NoAccounts {
					step("Workday wants an account")
					return report, tab, errors.New("Workday wants an account and making one is off")
				}
				if account == nil {
					if account, err = f.Store.NewAccount(host, p.Fields["email"]); err != nil {
						return report, tab, err
					}
					step("made a password for a new %s account", host)
				}
				continue
			case "verify":
				step("Workday wants the account's email verified")
				return report, tab, errors.New("Workday sent a verification email; verify it, then fill again")
			case "waiting", "":
				time.Sleep(time.Second)
				continue
			default:
				step("Workday: %s", got)
				time.Sleep(2500 * time.Millisecond)
				load()
				inject()
				continue
			}
			break
		}
		time.Sleep(1500 * time.Millisecond)
	}

	data := map[string]any{
		"profile":       p.Fields,
		"customAnswers": p.CustomAnswers,
		"workAuth":      p.WorkAuth,
		"files":         p.Files,
		"settings":      p.Settings,
		"company":       j.Company,
		"useJev":        f.Jev != nil,
	}
	var scan struct {
		Count    int               `json:"count"`
		Requests []json.RawMessage `json:"requests"`
		Job      struct {
			Title string `json:"title"`
		} `json:"job"`
		Facts json.RawMessage `json:"facts"`
	}
	for attempt := 0; ; attempt++ {
		if err := check(); err != nil {
			return report, tab, err
		}
		if err := conn.Eval(ctx, fmt.Sprintf("__arielScan(%s)", jsonOf(data)), &scan); err != nil {
			return report, tab, err
		}
		if scan.Count > 0 {
			break
		}
		if attempt == 0 {
			var pressed bool
			conn.Eval(ctx, "__arielOpenForm()", &pressed)
			if pressed {
				step("pressed Apply")
			}
		}
		if attempt > 12 {
			return report, tab, errors.New("found no form on the page")
		}
		time.Sleep(time.Second)
		load()
		inject()
	}
	step("found %d fields", scan.Count)
	replies := [][2]json.RawMessage{}
	if f.Jev != nil {
		for _, r := range scan.Requests {
			var req struct {
				Body json.RawMessage `json:"body"`
			}
			json.Unmarshal(r, &req)
			res, err := f.Jev(ctx, req.Body)
			if err != nil {
				step("Jev: %v", err)
				res = nil
			}
			replies = append(replies, [2]json.RawMessage{r, nullIfEmpty(res)})
		}
	}
	var out struct {
		Rows       []FillRow `json:"rows"`
		Classifier string    `json:"classifier"`
	}
	if err := check(); err != nil {
		return report, tab, err
	}
	if err := conn.Eval(ctx, fmt.Sprintf("__arielFill(%s, %s)", jsonOf(data), jsonOf(replies)), &out); err != nil {
		return report, tab, err
	}
	var where string
	conn.Eval(ctx, "location.href", &where)
	report.URL = where
	report.Rows = out.Rows
	report.Classifier = out.Classifier
	for _, r := range out.Rows {
		switch {
		case r.Status == "filled":
			report.Filled++
		case r.Status == "uncertain" || r.Status == "failed":
			report.Check++
		case r.Status == "skip" && r.Required && r.Reason != "already filled":
			report.Needs++
		}
	}
	if f.Reviewer != nil {
		f.review(ctx, conn, j, p, tab, report, scan.Job.Title, scan.Facts, step)
	}
	return report, tab, nil
}

func (f *Filler) review(ctx context.Context, conn *cdp.Conn, j *Job, p Profile, tab string, report *Report, title string, facts json.RawMessage, step func(string, ...any)) {
	if f.Tabs.HanzHas(tab) {
		return
	}
	step("asking Claude to check every field")
	mark := fmt.Sprintf("[neopoke-fill-%d]", j.ID)
	conn.Eval(ctx, fmt.Sprintf("__arielMark(%s)", jsonOf(mark)), nil)
	defer conn.Eval(context.Background(), "__arielMark(null)", nil)
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-rctx.Done():
				return
			case <-t.C:
				if f.Tabs.HanzHas(tab) {
					cancel()
					return
				}
			}
		}
	}()
	if title == "" {
		title = j.Title
	}
	start := time.Now()
	out, err := f.Reviewer.Review(rctx, reviewInput{
		JobID: j.ID, Mark: mark, Company: j.Company, Title: title, URL: report.URL,
		Facts: facts, Profile: p, Rows: report.Rows,
	})
	if err != nil {
		if f.Tabs.HanzHas(tab) {
			step("stopped checking: you took the tab over")
		} else {
			step("Claude could not check the form: %v", err)
		}
		return
	}
	step("Claude checked %d fields in %s", len(out.Rows), time.Since(start).Round(time.Second))
	if out.Notes != "" {
		step("%s", out.Notes)
	}
	report.Rows = out.Rows
	report.Classifier = "claude"
	report.Filled, report.Check, report.Needs = 0, 0, 0
	for _, r := range out.Rows {
		switch {
		case r.Status == "filled":
			report.Filled++
		case r.Status == "uncertain" || r.Status == "failed":
			report.Check++
		case r.Status == "skip" && r.Required:
			report.Needs++
		}
	}
	var where string
	if conn.Eval(ctx, "location.href", &where) == nil && where != "" {
		report.URL = where
	}
}

// site is a URL's registrable domain, near enough: boards.greenhouse.io and
// job-boards.greenhouse.io are one site.
func site(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	labels := strings.Split(strings.TrimSuffix(p.Hostname(), "."), ".")
	if len(labels) > 2 {
		labels = labels[len(labels)-2:]
	}
	return strings.Join(labels, ".")
}

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func nullIfEmpty(b json.RawMessage) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage("null")
	}
	return b
}

// JevFromEnv posts classifier requests to TypeSafe with the daemon's key, or nil
// without one.
func JevFromEnv() func(ctx context.Context, body json.RawMessage) (json.RawMessage, error) {
	key := os.Getenv("TYPESAFE_API_KEY")
	if key == "" {
		return nil
	}
	base := strings.TrimRight(os.Getenv("TYPESAFE_BASE_URL"), "/")
	if base == "" {
		base = "https://api.typesafe.ai"
	}
	client := &http.Client{Timeout: 60 * time.Second}
	return func(ctx context.Context, body json.RawMessage) (json.RawMessage, error) {
		for attempt := 0; ; attempt++ {
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/systemone", bytes.NewReader(body))
			req.Header.Set("authorization", "Bearer "+key)
			req.Header.Set("content-type", "application/json")
			res, err := client.Do(req)
			if err != nil {
				return nil, err
			}
			b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
			res.Body.Close()
			if (res.StatusCode == 429 || res.StatusCode >= 500) && attempt < 2 {
				time.Sleep(time.Duration(500<<attempt) * time.Millisecond)
				continue
			}
			if res.StatusCode >= 300 {
				return nil, fmt.Errorf("TypeSafe %d: %s", res.StatusCode, strings.TrimSpace(string(b[:min(len(b), 200)])))
			}
			return b, nil
		}
	}
}
