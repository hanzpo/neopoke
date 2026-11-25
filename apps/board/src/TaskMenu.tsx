import { ArrowSquareOut, CheckCircle, Copy, DotsThree, Eye, EyeSlash, GitPullRequest, Play, Stop, Trash } from "@phosphor-icons/react";
import type { Api, Task } from "./api.ts";
import { toLoadError } from "./hooks.ts";
import { IconButton, isFinished, Menu, MenuItem, toast } from "./ui.tsx";

/** What you'd do to a task without opening it, from its card. */
export function TaskMenu({ api, t, onOpen, onChanged, className = "" }: { api: Api; t: Task; onOpen: () => void; onChanged: () => void; className?: string }) {
  const live = t.status === "running" || t.status === "queued";
  const run = (p: Promise<unknown>) => void p.then(onChanged, (e: unknown) => (toast(toLoadError(e).message), onChanged()));
  return (
    <Menu
      align="end"
      button={(_o, toggle) => (
        <IconButton
          label="Task actions"
          className={`small card-menu ${className}`}
          onClick={(e) => (e.stopPropagation(), toggle())}
          onPointerDown={(e) => e.stopPropagation()}
          onMouseDown={(e) => e.stopPropagation()}
        >
          <DotsThree size={16} weight="bold" />
        </IconButton>
      )}
    >
      {(close) => {
        const act = (f: () => void) => () => (f(), close());
        return (
          <>
            <MenuItem icon={<ArrowSquareOut size={14} />} label="Open" onClick={act(onOpen)} />
            {t.status === "backlog" && <MenuItem icon={<Play size={14} />} label="Start agent" onClick={act(() => run(api.startTask(t.id)))} />}
            {t.status === "backlog" && (
              <MenuItem
                icon={<Trash size={14} />}
                label="Delete"
                onClick={act(() => run(api.deleteTask(t.id)))}
              />
            )}
            {live && <MenuItem icon={<Stop size={14} />} label={t.status === "queued" ? "Cancel" : t.kind === "durable" ? "Interrupt" : "Stop"} onClick={act(() => run(api.stop(t.id)))} />}
            {t.kind === "durable" && t.window && (
              <MenuItem
                icon={<CheckCircle size={14} />}
                label={t.status === "done" ? "Close window" : "Mark done"}
                onClick={act(() => confirm(`Mark task #${t.id} done and close its window?`) && run(api.close(t.id)))}
              />
            )}
            {t.worktree_state === "kept" && (
              <MenuItem
                icon={<Trash size={14} />}
                label="Remove worktree"
                onClick={act(() => confirm(`Delete kept worktree for #${t.id}? Unpushed changes will be lost.`) && run(api.removeWorktree(t.id)))}
              />
            )}
            {isFinished(t.status) && (
              <MenuItem icon={t.hidden ? <Eye size={14} /> : <EyeSlash size={14} />} label={t.hidden ? "Unhide" : "Hide"} onClick={act(() => run(api.hide(t.id, !t.hidden)))} />
            )}
            {t.pr && <MenuItem icon={<GitPullRequest size={14} />} label={`Open pull request #${t.pr.number}`} onClick={act(() => window.open(t.pr!.url, "_blank", "noreferrer"))} />}
            {t.attach && t.status !== "backlog" && (
              <MenuItem
                icon={<Copy size={14} />}
                label="Copy attach command"
                onClick={act(() =>
                  void navigator.clipboard.writeText(t.attach!).then(
                    () => toast("Copied the attach command."),
                    () => toast("Couldn't copy the attach command."),
                  ),
                )}
              />
            )}
          </>
        );
      }}
    </Menu>
  );
}
