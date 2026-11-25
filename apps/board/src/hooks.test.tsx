// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { UnreachableError } from "./api.ts";
import { typing, useAction, useEscape, useHotkey, usePending, useResource, useSaver } from "./hooks.ts";
import { InlineEdit } from "./ui.tsx";

vi.hoisted(() => {
  // prefs.ts, imported through ui.tsx, reads the colour scheme as it loads.
  globalThis.matchMedia ??= (() => ({ matches: false, addEventListener() {}, removeEventListener() {} })) as unknown as typeof matchMedia;
});

afterEach(cleanup);

function deferred<T>() {
  let resolve!: (v: T) => void;
  let reject!: (e: unknown) => void;
  const promise = new Promise<T>((res, rej) => ((resolve = res), (reject = rej)));
  return { promise, resolve, reject };
}
const flush = () => act(() => new Promise((r) => setTimeout(r, 0)));

describe("useResource", () => {
  it("drops a reply that lands after a newer one and aborts the superseded signal", async () => {
    const calls: { d: ReturnType<typeof deferred<number>>; signal: AbortSignal }[] = [];
    const { result } = renderHook(() =>
      useResource(
        (signal) => {
          const d = deferred<number>();
          calls.push({ d, signal });
          return d.promise;
        },
        { key: "k" },
      ),
    );
    act(() => result.current.refresh());
    expect(calls[0]!.signal.aborted).toBe(true);
    expect(calls[1]!.signal.aborted).toBe(false);
    calls[1]!.d.resolve(2);
    await flush();
    calls[0]!.d.resolve(1);
    await flush();
    expect(result.current.status).toBe("ready");
    expect(result.current.data).toBe(2);
  });

  it("surfaces initial-load offline errors promptly instead of hanging on a skeleton", async () => {
    const fn = vi.fn(() => Promise.reject(new UnreachableError("offline")));
    const { result } = renderHook(() => useResource(fn, { key: "k" }));
    await flush();
    expect(result.current.status).toBe("error");
    expect(result.current.error?.kind).toBe("offline");
  });

  it("waits for three offline misses while ready (stale-while-revalidate)", async () => {
    let ok = true;
    const fn = vi.fn(() => (ok ? Promise.resolve("good") : Promise.reject(new UnreachableError("offline"))));
    const { result } = renderHook(() => useResource(fn, { key: "k" }));
    await flush();
    expect(result.current.status).toBe("ready");
    expect(result.current.data).toBe("good");
    ok = false;
    act(() => result.current.refresh());
    await flush();
    act(() => result.current.refresh());
    await flush();
    expect(result.current.error).toBeNull();
    expect(result.current.data).toBe("good");
    act(() => result.current.refresh());
    await flush();
    expect(result.current.status).toBe("ready");
    expect(result.current.data).toBe("good");
    expect(result.current.error?.kind).toBe("offline");
  });

  it("does not trigger an extra immediate refresh when `every` changes", async () => {
    const fn = vi.fn(() => Promise.resolve(1));
    const { rerender } = renderHook(({ every }) => useResource(fn, { key: "k", every }), { initialProps: { every: 3000 } });
    await flush();
    expect(fn).toHaveBeenCalledTimes(1);
    rerender({ every: 30_000 });
    await flush();
    expect(fn).toHaveBeenCalledTimes(1);
  });

  it("keeps an optimistic change over loads that land while the call runs, then reloads", async () => {
    let server = [1];
    const loads: ReturnType<typeof deferred<number[]>>[] = [];
    const { result } = renderHook(() => useResource(() => (loads.push(deferred<number[]>()), loads.at(-1)!.promise), { key: "k" }));
    loads[0]!.resolve([1]);
    await flush();
    const call = deferred<void>();
    let done!: Promise<void>;
    act(() => void (done = result.current.act(() => call.promise, (d) => [...d, 2])));
    expect(result.current.data).toEqual([1, 2]);
    act(() => result.current.refresh());
    expect(loads).toHaveLength(1);
    server = [1, 2];
    call.resolve();
    await act(() => done);
    loads[1]!.resolve(server);
    await flush();
    expect(result.current.data).toEqual([1, 2]);
  });

  it("doesn't show one key's data under another", async () => {
    const { result, rerender } = renderHook(({ k }) => useResource(() => (k === "a" ? Promise.resolve("A") : Promise.reject(new Error("no"))), { key: k }), {
      initialProps: { k: "a" },
    });
    await flush();
    expect(result.current.data).toBe("A");
    rerender({ k: "b" });
    await flush();
    expect(result.current.data).toBeNull();
    expect(result.current.error?.message).toBe("no");
  });
});

describe("useAction", () => {
  it("runs once at a time and clears the error on retry", async () => {
    const d = deferred<void>();
    const fn = vi.fn().mockReturnValueOnce(d.promise).mockRejectedValueOnce(new Error("bad")).mockResolvedValueOnce(undefined);
    const { result } = renderHook(() => useAction(fn));
    act(() => void result.current.run());
    act(() => void result.current.run());
    expect(fn).toHaveBeenCalledTimes(1);
    expect(result.current.busy).toBe(true);
    d.resolve();
    await flush();
    await act(() => result.current.run());
    expect(result.current.error).toBe("bad");
    let p!: Promise<void>;
    act(() => void (p = result.current.run()));
    expect(result.current.error).toBeNull();
    await act(() => p);
  });
});

describe("useSaver", () => {
  it("sends one save at a time, only the newest waiting, and ignores a reply something newer follows", async () => {
    const replies: ReturnType<typeof deferred<string>>[] = [];
    const save = vi.fn((_v: string) => (replies.push(deferred<string>()), replies.at(-1)!.promise));
    const saved = vi.fn();
    const { result } = renderHook(() => useSaver(save, saved, () => {}));
    act(() => result.current("a"));
    act(() => result.current("b"));
    act(() => result.current("c"));
    expect(save.mock.calls.map((c) => c[0])).toEqual(["a"]);
    replies[0]!.resolve("a");
    await flush();
    expect(saved).not.toHaveBeenCalled();
    expect(save.mock.calls.map((c) => c[0])).toEqual(["a", "c"]);
    replies[1]!.resolve("c");
    await flush();
    expect(saved).toHaveBeenCalledWith("c");
  });
});

describe("usePending", () => {
  it("lets each send wait for its own entry, evicts once sent & matched, and revokes blob URLs without resurrecting", async () => {
    const origRevoke = URL.revokeObjectURL;
    const revoke = vi.fn();
    URL.revokeObjectURL = revoke;
    try {
      const matches = (e: { id: number }, p: { after: number; pictures?: { preview: string }[] }) => e.id > p.after;
      const { result, rerender } = renderHook(({ entries }) => usePending("k", entries, matches), { initialProps: { entries: [{ id: 1 }] } });
      const d1 = deferred<void>();
      const d2 = deferred<void>();
      act(() => void result.current.send({ after: 1, pictures: [{ preview: "blob:one" }] }, () => d1.promise, () => {}));
      act(() => void result.current.send({ after: 1, pictures: [{ preview: "blob:two" }] }, () => d2.promise, () => {}));
      expect(result.current.shown).toHaveLength(2);
      d1.resolve();
      await flush();
      rerender({ entries: [{ id: 1 }, { id: 2 }] });
      expect(result.current.shown).toHaveLength(1);
      expect(revoke).toHaveBeenCalledWith("blob:one");
      d2.resolve();
      await flush();
      rerender({ entries: [{ id: 1 }, { id: 2 }, { id: 3 }] });
      expect(result.current.shown).toHaveLength(0);
      expect(revoke).toHaveBeenCalledWith("blob:two");
      // Even if entries later slide/clear, evicted messages never resurrect.
      rerender({ entries: [] });
      expect(result.current.shown).toHaveLength(0);
    } finally {
      URL.revokeObjectURL = origRevoke;
    }
  });
});

describe("typing", () => {
  it("treats Ghostty terminal hosts as typing surfaces", () => {
    const host = document.createElement("div");
    host.className = "term-host";
    const child = document.createElement("canvas");
    host.appendChild(child);
    document.body.appendChild(host);
    expect(typing(child)).toBe(true);
    host.remove();
  });
});

describe("Escape layers", () => {
  it("closes only the top layer", () => {
    const page = vi.fn();
    const menu = vi.fn();
    renderHook(() => useEscape(page, true, { page: true }));
    const top = renderHook(() => useEscape(menu));
    fireEvent.keyDown(window, { key: "Escape" });
    expect(menu).toHaveBeenCalledTimes(1);
    expect(page).not.toHaveBeenCalled();
    top.unmount();
    fireEvent.keyDown(window, { key: "Escape" });
    expect(page).toHaveBeenCalledTimes(1);
  });

  it("keeps bare shortcuts quiet under a menu", () => {
    const n = vi.fn();
    renderHook(() => useHotkey("n", n));
    fireEvent.keyDown(window, { key: "n" });
    expect(n).toHaveBeenCalledTimes(1);
    const menu = renderHook(() => useEscape(() => {}));
    fireEvent.keyDown(window, { key: "n" });
    expect(n).toHaveBeenCalledTimes(1);
    menu.unmount();
  });
});

describe("InlineEdit", () => {
  it("commits once when Enter is followed by blur, and Escape cancels", () => {
    const commit = vi.fn();
    const cancel = vi.fn();
    const { getByDisplayValue, unmount } = render(<InlineEdit value="old" onCommit={commit} onCancel={cancel} />);
    const input = getByDisplayValue("old");
    fireEvent.change(input, { target: { value: " new " } });
    fireEvent.keyDown(input, { key: "Enter" });
    fireEvent.blur(input);
    expect(commit).toHaveBeenCalledTimes(1);
    expect(commit).toHaveBeenCalledWith("new");
    unmount();
    const second = render(<InlineEdit value="x" onCommit={commit} onCancel={cancel} />);
    const box = second.getByDisplayValue("x");
    fireEvent.keyDown(box, { key: "Escape" });
    fireEvent.blur(box);
    expect(cancel).toHaveBeenCalledTimes(1);
    expect(commit).toHaveBeenCalledTimes(1);
  });
});
