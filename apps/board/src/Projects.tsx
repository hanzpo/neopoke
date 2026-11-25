import {
  ArrowClockwise,
  ArrowSquareOut,
  CaretLeft,
  CaretRight,
  Check,
  Clock,
  DotsThreeVertical,
  FolderSimple,
  GitBranch,
  GitMerge,
  GitPullRequest,
  Globe,
  LockSimple,
  MagnifyingGlass,
  Play,
  Plus,
  PushPin,
  Robot,
  Trash,
  X,
} from "@phosphor-icons/react";
import { useMemo, useState, type FormEvent, type ReactNode } from "react";
import type { Api, Host, Project, ProjectPR, Task } from "./api.ts";
import { HOSTS, HostIcon, hostName } from "./hosts.tsx";
import { toLoadError, useAction, useEscape, useResource, useStored } from "./hooks.ts";
import {
  agentName,
  ago,
  askOf,
  Button,
  ErrorBanner,
  IconButton,
  isFinished,
  Menu,
  MenuItem,
  StatusIcon,
  toast,
  usePresence,
} from "./ui.tsx";

type Tab = "active" | "all";
type AllFilter = "all" | "ec2" | "mac" | "forks" | "archived";

function matchesRepo(t: Task, p: Project): boolean {
  if (t.repo) return t.repo.toLowerCase() === p.full_name.toLowerCase();
  const cwd = (t.cwd ?? "").replace(/\/+$/, "");
  if (!cwd) return false;
  const tail = cwd.split("/").pop()?.toLowerCase();
  return tail === p.name.toLowerCase();
}

function ciDot(ci: Project["ci_status"]) {
  if (!ci) return null;
  const color = ci === "passing" ? "var(--green)" : ci === "failing" ? "var(--red)" : "var(--yellow)";
  const label = ci === "passing" ? "CI passing" : ci === "failing" ? "CI failing" : "CI running";
  return <i className="pill-dot" style={{ background: color }} title={label} aria-label={label} />;
}

function prChecksIcon(pr: ProjectPR) {
  if (!pr.checks) return null;
  if (pr.checks === "passing") return <Check size={12} weight="bold" className="checks-icon checks-passing" aria-label="Checks passing" />;
  if (pr.checks === "failing") return <X size={12} weight="bold" className="checks-icon checks-failing" aria-label="Checks failing" />;
  return <Clock size={12} weight="bold" className="checks-icon checks-pending" aria-label="Checks pending" />;
}

/** GitHub project index: active repos with work in flight, searchable full catalog, repo creation, PR actions and per-repo backlogs. */
export function ProjectsView({
  api,
  tasks,
  live,
  selected,
  onSelect,
  onOpenTask,
  onNewTask,
  onTasksChanged,
  extra,
}: {
  api: Api;
  tasks: Task[];
  live: number;
  selected: string | null;
  onSelect: (repo: string | null) => void;
  onOpenTask: (id: number) => void;
  onNewTask: (opts: { repo?: string; backlog?: boolean }) => void;
  onTasksChanged: () => void;
  extra: ReactNode;
}) {
  const res = useResource((signal) => api.projects(signal), { key: "projects", every: 120_000, on: live });
  const [tab, setTab] = useStored<Tab>("projects-tab", "active");
  const [allFilter, setAllFilter] = useState<AllFilter>("all");
  const [query, setQuery] = useState("");
  const [searchOpen, setSearchOpen] = useState(false);
  const [creating, setCreating] = useState(false);
  const modal = usePresence(creating);

  const sync = useAction(async () => {
    const next = await api.syncProjects();
    res.mutate(() => next);
    toast({ text: `Synced ${next.length} repos` });
  });

  const projects = res.data ?? [];
  const durable = useMemo(() => tasks.filter((t) => t.kind === "durable"), [tasks]);

  const stats = useMemo(() => {
    const m = new Map<string, { live: Task[]; backlog: Task[]; done: Task[]; blocked: number }>();
    for (const p of projects) {
      const mine = durable.filter((t) => matchesRepo(t, p));
      const liveTasks = mine.filter((t) => t.status === "queued" || t.status === "running" || t.status === "blocked" || t.status === "awaiting");
      const backlog = mine.filter((t) => t.status === "backlog");
      const done = mine.filter((t) => isFinished(t.status));
      const blocked = liveTasks.filter((t) => t.status === "blocked" || t.status === "awaiting").length;
      m.set(p.full_name, { live: liveTasks, backlog, done, blocked });
    }
    return m;
  }, [projects, durable]);

  const activeList = useMemo(() => {
    const out = projects.filter((p) => {
      if (p.archived) return false;
      const st = stats.get(p.full_name);
      return p.pinned || p.open_prs.length > 0 || (st?.live.length ?? 0) > 0 || (st?.backlog.length ?? 0) > 0;
    });
    const score = (p: Project) => {
      const st = stats.get(p.full_name);
      if ((st?.blocked ?? 0) > 0) return 5;
      if ((st?.live.length ?? 0) > 0) return 4;
      if (p.open_prs.length > 0) return 3;
      if ((st?.backlog.length ?? 0) > 0) return 2;
      if (p.pinned) return 1;
      return 0;
    };
    return out.sort((a, b) => score(b) - score(a) || b.pushed_at.localeCompare(a.pushed_at) || a.name.localeCompare(b.name));
  }, [projects, stats]);

  const q = query.trim().toLowerCase();
  const visible = useMemo(() => {
    const base = tab === "active" && !q ? activeList : projects;
    return base.filter((p) => {
      if (tab === "all" && !q) {
        if (allFilter === "ec2" && !p.hosts.includes("ec2")) return false;
        if (allFilter === "mac" && !p.hosts.includes("mac")) return false;
        if (allFilter === "forks" && !p.fork) return false;
        if (allFilter === "archived" && !p.archived) return false;
        if (allFilter === "all" && p.archived) return false;
      }
      if (!q) return true;
      return `${p.full_name} ${p.description} ${p.homepage}`.toLowerCase().includes(q);
    });
  }, [tab, q, activeList, projects, allFilter]);

  const pinToggle = (p: Project, e: React.MouseEvent) => {
    e.stopPropagation();
    const next = !p.pinned;
    void res
      .act(
        () => api.updateProject(p.full_name, { pinned: next }),
        (list) => list.map((x) => (x.full_name === p.full_name ? { ...x, pinned: next } : x)),
      )
      .catch((err) => toast(toLoadError(err).message));
  };

  const current = selected ? projects.find((p) => p.full_name.toLowerCase() === selected.toLowerCase() || p.name.toLowerCase() === selected.toLowerCase()) ?? null : null;

  if (current) {
    const st = stats.get(current.full_name) ?? { live: [], backlog: [], done: [], blocked: 0 };
    return (
      <ProjectDetail
        api={api}
        project={current}
        liveTasks={st.live}
        backlog={st.backlog}
        done={st.done}
        onBack={() => onSelect(null)}
        onOpenTask={onOpenTask}
        onNewTask={onNewTask}
        onTasksChanged={onTasksChanged}
        onProjectUpdated={(updated) => res.mutate((list) => list.map((x) => (x.full_name === updated.full_name ? updated : x)))}
        extra={extra}
      />
    );
  }

  return (
    <>
      <header className="view-head">
        <h1 className="view-title">Projects</h1>
        <div className="tabs proj-tabs" role="tablist" aria-label="Projects view">
          <button role="tab" aria-selected={tab === "active"} className={tab === "active" ? "on" : ""} onClick={() => setTab("active")}>
            Active
            {res.data && <span className="tab-count">{activeList.length}</span>}
          </button>
          <button role="tab" aria-selected={tab === "all"} className={tab === "all" ? "on" : ""} onClick={() => setTab("all")}>
            All
            {res.data && <span className="tab-count">{projects.filter((p) => !p.archived).length}</span>}
          </button>
        </div>
        <span className="grow" />
        <IconButton
          label="Search repos"
          className={`mobile-only ${searchOpen || query ? "on" : ""}`}
          onClick={() => setSearchOpen((o) => !o)}
        >
          <MagnifyingGlass size={15} />
        </IconButton>
        <label className={`search proj-search ${searchOpen || query ? "open" : ""}`}>
          <MagnifyingGlass size={14} />
          <input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Search repos"
            aria-label="Search repos"
            onKeyDown={(e) => e.key === "Escape" && (setQuery(""), setSearchOpen(false), e.currentTarget.blur())}
          />
          {query && (
            <IconButton label="Clear search" className="small" onClick={() => setQuery("")}>
              <X size={12} />
            </IconButton>
          )}
        </label>
        <IconButton label="Sync from GitHub" className="hide-sm" disabled={sync.busy} onClick={() => void sync.run()}>
          <ArrowClockwise size={15} className={sync.busy ? "spin" : ""} />
        </IconButton>
        <Menu
          align="end"
          button={(_o, toggle) => (
            <IconButton label="Repository actions" className="mobile-only" onClick={toggle}>
              <DotsThreeVertical size={16} weight="bold" />
            </IconButton>
          )}
        >
          {(close) => (
            <MenuItem
              icon={<ArrowClockwise size={14} className={sync.busy ? "spin" : ""} />}
              label={sync.busy ? "Syncing…" : "Sync from GitHub"}
              onClick={() => (close(), !sync.busy && void sync.run())}
            />
          )}
        </Menu>
        <button className="btn btn-secondary" onClick={() => setCreating(true)}>
          <Plus size={14} />
          <span className="btn-label">New repo</span>
        </button>
        {extra}
      </header>
      <div className="view-body view-list view-projects">
        <ErrorBanner error={res.error ?? (sync.error ? { kind: "failed", message: sync.error } : null)} />
        {tab === "all" && !q && (
          <div className="proj-filters">
            {(
              [
                ["all", "Active & recent"],
                ["ec2", "On EC2"],
                ["mac", "On Mac"],
                ["forks", "Forks"],
                ["archived", "Archived"],
              ] as [AllFilter, string][]
            ).map(([id, label]) => (
              <button key={id} className={`pill pill-btn ${allFilter === id ? "on" : ""}`} onClick={() => setAllFilter(id)}>
                {label}
              </button>
            ))}
          </div>
        )}
        {!res.data && !res.error && (
          <div className="list">
            <div className="group-head skeleton" />
          </div>
        )}
        {res.data && visible.length === 0 && (
          <div className="view-empty">
            <p>{q ? "No matching repositories" : tab === "active" ? "No active projects yet. Pin a repo or add a backlog task." : "No repositories synced yet."}</p>
            {tab === "active" && !q && projects.length > 0 && (
              <Button variant="secondary" onClick={() => setTab("all")}>
                Browse all {projects.length} repos
              </Button>
            )}
          </div>
        )}
        {res.data && visible.length > 0 && (
          <div className="list">
            {visible.map((p) => {
              const st = stats.get(p.full_name) ?? { live: [], backlog: [], done: [], blocked: 0 };
              return (
                <div
                  key={p.full_name}
                  role="button"
                  tabIndex={0}
                  className="row proj-row"
                  onClick={() => onSelect(p.full_name)}
                  onKeyDown={(e) => e.key === "Enter" && e.target === e.currentTarget && onSelect(p.full_name)}
                >
                  <span className="proj-icon">
                    {p.private ? <LockSimple size={14} className="muted" /> : <FolderSimple size={14} className="muted" />}
                  </span>
                  <span className="row-text">
                    <span className="row-title proj-title">
                      <span>{p.name}</span>
                      {ciDot(p.ci_status)}
                      {p.archived && <span className="pill">Archived</span>}
                      {p.fork && <span className="pill">Fork</span>}
                    </span>
                    {p.description && <span className="row-sub">{p.description}</span>}
                  </span>
                  <span className="proj-badges">
                    {st.live.length > 0 && (
                      <span className="pill" title={`${st.live.length} active agent${st.live.length === 1 ? "" : "s"}`}>
                        <i className="pill-dot" style={{ background: st.blocked > 0 ? "var(--orange)" : "var(--yellow)" }} />
                        {st.live.length}
                      </span>
                    )}
                    {p.open_prs.length > 0 && (
                      <span className="pill" title={`${p.open_prs.length} open PR${p.open_prs.length === 1 ? "" : "s"}`}>
                        <GitPullRequest size={12} className="pr-icon pr-open" />
                        {p.open_prs.length}
                      </span>
                    )}
                    {st.backlog.length > 0 && (
                      <span className="pill" title={`${st.backlog.length} backlog task${st.backlog.length === 1 ? "" : "s"}`}>
                        <StatusIcon status="backlog" size={11} />
                        {st.backlog.length}
                      </span>
                    )}
                    {p.hosts.map((h) => (
                      <span key={h} className="pill round hide-sm" title={`Cloned on ${hostName(h)}`}>
                        <HostIcon host={h} size={11} />
                      </span>
                    ))}
                  </span>
                  <span className="row-meta row-time hide-sm">{ago(p.pushed_at)}</span>
                  <IconButton
                    label={p.pinned ? "Unpin project" : "Pin project"}
                    className={`small proj-pin ${p.pinned ? "on" : ""}`}
                    onClick={(e) => pinToggle(p, e)}
                  >
                    <PushPin size={14} weight={p.pinned ? "fill" : "regular"} />
                  </IconButton>
                </div>
              );
            })}
          </div>
        )}
      </div>
      {modal.value && (
        <NewRepoModal
          api={api}
          leaving={modal.leaving}
          onClose={() => setCreating(false)}
          onCreated={({ project, task }) => {
            setCreating(false);
            res.refresh();
            onTasksChanged();
            if (task && task.status !== "backlog") {
              onOpenTask(task.id);
            } else {
              onSelect(project.full_name);
            }
          }}
        />
      )}
    </>
  );
}

function ProjectDetail({
  api,
  project: p,
  liveTasks,
  backlog,
  done,
  onBack,
  onOpenTask,
  onNewTask,
  onTasksChanged,
  onProjectUpdated,
  extra,
}: {
  api: Api;
  project: Project;
  liveTasks: Task[];
  backlog: Task[];
  done: Task[];
  onBack: () => void;
  onOpenTask: (id: number) => void;
  onNewTask: (opts: { repo?: string; backlog?: boolean }) => void;
  onTasksChanged: () => void;
  onProjectUpdated: (p: Project) => void;
  extra: ReactNode;
}) {
  useEscape(onBack, true, { page: true });
  const agents = useResource((signal) => api.agents(signal), { key: "agents" }).data ?? [];
  const [draft, setDraft] = useState("");
  const [showDone, setShowDone] = useState(false);
  const [busyItems, setBusyItems] = useState<Set<string>>(() => new Set());

  const runItem = (key: string, fn: () => Promise<void>) => {
    if (busyItems.has(key)) return;
    setBusyItems((s) => new Set(s).add(key));
    void fn()
      .catch((e) => toast(toLoadError(e).message))
      .finally(() =>
        setBusyItems((s) => {
          const next = new Set(s);
          next.delete(key);
          return next;
        }),
      );
  };

  const refreshOne = useAction(async () => {
    try {
      const updated = await api.refreshProject(p.full_name);
      onProjectUpdated(updated);
      toast({ text: `Refreshed ${p.name}` });
    } catch (e) {
      toast(toLoadError(e).message);
      throw e;
    }
  });

  const addBacklog = useAction(async () => {
    const goal = draft.trim();
    if (!goal) return;
    try {
      await api.create({ goal, kind: "durable", repo: p.full_name, backlog: true });
      setDraft("");
      onTasksChanged();
    } catch (e) {
      toast(toLoadError(e).message);
      throw e;
    }
  });

  const updatePref = (patch: { pinned?: boolean; default_host?: string; default_agent?: string }) =>
    void api.updateProject(p.full_name, patch).then(onProjectUpdated, (e) => toast(toLoadError(e).message));

  const startBacklog = (id: number) =>
    runItem(`task:${id}`, async () => {
      await api.startTask(id);
      onTasksChanged();
      toast({ text: `Started task #${id}` });
    });

  const deleteBacklog = (id: number) => {
    if (!confirm(`Delete backlog task #${id}?`)) return;
    runItem(`task:${id}`, async () => {
      await api.deleteTask(id);
      onTasksChanged();
      toast({ text: `Deleted #${id}` });
    });
  };

  const mergePR = (pr: ProjectPR) => {
    if (!confirm(`Squash and merge ${p.name}#${pr.number} (${pr.title})?`)) return;
    runItem(`pr:${pr.number}`, async () => {
      const r = await api.mergePR(p.full_name, pr.number, "squash");
      if (r.project) onProjectUpdated(r.project);
      onTasksChanged();
      toast({ text: `Merged #${pr.number}` });
    });
  };

  const closePR = (pr: ProjectPR) => {
    if (!confirm(`Close PR #${pr.number} without merging?`)) return;
    runItem(`pr:${pr.number}`, async () => {
      const r = await api.closePR(p.full_name, pr.number);
      if (r.project) onProjectUpdated(r.project);
      toast({ text: `Closed #${pr.number}` });
    });
  };

  const removeWorktree = (t: Task) => {
    if (!confirm(`Remove kept worktree for #${t.id}? Unpushed changes will be lost.`)) return;
    runItem(`wt:${t.id}`, async () => {
      const r = await api.removeWorktree(t.id);
      onTasksChanged();
      toast({ text: r.message });
    });
  };

  const githubURL = `https://github.com/${p.full_name}`;

  return (
    <>
      <header className="view-head">
        <IconButton label="Back to Projects (Esc)" onClick={onBack}>
          <CaretLeft size={16} />
        </IconButton>
        <button className="crumb hide-sm" onClick={onBack}>
          Projects
        </button>
        <CaretRight size={10} className="crumb-sep hide-sm" />
        <h1 className="view-title">{p.name}</h1>
        {ciDot(p.ci_status)}
        <span className="grow" />
        <IconButton label={p.pinned ? "Unpin" : "Pin"} className={p.pinned ? "on" : ""} onClick={() => updatePref({ pinned: !p.pinned })}>
          <PushPin size={15} weight={p.pinned ? "fill" : "regular"} />
        </IconButton>
        <IconButton label="Refresh from GitHub" className="hide-sm" disabled={refreshOne.busy} onClick={() => void refreshOne.run()}>
          <ArrowClockwise size={15} className={refreshOne.busy ? "spin" : ""} />
        </IconButton>
        <a className="icon-btn hide-sm" href={githubURL} target="_blank" rel="noreferrer" aria-label="Open on GitHub" title="Open on GitHub">
          <ArrowSquareOut size={15} />
        </a>
        {p.homepage && (
          <a className="icon-btn hide-sm" href={p.homepage} target="_blank" rel="noreferrer" aria-label="Open homepage" title={p.homepage}>
            <Globe size={15} />
          </a>
        )}
        <Menu
          align="end"
          button={(_o, toggle) => (
            <IconButton label="Repository actions" className="mobile-only" onClick={toggle}>
              <DotsThreeVertical size={16} weight="bold" />
            </IconButton>
          )}
        >
          {(close) => (
            <>
              <MenuItem
                icon={<ArrowClockwise size={14} className={refreshOne.busy ? "spin" : ""} />}
                label={refreshOne.busy ? "Refreshing…" : "Refresh from GitHub"}
                onClick={() => (close(), !refreshOne.busy && void refreshOne.run())}
              />
              <MenuItem
                icon={<ArrowSquareOut size={14} />}
                label="Open on GitHub"
                onClick={() => (close(), window.open(githubURL, "_blank", "noreferrer"))}
              />
              {p.homepage && (
                <MenuItem
                  icon={<Globe size={14} />}
                  label="Open homepage"
                  onClick={() => (close(), window.open(p.homepage, "_blank", "noreferrer"))}
                />
              )}
            </>
          )}
        </Menu>
        <Button variant="primary" onClick={() => onNewTask({ repo: p.full_name })}>
          <Plus size={14} />
          <span className="btn-label">New agent</span>
        </Button>
        {extra}
      </header>
      <div className="view-body view-list view-proj-detail">
        <div className="proj-meta-bar">
          {p.description && <p className="proj-desc">{p.description}</p>}
          <div className="proj-props">
            <span className="pill">
              <GitBranch size={12} />
              {p.default_branch}
            </span>
            {p.hosts.map((h) => (
              <span key={h} className="pill">
                <HostIcon host={h} size={12} />
                {hostName(h)}
              </span>
            ))}
            <Menu
              button={(_o, toggle) => (
                <button type="button" className="pill pill-btn" onClick={toggle}>
                  <HostIcon host={p.default_host || "ec2"} size={12} />
                  Default host: {p.default_host ? hostName(p.default_host) : "Auto"}
                </button>
              )}
            >
              {(close) => (
                <>
                  <MenuItem label="Auto (EC2)" checked={!p.default_host} onClick={() => (updatePref({ default_host: "" }), close())} />
                  {HOSTS.map((h) => (
                    <MenuItem
                      key={h.id}
                      icon={<HostIcon host={h.id} size={14} />}
                      label={h.name}
                      checked={p.default_host === h.id}
                      onClick={() => (updatePref({ default_host: h.id }), close())}
                    />
                  ))}
                </>
              )}
            </Menu>
            {agents.length > 0 && (
              <Menu
                button={(_o, toggle) => (
                  <button type="button" className="pill pill-btn" onClick={toggle}>
                    <Robot size={12} />
                    Default agent: {agents.find((a) => a.id === p.default_agent)?.name ?? "Global"}
                  </button>
                )}
              >
                {(close) => (
                  <>
                    <MenuItem label="Global default" checked={!p.default_agent} onClick={() => (updatePref({ default_agent: "" }), close())} />
                    {agents.map((a) => (
                      <MenuItem
                        key={a.id}
                        icon={<Robot size={14} />}
                        label={a.name}
                        checked={p.default_agent === a.id}
                        onClick={() => (updatePref({ default_agent: a.id }), close())}
                      />
                    ))}
                  </>
                )}
              </Menu>
            )}
          </div>
        </div>

        <div className="list">
          {liveTasks.length > 0 && (
            <section>
              <div className="group-head">
                <StatusIcon status={liveTasks.some((t) => t.status === "blocked") ? "blocked" : "running"} />
                <span className="group-title">Active agents</span>
                <span className="count">{liveTasks.length}</span>
              </div>
              {liveTasks.map((t) => (
                <button key={t.id} className="row" onClick={() => onOpenTask(t.id)}>
                  <StatusIcon status={t.status} />
                  <span className="row-key">#{t.id}</span>
                  <span className="row-text">
                    <span className="row-title">{t.title ?? t.goal}</span>
                    <span className="row-sub">{askOf(t) ?? t.progress ?? t.branch ?? ""}</span>
                  </span>
                  <span className="row-meta hide-sm row-kind">
                    <HostIcon host={t.host} size={12} />
                    {agentName(t)}
                  </span>
                  <span className="row-meta row-time">{ago(t.started_at ?? t.created_at)}</span>
                </button>
              ))}
            </section>
          )}

          {p.open_prs.length > 0 && (
            <section>
              <div className="group-head">
                <GitPullRequest size={14} className="pr-icon pr-open" />
                <span className="group-title">Open pull requests</span>
                <span className="count">{p.open_prs.length}</span>
              </div>
              {p.open_prs.map((pr) => (
                <div key={pr.number} className="row proj-pr-row">
                  <GitPullRequest size={14} className={`pr-icon pr-${pr.state}`} />
                  <span className="row-key">#{pr.number}</span>
                  <a className="row-text proj-pr-link" href={pr.url} target="_blank" rel="noreferrer">
                    <span className="row-title">{pr.title}</span>
                    <span className="row-sub mono">{pr.branch}</span>
                  </a>
                  {prChecksIcon(pr)}
                  <Button variant="secondary" className="small" disabled={busyItems.has(`pr:${pr.number}`)} onClick={() => mergePR(pr)}>
                    <GitMerge size={13} />
                    <span className="btn-label">Merge</span>
                  </Button>
                  <IconButton label="Close PR" className="small" disabled={busyItems.has(`pr:${pr.number}`)} onClick={() => closePR(pr)}>
                    <X size={13} />
                  </IconButton>
                </div>
              ))}
            </section>
          )}

          <section>
            <div className="group-head">
              <StatusIcon status="backlog" />
              <span className="group-title">Backlog</span>
              <span className="count">{backlog.length}</span>
              <span className="column-actions">
                <IconButton label="New backlog task with options" className="small" onClick={() => onNewTask({ repo: p.full_name, backlog: true })}>
                  <Plus size={14} />
                </IconButton>
              </span>
            </div>
            <form
              className="proj-add"
              onSubmit={(e: FormEvent) => {
                e.preventDefault();
                if (draft.trim()) void addBacklog.run();
              }}
            >
              <input
                value={draft}
                onChange={(e) => setDraft(e.target.value)}
                placeholder={`Add a backlog task for ${p.name}…`}
                disabled={addBacklog.busy}
              />
              <Button variant="secondary" type="submit" disabled={addBacklog.busy || !draft.trim()}>
                Add
              </Button>
            </form>
            {backlog.map((t) => (
              <div
                key={t.id}
                role="button"
                tabIndex={0}
                className="row proj-backlog-row"
                onClick={() => onOpenTask(t.id)}
                onKeyDown={(e) => e.key === "Enter" && e.target === e.currentTarget && onOpenTask(t.id)}
              >
                <StatusIcon status="backlog" />
                <span className="row-key">#{t.id}</span>
                <span className="row-text">
                  <span className="row-title">{t.title ?? t.goal}</span>
                </span>
                <span className="row-meta hide-sm row-kind">
                  <HostIcon host={t.host} size={12} />
                  {agentName(t)}
                </span>
                <Button
                  variant="secondary"
                  className="small"
                  disabled={busyItems.has(`task:${t.id}`)}
                  onClick={(e) => {
                    e.stopPropagation();
                    startBacklog(t.id);
                  }}
                >
                  <Play size={12} weight="fill" />
                  <span className="btn-label">Start</span>
                </Button>
                <IconButton
                  label="Delete backlog task"
                  className="small"
                  disabled={busyItems.has(`task:${t.id}`)}
                  onClick={(e) => {
                    e.stopPropagation();
                    deleteBacklog(t.id);
                  }}
                >
                  <Trash size={13} />
                </IconButton>
              </div>
            ))}
            {backlog.length === 0 && <p className="list-empty">No backlog tasks yet</p>}
          </section>

          {done.length > 0 && (
            <section>
              <button className="group-head proj-toggle" onClick={() => setShowDone(!showDone)}>
                <StatusIcon status="done" />
                <span className="group-title">Recent finished</span>
                <span className="count">{done.length}</span>
                <span className="grow" />
                <span className="muted">{showDone ? "Hide" : "Show"}</span>
              </button>
              {showDone &&
                done.slice(0, 20).map((t) => (
                  <div
                    key={t.id}
                    role="button"
                    tabIndex={0}
                    className="row"
                    onClick={() => onOpenTask(t.id)}
                    onKeyDown={(e) => e.key === "Enter" && e.target === e.currentTarget && onOpenTask(t.id)}
                  >
                    <StatusIcon status={t.status} />
                    <span className="row-key">#{t.id}</span>
                    <span className="row-text">
                      <span className="row-title">{t.title ?? t.goal}</span>
                      {t.worktree_state === "kept" && <span className="row-sub">Worktree kept (unpushed changes)</span>}
                    </span>
                    {t.worktree_state === "kept" && (
                      <Button
                        variant="secondary"
                        className="small"
                        disabled={busyItems.has(`wt:${t.id}`)}
                        onClick={(e) => {
                          e.stopPropagation();
                          removeWorktree(t);
                        }}
                      >
                        <Trash size={12} />
                        Remove worktree
                      </Button>
                    )}
                    <span className="row-meta row-time">{ago(t.finished_at ?? t.created_at)}</span>
                  </div>
                ))}
            </section>
          )}
        </div>
      </div>
    </>
  );
}

function NewRepoModal({
  api,
  leaving,
  onClose,
  onCreated,
}: {
  api: Api;
  leaving: boolean;
  onClose: () => void;
  onCreated: (res: { project: Project; task?: Task }) => void;
}) {
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [priv, setPriv] = useState(true);
  const [host, setHost] = useState<Host>("ec2");
  const [goal, setGoal] = useState("");
  const [backlog, setBacklog] = useState(false);

  const create = useAction(async () => {
    const r = await api.createProject({
      name: name.trim(),
      description: description.trim() || undefined,
      private: priv,
      pinned: true,
      default_host: host,
      goal: goal.trim() || undefined,
      backlog,
      host,
    });
    if (r.task_error) toast({ text: `Repo created, but task failed: ${r.task_error}` });
    onCreated(r);
  });

  useEscape(onClose);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (name.trim()) void create.run();
  };

  return (
    <>
      <div className={`scrim ${leaving ? "leaving" : ""}`} onClick={onClose} />
      <form className={`modal ${leaving ? "leaving" : ""}`} onSubmit={submit} role="dialog" aria-label="New repository">
        <header className="modal-head">
          <span className="pill">
            <FolderSimple size={13} />
            Projects
          </span>
          <CaretRight size={10} className="crumb-sep" />
          <span className="modal-title">New repository</span>
          <span className="grow" />
          <IconButton label="Close (Esc)" onClick={onClose}>
            <X size={15} />
          </IconButton>
        </header>
        <div className="proj-modal-fields">
          <label className="proj-field">
            <span className="prop-label">Repository name</span>
            <input autoFocus value={name} onChange={(e) => setName(e.target.value)} placeholder="my-new-project" required />
          </label>
          <label className="proj-field">
            <span className="prop-label">Description (optional)</span>
            <input value={description} onChange={(e) => setDescription(e.target.value)} placeholder="Short summary" />
          </label>
          <label className="proj-field">
            <span className="prop-label">First task (optional)</span>
            <textarea
              rows={3}
              value={goal}
              onChange={(e) => setGoal(e.target.value)}
              placeholder="Leave blank to just create the repo, or describe the first agent task"
            />
          </label>
        </div>
        <div className="modal-props">
          <button type="button" className="pill pill-btn" onClick={() => setPriv(!priv)}>
            {priv ? <LockSimple size={13} /> : <Globe size={13} />}
            {priv ? "Private" : "Public"}
          </button>
          <Menu
            button={(_o, toggle) => (
              <button type="button" className="pill pill-btn" onClick={toggle}>
                <HostIcon host={host} size={13} />
                {hostName(host)}
              </button>
            )}
          >
            {(close) =>
              HOSTS.map((h) => (
                <MenuItem key={h.id} icon={<HostIcon host={h.id} size={14} />} label={h.name} checked={host === h.id} onClick={() => (setHost(h.id), close())} />
              ))
            }
          </Menu>
          {goal.trim() && (
            <button type="button" className="pill pill-btn" onClick={() => setBacklog(!backlog)}>
              <StatusIcon status={backlog ? "backlog" : "queued"} size={12} />
              {backlog ? "Save to backlog" : "Start agent now"}
            </button>
          )}
        </div>
        <footer className="modal-foot">
          {create.error && <p className="form-error">{create.error}</p>}
          <span className="grow" />
          <Button variant="primary" type="submit" disabled={create.busy || !name.trim()}>
            {goal.trim() ? (backlog ? "Create & save task" : "Create & start agent") : "Create repository"}
          </Button>
        </footer>
      </form>
    </>
  );
}
