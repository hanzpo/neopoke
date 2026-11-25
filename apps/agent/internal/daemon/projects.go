package daemon

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/projects"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// handleProjects serves /api/projects (board) and /projects (loopback API).
// base is the first path index after "projects" (2 on the board, 1 on the loopback API).
func handleProjects(
	svc *projects.Service,
	createTask func(ctx context.Context, b map[string]any) (int, map[string]any, error),
	read func(*http.Request) (map[string]any, error),
	r *http.Request,
	parts []string,
	base int,
	send func(int, any),
) error {
	seg := func(offset int) string {
		i := base + offset
		if i < len(parts) {
			s, err := urlPathUnescape(parts[i])
			if err != nil {
				return parts[i]
			}
			return s
		}
		return ""
	}
	rem := len(parts) - base
	ctx := r.Context()

	if rem == 0 {
		if r.Method == http.MethodGet {
			list := svc.Store.List()
			if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" {
				ql := strings.ToLower(q)
				filtered := make([]*projects.Project, 0, len(list))
				for _, p := range list {
					if strings.Contains(strings.ToLower(p.FullName), ql) ||
						strings.Contains(strings.ToLower(p.Name), ql) ||
						strings.Contains(strings.ToLower(p.Description), ql) {
						filtered = append(filtered, p)
					}
				}
				list = filtered
			}
			if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
				if lim, err := strconv.Atoi(rawLim); err == nil && lim > 0 && lim < len(list) {
					list = list[:lim]
				}
			}
			send(200, list)
			return nil
		}
		if r.Method == http.MethodPost {
			b, err := read(r)
			if err != nil {
				return err
			}
			name := strings.TrimSpace(optStr(b, "name"))
			if name == "" {
				send(400, map[string]string{"error": "name required"})
				return nil
			}
			private := true
			if v, ok := b["private"].(bool); ok {
				private = v
			}
			pin := true
			if v, ok := b["pinned"].(bool); ok {
				pin = v
			}
			defHost := ""
			if h := optStr(b, "default_host"); h != "" {
				if !tasks.IsHost(h) {
					send(400, map[string]string{"error": "unknown host"})
					return nil
				}
				defHost = h
			}
			p, err := svc.CreateRepo(ctx, projects.CreateRepoOptions{
				Name:        name,
				Description: optStr(b, "description"),
				Private:     private,
				Pin:         pin,
				DefaultHost: defHost,
			})
			if err != nil {
				send(400, map[string]string{"error": err.Error()})
				return nil
			}
			out := map[string]any{"project": p}
			if goal := strings.TrimSpace(optStr(b, "goal")); goal != "" && createTask != nil {
				tb := map[string]any{
					"goal":          goal,
					"kind":          tasks.Durable,
					"repo":          p.FullName,
					"host":          optStr(b, "host"),
					"agent":         optStr(b, "agent"),
					"backlog":       b["backlog"] == true,
					"main_checkout": b["main_checkout"] == true,
				}
				if b["roomId"] != nil {
					tb["roomId"] = b["roomId"]
				}
				st, taskOut, err := createTask(ctx, tb)
				if err != nil {
					send(500, map[string]string{"error": err.Error()})
					return nil
				}
				if st >= 400 {
					out["task_error"] = taskOut["error"]
				} else {
					out["task"] = taskOut
				}
			}
			send(201, out)
			return nil
		}
		send(405, map[string]string{"error": "method not allowed"})
		return nil
	}

	if rem == 1 && seg(0) == "sync" && r.Method == http.MethodPost {
		list, err := svc.Sync(ctx)
		if err != nil {
			send(502, map[string]string{"error": err.Error()})
			return nil
		}
		send(200, list)
		return nil
	}

	// Routes with repo slug: /projects/<owner>/<name>/...
	if rem < 2 {
		send(404, map[string]string{"error": "not found"})
		return nil
	}
	fullName := seg(0) + "/" + seg(1)
	if rem == 2 {
		if r.Method == http.MethodGet {
			p := svc.Store.Get(fullName)
			if p == nil {
				send(404, map[string]string{"error": "not found"})
				return nil
			}
			send(200, p)
			return nil
		}
		if r.Method == http.MethodPost {
			b, err := read(r)
			if err != nil {
				return err
			}
			var pinned *bool
			if v, ok := b["pinned"].(bool); ok {
				pinned = &v
			}
			var defHost *string
			if v, ok := b["default_host"].(string); ok {
				if v != "" && !tasks.IsHost(v) {
					send(400, map[string]string{"error": "unknown host"})
					return nil
				}
				defHost = &v
			}
			var defAgent *string
			if v, ok := b["default_agent"].(string); ok {
				if v != "" {
					if err := tasks.CheckAgent(v); err != nil {
						send(400, map[string]string{"error": err.Error()})
						return nil
					}
				}
				defAgent = &v
			}
			p, err := svc.Store.UpdatePrefs(fullName, pinned, defHost, defAgent)
			if err != nil {
				send(404, map[string]string{"error": err.Error()})
				return nil
			}
			send(200, p)
			return nil
		}
		send(405, map[string]string{"error": "method not allowed"})
		return nil
	}

	if rem == 3 && seg(2) == "refresh" && r.Method == http.MethodPost {
		p, err := svc.RefreshRepo(ctx, fullName)
		if err != nil {
			send(502, map[string]string{"error": err.Error()})
			return nil
		}
		send(200, p)
		return nil
	}

	if rem == 5 && seg(2) == "prs" && r.Method == http.MethodPost {
		num, err := strconv.Atoi(seg(3))
		if err != nil || num <= 0 {
			send(400, map[string]string{"error": "invalid PR number"})
			return nil
		}
		switch seg(4) {
		case "merge":
			b, err := read(r)
			if err != nil {
				return err
			}
			p, err := svc.MergePR(ctx, fullName, num, optStr(b, "method"))
			if err != nil {
				send(502, map[string]string{"error": err.Error()})
				return nil
			}
			send(200, map[string]any{"ok": true, "project": p})
			return nil
		case "close":
			p, err := svc.ClosePR(ctx, fullName, num)
			if err != nil {
				send(502, map[string]string{"error": err.Error()})
				return nil
			}
			send(200, map[string]any{"ok": true, "project": p})
			return nil
		}
	}

	send(404, map[string]string{"error": "not found"})
	return nil
}

// resolveRepoOptions normalizes repo (accepting short name or owner/name) and fills
// host/agent defaults from the project when the caller omitted them.
func resolveRepoOptions(svc *projects.Service, b map[string]any) (repo, host, agent string) {
	repo = strings.TrimSpace(optStr(b, "repo"))
	host = hostOf(b)
	if a, ok := b["agent"].(string); ok {
		agent = a
	}
	if repo != "" && svc != nil {
		if p := svc.Store.Get(repo); p != nil {
			repo = p.FullName
			if host == "" && p.DefaultHost != "" {
				host = p.DefaultHost
			}
			if agent == "" && p.DefaultAgent != "" {
				agent = p.DefaultAgent
			}
		} else if !strings.Contains(repo, "/") {
			repo = svc.Owner + "/" + repo
		}
	}
	return repo, host, agent
}
