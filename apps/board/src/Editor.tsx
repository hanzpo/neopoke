import { autocompletion, completionKeymap, type Completion, type CompletionContext } from "@codemirror/autocomplete";
import { defaultKeymap, history, historyKeymap, indentWithTab } from "@codemirror/commands";
import { markdown, markdownLanguage } from "@codemirror/lang-markdown";
import { HighlightStyle, syntaxHighlighting } from "@codemirror/language";
import { Compartment, EditorSelection, EditorState, RangeSetBuilder, StateEffect } from "@codemirror/state";
import { Decoration, EditorView, keymap, ViewPlugin, WidgetType, type DecorationSet, type ViewUpdate } from "@codemirror/view";
import { tags as t } from "@lezer/highlight";
import { useEffect, useRef } from "react";
import { useResolvedTheme } from "./prefs.ts";

const look = HighlightStyle.define([
  { tag: t.heading1, fontSize: "1.6em", fontWeight: "590", color: "var(--text-1)", lineHeight: "1.4" },
  { tag: t.heading2, fontSize: "1.3em", fontWeight: "590", color: "var(--text-1)" },
  { tag: t.heading3, fontSize: "1.1em", fontWeight: "590", color: "var(--text-1)" },
  { tag: [t.heading4, t.heading5, t.heading6], fontWeight: "590", color: "var(--text-1)" },
  { tag: t.strong, fontWeight: "590", color: "var(--text-1)" },
  { tag: t.emphasis, fontStyle: "italic" },
  { tag: t.strikethrough, textDecoration: "line-through", color: "var(--text-3)" },
  { tag: t.link, color: "var(--link)" },
  { tag: t.url, color: "var(--text-3)" },
  { tag: [t.processingInstruction, t.meta, t.contentSeparator], color: "var(--text-4)" },
  { tag: t.monospace, fontFamily: "var(--mono)", fontSize: "0.88em", color: "var(--text-1)" },
  { tag: t.quote, color: "var(--text-3)" },
  { tag: t.list, color: "var(--text-3)" },
]);

const themeSpec = {
  "&": { color: "var(--text-2)", backgroundColor: "transparent", fontSize: "15px" },
  "&.cm-focused": { outline: "none" },
  ".cm-scroller": { fontFamily: "var(--sans)", lineHeight: "1.65", overflow: "visible" },
  ".cm-content": { padding: "0 0 40vh", caretColor: "var(--text-1)", fontFeatureSettings: '"cv01", "ss03"' },
  ".cm-line": { padding: "0" },
  ".cm-cursor": { borderLeftColor: "var(--text-1)" },
  "&.cm-focused .cm-selectionBackground, .cm-selectionBackground, ::selection": {
    backgroundColor: "color-mix(in srgb, var(--brand) 36%, transparent) !important",
  },
  ".cm-wikilink": { color: "var(--link)", cursor: "pointer" },
  ".cm-wikilink.cm-missing": { opacity: "0.6" },
  ".cm-tooltip.cm-tooltip-autocomplete": {
    background: "var(--pop)",
    border: "1px solid var(--line-3)",
    borderRadius: "8px",
    padding: "4px",
    boxShadow: "var(--shadow-popover)",
  },
  ".cm-tooltip.cm-tooltip-autocomplete > ul": { fontFamily: "var(--sans)", maxHeight: "16em", minWidth: "240px" },
  ".cm-tooltip.cm-tooltip-autocomplete > ul > li": {
    display: "flex",
    alignItems: "baseline",
    gap: "8px",
    padding: "5px 8px",
    borderRadius: "5px",
    color: "var(--text-2)",
    fontSize: "13px",
  },
  ".cm-tooltip.cm-tooltip-autocomplete > ul > li[aria-selected]": { background: "var(--active)", color: "var(--text-1)" },
  ".cm-completionIcon": { display: "none" },
  ".cm-completionLabel": { flex: "none" },
  ".cm-completionMatchedText": { textDecoration: "none", fontWeight: "590", color: "var(--text-1)" },
  ".cm-completionDetail": { marginLeft: "auto", fontStyle: "normal", color: "var(--text-4)", fontSize: "12px", overflow: "hidden", textOverflow: "ellipsis" },
  ".cm-codeline": { backgroundColor: "rgb(var(--ink) / 0.03)", fontFamily: "var(--mono)", fontSize: "13px" },
  ".cm-task": { display: "inline-flex", verticalAlign: "-2px", marginRight: "6px", cursor: "pointer" },
  ".cm-done": { color: "var(--text-3)", textDecoration: "line-through" },
  ".cm-meta, .cm-meta *": { color: "var(--text-4) !important", fontSize: "13px" },
  ".cm-frontmatter, .cm-frontmatter *": {
    color: "var(--text-4) !important",
    fontFamily: "var(--mono)",
    fontSize: "12px !important",
    fontWeight: "400 !important",
    lineHeight: "1.6",
  },
};

const darkTheme = EditorView.theme(themeSpec, { dark: true });
const lightTheme = EditorView.theme(themeSpec, { dark: false });

class Box extends WidgetType {
  constructor(readonly on: boolean) {
    super();
  }
  eq(o: Box) {
    return o.on === this.on;
  }
  toDOM() {
    const s = document.createElement("span");
    s.className = "cm-task";
    s.setAttribute("aria-label", this.on ? "Done" : "Not done");
    s.innerHTML = this.on
      ? '<svg width="14" height="14" viewBox="0 0 14 14"><path fill="var(--indigo)" fill-rule="evenodd" d="M7 0a7 7 0 1 0 0 14A7 7 0 0 0 7 0Zm4.1 5.1a.85.85 0 0 0-1.2-1.2L5.5 8.3 4.1 6.9a.85.85 0 0 0-1.2 1.2l2 2c.33.33.87.33 1.2 0l5-5Z"/></svg>'
      : '<svg width="14" height="14" viewBox="0 0 14 14"><circle cx="7" cy="7" r="6" fill="none" stroke="var(--text-3)" stroke-width="1.5"/></svg>';
    return s;
  }
  ignoreEvent() {
    return false;
  }
}

const TASK = /^(\s*[-*+] )\[( |x|X)\]/;
const WIKI = /\[\[([^\]|#]+)(?:#[^\]|]*)?(?:\|[^\]]*)?\]\]/g;
const META = /\[[a-z][\w-]*:: [^\]]*\]|\s\^[a-z0-9-]+$/g;

function frontmatterEnd(view: EditorView): number {
  const doc = view.state.doc;
  if (doc.lines < 2 || doc.line(1).text.trim() !== "---") return 0;
  for (let i = 2; i <= Math.min(doc.lines, 60); i++) if (doc.line(i).text.trim() === "---") return i;
  return 0;
}

/** A note a [[link]] can point at. */
export type LinkTarget = { name: string; detail: string; mtime: number };

/** Notes changed outside the editor, so links need their missing marks redone. */
const relink = StateEffect.define<null>();

function decorate(view: EditorView, exists: (name: string) => boolean): DecorationSet {
  const b = new RangeSetBuilder<Decoration>();
  let fence = false;
  const front = frontmatterEnd(view);
  for (const { from, to } of view.visibleRanges) {
    let pos = from;
    while (pos <= to) {
      const line = view.state.doc.lineAt(pos);
      const text = line.text;
      if (line.number <= front) {
        b.add(line.from, line.from, Decoration.line({ class: "cm-frontmatter" }));
      } else if (/^\s*```/.test(text)) {
        fence = !fence;
        b.add(line.from, line.from, Decoration.line({ class: "cm-codeline" }));
      } else if (fence) {
        b.add(line.from, line.from, Decoration.line({ class: "cm-codeline" }));
      } else {
        const m = TASK.exec(text);
        const marks: [number, number, Decoration][] = [];
        if (m) {
          const at = line.from + m[1]!.length;
          const on = m[2] !== " ";
          marks.push([at, at + 3, Decoration.replace({ widget: new Box(on) })]);
          if (on) marks.push([at + 3, line.to, Decoration.mark({ class: "cm-done" })]);
        }
        for (const w of text.matchAll(META)) marks.push([line.from + w.index!, line.from + w.index! + w[0].length, Decoration.mark({ class: "cm-meta" })]);
        for (const w of text.matchAll(WIKI))
          marks.push([
            line.from + w.index!,
            line.from + w.index! + w[0].length,
            Decoration.mark({ class: exists(w[1]!) ? "cm-wikilink" : "cm-wikilink cm-missing", attributes: { "data-link": w[1]! } }),
          ]);
        marks.sort((a, z) => a[0] - z[0]);
        for (const [f, e, d] of marks) if (e > f || d.spec.widget) b.add(f, e, d);
      }
      pos = line.to + 1;
    }
  }
  return b.finish();
}

const extras = (exists: (name: string) => boolean) =>
  ViewPlugin.fromClass(
    class {
      decorations: DecorationSet;
      constructor(view: EditorView) {
        this.decorations = decorate(view, exists);
      }
      update(u: ViewUpdate) {
        if (u.docChanged || u.viewportChanged || u.transactions.some((tr) => tr.effects.some((e) => e.is(relink))))
          this.decorations = decorate(u.view, exists);
      }
    },
    { decorations: (v) => v.decorations },
  );

/** Redraws which links point at notes that exist. */
export function refreshLinks(view: EditorView) {
  view.dispatch({ effects: relink.of(null) });
}

/** After [[, suggests notes; picking one writes its name and closes the link. */
const linkCompletion = (targets: () => LinkTarget[]) => (cx: CompletionContext) => {
  const m = cx.matchBefore(/\[\[[^\[\]|#\n]*$/);
  if (!m) return null;
  const close = cx.state.sliceDoc(cx.pos, cx.pos + 2) === "]]";
  const options: Completion[] = targets()
    .sort((a, b) => b.mtime - a.mtime)
    .map((t) => ({
      label: t.name.split("/").pop()!,
      detail: t.detail,
      apply: (view, _c, from, to) =>
        view.dispatch({ changes: { from, to: close ? to + 2 : to, insert: `${t.name}]]` }, selection: EditorSelection.cursor(from + t.name.length + 2) }),
    }));
  return { from: m.from + 2, options, validFor: /^[^\[\]|#\n]*$/ };
};

const wrap = (mark: string) => (view: EditorView) => {
  view.dispatch(
    view.state.changeByRange((r) => {
      const inner = view.state.sliceDoc(r.from, r.to);
      const before = view.state.sliceDoc(r.from - mark.length, r.from);
      const after = view.state.sliceDoc(r.to, r.to + mark.length);
      if (before === mark && after === mark)
        return { changes: [{ from: r.from - mark.length, to: r.from }, { from: r.to, to: r.to + mark.length }], range: EditorSelection.range(r.from - mark.length, r.to - mark.length) };
      return { changes: { from: r.from, to: r.to, insert: `${mark}${inner}${mark}` }, range: EditorSelection.range(r.from + mark.length, r.to + mark.length) };
    }),
  );
  return true;
};

/** ⌘L: a plain line becomes a task, a list item gets a box, and a box flips. */
const toggleCheck = (view: EditorView) => {
  const lines = new Set<number>();
  for (const r of view.state.selection.ranges) for (let l = view.state.doc.lineAt(r.from).number; l <= view.state.doc.lineAt(r.to).number; l++) lines.add(l);
  const changes = [...lines].map((n) => {
    const line = view.state.doc.line(n);
    const box = /^(\s*(?:[-*+]|\d+[.)])\s+\[)([ xX])\]/.exec(line.text);
    if (box) return { from: line.from + box[1]!.length, to: line.from + box[1]!.length + 1, insert: box[2] === " " ? "x" : " " };
    const item = /^(\s*(?:[-*+]|\d+[.)])\s+)/.exec(line.text);
    if (item) return { from: line.from + item[1]!.length, insert: "[ ] " };
    const indent = /^\s*/.exec(line.text)![0].length;
    return { from: line.from + indent, insert: "- [ ] " };
  });
  view.dispatch({ changes });
  return true;
};

/** Applies text as the smallest change, so the cursor stays put when an outside edit lands. */
export function replaceText(view: EditorView, text: string) {
  const cur = view.state.doc.toString();
  if (cur === text) return;
  let a = 0;
  while (a < cur.length && a < text.length && cur[a] === text[a]) a++;
  let z = 0;
  while (z < cur.length - a && z < text.length - a && cur[cur.length - 1 - z] === text[text.length - 1 - z]) z++;
  view.dispatch({ changes: { from: a, to: cur.length - z, insert: text.slice(a, text.length - z) }, userEvent: "outside" });
}

/** A Markdown editor that reads like a document: real headings, clickable checkboxes,
 *  wikilinks that open on click with ⌘ or Ctrl. */
export function Editor({
  text,
  onChange,
  onLink,
  bind,
  targets = () => [],
  exists = () => true,
}: {
  text: string;
  onChange: (text: string) => void;
  onLink: (name: string) => void;
  /** notes a [[ can suggest */
  targets?: () => LinkTarget[];
  /** whether a link's note exists; missing ones are drawn faded */
  exists?: (name: string) => boolean;
  /** hands out the view, for outside changes */
  bind?: (v: EditorView | null) => void;
}) {
  const host = useRef<HTMLDivElement>(null);
  const viewRef = useRef<EditorView | null>(null);
  const themeSlot = useRef(new Compartment());
  const resolved = useResolvedTheme();
  const initialDark = useRef(resolved === "dark");
  const cb = useRef({ onChange, onLink, targets, exists });
  cb.current = { onChange, onLink, targets, exists };
  useEffect(() => {
    const view = new EditorView({
      parent: host.current!,
      state: EditorState.create({
        doc: text,
        extensions: [
          history(),
          autocompletion({ override: [linkCompletion(() => cb.current.targets())], icons: false }),
          keymap.of([
            ...completionKeymap,
            { key: "Mod-b", run: wrap("**") },
            { key: "Mod-i", run: wrap("*") },
            { key: "Mod-l", run: toggleCheck },
            indentWithTab,
            ...defaultKeymap,
            ...historyKeymap,
          ]),
          markdown({ base: markdownLanguage }),
          syntaxHighlighting(look),
          EditorView.lineWrapping,
          themeSlot.current.of(initialDark.current ? darkTheme : lightTheme),
          extras((n) => cb.current.exists(n)),
          EditorView.updateListener.of((u) => {
            if (u.docChanged && !u.transactions.every((tr) => tr.isUserEvent("outside"))) cb.current.onChange(u.state.doc.toString());
          }),
          EditorView.domEventHandlers({
            mousedown: (e, v) => {
              const el = e.target instanceof Element ? e.target : null;
              const box = el?.closest(".cm-task");
              if (box) {
                const pos = v.posAtDOM(box);
                const line = v.state.doc.lineAt(pos);
                const m = TASK.exec(line.text);
                if (m) {
                  const at = line.from + m[1]!.length + 1;
                  v.dispatch({ changes: { from: at, to: at + 1, insert: m[2] === " " ? "x" : " " } });
                }
                e.preventDefault();
                return true;
              }
              const link = el?.closest(".cm-wikilink");
              if (link && (e.metaKey || e.ctrlKey)) {
                cb.current.onLink(link.getAttribute("data-link") ?? "");
                e.preventDefault();
                return true;
              }
              return false;
            },
          }),
        ],
      }),
    });
    viewRef.current = view;
    bind?.(view);
    return () => {
      viewRef.current = null;
      bind?.(null);
      view.destroy();
    };
  }, []);
  useEffect(() => {
    viewRef.current?.dispatch({
      effects: themeSlot.current.reconfigure(resolved === "dark" ? darkTheme : lightTheme),
    });
  }, [resolved]);
  return <div className="editor" ref={host} />;
}
