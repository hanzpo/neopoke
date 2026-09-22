// Orchestrates memory: recall before a turn, ingest after it.
import { JevClient, DecisionLog } from "../../../../packages/jev/src/index.ts";
import { MemoryStore, type Fact, type FactKind } from "./store.ts";
import { extractFacts } from "./extract.ts";
import {
  GATE_QUESTIONS,
  gateDecision,
  explicitRemember,
  supersedeQuestion,
  supersedeDecision,
  relevanceQuestions,
  recallDecision,
  renderMemoryBlock,
  type Turn,
  type RecallPick,
} from "./policy.ts";

export interface MemoryServiceOptions {
  jev: JevClient;
  log: DecisionLog;
  /** ephemeral facts expire after this many days */
  ephemeralTtlDays?: number;
}

export class MemoryService {
  readonly store: MemoryStore;
  private jev: JevClient;
  private log: DecisionLog;
  private ttl: number;

  constructor(store: MemoryStore, opts: MemoryServiceOptions) {
    this.store = store;
    this.jev = opts.jev;
    this.log = opts.log;
    this.ttl = opts.ephemeralTtlDays ?? 21;
  }

  /** Facts worth injecting for this prompt. Empty when nothing matches or Jev is unavailable. */
  async recall(prompt: string, recent: Turn[]): Promise<RecallPick[]> {
    // Lexical hits first, then the rest of the live facts (newest first) up to a cap.
    // Jev judges relevance semantically, so small stores are sent whole.
    const candidates = this.candidates(
      `${prompt} ${recent
        .slice(-2)
        .map((t) => t.text)
        .join(" ")}`,
      60,
    );
    if (candidates.length === 0) return [];
    if (!this.jev.configured) return candidates.slice(0, 3).map((fact) => ({ fact, score: 1 }));
    const state = { prompt, recent_turns: recent, candidate_ids: candidates.map((c) => c.id) };
    const questions = relevanceQuestions(candidates);
    try {
      const res = await this.jev.evaluate(state, questions);
      const picks = recallDecision(candidates, res.answers as any);
      this.log.record("memory.recall", state, questions, res, { picked: picks.map((p) => p.fact.id) });
      return picks;
    } catch (err) {
      console.error("[memory] recall jev error:", (err as Error).message);
      return [];
    }
  }

  /** FTS hits first, then remaining live facts newest-first, deduped, capped. */
  private candidates(query: string, cap: number): Fact[] {
    const seen = new Set<number>();
    const out: Fact[] = [];
    for (const f of [...this.store.search(query, cap), ...this.store.live(cap)]) {
      if (seen.has(f.id)) continue;
      seen.add(f.id);
      out.push(f);
      if (out.length >= cap) break;
    }
    return out;
  }

  renderBlock(picks: RecallPick[]): string {
    return renderMemoryBlock(picks);
  }

  /** After a turn: gate with Jev, extract if warranted, store with supersede. Returns stored facts. */
  async ingest(prompt: string, recent: Turn[], source = "auto"): Promise<Fact[]> {
    let extract = explicitRemember(prompt);
    if (!extract) {
      if (!this.jev.configured) return [];
      const state = { prompt, recent_turns: recent };
      try {
        const res = await this.jev.evaluate(state, GATE_QUESTIONS);
        const gate = gateDecision(res.answers);
        extract = gate.extract;
        this.log.record("memory.gate", state, GATE_QUESTIONS, res, { extract: gate.extract, kind: gate.kind, p: gate.p });
      } catch (err) {
        console.error("[memory] gate jev error:", (err as Error).message);
        return [];
      }
    }
    if (!extract) return [];
    const extracted = await extractFacts(prompt, recent);
    const stored: Fact[] = [];
    for (const e of extracted) stored.push(await this.remember(e.text, e.kind, source));
    return stored;
  }

  /** Store a fact, replacing an existing one if Jev says it's a restatement/update. */
  async remember(text: string, kind: FactKind, source = "tool"): Promise<Fact> {
    const similar = this.candidates(text, 30);
    let replaces: number | null = null;
    if (similar.length > 0 && this.jev.configured) {
      const state = { new_fact: text, existing: similar.map((f) => ({ id: f.id, text: f.text })) };
      const questions = { s: supersedeQuestion(similar) };
      try {
        const res = await this.jev.evaluate(state, questions);
        replaces = supersedeDecision(res.answers.s);
        this.log.record("memory.supersede", state, questions, res, { replaces });
      } catch (err) {
        console.error("[memory] supersede jev error:", (err as Error).message);
      }
    }
    const fact = this.store.insert(text, kind, source, kind === "ephemeral" ? this.ttl : undefined);
    if (replaces !== null) this.store.supersede(replaces, fact.id);
    console.log(`[memory] +#${fact.id} (${kind}${replaces !== null ? `, replaces #${replaces}` : ""}) ${text}`);
    return fact;
  }
}
