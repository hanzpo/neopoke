package jobs

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/cdp"
)

type fakeTabs struct {
	mu   sync.Mutex
	held map[string]string
	hanz map[string]bool
}

func (f *fakeTabs) Hold(tab, by, _ string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.held == nil {
		f.held = map[string]string{}
	}
	f.held[tab] = by
	return true
}
func (f *fakeTabs) Release(tab, by string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.held[tab] == by {
		delete(f.held, tab)
	}
}
func (f *fakeTabs) HanzHas(tab string) bool { f.mu.Lock(); defer f.mu.Unlock(); return f.hanz[tab] }

const applyForm = `<!doctype html><title>Job Application for Software Engineer Intern at Acme</title>
<h1>Software Engineer Intern</h1>
<form>
<label for=fn>First Name</label><input id=fn name=first_name required>
<label for=ln>Last Name</label><input id=ln name=last_name required>
<label for=em>Email</label><input id=em type=email name=email required>
<label for=ph>Phone</label><input id=ph name=phone>
<label for=li>LinkedIn Profile</label><input id=li name=linkedin>
<label for=cv>Resume/CV</label><input id=cv type=file name=resume>
<label for=wa>Are you legally authorized to work in Canada?</label>
<select id=wa name=wa required><option value="">Select...</option><option>Yes</option><option>No</option></select>
<label for=why>Why do you want to work at Acme?</label><textarea id=why name=why required></textarea>
<button type=submit>Submit application</button>
</form>`

func TestFillFillsAFormAndNeverSubmits(t *testing.T) {
	bin := os.Getenv("CHROME")
	if bin == "" {
		t.Skip("set CHROME to a headless Chrome to run")
	}
	submitted := false
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.Method == http.MethodPost {
			submitted = true
		}
		w.Header().Set("content-type", "text/html")
		w.Write([]byte(applyForm))
	}))
	defer site.Close()
	cmd := exec.Command(bin, "--headless=new", "--remote-debugging-port=9334", "--user-data-dir="+t.TempDir(), "about:blank")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	chrome := cdp.New("http://127.0.0.1:9334")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for i := 0; ; i++ {
		if _, err := chrome.Tabs(ctx); err == nil {
			break
		} else if i > 50 {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	s := open(t)
	s.SaveProfile(Profile{
		Fields:   map[string]string{"first_name": "Hanz", "last_name": "Po", "email": "h@example.com", "phone": "555-0100", "linkedin": "https://linkedin.com/in/x", "country": "Canada"},
		WorkAuth: []WorkAuth{{Country: "Canada", Sponsorship: "No"}},
		Files:    map[string]File{"resume": {Name: "resume.pdf", Type: "application/pdf", Data: "JVBERi0xLjQK"}},
	})
	j, _, _ := s.Add(site.URL+"/jobs/1", "Acme", "Software Engineer Intern", "Toronto")
	done := make(chan struct{})
	tabs := &fakeTabs{}
	f := &Filler{Store: s, Chrome: chrome, Tabs: tabs, Changed: func() { close(done) }}
	if _, err := f.Start(j.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("fill never finished")
	}
	got, _ := s.Get(j.ID)
	if got.Stage != Review {
		t.Fatalf("stage %s: %s", got.Stage, got.FillError)
	}
	conn, err := chrome.Attach(ctx, got.Tab)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var vals map[string]any
	conn.Eval(ctx, `({fn: fn.value, ln: ln.value, em: em.value, ph: ph.value, li: li.value, wa: wa.value, cv: cv.files.length && cv.files[0].name, why: why.value})`, &vals)
	want := map[string]any{"fn": "Hanz", "ln": "Po", "em": "h@example.com", "li": "https://linkedin.com/in/x", "wa": "Yes", "cv": "resume.pdf", "why": ""}
	for k, v := range want {
		if vals[k] != v {
			t.Errorf("%s = %v, want %v", k, vals[k], v)
		}
	}
	if !strings.Contains(vals["ph"].(string), "555") {
		t.Errorf("phone %v", vals["ph"])
	}
	if submitted {
		t.Fatal("the form was submitted")
	}
	if !strings.Contains(got.FillReport, `"needs":1`) || tabs.held[got.Tab] != "job:1" {
		t.Fatalf("report %s, held %v", got.FillReport, tabs.held)
	}
}

// TestFillLive fills a real posting (LIVE_JOB_URL, with CHROME) without submitting and
// prints the report, to check the filler against a live board.
func TestFillLive(t *testing.T) {
	bin, live := os.Getenv("CHROME"), os.Getenv("LIVE_JOB_URL")
	if bin == "" || live == "" {
		t.Skip("set CHROME and LIVE_JOB_URL to run")
	}
	cmd := exec.Command(bin, "--headless=new", "--remote-debugging-port=9335", "--user-data-dir="+t.TempDir(), "--window-size=1280,900", "about:blank")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	chrome := cdp.New("http://127.0.0.1:9335")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	for i := 0; ; i++ {
		if _, err := chrome.Tabs(ctx); err == nil {
			break
		} else if i > 50 {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	s := open(t)
	s.SaveProfile(Profile{
		Fields:   map[string]string{"first_name": "Test", "last_name": "Applicant", "email": "test@example.com", "phone": "519-555-0100", "city": "Waterloo", "state": "Ontario", "citizenship": "Canada", "linkedin": "https://linkedin.com/in/test", "github": "https://github.com/test", "country": "Canada", "preferred_locations": "Anywhere; New York or the Bay Area preferred", "relocate": "Yes", "onsite": "Yes", "school": "University of Waterloo", "degree": "Bachelor's", "major": "Computer Science", "graduation_year": "2029", "graduation_month": "April"},
		WorkAuth: []WorkAuth{{Country: "Canada", Sponsorship: "No"}},
		Files:    map[string]File{"resume": {Name: "resume.pdf", Type: "application/pdf", Data: "JVBERi0xLjQK"}},
	})
	if path := os.Getenv("RESUME"); path != "" {
		b, _ := os.ReadFile(path)
		p, _ := s.Profile()
		p.Files["resume"] = File{Name: "resume.pdf", Type: "application/pdf", Data: base64.StdEncoding.EncodeToString(b)}
		s.SaveProfile(p)
	}
	j, _, _ := s.Add(live, "", "", "")
	done := make(chan struct{})
	f := &Filler{Store: s, Chrome: chrome, Tabs: &fakeTabs{}, Changed: func() { close(done) }, Jev: JevFromEnv(), NoAccounts: true}
	if _, err := f.Start(j.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("fill never finished")
	}
	got, _ := s.Get(j.ID)
	t.Logf("stage %s %s\n%s", got.Stage, got.FillError, got.FillReport)
	if conn, err := chrome.Attach(ctx, got.Tab); err == nil {
		var shown []string
		conn.Eval(ctx, `[...document.querySelectorAll("input, select, textarea, .select__single-value")].filter((e) => e.offsetParent && e.type !== "hidden").map((e) => {
			const lab = (e.labels && e.labels[0] && e.labels[0].textContent) || e.getAttribute("aria-label") || (document.getElementById(e.getAttribute("aria-labelledby") || "") || {}).textContent || e.className;
			const v = e.matches(".select__single-value") ? e.textContent : e.type === "file" ? [...e.files].map((f) => f.name).join() : e.value;
			return String(lab).trim().slice(0, 50) + " = " + String(v).slice(0, 50);
		})`, &shown)
		t.Logf("on the page:\n%s", strings.Join(shown, "\n"))
		conn.Close()
	}
	if os.Getenv("SHOT") != "" {
		conn, _ := chrome.Attach(ctx, got.Tab)
		var r struct{ Data string }
		conn.Call(ctx, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": true}, &r)
		b, _ := base64.StdEncoding.DecodeString(r.Data)
		os.WriteFile(os.Getenv("SHOT"), b, 0o644)
	}
}
