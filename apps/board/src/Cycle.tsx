import { CaretLeft, CaretRight, Plus, X } from "@phosphor-icons/react";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { Api, CycleDay, CycleSummary } from "./api.ts";
import { IconButton } from "./ui.tsx";

const FLOWS: { id: CycleDay["flow"]; label: string }[] = [
  { id: "none", label: "None" },
  { id: "spotting", label: "Spotting" },
  { id: "light", label: "Light" },
  { id: "medium", label: "Medium" },
  { id: "heavy", label: "Heavy" },
];

const PHASE: Record<string, string> = {
  period: "Period",
  follicular: "Follicular",
  fertile: "Fertile window",
  luteal: "Luteal",
  late: "Late",
};

const iso = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
const parse = (s: string) => new Date(`${s}T00:00:00`);
const add = (s: string, n: number) => {
  const d = parse(s);
  d.setDate(d.getDate() + n);
  return iso(d);
};
const span = (a: string, b: string) => Math.round((parse(b).getTime() - parse(a).getTime()) / 86400_000);
const short = (s: string) => parse(s).toLocaleDateString([], { month: "short", day: "numeric" });
const inRange = (d: string, a: string, b: string) => d >= a && d <= b;

/** A period tracker: log days, see the cycle and what's coming. Nothing is sent anywhere. */
export function CycleView({ api, extra }: { api: Api; extra: ReactNode }) {
  const [data, setData] = useState<CycleSummary | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [month, setMonth] = useState(() => {
    const d = new Date();
    return new Date(d.getFullYear(), d.getMonth(), 1);
  });
  const [editing, setEditing] = useState<{ day: string; anchor: DOMRect } | null>(null);
  const [name, setName] = useState("");
  const load = useCallback(() => api.cycle().then(setData, (e: Error) => setError(e.message)), [api]);
  useEffect(() => void load(), [load]);
  useEffect(() => {
    api.settings().then(
      (l) => setName(String(l.find((s) => s.key === "cycle.name")?.value ?? "")),
      () => {},
    );
  }, [api]);

  const logged = useMemo(() => new Map((data?.days ?? []).map((d) => [d.day, d])), [data]);
  const save = (d: CycleDay) => {
    setData((s) => s && { ...s, days: [...s.days.filter((x) => x.day !== d.day), d].sort((a, b) => a.day.localeCompare(b.day)) });
    api.logCycle(d).then(setData, (e: Error) => (setError(e.message), load()));
  };

  const today = data?.today ?? iso(new Date());
  const next = data?.next[0];
  const months = [month, new Date(month.getFullYear(), month.getMonth() + 1, 1)];
  const periods = [...(data?.periods ?? [])].reverse();

  return (
    <>
      <header className="view-head">
        <h1 className="view-title">Cycle</h1>
        {name && <span className="view-sub">{name}</span>}
        <span className="grow" />
        <button className="btn btn-secondary" onClick={(e) => setEditing({ day: today, anchor: e.currentTarget.getBoundingClientRect() })}>
          <Plus size={14} />
          <span className="btn-label">Log today</span>
        </button>
        {extra}
      </header>
      <div className="view-body view-cycle">
        {error && <div className="banner">{error}</div>}
        {data && (
          <div className="cycle">
            <div className="cycle-stats">
              <Stat
                label="Cycle day"
                value={data.cycle_day ? `Day ${data.cycle_day}` : "–"}
                sub={data.cycle_day ? PHASE[data.phase] : "Nothing logged yet"}
              />
              <Stat
                label={data.late ? "Period late" : "Next period"}
                value={next ? (data.late ? `${data.late} day${data.late === 1 ? "" : "s"}` : short(next.period_start)) : "–"}
                sub={next && !data.late ? inDays(span(today, next.period_start)) : undefined}
              />
              <Stat
                label="Fertile window"
                value={next ? `${short(next.fertile_start)} – ${short(next.fertile_end)}` : "–"}
                sub={next ? `Ovulation ${short(next.ovulation)}` : undefined}
              />
              <Stat
                label="Average cycle"
                value={`${data.avg_cycle} days`}
                sub={data.estimated ? "Estimate" : `Period ${data.avg_period} days · varies ${data.spread} days`}
              />
            </div>

            <div className="cycle-cal-head">
              <IconButton label="Earlier" onClick={() => setMonth(new Date(month.getFullYear(), month.getMonth() - 1, 1))}>
                <CaretLeft size={14} />
              </IconButton>
              <IconButton label="Later" onClick={() => setMonth(new Date(month.getFullYear(), month.getMonth() + 1, 1))}>
                <CaretRight size={14} />
              </IconButton>
              <button
                className="btn btn-subtle small"
                onClick={() => {
                  const d = new Date();
                  setMonth(new Date(d.getFullYear(), d.getMonth(), 1));
                }}
              >
                Today
              </button>
              <span className="grow" />
              <span className="cycle-legend">
                <i className="lg period" />
                Period
                <i className="lg predicted" />
                Predicted
                <i className="lg fertile" />
                Fertile
                <i className="lg ovulation" />
                Ovulation
              </span>
            </div>
            <div className="cycle-months">
              {months.map((m) => (
                <Month
                  key={m.toISOString()}
                  month={m}
                  data={data}
                  logged={logged}
                  today={today}
                  onPick={(day, anchor) => setEditing({ day, anchor })}
                />
              ))}
            </div>

            {periods.length > 0 && (
              <section className="cycle-history">
                <div className="group-head">
                  <span className="group-title">History</span>
                  <span className="count">{periods.length}</span>
                </div>
                {periods.map((p) => (
                  <div key={p.start} className="row cycle-row">
                    <span className="row-title">
                      {short(p.start)}
                      {p.end !== p.start && ` – ${short(p.end)}`}
                    </span>
                    <span className="row-meta">
                      {p.days} day{p.days === 1 ? "" : "s"}
                    </span>
                    <span className="row-meta cycle-len">{p.length ? `${p.length}-day cycle` : "Current"}</span>
                  </div>
                ))}
              </section>
            )}
          </div>
        )}
      </div>
      {editing && data && (
        <DayEditor
          day={logged.get(editing.day) ?? { day: editing.day, flow: "none", symptoms: [], note: "" }}
          choices={data.symptom_choices}
          anchor={editing.anchor}
          onChange={save}
          onClose={() => setEditing(null)}
        />
      )}
    </>
  );
}

const inDays = (n: number) => (n === 0 ? "Today" : n === 1 ? "Tomorrow" : n > 0 ? `In ${n} days` : `${-n} days ago`);

function Stat({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="cycle-stat">
      <div className="cycle-stat-label">{label}</div>
      <div className="cycle-stat-value">{value}</div>
      {sub && <div className="cycle-stat-sub">{sub}</div>}
    </div>
  );
}

function Month({
  month,
  data,
  logged,
  today,
  onPick,
}: {
  month: Date;
  data: CycleSummary;
  logged: Map<string, CycleDay>;
  today: string;
  onPick: (day: string, anchor: DOMRect) => void;
}) {
  const first = new Date(month);
  const lead = (first.getDay() + 6) % 7;
  const count = new Date(month.getFullYear(), month.getMonth() + 1, 0).getDate();
  const cells: (string | null)[] = [
    ...Array(lead).fill(null),
    ...Array.from({ length: count }, (_, i) => iso(new Date(month.getFullYear(), month.getMonth(), i + 1))),
  ];
  const latest = data.periods.at(-1);
  return (
    <div className="cycle-month">
      <div className="cycle-month-name">{month.toLocaleDateString([], { month: "long", year: "numeric" })}</div>
      <div className="cycle-grid">
        {["M", "T", "W", "T", "F", "S", "S"].map((d, i) => (
          <span key={i} className="cycle-dow">
            {d}
          </span>
        ))}
        {cells.map((d, i) => {
          if (!d) return <span key={`x${i}`} />;
          const l = logged.get(d);
          const bleed = l && (l.flow === "light" || l.flow === "medium" || l.flow === "heavy");
          const predicted = !bleed && d > today && data.next.some((n) => inRange(d, n.period_start, n.period_end));
          const ongoing =
            !bleed && latest && d > latest.end && d <= today && d <= add(latest.start, data.avg_period - 1) && span(latest.end, d) <= 1;
          const fertile = data.next.some((n) => inRange(d, n.fertile_start, n.fertile_end));
          const ovulation = data.next.some((n) => n.ovulation === d);
          const cls = [
            "cycle-day",
            bleed && `flow-${l!.flow}`,
            l?.flow === "spotting" && "flow-spotting",
            (predicted || ongoing) && "predicted",
            fertile && "fertile",
            ovulation && "ovulation",
            d === today && "today",
            d > today && "future",
          ]
            .filter(Boolean)
            .join(" ");
          return (
            <button
              key={d}
              className={cls}
              onClick={(e) => onPick(d, e.currentTarget.getBoundingClientRect())}
              aria-label={parse(d).toDateString()}
            >
              <span className="cycle-num">{parse(d).getDate()}</span>
              {(l?.symptoms.length || l?.note) && <span className="cycle-mark" />}
            </button>
          );
        })}
      </div>
    </div>
  );
}

/** Edits one day next to where it was picked; every change saves. */
function DayEditor({
  day,
  choices,
  anchor,
  onChange,
  onClose,
}: {
  day: CycleDay;
  choices: string[];
  anchor: DOMRect;
  onChange: (d: CycleDay) => void;
  onClose: () => void;
}) {
  const [d, setD] = useState(day);
  const [note, setNote] = useState(day.note);
  const ref = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState<{ left: number; top: number; origin: string }>({
    left: anchor.left,
    top: anchor.bottom + 6,
    origin: "top left",
  });
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const w = el.offsetWidth;
    const h = el.offsetHeight;
    const below = anchor.bottom + 6 + h < innerHeight - 8;
    const left = Math.max(8, Math.min(anchor.left, innerWidth - w - 8));
    setPos({
      left,
      top: below ? anchor.bottom + 6 : Math.max(8, anchor.top - h - 6),
      origin: `${below ? "top" : "bottom"} ${anchor.left - left < w / 2 ? "left" : "right"}`,
    });
  }, [anchor]);
  useEffect(() => {
    const k = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    const down = (e: PointerEvent) => !ref.current?.contains(e.target as Node) && onClose();
    addEventListener("keydown", k);
    setTimeout(() => addEventListener("pointerdown", down));
    return () => {
      removeEventListener("keydown", k);
      removeEventListener("pointerdown", down);
    };
  }, [onClose]);
  const set = (next: CycleDay) => {
    setD(next);
    onChange(next);
  };
  const symptoms = [...new Set([...choices, ...d.symptoms])];
  return (
    <div
      className="cycle-editor"
      ref={ref}
      style={{ left: pos.left, top: pos.top, transformOrigin: pos.origin }}
      role="dialog"
      aria-label="Log day"
    >
      <div className="cycle-editor-head">
        <span>{parse(d.day).toLocaleDateString([], { weekday: "long", month: "long", day: "numeric" })}</span>
        <span className="grow" />
        <IconButton label="Close" className="small" onClick={onClose}>
          <X size={12} />
        </IconButton>
      </div>
      <div className="cycle-editor-label">Flow</div>
      <div className="tabs cycle-flows">
        {FLOWS.map((f) => (
          <button key={f.id} className={d.flow === f.id ? "on" : ""} onClick={() => set({ ...d, flow: f.id })}>
            {f.label}
          </button>
        ))}
      </div>
      <div className="cycle-editor-label">Symptoms</div>
      <div className="cycle-symptoms">
        {symptoms.map((s) => {
          const on = d.symptoms.includes(s);
          return (
            <button
              key={s}
              className={`pill pill-btn ${on ? "on" : ""}`}
              aria-pressed={on}
              onClick={() => set({ ...d, symptoms: on ? d.symptoms.filter((x) => x !== s) : [...d.symptoms, s] })}
            >
              {s[0].toUpperCase() + s.slice(1)}
            </button>
          );
        })}
      </div>
      <input
        className="setting-input cycle-note"
        placeholder="Note"
        value={note}
        onChange={(e) => setNote(e.target.value)}
        onBlur={() => note !== d.note && set({ ...d, note })}
        onKeyDown={(e) => e.key === "Enter" && e.currentTarget.blur()}
      />
    </div>
  );
}
