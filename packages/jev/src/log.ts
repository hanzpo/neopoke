import { appendFileSync, mkdirSync } from "node:fs";
import { dirname } from "node:path";
import { createHash } from "node:crypto";
import type { JevState, Questions } from "./types.ts";
import type { EvaluateResult } from "./client.ts";

/**
 * Every Jev decision is appended as one JSONL line. This file is the eval set:
 * later we join it with what actually happened (user override, task outcome)
 * and turn disagreements into labeled fixtures.
 */
export interface DecisionRecord {
  ts: string;
  site: string; // e.g. "router.route", "jobs.filter"
  stateHash: string;
  statePreview: string;
  questions: string[];
  answers: unknown;
  latencyMs: number;
  usage: { input_tokens: number; output_tokens: number };
  meta?: Record<string, unknown>;
}

export class DecisionLog {
  private path: string;
  constructor(path: string) {
    this.path = path;
  }

  record<Qs extends Questions>(
    site: string,
    state: JevState,
    questions: Qs,
    result: EvaluateResult<Qs>,
    meta?: Record<string, unknown>,
  ): DecisionRecord {
    const serialized = typeof state === "string" ? state : JSON.stringify(state);
    const rec: DecisionRecord = {
      ts: new Date().toISOString(),
      site,
      stateHash: createHash("sha256").update(serialized).digest("hex").slice(0, 16),
      statePreview: serialized.slice(0, 200),
      questions: Object.keys(questions),
      answers: result.answers,
      latencyMs: result.latencyMs,
      usage: result.usage,
      meta,
    };
    try {
      mkdirSync(dirname(this.path), { recursive: true });
      appendFileSync(this.path, JSON.stringify(rec) + "\n");
    } catch {
      // logging must never break a decision
    }
    return rec;
  }
}
