import { CaretRight, FolderSimple, GitBranch, MagnifyingGlass, Robot, X } from "@phosphor-icons/react";
import { HOSTS, HostIcon, hostName } from "./hosts.tsx";
import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import type { Api, Host, Project, Task } from "./api.ts";
import mark from "./logo-mark.svg";
import { imageFiles, usePictures } from "./pictures.tsx";
import { useAction, useEscape, useResource } from "./hooks.ts";
import { Button, IconButton, Menu, MenuItem, repoShort, StatusIcon } from "./ui.tsx";

export function NewTask({
  api,
  onClose,
  onCreated,
  goal: initialGoal = "",
  repo: initialRepo = "",
  backlog: initialBacklog = false,
  leaving = false,
}: {
  api: Api;
  /** text to start with, e.g. from ⌘K */
  goal?: string;
  repo?: string;
  backlog?: boolean;
  onClose: () => void;
  onCreated: (t: Task) => void;
  /** closing: play the exit animation */
  leaving?: boolean;
}) {
  const [goal, setGoal] = useState(initialGoal);
  const [host, setHost] = useState<Host>("ec2");
  const [cwd, setCwd] = useState("");
  const [repo, setRepo] = useState(initialRepo);
  const [repoFilter, setRepoFilter] = useState("");
  const [repoIdx, setRepoIdx] = useState(0);
  const [mainCheckout, setMainCheckout] = useState(false);
  const agents = useResource((signal) => api.agents(signal), { key: "agents" }).data ?? [];
  const projects = useResource((signal) => api.projects(signal), { key: "projects" }).data ?? [];
  const [picked, setAgent] = useState<string | null>(null);
  const agent = picked ?? agents.find((x) => x.default)?.id ?? null;
  const pics = usePictures();
  const appliedDefaults = useRef(false);

  // Apply a repo's saved defaults once when opened pre-bound to a project; late loads won't clobber user picks.
  useEffect(() => {
    if (appliedDefaults.current || !initialRepo || !projects.length) return;
    const p = projects.find((x) => x.full_name.toLowerCase() === initialRepo.toLowerCase() || x.name.toLowerCase() === initialRepo.toLowerCase());
    if (!p) return;
    appliedDefaults.current = true;
    if (p.default_host) setHost(p.default_host);
    if (p.default_agent) setAgent(p.default_agent);
  }, [initialRepo, projects]);

  const pickRepo = (p: Project | null) => {
    appliedDefaults.current = true;
    if (!p) {
      setRepo("");
      setMainCheckout(false);
      return;
    }
    setRepo(p.full_name);
    setCwd("");
    if (p.default_host) setHost(p.default_host);
    if (p.default_agent) setAgent(p.default_agent);
  };

  const filteredRepos = useMemo(() => {
    const q = repoFilter.trim().toLowerCase();
    const list = projects.filter((p) => !p.archived || q);
    if (!q) return list.slice(0, 20);
    return list.filter((p) => `${p.full_name} ${p.description}`.toLowerCase().includes(q)).slice(0, 25);
  }, [projects, repoFilter]);

  useEffect(() => setRepoIdx(0), [repoFilter]);

  const create = useAction(async (asBacklog: boolean) =>
    onCreated(
      await api.create({
        goal: goal.trim(),
        kind: "durable",
        host,
        repo: repo || undefined,
        cwd: !repo && cwd.trim() ? cwd.trim() : undefined,
        backlog: asBacklog || undefined,
        main_checkout: repo && mainCheckout ? true : undefined,
        agent: agent ?? undefined,
        images: pics.pictures.length ? pics.pictures.map((p) => p.data) : undefined,
      }),
    ),
  );
  const { busy, error: err } = create;
  const submit = (e?: FormEvent) => {
    e?.preventDefault();
    if (goal.trim()) void create.run(initialBacklog);
  };
  useEscape(onClose);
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
          <span className="modal-title">{initialBacklog ? "New backlog task" : "New agent"}</span>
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
          onKeyDown={(e) => e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing && (e.preventDefault(), void submit())}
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
                    onClick={() => ((appliedDefaults.current = true), setAgent(a.id), close())}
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
                  onClick={() => ((appliedDefaults.current = true), setHost(h.id), close())}
                />
              ))
            }
          </Menu>
          <Menu
            button={(_o, toggle) => (
              <button type="button" className="pill pill-btn" onClick={toggle}>
                <FolderSimple size={13} />
                {repo ? repoShort(repo) : "Repo"}
              </button>
            )}
          >
            {(close) => {
              const choices: (Project | null)[] = [null, ...filteredRepos];
              return (
                <div className="repo-menu">
                  <label className="repo-menu-search">
                    <MagnifyingGlass size={13} />
                    <input
                      autoFocus
                      value={repoFilter}
                      onChange={(e) => setRepoFilter(e.target.value)}
                      placeholder="Filter repos…"
                      onClick={(e) => e.stopPropagation()}
                      onKeyDown={(e) => {
                        if (e.nativeEvent.isComposing) return;
                        if (e.key === "ArrowDown") {
                          e.preventDefault();
                          setRepoIdx((i) => Math.min(choices.length - 1, i + 1));
                        } else if (e.key === "ArrowUp") {
                          e.preventDefault();
                          setRepoIdx((i) => Math.max(0, i - 1));
                        } else if (e.key === "Enter") {
                          e.preventDefault();
                          e.stopPropagation();
                          pickRepo(choices[repoIdx] ?? null);
                          setRepoFilter("");
                          close();
                        }
                      }}
                    />
                  </label>
                  <div className="repo-menu-list">
                    <MenuItem
                      label="No repo (custom folder)"
                      checked={!repo}
                      active={repoIdx === 0}
                      onMouseMove={() => setRepoIdx(0)}
                      onClick={() => (pickRepo(null), setRepoFilter(""), close())}
                    />
                    {filteredRepos.map((p, i) => (
                      <MenuItem
                        key={p.full_name}
                        icon={<FolderSimple size={14} />}
                        label={p.name}
                        hint={p.pinned ? "Pinned" : undefined}
                        checked={repo.toLowerCase() === p.full_name.toLowerCase()}
                        active={repoIdx === i + 1}
                        onMouseMove={() => setRepoIdx(i + 1)}
                        onClick={() => (pickRepo(p), setRepoFilter(""), close())}
                      />
                    ))}
                  </div>
                </div>
              );
            }}
          </Menu>
          {repo ? (
            <button
              type="button"
              className="pill pill-btn"
              onClick={() => setMainCheckout(!mainCheckout)}
              title={mainCheckout ? "Runs directly in the repo's main checkout" : "Creates an isolated git worktree automatically"}
            >
              <GitBranch size={13} />
              {mainCheckout ? "Main checkout" : "Auto worktree"}
            </button>
          ) : (
            <label className="pill pill-input">
              <FolderSimple size={13} />
              <input
                value={cwd}
                onChange={(e) => setCwd(e.target.value)}
                placeholder={HOSTS.find((h) => h.id === host)!.root}
                aria-label="Folder"
              />
            </label>
          )}
        </div>
        <footer className="modal-foot">
          {pics.input}
          {pics.button}
          {pics.problemLine}
          {err && <p className="form-error">{err}</p>}
          <span className="grow" />
          <Button variant={initialBacklog ? "primary" : "secondary"} disabled={busy || !goal.trim()} onClick={() => void create.run(true)}>
            <StatusIcon status="backlog" size={12} />
            Save to backlog
          </Button>
          <Button variant={initialBacklog ? "secondary" : "primary"} disabled={busy || !goal.trim()} onClick={() => void create.run(false)}>
            Start agent
          </Button>
        </footer>
      </form>
    </>
  );
}
