package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/googleid"
	"github.com/hanzpo/neopoke/apps/agent/internal/projects"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

type allowAllVerifier struct{}

func (allowAllVerifier) Verify(_ context.Context, _ string) (*googleid.Identity, error) {
	return &googleid.Identity{Email: "hanz@example.com"}, nil
}

func TestBoardProjectsAndBacklog(t *testing.T) {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	ts, err := tasks.NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	ps, err := projects.NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	svc := projects.NewService(projects.Options{
		Store: ps,
		Owner: "hanzpo",
		GH: func(_ context.Context, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "api" {
				return []byte(`{"data":{"repository":{"nameWithOwner":"hanzpo/spendy","name":"spendy","owner":{"login":"hanzpo"},"defaultBranchRef":{"name":"main"},"pullRequests":{"nodes":[]}}}}`), nil
			}
			return []byte("https://github.com/hanzpo/newproj\n"), nil
		},
	})
	if _, err := ps.UpsertOne(projects.Project{
		FullName:      "hanzpo/spendy",
		Owner:         "hanzpo",
		Name:          "spendy",
		DefaultBranch: "main",
		DefaultHost:   tasks.HostMac,
		OpenPRs:       []projects.PR{{Number: 4, Title: "Fix payees", URL: "https://github.com/hanzpo/spendy/pull/4", State: "open", Checks: "passing"}},
	}); err != nil {
		t.Fatal(err)
	}

	fd := &fakeDurable{}
	bd := NewBoard(BoardDeps{
		Store:       ts,
		Durable:     fd,
		Projects:    svc,
		Verifier:    allowAllVerifier{},
		DefaultRoom: func() string { return "!room:hanzpo.com" },
	})

	req := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		r := httptest.NewRequest(method, path, &buf)
		r.Header.Set("authorization", "Bearer tok")
		if body != nil {
			r.Header.Set("content-type", "application/json")
		}
		w := httptest.NewRecorder()
		bd.ServeHTTP(w, r)
		return w
	}

	// List projects.
	w := req("GET", "/api/projects", nil)
	if w.Code != 200 {
		t.Fatalf("GET /api/projects: %d %s", w.Code, w.Body.String())
	}
	var list []projects.Project
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].FullName != "hanzpo/spendy" {
		t.Fatalf("unexpected projects list: %s", w.Body.String())
	}

	// Create backlog task attached to short repo name: inherits project's default_host (mac) and stays in backlog.
	w = req("POST", "/api/tasks", map[string]any{"goal": "fix payee dedupe", "repo": "spendy", "backlog": true})
	if w.Code != 201 {
		t.Fatalf("create backlog task: %d %s", w.Code, w.Body.String())
	}
	var created map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if created["status"] != tasks.Backlog || created["repo"] != "hanzpo/spendy" || created["host"] != tasks.HostMac {
		t.Fatalf("unexpected backlog task: %+v", created)
	}
	id := int64(created["id"].(float64))

	// Edit backlog task.
	w = req("POST", "/api/tasks/"+json.Number(string(rune('0'+id))).String()+"/edit", map[string]any{"goal": "fix payee dedupe on reload", "host": "ec2"})
	if w.Code != 200 {
		t.Fatalf("edit backlog task: %d %s", w.Code, w.Body.String())
	}
	var edited map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &edited)
	if edited["goal"] != "fix payee dedupe on reload" || edited["host"] != "ec2" {
		t.Fatalf("unexpected edited task: %+v", edited)
	}

	// Start backlog task -> transitions to queued.
	w = req("POST", "/api/tasks/"+json.Number(string(rune('0'+id))).String()+"/start", map[string]any{})
	if w.Code != 200 {
		t.Fatalf("start backlog task: %d %s", w.Code, w.Body.String())
	}
	var started map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &started)
	if started["status"] != tasks.Queued {
		t.Fatalf("expected queued after start, got %+v", started)
	}

	// Create a new repo with an initial backlog task in one shot.
	w = req("POST", "/api/projects", map[string]any{
		"name":        "newproj",
		"description": "Brand new repo",
		"private":     true,
		"goal":        "scaffold app",
		"backlog":     true,
	})
	if w.Code != 201 {
		t.Fatalf("create repo: %d %s", w.Code, w.Body.String())
	}
	var made struct {
		Project projects.Project `json:"project"`
		Task    map[string]any   `json:"task"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &made)
	if made.Project.FullName != "hanzpo/newproj" || made.Task["repo"] != "hanzpo/newproj" || made.Task["status"] != tasks.Backlog {
		t.Fatalf("unexpected created repo+task: %s", w.Body.String())
	}

	// Delete the backlog task.
	tid := int(made.Task["id"].(float64))
	w = req("POST", "/api/tasks/"+string(rune('0'+tid))+"/delete", map[string]any{})
	if w.Code != 200 {
		t.Fatalf("delete backlog task: %d %s", w.Code, w.Body.String())
	}

	// Merge PR on spendy.
	w = req("POST", "/api/projects/hanzpo/spendy/prs/4/merge", map[string]any{"method": "squash"})
	if w.Code != http.StatusOK {
		t.Fatalf("merge pr: %d %s", w.Code, w.Body.String())
	}

	// Optional ?q= and ?limit= query parameters filter without breaking default behavior.
	w = req("GET", "/api/projects?q=brand", nil)
	if w.Code != 200 {
		t.Fatalf("GET /api/projects?q=brand: %d %s", w.Code, w.Body.String())
	}
	var filtered []projects.Project
	if err := json.Unmarshal(w.Body.Bytes(), &filtered); err != nil || len(filtered) != 1 || filtered[0].Name != "newproj" {
		t.Fatalf("unexpected filtered projects: %s", w.Body.String())
	}
	w = req("GET", "/api/projects?limit=1", nil)
	if w.Code != 200 {
		t.Fatalf("GET /api/projects?limit=1: %d %s", w.Code, w.Body.String())
	}
	var limited []projects.Project
	if err := json.Unmarshal(w.Body.Bytes(), &limited); err != nil || len(limited) != 1 {
		t.Fatalf("unexpected limited projects: %s", w.Body.String())
	}
}
