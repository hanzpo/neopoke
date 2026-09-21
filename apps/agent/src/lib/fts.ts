// Shared FTS5 query builder for the memory and history stores.
const STOP = new Set([
  "the", "and", "for", "that", "this", "with", "you", "your", "are", "was", "have", "has", "not", "but", "can", "what", "how", "why", "when", "does", "did", "its", "it's", "about", "just", "like", "from", "into", "than", "then", "them", "they", "will", "would", "should", "could", "there", "here", "also", "some", "any", "all", "one", "out", "get", "got", "make", "made", "want", "need", "know", "think", "thing", "things", "yeah", "okay", "lol", "btw",
  "say", "said", "talk", "talked", "discuss", "discussed", "week", "last", "ago", "earlier", "yesterday", "remember",
]);

/** Words >=3 chars, minus chatter, quoted and OR-joined for an FTS5 MATCH. Empty string when nothing usable. */
export function toFtsQuery(text: string, max = 12): string {
  const words = Array.from(new Set(text.toLowerCase().match(/[a-z0-9][a-z0-9'+#.-]{2,}/g) ?? []))
    .map((w) => w.replace(/^[.'-]+|[.'-]+$/g, ""))
    .filter((w) => w.length >= 3 && !STOP.has(w))
    .slice(0, max);
  return words.map((w) => `"${w.replace(/"/g, "")}"`).join(" OR ");
}
