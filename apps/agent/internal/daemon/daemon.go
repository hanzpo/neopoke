// Package daemon bridges Matrix and pi (with the neopoke router).
//
// Each Matrix room gets its own pi RPC session, so conversations stay separate.
// The bot only acts on messages from configured owners. Encrypted rooms are
// skipped with a one-time notice, because this client has no E2EE.
package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/artifacts"
	"github.com/hanzpo/neopoke/apps/agent/internal/cdp"
	"github.com/hanzpo/neopoke/apps/agent/internal/channels"
	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/devices"
	"github.com/hanzpo/neopoke/apps/agent/internal/google"
	"github.com/hanzpo/neopoke/apps/agent/internal/googleid"
	"github.com/hanzpo/neopoke/apps/agent/internal/history"
	"github.com/hanzpo/neopoke/apps/agent/internal/incidents"
	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
	"github.com/hanzpo/neopoke/apps/agent/internal/jobs"
	"github.com/hanzpo/neopoke/apps/agent/internal/matrix"
	"github.com/hanzpo/neopoke/apps/agent/internal/media"
	"github.com/hanzpo/neopoke/apps/agent/internal/memory"
	"github.com/hanzpo/neopoke/apps/agent/internal/models"
	"github.com/hanzpo/neopoke/apps/agent/internal/notices"
	"github.com/hanzpo/neopoke/apps/agent/internal/owner"
	"github.com/hanzpo/neopoke/apps/agent/internal/paths"
	"github.com/hanzpo/neopoke/apps/agent/internal/pirpc"
	"github.com/hanzpo/neopoke/apps/agent/internal/projects"
	"github.com/hanzpo/neopoke/apps/agent/internal/push"
	"github.com/hanzpo/neopoke/apps/agent/internal/scheduler"
	"github.com/hanzpo/neopoke/apps/agent/internal/session"
	"github.com/hanzpo/neopoke/apps/agent/internal/settings"
	"github.com/hanzpo/neopoke/apps/agent/internal/sites"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
	"github.com/hanzpo/neopoke/apps/agent/internal/tz"
	"github.com/hanzpo/neopoke/apps/agent/internal/usage"
	"github.com/hanzpo/neopoke/apps/agent/internal/vault"
)

// room is one Matrix room's conversation.
type room struct {
	mu   sync.Mutex
	pi   *pirpc.Pi
	busy bool
	// queue holds messages not handled yet.
	queue           []*matrix.RoomMessage
	warnedEncrypted bool
	// recent is a compact transcript of the current thread, for the session policy.
	recent       []session.Turn
	lastActivity time.Time
	// thread is the id of the current pi session, for the history store.
	thread string
	// turn is neo's answer in progress; follow-ups are steered into it.
	turn *pirpc.Turn
	// joined are the follow-ups that joined turn, for memory.
	joined []string
	// carry: the manager session is new and has not seen the earlier conversation yet.
	carry bool
	// shown are the facts already injected into the current manager session.
	shown map[int64]bool
}

// relayBriefly is how neo should relay a finished task: the gist, with the full report one tap away.
func relayBriefly() string {
	return "Relay this to " + owner.Name() + " in your own words, briefly: one or two short sentences (under 40 words) on the outcome and anything they must decide. No lists, headings or details; a link to the full report is added after your message, so don't repeat it. If the agent is awaiting instructions, end by asking what's next."
}

// transport is how chat reaches the owner: a Matrix homeserver, or nothing on a cell.
type transport interface {
	OnMessage(matrix.MessageHandler)
	OnInvite(matrix.InviteHandler)
	Whoami(context.Context) (string, error)
	JoinRoom(context.Context, string) (string, error)
	CreateRoom(context.Context, matrix.CreateRoomOptions) (string, error)
	SendText(context.Context, string, string) (string, error)
	SendMedia(context.Context, string, []byte, matrix.MediaOptions) (string, error)
	Download(context.Context, string, int64) ([]byte, error)
	SetTyping(context.Context, string, bool)
	MarkRead(context.Context, string, string)
	Stop()
	Resume(string)
	OnSince(func(string))
	Start(context.Context)
}

// Daemon is the running bridge.
type Daemon struct {
	cfg      *matrix.Config
	mx       transport
	sqlDB    *sql.DB
	jev      *jev.Client
	decide   *jev.DecisionLog
	store    *tasks.Store
	media    *media.Store
	runner   *tasks.Runner
	durable  *tasks.DurableTasks
	usage    *usage.Service
	memory   *memory.Service
	history  *history.Service
	settings *settings.Store
	sched    *scheduler.Scheduler
	google   *google.Auth
	gmail    *google.Gmail
	calendar *google.Calendar
	notes    *vault.Vault
	browsers *Browsers
	jobs     *jobs.Store
	filler   *jobs.Filler
	projects *projects.Service
	// dismissOnce adds email_triage.dismissed_at the first time Today needs it.
	dismissOnce sync.Once
	sites       *sites.Login
	channels    *channels.Store
	pusher      *push.Pusher
	// notices the scheduler posted that the manager has not been shown yet.
	notices *notices.Queue
	// incidents turns every real error into a fix task.
	incidents *incidents.Service
	// crashed is the log tail of a previous run that did not shut down cleanly.
	crashed string

	mu    sync.Mutex
	rooms map[string]*room
	// order is the rooms in the order they were first seen (notifyRoom's fallback).
	order   []string
	devices *devices.Store
	// stopping is set once Shutdown starts: task callbacks no longer relay anything.
	stopping atomic.Bool

	apiPort  int
	apiURL   string
	apiToken string

	orphanNotices []struct{ room, text string }
	titling       sync.Mutex
	ciMu          sync.Mutex
	lastFailedCI  struct {
		runID int64
		sha   string
	}

	ctx    context.Context
	cancel context.CancelFunc
	// closer holds the listeners to close on shutdown (guarded by mu).
	closer []func()
}

// Files the manager and workers are started with.
var (
	personaFile      = filepath.Join(paths.Agent(), "prompts", "neo.md")
	workerFile       = filepath.Join(paths.Agent(), "prompts", "worker.md")
	managerToolsFile = filepath.Join(paths.Agent(), "src", "manager", "tools.ts")
	workerToolsFile  = filepath.Join(paths.Agent(), "src", "worker", "tools.ts")
)

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// New opens the stores and wires the services.
func New(cfg *matrix.Config) (*Daemon, error) {
	d := &Daemon{cfg: cfg, rooms: map[string]*room{}, jev: jev.New(), decide: jev.NewDecisionLog(jev.DefaultLogPath()), notices: notices.NewDefault()}
	d.ctx, d.cancel = context.WithCancel(context.Background())
	if cfg.Local {
		d.mx = matrix.NewLocal("@neo:local")
	} else {
		d.mx = matrix.New(cfg.Matrix)
	}
	if err := os.MkdirAll(cfg.Workspace, 0o755); err != nil {
		return nil, err
	}
	d.media = media.New(cfg.Workspace)
	sqlDB, err := db.Open(filepath.Join(filepath.Dir(cfg.Workspace), "neopoke.db"))
	if err != nil {
		return nil, err
	}
	d.sqlDB = sqlDB
	if d.channels, err = channels.New(sqlDB); err != nil {
		return nil, err
	}
	if d.store, err = tasks.NewStore(sqlDB); err != nil {
		return nil, err
	}
	if d.settings, err = settings.New(sqlDB); err == nil {
		settingsStore.Store(d.settings)
	}
	if err != nil {
		return nil, err
	}
	d.pusher = push.NewPusher(senderOrNil(push.Load(cfg.Home)), func() push.Devices {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.devices == nil {
			return nil
		}
		return d.devices
	})
	secrets := filepath.Join(cfg.Home, "secrets")
	d.google = google.NewAuth(secrets, google.Options{})
	d.gmail = google.NewGmail(d.google)
	d.calendar = google.NewCalendar(d.google)
	d.sites = sites.New(sites.Options{
		SecretsDir: secrets,
		Settings:   d.settings,
		Sidecar:    getenv("NEOPOKE_BROWSER_URL", "http://127.0.0.1:7332"),
		Notify:     func(t string) error { return d.notifyRoom(t) },
		CodeLink:   BoardURL + "/?view=logins",
	})
	memStore, err := memory.NewStore(sqlDB)
	if err != nil {
		return nil, err
	}
	d.memory = memory.NewService(memStore, memory.Options{Jev: d.jev, Log: d.decide})
	histStore, err := history.NewStore(sqlDB)
	if err != nil {
		return nil, err
	}
	d.history = history.NewService(histStore, d.jev, d.decide)
	if d.google.Configured() {
		log.Printf("[neopoke] google: connected (%d scopes)", len(d.google.Scopes()))
	} else {
		log.Printf("[neopoke] google: not connected")
	}
	log.Printf("[neopoke] memory: %d live fact(s), history: %d turn(s)", d.memory.Store.Count(), histStore.Count())

	for _, t := range d.store.List("", true) {
		// Only ephemeral workers die with the daemon; durable tasks live in Rex and are re-adopted.
		if t.Kind != tasks.Ephemeral || (t.Status != tasks.Running && t.Status != tasks.Blocked) {
			continue
		}
		waiting := ""
		if t.Status == tasks.Blocked {
			waiting = " while waiting on you"
		}
		d.orphanNotices = append(d.orphanNotices, struct{ room, text string }{t.RoomID,
			fmt.Sprintf("Task #%d (\"%s\") was interrupted by a restart%s; ask again if you still want it.", t.ID, tasks.SliceUTF16(t.Goal, 80), waiting)})
	}
	if n := d.store.FailOrphans("daemon restarted"); n > 0 {
		log.Printf("[neopoke] marked %d orphaned task(s) failed", n)
	}

	workerEnv := map[string]string{
		"NEOPOKE_BROWSER_URL": getenv("NEOPOKE_BROWSER_URL", "http://127.0.0.1:7332"),
		"NEOPOKE_ROLE":        "worker",
		"NEOPOKE_OWNER_NAME":  owner.Name(),
	}
	workerUser := os.Getenv("NEOPOKE_WORKER_USER")
	if workerUser != "" {
		workerEnv["HOME"] = getenv("NEOPOKE_WORKER_HOME", "/home/"+workerUser)
		if v := os.Getenv("PI_CODING_AGENT_DIR"); v != "" {
			workerEnv["PI_CODING_AGENT_DIR"] = v
		}
	}
	d.runner = tasks.NewRunner(d.store, tasks.RunnerOptions{
		Workspace:        cfg.Workspace,
		WorkerPromptFile: workerFile,
		WorkerExtensions: []string{workerToolsFile},
		WorkerModel:      func() string { return modelFor("ephemeral") },
		WorkerUser:       workerUser,
		Audit:            d.audit,
		WorkerEnv:        workerEnv,
		MaxConcurrent:    func() int { return d.settings.Int("workers.max_concurrent") },
		OnFinished:       func(t *tasks.Task) { go d.onTaskFinished(t) },
		OnBlocked:        func(t *tasks.Task, q string) { go d.onTaskBlocked(t, q) },
	})
	schedStore, err := scheduler.NewStore(sqlDB)
	if err != nil {
		return nil, err
	}
	d.sched = scheduler.New(schedStore, d.store, d.runner, getenv("NEOPOKE_SCRIPTS_DIR", filepath.Join(filepath.Dir(cfg.Workspace), "scripts")),
		func(j *scheduler.Job, e string) {
			d.relayToManager(d.errorsRoom(), fmt.Sprintf("[system] Scheduled job \"%s\" failed: %s\n\nIf it is still failing in 10 minutes, a fix task opens on its own and "+owner.Name()+" is told; don't start one yourself.", j.Name, e), nil, 0)
		})
	d.usage = usage.New(cfg.Home)
	hosts := tasks.HostConfigs(os.LookupEnv, func() int { return d.apiPort })
	projStore, err := projects.NewStore(sqlDB)
	if err != nil {
		return nil, err
	}
	d.projects = projects.NewService(projects.Options{
		Store: projStore,
		Owner: os.Getenv("NEOPOKE_GITHUB_OWNER"),
		Hosts: hosts,
	})
	d.durable = tasks.NewDurableTasks(tasks.DurableOptions{
		Store:      d.store,
		Hosts:      hosts,
		Jev:        d.jev,
		Log:        d.decide,
		OnFinished: func(t *tasks.Task) { go d.onTaskFinished(t) },
		OnBlocked:  func(t *tasks.Task, q string) { go d.onTaskBlocked(t, q) },
		Model:      func(agent string) string { return d.settings.String("durable.model." + agent) },
		OnUsage:    d.usage.Report,
		DefaultBranch: func(repo string) string {
			if p := d.projects.Store.Get(repo); p != nil && p.DefaultBranch != "" {
				return p.DefaultBranch
			}
			return "main"
		},
		OnRepoCloned: func(repo, host string) { d.projects.Store.MarkHost(repo, host) },
		Picture: func(id string) ([]byte, string, bool) {
			m := d.media.Read(id)
			if m == nil {
				return nil, "", false
			}
			return m.Data, d.media.Path(id), true
		},
		// A queued task whose host refuses neopoke (a key the Mac no longer accepts) never
		// starts by retrying: tell Hanz once, per distinct cause.
		OnHostLost: func(t *tasks.Task, note string) {
			why := tasks.HostLostHint(note)
			tail := " — and retrying won't fix it"
			if why != "" {
				tail = " — " + why + ", and retrying won't fix it"
			}
			go d.postNotice(t.RoomID, fmt.Sprintf("(task note) Task #%d is waiting to run on its host: %s%s. The task stays queued and will start on its own once the host lets neopoke in.", t.ID, note, tail), "durable host")
		},
	})
	if d.incidents, err = incidents.New(sqlDB, incidents.Options{
		Store:   d.store,
		Open:    d.openFixTask,
		Message: func(id int64, text string) error { _, err := d.durable.Message(id, text, nil); return err },
		Notify:  func(text string) { d.notifyErrors(text) },
		Paused:  func() bool { return cfg.Local || d.deploying() },
	}); err != nil {
		return nil, err
	}
	d.crashed = lastRunCrashed(cfg.Home)
	return d, nil
}

// report hands an error to the incident tracker.
func (d *Daemon) report(key, summary, detail string, threshold int, window time.Duration) {
	d.incidents.Report(incidents.Report{Key: key, Summary: summary, Detail: detail, Threshold: threshold, Window: window})
}

// reportCause is report for an error that shares a cause with others (see incidents.Signature).
func (d *Daemon) reportCause(key, summary, detail, cause string) {
	d.incidents.Report(incidents.Report{Key: key, Summary: summary, Detail: detail, Cause: cause})
}

// errorsRoom is the Errors channel's room, so errors and their fix tasks stay out of
// the channels Hanz talks in; before it exists, the notify room.
func (d *Daemon) errorsRoom() string {
	if room := d.settings.String("errors.room"); room != "" {
		return room
	}
	if room := d.settings.String("notify.room"); room != "" {
		return room
	}
	return d.boardRoom()
}

// notifyErrors posts a notice to the Errors channel.
func (d *Daemon) notifyErrors(text string) error {
	if room := d.errorsRoom(); room != "" {
		return d.postNotice(room, text, "daemon")
	}
	return d.notifyRoom(text)
}

// openFixTask starts a durable task on the box to fix an incident, in the Errors
// channel, where its progress and questions then go.
func (d *Daemon) openFixTask(goal, title string) (*tasks.Task, error) {
	room := d.errorsRoom()
	if room == "" {
		return nil, fmt.Errorf("no room to report to yet")
	}
	cwd := getenv("NEOPOKE_AUTOFIX_CWD", filepath.Join(getenv("NEOPOKE_DURABLE_EC2_ROOT", "/home/ubuntu/projects"), "neopoke"))
	t, err := d.store.Create(room, goal, "", tasks.CreateOptions{Kind: tasks.Durable, Host: tasks.HostEC2, Cwd: cwd, Agent: defaultAgent(d.settings)})
	if err != nil {
		return nil, err
	}
	d.store.SetTitle(t.ID, title, false)
	d.durable.Pump()
	return d.store.Get(t.ID), nil
}

// deploying is true while deploy.sh runs (its marker is fresh): errors then are the
// restart itself, not something to fix.
func (d *Daemon) deploying() bool {
	st, err := os.Stat(filepath.Join(d.cfg.Home, ".deploying"))
	return err == nil && time.Since(st.ModTime()) < 15*time.Minute
}

// lastRunCrashed checks the run marker: present at boot means the last run never
// reached Shutdown. Returns that run's log tail, or "" after a clean exit or first boot.
func lastRunCrashed(home string) string {
	marker := filepath.Join(home, ".running")
	_, err := os.Stat(marker)
	os.WriteFile(marker, []byte(strconv.Itoa(os.Getpid())), 0o600)
	if err != nil {
		return ""
	}
	tail := logTail(filepath.Join(home, "daemon.log"), 60)
	if tail == "" {
		tail = "(daemon.log is empty)"
	}
	return tail
}

func logTail(path string, lines int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if len(b) > 64*1024 {
		b = b[len(b)-64*1024:]
	}
	all := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return strings.Join(all, "\n")
}

// senderOrNil keeps a nil *Apns from becoming a non-nil interface.
func senderOrNil(a *push.Apns) push.Sender {
	if a == nil {
		return nil
	}
	return a
}

// settingsStore lets modelFor, which has no daemon, read the model settings.
var settingsStore atomic.Pointer[settings.Store]

// modelFor is the model for a role: the model.<role> setting when set, else models.yaml.
func modelFor(role string) string {
	if st := settingsStore.Load(); st != nil {
		if m := strings.TrimSpace(st.String("model." + role)); m != "" {
			return m
		}
	}
	m, err := models.For(role)
	if err != nil {
		log.Printf("[neopoke] models.yaml: %v", err)
	}
	return m
}

// pushChat pushes something posted into a channel to the phone, unless that channel is muted.
func (d *Daemon) pushChat(roomID, text string) {
	ch, _ := d.channels.Get(roomID)
	if ch == nil || ch.Muted != 0 {
		return
	}
	main := ch.Kind == "main"
	title, thread := ch.Name, "chat-"+ch.Kind
	if main {
		title, thread = "neo", "chat"
	}
	go d.pusher.Notify(d.ctx, push.Message{Title: title, Body: text, Thread: thread, Data: map[string]any{"chat": true, "room": roomID}})
}

// postNotice posts a notice into a room and records it: Matrix, history, and the manager's next turn.
func (d *Daemon) postNotice(roomID, text, source string) error {
	if source == "" {
		source = "notice"
	}
	if _, err := d.mx.SendText(d.ctx, roomID, text); err != nil {
		return err
	}
	d.pushChat(roomID, text)
	d.history.Store.Add(roomID, d.threadOf(roomID), "system", "["+source+"] "+text, 0, nil)
	d.notices.Push(roomID, text)
	return nil
}

// threadOf is the room's current thread, or "system" for a room never spoken in.
func (d *Daemon) threadOf(roomID string) string {
	d.mu.Lock()
	r := d.rooms[roomID]
	d.mu.Unlock()
	if r == nil {
		return "system"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.thread
}

// notifyRoom posts a notice to the notify room (setting) or, failing that, the first room we know.
func (d *Daemon) notifyRoom(text string) error {
	roomID := d.notifyRoomID()
	if roomID == "" {
		return nil
	}
	return d.postNotice(roomID, text, "daemon")
}

func (d *Daemon) notifyRoomID() string {
	if roomID := d.settings.String("notify.room"); roomID != "" {
		return roomID
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.order) > 0 {
		return d.order[0]
	}
	return ""
}

var auditMu sync.Mutex

// audit appends to the action log at $NEOPOKE_HOME/audit.jsonl: manager API mutations and worker tool calls.
func (d *Daemon) audit(entry map[string]any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(entry); err != nil {
		log.Printf("[neopoke] audit write failed %v", err)
		return
	}
	b := bytes.TrimSpace(buf.Bytes())
	line := `{"ts":"` + db.Now() + `"`
	if len(b) > 2 {
		line += "," + string(b[1:])
	} else {
		line += "}"
	}
	auditMu.Lock()
	defer auditMu.Unlock()
	f, err := os.OpenFile(filepath.Join(d.cfg.Home, "audit.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		log.Printf("[neopoke] audit write failed %v", err)
		return
	}
	defer f.Close()
	f.WriteString(line + "\n")
}

// startBoard serves the agents board API (loopback; published to the tailnet by
// `tailscale serve`). Off unless NEOPOKE_BOARD_EMAILS lists who may sign in.
func (d *Daemon) startBoard() error {
	var emails []string
	for _, e := range strings.Split(os.Getenv("NEOPOKE_BOARD_EMAILS"), ",") {
		if e = strings.TrimSpace(e); e != "" {
			emails = append(emails, e)
		}
	}
	if len(emails) == 0 {
		log.Printf("[board] off (NEOPOKE_BOARD_EMAILS not set)")
		return nil
	}
	clientID := getenv("NEOPOKE_BOARD_CLIENT_ID", "108010140874-eq3vc8tnjp06csv2d7gf7dmlssmrum07.apps.googleusercontent.com")
	devs, err := devices.New(d.sqlDB)
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.devices = devs
	d.mu.Unlock()
	d.browsers = NewBrowsers(cdp.New(getenv("NEOPOKE_CHROME_URL", "http://127.0.0.1:9222")))
	if d.jobs, err = jobs.Open(d.sqlDB); err != nil {
		return err
	}
	d.jobs.Unstick()
	d.browsers.Jobs = d.jobs.Tabs
	d.browsers.LoadOpened(filepath.Join(d.cfg.Home, "board-tabs.json"))
	d.filler = &jobs.Filler{Store: d.jobs, Chrome: d.browsers.Chrome, Tabs: d.browsers, Jev: jobs.JevFromEnv()}
	go d.importJobs(d.ctx)
	canvas, err := NewCanvas(d.sqlDB)
	if err != nil {
		return err
	}
	notes := d.notes
	port, _ := strconv.Atoi(getenv("NEOPOKE_BOARD_PORT", "7340"))
	bound, closeFn, err := StartBoard(BoardDeps{
		Ctx:     d.ctx,
		Store:   d.store,
		Runner:  d.runner,
		Durable: d.durable,
		Verifier: googleid.Either{
			Hanzpo: googleid.NewHanzpo(strings.Split(getenv("NEOPOKE_BOARD_HOSTS", "hq.hanzpo.com"), ","), emails),
			Google: googleid.New(clientID, emails),
		},
		Usage:        d.usage,
		Devices:      devs,
		Chat:         &boardChat{d},
		ChooseKind:   d.chooseKind,
		DefaultAgent: func() string { return defaultAgent(d.settings) },
		Offered:      func() []string { return offeredAgents(d.settings) },
		Settings:     d.settings,
		Pictures:     d.media,
		Logins:       d.sites,
		DefaultRoom:  d.boardRoom,
		Audit:        d.audit,
		Origins:      strings.Split(getenv("NEOPOKE_BOARD_ORIGINS", "https://hq.hanzpo.com,http://localhost:5173"), ","),
		Vault:        notes,
		Canvas:       canvas,
		Browsers:     d.browsers,
		Reader:       NewReader(getenv("NEOPOKE_MINIFLUX_URL", "http://127.0.0.1:8081"), getenv("NEOPOKE_MINIFLUX_ENV", filepath.Join(d.cfg.Home, "secrets", "miniflux.env"))),
		Jobs:         d.jobs,
		Filler:       d.filler,
		Projects:     d.projects,
		Today:        todaySources{d},
	}, port)
	if err != nil {
		return err
	}
	d.addCloser(closeFn)
	log.Printf("[board] api on 127.0.0.1:%d", bound)
	return nil
}

// boardChat is the board's view of neo's conversations.
type boardChat struct{ d *Daemon }

// chatPage is how many turns the apps get per request.
const chatPage = 50

func (c *boardChat) Turns(roomArg string, before int64) ChatView {
	roomID := c.d.channelRoom(roomArg)
	v := ChatView{Busy: c.d.busy(roomID), Turns: []ChatTurn{}}
	if roomID == "" {
		return v
	}
	v.Room = &roomID
	// One extra turn says whether there is an older page.
	turns := c.d.history.Store.ChatTurnsBefore(roomID, before, chatPage+1)
	if len(turns) > chatPage {
		turns, v.More = turns[1:], true
	}
	for _, t := range turns {
		v.Turns = append(v.Turns, chatTurn(t))
	}
	return v
}

func chatTurn(t *history.Turn) ChatTurn {
	ct := ChatTurn{ID: t.ID, Role: t.Role, Text: t.Text, TS: t.TS}
	if t.Media != nil && *t.Media != "" {
		var ids []string
		if json.Unmarshal([]byte(*t.Media), &ids) == nil {
			ct.Images = nonNil(ids)
		}
	}
	return ct
}

func (c *boardChat) Send(text, roomArg string, images [][]byte) error {
	return c.d.boardMessage(text, c.d.channelRoom(roomArg), images)
}

func (c *boardChat) Media(id string) *media.Image { return c.d.media.Read(id) }

func (c *boardChat) Channels() []ChannelView {
	list, err := c.d.channels.List()
	if err != nil {
		log.Printf("[channels] %v", err)
	}
	out := []ChannelView{}
	for _, ch := range list {
		v := ChannelView{ID: ch.RoomID, Name: ch.Name, Kind: ch.Kind, Muted: ch.Muted != 0, Busy: c.d.busy(ch.RoomID)}
		if last := c.d.history.Store.ChatTurns(ch.RoomID, 1); len(last) > 0 {
			l := last[0]
			text := tasks.SliceUTF16(l.Text, 200)
			if text == "" && l.Media != nil {
				text = "Picture"
			}
			v.Last = &ChannelLast{Role: l.Role, Text: text, TS: l.TS}
		}
		out = append(out, v)
	}
	return out
}

func (c *boardChat) Mute(roomID string, muted bool) bool {
	ok, err := c.d.channels.SetMuted(roomID, muted)
	return err == nil && ok
}

// titleTasks gives untitled tasks a short title for their cards (and long prompts a
// one-line summary), a few at a time,
// newest first: a short prompt as it is, a durable task's own title once it has one,
// otherwise the cheap `title` model. Also backfills older tasks.
func (d *Daemon) titleTasks() {
	if !d.titling.TryLock() {
		return
	}
	defer d.titling.Unlock()
	for _, t := range d.store.Untitled(10) {
		goal, _ := media.SplitPictures(t.Goal)
		if short := tasks.PromptAsTitle(goal); short != "" {
			d.store.SetTitle(t.ID, short, true)
			continue
		}
		if t.Kind == tasks.Durable {
			d.durable.RefreshTitle(t.ID)
			if nt := d.store.Get(t.ID); nt != nil && nt.Title != nil {
				continue
			}
		}
		if title := tasks.GenerateTitle("", goal, modelFor("title"), 0); title != "" {
			d.store.SetTitle(t.ID, title, true)
		}
	}
	// A long prompt also gets a one-line summary, the panel's subtitle.
	for _, t := range d.store.Unsummarized(10) {
		goal, _ := media.SplitPictures(t.Goal)
		if len(goal) <= tasks.SummaryOver {
			// Only its picture markers made it long; an empty summary stops the retries.
			d.store.SetSummary(t.ID, "")
			continue
		}
		if s := tasks.GenerateSummary("", goal, modelFor("title"), 0); s != "" {
			d.store.SetSummary(t.ID, s)
		}
	}
}

// boardRoom is the main channel: neo's own conversation, which the apps open on.
func (d *Daemon) boardRoom() string {
	if ch, _ := d.channels.ByKind("main"); ch != nil && ch.RoomID != "" {
		return ch.RoomID
	}
	if r := os.Getenv("NEOPOKE_BOARD_ROOM"); r != "" {
		return r
	}
	return d.history.Store.LatestUserRoom()
}

// channelRoom is a room the apps asked for, if it is a channel; otherwise the main
// one. Never an arbitrary room, so the board can't post anywhere the bot happens to be.
func (d *Daemon) channelRoom(roomID string) string {
	if roomID != "" {
		if ch, _ := d.channels.Get(roomID); ch != nil {
			return roomID
		}
	}
	return d.boardRoom()
}

func (d *Daemon) busy(roomID string) bool {
	if roomID == "" {
		return false
	}
	d.mu.Lock()
	r := d.rooms[roomID]
	d.mu.Unlock()
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.busy || len(r.queue) > 0
}

// boardMessage is a message typed on the board: same room, thread, memory and queue
// as Matrix. It is mirrored into Matrix first so the room stays the complete record.
func (d *Daemon) boardMessage(text, roomID string, raw [][]byte) error {
	if roomID == "" {
		return fmt.Errorf("no chat room yet")
	}
	var images []*media.Image
	for _, b := range raw {
		img, err := d.media.Save(b, 0)
		if err != nil {
			return err
		}
		images = append(images, img)
	}
	for _, img := range images {
		d.mx.SendMedia(d.ctx, roomID, img.Data, matrix.MediaOptions{Name: img.ID, Mime: img.Mime, Caption: "[from the board]"})
	}
	if text != "" {
		d.mx.SendText(d.ctx, roomID, "[from the board] "+text)
	}
	sender := ""
	if len(d.cfg.Owners) > 0 {
		sender = d.cfg.Owners[0]
	}
	d.enqueue(roomID, &matrix.RoomMessage{RoomID: roomID, Sender: sender, Body: text, Ts: time.Now().UnixMilli(), Images: images})
	return nil
}

// chooseKind: Jev picks ephemeral (cheap worker) or durable (a coding agent in Rex) when the manager does not say.
func (d *Daemon) chooseKind(ctx context.Context, goal, context string) string {
	if !d.jev.Configured() {
		return tasks.Ephemeral
	}
	state := map[string]string{"goal": goal, "message": context}
	res, err := d.jev.Evaluate(ctx, state, tasks.KindQuestions())
	if err != nil {
		d.report("jev", "Jev calls keep failing", err.Error(), 5, time.Hour)
		return tasks.Ephemeral
	}
	kind := tasks.KindDecision(res.Answers)
	d.decide.Record("tasks.kind", state, tasks.KindQuestions(), res, map[string]any{"kind": kind})
	return kind
}

func (d *Daemon) room(roomID string) *room {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.rooms[roomID]
	if r == nil {
		r = &room{thread: newThreadID()}
		d.rooms[roomID] = r
		d.order = append(d.order, roomID)
	}
	return r
}

func (d *Daemon) isOwner(mxid string) bool {
	for _, o := range d.cfg.Owners {
		if o == mxid {
			return true
		}
	}
	return false
}

// Run starts everything and blocks until Shutdown.
func (d *Daemon) Run() error {
	// Loopback API token: fresh per boot, held by the daemon and its manager sessions only.
	// Written 0600 so deploy.sh (as neo) can drain; workers run as another user and never see it.
	tok := make([]byte, 24)
	rand.Read(tok)
	d.apiToken = hex.EncodeToString(tok)
	if err := os.WriteFile(filepath.Join(d.cfg.Home, ".api-token"), []byte(d.apiToken), 0o600); err != nil {
		return err
	}
	apiPort, _ := strconv.Atoi(getenv("NEOPOKE_API_PORT", "7331"))
	d.notes = vault.New(os.Getenv("NEOPOKE_VAULT"), getenv("NSYNC_BIN", ""))
	if d.notes == nil {
		log.Printf("[vault] no notes vault; notes and todos are off")
	} else {
		ctx, stop := context.WithCancel(context.Background())
		d.addCloser(stop)
		go tickFinishedTodos(ctx, d.notes, d.store, 20*time.Second)
		go d.openMemoryNotes(ctx)
	}
	port, closeAPI, err := StartAPI(APIDeps{
		Token:      d.apiToken,
		Audit:      d.audit,
		Store:      d.store,
		Runner:     d.runner,
		Durable:    d.durable,
		Usage:      d.usage,
		ChooseKind: d.chooseKind,
		Memory:     d.memory,
		History:    d.history,
		Scheduler:  d.sched,
		Settings:   d.settings,
		Google:     d.google,
		Gmail:      d.gmail,
		Calendar:   d.calendar,
		Sites:      d.sites,
		Vault:      d.notes,
		Projects:   d.projects,
		Notify:     d.postNotice,
		Alert:      func(t string) { go d.notifyErrors(t) },
		Report:     d.incidents.Report,
	}, apiPort)
	if err != nil {
		return err
	}
	d.addCloser(closeAPI)
	d.apiURL = fmt.Sprintf("http://127.0.0.1:%d", port)
	d.apiPort = port
	log.Printf("[neopoke] task api on %s", d.apiURL)
	d.runner.Pump()
	// Durable tasks live in Rex and survive restarts: re-adopt, then keep a watchdog going.
	d.durable.Adopt()
	d.every(time.Minute, func() { d.durable.Tick(time.Now()) })
	d.durable.Pump()
	d.every(30*time.Second, d.titleTasks)
	go d.titleTasks()
	// The apps' channels: main neo, plus a room for each recipe feed (created on first boot).
	mainRoom := os.Getenv("NEOPOKE_BOARD_ROOM")
	if mainRoom == "" {
		mainRoom = d.settings.String("notify.room")
	}
	if mainRoom == "" {
		mainRoom = d.history.Store.LatestUserRoom()
	}
	if mainRoom == "" && d.cfg.Local {
		room, err := d.mx.CreateRoom(d.ctx, matrix.CreateRoomOptions{Name: "neo"})
		if err != nil {
			return err
		}
		if _, err := d.settings.Set("notify.room", room); err != nil {
			return err
		}
		mainRoom = room
	}
	specs := channels.Channels
	if d.cfg.Local {
		specs = nil
	}
	if err := channels.Ensure(d.channels, d.settings, mainRoom, specs, func(name, topic string) (string, error) {
		return d.mx.CreateRoom(d.ctx, matrix.CreateRoomOptions{Name: name, Topic: topic, Invite: d.cfg.Owners})
	}); err != nil {
		log.Printf("[channels] %v", err)
		d.report("daemon:channels", "the app channels could not be set up", err.Error(), 1, 0)
	}
	if err := d.startBoard(); err != nil {
		return err
	}
	if d.notes != nil {
		if err := ensureMemoryJob(d.sched.Store, mainRoom); err != nil {
			log.Printf("[memory] schedule: %v", err)
		}
	}
	d.sched.Start()
	// Nothing is left unhandled: failing schedules and CI runs become incidents too,
	// and so does a previous run that crashed.
	d.every(time.Minute, d.checkSchedules)
	d.every(time.Minute, d.incidents.Pump)
	d.every(time.Minute, d.reapIdleRooms)
	if !d.cfg.Local {
		d.every(5*time.Minute, d.checkCI)
	}
	d.every(10*time.Minute, func() {
		if _, err := d.projects.Sync(d.ctx); err != nil {
			log.Printf("[projects] sync: %v", err)
		}
	})
	go func() {
		if _, err := d.projects.Sync(d.ctx); err != nil {
			log.Printf("[projects] initial sync: %v", err)
		}
	}()
	if d.crashed != "" {
		d.report("daemon:crash", "the daemon stopped without shutting down cleanly (a crash or a kill)", "Last lines of daemon.log from that run:\n"+d.crashed, 1, 0)
	}
	who, err := d.mx.Whoami(d.ctx)
	if err != nil {
		return err
	}
	log.Printf("[neopoke] logged in as %s; owners=%s", who, strings.Join(d.cfg.Owners, ", "))

	d.mx.OnInvite(func(roomID, inviter string) {
		if !d.isOwner(inviter) {
			log.Printf("[neopoke] ignoring invite from non-owner %s", inviter)
			return
		}
		if _, err := d.mx.JoinRoom(d.ctx, roomID); err != nil {
			log.Printf("[neopoke] failed to join %s: %v", roomID, err)
			return
		}
		log.Printf("[neopoke] joined %s (invited by %s)", roomID, inviter)
		if _, err := d.mx.SendText(d.ctx, roomID, "neo here. Ask me anything. `/new` starts a fresh thread, `/ping` checks I'm alive."); err != nil {
			log.Printf("[neopoke] failed to join %s: %v", roomID, err)
		}
	})
	d.mx.OnMessage(func(m *matrix.RoomMessage) { d.onMessage(m) })

	for _, n := range d.orphanNotices {
		d.mx.SendText(d.ctx, n.room, n.text)
	}
	d.orphanNotices = nil

	d.resumeSync()
	d.mx.Start(d.ctx)
	return nil
}

// syncFile keeps the Matrix sync position across restarts.
const syncFile = "matrix-sync.json"

// resumeSync picks Matrix up where the last run left off, so messages sent during a
// restart (every deploy) are answered. A position older than an hour is dropped: after
// a long outage, replaying everything would answer stale messages.
func (d *Daemon) resumeSync() {
	path := filepath.Join(d.cfg.Home, syncFile)
	var saved struct {
		Since string    `json:"since"`
		At    time.Time `json:"at"`
	}
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &saved) == nil && time.Since(saved.At) < time.Hour {
		d.mx.Resume(saved.Since)
	}
	d.mx.OnSince(func(since string) {
		b, _ := json.Marshal(map[string]any{"since": since, "at": time.Now().UTC()})
		tmp := path + ".tmp"
		if os.WriteFile(tmp, b, 0o600) == nil {
			_ = os.Rename(tmp, path)
		}
	})
}

func (d *Daemon) addCloser(f func()) {
	d.mu.Lock()
	d.closer = append(d.closer, f)
	d.mu.Unlock()
}

// every runs f on an interval until shutdown.
func (d *Daemon) every(interval time.Duration, f func()) {
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-d.ctx.Done():
				return
			case <-t.C:
				f()
			}
		}
	}()
}

func (d *Daemon) onMessage(m *matrix.RoomMessage) {
	if !d.isOwner(m.Sender) {
		return
	}
	r := d.room(m.RoomID)
	if m.Encrypted {
		r.mu.Lock()
		warned := r.warnedEncrypted
		r.warnedEncrypted = true
		r.mu.Unlock()
		if !warned {
			d.mx.SendText(d.ctx, m.RoomID, "This room is encrypted and I can't read it yet. Start an unencrypted room with me (in Element: New room, turn Encryption off) and invite me there.")
		}
		return
	}
	if m.Image != nil {
		img, err := d.downloadImage(m.Image)
		if err != nil {
			d.mx.SendText(d.ctx, m.RoomID, fmt.Sprintf("I couldn't open that picture (%s).", err.Error()))
			return
		}
		m.Images = []*media.Image{img}
	}
	d.enqueue(m.RoomID, m)
}

func (d *Daemon) downloadImage(ref *matrix.ImageRef) (*media.Image, error) {
	if ref.Size > media.MaxImageBytes {
		return nil, &media.BadImage{Msg: fmt.Sprintf("image over %d MB", media.MaxImageBytes/1024/1024)}
	}
	data, err := d.mx.Download(d.ctx, ref.URL, media.MaxImageBytes)
	if err != nil {
		return nil, err
	}
	return d.media.Save(data, 0)
}

// pictureGrace is how long a picture sent without words waits for the words that
// often follow it as a separate message, so the two get one answer.
var pictureGrace = 1500 * time.Millisecond

// enqueue hands a message to the room. While neo is answering, a follow-up joins that
// answer (pi reads it before its next step) instead of waiting to get a reply of its
// own; otherwise it is queued and the room starts draining if idle.
func (d *Daemon) enqueue(roomID string, m *matrix.RoomMessage) {
	// A Duo passcode goes straight to the login waiting for it: neo may be inside that
	// very login (site_login) and would only read the code after the login gave up.
	if code := sites.Passcode(m.Body); code != "" && len(m.Images) == 0 && d.sites != nil && d.sites.WaitingForCode() && roomID == d.notifyRoomID() {
		if m.EventID != "" {
			d.mx.MarkRead(d.ctx, roomID, m.EventID)
		}
		go func() { _ = d.postNotice(roomID, "🔐 "+d.sites.SubmitCode(d.ctx, code), "daemon") }()
		return
	}
	r := d.room(roomID)
	r.mu.Lock()
	if t := r.turn; t != nil && !isCommand(m) {
		in := d.promptInput(m)
		if t.Steer(in.prompt, in.images) {
			thread := r.thread
			r.recent = session.Push(r.recent, session.Turn{Role: "user", Text: in.body})
			r.joined = append(r.joined, in.body)
			r.lastActivity = time.Now()
			r.mu.Unlock()
			if m.EventID != "" {
				d.mx.MarkRead(d.ctx, roomID, m.EventID)
			}
			d.history.Store.Add(roomID, thread, "user", in.words, 0, in.mediaIDs)
			log.Printf("[neopoke:%s] follow-up joined the turn in progress", roomID)
			return
		}
	}
	r.queue = append(r.queue, m)
	start := !r.busy
	if start {
		r.busy = true
	}
	r.mu.Unlock()
	if start {
		go d.drain(roomID, r)
	}
}

func isCommand(m *matrix.RoomMessage) bool {
	b := jsTrim(m.Body)
	return len(m.Images) == 0 && (b == "/new" || b == "/ping")
}

// drain runs the room's turns. Messages that piled up while a turn ran are answered
// together in one turn, not one turn each.
func (d *Daemon) drain(roomID string, r *room) {
	for {
		r.mu.Lock()
		if len(r.queue) == 1 && r.queue[0].Body == "" && len(r.queue[0].Images) > 0 {
			r.mu.Unlock()
			time.Sleep(pictureGrace)
			r.mu.Lock()
		}
		if len(r.queue) == 0 {
			r.busy = false
			r.mu.Unlock()
			return
		}
		n := 1
		if !isCommand(r.queue[0]) {
			for n < len(r.queue) && !isCommand(r.queue[n]) {
				n++
			}
		}
		batch := r.queue[:n:n]
		r.queue = r.queue[n:]
		r.mu.Unlock()
		for _, m := range batch {
			if m.EventID != "" {
				d.mx.MarkRead(d.ctx, roomID, m.EventID)
			}
		}
		d.handle(roomID, r, batch)
	}
}

// input is one message as the model and the records see it.
type input struct {
	// words are what Hanz typed; body stands in for a picture sent without words.
	words, body string
	// prompt is the words plus the paths of the pictures, so neo can hand them to a worker.
	prompt   string
	images   []pirpc.Image
	mediaIDs []string
}

func (d *Daemon) promptInput(m *matrix.RoomMessage) input {
	in := input{words: jsTrim(m.Body)}
	in.body = in.words
	if in.body == "" && len(m.Images) > 0 {
		if len(m.Images) == 1 {
			in.body = "[sent a picture]"
		} else {
			in.body = fmt.Sprintf("[sent %d pictures]", len(m.Images))
		}
	}
	var markers []string
	for _, img := range m.Images {
		markers = append(markers, media.Marker(d.media.Path(img.ID)))
		in.images = append(in.images, pirpc.Image{Type: "image", Data: base64.StdEncoding.EncodeToString(img.Data), MimeType: img.Mime})
		in.mediaIDs = append(in.mediaIDs, img.ID)
	}
	in.prompt = joinNonEmpty([]string{in.words, strings.Join(markers, "\n")}, "\n\n")
	if in.prompt == "" {
		in.prompt = in.body
	}
	return in
}

// handle answers a batch of messages in one turn. A turn may post no answer, one, or
// several: follow-ups that join it while it runs get answered inside it.
func (d *Daemon) handle(roomID string, r *room, batch []*matrix.RoomMessage) {
	ins := make([]input, len(batch))
	var bodies, prompts []string
	var piImages []pirpc.Image
	for i, m := range batch {
		ins[i] = d.promptInput(m)
		bodies = append(bodies, ins[i].body)
		prompts = append(prompts, ins[i].prompt)
		piImages = append(piImages, ins[i].images...)
	}
	body := strings.Join(bodies, "\n\n")
	words := ins[len(ins)-1].words

	// Lightweight built-in commands handled by the daemon (neo's prompt documents these).
	if len(batch) == 1 && isCommand(batch[0]) {
		if body == "/new" {
			d.resetThread(r)
			d.mx.SendText(d.ctx, roomID, "Started a fresh thread.")
		} else {
			d.mx.SendText(d.ctx, roomID, "pong")
		}
		return
	}

	// Automatic thread boundaries: idle timeout, or a clear topic change (Jev).
	decision := d.freshDecision(roomID, r, body)
	if decision.Fresh {
		log.Printf("[neopoke:%s] new thread (%s)", roomID, decision.Reason)
		d.resetThread(r)
	}
	r.mu.Lock()
	r.lastActivity = time.Now()
	if r.pi == nil {
		d.startManager(r, roomID)
	}
	pi := r.pi
	carry := r.carry
	r.carry = false
	shown := maps.Clone(r.shown)
	priorRecent := append([]session.Turn(nil), r.recent...)
	r.recent = session.Push(r.recent, session.Turn{Role: "user", Text: body})
	r.joined = nil
	thread := r.thread
	r.mu.Unlock()
	earlier := ""
	if carry {
		earlier = d.earlierConversation(roomID)
	}
	// Recorded before the answer, so the apps show the message in order and confirm it at once.
	for _, in := range ins {
		d.history.Store.Add(roomID, thread, "user", in.words, 0, in.mediaIDs)
	}

	d.mx.SetTyping(d.ctx, roomID, true)
	defer d.mx.SetTyping(d.ctx, roomID, false)
	t0 := time.Now()
	posted := 0
	var postErr error
	err := func() error {
		if pi == nil {
			return fmt.Errorf("pi could not be started")
		}
		var picks []memory.RecallPick
		if recallMax := d.settings.Int("memory.recall_max"); recallMax > 0 {
			picks = d.memory.Recall(d.ctx, body, memTurns(priorRecent), shown)
			if len(picks) > recallMax {
				picks = picks[:recallMax]
			}
		}
		r.mu.Lock()
		if r.pi == pi {
			for _, p := range picks {
				r.shown[p.Fact.ID] = true
			}
		}
		r.mu.Unlock()
		memoryBlock := d.memory.RenderBlock(picks)
		noticeBlock := d.notices.Take(roomID)
		prompt := joinNonEmpty(append([]string{earlier, memoryBlock, noticeBlock}, prompts...), "\n\n")
		turn, err := pi.Start(prompt, 0, piImages, func(reply string) {
			if !isRealReply(reply) || postErr != nil {
				return
			}
			if _, err := d.mx.SendText(d.ctx, roomID, reply); err != nil {
				postErr = err
				return
			}
			posted++
			d.pushChat(roomID, reply)
			d.history.Store.Add(roomID, thread, "assistant", reply, 0, nil)
			r.mu.Lock()
			r.recent = session.Push(r.recent, session.Turn{Role: "assistant", Text: reply})
			r.lastActivity = time.Now()
			more := r.turn != nil
			r.mu.Unlock()
			if more {
				// Sending a message clears the typing notice; the turn may not be over.
				d.mx.SetTyping(d.ctx, roomID, true)
			}
		})
		if err != nil {
			return err
		}
		r.mu.Lock()
		r.turn = turn
		r.mu.Unlock()
		_, err = turn.Wait()
		r.mu.Lock()
		r.turn = nil
		r.mu.Unlock()
		if err == nil {
			err = postErr
		}
		return err
	}()
	r.mu.Lock()
	joined := r.joined
	r.joined = nil
	r.mu.Unlock()
	if err != nil {
		log.Printf("[neopoke:%s] error: %s", roomID, err)
		d.report("daemon:manager-turn", "neo failed to answer a message", fmt.Sprintf("Room %s, message %q:\n%v", roomID, tasks.SliceUTF16(words, 200), err), 2, time.Hour)
		// A broken pi process should not wedge the room; drop it so the next turn respawns.
		r.mu.Lock()
		if r.pi != nil {
			r.pi.Close()
			r.pi = nil
		}
		r.mu.Unlock()
		d.mx.SendText(d.ctx, roomID, "Something went wrong: "+err.Error())
		return
	}
	if posted == 0 {
		log.Printf("[neopoke:%s] manager produced no text; nothing posted", roomID)
	}
	// Off the critical path: decide whether these messages taught us something.
	var said []string
	for _, in := range ins {
		if in.words != "" {
			said = append(said, in.words)
		}
	}
	said = append(said, joined...)
	if len(said) > 0 {
		go func() {
			if _, err := d.memory.Ingest(d.ctx, strings.Join(said, "\n\n"), memTurns(priorRecent), roomID); err != nil {
				log.Printf("[memory] ingest error: %v", err)
				d.report("daemon:memory-ingest", "remembering facts from messages keeps failing", err.Error(), 3, time.Hour)
			}
		}()
	}
	log.Printf("[neopoke:%s] replied in %.1fs (%d messages in, %d out)", roomID, time.Since(t0).Seconds(), len(batch)+len(joined), posted)
}

func memTurns(in []session.Turn) []memory.Turn {
	out := make([]memory.Turn, len(in))
	for i, t := range in {
		out[i] = memory.Turn{Role: t.Role, Text: t.Text}
	}
	return out
}

func joinNonEmpty(parts []string, sep string) string {
	var keep []string
	for _, p := range parts {
		if p != "" {
			keep = append(keep, p)
		}
	}
	return strings.Join(keep, sep)
}

// recordArtifact puts what a worker delivered into the chat history too, so the apps
// show it beside neo's messages. Pictures are kept to show; other files are only named.
func (d *Daemon) recordArtifact(roomID string, data []byte, name, caption string) {
	thread := d.threadOf(roomID)
	img, err := d.media.Save(data, artifacts.MaxBytes)
	if err == nil {
		d.history.Store.Add(roomID, thread, "assistant", caption, 0, []string{img.ID})
		return
	}
	d.history.Store.Add(roomID, thread, "assistant", joinNonEmpty([]string{"Sent " + name, caption}, "\n\n"), 0, nil)
}

// startManager gives the room a new manager session; the caller holds r.mu. A
// new session knows nothing, so its first prompt carries the end of the chat.
func (d *Daemon) startManager(r *room, roomID string) {
	r.pi = d.spawnManager(roomID)
	r.carry = r.pi != nil
	r.shown = map[int64]bool{}
}

// earlierConversation is the last memory.recent_turns messages of the room's chat,
// whatever thread they were in ("" when disabled or empty).
func (d *Daemon) earlierConversation(roomID string) string {
	n := d.settings.Int("memory.recent_turns")
	if n <= 0 {
		return ""
	}
	return history.RenderRecent(d.history.Store.ChatTurns(roomID, n), 500, 8000)
}

func (d *Daemon) spawnManager(roomID string) *pirpc.Pi {
	env := map[string]string{
		"NEOPOKE_DAEMON_URL": d.apiURL,
		"NEOPOKE_ROOM_ID":    roomID,
		"NEOPOKE_API_TOKEN":  d.apiToken,
		"NEOPOKE_OWNER_NAME": owner.Name(),
		"GITHUB_OWNER":       getenv("NEOPOKE_GITHUB_OWNER", projects.DefaultOwner),
	}
	if d.settings != nil {
		if m := strings.TrimSpace(d.settings.String("model.gatekeeper")); m != "" {
			env["NEOPOKE_MODEL_GATEKEEPER"] = m
		}
	}
	p, err := pirpc.Start(pirpc.Options{
		Cwd:              d.cfg.Workspace,
		SessionName:      "matrix:" + tasks.SliceUTF16(roomID, 12),
		SystemPromptFile: owner.Prompt(personaFile),
		ContextText:      sessionContext(roomID, d.cfg),
		Extensions:       []string{managerToolsFile},
		// The manager gets exactly its own tools. Package tools (web search etc.) belong to
		// workers; the manager extension pins its own tool set at session_start, and the
		// router keeps the model on the gatekeeper.
		Args:     []string{"--no-builtin-tools", "--model", modelFor("gatekeeper")},
		Env:      env,
		OnNotice: func(t string) { log.Printf("[neopoke:%s] %s", roomID, t) },
	})
	if err != nil {
		log.Printf("[neopoke:%s] pi failed to start: %v", roomID, err)
		return nil
	}
	return p
}

// relayToManager tells the manager something happened; it phrases the update for Hanz.
// pushFn turns the reply into a more specific notification than the plain chat one;
// task appends a link to it, added here rather than left to the model so it's always
// there and right.
func (d *Daemon) relayToManager(roomID, notice string, pushFn func(reply string) push.Message, task int64) {
	r := d.room(roomID)
	r.mu.Lock()
	if r.pi == nil {
		d.startManager(r, roomID)
	}
	pi := r.pi
	carry := r.carry
	r.carry = false
	r.lastActivity = time.Now()
	r.mu.Unlock()
	prompt := notice
	if carry {
		prompt = joinNonEmpty([]string{d.earlierConversation(roomID), notice}, "\n\n")
	}
	d.mx.SetTyping(d.ctx, roomID, true)
	defer d.mx.SetTyping(d.ctx, roomID, false)
	if pi == nil {
		log.Printf("[neopoke:%s] relay error: pi could not be started", roomID)
		// Fall back to the raw notice, recorded as posted so the apps show it too.
		if _, err := d.mx.SendText(d.ctx, roomID, notice); err == nil {
			d.history.Store.Add(roomID, d.threadOf(roomID), "system", "[notice] "+strings.TrimPrefix(notice, "[system] "), 0, nil)
		}
		return
	}
	reply, err := pi.Prompt(prompt, 0, nil)
	posted := reply
	if err == nil && task != 0 && isRealReply(reply) {
		posted = reply + "\n\n" + TaskLink(task, "")
	}
	if err == nil && isRealReply(reply) {
		_, err = d.mx.SendText(d.ctx, roomID, posted)
		if err == nil {
			if pushFn != nil {
				go d.pusher.Notify(d.ctx, pushFn(reply))
			} else {
				d.pushChat(roomID, reply)
			}
		}
	} else if err == nil {
		log.Printf("[neopoke:%s] manager relayed nothing for a system notice; nothing posted", roomID)
	}
	if err != nil {
		log.Printf("[neopoke:%s] relay error: %v", roomID, err)
		d.report("daemon:relay", "neo failed to relay a system notice", fmt.Sprintf("Room %s: %v\n\nNotice:\n%s", roomID, err, tasks.SliceUTF16(notice, 1000)), 2, time.Hour)
		// Fall back to the raw notice, recorded as posted so the apps show it too.
		if _, err := d.mx.SendText(d.ctx, roomID, notice); err == nil {
			d.history.Store.Add(roomID, d.threadOf(roomID), "system", "[notice] "+strings.TrimPrefix(notice, "[system] "), 0, nil)
		}
		return
	}
	r.mu.Lock()
	r.recent = session.Push(session.Push(r.recent, session.Turn{Role: "user", Text: notice}), session.Turn{Role: "assistant", Text: reply})
	thread := r.thread
	r.mu.Unlock()
	d.history.Store.Add(roomID, thread, "system", notice, 0, nil)
	d.history.Store.Add(roomID, thread, "assistant", posted, 0, nil)
}

func (d *Daemon) onTaskFinished(t *tasks.Task) {
	if d.stopping.Load() {
		return
	}
	d.reportTaskFailure(t)
	if d.incidents.IsFixTask(t.ID) {
		go d.incidents.Pump()
	}
	d.room(t.RoomID)
	d.history.Store.Add(t.RoomID, d.threadOf(t.RoomID), "worker",
		jsTrim(fmt.Sprintf("Task #%d (%s): %s\n\n%s", t.ID, t.Status, t.Goal, firstNonNil(t.Result, t.Error))), t.ID, nil)
	// Durable tasks report on the board and the app, not through neo's chat (Hanz's call,
	// 2026-10-06); only a question for him (onTaskBlocked) still goes through neo. The
	// history entry above lets neo answer if he asks about the task. The phone still
	// hears that it finished, with a notification that opens the task.
	if t.Kind == tasks.Durable {
		if msg, ok := durableFinishedPush(t); ok {
			go d.pusher.Notify(d.ctx, msg)
		}
		return
	}
	root := filepath.Join(d.cfg.Workspace, ".artifacts", fmt.Sprintf("task-%d", t.ID))
	delivered := 0
	var artifactErrors []string
	loaded := artifacts.Load(root)
	for _, a := range loaded {
		provenance := ""
		if !a.ArtifactOnly {
			var lines []string
			for _, l := range []string{a.Caption, prefixed("Source: ", a.SourceURL), prefixed("Attribution: ", a.Attribution), prefixed("Verified: ", a.Verification)} {
				if l != "" {
					lines = append(lines, l)
				}
			}
			provenance = strings.Join(lines, "\n")
		}
		if _, err := d.mx.SendMedia(d.ctx, t.RoomID, a.Data, matrix.MediaOptions{Name: a.Name, Mime: a.Mime, Caption: provenance}); err != nil {
			artifactErrors = append(artifactErrors, err.Error())
			continue
		}
		delivered++
		d.recordArtifact(t.RoomID, a.Data, a.Name, provenance)
	}
	artifacts.Cleanup(root)
	// A successful image-retrieval task is complete when its requested images arrive.
	// Keep its worker report and provenance in history/manifests rather than following
	// the images with unsolicited explanatory chat.
	allOnly := len(loaded) > 0
	for _, a := range loaded {
		allOnly = allOnly && a.ArtifactOnly
	}
	if t.Status == tasks.Done && len(loaded) > 0 && delivered == len(loaded) && allOnly {
		return
	}
	artifactNote := ""
	if delivered > 0 || len(artifactErrors) > 0 {
		failed := ""
		if len(artifactErrors) > 0 {
			failed = fmt.Sprintf("; %d failed (%s)", len(artifactErrors), tasks.SliceUTF16(strings.Join(artifactErrors, "; "), 400))
		}
		artifactNote = fmt.Sprintf("\n\nArtifacts: %d delivered%s.", delivered, failed)
	}
	var outcome string
	switch t.Status {
	case tasks.Awaiting:
		name := tasks.AgentName(t)
		outcome = fmt.Sprintf(": %s finished its turn and is awaiting further instructions (window still open).\n\n%s's report:\n%s", name, name, orEmpty(t.Result))
	case tasks.Done:
		outcome = "finished.\n\nWorker report:\n" + orEmpty(t.Result)
	case tasks.Stopped:
		outcome = "was stopped."
	default:
		e := "unknown error"
		if t.Error != nil {
			e = *t.Error
		}
		outcome = "failed: " + e
	}
	d.relayToManager(t.RoomID, fmt.Sprintf("[system] Task #%d (\"%s\") %s%s\n\n%s", t.ID, tasks.SliceUTF16(t.Goal, 120), outcome, artifactNote, relayBriefly()), nil, t.ID)
}

// durableFinishedPush is the notification for a durable task that ended its turn. None
// for a stop, which Hanz asked for himself.
func durableFinishedPush(t *tasks.Task) (push.Message, bool) {
	title := tasks.SliceUTF16(t.Goal, 60)
	if t.Title != nil && *t.Title != "" {
		title = *t.Title
	}
	var head string
	switch t.Status {
	case tasks.Awaiting, tasks.Done:
		head = "Finished: "
	case tasks.Failed:
		head = "Failed: "
	default:
		return push.Message{}, false
	}
	body := strings.TrimSpace(firstNonNil(t.Result, t.Error))
	if body == "" {
		body = "Open the task to see what it did."
	}
	return push.Message{Title: head + title, Body: body, Thread: fmt.Sprintf("task-%d", t.ID), Data: map[string]any{"task": t.ID}}, true
}

func prefixed(p, s string) string {
	if s == "" {
		return ""
	}
	return p + s
}

func orEmpty(p *string) string {
	if p == nil {
		return "(empty)"
	}
	return *p
}

func firstNonNil(a, b *string) string {
	if a != nil {
		return *a
	}
	if b != nil {
		return *b
	}
	return ""
}

func (d *Daemon) onTaskBlocked(t *tasks.Task, question string) {
	if d.stopping.Load() {
		return
	}
	title := tasks.SliceUTF16(t.Goal, 60)
	if t.Title != nil {
		title = *t.Title
	}
	d.relayToManager(t.RoomID,
		fmt.Sprintf("[system] Task #%d (\"%s\") is blocked and asks: %s\n\nPut the question to %s in a sentence or two, keeping only what they need to answer; a link to the task is added after your message. When they answer, pass it back with message_task(%d, ...).", t.ID, tasks.SliceUTF16(t.Goal, 120), question, owner.Name(), t.ID),
		// One notification that opens the task, in place of the chat one for neo's relay.
		func(reply string) push.Message {
			return push.Message{Title: "Needs you: " + title, Body: reply, Thread: fmt.Sprintf("task-%d", t.ID), Data: map[string]any{"task": t.ID}}
		}, t.ID)
}

// Shutdown stops the scheduler, the workers and the manager sessions, then the sync loop.
func (d *Daemon) Shutdown() {
	if d.stopping.Swap(true) {
		return
	}
	d.sched.Shutdown()
	d.runner.Shutdown()
	d.mu.Lock()
	for _, r := range d.rooms {
		r.mu.Lock()
		if r.pi != nil {
			r.pi.Close()
		}
		r.mu.Unlock()
	}
	closers := d.closer
	d.mu.Unlock()
	for _, c := range closers {
		c()
	}
	d.mx.Stop()
	d.cancel()
	d.sqlDB.Close()
	os.Remove(filepath.Join(d.cfg.Home, ".running"))
}

func (d *Daemon) resetThread(r *room) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pi != nil {
		r.pi.Close()
		r.pi = nil
	}
	r.recent = nil
	r.thread = newThreadID()
}

// reapIdleRooms closes idle room pi subprocesses after thread.idle_minutes so they don't linger in RAM.
func (d *Daemon) reapIdleRooms() {
	idle := session.DefaultPolicy.Idle
	if d.settings != nil {
		if mins := d.settings.Number("thread.idle_minutes"); mins > 0 {
			idle = time.Duration(mins * float64(time.Minute))
		}
	}
	now := time.Now()
	type entry struct {
		id string
		r  *room
	}
	d.mu.Lock()
	rooms := make([]entry, 0, len(d.rooms))
	for id, r := range d.rooms {
		rooms = append(rooms, entry{id, r})
	}
	d.mu.Unlock()
	for _, e := range rooms {
		var toClose *pirpc.Pi
		e.r.mu.Lock()
		if e.r.pi != nil && !e.r.busy && e.r.turn == nil && len(e.r.queue) == 0 && !e.r.lastActivity.IsZero() && now.Sub(e.r.lastActivity) >= idle {
			toClose = e.r.pi
			e.r.pi = nil
			e.r.recent = nil
			e.r.thread = newThreadID()
		}
		e.r.mu.Unlock()
		if toClose != nil {
			log.Printf("[neopoke:%s] reaped idle pi session", e.id)
			toClose.Close()
		}
	}
}

func (d *Daemon) freshDecision(roomID string, r *room, prompt string) session.Decision {
	policy := session.DefaultPolicy
	policy.Idle = time.Duration(d.settings.Number("thread.idle_minutes") * float64(time.Minute))
	pending := d.notices.Pending(roomID)
	r.mu.Lock()
	hasSession, last := r.pi != nil, r.lastActivity
	recent := append([]session.Turn{}, r.recent...)
	r.mu.Unlock()
	if idle := session.IdleDecision(hasSession, last, time.Now(), policy, d.notices.LastAt(roomID)); idle != nil {
		return *idle
	}
	if len(recent) == 0 && len(pending) == 0 {
		return session.Decision{Fresh: false, Reason: session.Continue}
	}
	if !d.jev.Configured() {
		return session.Decision{Fresh: false, Reason: session.JevUnavailable}
	}
	texts := make([]string, len(pending))
	for i, n := range pending {
		texts[i] = n.Text
	}
	state := struct {
		RecentTurns   []session.Turn `json:"recent_turns"`
		RecentNotices []string       `json:"recent_notices"`
		Prompt        string         `json:"prompt"`
	}{recent, texts, prompt}
	res, err := d.jev.Evaluate(d.ctx, state, session.Questions)
	if err != nil {
		log.Printf("[neopoke] session policy jev error: %v", err)
		d.report("jev", "Jev calls keep failing", err.Error(), 5, time.Hour)
		return session.Decision{Fresh: false, Reason: session.JevUnavailable}
	}
	dec := session.TopicDecision(res.Answers, policy)
	d.decide.Record("daemon.session", state, session.Questions, res, map[string]any{"fresh": dec.Fresh, "reason": dec.Reason})
	return dec
}

// isRealReply: pi returns "(no response)" / "(stopped)" placeholders when a turn yields no text; never show those.
func isRealReply(s string) bool {
	v := jsTrim(s)
	return v != "" && v != "(no response)" && v != "(stopped)"
}

var (
	threadMu  sync.Mutex
	threadSeq int64
)

func newThreadID() string {
	threadMu.Lock()
	defer threadMu.Unlock()
	id := strconv.FormatInt(time.Now().UnixMilli(), 36) + "-" + strconv.FormatInt(threadSeq, 36)
	threadSeq++
	return id
}

// sessionContext is live facts pi can't know on its own, appended after the persona at session start.
func sessionContext(roomID string, cfg *matrix.Config) string {
	host, _ := os.Hostname()
	et := time.Now().In(tz.Loc).Format("Monday, January 2, 2006 at 3:04 PM")
	return strings.Join([]string{
		"## Session context",
		"- Session started: " + et + " (America/Toronto).",
		"- Server: " + host + ". Workers' workspace: " + cfg.Workspace + ". System source: " + getenv("NEOPOKE_REPO", "/opt/neopoke") + ".",
		"- Matrix room: " + roomID + ". Owner: " + strings.Join(cfg.Owners, ", ") + ".",
	}, "\n")
}

// jsTrim is String.prototype.trim: JavaScript's whitespace set.
func jsTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		switch r {
		case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
			return true
		}
		return r >= 0x2000 && r <= 0x200a
	})
}

// openMemoryNotes moves memory into the vault's agents/neo/ notes; the first time, it
// seeds them from Hanz's goals, school notes and to-do list.
func (d *Daemon) openMemoryNotes(ctx context.Context) {
	created, err := d.memory.UseVault(ctx, d.notes)
	if err != nil {
		log.Printf("[memory] notes: %v", err)
		d.report("daemon:memory-notes", "neo's memory notes could not be set up", err.Error(), 1, 0)
		return
	}
	log.Printf("[memory] notes in %s/%s", d.notes.Root, memory.NotesDir)
	if !created {
		return
	}
	res, err := d.memory.Seed(ctx)
	if err != nil {
		log.Printf("[memory] seed: %v", err)
		return
	}
	log.Printf("[memory] seeded: %+v", res)
}

// retireJob removes a scheduled job whose script is gone, so it doesn't fail and
// open an incident every run.
func retireJob(st *scheduler.Store, name string) {
	for _, j := range st.List() {
		if j.Name == name {
			st.Remove(j.ID)
			log.Printf("[scheduler] removed retired job %q", name)
		}
	}
}

// ensureMemoryJob adds the nightly memory tidy (4am Toronto) unless a job by that name exists.
func ensureMemoryJob(st *scheduler.Store, room string) error {
	for _, j := range st.List() {
		if j.Name == "memory-consolidate" {
			return nil
		}
	}
	if room == "" {
		return nil
	}
	_, err := st.Add(scheduler.NewJob{Name: "memory-consolidate", Expression: "0 4 * * *", Timezone: tz.Name, Kind: scheduler.Script,
		Payload: `{"path":"memory-consolidate"}`, RoomID: room, TimeoutSeconds: 900})
	return err
}
