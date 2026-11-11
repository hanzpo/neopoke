package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/fsm"
	"github.com/hanzpo/neopoke/apps/agent/internal/jobs"
	"github.com/hanzpo/neopoke/apps/agent/internal/push"
)

// importJobs takes postings the watcher passed into the tracker every minute, and tells
// the phone about new ones.
func (d *Daemon) importJobs(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		got, err := d.jobs.Import()
		if err != nil {
			log.Printf("[jobs] import: %v", err)
		}
		if len(got) > 0 && d.settings.Bool("jobs.notify") && len(got) <= 20 {
			for _, j := range got {
				go d.pusher.Notify(d.ctx, push.Message{Title: j.Company, Body: j.Title, Thread: "jobs", Data: map[string]any{"job": j.ID}})
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// handleJobs serves /api/jobs/...
func handleJobs(st *jobs.Store, filler *jobs.Filler, w http.ResponseWriter, r *http.Request, p func(int) string, send func(int, any)) error {
	decode := func(v any) bool {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 12<<20)).Decode(v); err != nil {
			send(400, map[string]string{"error": "bad json"})
			return false
		}
		return true
	}
	fail := func(err error) error {
		var mv fsm.ErrMove
		switch {
		case errors.Is(err, jobs.ErrNotFound):
			send(404, map[string]string{"error": err.Error()})
		case errors.As(err, &mv):
			send(409, map[string]string{"error": err.Error(), "stage": mv.From})
		default:
			send(400, map[string]string{"error": err.Error()})
		}
		return nil
	}
	post := r.Method == http.MethodPost
	switch {
	case p(2) == "" && !post:
		list, err := st.List()
		if err != nil {
			return err
		}
		send(200, map[string]any{"jobs": list, "stages": jobs.Stages, "moves": jobs.Pipeline.Moves})
	case p(2) == "" && post:
		var b struct{ URL, Company, Title, Location string }
		if !decode(&b) {
			return nil
		}
		j, made, err := st.Add(b.URL, strings.TrimSpace(b.Company), strings.TrimSpace(b.Title), strings.TrimSpace(b.Location))
		if err != nil {
			return fail(err)
		}
		send(200, map[string]any{"job": j, "new": made})
	case p(2) == "profile" && !post:
		prof, err := st.Profile()
		if err != nil {
			return err
		}
		accounts, _ := st.Accounts()
		send(200, map[string]any{"profile": prof.Public(), "accounts": accounts})
	case p(2) == "profile" && post:
		var prof jobs.Profile
		if !decode(&prof) {
			return nil
		}
		saved, err := st.SaveProfile(prof)
		if err != nil {
			return fail(err)
		}
		send(200, map[string]any{"profile": saved.Public()})
	default:
		id, ok := pathID(p(2))
		if !ok {
			send(404, map[string]string{"error": "not found"})
			return nil
		}
		switch {
		case p(3) == "" && !post:
			j, err := st.Get(id)
			if err != nil {
				return fail(err)
			}
			h, _ := st.History(id)
			send(200, map[string]any{"job": j, "history": h})
		case p(3) == "" && post:
			var e jobs.Edit
			if !decode(&e) {
				return nil
			}
			j, err := st.Edit(id, e)
			if err != nil {
				return fail(err)
			}
			send(200, map[string]any{"job": j})
		case p(3) == "stage" && post:
			var b struct{ Stage, Note string }
			if !decode(&b) {
				return nil
			}
			if b.Stage == jobs.Filling {
				return fail(fmt.Errorf("start a fill with /fill"))
			}
			j, err := st.Move(id, b.Stage, b.Note, nil)
			if err != nil {
				return fail(err)
			}
			send(200, map[string]any{"job": j})
		case p(3) == "fill" && post:
			if filler == nil {
				return fail(errors.New("no browser to fill in"))
			}
			j, err := filler.Start(id)
			if err != nil {
				return fail(err)
			}
			send(200, map[string]any{"job": j})
		default:
			send(404, map[string]string{"error": "not found"})
		}
	}
	return nil
}
