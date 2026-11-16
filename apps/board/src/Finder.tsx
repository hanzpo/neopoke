import { MagnifyingGlass } from "@phosphor-icons/react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { useEscape } from "./hooks.ts";

export type FinderItem = { key: string; icon: ReactNode; label: string; hint?: string; run: () => void };

/** A palette-style picker: type to filter, arrows to move, Enter to pick. */
export function Finder({
  placeholder,
  items,
  onClose,
}: {
  placeholder: string;
  /** what to show for the query, best first */
  items: (q: string) => FinderItem[];
  onClose: () => void;
}) {
  const [q, setQ] = useState("");
  const [at, setAt] = useState(0);
  const list = useRef<HTMLDivElement>(null);
  useEscape(onClose);
  const shown = items(q).slice(0, 50);
  useEffect(() => setAt(0), [q]);
  useEffect(() => {
    list.current?.querySelector(".palette-item.on")?.scrollIntoView({ block: "nearest" });
  }, [at]);
  const pick = (it: FinderItem | undefined) => {
    if (!it) return;
    onClose();
    it.run();
  };
  return (
    <>
      <div className="scrim" onClick={onClose} />
      <div className="palette" role="dialog" aria-label={placeholder}>
        <label className="palette-input">
          <MagnifyingGlass size={16} />
          <input
            autoFocus
            value={q}
            placeholder={placeholder}
            onChange={(e) => setQ(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "ArrowDown") (e.preventDefault(), setAt((a) => Math.min(shown.length - 1, a + 1)));
              if (e.key === "ArrowUp") (e.preventDefault(), setAt((a) => Math.max(0, a - 1)));
              if (e.key === "Enter") (e.preventDefault(), pick(shown[at]));
            }}
          />
        </label>
        <div className="palette-list" ref={list}>
          {shown.map((it, i) => (
            <button key={it.key} className={`palette-item ${i === at ? "on" : ""}`} onMouseMove={() => setAt(i)} onClick={() => pick(it)}>
              <span className="palette-icon">{it.icon}</span>
              <span className="palette-label">{it.label}</span>
              {it.hint && <span className="palette-hint">{it.hint}</span>}
            </button>
          ))}
          {!shown.length && <p className="list-empty">No matches</p>}
        </div>
      </div>
    </>
  );
}
