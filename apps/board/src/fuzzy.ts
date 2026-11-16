/** How well `q` matches `text` as an in-order subsequence, higher is better; null when it doesn't.
 *  Runs of matched letters and matches at the start of a word count most, like Obsidian's switcher. */
export function fuzzy(q: string, text: string): number | null {
  const needle = q.toLowerCase().replace(/\s+/g, "");
  if (!needle) return 0;
  const hay = text.toLowerCase();
  let score = 0;
  let at = 0;
  let run = 0;
  for (const ch of needle) {
    const i = hay.indexOf(ch, at);
    if (i < 0) return null;
    run = i === at ? run + 1 : 1;
    score += run * 2;
    if (i === 0 || /[\s/_\-.]/.test(hay[i - 1]!)) score += 6;
    score -= Math.min(i - at, 8) * 0.5;
    at = i + 1;
  }
  return score - hay.length * 0.05;
}

/** `items` that match `q`, best first. */
export function rank<T>(items: T[], q: string, text: (t: T) => string): T[] {
  return items
    .map((t) => [t, fuzzy(q, text(t))] as const)
    .filter((x): x is readonly [T, number] => x[1] !== null)
    .sort((a, b) => b[1] - a[1])
    .map((x) => x[0]);
}
