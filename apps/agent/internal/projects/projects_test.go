package projects

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s, err := NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSyncAndPrefs(t *testing.T) {
	store := openTestStore(t)
	gqlOut := `{
		"data": {
			"user": {
				"repositories": {
					"pageInfo": {"hasNextPage": false, "endCursor": ""},
					"nodes": [
						{
							"nameWithOwner": "hanzpo/spendy",
							"name": "spendy",
							"owner": {"login": "hanzpo"},
							"description": "Web app over hledger",
							"homepageUrl": "https://spendy.hanzpo.com",
							"isPrivate": true,
							"isArchived": false,
							"isFork": false,
							"pushedAt": "2026-11-20T12:00:00Z",
							"defaultBranchRef": {"name": "main", "target": {"statusCheckRollup": {"state": "SUCCESS"}}},
							"pullRequests": {
								"nodes": [
									{
										"number": 7,
										"title": "Fix payee dedupe",
										"url": "https://github.com/hanzpo/spendy/pull/7",
										"isDraft": false,
										"headRefName": "neo/task-12",
										"updatedAt": "2026-11-20T12:00:00Z",
										"commits": {"nodes": [{"commit": {"statusCheckRollup": {"state": "FAILURE"}}}]}
									}
								]
							}
						},
						{
							"nameWithOwner": "hanzpo/old-repo",
							"name": "old-repo",
							"owner": {"login": "hanzpo"},
							"description": "",
							"homepageUrl": "",
							"isPrivate": false,
							"isArchived": true,
							"isFork": false,
							"pushedAt": "2025-01-01T00:00:00Z",
							"defaultBranchRef": {"name": "main"},
							"pullRequests": {"nodes": []}
						}
					]
				}
			}
		}
	}`

	svc := NewService(Options{
		Store: store,
		Owner: "hanzpo",
		Hosts: map[string]tasks.HostConfig{
			tasks.HostEC2: {Name: tasks.HostEC2, WorkRoot: "/home/ubuntu/projects"},
			tasks.HostMac: {Name: tasks.HostMac, WorkRoot: "~/projects"},
		},
		GH: func(_ context.Context, args ...string) ([]byte, error) {
			return []byte(gqlOut), nil
		},
		ScanHost: func(host string, _ tasks.HostConfig) (map[string]bool, error) {
			if host == tasks.HostEC2 {
				return map[string]bool{"spendy": true}, nil
			}
			return map[string]bool{"spendy": true, "old-repo": true}, nil
		},
	})

	list, err := svc.Sync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("got %d projects, want 2", len(list))
	}
	spendy := store.Get("spendy")
	if spendy == nil || spendy.FullName != "hanzpo/spendy" {
		t.Fatalf("short lookup failed: %+v", spendy)
	}
	if spendy.CIStatus != "passing" || len(spendy.OpenPRs) != 1 || spendy.OpenPRs[0].Checks != "failing" {
		t.Fatalf("unexpected spendy state: %+v", spendy)
	}
	if len(spendy.Hosts) != 2 {
		t.Fatalf("expected ec2+mac hosts, got %v", spendy.Hosts)
	}

	pinned := true
	defHost := "mac"
	defAgent := "codex"
	updated, err := store.UpdatePrefs("hanzpo/spendy", &pinned, &defHost, &defAgent)
	if err != nil {
		t.Fatal(err)
	}
	if !updated.Pinned || updated.DefaultHost != "mac" || updated.DefaultAgent != "codex" {
		t.Fatalf("prefs not saved: %+v", updated)
	}

	// Re-sync must keep human overrides intact.
	if _, err := svc.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	again := store.Get("hanzpo/spendy")
	if !again.Pinned || again.DefaultHost != "mac" || again.DefaultAgent != "codex" {
		t.Fatalf("sync overwrote prefs: %+v", again)
	}
}

func TestCreateRepoAndPR(t *testing.T) {
	store := openTestStore(t)
	var calls [][]string
	svc := NewService(Options{
		Store: store,
		Owner: "hanzpo",
		GH: func(_ context.Context, args ...string) ([]byte, error) {
			calls = append(calls, args)
			if len(args) > 0 && args[0] == "api" {
				return []byte(`{"data":{"repository":{"nameWithOwner":"hanzpo/cool-app","name":"cool-app","owner":{"login":"hanzpo"},"defaultBranchRef":{"name":"main"},"pullRequests":{"nodes":[]}}}}`), nil
			}
			return []byte("https://github.com/hanzpo/cool-app\n"), nil
		},
	})

	p, err := svc.CreateRepo(context.Background(), CreateRepoOptions{
		Name:        "cool-app",
		Description: "New experiment",
		Private:     true,
		Pin:         true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.FullName != "hanzpo/cool-app" || !p.Private || !p.Pinned {
		t.Fatalf("unexpected created project: %+v", p)
	}
	if len(calls) != 1 || strings.Join(calls[0], " ") != "repo create hanzpo/cool-app --private --description New experiment" {
		t.Fatalf("unexpected gh call: %v", calls)
	}

	if _, err := svc.MergePR(context.Background(), "hanzpo/cool-app", 3, "squash"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls[1], " ") != "pr merge 3 --repo hanzpo/cool-app --squash" {
		t.Fatalf("unexpected merge call: %v", calls[1])
	}
}

func TestSyncPaginationAndRetry(t *testing.T) {
	store := openTestStore(t)
	attempts := 0
	svc := NewService(Options{
		Store: store,
		Owner: "hanzpo",
		GH: func(_ context.Context, args ...string) ([]byte, error) {
			attempts++
			if attempts == 1 {
				return nil, errors.New("HTTP 502")
			}
			hasCursor := false
			for _, a := range args {
				if a == "cursor=cur1" {
					hasCursor = true
				}
			}
			if !hasCursor {
				return []byte(`{"data":{"user":{"repositories":{"pageInfo":{"hasNextPage":true,"endCursor":"cur1"},"nodes":[{"nameWithOwner":"hanzpo/one","name":"one","owner":{"login":"hanzpo"},"defaultBranchRef":{"name":"main"},"pullRequests":{"nodes":[]}}]}}}}`), nil
			}
			return []byte(`{"data":{"user":{"repositories":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[{"nameWithOwner":"hanzpo/two","name":"two","owner":{"login":"hanzpo"},"defaultBranchRef":{"name":"main"},"pullRequests":{"nodes":[]}}]}}}}`), nil
		},
	})

	list, err := svc.Sync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("got %d projects, want 2", len(list))
	}
	if attempts != 3 {
		t.Fatalf("got %d attempts, want 3 (1 failed + 2 pages)", attempts)
	}
}

func TestScanOneHostLocalAndParseDirLines(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "Spendy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".hidden"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := NewService(Options{Store: openTestStore(t)})
	got, err := svc.scanOneHost(context.Background(), tasks.HostEC2, tasks.HostConfig{Name: tasks.HostEC2, WorkRoot: dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got["spendy"] {
		t.Fatalf("local scan = %v", got)
	}

	parsed := parseDirLines("Spendy/\nneopoke/\nREADME.md\n.worktrees/\n")
	if len(parsed) != 2 || !parsed["spendy"] || !parsed["neopoke"] {
		t.Fatalf("parseDirLines = %v", parsed)
	}
}
