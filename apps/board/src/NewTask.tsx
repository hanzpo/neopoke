import { Cloud, Laptop, TerminalWindow, X } from "@phosphor-icons/react";
import { useEffect, useState, type FormEvent } from "react";
import type { Agent, Api, Task } from "./api.ts";
import { Button, IconButton } from "./ui.tsx";

export function NewTask({
  api,
  onClose,
  onCreated,
  leaving = false,
}: {
  api: Api;
  onClose: () => void;
  onCreated: (t: Task) => void;
  /** closing: play the exit animation */
  leaving?: boolean;
}) {
  const [goal, setGoal] = useState("");
  const [kind, setKind] = useState<"auto" | "ephemeral" | "durable">("auto");
  const [host, setHost] = useState<"ec2" | "mac">("ec2");
  const [terminal, setTerminal] = useState<"tmux" | "rex">("tmux");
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
          terminal: host === "mac" && terminal === "rex" ? "rex" : undefined,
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
  return (
    <>
      <div className={`scrim ${leaving ? "leaving" : ""}`} onClick={onClose} />
      <form className={`modal ${leaving ? "leaving" : ""}`} onSubmit={submit} role="dialog" aria-label="New task">
        <header className="modal-head">
          <h2>New task</h2>
          <IconButton label="Close" onClick={onClose}>
            <X size={18} />
          </IconButton>
        </header>
        <div className="modal-body">
          <label className="form-field">
            <span className="form-label">What should get done?</span>
            <textarea
              autoFocus
              rows={4}
              value={goal}
              onChange={(e) => setGoal(e.target.value)}
              onKeyDown={(e) => e.key === "Enter" && !e.shiftKey && (e.preventDefault(), void submit())}
              placeholder="Describe the outcome and what done looks like."
            />
          </label>
          <div className="form-field">
            <span className="form-label">Run as</span>
            <div className="options">
              {(
                [
                  ["auto", "Automatic", "Picks from the goal"],
                  ["ephemeral", "Quick job", "Cheap model, minutes"],
                  ["durable", "Agent", "A coding agent in a terminal"],
                ] as const
              ).map(([k, l, d]) => (
                <button type="button" key={k} className={`option ${kind === k ? "on" : ""}`} onClick={() => setKind(k)}>
                  <span className="option-title">{l}</span>
                  <span className="option-desc">{d}</span>
                </button>
              ))}
            </div>
          </div>
          {kind !== "ephemeral" && (
            <>
              {agents.length > 1 && (
                <div className="form-row">
                  <div className="form-field">
                    <span className="form-label">Agent</span>
                    <div className="segmented">
                      {agents.map((a) => (
                        <button type="button" key={a.id} className={agent === a.id ? "on" : ""} onClick={() => setAgent(a.id)}>
                          {a.name}
                        </button>
                      ))}
                    </div>
                  </div>
                </div>
              )}
              <div className="form-row">
                <div className="form-field">
                  <span className="form-label">Host</span>
                  <div className="segmented">
                    <button type="button" className={host === "ec2" ? "on" : ""} onClick={() => setHost("ec2")}>
                      <Cloud size={14} /> EC2
                    </button>
                    <button type="button" className={host === "mac" ? "on" : ""} onClick={() => setHost("mac")}>
                      <Laptop size={14} /> Mac
                    </button>
                  </div>
                </div>
                <label className="form-field grow">
                  <span className="form-label">Folder (optional)</span>
                  <input
                    className="mono"
                    value={cwd}
                    onChange={(e) => setCwd(e.target.value)}
                    placeholder={host === "mac" ? "~/projects/…" : "/home/ubuntu/projects/…"}
                  />
                </label>
              </div>
              {host === "mac" && (
                <div className="form-row">
                  <div className="form-field">
                    <span className="form-label">Terminal</span>
                    <div className="segmented">
                      <button type="button" className={terminal === "tmux" ? "on" : ""} onClick={() => setTerminal("tmux")}>
                        tmux
                      </button>
                      <button type="button" className={terminal === "rex" ? "on" : ""} onClick={() => setTerminal("rex")}>
                        <TerminalWindow size={14} /> Rex (beta)
                      </button>
                    </div>
                  </div>
                </div>
              )}
            </>
          )}
          {err && <p className="form-error">{err}</p>}
        </div>
        <footer className="modal-foot">
          <span className="hint">
            <kbd>Enter</kbd> to start · <kbd>Shift</kbd>+<kbd>Enter</kbd> for a new line
          </span>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" type="submit" disabled={busy || !goal.trim()}>
            Start task
          </Button>
        </footer>
      </form>
    </>
  );
}
