package jobs

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

// Profile is everything the filler knows about Hanz, in the shape the Job Form Autofill
// extension keeps, so its classifier and filler run on it unchanged.
type Profile struct {
	Fields        map[string]string `json:"profile"`
	CustomAnswers []Answer          `json:"customAnswers"`
	WorkAuth      []WorkAuth        `json:"workAuth"`
	Files         map[string]File   `json:"files"`
	Settings      map[string]any    `json:"settings"`
}

// Answer is a saved answer to a question forms keep asking.
type Answer struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

// WorkAuth is a country Hanz may work in, and whether he'd need sponsorship there.
type WorkAuth struct {
	Country     string `json:"country"`
	Sponsorship string `json:"sponsorship"`
}

// File is an uploaded document, base64 in Data.
type File struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Size int    `json:"size"`
	Data string `json:"data,omitempty"`
}

const profileDDL = `
create table if not exists job_profile (
  id integer primary key check (id = 1),
  data text not null,
  updated_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
create table if not exists job_accounts (
  host text primary key,
  email text not null,
  password text not null,
  created_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
`

func (s *Store) profileTables() error {
	_, err := s.db.Exec(profileDDL)
	return err
}

// Profile is the saved profile, empty parts filled in.
func (s *Store) Profile() (Profile, error) {
	if err := s.profileTables(); err != nil {
		return Profile{}, err
	}
	var raw string
	p := Profile{}
	err := s.db.QueryRow("select data from job_profile where id = 1").Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			return p, err
		}
	}
	if p.Fields == nil {
		p.Fields = map[string]string{}
	}
	if p.CustomAnswers == nil {
		p.CustomAnswers = []Answer{}
	}
	if p.WorkAuth == nil {
		p.WorkAuth = []WorkAuth{}
	}
	if p.Files == nil {
		p.Files = map[string]File{}
	}
	if p.Settings == nil {
		p.Settings = map[string]any{}
	}
	return p, nil
}

// SaveProfile replaces the profile. Files sent without data keep the stored copy.
func (s *Store) SaveProfile(p Profile) (Profile, error) {
	old, err := s.Profile()
	if err != nil {
		return p, err
	}
	if p.Files == nil {
		p.Files = map[string]File{}
	}
	for k, f := range p.Files {
		if f.Data == "" {
			if o, ok := old.Files[k]; ok && o.Name == f.Name {
				p.Files[k] = o
			} else {
				delete(p.Files, k)
			}
			continue
		}
		b, err := base64.StdEncoding.DecodeString(f.Data)
		if err != nil {
			return p, fmt.Errorf("%s isn't base64", k)
		}
		if len(b) > 8<<20 {
			return p, fmt.Errorf("%s is over 8 MB", f.Name)
		}
		f.Size = len(b)
		p.Files[k] = f
	}
	for k, v := range p.Fields {
		if v = strings.TrimSpace(v); v == "" {
			delete(p.Fields, k)
		} else {
			p.Fields[k] = v
		}
	}
	b, _ := json.Marshal(p)
	if _, err := s.db.Exec(`insert into job_profile (id, data) values (1, ?) on conflict(id) do update set data = excluded.data,
		updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')`, string(b)); err != nil {
		return p, err
	}
	return s.Profile()
}

// Public is the profile without file contents, for the board.
func (p Profile) Public() Profile {
	files := map[string]File{}
	for k, f := range p.Files {
		f.Data = ""
		files[k] = f
	}
	p.Files = files
	return p
}

// Account is the login the filler made on one Workday site.
type Account struct {
	Host      string `json:"host"`
	Email     string `json:"email"`
	Password  string `json:"password"`
	CreatedAt string `json:"created_at"`
}

// Account is the saved login for host, if any.
func (s *Store) Account(host string) (*Account, error) {
	if err := s.profileTables(); err != nil {
		return nil, err
	}
	var a Account
	err := s.db.QueryRow("select host, email, password, created_at from job_accounts where host = ?", host).Scan(&a.Host, &a.Email, &a.Password, &a.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &a, err
}

// NewAccount saves a fresh login for host with a generated password.
func (s *Store) NewAccount(host, email string) (*Account, error) {
	if err := s.profileTables(); err != nil {
		return nil, err
	}
	pw, err := password()
	if err != nil {
		return nil, err
	}
	if _, err := s.db.Exec("insert into job_accounts (host, email, password) values (?, ?, ?) on conflict(host) do update set email = excluded.email, password = excluded.password", host, email, pw); err != nil {
		return nil, err
	}
	return s.Account(host)
}

// Accounts are every saved login.
func (s *Store) Accounts() ([]Account, error) {
	if err := s.profileTables(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query("select host, email, password, created_at from job_accounts order by created_at desc")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.Host, &a.Email, &a.Password, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// password meets Workday's usual rules: upper, lower, digit, symbol, 16 long.
func password() (string, error) {
	sets := []string{"ABCDEFGHJKLMNPQRSTUVWXYZ", "abcdefghijkmnopqrstuvwxyz", "23456789", "!@#$%*?"}
	all := strings.Join(sets, "")
	out := make([]byte, 0, 16)
	pick := func(from string) error {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(from))))
		if err != nil {
			return err
		}
		out = append(out, from[n.Int64()])
		return nil
	}
	for _, set := range sets {
		if err := pick(set); err != nil {
			return "", err
		}
	}
	for len(out) < 16 {
		if err := pick(all); err != nil {
			return "", err
		}
	}
	for i := len(out) - 1; i > 0; i-- {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		j := n.Int64()
		out[i], out[j] = out[j], out[i]
	}
	return string(out), nil
}
