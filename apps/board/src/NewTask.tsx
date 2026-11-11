import { CaretRight, FolderSimple, Robot, X } from "@phosphor-icons/react";
import { HOSTS, HostIcon, hostName } from "./hosts.tsx";
import { useEffect, useState, type FormEvent } from "react";
import type { Agent, Api, Host, Task } from "./api.ts";
import mark from "./logo-mark.svg";
import { imageFiles, usePictures } from "./pictures.tsx";
import { Button, IconButton, Menu, MenuItem } from "./ui.tsx";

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
  const [host, setHost] = useState<Host>("ec2");
  const [cwd, setCwd] = useState("");
  const [agents, setAgents] = useState<Agent[]>([]);
  const [agent, setAgent] = useState<string | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const pics = usePictures();
  const submit = async (e?: FormEvent) => {
    e?.preventDefault();
    if (!goal.trim() || busy) return;
    setBusy(true);
    try {
      onCreated(
        await api.create({
          goal: goal.trim(),
          kind: "durable",
          host,
          cwd: cwd.trim() || undefined,
          agent: agent ?? undefined,
          images: pics.pictures.length ? pics.pictures.map((p) => p.data) : undefined,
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
      <form
        className={`modal ${leaving ? "leaving" : ""} ${pics.dragging ? "dragging" : ""}`}
        onSubmit={submit}
        {...pics.drop}
        role="dialog"
        aria-label="New agent"
      >
        <header className="modal-head">
          <span className="pill">
            <img src={mark} alt="" className="pill-mark" />
            Agents
          </span>
          <CaretRight size={10} className="crumb-sep" />
          <span className="modal-title">New agent</span>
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
          onPaste={(e) => {
            const files = imageFiles(e.clipboardData.files);
            if (!files.length) return;
            e.preventDefault();
            void pics.attach(files);
          }}
          placeholder="Describe the outcome and what done looks like"
        />
        {pics.tray && <div className="modal-pics">{pics.tray}</div>}
        <div className="modal-props">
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
                  <MenuItem
                    key={a.id}
                    icon={<Robot size={14} />}
                    label={a.name}
                    checked={a.id === agent}
                    onClick={() => (setAgent(a.id), close())}
                  />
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
            <input
              value={cwd}
              onChange={(e) => setCwd(e.target.value)}
              placeholder={HOSTS.find((h) => h.id === host)!.root}
              aria-label="Folder"
            />
          </label>
        </div>
        <footer className="modal-foot">
          {pics.input}
          {pics.button}
          {pics.problemLine}
          {err && <p className="form-error">{err}</p>}
          <span className="grow" />
          <Button variant="primary" type="submit" disabled={busy || !goal.trim()}>
            Start agent
          </Button>
        </footer>
      </form>
    </>
  );
}
