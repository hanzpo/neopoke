package jobs

import (
	"errors"
	"net/url"
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/fsm"
)

func open(t *testing.T) *Store {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s, err := Open(d)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestImportTakesPassedPostingsOnce(t *testing.T) {
	s := open(t)
	s.db.Exec(`create table swejobs_postings (key text primary key, ident text, company text, title text, location text, url text, source text, posted_at text, first_seen text, status text)`)
	s.db.Exec(`insert into swejobs_postings values
		('a','a','Stripe','SWE Intern','Toronto','https://jobs.lever.co/stripe/1','lever','2026-11-01T00:00:00Z','2026-11-01T01:00:00Z','notified'),
		('b','b','Meh','SWE Intern','','https://x.com/2','greenhouse',null,'2026-11-01T01:00:00Z','below_bar')`)
	got, err := s.Import()
	if err != nil || len(got) != 1 || got[0].Company != "Stripe" || got[0].ATS != "lever" || got[0].Stage != New {
		t.Fatalf("%v %+v", err, got)
	}
	if again, _ := s.Import(); len(again) != 0 {
		t.Fatalf("imported twice: %+v", again)
	}
}

func TestStagesFollowThePipeline(t *testing.T) {
	s := open(t)
	j, made, err := s.Add("https://boards.greenhouse.io/janestreet/jobs/123", "", "SWE Intern", "")
	if err != nil || !made || j.Company != "Janestreet" || j.ATS != "greenhouse" || j.Stage != Saved {
		t.Fatalf("%v %+v", err, j)
	}
	if _, made, _ := s.Add("https://boards.greenhouse.io/janestreet/jobs/123", "", "", ""); made {
		t.Fatal("added the same link twice")
	}
	if _, err := s.Move(j.ID, Interviewing, "", nil); !errors.As(err, new(fsm.ErrMove)) {
		t.Fatalf("skipped straight to interviewing: %v", err)
	}
	for _, st := range []string{Filling, Review, Applied, Assessment, Interviewing, Offer, Accepted} {
		if _, err := s.Move(j.ID, st, "", nil); err != nil {
			t.Fatalf("%s: %v", st, err)
		}
	}
	got, _ := s.Get(j.ID)
	if got.AppliedAt == nil {
		t.Fatal("applied_at not stamped")
	}
	if _, err := s.Move(j.ID, Rejected, "", nil); err == nil {
		t.Fatal("moved out of a final stage")
	}
	h, _ := s.History(j.ID)
	if len(h) != 7 || h[0].From != Saved || h[6].To != Accepted {
		t.Fatalf("%+v", h)
	}
}

func TestUnstickFailsInterruptedFills(t *testing.T) {
	s := open(t)
	j, _, _ := s.Add("https://jobs.ashbyhq.com/ramp/9", "", "", "")
	s.Move(j.ID, Filling, "", nil)
	s.Unstick()
	if got, _ := s.Get(j.ID); got.Stage != FillFailed || got.FillError == "" {
		t.Fatalf("%+v", got)
	}
}

func TestATSAndCompany(t *testing.T) {
	for raw, want := range map[string][2]string{
		"https://job-boards.greenhouse.io/anthropic/jobs/1":                   {"greenhouse", "Anthropic"},
		"https://jobs.lever.co/palantir/abc":                                  {"lever", "Palantir"},
		"https://jobs.ashbyhq.com/ramp/xyz":                                   {"ashby", "Ramp"},
		"https://nvidia.wd5.myworkdayjobs.com/NVIDIAExternalCareerSite/job/1": {"workday", "Nvidia"},
		"https://careers.shopify.com/role/1":                                  {"", "Shopify"},
	} {
		u, _ := url.Parse(raw)
		if a, c := ATSOf(u), CompanyFromURL(u); a != want[0] || c != want[1] {
			t.Errorf("%s: %s %s", raw, a, c)
		}
	}
}

func TestProfileKeepsFilesAndDropsBlanks(t *testing.T) {
	s := open(t)
	p, err := s.SaveProfile(Profile{Fields: map[string]string{"first_name": " Hanz ", "gpa": ""}, Files: map[string]File{"resume": {Name: "r.pdf", Type: "application/pdf", Data: "JVBERi0xLjQ="}}})
	if err != nil || p.Fields["first_name"] != "Hanz" || len(p.Fields) != 1 || p.Files["resume"].Size != 8 {
		t.Fatalf("%v %+v", err, p)
	}
	p, _ = s.SaveProfile(Profile{Fields: map[string]string{"first_name": "Hanz"}, Files: map[string]File{"resume": {Name: "r.pdf"}}})
	if p.Files["resume"].Data == "" {
		t.Fatal("resume lost when saved without its data")
	}
	if pub := p.Public(); pub.Files["resume"].Data != "" || pub.Files["resume"].Name != "r.pdf" {
		t.Fatalf("%+v", pub.Files)
	}
	if _, err := s.SaveProfile(Profile{Files: map[string]File{"resume": {Name: "x", Data: "not base64!"}}}); err == nil {
		t.Fatal("bad file accepted")
	}
}

func TestAccountsGetStrongPasswords(t *testing.T) {
	s := open(t)
	a, err := s.NewAccount("nvidia.wd5.myworkdayjobs.com", "h@x.ca")
	if err != nil || len(a.Password) != 16 {
		t.Fatalf("%v %+v", err, a)
	}
	if got, _ := s.Account("nvidia.wd5.myworkdayjobs.com"); got == nil || got.Password != a.Password {
		t.Fatal("not saved")
	}
	if none, _ := s.Account("other"); none != nil {
		t.Fatal("phantom account")
	}
}
