// Search past conversations: FTS candidates, Jev picks the ones that answer the question.
import { JevClient, DecisionLog, type ScoreQuestion } from "../../../../packages/jev/src/index.ts";
import { HistoryStore, type Hit } from "./store.ts";

const LEVELS = ["does not answer `query`", "partly relevant to `query`", "directly answers `query`"];

export interface HistoryResult {
  hit: Hit;
  score: number;
}

export class HistoryService {
  readonly store: HistoryStore;
  private jev: JevClient;
  private log: DecisionLog;

  constructor(store: HistoryStore, jev: JevClient, log: DecisionLog) {
    this.store = store;
    this.jev = jev;
    this.log = log;
  }

  async search(query: string, max = 8): Promise<HistoryResult[]> {
    const hits = this.store.search(query, 30);
    if (hits.length === 0) return [];
    if (!this.jev.configured) return hits.slice(0, max).map((hit) => ({ hit, score: 1 }));
    const state = {
      query,
      excerpts: hits.map((h) => ({
        id: h.id,
        when: h.ts,
        role: h.role,
        text: h.text.slice(0, 500),
        context: [...h.before, ...h.after].map((t) => `${t.role}: ${t.text.slice(0, 200)}`),
      })),
    };
    const questions: Record<string, ScoreQuestion> = {};
    for (const h of hits)
      questions[`h${h.id}`] = {
        type: "score",
        instructions: `Does excerpt id ${h.id} in \`excerpts\` (with its context) help answer \`query\`?`,
        criteria: LEVELS,
      };
    try {
      const res = await this.jev.evaluate(state, questions);
      const picked: HistoryResult[] = [];
      for (const h of hits) {
        const a = res.answers[`h${h.id}`];
        if (!a) continue;
        const level = argmax(a.probabilities, a.score);
        if (level >= 1) picked.push({ hit: h, score: a.score });
      }
      picked.sort((x, y) => y.score - x.score);
      const out = picked.slice(0, max);
      this.log.record("history.search", { query, candidates: hits.length }, questions, res, { picked: out.map((p) => p.hit.id) });
      return out;
    } catch (err) {
      console.error("[history] jev error:", (err as Error).message);
      return hits.slice(0, max).map((hit) => ({ hit, score: 1 }));
    }
  }

  /** Dated, grouped rendering for the manager. */
  render(results: HistoryResult[]): string {
    if (results.length === 0) return "nothing in past conversations matches";
    return results
      .map(({ hit }) => {
        const when = new Date(hit.ts).toLocaleString("en-US", {
          timeZone: "America/Toronto",
          month: "short",
          day: "numeric",
          hour: "numeric",
          minute: "2-digit",
        });
        const who =
          hit.role === "worker"
            ? `worker (task #${hit.task_id})`
            : hit.role === "assistant"
              ? "neo"
              : hit.role === "system"
                ? "system"
                : "Hanz";
        const ctx = [...hit.before, ...hit.after]
          .map((t) => `    ${t.role === "assistant" ? "neo" : t.role}: ${t.text.slice(0, 160).replace(/\s+/g, " ")}`)
          .join("\n");
        return `[${when}] ${who}: ${hit.text.slice(0, 400).replace(/\s+/g, " ")}${ctx ? `\n${ctx}` : ""}`;
      })
      .join("\n\n");
  }
}

function argmax(probs: Record<string, number> | undefined, fallback: number): number {
  let best = -1;
  let bestP = -1;
  for (const [k, p] of Object.entries(probs ?? {})) {
    const i = Number(k);
    if (Number.isInteger(i) && p > bestP) {
      bestP = p;
      best = i;
    }
  }
  return best >= 0 ? best : Math.round(fallback);
}
