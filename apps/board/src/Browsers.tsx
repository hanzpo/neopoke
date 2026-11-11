import { ArrowClockwise, ArrowLeft, ArrowRight, Globe, Plus, X } from "@phosphor-icons/react";
import { useCallback, useEffect, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode, type WheelEvent } from "react";
import type { Api, BrowserTab, Logins } from "./api.ts";
import { LoginsView } from "./Logins.tsx";
import { IconButton, Resizer, usePoll } from "./ui.tsx";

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
  const tabs = usePoll(() => api.browserTabs(), 3000, "browser-tabs");
  const [open, setOpen] = useState<string | null>(() => new URLSearchParams(location.search).get("tab"));
  const list = tabs.data ?? [];
  const current = list.find((t) => t.id === open) ?? list[0] ?? null;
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
            {tabs.error && <p className="list-empty">{tabs.error}</p>}
            {!tabs.error && tabs.data && !list.length && <p className="list-empty">No tabs open</p>}
            {list.map((t) => (
              <button key={t.id} className={`row browser-row ${current?.id === t.id ? "on" : ""}`} onClick={() => setOpen(t.id)}>
                <Globe size={14} className="row-icon" />
                <span className="row-text">
                  <span className="row-title">{t.title || t.url}</span>
                  <span className="row-sub">{host(t.url)}</span>
                </span>
                {t.holder && <span className={`pill holder ${t.holder.by === "hanz" ? "you" : ""}`}>{t.holder.by === "hanz" ? "You" : t.holder.label || "Agent"}</span>}
              </button>
            ))}
          </div>
          {current ? (
            <Viewer key={current.id} api={api} tab={current} onChanged={tabs.refresh} onClosed={() => (setOpen(null), tabs.refresh())} />
          ) : (
            <div className="browser-empty">{tabs.data && !list.length ? "Open a tab, or start a task that browses" : ""}</div>
          )}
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

const mods = (e: { altKey: boolean; ctrlKey: boolean; metaKey: boolean; shiftKey: boolean }) => (e.altKey ? 1 : 0) | (e.ctrlKey ? 2 : 0) | (e.metaKey ? 4 : 0) | (e.shiftKey ? 8 : 0);
const SPECIAL = new Set(["Backspace", "Tab", "Enter", "Escape", "ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "Delete", "Home", "End", "PageUp", "PageDown"]);

/** One tab, live: its screen as frames come in, and Hanz's input sent back. */
function Viewer({ api, tab, onChanged, onClosed }: { api: Api; tab: BrowserTab; onChanged: () => void; onClosed: () => void }) {
  const [frame, setFrame] = useState<{ src: string; w: number; h: number } | null>(null);
  const [url, setUrl] = useState(tab.url);
  const [typing, setTyping] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [gone, setGone] = useState(false);
  const img = useRef<HTMLImageElement>(null);
  const surface = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const ac = new AbortController();
    let wait = 500;
    const go = () =>
      api
        .watchTab(
          tab.id,
          (m) => {
            wait = 500;
            if (m.type === "frame") setFrame({ src: `data:image/jpeg;base64,${m.data}`, w: m.w, h: m.h });
            else if (m.type === "nav") setUrl(m.url);
            else if (m.type === "gone") setGone(true);
          },
          ac.signal,
        )
        .catch((e: Error) => !ac.signal.aborted && setError(e.message))
        .finally(() => {
          if (!ac.signal.aborted) setTimeout(go, (wait = Math.min(wait * 2, 8000)));
        });
    go();
    return () => ac.abort();
  }, [api, tab.id]);
  useEffect(() => {
    if (!typing) setUrl(tab.url);
  }, [tab.url, typing]);

  const send = useCallback(
    (input: Parameters<Api["tabInput"]>[1]) =>
      api.tabInput(tab.id, input).then(
        () => (tab.holder?.by !== "hanz" ? onChanged() : undefined),
        (e: Error) => setError(e.message),
      ),
    [api, tab.id, tab.holder, onChanged],
  );
  const at = (e: { clientX: number; clientY: number }) => {
    const r = img.current!.getBoundingClientRect();
    return { x: ((e.clientX - r.left) / r.width) * (frame?.w ?? r.width), y: ((e.clientY - r.top) / r.height) * (frame?.h ?? r.height) };
  };
  const lastMove = useRef(0);
  const pointer = (kind: "down" | "up" | "move") => (e: PointerEvent<HTMLImageElement>) => {
    if (kind === "move") {
      if (e.buttons === 0 || Date.now() - lastMove.current < 40) return;
      lastMove.current = Date.now();
    }
    if (kind === "down") surface.current?.focus();
    e.preventDefault();
    const button = e.button === 2 ? "right" : e.button === 1 ? "middle" : "left";
    void send({ kind, ...at(e), button, clicks: e.detail || 1, modifiers: mods(e) } as Parameters<Api["tabInput"]>[1]);
  };
  const wheel = (e: WheelEvent<HTMLImageElement>) => void send({ kind: "wheel", ...at(e), dx: e.deltaX, dy: e.deltaY });
  const key = (e: KeyboardEvent<HTMLDivElement>) => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "v") return;
    if (SPECIAL.has(e.key) || e.metaKey || e.ctrlKey) {
      e.preventDefault();
      void send({ kind: "key", key: e.key, code: e.code, modifiers: mods(e) });
    } else if (e.key.length === 1) {
      e.preventDefault();
      void send({ kind: "text", text: e.key });
    }
  };
  const mine = tab.holder?.by === "hanz";
  return (
    <div className="viewer">
      <div className="viewer-bar">
        <IconButton label="Back" className="small" onClick={() => void send({ kind: "back" })}>
          <ArrowLeft size={14} />
        </IconButton>
        <IconButton label="Forward" className="small" onClick={() => void send({ kind: "forward" })}>
          <ArrowRight size={14} />
        </IconButton>
        <IconButton label="Reload" className="small" onClick={() => void send({ kind: "reload" })}>
          <ArrowClockwise size={14} />
        </IconButton>
        <form
          className="viewer-url"
          onSubmit={(e) => {
            e.preventDefault();
            setTyping(false);
            void send({ kind: "navigate", url });
            (document.activeElement as HTMLElement)?.blur();
          }}
        >
          <input value={url} onFocus={(e) => (setTyping(true), e.currentTarget.select())} onBlur={() => setTyping(false)} onChange={(e) => setUrl(e.target.value)} spellCheck={false} />
        </form>
        {mine ? (
          <button className="btn btn-secondary small" onClick={() => void api.releaseTab(tab.id).then(onChanged)} title="Let agents use this tab again">
            Hand back
          </button>
        ) : (
          tab.holder && <span className="viewer-note">{tab.holder.label || "An agent is using this tab"}. Click to take over.</span>
        )}
        <IconButton label="Close tab" className="small" onClick={() => void api.closeTab(tab.id).then(onClosed)}>
          <X size={14} />
        </IconButton>
      </div>
      {error && <div className="banner">{error}</div>}
      <div className="viewer-surface" ref={surface} tabIndex={0} onKeyDown={key} onPaste={(e) => void send({ kind: "text", text: e.clipboardData.getData("text") })}>
        {gone ? (
          <p className="list-empty">This tab was closed</p>
        ) : frame ? (
          <img
            ref={img}
            src={frame.src}
            alt=""
            draggable={false}
            onPointerDown={pointer("down")}
            onPointerUp={pointer("up")}
            onPointerMove={pointer("move")}
            onContextMenu={(e) => e.preventDefault()}
            onWheel={wheel}
            style={{ aspectRatio: `${frame.w} / ${frame.h}` }}
          />
        ) : (
          <div className="viewer-loading" />
        )}
      </div>
    </div>
  );
}
