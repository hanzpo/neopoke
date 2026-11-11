import { ArrowClockwise, ArrowLeft, ArrowRight, ArrowsIn, ArrowsOut, Globe, Plus, X } from "@phosphor-icons/react";
import { useCallback, useEffect, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode } from "react";
import type { Api, BrowserTab, LiveTab, Logins } from "./api.ts";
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
            {tabs.error && <p className="list-empty">{tabs.error}</p>}
            {!tabs.error && tabs.data && !yours.length && <p className="list-empty">No tabs</p>}
            {[...yours, ...(showBackground ? background : [])].map((t) => (
              <button key={t.id} className={`row browser-row ${current?.id === t.id ? "on" : ""} ${t.yours ? "" : "background"}`} onClick={() => setOpen(t.id)}>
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
          {current ? (
            <Viewer
              key={current.id}
              api={api}
              tab={current}
              onChanged={tabs.refresh}
              onClosed={() => (setOpen(null), tabs.refresh())}
              onInput={() => (lastInput.current = Date.now())}
            />
          ) : (
            <div className="browser-empty" />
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
const BUTTON = ["left", "middle", "right"];

/** One tab, live over a WebSocket: the page is sized to the viewer, frames are drawn as
 *  they come, and Hanz's pointer, wheel, keys, paste and copy go back in order. */
function Viewer({ api, tab, onChanged, onClosed, onInput }: { api: Api; tab: BrowserTab; onChanged: () => void; onClosed: () => void; onInput: () => void }) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const root = useRef<HTMLDivElement>(null);
  const [full, setFull] = useState(false);

  const surface = useRef<HTMLDivElement>(null);
  const live = useRef<LiveTab | null>(null);
  const size = useRef({ w: 0, h: 0 });
  const [nav, setNav] = useState({ url: tab.url, title: tab.title, back: false, forward: false });
  const [url, setUrl] = useState(tab.url);
  const [typing, setTyping] = useState(false);
  const [loading, setLoading] = useState(false);
  const [open, setOpen] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [dialog, setDialog] = useState<{ type: string; message: string; default: string } | null>(null);
  const [wantsFiles, setWantsFiles] = useState<{ multiple: boolean } | null>(null);
  const [gone, setGone] = useState(false);
  const [drawn, setDrawn] = useState(false);
  const send = useCallback((m: Record<string, unknown>) => live.current?.send(m), []);

  useEffect(() => {
    let stop = false;
    let retry = 500;
    let timer: ReturnType<typeof setTimeout>;
    const connect = () => {
      const lt = api.liveTab(tab.id);
      live.current = lt;
      lt.onState((on) => {
        setOpen(on);
        if (on) {
          retry = 500;
          setError(null);
          const s = surface.current?.getBoundingClientRect();
          if (s) lt.send({ t: "view", w: Math.round(s.width), h: Math.round(s.height), dpr: Math.min(2, devicePixelRatio || 1) });
        } else if (!stop) timer = setTimeout(connect, (retry = Math.min(retry * 2, 8000)));
      });
      lt.onMessage((m) => {
        switch (m.t) {
          case "frame": {
            const img = new Image();
            img.onload = () => {
              const c = canvas.current;
              if (!c) return;
              // The canvas keeps the viewer's size; every frame is drawn to fill it exactly,
              // so frames of slightly different sizes never move the page around.
              const r = c.getBoundingClientRect();
              const dpr = Math.min(2, devicePixelRatio || 1);
              const w = Math.round(r.width * dpr);
              const h = Math.round(r.height * dpr);
              if (c.width !== w || c.height !== h) (c.width = w), (c.height = h);
              c.getContext("2d")!.drawImage(img, 0, 0, w, h);
              size.current = { w: m.w, h: m.h };
              setDrawn(true);
            };
            img.src = `data:image/jpeg;base64,${m.data}`;
            break;
          }
          case "nav":
            setNav(m);
            break;
          case "loading":
            setLoading(m.on);
            break;
          case "dialog":
            setDialog(m);
            break;
          case "files":
            setWantsFiles(m);
            break;
          case "copied":
            if (m.text) void navigator.clipboard.writeText(m.text).catch(() => {});
            break;
          case "error":
            setError(m.error);
            break;
          case "gone":
            stop = true;
            setGone(true);
            break;
        }
      });
    };
    connect();
    return () => {
      stop = true;
      clearTimeout(timer);
      live.current?.close();
    };
  }, [api, tab.id]);

  useEffect(() => {
    if (!typing) setUrl(nav.url);
  }, [nav.url, typing]);

  useEffect(() => {
    const el = surface.current;
    if (!el) return;
    let t: ReturnType<typeof setTimeout>;
    const ro = new ResizeObserver(([e]) => {
      clearTimeout(t);
      t = setTimeout(() => send({ t: "view", w: Math.round(e.contentRect.width), h: Math.round(e.contentRect.height), dpr: Math.min(2, devicePixelRatio || 1) }), 150);
    });
    ro.observe(el);
    return () => (ro.disconnect(), clearTimeout(t));
  }, [send]);

  // Moves and wheel deltas are coalesced to one message per frame, so the page keeps up.
  const pending = useRef<{ move?: Record<string, unknown>; dx: number; dy: number; at?: { x: number; y: number } }>({ dx: 0, dy: 0 });
  const raf = useRef(0);
  const flush = useCallback(() => {
    raf.current = 0;
    const p = pending.current;
    if (p.move) send(p.move);
    if (p.dx || p.dy) send({ t: "mouse", type: "wheel", ...p.at, dx: p.dx, dy: p.dy });
    pending.current = { dx: 0, dy: 0 };
  }, [send]);
  const later = () => (raf.current ||= requestAnimationFrame(flush));
  const at = (e: { clientX: number; clientY: number }) => {
    const r = canvas.current!.getBoundingClientRect();
    return { x: Math.round(((e.clientX - r.left) / r.width) * (size.current.w || r.width)), y: Math.round(((e.clientY - r.top) / r.height) * (size.current.h || r.height)) };
  };
  const touch = useRef<{ x: number; y: number; moved: boolean } | null>(null);
  const down = (e: PointerEvent<HTMLCanvasElement>) => {
    surface.current?.focus();
    e.currentTarget.setPointerCapture(e.pointerId);
    onInput();
    if (e.pointerType === "touch") {
      touch.current = { x: e.clientX, y: e.clientY, moved: false };
      return;
    }
    flush();
    send({ t: "mouse", type: "down", ...at(e), button: BUTTON[e.button] ?? "left", clicks: e.detail || 1, mods: mods(e) });
  };
  const move = (e: PointerEvent<HTMLCanvasElement>) => {
    const t = touch.current;
    if (t) {
      const dx = t.x - e.clientX;
      const dy = t.y - e.clientY;
      if (!t.moved && Math.hypot(dx, dy) < 6) return;
      t.moved = true;
      touch.current = { x: e.clientX, y: e.clientY, moved: true };
      pending.current.dx += dx;
      pending.current.dy += dy;
      pending.current.at = at(e);
      later();
      return;
    }
    pending.current.move = { t: "mouse", type: "move", ...at(e), mods: mods(e), button: e.buttons & 1 ? "left" : "none" };
    later();
  };
  const up = (e: PointerEvent<HTMLCanvasElement>) => {
    const t = touch.current;
    touch.current = null;
    if (e.pointerType === "touch") {
      if (t && !t.moved) {
        send({ t: "mouse", type: "down", ...at(e), button: "left", clicks: 1 });
        send({ t: "mouse", type: "up", ...at(e), button: "left", clicks: 1 });
      }
      return;
    }
    flush();
    send({ t: "mouse", type: "up", ...at(e), button: BUTTON[e.button] ?? "left", clicks: e.detail || 1, mods: mods(e) });
  };
  const onWheel = useRef<(e: globalThis.WheelEvent) => void>(() => {});
  onWheel.current = (e) => {
    const k = e.deltaMode === 1 ? 40 : e.deltaMode === 2 ? 800 : 1;
    pending.current.dx += e.deltaX * k;
    pending.current.dy += e.deltaY * k;
    pending.current.at = at(e);
    later();
  };
  useEffect(() => {
    const el = surface.current;
    if (!el) return;
    // On the whole viewer, attached once: Safari must never see a wheel it may scroll
    // the app with.
    const wheel = (e: globalThis.WheelEvent) => {
      e.preventDefault();
      onWheel.current(e);
    };
    el.addEventListener("wheel", wheel, { passive: false });
    return () => el.removeEventListener("wheel", wheel);
  }, []);

  const key = (type: "down" | "up") => (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.nativeEvent.isComposing) return;
    const meta = e.metaKey || e.ctrlKey;
    const k = e.key.toLowerCase();
    // ⌘V reaches the page through the paste event; ⌘C asks the page for its selection.
    if (meta && k === "v") return;
    if (meta && (k === "c" || k === "x") && type === "down") send({ t: "copy" });
    if (meta && k === "c") return e.preventDefault();
    if (meta && ["w", "r", "t", "l", "q"].includes(k)) return;
    e.preventDefault();
    onInput();
    const text = e.key.length === 1 && !meta ? e.key : e.key === "Enter" ? "\r" : "";
    send({ t: "key", type, key: e.key, code: e.code, keyCode: e.keyCode, text: type === "down" ? text : "", mods: mods(e) });
  };

  const pickFiles = (list: FileList | null) => {
    if (!list?.length) return;
    void Promise.all(
      [...list].map(
        (f) =>
          new Promise<{ name: string; data: string }>((res) => {
            const r = new FileReader();
            r.onload = () => res({ name: f.name, data: String(r.result).split(",")[1] });
            r.readAsDataURL(f);
          }),
      ),
    ).then((files) => {
      send({ t: "files", files });
      setWantsFiles(null);
    });
  };

  const mine = tab.holder?.by === "hanz";
  return (
    <div className={`viewer ${full ? "maximized" : ""}`} ref={root}>
      <div className="viewer-bar">
        <IconButton label="Back" className="small" disabled={!nav.back} onClick={() => send({ t: "back" })}>
          <ArrowLeft size={14} />
        </IconButton>
        <IconButton label="Forward" className="small" disabled={!nav.forward} onClick={() => send({ t: "forward" })}>
          <ArrowRight size={14} />
        </IconButton>
        <IconButton label={loading ? "Stop" : "Reload"} className="small" onClick={() => send({ t: loading ? "stop" : "reload" })}>
          {loading ? <X size={14} /> : <ArrowClockwise size={14} />}
        </IconButton>
        <form
          className={`viewer-url ${loading ? "loading" : ""}`}
          onSubmit={(e) => {
            e.preventDefault();
            setTyping(false);
            send({ t: "nav", url });
            surface.current?.focus();
          }}
        >
          <input value={url} onFocus={(e) => (setTyping(true), e.currentTarget.select())} onBlur={() => setTyping(false)} onChange={(e) => setUrl(e.target.value)} spellCheck={false} />
        </form>
        {mine ? (
          <button className="btn btn-secondary small" onClick={() => void api.releaseTab(tab.id).then(onChanged)} title="Let agents use this tab again">
            Hand back
          </button>
        ) : (
          tab.holder && <span className="viewer-note">{tab.holder.label || "An agent is using this tab"}</span>
        )}
        <IconButton
          label={full ? "Restore" : "Maximize"}
          className="small"
          onClick={() => setFull(!full)}
        >
          {full ? <ArrowsIn size={14} /> : <ArrowsOut size={14} />}
        </IconButton>
        <IconButton label="Close tab" className="small" onClick={() => void api.closeTab(tab.id).then(onClosed)}>
          <X size={14} />
        </IconButton>
      </div>
      {(error || (!open && drawn && !gone)) && <div className="viewer-status">{error ?? "Reconnecting…"}</div>}
      {wantsFiles && (
        <div className="viewer-ask">
          <span>The page wants {wantsFiles.multiple ? "files" : "a file"}</span>
          <label className="btn btn-primary small">
            Choose
            <input type="file" hidden multiple={wantsFiles.multiple} onChange={(e) => pickFiles(e.target.files)} />
          </label>
          <button className="btn btn-subtle small" onClick={() => setWantsFiles(null)}>
            Cancel
          </button>
        </div>
      )}
      {dialog && (
        <div className="viewer-ask">
          <span className="viewer-ask-text">{dialog.message}</span>
          {dialog.type === "prompt" && <input className="setting-input" defaultValue={dialog.default} id="viewer-prompt" />}
          <button
            className="btn btn-primary small"
            onClick={() => {
              send({ t: "dialog", accept: true, text: (document.getElementById("viewer-prompt") as HTMLInputElement | null)?.value ?? "" });
              setDialog(null);
            }}
          >
            OK
          </button>
          {dialog.type !== "alert" && (
            <button className="btn btn-subtle small" onClick={() => (send({ t: "dialog", accept: false }), setDialog(null))}>
              Cancel
            </button>
          )}
        </div>
      )}
      <div
        className="viewer-surface"
        ref={surface}
        tabIndex={0}
        onKeyDown={key("down")}
        onKeyUp={key("up")}
        onPaste={(e) => {
          e.preventDefault();
          const text = e.clipboardData.getData("text");
          if (text) send({ t: "text", text });
        }}
      >
        {gone ? (
          <p className="list-empty">This tab was closed</p>
        ) : (
          <canvas
            ref={canvas}
            className={drawn ? "" : "blank"}
            onPointerDown={down}
            onPointerMove={move}
            onPointerUp={up}
            onPointerCancel={() => (touch.current = null)}
            onContextMenu={(e) => e.preventDefault()}
          />
        )}
      </div>
    </div>
  );
}
