import { ArrowsIn, ArrowsOut, Globe, Plus } from "@phosphor-icons/react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { API, type Api, type Logins } from "./api.ts";
import { LoginsView } from "./Logins.tsx";
import { IconButton, Resizer } from "./ui.tsx";
import { useResource } from "./hooks.ts";

type Mode = "tabs" | "logins";

/** The box's Chrome: every tab agents have open, live, and any of them Hanz can take
 *  over with his own mouse and keyboard. Site logins sit beside them. */
export function BrowsersView({
  api,
  logins,
  loginsError,
  refreshLogins,
  extra,
}: {
  api: Api;
  logins: Logins | null;
  loginsError: string | null;
  refreshLogins: () => void;
  extra: ReactNode;
}) {
  const [mode, setMode] = useState<Mode>("tabs");
  const tabs = useResource(() => api.browserTabs(), { key: "browser-tabs", every: 3000 });
  const [open, setOpen] = useState<string | null>(() => new URLSearchParams(location.search).get("tab"));
  const list = tabs.data ?? [];
  // A link or button that opens a new tab: follow it, as a browser would.
  const lastInput = useRef(0);
  const known = useRef<Set<string> | null>(null);
  useEffect(() => {
    if (!tabs.data) return;
    const ids = new Set(tabs.data.map((t) => t.id));
    const fresh = known.current ? tabs.data.find((t) => !known.current!.has(t.id)) : undefined;
    known.current = ids;
    if (fresh && Date.now() - lastInput.current < 8000) setOpen(fresh.id);
  }, [tabs.data]);
  // Arriving to take over a tab (from a job): bring it to the front in the browser.
  useEffect(() => {
    if (open) void api.activateTab(open).catch(() => {});
  }, []);
  const yours = list.filter((t) => t.yours);
  const background = list.filter((t) => !t.yours);
  const [showBackground, setShowBackground] = useState(false);
  const current = list.find((t) => t.id === open) ?? yours[0] ?? null;
  useEffect(() => {
    const u = new URL(location.href);
    if (current) u.searchParams.set("tab", current.id);
    else u.searchParams.delete("tab");
    history.replaceState(history.state, "", u);
  }, [current]);
  const newTab = () =>
    api.openTab("").then((t) => {
      tabs.refresh();
      setOpen(t.id);
    });
  return (
    <>
      <header className="view-head">
        <h1 className="view-title">Browsers</h1>
        <div className="tabs">
          <button className={mode === "tabs" ? "on" : ""} onClick={() => setMode("tabs")}>
            Tabs
          </button>
          <button className={mode === "logins" ? "on" : ""} onClick={() => setMode("logins")}>
            Site logins
          </button>
        </div>
        <span className="grow" />
        {mode === "tabs" && (
          <button className="btn btn-secondary" onClick={() => void newTab()}>
            <Plus size={14} />
            <span className="btn-label">New tab</span>
          </button>
        )}
        {extra}
      </header>
      {mode === "logins" ? (
        <div className="view-body">
          <LoginsView api={api} data={logins} error={loginsError} refresh={refreshLogins} />
        </div>
      ) : (
        <div className="view-body browsers">
          <div className="browser-list">
            <Resizer name="tabs" edge="right" min={200} max={420} />
            {tabs.error?.kind === "failed" && <p className="list-empty">{tabs.error.message}</p>}
            {!tabs.error && tabs.data && !yours.length && <p className="list-empty">No tabs</p>}
            {[...yours, ...(showBackground ? background : [])].map((t) => (
              <button
                key={t.id}
                className={`row browser-row ${current?.id === t.id ? "on" : ""} ${t.yours ? "" : "background"}`}
                onClick={() => (setOpen(t.id), void api.activateTab(t.id))}
              >
                <Globe size={14} className="row-icon" />
                <span className="row-text">
                  <span className="row-title">{t.title || t.url}</span>
                  <span className="row-sub">{host(t.url)}</span>
                </span>
                {t.holder && t.holder.by !== "hanz" && <span className="pill holder">{t.holder.label || "Agent"}</span>}
              </button>
            ))}
            {background.length > 0 && (
              <button className="browser-more" onClick={() => setShowBackground(!showBackground)}>
                {showBackground ? "Hide" : "Show"} background tabs
                <span className="count">{background.length}</span>
              </button>
            )}
          </div>
          <Neko api={api} />
        </div>
      )}
    </>
  );
}

const host = (u: string) => {
  try {
    return new URL(u).host || u;
  } catch {
    return u;
  }
};

/** The box's Chrome through Neko (github.com/m1k1o/neko): a WebRTC stream of the real
 *  browser, its own tabs and address bar, with the keyboard, mouse, scrolling and clipboard
 *  of a local one. Inside its frame, keys go to the browser and never to this app. */
function Neko({ api }: { api: Api }) {
  const [src, setSrc] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [full, setFull] = useState(false);
  useEffect(() => {
    api.nekoLogin().then(
      (n) => setSrc(`${API.replace(/\/$/, "")}:${n.port}/?${new URLSearchParams({ usr: n.user, pwd: n.password, embed: "1" })}`),
      (e: Error) => setError(e.message),
    );
  }, [api]);
  return (
    <div className={`viewer neko ${full ? "maximized" : ""}`}>
      <div className="neko-bar">
        <span className="grow" />
        <IconButton label={full ? "Restore" : "Maximize"} className="small" onClick={() => setFull(!full)}>
          {full ? <ArrowsIn size={14} /> : <ArrowsOut size={14} />}
        </IconButton>
      </div>
      {error && <div className="viewer-status">{error}</div>}
      {src && <iframe className="neko-frame" src={src} title="Browser" allow="autoplay; fullscreen; clipboard-read; clipboard-write" />}
    </div>
  );
}
