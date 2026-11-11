// Package jobs is Hanz's job tracker: every posting the watcher finds and every one he
// adds, each moving through an application's stages by the moves the stage machine
// allows, and the machinery that fills an application in for him to review.
package jobs

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/fsm"
)

// Stages.
const (
	New          = "new"          // found, not looked at
	Saved        = "saved"        // worth applying to
	Filling      = "filling"      // the bot is filling the application in
	Review       = "review"       // filled; waiting for Hanz to check and submit
	FillFailed   = "fill_failed"  // the bot couldn't fill it
	Applied      = "applied"      // submitted
	Assessment   = "assessment"   // online assessment or take-home
	Interviewing = "interviewing" // in interviews
	Offer        = "offer"
	Accepted     = "accepted"
	Declined     = "declined"
	Rejected     = "rejected"
	Withdrawn    = "withdrawn"
	Skipped      = "skipped" // not applying
)

// Stages is every stage in pipeline order.
var Stages = []string{New, Saved, Filling, Review, FillFailed, Applied, Assessment, Interviewing, Offer, Accepted, Declined, Rejected, Withdrawn, Skipped}

// Final stages end an application.
var Final = []string{Accepted, Declined, Rejected, Withdrawn}

// Pipeline is every move a job may make.
var Pipeline = fsm.Machine{
	Table: "jobs", Column: "stage", Stamp: "stage_at", Log: "job_moves",
	Moves: map[string][]string{
		New:          {Saved, Filling, Applied, Skipped},
		Saved:        {New, Filling, Applied, Skipped},
		Filling:      {Review, FillFailed},
		FillFailed:   {Filling, Saved, Applied, Skipped},
		Review:       {Filling, Saved, Applied, Skipped},
		Applied:      {Assessment, Interviewing, Offer, Rejected, Withdrawn},
		Assessment:   {Interviewing, Offer, Rejected, Withdrawn},
		Interviewing: {Offer, Rejected, Withdrawn},
		Offer:        {Accepted, Declined},
		Skipped:      {New, Saved},
	},
}

const ddl = `
create table if not exists jobs (
  id integer primary key,
  url text not null unique,
  company text not null,
  title text not null,
  location text not null default '',
  ats text not null default '',
  source text not null default 'manual',
  posted_at text,
  found_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  stage text not null default 'new',
  stage_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  applied_at text,
  notes text not null default '',
  starred integer not null default 0 check (starred in (0, 1)),
  tab text not null default '',
  fill_report text not null default '',
  fill_error text not null default ''
);
create index if not exists jobs_stage on jobs (stage, found_at);
`

// Job is one row.
type Job struct {
	ID         int64   `json:"id"`
	URL        string  `json:"url"`
	Company    string  `json:"company"`
	Title      string  `json:"title"`
	Location   string  `json:"location"`
	ATS        string  `json:"ats"`
	Source     string  `json:"source"`
	PostedAt   *string `json:"posted_at"`
	FoundAt    string  `json:"found_at"`
	Stage      string  `json:"stage"`
	StageAt    string  `json:"stage_at"`
	AppliedAt  *string `json:"applied_at"`
	Notes      string  `json:"notes"`
	Starred    bool    `json:"starred"`
	Tab        string  `json:"tab"`
	FillReport string  `json:"fill_report"`
	FillError  string  `json:"fill_error"`
}

// Move is one entry of a job's history.
type Move struct {
	From string `json:"from"`
	To   string `json:"to"`
	Note string `json:"note"`
	At   string `json:"at"`
}

type Store struct{ db *sql.DB }

func Open(d *sql.DB) (*Store, error) {
	if err := Pipeline.Check(append(Final, Filling)...); err != nil {
		return nil, err
	}
	err := db.RetryBusy(func() error {
		if _, err := d.Exec(ddl); err != nil {
			return err
		}
		_, err := d.Exec(Pipeline.Schema())
		return err
	})
	if err != nil {
		return nil, err
	}
	return &Store{db: d}, nil
}

const cols = "id, url, company, title, location, ats, source, posted_at, found_at, stage, stage_at, applied_at, notes, starred, tab, fill_report, fill_error"

func scan(r interface{ Scan(...any) error }) (*Job, error) {
	var j Job
	var starred int
	if err := r.Scan(&j.ID, &j.URL, &j.Company, &j.Title, &j.Location, &j.ATS, &j.Source, &j.PostedAt, &j.FoundAt, &j.Stage, &j.StageAt, &j.AppliedAt, &j.Notes, &starred, &j.Tab, &j.FillReport, &j.FillError); err != nil {
		return nil, err
	}
	j.Starred = starred == 1
	return &j, nil
}

// List is every job, newest first.
func (s *Store) List() ([]*Job, error) {
	rows, err := s.db.Query("select " + cols + " from jobs order by coalesce(posted_at, found_at) desc, id desc")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Job{}
	for rows.Next() {
		j, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

var ErrNotFound = errors.New("no such job")

func (s *Store) Get(id int64) (*Job, error) {
	j, err := scan(s.db.QueryRow("select "+cols+" from jobs where id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return j, err
}

// Add records a job Hanz found himself. A URL already tracked returns that job.
func (s *Store) Add(rawURL, company, title, location string) (*Job, bool, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, false, fmt.Errorf("that isn't a link to a job")
	}
	clean := u.String()
	var id int64
	if err := s.db.QueryRow("select id from jobs where url = ?", clean).Scan(&id); err == nil {
		j, err := s.Get(id)
		return j, false, err
	}
	if company == "" {
		company = CompanyFromURL(u)
	}
	if title == "" {
		title = "Untitled role"
	}
	r, err := s.db.Exec("insert into jobs (url, company, title, location, ats, source, stage) values (?, ?, ?, ?, ?, 'manual', 'saved')",
		clean, company, title, location, ATSOf(u))
	if err != nil {
		return nil, false, err
	}
	id, _ = r.LastInsertId()
	j, err := s.Get(id)
	return j, true, err
}

// Import makes a job of every posting the watcher passed that isn't tracked yet, and
// returns them. The watcher's table is left as it is.
func (s *Store) Import() ([]*Job, error) {
	var has int
	if s.db.QueryRow("select count(*) from sqlite_master where name = 'swejobs_postings'").Scan(&has); has == 0 {
		return nil, nil
	}
	var before int64
	s.db.QueryRow("select coalesce(max(id), 0) from jobs").Scan(&before)
	rows, err := s.db.Query(`select url, company, title, coalesce(location, ''), source, posted_at, first_seen from swejobs_postings
		where status = 'notified' and url not in (select url from jobs) order by first_seen`)
	if err != nil {
		return nil, err
	}
	type posting struct {
		url, company, title, location, source, seen string
		posted                                      *string
	}
	var ps []posting
	for rows.Next() {
		var p posting
		if err := rows.Scan(&p.url, &p.company, &p.title, &p.location, &p.source, &p.posted, &p.seen); err != nil {
			rows.Close()
			return nil, err
		}
		ps = append(ps, p)
	}
	rows.Close()
	for _, p := range ps {
		ats := ""
		if u, err := url.Parse(p.url); err == nil {
			ats = ATSOf(u)
		}
		if _, err := s.db.Exec("insert or ignore into jobs (url, company, title, location, ats, source, posted_at, found_at, stage_at) values (?, ?, ?, ?, ?, ?, ?, ?, ?)",
			p.url, p.company, p.title, p.location, ats, p.source, p.posted, p.seen, p.seen); err != nil {
			return nil, err
		}
	}
	var out []*Job
	rows, err = s.db.Query("select "+cols+" from jobs where id > ? order by id", before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		j, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// Edit is what Hanz can change on a job besides its stage.
type Edit struct {
	Company  *string `json:"company"`
	Title    *string `json:"title"`
	Location *string `json:"location"`
	Notes    *string `json:"notes"`
	Starred  *bool   `json:"starred"`
}

func (s *Store) Edit(id int64, e Edit) (*Job, error) {
	set := []string{}
	args := []any{}
	add := func(col string, v any) { set = append(set, col+" = ?"); args = append(args, v) }
	if e.Company != nil && strings.TrimSpace(*e.Company) != "" {
		add("company", strings.TrimSpace(*e.Company))
	}
	if e.Title != nil && strings.TrimSpace(*e.Title) != "" {
		add("title", strings.TrimSpace(*e.Title))
	}
	if e.Location != nil {
		add("location", strings.TrimSpace(*e.Location))
	}
	if e.Notes != nil {
		add("notes", *e.Notes)
	}
	if e.Starred != nil {
		v := 0
		if *e.Starred {
			v = 1
		}
		add("starred", v)
	}
	if len(set) > 0 {
		args = append(args, id)
		if _, err := s.db.Exec("update jobs set "+strings.Join(set, ", ")+" where id = ?", args...); err != nil {
			return nil, err
		}
	}
	return s.Get(id)
}

// Move takes a job to a stage, if its pipeline allows it; set are columns that change
// with it (applied_at, tab, the fill report).
func (s *Store) Move(id int64, to, note string, set map[string]any) (*Job, error) {
	if set == nil {
		set = map[string]any{}
	}
	if to == Applied {
		set["applied_at"] = db.ISO(nowFunc())
	}
	if _, err := Pipeline.Move(s.db, id, to, note, set); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return s.Get(id)
}

// Set changes columns the fill keeps up to date without a move.
func (s *Store) Set(id int64, set map[string]any) error {
	keys := []string{}
	args := []any{}
	for k, v := range set {
		switch k {
		case "tab", "fill_report", "fill_error":
		default:
			return fmt.Errorf("can't set %s", k)
		}
		keys = append(keys, k+" = ?")
		args = append(args, v)
	}
	if len(keys) == 0 {
		return nil
	}
	args = append(args, id)
	_, err := s.db.Exec("update jobs set "+strings.Join(keys, ", ")+" where id = ?", args...)
	return err
}

// History is a job's moves, oldest first.
func (s *Store) History(id int64) ([]Move, error) {
	rows, err := s.db.Query("select from_state, to_state, note, at from job_moves where subject = ? order by id", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Move{}
	for rows.Next() {
		var m Move
		if err := rows.Scan(&m.From, &m.To, &m.Note, &m.At); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Unstick puts jobs left filling by a restart back where Hanz can retry them.
func (s *Store) Unstick() {
	rows, err := s.db.Query("select id from jobs where stage = ?", Filling)
	if err != nil {
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		s.Move(id, FillFailed, "the daemon restarted mid-fill", map[string]any{"fill_error": "Interrupted by a restart; fill it again."})
	}
}

var (
	greenhouseRe = regexp.MustCompile(`(^|\.)greenhouse\.io$`)
	workdayRe    = regexp.MustCompile(`\.myworkdayjobs\.com$|\.myworkdaysite\.com$`)
)

// ATSOf names the applicant tracking system a job link belongs to.
func ATSOf(u *url.URL) string {
	h := strings.ToLower(u.Hostname())
	switch {
	case greenhouseRe.MatchString(h) || u.Query().Get("gh_jid") != "":
		return "greenhouse"
	case h == "jobs.lever.co":
		return "lever"
	case h == "jobs.ashbyhq.com":
		return "ashby"
	case workdayRe.MatchString(h):
		return "workday"
	case strings.HasSuffix(h, "smartrecruiters.com"):
		return "smartrecruiters"
	}
	return ""
}

// CompanyFromURL guesses the company from a job link: the board's slug, or the site's name.
func CompanyFromURL(u *url.URL) string {
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	h := strings.ToLower(u.Hostname())
	slug := ""
	switch ATSOf(u) {
	case "greenhouse", "lever", "ashby":
		slug = parts[0]
	case "workday":
		slug = strings.Split(h, ".")[0]
	default:
		labels := strings.Split(strings.TrimPrefix(strings.TrimPrefix(h, "www."), "careers."), ".")
		slug = labels[0]
		if slug == "jobs" && len(labels) > 1 {
			slug = labels[1]
		}
	}
	slug = strings.ReplaceAll(strings.ReplaceAll(slug, "-", " "), "_", " ")
	if slug == "" {
		return h
	}
	return strings.ToUpper(slug[:1]) + slug[1:]
}

var nowFunc = time.Now

// Tabs are the open tabs of jobs being filled or waiting for review, labelled.
func (s *Store) Tabs() map[string]string {
	out := map[string]string{}
	rows, err := s.db.Query("select tab, company, stage from jobs where tab != '' and stage in (?, ?, ?)", Filling, Review, FillFailed)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var tab, company, stage string
		rows.Scan(&tab, &company, &stage)
		if stage == Review {
			out[tab] = "Ready to review: " + company
		} else {
			out[tab] = company
		}
	}
	return out
}
