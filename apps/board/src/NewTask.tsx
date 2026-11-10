import { CaretRight, FolderSimple, Lightning, Robot, Sparkle, TerminalWindow, X } from "@phosphor-icons/react";
import { HOSTS, HostIcon, hostName } from "./hosts.tsx";
import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import type { Agent, Api, Host, Task } from "./api.ts";
import mark from "./logo-mark.svg";
import { Button, IconButton, Menu, MenuItem } from "./ui.tsx";

type Kind = "auto" | "ephemeral" | "durable";
const KINDS: { id: Kind; name: string; hint: string; icon: (s: number) => ReactNode }[] = [
  { id: "auto", name: "Automatic", hint: "Picks from the goal", icon: (s) => <Sparkle size={s} /> },
  { id: "ephemeral", name: "Quick job", hint: "Cheap model, minutes", icon: (s) => <Lightning size={s} /> },
  { id: "durable", name: "Agent", hint: "A coding agent in a terminal", icon: (s) => <TerminalWindow size={s} /> },
];

export function NewTask({
  api,
  onClose,
  onCreated,
  goal: initialGoal = "",
  leaving = false,
}: {
  api: Api;
  /** text to start with, e.g. from ⌘K */
  goal?: string;
  onClose: () => void;
  onCreated: (t: Task) => void;
  /** closing: play the exit animation */
  leaving?: boolean;
}) {
  const [goal, setGoal] = useState(initialGoal);
  const [kind, setKind] = useState<Kind>("auto");
  const [host, setHost] = useState<Host>("ec2");
  const [cwd, setCwd] = useState("");
  const [agents, setAgents] = useState<Agent[]>([]);
  const [agent, setAgent] = useState<string | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const submit = async (e?: FormEvent) => {
    e?.preventDefault();
    if (!goal.trim() || busy) return;
    setBusy(true);
    try {
      onCreated(
        await api.create({
          goal: goal.trim(),
          kind: kind === "auto" ? undefined : kind,
          host,
          cwd: cwd.trim() || undefined,
          agent: agent ?? undefined,
        }),
      );
    } catch (e2) {
      setErr((e2 as Error).message);
      setBusy(false);
    }
  };
  useEffect(() => {
    api.agents().then(
      (list) => {
        setAgents(list);
        setAgent((a) => a ?? list.find((x) => x.default)?.id ?? null);
      },
      () => {},
    );
  }, [api]);
  useEffect(() => {
    const k = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    addEventListener("keydown", k);
    return () => removeEventListener("keydown", k);
  }, [onClose]);
  const current = KINDS.find((k) => k.id === kind)!;
  return (
    <>
      <div className={`scrim ${leaving ? "leaving" : ""}`} onClick={onClose} />
      <form className={`modal ${leaving ? "leaving" : ""}`} onSubmit={submit} role="dialog" aria-label="New task">
        <header className="modal-head">
          <span className="pill">
            <img src={mark} alt="" className="pill-mark" />
            Agents
          </span>
          <CaretRight size={10} className="crumb-sep" />
          <span className="modal-title">New task</span>
          <span className="grow" />
          <IconButton label="Close (Esc)" onClick={onClose}>
            <X size={15} />
          </IconButton>
        </header>
        <textarea
          className="modal-goal"
          autoFocus
          rows={4}
          value={goal}
          onChange={(e) => setGoal(e.target.value)}
          onKeyDown={(e) => e.key === "Enter" && !e.shiftKey && (e.preventDefault(), void submit())}
          placeholder="Describe the outcome and what done looks like"
        />
        <div className="modal-props">
          <Menu
            button={(_o, toggle) => (
              <button type="button" className="pill pill-btn" onClick={toggle}>
                {current.icon(13)}
                {current.name}
              </button>
            )}
          >
            {(close) =>
              KINDS.map((k) => (
                <MenuItem key={k.id} icon={k.icon(14)} label={k.name} hint={k.hint} checked={k.id === kind} onClick={() => (setKind(k.id), close())} />
              ))
            }
          </Menu>
          {kind !== "ephemeral" && (
            <>
              {agents.length > 1 && (
                <Menu
                  button={(_o, toggle) => (
                    <button type="button" className="pill pill-btn" onClick={toggle}>
                      <Robot size={13} />
                      {agents.find((a) => a.id === agent)?.name ?? "Agent"}
                    </button>
                  )}
                >
                  {(close) =>
                    agents.map((a) => (
                      <MenuItem key={a.id} icon={<Robot size={14} />} label={a.name} checked={a.id === agent} onClick={() => (setAgent(a.id), close())} />
                    ))
                  }
                </Menu>
              )}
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
                    <MenuItem
                      key={h.id}
                      icon={<HostIcon host={h.id} size={14} />}
                      label={h.name}
                      checked={h.id === host}
                      onClick={() => (setHost(h.id), close())}
                    />
                  ))
                }
              </Menu>
              <label className="pill pill-input">
                <FolderSimple size={13} />
                <input value={cwd} onChange={(e) => setCwd(e.target.value)} placeholder={HOSTS.find((h) => h.id === host)!.root} aria-label="Folder" />
              </label>
            </>
          )}
        </div>
        <footer className="modal-foot">
          {err && <p className="form-error">{err}</p>}
          <span className="grow" />
          <Button variant="primary" type="submit" disabled={busy || !goal.trim()}>
            Start task
          </Button>
        </footer>
      </form>
    </>
  );
}
