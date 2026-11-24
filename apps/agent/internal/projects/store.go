// Package projects keeps a local index of Hanz's GitHub repositories, their open pull
// requests, default-branch CI status, host checkouts and per-repo agent defaults.
package projects

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
)

// PR is an open pull request on a repository, as GitHub last reported it.
type PR struct {
	Number    int    `json:"number"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	State     string `json:"state"`
	Checks    string `json:"checks,omitempty"`
	Branch    string `json:"branch,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// Project is one repository in the index.
type Project struct {
	FullName      string   `json:"full_name"`
	Owner         string   `json:"owner"`
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	Homepage      string   `json:"homepage"`
	DefaultBranch string   `json:"default_branch"`
	Private       bool     `json:"private"`
	Archived      bool     `json:"archived"`
	Fork          bool     `json:"fork"`
	PushedAt      string   `json:"pushed_at"`
	CIStatus      string   `json:"ci_status"`
	OpenPRs       []PR     `json:"open_prs"`
	Hosts         []string `json:"hosts"`
	Pinned        bool     `json:"pinned"`
	DefaultHost   string   `json:"default_host"`
	DefaultAgent  string   `json:"default_agent"`
	SyncedAt      string   `json:"synced_at"`
}

// Store is the projects SQLite table.
type Store struct{ db *sql.DB }

// NewStore creates the projects table if missing.
func NewStore(d *sql.DB) (*Store, error) {
	err := db.RetryBusy(func() error {
		_, err := d.Exec(`
		create table if not exists projects (
			full_name text primary key,
			owner text not null,
			name text not null,
			description text not null default '',
			homepage text not null default '',
			default_branch text not null default 'main',
			private integer not null default 0,
			archived integer not null default 0,
			fork integer not null default 0,
			pushed_at text not null default '',
			ci_status text not null default '',
			open_prs text not null default '[]',
			hosts text not null default '[]',
			pinned integer not null default 0,
			default_host text not null default '',
			default_agent text not null default '',
			synced_at text not null default ''
		);
		create index if not exists projects_name on projects(name);`)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &Store{db: d}, nil
}

const projectCols = "full_name, owner, name, description, homepage, default_branch, private, archived, fork, pushed_at, ci_status, open_prs, hosts, pinned, default_host, default_agent, synced_at"

type scanner interface{ Scan(dest ...any) error }

func scanProject(r scanner) (*Project, error) {
	var p Project
	var priv, arch, fork, pinned int
	var prsRaw, hostsRaw string
	err := r.Scan(
		&p.FullName, &p.Owner, &p.Name, &p.Description, &p.Homepage, &p.DefaultBranch,
		&priv, &arch, &fork, &p.PushedAt, &p.CIStatus, &prsRaw, &hostsRaw,
		&pinned, &p.DefaultHost, &p.DefaultAgent, &p.SyncedAt,
	)
	if err != nil {
		return nil, err
	}
	p.Private = priv != 0
	p.Archived = arch != 0
	p.Fork = fork != 0
	p.Pinned = pinned != 0
	p.OpenPRs = []PR{}
	_ = json.Unmarshal([]byte(prsRaw), &p.OpenPRs)
	if p.OpenPRs == nil {
		p.OpenPRs = []PR{}
	}
	p.Hosts = []string{}
	_ = json.Unmarshal([]byte(hostsRaw), &p.Hosts)
	if p.Hosts == nil {
		p.Hosts = []string{}
	}
	return &p, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// List returns every project, pinned first, then most recently pushed.
func (s *Store) List() []*Project {
	rows, err := s.db.Query("select " + projectCols + " from projects order by pinned desc, pushed_at desc, lower(name) asc")
	if err != nil {
		return []*Project{}
	}
	defer rows.Close()
	out := []*Project{}
	for rows.Next() {
		if p, err := scanProject(rows); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// Get looks up a project by "owner/name" or short "name" (case-insensitive).
func (s *Store) Get(ref string) *Project {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	if strings.Contains(ref, "/") {
		p, err := scanProject(s.db.QueryRow("select "+projectCols+" from projects where lower(full_name) = lower(?)", ref))
		if err == nil {
			return p
		}
		return nil
	}
	p, err := scanProject(s.db.QueryRow("select "+projectCols+" from projects where lower(name) = lower(?) order by pushed_at desc limit 1", ref))
	if err == nil {
		return p
	}
	return nil
}

// UpsertSynced updates GitHub-sourced fields for every repo returned by a full sync,
// preserving human overrides (pinned, default_host, default_agent) and host checkouts.
// Unpinned repos no longer present on GitHub are removed.
func (s *Store) UpsertSynced(repos []Project) error {
	now := db.Now()
	seen := make(map[string]bool, len(repos))
	return db.RetryBusy(func() error {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, r := range repos {
			if r.FullName == "" {
				continue
			}
			if r.DefaultBranch == "" {
				r.DefaultBranch = "main"
			}
			prs := r.OpenPRs
			if prs == nil {
				prs = []PR{}
			}
			prsJSON, _ := json.Marshal(prs)
			seen[strings.ToLower(r.FullName)] = true
			if _, err := tx.Exec(`
				insert into projects (full_name, owner, name, description, homepage, default_branch, private, archived, fork, pushed_at, ci_status, open_prs, synced_at)
				values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				on conflict(full_name) do update set
					owner = excluded.owner,
					name = excluded.name,
					description = excluded.description,
					homepage = excluded.homepage,
					default_branch = excluded.default_branch,
					private = excluded.private,
					archived = excluded.archived,
					fork = excluded.fork,
					pushed_at = excluded.pushed_at,
					ci_status = excluded.ci_status,
					open_prs = excluded.open_prs,
					synced_at = excluded.synced_at`,
				r.FullName, r.Owner, r.Name, r.Description, r.Homepage, r.DefaultBranch,
				boolInt(r.Private), boolInt(r.Archived), boolInt(r.Fork),
				r.PushedAt, r.CIStatus, string(prsJSON), now,
			); err != nil {
				return err
			}
		}
		if len(seen) > 0 {
			rows, err := tx.Query("select full_name from projects where pinned = 0")
			if err != nil {
				return err
			}
			var stale []string
			for rows.Next() {
				var fn string
				if rows.Scan(&fn) == nil && !seen[strings.ToLower(fn)] {
					stale = append(stale, fn)
				}
			}
			rows.Close()
			for _, fn := range stale {
				if _, err := tx.Exec("delete from projects where full_name = ?", fn); err != nil {
					return err
				}
			}
		}
		return tx.Commit()
	})
}

// UpsertOne inserts or updates a single repository (e.g. after creation or PR action).
func (s *Store) UpsertOne(r Project) (*Project, error) {
	now := db.Now()
	if r.DefaultBranch == "" {
		r.DefaultBranch = "main"
	}
	prs := r.OpenPRs
	if prs == nil {
		prs = []PR{}
	}
	prsJSON, _ := json.Marshal(prs)
	hosts := r.Hosts
	if hosts == nil {
		hosts = []string{}
	}
	hostsJSON, _ := json.Marshal(hosts)
	err := db.RetryBusy(func() error {
		_, err := s.db.Exec(`
			insert into projects (full_name, owner, name, description, homepage, default_branch, private, archived, fork, pushed_at, ci_status, open_prs, hosts, pinned, default_host, default_agent, synced_at)
			values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			on conflict(full_name) do update set
				owner = excluded.owner,
				name = excluded.name,
				description = excluded.description,
				homepage = excluded.homepage,
				default_branch = excluded.default_branch,
				private = excluded.private,
				archived = excluded.archived,
				fork = excluded.fork,
				pushed_at = excluded.pushed_at,
				ci_status = excluded.ci_status,
				open_prs = excluded.open_prs,
				synced_at = excluded.synced_at`,
			r.FullName, r.Owner, r.Name, r.Description, r.Homepage, r.DefaultBranch,
			boolInt(r.Private), boolInt(r.Archived), boolInt(r.Fork),
			r.PushedAt, r.CIStatus, string(prsJSON), string(hostsJSON),
			boolInt(r.Pinned), r.DefaultHost, r.DefaultAgent, now,
		)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(r.FullName), nil
}

// SetHostRepos updates the presence of host across every project from a directory scan.
func (s *Store) SetHostRepos(host string, names map[string]bool) error {
	all := s.List()
	return db.RetryBusy(func() error {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, p := range all {
			has := names[strings.ToLower(p.Name)]
			next := make([]string, 0, len(p.Hosts)+1)
			for _, h := range p.Hosts {
				if h != host {
					next = append(next, h)
				}
			}
			if has {
				next = append(next, host)
			}
			slices.Sort(next)
			if slices.Equal(p.Hosts, next) {
				continue
			}
			b, _ := json.Marshal(next)
			if _, err := tx.Exec("update projects set hosts = ? where full_name = ?", string(b), p.FullName); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
}

// MarkHost records that fullName is cloned on host.
func (s *Store) MarkHost(fullName, host string) {
	p := s.Get(fullName)
	if p == nil || slices.Contains(p.Hosts, host) {
		return
	}
	next := append(append([]string{}, p.Hosts...), host)
	slices.Sort(next)
	b, _ := json.Marshal(next)
	_ = db.RetryBusy(func() error {
		_, err := s.db.Exec("update projects set hosts = ? where full_name = ?", string(b), p.FullName)
		return err
	})
}

// UpdatePrefs updates human-set preferences on a project. Nil fields are left unchanged.
func (s *Store) UpdatePrefs(ref string, pinned *bool, defaultHost, defaultAgent *string) (*Project, error) {
	p := s.Get(ref)
	if p == nil {
		return nil, fmt.Errorf("project %q not found", ref)
	}
	var sets []string
	var args []any
	if pinned != nil {
		sets = append(sets, "pinned = ?")
		args = append(args, boolInt(*pinned))
	}
	if defaultHost != nil {
		sets = append(sets, "default_host = ?")
		args = append(args, *defaultHost)
	}
	if defaultAgent != nil {
		sets = append(sets, "default_agent = ?")
		args = append(args, *defaultAgent)
	}
	if len(sets) > 0 {
		args = append(args, p.FullName)
		if err := db.RetryBusy(func() error {
			_, err := s.db.Exec("update projects set "+strings.Join(sets, ", ")+" where full_name = ?", args...)
			return err
		}); err != nil {
			return nil, err
		}
	}
	return s.Get(p.FullName), nil
}

// Stamp returns a compact string that changes whenever projects change.
func (s *Store) Stamp() string {
	var count int
	var maxSync sql.NullString
	var pins int
	var prLen int
	_ = s.db.QueryRow("select count(*), max(synced_at), coalesce(sum(pinned),0), coalesce(sum(length(open_prs)+length(hosts)+length(default_host)+length(default_agent)),0) from projects").Scan(&count, &maxSync, &pins, &prLen)
	return fmt.Sprintf("%d:%s:%d:%d", count, maxSync.String, pins, prLen)
}
