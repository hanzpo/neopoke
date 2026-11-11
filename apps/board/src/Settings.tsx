import { CaretDown, Check, X } from "@phosphor-icons/react";
import { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import type { Api, Setting } from "./api.ts";
import { IconButton, Menu, MenuItem } from "./ui.tsx";
import { ClaudeLogin } from "./ClaudeLogin.tsx";
import { setPrefs, usePrefs, type Prefs } from "./prefs.ts";

const AGENT_NAMES: Record<string, string> = { claude: "Claude", codex: "Codex", opencode: "OpenCode" };
const ROOMS = ["notify.room", "inbox.room", "school.room", "errors.room", "swejobs.room"];

const SECTIONS: { name: string; has: (k: string) => boolean }[] = [
  { name: "Appearance", has: () => false },
  { name: "You", has: (k) => k.startsWith("profile.") },
  { name: "Agents", has: (k) => k.startsWith("durable.") || k.startsWith("workers.") },
  { name: "Models", has: (k) => k.startsWith("model.") },
  { name: "Chat and memory", has: (k) => k.startsWith("thread.") || k.startsWith("memory.") },
  { name: "Email and calendar", has: (k) => k.startsWith("email.") || k.startsWith("calendar.") || k.startsWith("brief.") },
  { name: "School", has: (k) => k.startsWith("d2l.") || k.startsWith("courses.") || k.startsWith("deadlines.") },
  { name: "Internships", has: (k) => k.startsWith("swejobs.") && !ROOMS.includes(k) },
  { name: "Cycle", has: (k) => k.startsWith("cycle.") },
  { name: "Rooms", has: (k) => ROOMS.includes(k) },
  { name: "Logins", has: (k) => k.startsWith("sites.") },
];

/** Every daemon setting, grouped, each saved as soon as it changes. */
export function SettingsDialog({ api, onClose, onChanged }: { api: Api; onClose: () => void; onChanged: () => void }) {
  const [list, setList] = useState<Setting[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [section, setSection] = useState(SECTIONS[0].name);
  useEffect(() => {
    api.settings().then(setList, (e: Error) => setError(e.message));
  }, [api]);
  useEffect(() => {
    const k = (e: KeyboardEvent) => e.key === "Escape" && !(e.target as HTMLElement).closest?.(".menu") && onClose();
    addEventListener("keydown", k);
    return () => removeEventListener("keydown", k);
  }, [onClose]);

  const done = (key: string, p: Promise<{ value: unknown }>, reset = false) =>
    p.then(
      (r) => {
        setErrors(({ [key]: _, ...rest }) => rest);
        setList((l) => l?.map((s) => (s.key === key ? { ...s, value: r.value, overridden: !reset } : s)) ?? l);
        if (key.startsWith("durable.agent")) onChanged();
      },
      (e: Error) => setErrors((x) => ({ ...x, [key]: e.message })),
    );
  const save = (s: Setting, value: unknown) => done(s.key, api.setSetting(s.key, value));
  const reset = (s: Setting) => done(s.key, api.resetSetting(s.key), true);

  const offered = (list?.find((s) => s.key === "durable.agents")?.value as string[] | undefined) ?? [];
  const visible = (s: Setting) => {
    const m = s.key.match(/^durable\.model\.(.+)$/);
    return !m || offered.includes(m[1]);
  };
  const shown = list?.filter((s) => SECTIONS.find((x) => x.name === section)!.has(s.key) && visible(s)) ?? [];

  return createPortal(
    <>
      <div className="scrim settings-scrim" onClick={onClose} />
      <div className="modal settings" role="dialog" aria-label="Settings">
        <nav className="settings-nav">
          <div className="settings-title">Settings</div>
          {SECTIONS.map((x) => (
            <button key={x.name} className={`nav-item ${x.name === section ? "on" : ""}`} onClick={() => setSection(x.name)}>
              {x.name}
            </button>
          ))}
        </nav>
        <div className="settings-body">
          <header className="settings-head">
            <h2>{section}</h2>
            <span className="grow" />
            <IconButton label="Close (Esc)" onClick={onClose}>
              <X size={15} />
            </IconButton>
          </header>
          {error && <div className="banner">{error}</div>}
          <div className="settings-list">
            {section === "Appearance" && <Appearance />}
            {section === "Agents" && (
              <div className="setting">
                <div className="setting-text">
                  <div className="setting-label">Claude login</div>
                  <div className="setting-desc">Sign Claude Code in again on the server when its login lapses</div>
                </div>
                <div className="setting-control">
                  <ClaudeLogin api={api} />
                </div>
              </div>
            )}
            {shown.map((s) => (
              <div key={s.key} className="setting">
                <div className="setting-text">
                  <div className="setting-label">{s.label || s.key}</div>
                  <div className="setting-desc">{s.description}</div>
                  {errors[s.key] && <div className="form-error">{errors[s.key]}</div>}
                </div>
                <div className="setting-control">
                  <Control s={s} offered={offered} onSave={(v) => save(s, v)} />
                  {s.overridden && (
                    <button className="btn btn-subtle small" onClick={() => reset(s)} title={`Back to ${show(s.default)}`}>
                      Reset
                    </button>
                  )}
                </div>
              </div>
            ))}
          </div>
        </div>
      </div>
    </>,
    document.body,
  );
}

const show = (v: unknown) => (Array.isArray(v) ? v.join(", ") || "none" : v === "" ? "blank" : String(v));

function Control({ s, offered, onSave }: { s: Setting; offered: string[]; onSave: (v: unknown) => void }) {
  if (s.type === "boolean") {
    const on = s.value === true;
    return <button role="switch" aria-checked={on} aria-label={s.label} className={`switch ${on ? "on" : ""}`} onClick={() => onSave(!on)} />;
  }
  if (s.type === "string[]" && s.choices) {
    const value = (s.value as string[]) ?? [];
    return (
      <div className="setting-checks">
        {s.choices.map((c) => {
          const on = value.includes(c);
          return (
            <button
              key={c}
              className={`pill pill-btn ${on ? "on" : ""}`}
              aria-pressed={on}
              disabled={on && value.length === 1}
              onClick={() => onSave(on ? value.filter((x) => x !== c) : s.choices!.filter((x) => x === c || value.includes(x)))}
            >
              {on && <Check size={12} weight="bold" />}
              {AGENT_NAMES[c] ?? c}
            </button>
          );
        })}
      </div>
    );
  }
  if (s.type === "string" && s.choices) {
    const choices = s.key === "durable.agent" ? s.choices.filter((c) => offered.includes(c)) : s.choices;
    return (
      <Menu
        align="end"
        button={(_o, toggle) => (
          <button className="btn btn-secondary" onClick={toggle}>
            {AGENT_NAMES[s.value as string] ?? String(s.value)}
            <CaretDown size={10} />
          </button>
        )}
      >
        {(close) => choices.map((c) => <MenuItem key={c} label={AGENT_NAMES[c] ?? c} checked={c === s.value} onClick={() => (close(), onSave(c))} />)}
      </Menu>
    );
  }
  return <TextControl s={s} onSave={onSave} />;
}

function TextControl({ s, onSave }: { s: Setting; onSave: (v: unknown) => void }) {
  const list = s.type === "string[]";
  const initial = list ? ((s.value as string[]) ?? []).join("\n") : String(s.value ?? "");
  const [v, setV] = useState(initial);
  useEffect(() => setV(initial), [initial]);
  const commit = () => {
    if (v === initial) return;
    onSave(list ? v.split("\n").map((x) => x.trim()).filter(Boolean) : s.type === "number" ? Number(v) : v);
  };
  if (list)
    return <textarea className="setting-input setting-area" rows={Math.min(6, Math.max(2, v.split("\n").length))} value={v} placeholder="One per line" onChange={(e) => setV(e.target.value)} onBlur={commit} />;
  return (
    <input
      className={`setting-input ${s.type === "number" ? "setting-number" : ""}`}
      type={s.type === "number" ? "number" : "text"}
      min={s.min}
      max={s.max}
      value={v}
      placeholder={s.type === "string" ? "Default" : undefined}
      onChange={(e) => setV(e.target.value)}
      onBlur={commit}
      onKeyDown={(e) => e.key === "Enter" && e.currentTarget.blur()}
    />
  );
}

const THEMES: { id: Prefs["theme"]; label: string }[] = [
  { id: "system", label: "System" },
  { id: "dark", label: "Dark" },
  { id: "light", label: "Light" },
];

/** This device's look: theme, sidebar and pane widths. */
function Appearance() {
  const p = usePrefs();
  return (
    <>
      <div className="setting">
        <div className="setting-text">
          <div className="setting-label">Theme</div>
        </div>
        <div className="setting-control">
          <div className="tabs">
            {THEMES.map((t) => (
              <button key={t.id} className={p.theme === t.id ? "on" : ""} onClick={() => setPrefs({ theme: t.id })}>
                {t.label}
              </button>
            ))}
          </div>
        </div>
      </div>
      <div className="setting">
        <div className="setting-text">
          <div className="setting-label">Sidebar</div>
          <div className="setting-desc">{"⌘\\ hides and shows it"}</div>
        </div>
        <div className="setting-control">
          <button role="switch" aria-checked={p.sidebar} aria-label="Sidebar" className={`switch ${p.sidebar ? "on" : ""}`} onClick={() => setPrefs({ sidebar: !p.sidebar })} />
        </div>
      </div>
      <div className="setting">
        <div className="setting-text">
          <div className="setting-label">Pane widths</div>
          <div className="setting-desc">Drag a pane's edge to resize it; double-click the edge to reset it</div>
        </div>
        <div className="setting-control">
          <button className="btn btn-secondary" disabled={!Object.keys(p.widths).length} onClick={() => setPrefs({ widths: {} })}>
            Reset all
          </button>
        </div>
      </div>
    </>
  );
}
