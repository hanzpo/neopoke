package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// DefaultOwner is the GitHub account whose personal repos are indexed.
const DefaultOwner = "hanzpo"

// Options configures the projects service.
type Options struct {
	Store *Store
	Owner string
	Hosts map[string]tasks.HostConfig
	// GH runs gh (tasks.GHCommand when nil).
	GH func(ctx context.Context, args ...string) ([]byte, error)
	// ScanHost returns lowercase directory names present in a host's WorkRoot.
	ScanHost func(host string, cfg tasks.HostConfig) (map[string]bool, error)
}

// Service syncs GitHub repositories and exposes repo / PR operations via gh.
type Service struct {
	Store    *Store
	Owner    string
	hosts    map[string]tasks.HostConfig
	ghFn     func(ctx context.Context, args ...string) ([]byte, error)
	scanHost func(host string, cfg tasks.HostConfig) (map[string]bool, error)
	syncMu   sync.Mutex
}

// NewService creates a projects service.
func NewService(opts Options) *Service {
	owner := strings.TrimSpace(opts.Owner)
	if owner == "" {
		owner = DefaultOwner
	}
	return &Service{
		Store:    opts.Store,
		Owner:    owner,
		hosts:    opts.Hosts,
		ghFn:     opts.GH,
		scanHost: opts.ScanHost,
	}
}

func (s *Service) gh(ctx context.Context, args ...string) ([]byte, error) {
	var (
		out []byte
		err error
	)
	if s.ghFn != nil {
		out, err = s.ghFn(ctx, args...)
	} else {
		out, err = tasks.GHCommand(ctx, args...)
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			msg := strings.Join(strings.Fields(string(exitErr.Stderr)), " ")
			if len(msg) > 240 {
				msg = msg[:240] + "..."
			}
			if msg != "" {
				return out, fmt.Errorf("%w: %s", err, msg)
			}
		}
	}
	return out, err
}

const listReposQuery = `query($owner: String!, $cursor: String) {
  user(login: $owner) {
    repositories(first: 25, ownerAffiliations: OWNER, after: $cursor, orderBy: {field: PUSHED_AT, direction: DESC}) {
      pageInfo { hasNextPage endCursor }
      nodes {
        nameWithOwner
        name
        owner { login }
        description
        homepageUrl
        isPrivate
        isArchived
        isFork
        pushedAt
        defaultBranchRef {
          name
          target {
            ... on Commit {
              statusCheckRollup { state }
            }
          }
        }
        pullRequests(states: OPEN, first: 10, orderBy: {field: UPDATED_AT, direction: DESC}) {
          nodes {
            number
            title
            url
            isDraft
            headRefName
            updatedAt
            commits(last: 1) {
              nodes {
                commit {
                  statusCheckRollup { state }
                }
              }
            }
          }
        }
      }
    }
  }
}`

const oneRepoQuery = `query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    nameWithOwner
    name
    owner { login }
    description
    homepageUrl
    isPrivate
    isArchived
    isFork
    pushedAt
    defaultBranchRef {
      name
      target {
        ... on Commit {
          statusCheckRollup { state }
        }
      }
    }
    pullRequests(states: OPEN, first: 20, orderBy: {field: UPDATED_AT, direction: DESC}) {
      nodes {
        number
        title
        url
        isDraft
        headRefName
        updatedAt
        commits(last: 1) {
          nodes {
            commit {
              statusCheckRollup { state }
            }
          }
        }
      }
    }
  }
}`

type gqlRepo struct {
	NameWithOwner string `json:"nameWithOwner"`
	Name          string `json:"name"`
	Owner         struct {
		Login string `json:"login"`
	} `json:"owner"`
	Description      string `json:"description"`
	HomepageURL      string `json:"homepageUrl"`
	IsPrivate        bool   `json:"isPrivate"`
	IsArchived       bool   `json:"isArchived"`
	IsFork           bool   `json:"isFork"`
	PushedAt         string `json:"pushedAt"`
	DefaultBranchRef *struct {
		Name   string `json:"name"`
		Target *struct {
			StatusCheckRollup *struct {
				State string `json:"state"`
			} `json:"statusCheckRollup"`
		} `json:"target"`
	} `json:"defaultBranchRef"`
	PullRequests struct {
		Nodes []struct {
			Number      int    `json:"number"`
			Title       string `json:"title"`
			URL         string `json:"url"`
			IsDraft     bool   `json:"isDraft"`
			HeadRefName string `json:"headRefName"`
			UpdatedAt   string `json:"updatedAt"`
			Commits     struct {
				Nodes []struct {
					Commit struct {
						StatusCheckRollup *struct {
							State string `json:"state"`
						} `json:"statusCheckRollup"`
					} `json:"commit"`
				} `json:"nodes"`
			} `json:"commits"`
		} `json:"nodes"`
	} `json:"pullRequests"`
}

func mapRollupState(state string) string {
	switch strings.ToUpper(state) {
	case "SUCCESS":
		return "passing"
	case "FAILURE", "ERROR":
		return "failing"
	case "PENDING", "EXPECTED":
		return "pending"
	default:
		return ""
	}
}

func (n gqlRepo) toProject() Project {
	defBranch := "main"
	ci := ""
	if n.DefaultBranchRef != nil {
		if n.DefaultBranchRef.Name != "" {
			defBranch = n.DefaultBranchRef.Name
		}
		if n.DefaultBranchRef.Target != nil && n.DefaultBranchRef.Target.StatusCheckRollup != nil {
			ci = mapRollupState(n.DefaultBranchRef.Target.StatusCheckRollup.State)
		}
	}
	prs := make([]PR, 0, len(n.PullRequests.Nodes))
	for _, pr := range n.PullRequests.Nodes {
		st := "open"
		if pr.IsDraft {
			st = "draft"
		}
		ch := ""
		if len(pr.Commits.Nodes) > 0 && pr.Commits.Nodes[0].Commit.StatusCheckRollup != nil {
			ch = mapRollupState(pr.Commits.Nodes[0].Commit.StatusCheckRollup.State)
		}
		prs = append(prs, PR{
			Number:    pr.Number,
			Title:     pr.Title,
			URL:       pr.URL,
			State:     st,
			Checks:    ch,
			Branch:    pr.HeadRefName,
			UpdatedAt: pr.UpdatedAt,
		})
	}
	return Project{
		FullName:      n.NameWithOwner,
		Owner:         n.Owner.Login,
		Name:          n.Name,
		Description:   n.Description,
		Homepage:      n.HomepageURL,
		DefaultBranch: defBranch,
		Private:       n.IsPrivate,
		Archived:      n.IsArchived,
		Fork:          n.IsFork,
		PushedAt:      n.PushedAt,
		CIStatus:      ci,
		OpenPRs:       prs,
	}
}

// Sync refreshes all repositories owned by Owner from GitHub and scans host checkouts.
func (s *Service) Sync(ctx context.Context) ([]*Project, error) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	var all []Project
	cursor := ""
	for range 25 {
		args := []string{"api", "graphql", "-f", "query=" + listReposQuery, "-F", "owner=" + s.Owner}
		if cursor != "" {
			args = append(args, "-F", "cursor="+cursor)
		}
		var (
			out []byte
			err error
		)
		for attempt := range 2 {
			cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
			out, err = s.gh(cctx, args...)
			cancel()
			if err == nil || attempt == 1 || ctx.Err() != nil {
				break
			}
			select {
			case <-ctx.Done():
				return nil, fmt.Errorf("gh sync failed: %w", ctx.Err())
			case <-time.After(1500 * time.Millisecond):
			}
		}
		if err != nil {
			return nil, fmt.Errorf("gh sync failed: %w", err)
		}
		var resp struct {
			Data struct {
				User *struct {
					Repositories struct {
						PageInfo struct {
							HasNextPage bool   `json:"hasNextPage"`
							EndCursor   string `json:"endCursor"`
						} `json:"pageInfo"`
						Nodes []gqlRepo `json:"nodes"`
					} `json:"repositories"`
				} `json:"user"`
			} `json:"data"`
			Errors []struct {
				Message string `json:"message"`
			} `json:"errors"`
		}
		if err := json.Unmarshal(out, &resp); err != nil {
			return nil, fmt.Errorf("parse gh response: %w", err)
		}
		if len(resp.Errors) > 0 && resp.Data.User == nil {
			return nil, fmt.Errorf("github graphql: %s", resp.Errors[0].Message)
		}
		if resp.Data.User == nil {
			break
		}
		for _, n := range resp.Data.User.Repositories.Nodes {
			all = append(all, n.toProject())
		}
		if !resp.Data.User.Repositories.PageInfo.HasNextPage || resp.Data.User.Repositories.PageInfo.EndCursor == "" {
			break
		}
		cursor = resp.Data.User.Repositories.PageInfo.EndCursor
	}
	if err := s.Store.UpsertSynced(all); err != nil {
		return nil, err
	}
	s.scanHosts(ctx)
	return s.Store.List(), nil
}

func (s *Service) scanHosts(ctx context.Context) {
	for host, cfg := range s.hosts {
		if ctx.Err() != nil {
			return
		}
		names, err := s.scanOneHost(ctx, host, cfg)
		if err != nil {
			log.Printf("[projects] scan %s: %v", host, err)
			continue
		}
		_ = s.Store.SetHostRepos(host, names)
	}
}

func (s *Service) scanOneHost(ctx context.Context, host string, cfg tasks.HostConfig) (map[string]bool, error) {
	if s.scanHost != nil {
		return s.scanHost(host, cfg)
	}
	if len(cfg.Prefix) > 0 && cfg.Prefix[0] == "ssh" {
		root := tasks.ShPath(strings.TrimRight(cfg.WorkRoot, "/"))
		script := fmt.Sprintf(`if [ -d %s ]; then for d in %s/*/; do if [ -d "$d" ]; then basename "$d"; fi; done; fi`, root, root)
		out, err := tasks.HostRunContext(ctx, cfg, "/bin/sh", []string{"-c", script}, nil, 10*time.Second)
		if err != nil {
			return nil, err
		}
		return parseLines(out), nil
	}
	// Local host (EC2): read WorkRoot directly when readable; fall back to sudo ls on permission error.
	root := strings.TrimRight(cfg.WorkRoot, "/")
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsPermission(err) && len(cfg.Prefix) > 0 {
			out, rerr := tasks.HostRunContext(ctx, cfg, "/usr/bin/ls", []string{"-1p", root}, nil, 10*time.Second)
			if rerr != nil {
				return nil, rerr
			}
			return parseDirLines(out), nil
		}
		return nil, err
	}
	out := make(map[string]bool, len(entries))
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			out[strings.ToLower(e.Name())] = true
		}
	}
	return out, nil
}

func parseDirLines(s string) map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasSuffix(line, "/") {
			continue
		}
		name := strings.TrimSuffix(line, "/")
		if name != "" && !strings.HasPrefix(name, ".") {
			out[strings.ToLower(name)] = true
		}
	}
	return out
}

func parseLines(s string) map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, ".") {
			out[strings.ToLower(line)] = true
		}
	}
	return out
}

// RefreshRepo refreshes a single repository's metadata, CI status and open PRs.
func (s *Service) RefreshRepo(ctx context.Context, fullName string) (*Project, error) {
	owner, name, ok := strings.Cut(fullName, "/")
	if !ok {
		owner, name = s.Owner, fullName
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := s.gh(cctx, "api", "graphql", "-f", "query="+oneRepoQuery, "-F", "owner="+owner, "-F", "name="+name)
	if err != nil {
		return nil, fmt.Errorf("refresh %s: %w", fullName, err)
	}
	var resp struct {
		Data struct {
			Repository *gqlRepo `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil || resp.Data.Repository == nil {
		return nil, fmt.Errorf("repository %s not found", fullName)
	}
	return s.Store.UpsertOne(resp.Data.Repository.toProject())
}

var validRepoName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// CreateRepoOptions are the fields for creating a new GitHub repository.
type CreateRepoOptions struct {
	Name        string
	Description string
	Private     bool
	Pin         bool
	DefaultHost string
}

// CreateRepo creates a new GitHub repo under Owner and records it in the store.
func (s *Service) CreateRepo(ctx context.Context, o CreateRepoOptions) (*Project, error) {
	name := strings.TrimSpace(o.Name)
	if !validRepoName.MatchString(name) {
		return nil, fmt.Errorf("invalid repository name %q", o.Name)
	}
	full := s.Owner + "/" + name
	args := []string{"repo", "create", full}
	if o.Private {
		args = append(args, "--private")
	} else {
		args = append(args, "--public")
	}
	if desc := strings.TrimSpace(o.Description); desc != "" {
		args = append(args, "--description", desc)
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	_, err := s.gh(cctx, args...)
	cancel()
	if err != nil {
		return nil, fmt.Errorf("gh repo create failed: %w", err)
	}
	p := Project{
		FullName:      full,
		Owner:         s.Owner,
		Name:          name,
		Description:   strings.TrimSpace(o.Description),
		DefaultBranch: "main",
		Private:       o.Private,
		PushedAt:      time.Now().UTC().Format(time.RFC3339),
		OpenPRs:       []PR{},
		Hosts:         []string{},
		Pinned:        o.Pin,
		DefaultHost:   o.DefaultHost,
	}
	if saved, err := s.Store.UpsertOne(p); err == nil && saved != nil {
		return saved, nil
	}
	return &p, nil
}

// MergePR merges an open pull request on fullName via gh and refreshes the repo.
func (s *Service) MergePR(ctx context.Context, fullName string, number int, method string) (*Project, error) {
	if number <= 0 {
		return nil, fmt.Errorf("invalid PR number")
	}
	flag := "--squash"
	switch method {
	case "", "squash":
		flag = "--squash"
	case "merge":
		flag = "--merge"
	case "rebase":
		flag = "--rebase"
	default:
		return nil, fmt.Errorf("unknown merge method %q", method)
	}
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	_, err := s.gh(cctx, "pr", "merge", fmt.Sprint(number), "--repo", fullName, flag)
	cancel()
	if err != nil {
		return nil, fmt.Errorf("gh pr merge failed: %w", err)
	}
	p, err := s.RefreshRepo(ctx, fullName)
	if err != nil {
		return s.Store.Get(fullName), nil
	}
	return p, nil
}

// ClosePR closes an open pull request on fullName via gh and refreshes the repo.
func (s *Service) ClosePR(ctx context.Context, fullName string, number int) (*Project, error) {
	if number <= 0 {
		return nil, fmt.Errorf("invalid PR number")
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	_, err := s.gh(cctx, "pr", "close", fmt.Sprint(number), "--repo", fullName)
	cancel()
	if err != nil {
		return nil, fmt.Errorf("gh pr close failed: %w", err)
	}
	p, err := s.RefreshRepo(ctx, fullName)
	if err != nil {
		return s.Store.Get(fullName), nil
	}
	return p, nil
}
