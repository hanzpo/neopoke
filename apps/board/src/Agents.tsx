import { ChatsCircle, Kanban, ListBullets, Selection } from "@phosphor-icons/react";
import type { ReactNode } from "react";
import type { Api, Host, Task, Usage } from "./api.ts";
import type { LineStore } from "./live.ts";
import { BoardView } from "./Board.tsx";
import { CanvasView } from "./Canvas.tsx";
import { HOSTS } from "./hosts.tsx";
import { ListView } from "./List.tsx";
import { ChatsView } from "./Chats.tsx";
import type { HiddenControls } from "./ui.tsx";

export type AgentsMode = "board" | "list" | "canvas" | "chats";

const MODES: { id: AgentsMode; name: string; icon: ReactNode }[] = [
  { id: "board", name: "Board", icon: <Kanban size={14} /> },
  { id: "list", name: "List", icon: <ListBullets size={14} /> },
  { id: "canvas", name: "Canvas", icon: <Selection size={14} /> },
  { id: "chats", name: "Chats", icon: <ChatsCircle size={14} /> },
];

/** The coding agents as a board by state, a list, a canvas, or chats. */
export function AgentsView(p: {
  api: Api;
  mode: AgentsMode;
  onMode: (m: AgentsMode) => void;
  tasks: Task[];
  loaded: boolean;
  failed: boolean;
  filtered: boolean;
  lines: LineStore;
  host: "all" | Host;
  onHost: (h: "all" | Host) => void;
  onOpen: (id: number) => void;
  onNew: (opts?: { backlog?: boolean }) => void;
  onChanged: () => void;
  hidden: HiddenControls;
  usage: Usage | null;
  names: Record<string, string>;
  main?: string;
  filter: ReactNode;
  extra: ReactNode;
  chat: number | null;
  onChat: (id: number | null) => void;
}) {
  return (
    <>
      <header className="view-head">
        <h1 className="view-title">Agents</h1>
        <div className="tabs" role="tablist" aria-label="View">
          {MODES.map((m) => (
            <button
              key={m.id}
              role="tab"
              aria-selected={p.mode === m.id}
              className={p.mode === m.id ? "on" : ""}
              onClick={() => p.onMode(m.id)}
            >
              {m.icon}
              <span className="tab-label">{m.name}</span>
            </button>
          ))}
        </div>
        {p.mode !== "list" && p.mode !== "chats" && (
          <div className="tabs host-filter hide-sm" role="group" aria-label="Host">
            {[{ id: "all" as const, name: "All hosts" }, ...HOSTS].map((h) => (
              <button key={h.id} className={p.host === h.id ? "on" : ""} onClick={() => p.onHost(h.id)}>
                {h.name}
              </button>
            ))}
          </div>
        )}
        <span className="grow" />
        {p.mode !== "chats" && p.filter}
        {p.extra}
      </header>
      <div className={`view-body view-${p.mode}`} key={p.mode}>
        {p.mode === "board" ? (
          <BoardView
            api={p.api}
            onChanged={p.onChanged}
            tasks={p.tasks}
            loaded={p.loaded}
            failed={p.failed}
            filtered={p.filtered}
            onOpen={p.onOpen}
            onNew={p.onNew}
            usage={p.usage}
            names={p.names}
            main={p.main}
            hidden={p.hidden}
          />
        ) : p.mode === "chats" ? (
          <ChatsView api={p.api} tasks={p.tasks} open={p.chat} onOpen={p.onChat} onChanged={p.onChanged} />
        ) : p.mode === "list" ? (
          <ListView tasks={p.tasks} loaded={p.loaded} filtered={p.filtered} onOpen={p.onOpen} hidden={p.hidden} />
        ) : (
          <CanvasView api={p.api} tasks={p.tasks} lines={p.lines} onOpen={p.onOpen} hidden={p.hidden} onChanged={p.onChanged} />
        )}
      </div>
    </>
  );
}
