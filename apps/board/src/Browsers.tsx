import { ArrowsIn, ArrowsOut, Globe, Plus } from "@phosphor-icons/react";
import { useEffect, useState, type ReactNode } from "react";
import { API, type Api, type Logins } from "./api.ts";
import { LoginsView } from "./Logins.tsx";
import { Button, IconButton, Resizer } from "./ui.tsx";
import { toLoadError, useResource } from "./hooks.ts";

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
  const tabs = useResource((signal) => api.browserTabs(signal), { key: "browser-tabs", every: mode === "tabs" ? 3000 : 0 });
  const [open, setOpen] = useState<string | null>(() => new URLSearchParams(location.search).get("tab"));
  const list = tabs.data ?? [];
  // Arriving to take over a tab (from a job): bring it to the front in the browser.
  useEffect(() => {
    if (open) void api.activateTab(open).catch(() => {});
  }, []);
  const yours = list.filter((t) => t.yours);
  const background = list.filter((t) => !t.yours);
  const [showBackground, setShowBackground] = useState(false);
  const current = list.find((t) => t.id === open) ?? yours[0] ?? null;
  useEffect(() => {
    if (!tabs.data) return;
    const u = new URL(location.href);
    if (current) u.searchParams.set("tab", current.id);
    else u.searchParams.delete("tab");
    history.replaceState(history.state, "", u);
  }, [tabs.data, current]);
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

type NekoState =
  | { status: "loading" }
  | { status: "ready"; src: string }
  | { status: "error"; message: string };

/** The box's Chrome through Neko (github.com/m1k1o/neko): a WebRTC stream of the real
 *  browser, its own tabs and address bar, with the keyboard, mouse, scrolling and clipboard
 *  of a local one. Inside its frame, keys go to the browser and never to this app. */
function Neko({ api }: { api: Api }) {
  const [state, setState] = useState<NekoState>({ status: "loading" });
  const [attempt, setAttempt] = useState(0);
  const [full, setFull] = useState(false);
  useEffect(() => {
    const ctl = new AbortController();
    setState({ status: "loading" });
    api.nekoLogin(ctl.signal).then(
      (n) => {
        if (ctl.signal.aborted) return;
        setState({ status: "ready", src: `${API.replace(/\/$/, "")}:${n.port}/?${new URLSearchParams({ usr: n.user, pwd: n.password, embed: "1" })}` });
      },
      (e: unknown) => {
        if (ctl.signal.aborted) return;
        setState({ status: "error", message: toLoadError(e).message });
      },
    );
    return () => ctl.abort();
  }, [api, attempt]);
  return (
    <div className={`viewer neko ${full ? "maximized" : ""}`}>
      <div className="neko-bar">
        <span className="grow" />
        <IconButton label={full ? "Restore" : "Maximize"} className="small" onClick={() => setFull(!full)}>
          {full ? <ArrowsIn size={14} /> : <ArrowsOut size={14} />}
        </IconButton>
      </div>
      {state.status === "loading" && <div className="neko-status">Connecting to browser…</div>}
      {state.status === "error" && (
        <div className="neko-status" role="alert">
          <span>{state.message}</span>
          <span className="grow" />
          <Button variant="secondary" className="small" onClick={() => setAttempt((n) => n + 1)}>
            Retry
          </Button>
        </div>
      )}
      {state.status === "ready" && (
        <iframe className="neko-frame" src={state.src} title="Browser" allow="autoplay; fullscreen; clipboard-read; clipboard-write" />
      )}
    </div>
  );
}
