# Building UI that feels finished

Agent-built screens tend to stop at about 90%: every feature is there, but Escape closes
the wrong thing, a poll undoes an edit, an error flashes for one dropped request, and a
double click sends two requests. Each papercut is small. Together they make the app feel
generated. This file is how neopoke closes that last 10%, for any agent or person working
on the board (`apps/board`) or the iOS app (`apps/ios`).

## Why it happens

1. **"It renders" counts as done.** An agent can't feel a UI. Without a check that
   exercises the UI, the work ends when the typecheck passes.
2. **Each screen is built alone.** Each page got its own fetch, poll, busy flag and
   keydown listener. A fix to one (three misses before "can't reach neo") never reached
   the other five.
3. **State is a pile of booleans.** `loading`, `saving`, `error` and `editing` can be in
   combinations nobody designed. Async replies land out of order and overwrite newer
   state.
4. **Only the happy path gets designed.** Empty, error, slow, offline, double-click and
   phone-width states are left to chance.

## The practice

### 1. Build from the blocks, never beside them

If a page needs one of these, it uses the block. If the block doesn't fit, change the
block, so the fix reaches every page.

| Need | Board (`apps/board/src`) | iOS (`apps/ios/Agents`) |
|---|---|---|
| Load, poll, reload on a live event | `useResource` (hooks.ts) | `FetchHealth` + a `while !Task.isCancelled` loop |
| Optimistic edit | `resource.act(call, change)` | patch, then reload |
| A button or form that calls neo | `useAction` (one run at a time, error cleared on retry) | `defer { busy = false }` |
| Autosave of a whole object | `useSaver` (one in flight, newest wins) | chained `Task` + generation check (ProfileEditor) |
| Search as you type | `useSearch` | cancel the previous `Task` (NotesView search) |
| A sent message shown before the server has it | `usePending` | — |
| Escape closes the top layer | `useEscape` (pages pass `page: true`) | system |
| A shortcut | `useHotkey` | — |
| Rename in place | `InlineEdit` (Enter saves, Escape cancels, commits once) | — |
| A failed load | `ErrorBanner` (the shell alone shows "can't reach neo") | `ErrorRow`, `FormError` |
| A toast | `toast(...)` (Sonner's rules: 4s, pauses on hover and hidden tab, swipe to dismiss) | `model.show` |
| Times | `shortTime`, `shortDateTime`, `ago` | `String.date`, `.ago` |
| Per-device preference | `useStored` | `@AppStorage` |

The hooks have tests (`apps/board/src/hooks.test.tsx`). A bug in one gets a test there.

### 2. Make every flow with more than one async flag a state machine

This follows OpenCode's Rune rules: model any behaviour with modes as one explicit machine,
not loose booleans. On the daemon, `internal/fsm` already does this for tasks
(`tasks.Lifecycles`, one per kind), jobs (`jobs.Pipeline`) and scheduler runs
(`scheduler.Runs`). Every status write is a checked move (`Store.Move`), and callers act
on whether it happened. In the UI the same idea means:

- One `useState` holding a union (`{ kind: "idle" } | { kind: "saving" } | ...`), or a
  block that owns the machine (useAction, useSaver).
- Every async reply checks that it is still the newest (`seq` in useResource, the
  generation in ProfileEditor) before it writes.
- For each state, list the events that can arrive in it (stop while starting, message
  while starting, reply after unmount) and decide each one.

### 3. Rules to check before calling UI work done

From Emil Kowalski, Rauno Freiberg / Vercel's interface guidelines, Linear, and this
repo's taste. Each one can be checked with a yes or a no.

1. Escape closes only the top layer: a menu, then a dialog, then the page. Escape in a
   text box leaves the box first.
2. Bare-key shortcuts don't fire while typing or under a menu or dialog.
3. A button that calls neo can't send twice. Its error clears when you try again.
4. A failed send keeps what was typed.
5. A poll never undoes an edit the user just made.
6. "Can't reach neo" shows once, from the shell, after three misses in a row.
7. Every list has a designed loading, empty, error and long-content state. Skeletons
   match the final layout.
8. Nothing is wider than a 390px phone screen. Tap targets are at least 44px on touch
   and 24px with a mouse. Inputs on a phone use 16px text or larger.
9. Motion is under 300ms, uses ease-out (`cubic-bezier(0.23, 1, 0.32, 1)`), and exits
   run faster than entrances. Never ease-in, never `transition: all`. Animate only
   `transform` and `opacity`.
10. Nothing animates on a keyboard action or on something used dozens of times a day
    (the command palette, list navigation).
11. Entrances start from `scale(0.95)` plus opacity, never `scale(0)`. Popovers grow
    from their trigger.
12. `prefers-reduced-motion` gets a fade or nothing.
13. Hover effects sit behind `@media (hover: hover)`. Pressed buttons respond
    (`scale(0.97)`).
14. Numbers that change use `tabular-nums`. Ellipses are `…`.
15. Icon-only buttons have a label, which is also their tooltip.
16. No copy that the controls already make obvious. No glows, gradients-for-flair,
    letterspaced uppercase labels or coloured accent stripes.

### 4. Look at it before saying it's done

```
pnpm --filter @neopoke/board test   # the blocks
pnpm --filter @neopoke/board walk   # every view at 390px and 1280px, plus the keyboard
```

`walk` starts the board in demo mode (`?demo`, a fake API), visits every view, presses
the shortcuts and Escape in the order a person would, and fails on a console error, a
page wider than the screen, or a key that does the wrong thing. It saves a screenshot of
each step and prints where. Read the screenshots. That is the step agents skip, and it is
where most papercuts show. When a change adds a view or a flow, add a step to
`scripts/walk.mjs`.

For iOS, build in Xcode and click through the demo mode (`Demo.swift`) at the smallest
phone size before a TestFlight.

### 5. Keep a papercut list

When you see one you won't fix now, add it below. Linear fixes one 30-minute papercut a
week per engineer ("Quality Wednesdays"). Do the same: pick one from this list at the
start of any UI session.

- Board, Jobs: on a phone the filter pills are cut off at the edge with no fade to show
  they scroll.
- Board, Canvas: the save-error banner sits on the pan surface, so dragging on it pans.
- Board, Settings: `TextControl` and the jobs `ProfileInput` are the same commit-on-blur
  field written twice.
- iOS, Jobs: edit, move and fill patch rows from out-of-order replies, and the 5s poll can
  flick an optimistic change back (the board fixed this with `act`).
- iOS, Cycle: `save` has the same out-of-order problem.
- iOS, Notes: `NoteDoc` keeps `loaded`, `saving`, `pending` and `state` as separate
  fields; a failed load still lets an edit save over an empty base.
- iOS: swipe actions disagree on tint, and closing a browser tab or muting a channel
  swallows errors.

## Sources

- Emil Kowalski: [Great animations](https://emilkowal.ski/ui/great-animations),
  [You don't need animations](https://emilkowal.ski/ui/you-dont-need-animations),
  [Building a toast component](https://emilkowal.ski/ui/building-a-toast-component),
  [Developing taste](https://emilkowal.ski/ui/developing-taste),
  [Agents with taste](https://emilkowal.ski/ui/agents-with-taste), and his agent skills at
  [github.com/emilkowalski/skills](https://github.com/emilkowalski/skills)
  (`review-animations`, `break-ui`, `apple-design`).
- OpenCode's [Rune](https://github.com/anomalyco/rune): a native UI framework whose apps
  run headless so agents can render PNGs and an element tree, script input, and fail a
  test on visible motion glitches. Its AGENTS.md asks for explicit state machines.
  `walk` is the small version of that idea for a web app.
- Rauno Freiberg, [Invisible details of interaction design](https://rauno.me/craft/interaction-design),
  and [Vercel's web interface guidelines](https://github.com/vercel-labs/web-interface-guidelines).
- Linear, [Quality Wednesdays](https://linear.app/now/quality-wednesdays) and
  [Zero bugs policy](https://linear.app/now/zero-bugs-policy).
- Anthropic, [Claude Code best practices](https://code.claude.com/docs/en/best-practices):
  give the agent a check it can fail, such as a screenshot, and ask for the evidence, not "done".
