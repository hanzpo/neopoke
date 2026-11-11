package jobs

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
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

func TestSyncSheet(t *testing.T) {
	s := open(t)
	s.db.Exec(`create table swejobs_postings (key text primary key, ident text, company text, title text, location text, url text, source text, posted_at text, first_seen text, status text)`)
	s.db.Exec(`insert into swejobs_postings values ('a','a','Datadog','Software Engineer Intern','NYC','https://boards.greenhouse.io/datadog/jobs/1','greenhouse',null,'2026-08-01T00:00:00Z','notified')`)
	s.Import()
	rows, err := ParseSheet(strings.NewReader("Company,Role,Date Applied,Status,Notes,Link\n" +
		"Datadog,Software Engineer Intern,2026-08-25,Applied,,\n" +
		"Datadog,Software Engineer Intern,2026-09-11,Applied,new york one,\n" +
		"HRT,Software Engineer Intern,2026-07-21,Rejected,,\n" +
		"Stripe,SWE Intern,2026-09-01,Interview,,https://jobs.lever.co/stripe/9\n" +
		"BILL,ML Intern,,Not Applied,,\n" +
		",,,,,\n"))
	if err != nil || len(rows) != 5 {
		t.Fatalf("%v %d", err, len(rows))
	}
	res, err := s.SyncSheet(rows)
	if err != nil || res.Linked != 1 || res.Added != 4 {
		t.Fatalf("%v %+v", err, res)
	}
	list, _ := s.List()
	stages := map[string][]string{}
	for _, j := range list {
		stages[j.Company] = append(stages[j.Company], j.Stage)
	}
	if len(stages["Datadog"]) != 2 || stages["Datadog"][0] != Applied || stages["HRT"][0] != Rejected || stages["Stripe"][0] != Interviewing || stages["BILL"][0] != Saved {
		t.Fatalf("%v", stages)
	}
	for _, j := range list {
		if j.Company == "HRT" && (j.AppliedAt == nil || !strings.HasPrefix(*j.AppliedAt, "2026-07-21")) {
			t.Fatalf("applied_at %v", j.AppliedAt)
		}
	}
	// Pulling again changes nothing; a status that falls behind the tracker doesn't move it back.
	if res, _ := s.SyncSheet(rows); res.Added != 0 || res.Linked != 0 || res.Moved != 0 {
		t.Fatalf("second pull %+v", res)
	}
	rows[3].Status = "Applied"
	if res, _ := s.SyncSheet(rows); res.Moved != 0 {
		t.Fatal("moved backwards")
	}
	rows[3].Status = "Offer"
	if res, _ := s.SyncSheet(rows); res.Moved != 1 {
		t.Fatal("didn't move forward")
	}
}

func TestCSVURL(t *testing.T) {
	got, err := CSVURL("https://docs.google.com/spreadsheets/d/1IFKV/edit?gid=1736299113#gid=1736299113")
	if err != nil || got != "https://docs.google.com/spreadsheets/d/1IFKV/export?format=csv&gid=1736299113" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := CSVURL("https://example.com/x"); err == nil {
		t.Fatal("not a sheet")
	}
}

// TestSheetLive pulls a real sheet (LIVE_SHEET) into an empty tracker and prints the count per stage.
func TestSheetLive(t *testing.T) {
	link := os.Getenv("LIVE_SHEET")
	if link == "" {
		t.Skip("set LIVE_SHEET to run")
	}
	s := open(t)
	rows, err := FetchSheet(context.Background(), link)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.SyncSheet(rows)
	if err != nil {
		t.Fatal(err)
	}
	var stages string
	s.db.QueryRow("select group_concat(stage || ':' || n, ' ') from (select stage, count(*) n from jobs group by stage)").Scan(&stages)
	t.Logf("%d rows, %+v, %s", len(rows), res, stages)
}
