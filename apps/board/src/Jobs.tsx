import { ArrowSquareOut, CaretDown, CaretUp, Check, Copy, Globe, MagnifyingGlass, Plus, Star, Trash, UploadSimple, X } from "@phosphor-icons/react";
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { Api, FillReport, Job, JobAccount, JobMove, JobProfile } from "./api.ts";
import { PROFILE_FIELDS } from "./jobfields.ts";
import { ToastBar, type Toast } from "./Tasks.tsx";
import { ago, IconButton, Menu, MenuItem, Resizer, usePoll } from "./ui.tsx";

export const STAGE: Record<string, string> = {
  new: "New",
  saved: "Saved",
  filling: "Filling",
  review: "Ready to review",
  fill_failed: "Couldn't fill",
  applied: "Applied",
  assessment: "Assessment",
  interviewing: "Interviewing",
  offer: "Offer",
  accepted: "Accepted",
  declined: "Declined",
  rejected: "Rejected",
  withdrawn: "Withdrawn",
  skipped: "Skipped",
};

/** Groups of stages the filter offers, each a view of the pipeline. */
const FILTERS: { id: string; label: string; stages: string[] }[] = [
  { id: "todo", label: "To apply", stages: ["new", "saved", "filling", "review", "fill_failed"] },
  { id: "review", label: "Ready to review", stages: ["review"] },
  { id: "active", label: "In progress", stages: ["applied", "assessment", "interviewing", "offer"] },
  { id: "closed", label: "Closed", stages: ["accepted", "declined", "rejected", "withdrawn"] },
  { id: "skipped", label: "Skipped", stages: ["skipped"] },
  { id: "all", label: "All", stages: [] },
];

type Sort = { by: "company" | "title" | "location" | "found" | "stage"; desc: boolean };

const found = (j: Job) => j.posted_at ?? j.found_at;
const canFill = (j: Job, moves: Record<string, string[]>) => (moves[j.stage] ?? []).includes("filling");

/** Every job the watcher found or Hanz added, as a table to work through, with the
 *  selected one beside it. */
export function JobsView({ api, onTakeOver, extra }: { api: Api; onTakeOver: (tab: string) => void; extra: ReactNode }) {
  const [tab, setTab] = useState<"jobs" | "profile">("jobs");
  const poll = usePoll(() => api.jobs(), 5000, "jobs");
  const [jobs, setJobs] = useState<Job[] | null>(null);
  useEffect(() => {
    if (poll.data) setJobs(poll.data.jobs);
  }, [poll.data]);
  const moves = poll.data?.moves ?? {};
  const [filter, setFilter] = useState("todo");
  const [q, setQ] = useState("");
  const [sort, setSort] = useState<Sort>({ by: "found", desc: true });
  const [open, setOpen] = useState<number | null>(() => Number(new URLSearchParams(location.search).get("job")) || null);
  const [picked, setPicked] = useState<Set<number>>(new Set());
  const [toast, setToast] = useState<Toast | null>(null);

  const all = jobs ?? [];
  const counts = useMemo(() => Object.fromEntries(FILTERS.map((f) => [f.id, f.stages.length ? all.filter((j) => f.stages.includes(j.stage)).length : all.length])), [all]);
  const shown = useMemo(() => {
    const f = FILTERS.find((x) => x.id === filter)!;
    const s = q.trim().toLowerCase();
    const list = all.filter((j) => (!f.stages.length || f.stages.includes(j.stage)) && (!s || `${j.company} ${j.title} ${j.location} ${j.notes}`.toLowerCase().includes(s)));
    const key = (j: Job) => (sort.by === "found" ? found(j) : sort.by === "stage" ? String(Object.keys(STAGE).indexOf(j.stage)).padStart(2, "0") : j[sort.by].toLowerCase());
    list.sort((a, b) => (Number(b.starred) - Number(a.starred)) || (sort.desc ? key(b).localeCompare(key(a)) : key(a).localeCompare(key(b))));
    return list;
  }, [all, filter, q, sort]);
  const current = all.find((j) => j.id === open) ?? null;
  useEffect(() => {
    const u = new URL(location.href);
    if (open) u.searchParams.set("job", String(open));
    else u.searchParams.delete("job");
    history.replaceState(history.state, "", u);
  }, [open]);

  const patch = (j: Job) => setJobs((l) => l?.map((x) => (x.id === j.id ? j : x)) ?? l);
  const failed = (e: Error) => setToast({ text: e.message });
  const move = (j: Job, stage: string) => {
    const before = j.stage;
    patch({ ...j, stage });
    api.moveJob(j.id, stage).then(
      (r) => {
        patch(r.job);
        setToast({ text: `${j.company}: ${STAGE[stage]}`, undo: (moves[stage] ?? []).includes(before) ? () => void api.moveJob(j.id, before).then((x) => patch(x.job), failed) : undefined });
      },
      (e: Error) => (patch(j), failed(e)),
    );
  };
  const fill = (j: Job) => {
    patch({ ...j, stage: "filling" });
    api.fillJob(j.id).then((r) => patch(r.job), (e: Error) => (patch(j), failed(e)));
  };
  const star = (j: Job) => {
    patch({ ...j, starred: !j.starred });
    api.editJob(j.id, { starred: !j.starred }).then((r) => patch(r.job), failed);
  };
  const bulk = (what: "fill" | "skip") => {
    const list = all.filter((j) => picked.has(j.id) && (what === "fill" ? canFill(j, moves) : (moves[j.stage] ?? []).includes("skipped")));
    list.forEach((j) => (what === "fill" ? fill(j) : move(j, "skipped")));
    setPicked(new Set());
    setToast({ text: `${what === "fill" ? "Filling" : "Skipped"} ${list.length} job${list.length === 1 ? "" : "s"}` });
  };

  const table = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (tab !== "jobs") return;
    const k = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement;
      if (t.closest("input, textarea, [contenteditable], .modal, .menu") || e.metaKey || e.ctrlKey || e.altKey) return;
      const i = shown.findIndex((j) => j.id === open);
      const j = current;
      if (e.key === "j" || e.key === "ArrowDown") setOpen(shown[Math.min(shown.length - 1, i + 1)]?.id ?? null);
      else if (e.key === "k" || e.key === "ArrowUp") setOpen(shown[Math.max(0, i - 1)]?.id ?? null);
      else if (e.key === "f" && j && canFill(j, moves)) fill(j);
      else if (e.key === "s" && j && (moves[j.stage] ?? []).includes("skipped")) move(j, "skipped");
      else if (e.key === "a" && j && (moves[j.stage] ?? []).includes("applied")) move(j, "applied");
      else if (e.key === "Escape") setOpen(null);
      else return;
      e.preventDefault();
    };
    addEventListener("keydown", k);
    return () => removeEventListener("keydown", k);
  });
  useEffect(() => {
    table.current?.querySelector(".job-row.on")?.scrollIntoView({ block: "nearest" });
  }, [open]);

  const head = (by: Sort["by"], label: string) => (
    <button className={`th ${sort.by === by ? "on" : ""}`} onClick={() => setSort((s) => ({ by, desc: s.by === by ? !s.desc : by === "found" }))}>
      {label}
      {sort.by === by && (sort.desc ? <CaretDown size={10} /> : <CaretUp size={10} />)}
    </button>
  );

  return (
    <>
      <header className="view-head">
        <h1 className="view-title">Jobs</h1>
        <div className="tabs">
          <button className={tab === "jobs" ? "on" : ""} onClick={() => setTab("jobs")}>
            Pipeline
          </button>
          <button className={tab === "profile" ? "on" : ""} onClick={() => setTab("profile")}>
            Profile
          </button>
        </div>
        <span className="grow" />
        {tab === "jobs" && (
          <Menu
            align="end"
            button={(_o, toggle) => (
              <button className="btn btn-secondary" onClick={toggle}>
                <Plus size={14} />
                <span className="btn-label">Add job</span>
              </button>
            )}
          >
            {(close) => (
              <AddJob
                api={api}
                onAdded={(j, made) => {
                  close();
                  setJobs((l) => (l && made ? [j, ...l] : l));
                  setFilter("todo");
                  setOpen(j.id);
                  setToast({ text: made ? `Added ${j.company}` : `${j.company} is already here` });
                }}
              />
            )}
          </Menu>
        )}
        {extra}
      </header>
      {tab === "profile" ? (
        <div className="view-body">
          <ProfileForm api={api} />
        </div>
      ) : (
        <div className={`view-body jobs ${current ? "has-job" : ""}`}>
          <div className="jobs-main">
            <div className="jobs-bar">
              <div className="jobs-filters">
                {FILTERS.map((f) => (
                  <button key={f.id} className={`chip ${filter === f.id ? "on" : ""}`} onClick={() => setFilter(f.id)}>
                    {f.label}
                    <span className="count">{counts[f.id]}</span>
                  </button>
                ))}
              </div>
              <span className="grow" />
              {picked.size > 0 ? (
                <>
                  <span className="jobs-picked">{picked.size} selected</span>
                  <button className="btn btn-secondary small" onClick={() => bulk("fill")}>
                    Fill
                  </button>
                  <button className="btn btn-secondary small" onClick={() => bulk("skip")}>
                    Skip
                  </button>
                  <IconButton label="Clear selection" className="small" onClick={() => setPicked(new Set())}>
                    <X size={12} />
                  </IconButton>
                </>
              ) : (
                <label className="jobs-search">
                  <MagnifyingGlass size={13} />
                  <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search" />
                </label>
              )}
            </div>
            <div className="jobs-table" ref={table} role="grid">
              <div className="job-row job-head" role="row">
                <span className="job-pick">
                  <input
                    type="checkbox"
                    aria-label="Select all"
                    checked={shown.length > 0 && shown.every((j) => picked.has(j.id))}
                    onChange={(e) => setPicked(e.target.checked ? new Set(shown.map((j) => j.id)) : new Set())}
                  />
                </span>
                <span className="job-star" />
                {head("company", "Company")}
                {head("title", "Role")}
                {head("location", "Location")}
                {head("stage", "Stage")}
                {head("found", "Posted")}
              </div>
              {!jobs && !poll.error && <div className="jobs-skeleton" />}
              {poll.error && <p className="list-empty">{poll.error}</p>}
              {jobs && !shown.length && <p className="list-empty">{q ? "No jobs match" : "Nothing here"}</p>}
              {shown.map((j) => (
                <div key={j.id} role="row" className={`job-row ${j.id === open ? "on" : ""} ${j.stage === "skipped" ? "dim" : ""}`} onClick={() => setOpen(j.id)}>
                  <span className="job-pick" onClick={(e) => e.stopPropagation()}>
                    <input
                      type="checkbox"
                      aria-label={`Select ${j.company}`}
                      checked={picked.has(j.id)}
                      onChange={(e) => setPicked((s) => (e.target.checked ? new Set(s).add(j.id) : new Set([...s].filter((x) => x !== j.id))))}
                    />
                  </span>
                  <button className={`job-star ${j.starred ? "on" : ""}`} aria-label={j.starred ? "Unstar" : "Star"} onClick={(e) => (e.stopPropagation(), star(j))}>
                    <Star size={13} weight={j.starred ? "fill" : "regular"} />
                  </button>
                  <span className="job-company">{j.company}</span>
                  <span className="job-title">{j.title}</span>
                  <span className="job-loc">{j.location}</span>
                  <span className="job-stage-cell" onClick={(e) => e.stopPropagation()}>
                    <StagePill job={j} moves={moves} onMove={(s) => move(j, s)} onFill={() => fill(j)} />
                  </span>
                  <span className="job-found">{ago(found(j))}</span>
                </div>
              ))}
            </div>
          </div>
          {current && (
            <JobPane
              key={current.id}
              api={api}
              job={current}
              moves={moves}
              onClose={() => setOpen(null)}
              onMove={(s) => move(current, s)}
              onFill={() => fill(current)}
              onPatch={patch}
              onTakeOver={onTakeOver}
            />
          )}
        </div>
      )}
      <ToastBar toast={toast} onClose={() => setToast(null)} />
    </>
  );
}

function StagePill({ job, moves, onMove, onFill }: { job: Job; moves: Record<string, string[]>; onMove: (s: string) => void; onFill: () => void }) {
  const next = moves[job.stage] ?? [];
  return (
    <Menu
      button={(_o, toggle) => (
        <button className={`stage-pill stage-${job.stage}`} onClick={toggle} disabled={!next.length}>
          <span className="stage-dot" />
          {STAGE[job.stage] ?? job.stage}
        </button>
      )}
    >
      {(close) =>
        next.map((s) => <MenuItem key={s} label={s === "filling" ? "Fill application" : STAGE[s]} onClick={() => (close(), s === "filling" ? onFill() : onMove(s))} />)
      }
    </Menu>
  );
}

function AddJob({ api, onAdded }: { api: Api; onAdded: (j: Job, made: boolean) => void }) {
  const [url, setUrl] = useState("");
  const [title, setTitle] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  return (
    <form
      className="add-job"
      onSubmit={(e) => {
        e.preventDefault();
        setBusy(true);
        api.addJob({ url, title }).then((r) => onAdded(r.job, r.new), (err: Error) => setError(err.message)).finally(() => setBusy(false));
      }}
    >
      <input autoFocus className="setting-input" placeholder="Link to the posting" value={url} onChange={(e) => setUrl(e.target.value)} />
      <input className="setting-input" placeholder="Role (optional)" value={title} onChange={(e) => setTitle(e.target.value)} />
      {error && <div className="form-error">{error}</div>}
      <button className="btn btn-primary" disabled={!url.trim() || busy}>
        Add
      </button>
    </form>
  );
}

/** One job: what to do next, the fill's report, notes and history. */
function JobPane({
  api,
  job,
  moves,
  onClose,
  onMove,
  onFill,
  onPatch,
  onTakeOver,
}: {
  api: Api;
  job: Job;
  moves: Record<string, string[]>;
  onClose: () => void;
  onMove: (s: string) => void;
  onFill: () => void;
  onPatch: (j: Job) => void;
  onTakeOver: (tab: string) => void;
}) {
  const [history, setHistory] = useState<JobMove[]>([]);
  const [notes, setNotes] = useState(job.notes);
  const [account, setAccount] = useState<JobAccount | null>(null);
  const [copied, setCopied] = useState(false);
  const [tabGone, setTabGone] = useState(false);
  const takeOver = () =>
    api.browserTabs().then(
      (tabs) => (tabs.some((t) => t.id === job.tab) ? onTakeOver(job.tab) : setTabGone(true)),
      () => onTakeOver(job.tab),
    );
  useEffect(() => setTabGone(false), [job.tab]);
  useEffect(() => {
    api.job(job.id).then((r) => setHistory(r.history), () => {});
  }, [api, job.id, job.stage]);
  useEffect(() => {
    if (job.ats !== "workday") return;
    api.jobProfile().then((r) => setAccount(r.accounts.find((a) => job.url.includes(a.host)) ?? null), () => {});
  }, [api, job.ats, job.url, job.stage]);
  const report: FillReport | null = useMemo(() => {
    try {
      const r = job.fill_report ? (JSON.parse(job.fill_report) as FillReport | null) : null;
      return r && { ...r, rows: r.rows ?? [] };
    } catch {
      return null;
    }
  }, [job.fill_report]);
  const next = moves[job.stage] ?? [];
  const saveNotes = useCallback(() => {
    if (notes !== job.notes) api.editJob(job.id, { notes }).then((r) => onPatch(r.job), () => {});
  }, [api, job.id, job.notes, notes, onPatch]);
  const attention = report?.rows.filter((r) => r.status === "uncertain" || r.status === "failed" || (r.status === "skip" && r.required && r.reason !== "already filled")) ?? [];
  return (
    <aside className="job-pane">
      <Resizer name="job" edge="left" min={320} max={640} />
      <div className="job-pane-head">
        <span className={`stage-pill stage-${job.stage} static`}>
          <span className="stage-dot" />
          {STAGE[job.stage]}
        </span>
        <span className="grow" />
        {/^https?:/.test(job.url) && (
          <a className="icon-btn small" href={job.url} target="_blank" rel="noreferrer" aria-label="Open posting" title="Open posting">
            <ArrowSquareOut size={14} />
          </a>
        )}
        <IconButton label="Close (Esc)" className="small" onClick={onClose}>
          <X size={14} />
        </IconButton>
      </div>
      <div className="job-pane-body">
        <div className="job-company-big">{job.company}</div>
        <h2 className="job-title-big">{job.title}</h2>
        <div className="job-meta">
          {[job.location, job.ats && job.ats[0].toUpperCase() + job.ats.slice(1), job.applied_at ? `Applied ${new Date(job.applied_at).toLocaleDateString([], { month: "short", day: "numeric" })}` : `Posted ${ago(found(job)).toLowerCase()}`, job.source === "sheet" ? "from your sheet" : job.source !== "manual" ? `via ${job.source}` : "added by you"]
            .filter(Boolean)
            .join(" · ")}
        </div>

        <div className="job-actions">
          {next.includes("filling") && (
            <button className="btn btn-primary" onClick={onFill}>
              {job.stage === "review" ? "Fill again" : "Fill application"}
              <kbd>F</kbd>
            </button>
          )}
          {job.stage === "filling" && <span className="job-filling">Filling in the server's browser…</span>}
          {job.tab && !tabGone && (job.stage === "review" || job.stage === "fill_failed" || job.stage === "filling") && (
            <button className="btn btn-secondary" onClick={() => void takeOver()}>
              <Globe size={14} />
              Take over
            </button>
          )}
          {next.includes("applied") && (
            <button className="btn btn-secondary" onClick={() => onMove("applied")}>
              <Check size={14} />
              Mark applied
              <kbd>A</kbd>
            </button>
          )}
          {next
            .filter((s) => !["filling", "applied"].includes(s))
            .map((s) => (
              <button key={s} className="btn btn-subtle" onClick={() => onMove(s)}>
                {STAGE[s]}
              </button>
            ))}
        </div>

        {tabGone && <div className="callout job-error">Its tab was closed. Fill it again to reopen it.</div>}
        {job.fill_error && <div className="callout job-error">{job.fill_error}</div>}

        {report && (
          <section className="job-section">
            <div className="job-section-head">
              <span>Fill</span>
              <span className="muted">
                {report.filled} filled{report.check ? ` · ${report.check} to check` : ""}
                {report.needs ? ` · ${report.needs} need you` : ""}
              </span>
            </div>
            {attention.length > 0 && (
              <div className="fill-rows">
                {attention.map((r, i) => (
                  <div key={i} className={`fill-row ${r.status}`}>
                    <span className="fill-label">{r.label}</span>
                    <span className="fill-why">{r.status === "skip" ? "Needs you" : r.status === "failed" ? "Didn't take" : `Check: ${r.value}`}</span>
                  </div>
                ))}
              </div>
            )}
            <details className="fill-all">
              <summary>Every field</summary>
              {report.rows.map((r, i) => (
                <div key={i} className={`fill-row ${r.status}`}>
                  <span className="fill-label">{r.label}</span>
                  <span className="fill-why">{r.status === "filled" ? r.value : r.reason || r.status}</span>
                </div>
              ))}
            </details>
          </section>
        )}

        {account && (
          <section className="job-section">
            <div className="job-section-head">
              <span>Workday account</span>
            </div>
            <div className="account-row">
              <span>{account.email}</span>
              <button className="btn btn-subtle small" onClick={() => void navigator.clipboard.writeText(account.password).then(() => setCopied(true))}>
                <Copy size={12} />
                {copied ? "Copied" : "Copy password"}
              </button>
            </div>
          </section>
        )}

        <section className="job-section">
          <div className="job-section-head">
            <span>Notes</span>
          </div>
          <textarea className="job-notes" value={notes} placeholder="Referral, recruiter, deadline…" onChange={(e) => setNotes(e.target.value)} onBlur={saveNotes} rows={3} />
        </section>

        {history.length > 0 && (
          <section className="job-section">
            <div className="job-section-head">
              <span>History</span>
            </div>
            {[...history].reverse().map((h, i) => (
              <div key={i} className="job-history">
                <span>{STAGE[h.to]}</span>
                {h.note && <span className="muted">{h.note}</span>}
                <span className="grow" />
                <span className="muted">{ago(h.at)}</span>
              </div>
            ))}
          </section>
        )}
      </div>
    </aside>
  );
}

/** What the filler knows about Hanz: the extension's profile fields, documents, where he
 *  can work, and answers to questions forms keep asking. Saves as he goes. */
function ProfileForm({ api }: { api: Api }) {
  const [p, setP] = useState<JobProfile | null>(null);
  const [accounts, setAccounts] = useState<JobAccount[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  useEffect(() => {
    api.jobProfile().then((r) => (setP(r.profile), setAccounts(r.accounts)), (e: Error) => setError(e.message));
  }, [api]);
  const save = (next: JobProfile) => {
    setP(next);
    setSaved(false);
    api.saveJobProfile(next).then(
      (r) => (setP(r.profile), setSaved(true), setError(null)),
      (e: Error) => setError(e.message),
    );
  };
  if (!p) return <div className="page">{error && <div className="banner">{error}</div>}</div>;
  const sections = [...new Set(PROFILE_FIELDS.map((f) => f.section))];
  const upload = (key: string) => (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    const reader = new FileReader();
    reader.onload = () => save({ ...p, files: { ...p.files, [key]: { name: file.name, type: file.type || "application/pdf", data: String(reader.result).split(",")[1] } } });
    reader.readAsDataURL(file);
  };
  return (
    <div className="page profile">
      {error && <div className="banner">{error}</div>}
      <section className="profile-section">
        <h2>Documents</h2>
        {(["resume", "cover_letter"] as const).map((k) => (
          <div key={k} className="profile-row">
            <label>{k === "resume" ? "Resume" : "Cover letter"}</label>
            <div className="profile-file">
              {p.files[k] ? <span>{p.files[k].name}</span> : <span className="muted">None</span>}
              <label className="btn btn-secondary small">
                <UploadSimple size={12} />
                {p.files[k] ? "Replace" : "Upload"}
                <input type="file" accept=".pdf,.doc,.docx" hidden onChange={upload(k)} />
              </label>
              {p.files[k] && (
                <IconButton label="Remove" className="small" onClick={() => save({ ...p, files: Object.fromEntries(Object.entries(p.files).filter(([x]) => x !== k)) })}>
                  <Trash size={12} />
                </IconButton>
              )}
            </div>
          </div>
        ))}
      </section>
      {sections.map((s) => (
        <section key={s} className="profile-section">
          <h2>{s}</h2>
          {PROFILE_FIELDS.filter((f) => f.section === s).map((f) => (
            <div key={f.key} className="profile-row">
              <label htmlFor={`pf-${f.key}`}>{f.label}</label>
              {f.options ? (
                <select
                  id={`pf-${f.key}`}
                  className="setting-input"
                  value={p.profile[f.key] ?? f.default ?? ""}
                  onChange={(e) => save({ ...p, profile: { ...p.profile, [f.key]: e.target.value } })}
                >
                  <option value="">Not set</option>
                  {f.options.map((o) => (
                    <option key={o}>{o}</option>
                  ))}
                </select>
              ) : (
                <ProfileInput id={`pf-${f.key}`} value={p.profile[f.key] ?? ""} placeholder={f.placeholder} type={f.input} onSave={(v) => save({ ...p, profile: { ...p.profile, [f.key]: v } })} />
              )}
            </div>
          ))}
        </section>
      ))}
      <section className="profile-section">
        <h2>Where you can work</h2>
        {p.workAuth.map((w, i) => (
          <div key={i} className="profile-row">
            <ProfileInput value={w.country} placeholder="Country" onSave={(v) => save({ ...p, workAuth: p.workAuth.map((x, j) => (j === i ? { ...x, country: v } : x)) })} />
            <div className="profile-file">
              <select className="setting-input" value={w.sponsorship || "No"} onChange={(e) => save({ ...p, workAuth: p.workAuth.map((x, j) => (j === i ? { ...x, sponsorship: e.target.value } : x)) })}>
                <option value="No">No sponsorship needed</option>
                <option value="Yes">Needs sponsorship</option>
              </select>
              <IconButton label="Remove" className="small" onClick={() => save({ ...p, workAuth: p.workAuth.filter((_, j) => j !== i) })}>
                <Trash size={12} />
              </IconButton>
            </div>
          </div>
        ))}
        <button className="btn btn-subtle small" onClick={() => setP({ ...p, workAuth: [...p.workAuth, { country: "", sponsorship: "No" }] })}>
          <Plus size={12} />
          Add country
        </button>
      </section>
      <section className="profile-section">
        <h2>Saved answers</h2>
        {p.customAnswers.map((a, i) => (
          <div key={i} className="profile-answer">
            <ProfileInput value={a.question} placeholder="Question" onSave={(v) => save({ ...p, customAnswers: p.customAnswers.map((x, j) => (j === i ? { ...x, question: v } : x)) })} />
            <ProfileInput value={a.answer} placeholder="Answer" area onSave={(v) => save({ ...p, customAnswers: p.customAnswers.map((x, j) => (j === i ? { ...x, answer: v } : x)) })} />
            <IconButton label="Remove" className="small" onClick={() => save({ ...p, customAnswers: p.customAnswers.filter((_, j) => j !== i) })}>
              <Trash size={12} />
            </IconButton>
          </div>
        ))}
        <button className="btn btn-subtle small" onClick={() => setP({ ...p, customAnswers: [...p.customAnswers, { question: "", answer: "" }] })}>
          <Plus size={12} />
          Add answer
        </button>
      </section>
      {accounts.length > 0 && (
        <section className="profile-section">
          <h2>Workday accounts</h2>
          {accounts.map((a) => (
            <div key={a.host} className="profile-row">
              <label>{a.host.split(".")[0]}</label>
              <div className="profile-file">
                <span>{a.email}</span>
                <button className="btn btn-subtle small" onClick={() => void navigator.clipboard.writeText(a.password)}>
                  <Copy size={12} />
                  Copy password
                </button>
              </div>
            </div>
          ))}
        </section>
      )}
      <div className="profile-saved">{saved ? "Saved" : ""}</div>
    </div>
  );
}

function ProfileInput({ id, value, placeholder, type, area, onSave }: { id?: string; value: string; placeholder?: string; type?: string; area?: boolean; onSave: (v: string) => void }) {
  const [v, setV] = useState(value);
  useEffect(() => setV(value), [value]);
  const commit = () => v !== value && onSave(v);
  return area ? (
    <textarea id={id} className="setting-input setting-area" rows={2} value={v} placeholder={placeholder} onChange={(e) => setV(e.target.value)} onBlur={commit} />
  ) : (
    <input id={id} className="setting-input" type={type === "number" ? "text" : type || "text"} inputMode={type === "number" ? "numeric" : undefined} value={v} placeholder={placeholder} onChange={(e) => setV(e.target.value)} onBlur={commit} onKeyDown={(e) => e.key === "Enter" && e.currentTarget.blur()} />
  );
}
