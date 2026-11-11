package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// SheetRow is one application from Hanz's own tracking sheet.
type SheetRow struct {
	Company, Role, Applied, Status, Notes, Link string
}

// sheetStage is the stage a sheet status means; "" leaves the stage alone.
func sheetStage(status string) string {
	s := strings.ToLower(strings.TrimSpace(status))
	switch {
	case s == "":
		return ""
	case strings.Contains(s, "not applied"):
		return Saved
	case strings.Contains(s, "reject"):
		return Rejected
	case strings.Contains(s, "offer"):
		return Offer
	case strings.Contains(s, "interview"), strings.Contains(s, "final"), strings.Contains(s, "superday"):
		return Interviewing
	case strings.Contains(s, "oa"), strings.Contains(s, "assessment"), strings.Contains(s, "hackerrank"), strings.Contains(s, "codesignal"):
		return Assessment
	case strings.Contains(s, "withdr"):
		return Withdrawn
	case strings.Contains(s, "appl"), strings.Contains(s, "ghost"):
		return Applied
	}
	return ""
}

// CSVURL turns a Google Sheets link (with its #gid) into the tab's CSV export.
func CSVURL(link string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Host != "docs.google.com" {
		return "", fmt.Errorf("that isn't a Google Sheets link")
	}
	m := regexp.MustCompile(`/spreadsheets/d/([\w-]+)`).FindStringSubmatch(u.Path)
	if m == nil {
		return "", fmt.Errorf("that isn't a Google Sheets link")
	}
	gid := u.Query().Get("gid")
	if f := regexp.MustCompile(`gid=(\d+)`).FindStringSubmatch(u.Fragment); f != nil {
		gid = f[1]
	}
	out := "https://docs.google.com/spreadsheets/d/" + m[1] + "/export?format=csv"
	if gid != "" {
		out += "&gid=" + gid
	}
	return out, nil
}

// FetchSheet downloads and parses the sheet's rows. Columns are found by their headers.
func FetchSheet(ctx context.Context, link string) ([]SheetRow, error) {
	u, err := CSVURL(link)
	if err != nil {
		return nil, err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	res, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(res.Header.Get("content-type"), "csv") {
		return nil, fmt.Errorf("the sheet isn't readable (HTTP %d); share it as anyone with the link can view", res.StatusCode)
	}
	return ParseSheet(io.LimitReader(res.Body, 8<<20))
}

func ParseSheet(r io.Reader) ([]SheetRow, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	recs, err := cr.ReadAll()
	if err != nil || len(recs) == 0 {
		return nil, fmt.Errorf("the sheet isn't CSV: %v", err)
	}
	col := map[string]int{}
	for i, h := range recs[0] {
		h = strings.ToLower(strings.TrimSpace(h))
		for _, k := range []string{"company", "role", "date applied", "status", "notes", "link"} {
			if _, ok := col[k]; !ok && (h == k || (k == "role" && (h == "position" || h == "title")) || (k == "date applied" && h == "applied") || (k == "link" && (h == "url" || h == "posting"))) {
				col[k] = i
			}
		}
	}
	if _, ok := col["company"]; !ok {
		return nil, fmt.Errorf("the sheet has no Company column")
	}
	get := func(rec []string, k string) string {
		if i, ok := col[k]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	var out []SheetRow
	for _, rec := range recs[1:] {
		r := SheetRow{Company: get(rec, "company"), Role: get(rec, "role"), Applied: get(rec, "date applied"), Status: get(rec, "status"), Notes: get(rec, "notes"), Link: get(rec, "link")}
		if r.Company != "" {
			out = append(out, r)
		}
	}
	return out, nil
}

func norm(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}), " ")
}

// sheetKey identifies a row across pulls: its link when it has one, else company, role
// and date, plus which of several identical rows it is.
func sheetKey(r SheetRow, nth int) string {
	base := r.Link
	if base == "" {
		base = norm(r.Company) + "|" + norm(r.Role) + "|" + r.Applied
	}
	h := sha256.Sum256([]byte(fmt.Sprintf("%s#%d", base, nth)))
	return hex.EncodeToString(h[:8])
}

// SyncResult is what a pull changed.
type SyncResult struct {
	Added, Linked, Moved int
}

// SyncSheet brings the sheet's applications into the tracker. A row joins the job it
// matches (its link, or the same company and an overlapping role) or becomes a new
// one; its status moves the job forward along the pipeline, never back.
func (s *Store) SyncSheet(rows []SheetRow) (SyncResult, error) {
	var res SyncResult
	if err := s.sheetColumns(); err != nil {
		return res, err
	}
	seen := map[string]int{}
	for _, r := range rows {
		base := norm(r.Company) + "|" + norm(r.Role) + "|" + r.Applied + "|" + r.Link
		key := sheetKey(r, seen[base])
		seen[base]++
		want := sheetStage(r.Status)
		id, err := s.sheetJob(key, r, &res)
		if err != nil {
			return res, err
		}
		if id == 0 {
			continue
		}
		j, err := s.Get(id)
		if err != nil {
			return res, err
		}
		if r.Notes != "" && j.Notes == "" {
			s.db.Exec("update jobs set notes = ? where id = ?", r.Notes, id)
		}
		if want == "" || want == j.Stage || !ahead(want, j.Stage) {
			continue
		}
		path := Pipeline.Path(j.Stage, want, Filling, Skipped)
		for _, st := range path {
			set := map[string]any{}
			if st == Applied && r.Applied != "" {
				set["applied_at"] = r.Applied + "T12:00:00Z"
			}
			if _, err := s.moveSet(id, st, "from the sheet", set); err != nil {
				return res, err
			}
		}
		if len(path) > 0 {
			res.Moved++
		}
	}
	return res, nil
}

// ahead is whether stage a is further along an application than b.
func ahead(a, b string) bool {
	rank := map[string]int{New: 0, Skipped: 0, Saved: 1, FillFailed: 2, Filling: 2, Review: 3, Applied: 4, Assessment: 5, Interviewing: 6, Offer: 7, Accepted: 8, Declined: 8, Rejected: 8, Withdrawn: 8}
	return rank[a] > rank[b]
}

func (s *Store) sheetColumns() error {
	var n int
	s.db.QueryRow("select count(*) from pragma_table_info('jobs') where name = 'sheet_key'").Scan(&n)
	if n == 0 {
		if _, err := s.db.Exec("alter table jobs add column sheet_key text"); err != nil {
			return err
		}
	}
	_, err := s.db.Exec("create unique index if not exists jobs_sheet_key on jobs (sheet_key) where sheet_key is not null")
	return err
}

// sheetJob is the job a row belongs to, made or linked as needed.
func (s *Store) sheetJob(key string, r SheetRow, res *SyncResult) (int64, error) {
	var id int64
	if err := s.db.QueryRow("select id from jobs where sheet_key = ?", key).Scan(&id); err == nil {
		return id, nil
	}
	if r.Link != "" {
		if s.db.QueryRow("select id from jobs where url = ? and sheet_key is null", r.Link).Scan(&id) == nil {
			s.db.Exec("update jobs set sheet_key = ? where id = ?", key, id)
			res.Linked++
			return id, nil
		}
	}
	rows, err := s.db.Query("select id, title from jobs where sheet_key is null and lower(company) = lower(?)", r.Company)
	if err != nil {
		return 0, err
	}
	role := norm(r.Role)
	var match int64
	for rows.Next() {
		var jid int64
		var title string
		rows.Scan(&jid, &title)
		t := norm(title)
		if role != "" && (t == role || strings.Contains(t, role) || strings.Contains(role, t)) {
			match = jid
			break
		}
	}
	rows.Close()
	if match != 0 {
		s.db.Exec("update jobs set sheet_key = ? where id = ?", key, match)
		res.Linked++
		return match, nil
	}
	link := r.Link
	if link == "" {
		link = "sheet:" + key
	}
	title := r.Role
	if title == "" {
		title = "Untitled role"
	}
	ats := ""
	if u, err := url.Parse(link); err == nil && u.Host != "" {
		ats = ATSOf(u)
	}
	found := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	if r.Applied != "" {
		found = r.Applied + "T12:00:00.000Z"
	}
	stage := New
	if want := sheetStage(r.Status); slices.Contains([]string{Saved, New}, want) {
		stage = want
	}
	out, err := s.db.Exec("insert or ignore into jobs (url, company, title, ats, source, stage, found_at, stage_at, sheet_key) values (?, ?, ?, ?, 'sheet', ?, ?, ?, ?)",
		link, r.Company, title, ats, stage, found, found, key)
	if err != nil {
		return 0, err
	}
	if n, _ := out.RowsAffected(); n == 0 {
		return 0, nil
	}
	id, _ = out.LastInsertId()
	res.Added++
	return id, nil
}

// moveSet is Move with extra columns, applied_at kept when given.
func (s *Store) moveSet(id int64, to, note string, set map[string]any) (*Job, error) {
	if _, ok := set["applied_at"]; !ok && to == Applied {
		set["applied_at"] = time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	}
	if _, err := Pipeline.Move(s.db, id, to, note, set); err != nil {
		return nil, err
	}
	return s.Get(id)
}
