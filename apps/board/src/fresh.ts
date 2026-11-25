// A tab left open across a deploy keeps running the old build. Check now and then for a
// newer one and, once there is, reload the next time the tab is out of sight, so it
// never changes under Hanz's eyes. The URL and localStorage carry the open task, view and
// panel settings across; a half-typed message holds the reload off.

const BUILD = /\/assets\/index-[\w-]+\.js/;

function current(): string | null {
  const s = document.querySelector<HTMLScriptElement>('script[type="module"][src*="/assets/index-"]');
  return s ? new URL(s.src).pathname : null;
}

async function latest(): Promise<string | null> {
  try {
    const html = await (await fetch("/", { cache: "no-store" })).text();
    return html.match(BUILD)?.[0] ?? null;
  } catch {
    return null;
  }
}

const typing = () => [...document.querySelectorAll("textarea, input[type=text], input:not([type])")].some((el) => (el as HTMLInputElement).value.trim() !== "");

export function watchForNewBuild() {
  const mine = current();
  if (!mine) return; // dev server: nothing to compare
  // A lazy chunk (the terminal) from a build that a deploy has since replaced is gone.
  // Reload into the new build, once per build so a real outage can't loop.
  window.addEventListener("vite:preloadError", (e) => {
    const key = "neo-reloaded-for";
    try {
      if (sessionStorage.getItem(key) === mine || typing()) return;
      sessionStorage.setItem(key, mine);
    } catch {
      return;
    }
    e.preventDefault();
    location.reload();
  });
  let stale = false;
  const check = async () => {
    if (stale || document.hidden) return;
    const now = await latest();
    stale = !!now && now !== mine;
    if (stale && document.hidden && !typing()) location.reload();
  };
  setInterval(check, 2 * 60_000);
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) void check();
    else if (stale && !typing()) location.reload();
  });
}
