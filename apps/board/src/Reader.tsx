import { ArrowClockwise, ArrowSquareOut, CaretLeft, EnvelopeSimple, EnvelopeSimpleOpen, Plus, Star, Trash, UploadSimple } from "@phosphor-icons/react";
import { useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from "react";
import type { Api, ReaderEntry, ReaderFeed, ReaderFilter } from "./api.ts";
import { useAction, useEscape, useHotkey, useResource, useStored, type Resource } from "./hooks.ts";
import { usePrefs } from "./prefs.ts";
import { ago, ErrorBanner, IconButton, Resizer } from "./ui.tsx";

type Mode = ReaderFilter | "feeds";
const MODES: { id: Mode; label: string }[] = [
  { id: "unread", label: "Unread" },
  { id: "starred", label: "Starred" },
  { id: "all", label: "All" },
  { id: "feeds", label: "Feeds" },
];
type Entries = { total: number; entries: ReaderEntry[] };

const host = (u: string) => {
  try {
    return new URL(u).host.replace(/^www\./, "");
  } catch {
    return u;
  }
};

/** Hanz's feeds, through Miniflux on the box: what's new, one item open to read, and the
 *  feeds themselves. */
export function ReaderView({ api, extra }: { api: Api; extra: ReactNode }) {
  const [mode, setMode] = useStored<Mode>("reader-mode", "unread", (v) => MODES.some((m) => m.id === v));
  const filter: ReaderFilter = mode === "feeds" ? "unread" : mode;
  const entries = useResource(() => api.readerEntries(filter), { key: `reader-${filter}`, every: 300_000 });
  const feeds = useResource(() => Promise.all([api.readerFeeds(), api.readerCounts()]), { key: "reader-feeds", every: 300_000 });
  const file = useRef<HTMLInputElement>(null);

  const check = useAction(async () => {
    await api.readerRefresh();
    await new Promise((r) => setTimeout(r, 3000));
    entries.refresh();
    feeds.refresh();
  });
  const importOpml = useAction(async (f: File) => {
    await api.readerImport(await f.text());
    feeds.refresh();
    entries.refresh();
  });

  return (
    <>
      <header className="view-head">
        <h1 className="view-title">Reader</h1>
        <div className="tabs">
          {MODES.map((m) => (
            <button key={m.id} className={mode === m.id ? "on" : ""} onClick={() => setMode(m.id)}>
              {m.label}
            </button>
          ))}
        </div>
        <span className="grow" />
        {mode === "feeds" ? (
          <>
            <input
              ref={file}
              type="file"
              accept=".opml,.xml,text/xml,application/xml"
              hidden
              onChange={(e) => {
                const f = e.target.files?.[0];
                e.target.value = "";
                if (f) void importOpml.run(f);
              }}
            />
            <button className="btn btn-secondary hide-sm" disabled={importOpml.busy} onClick={() => file.current?.click()}>
              <UploadSimple size={14} />
              <span className="btn-label">Import OPML</span>
            </button>
          </>
        ) : (
          <IconButton label="Check feeds now" className="hide-sm" disabled={check.busy} onClick={() => void check.run()}>
            <ArrowClockwise size={15} />
          </IconButton>
        )}
        {extra}
      </header>
      <ErrorBanner error={mode === "feeds" ? (importOpml.error ?? feeds.error) : (check.error ?? entries.error)} />
      {mode === "feeds" ? (
        <Feeds api={api} feeds={feeds.data?.[0] ?? null} unread={feeds.data?.[1].unreads ?? {}} refresh={() => (feeds.refresh(), entries.refresh())} />
      ) : (
        <EntryList key={filter} api={api} filter={filter} entries={entries} />
      )}
    </>
  );
}

function EntryList({ api, filter, entries }: { api: Api; filter: ReaderFilter; entries: Resource<Entries> }) {
  const [openId, setOpenId] = useState<number | null>(null);
  const kept = useRef(new Map<number, ReaderEntry>());
  const seen = useRef(new Set<number>());
  const loaded = entries.data?.entries ?? [];
  for (const e of loaded) kept.current.set(e.id, e);
  const missing = [...seen.current].filter((id) => !loaded.some((e) => e.id === id)).map((id) => kept.current.get(id)!);
  const list = missing.length ? [...loaded, ...missing].sort((a, b) => b.published_at.localeCompare(a.published_at)) : loaded;
  const current = openId === null ? null : (list.find((e) => e.id === openId) ?? kept.current.get(openId) ?? null);
  const listRef = useRef<HTMLDivElement>(null);

  const patch = (id: number, c: Partial<ReaderEntry>) => (d: Entries) => ({ ...d, entries: d.entries.map((e) => (e.id === id ? { ...e, ...c } : e)) });
  const setStatus = (e: ReaderEntry, status: "read" | "unread") => {
    kept.current.set(e.id, { ...e, status });
    entries.mutate(patch(e.id, { status }));
    void api.readerMark([e.id], status).catch(() => {
      kept.current.set(e.id, e);
      entries.mutate(patch(e.id, { status: e.status }));
    });
  };
  const select = (e: ReaderEntry) => {
    seen.current.add(e.id);
    setOpenId(e.id);
    if (e.status === "unread") setStatus(e, "read");
    listRef.current?.querySelector(`[data-id="${e.id}"]`)?.scrollIntoView({ block: "nearest" });
  };
  const star = (e: ReaderEntry) => {
    kept.current.set(e.id, { ...e, starred: !e.starred });
    void entries.act(() => api.readerStar(e.id), patch(e.id, { starred: !e.starred })).catch(() => kept.current.set(e.id, e));
  };
  const markAll = useAction(async () => {
    const ids = list.filter((e) => e.status === "unread").map((e) => e.id);
    if (!ids.length) return;
    await entries.act(() => api.readerMark(ids, "read"), (d) => ({ ...d, entries: d.entries.map((e) => ({ ...e, status: "read" as const })) }));
    seen.current.clear();
    setOpenId(null);
  });

  const step = (by: number) => {
    const i = current ? list.findIndex((x) => x.id === current.id) : -1;
    const next = i === -1 ? list[0] : list[i + by];
    if (next) select(next);
  };
  useHotkey(["j", "ArrowDown"], () => step(1));
  useHotkey(["k", "ArrowUp"], () => step(-1));
  useHotkey("s", () => current && star(current), !!current);
  useHotkey("m", () => current && setStatus(current, current.status === "unread" ? "read" : "unread"), !!current);
  useHotkey("o", () => current && window.open(current.url, "_blank", "noreferrer"), !!current);
  useEscape(() => setOpenId(null), !!current, { page: true });

  const unread = list.filter((e) => e.status === "unread").length;
  return (
    <div className={`view-body reader ${current ? "has-entry" : ""}`}>
      <div className="reader-list" ref={listRef}>
        <Resizer name="reader" edge="right" min={260} max={560} />
        {filter === "unread" && unread > 0 && (
          <button className="reader-markall" disabled={markAll.busy} onClick={() => void markAll.run()}>
            Mark {unread} as read
          </button>
        )}
        {entries.data && !list.length && <p className="list-empty">{filter === "unread" ? "All caught up" : filter === "starred" ? "Nothing starred" : "No items"}</p>}
        {list.map((e) => (
          <button key={e.id} data-id={e.id} className={`reader-row ${current?.id === e.id ? "on" : ""} ${e.status === "unread" ? "unread" : ""}`} onClick={() => select(e)}>
            <span className="reader-row-title">{e.title || host(e.url)}</span>
            <span className="reader-row-sub">
              <span className="reader-row-feed">{e.feed.title}</span>
              {e.starred && <Star size={11} weight="fill" />}
              <span className="reader-row-time">{ago(e.published_at)}</span>
            </span>
          </button>
        ))}
      </div>
      <div className="reader-article">
        {current && (
          <>
            <div className="reader-bar">
              <IconButton label="Back" className="reader-back" onClick={() => setOpenId(null)}>
                <CaretLeft size={15} />
              </IconButton>
              <span className="grow" />
              <IconButton label={current.starred ? "Unstar (S)" : "Star (S)"} onClick={() => star(current)}>
                <Star size={15} weight={current.starred ? "fill" : "regular"} />
              </IconButton>
              <IconButton
                label={current.status === "unread" ? "Mark as read (M)" : "Mark as unread (M)"}
                onClick={() => setStatus(current, current.status === "unread" ? "read" : "unread")}
              >
                {current.status === "unread" ? <EnvelopeSimple size={15} /> : <EnvelopeSimpleOpen size={15} />}
              </IconButton>
              <a className="icon-btn" href={current.url} target="_blank" rel="noreferrer" aria-label="Open original (O)" title="Open original (O)">
                <ArrowSquareOut size={15} />
              </a>
            </div>
            <Article api={api} entry={current} />
          </>
        )}
      </div>
    </div>
  );
}

const esc = (s: string) => s.replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]!);

/** The item in a sandboxed frame: feed HTML never runs script or reaches the board. */
function Article({ api, entry }: { api: Api; entry: ReaderEntry }) {
  const prefs = usePrefs();
  const empty = !entry.content.replace(/<[^>]*>/g, "").trim();
  const [fetched, setFetched] = useState<Record<number, string>>({});
  const got = fetched[entry.id];
  useEffect(() => {
    if (!empty || got !== undefined) return;
    const id = entry.id;
    const done = (c: string) => setFetched((f) => ({ ...f, [id]: c }));
    api.readerFetch(entry).then(done, () => done(""));
  }, [entry.id, empty, got]);
  const body = !empty ? entry.content : got === undefined ? `<p class="meta">Loading the article…</p>` : got || `<p class="meta">This feed has no text for this item. <a href="${esc(entry.url)}">Open the original</a>.</p>`;
  const doc = useMemo(() => {
    const css = getComputedStyle(document.documentElement);
    const v = (n: string) => css.getPropertyValue(n).trim();
    const scheme = css.colorScheme || "light";
    const date = new Date(entry.published_at).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" });
    const meta = [entry.feed.title, entry.author, date, entry.reading_time ? `${entry.reading_time} min read` : ""].filter(Boolean).map(esc).join(" · ");
    return `<!doctype html><html><head><meta charset="utf-8"><base target="_blank"><style>
:root{color-scheme:${scheme}}
html,body{margin:0;background:transparent}
body{padding:32px 32px 96px;color:${v("--text-2")};font:15px/1.7 -apple-system,BlinkMacSystemFont,"SF Pro Text","Segoe UI",Roboto,sans-serif;-webkit-font-smoothing:antialiased;overflow-wrap:anywhere}
main{max-width:680px;margin:0 auto}
h1.title{margin:0 0 6px;font-size:24px;line-height:1.3;font-weight:600;color:${v("--text-1")}}
h1.title a{color:inherit;text-decoration:none}
.meta{margin:0 0 28px;font-size:13px;color:${v("--text-3")}}
h1,h2,h3,h4{color:${v("--text-1")};line-height:1.35;font-weight:600}
a{color:${v("--link")}}
img,video,iframe{max-width:100%;height:auto;border-radius:6px}
pre{padding:12px;overflow-x:auto;border-radius:8px;background:${v("--bg-2")};font-size:13px}
code{font:13px ui-monospace,"SF Mono",Menlo,monospace}
blockquote{margin:0;padding-left:16px;border-left:2px solid ${v("--text-4")};color:${v("--text-3")}}
hr{border:0;border-top:1px solid ${v("--text-4")}}
table{border-collapse:collapse}td,th{padding:4px 8px;border:1px solid ${v("--text-4")}}
@media (max-width:600px){body{padding:20px 16px 120px}}
</style></head><body><main><h1 class="title"><a href="${esc(entry.url)}">${esc(entry.title || entry.url)}</a></h1><p class="meta">${meta}</p>${body}</main></body></html>`;
  }, [entry.id, body, prefs]);
  return <iframe key={entry.id} className="reader-frame" title={entry.title} sandbox="allow-popups allow-popups-to-escape-sandbox" srcDoc={doc} />;
}

function Feeds({ api, feeds, unread, refresh }: { api: Api; feeds: ReaderFeed[] | null; unread: Record<string, number>; refresh: () => void }) {
  const [url, setUrl] = useState("");
  const add = useAction(async () => {
    await api.readerAdd(url.trim());
    setUrl("");
    refresh();
  });
  const remove = useAction(async (f: ReaderFeed) => {
    if (!confirm(`Remove ${f.title}?`)) return;
    await api.readerRemove(f.id);
    refresh();
  });
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (url.trim()) void add.run();
  };
  const sorted = [...(feeds ?? [])].sort((a, b) => a.title.localeCompare(b.title));
  return (
    <div className="view-body view-list">
      <form className="reader-add" onSubmit={submit}>
        <input value={url} onChange={(e) => (setUrl(e.target.value), add.reset())} placeholder="Site or feed address" disabled={add.busy} />
        <button className="btn btn-primary" disabled={add.busy || !url.trim()}>
          <Plus size={14} />
          <span className="btn-label">Add feed</span>
        </button>
      </form>
      {(add.error || remove.error) && <p className="list-empty bad">{add.error || remove.error}</p>}
      {feeds && !feeds.length && <p className="list-empty">No feeds</p>}
      {sorted.map((f) => (
        <div key={f.id} className="row reader-feed">
          <span className="row-text">
            <span className="row-title">{f.title}</span>
            <span className={`row-sub ${f.parsing_error_count ? "bad" : ""}`}>{f.parsing_error_count ? f.parsing_error_message : host(f.site_url || f.feed_url)}</span>
          </span>
          {!!unread[f.id] && <span className="row-meta">{unread[f.id]}</span>}
          <IconButton label="Remove feed" className="small reader-remove" disabled={remove.busy} onClick={() => void remove.run(f)}>
            <Trash size={14} />
          </IconButton>
        </div>
      ))}
    </div>
  );
}
