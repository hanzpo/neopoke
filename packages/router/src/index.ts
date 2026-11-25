// neopoke router: a pi extension that picks the model per turn with Jev.
//
//   /router            status
//   /router auto on|off
//   /router pin <id>   force a provider for this session
//   /router unpin
//   /router list
//   /router disable <id> | enable <id>   (session-scoped)
//   /router why        last decision
//   /router reload     re-read providers.yaml
import { homedir } from "node:os";
import { join } from "node:path";
import { buildSessionContext, type ExtensionAPI, type ExtensionContext } from "@earendil-works/pi-coding-agent";
import { JevClient, DecisionLog } from "@neopoke/jev";
import { activeProviders, findProvider, loadRegistry, type ProviderEntry, type Registry } from "./registry.ts";
import { buildQuestions, decide, type Decision, type RouteState } from "./decide.ts";
import { cleanPrompt, recentTurns } from "./transcript.ts";
import { loadNeopokeEnv } from "./env.ts";

const ENTRY_TYPE = "neopoke-router";
export const COOLDOWN_MS = 5 * 60 * 1000;

export type RouterMode = { kind: "auto" } | { kind: "pinned"; provider: string } | { kind: "manual" };

export interface RouterState {
  mode: RouterMode;
  disabled: string[];
  cooldownUntil: Record<string, number>;
  last?: Decision & { at: string; prompt: string; model?: string };
}

export interface RouterDeps {
  jev?: JevClient;
  log?: DecisionLog;
  loadRegistry?: () => Registry;
  now?: () => number;
}

// Workers run under a separate user with no Jev key; they stay on pi's default model.
const freshState = (): RouterState => ({
  mode: process.env.NEOPOKE_ROLE === "worker" ? { kind: "manual" } : { kind: "auto" },
  disabled: [],
  cooldownUntil: {},
});

function hydrateState(raw: unknown): RouterState {
  const base = freshState();
  if (!raw || typeof raw !== "object") return base;
  const r = raw as Record<string, unknown>;
  let mode: RouterMode = base.mode;
  const rawMode = r.mode as Record<string, unknown> | undefined;
  if (rawMode && typeof rawMode === "object") {
    if (rawMode.kind === "auto" || rawMode.kind === "manual") {
      mode = { kind: rawMode.kind };
    } else if (rawMode.kind === "pinned" && typeof rawMode.provider === "string" && rawMode.provider) {
      mode = { kind: "pinned", provider: rawMode.provider };
    }
  } else if (typeof r.pinned === "string" && r.pinned) {
    mode = { kind: "pinned", provider: r.pinned };
  } else if (typeof r.auto === "boolean") {
    mode = r.auto ? { kind: "auto" } : { kind: "manual" };
  }
  const disabled = Array.isArray(r.disabled) ? r.disabled.filter((x): x is string => typeof x === "string") : [];
  const cooldownUntil: Record<string, number> = {};
  if (r.cooldownUntil && typeof r.cooldownUntil === "object") {
    for (const [k, v] of Object.entries(r.cooldownUntil as Record<string, unknown>)) {
      if (typeof v === "number" && Number.isFinite(v)) cooldownUntil[k] = v;
    }
  }
  return {
    mode,
    disabled,
    cooldownUntil,
    last: r.last as RouterState["last"],
  };
}

export function createRouter(pi: ExtensionAPI, deps: RouterDeps = {}) {
  loadNeopokeEnv();
  const readRegistry = deps.loadRegistry ?? loadRegistry;
  let reg: Registry = readRegistry();
  const jev = deps.jev ?? new JevClient({ timeoutMs: 4_000, maxRetries: 1 });
  const log =
    deps.log ??
    new DecisionLog(process.env.NEOPOKE_DECISIONS ?? join(process.env.NEOPOKE_HOME ?? join(homedir(), ".neopoke"), "decisions.jsonl"));
  const now = deps.now ?? Date.now;
  let state: RouterState = freshState();
  let expectedModel: string | null = null;

  function persist() {
    pi.appendEntry(ENTRY_TYPE, state);
  }

  function markFailed(providerId: string) {
    state.cooldownUntil[providerId] = now() + COOLDOWN_MS;
    persist();
  }

  function clearCooldown(providerId: string) {
    if (providerId in state.cooldownUntil) {
      delete state.cooldownUntil[providerId];
      persist();
    }
  }

  function currentProviderId(ctx: ExtensionContext): string | null {
    const m = ctx.model;
    if (!m) return null;
    const key = `${m.provider}/${m.id}`;
    return reg.providers.find((p) => p.kind === "pi" && p.model === key)?.id ?? null;
  }

  async function applyProvider(ctx: ExtensionContext, id: string, thinking?: Decision["thinking"]): Promise<string | null> {
    const p = findProvider(reg, id);
    if (!p) {
      markFailed(id);
      return null;
    }
    const model = ctx.modelRegistry.find(...splitModel(p.model));
    if (!model) {
      markFailed(id);
      notify(ctx, `router: model for "${id}" not found in pi (${p.model})`, "error");
      return null;
    }
    const target = `${model.provider}/${model.id}`;
    const alreadyActive = ctx.model?.provider === model.provider && ctx.model?.id === model.id;
    dbg(`applyProvider ${id} -> ${target} alreadyActive=${alreadyActive}`);
    if (!alreadyActive) {
      expectedModel = target;
      try {
        const ok = await pi.setModel(model);
        dbg(`setModel returned ${ok}`);
        if (!ok) {
          markFailed(id);
          notify(ctx, `router: no auth for ${target}`, "error");
          return null;
        }
      } finally {
        if (expectedModel === target) expectedModel = null;
      }
    }
    if (thinking) pi.setThinkingLevel(thinking);
    return target;
  }

  function formatMode(mode: RouterMode): string {
    if (mode.kind === "pinned") return `pin:${mode.provider}`;
    return mode.kind;
  }

  function status(ctx: ExtensionContext) {
    if (!ctx.hasUI) return;
    const cur = currentProviderId(ctx) ?? "?";
    const conf = state.last ? ` ${state.last.confidence.toFixed(2)}` : "";
    ctx.ui.setStatus("router", `router ${formatMode(state.mode)}→${cur}${conf}`);
  }

  // ---- routing ----------------------------------------------------------------

  pi.on("session_start", async (_ev, ctx) => {
    state = freshState();
    for (const e of ctx.sessionManager.getEntries() as any[]) {
      if (e?.type === "custom" && e.customType === ENTRY_TYPE && e.data) state = hydrateState(e.data);
    }
    status(ctx);
  });

  pi.on("model_select", async (ev, ctx) => {
    const selected = ev.model ? `${ev.model.provider}/${ev.model.id}` : ctx.model ? `${ctx.model.provider}/${ctx.model.id}` : null;
    if (expectedModel !== null && selected === expectedModel) {
      expectedModel = null;
      status(ctx);
      return;
    }
    if (ev.source !== "set") return;
    if (state.mode.kind !== "manual") {
      const wasPinned = state.mode.kind === "pinned";
      state.mode = { kind: "manual" };
      persist();
      notify(
        ctx,
        wasPinned
          ? "router: pin cleared and switched to manual because you picked a model. `/router auto on` to resume."
          : "router: auto routing paused because you picked a model. `/router auto on` to resume.",
        "info",
      );
    }
    status(ctx);
  });

  pi.on("before_agent_start", async (event, ctx) => {
    dbg(`before_agent_start mode=${formatMode(state.mode)} model=${ctx.model?.provider}/${ctx.model?.id}`);
    const current = ctx.model ? `${ctx.model.provider}/${ctx.model.id}` : null;
    const withRuntime = (label: string | null) =>
      process.env.NEOPOKE_ROLE === "worker" ? undefined : { systemPrompt: runtimeNote(event.systemPrompt, label ?? current) };
    if (state.mode.kind === "manual") return withRuntime(current);
    if (state.mode.kind === "pinned") {
      const label = await applyProvider(ctx, state.mode.provider);
      status(ctx);
      return withRuntime(label);
    }

    const currentId = currentProviderId(ctx);
    const exclude = new Set(state.disabled);
    const t = now();
    let pruned = false;
    for (const [id, until] of Object.entries(state.cooldownUntil)) {
      if (until > t) exclude.add(id);
      else {
        delete state.cooldownUntil[id];
        pruned = true;
      }
    }
    if (pruned) persist();

    const hostProviders = activeProviders(reg);
    const providers = activeProviders(reg, exclude);
    if (providers.length === 0) return withRuntime(current);
    if (providers.length === 1) {
      const only = providers[0]!;
      // True single-provider mode with an explicit --model already active: preserve it so
      // overrides like SQLite model.gatekeeper aren't overwritten on turn 1.
      if (hostProviders.length === 1 && current !== null) {
        state.last = {
          provider: currentId ?? only.id,
          switched: false,
          reason: current === only.model ? "single active provider" : "preserving explicit --model in single-provider mode",
          newTask: false,
          background: false,
          complexity: "moderate",
          probabilities: { [only.id]: 1 },
          confidence: 1,
          model: current,
          at: new Date(t).toISOString(),
          prompt: cleanPrompt(event.prompt, 200),
        };
        persist();
        status(ctx);
        return withRuntime(current);
      }
      // Fallback to the sole available provider (e.g. others disabled or in cooldown).
      const label = await applyProvider(ctx, only.id);
      state.last = {
        provider: only.id,
        switched: only.id !== currentId,
        reason: "single available provider",
        newTask: false,
        background: false,
        complexity: "moderate",
        probabilities: { [only.id]: 1 },
        confidence: 1,
        model: label ?? undefined,
        at: new Date(t).toISOString(),
        prompt: cleanPrompt(event.prompt, 200),
      };
      persist();
      status(ctx);
      return withRuntime(label);
    }

    const decision = await route(ctx, providers, currentId, event.prompt);
    const label = await applyProvider(ctx, decision.provider, decision.thinking);
    state.last = {
      ...decision,
      model: label ?? undefined,
      at: new Date(t).toISOString(),
      prompt: cleanPrompt(event.prompt, 200),
    };
    persist();
    status(ctx);

    if (decision.switched && ctx.hasUI) notify(ctx, `router: ${decision.provider} (${decision.reason})`, "info");
    return withRuntime(label);
  });

  pi.on("agent_end", async (ev: any, ctx) => {
    const msgs: any[] = ev?.messages ?? [];
    const last = [...msgs].reverse().find((m) => m?.role === "assistant");
    if (process.env.NEOPOKE_ROUTER_DEBUG && last)
      console.error(
        `[router] answered by ${last.provider}/${last.model} stop=${last.stopReason} decision=${state.last?.provider ?? "-"} (${state.last?.reason ?? "-"})`,
      );
    const providerId = state.last?.provider ?? currentProviderId(ctx);
    if (!providerId || !last) return;
    if (last.stopReason === "error") {
      markFailed(providerId);
    } else {
      clearCooldown(providerId);
    }
  });

  async function route(ctx: ExtensionContext, providers: ProviderEntry[], current: string | null, prompt: string): Promise<Decision> {
    const fallback = (reason: string): Decision => {
      const id =
        current && providers.some((p) => p.id === current)
          ? current
          : providers.some((p) => p.id === reg.default)
            ? reg.default
            : providers[0]!.id;
      return {
        provider: id,
        switched: id !== current,
        reason,
        newTask: false,
        background: false,
        complexity: "moderate",
        probabilities: {},
        confidence: 0,
      };
    };
    if (!jev.configured) return fallback("jev not configured (TYPESAFE_API_KEY); using default");

    const messages = (buildSessionContext(ctx.sessionManager.getBranch()).messages as any[]).filter(
      (m) => m && ["user", "assistant", "toolResult"].includes(m.role),
    );
    const jevState: RouteState = {
      current_provider: current,
      recent_turns: recentTurns(messages),
      prompt: cleanPrompt(prompt, 1500),
    };
    const questions = buildQuestions(providers, current);
    try {
      const res = await jev.evaluate(jevState, questions);
      const d = decide(res.answers, current, providers);
      log.record("router.route", jevState, questions, res, { decision: d.provider, switched: d.switched, current, host: reg.host });
      return d;
    } catch (err) {
      return fallback(`jev error: ${(err as Error).message}`);
    }
  }

  // ---- commands ---------------------------------------------------------------

  pi.registerCommand("router", {
    description: "neopoke router: auto|pin|unpin|list|disable|enable|why|reload",
    handler: async (args, ctx) => {
      const [sub, arg] = (args ?? "").trim().split(/\s+/);
      const say = (m: string) => notify(ctx, m, "info");
      switch (sub) {
        case "auto":
          state.mode = arg === "off" ? { kind: "manual" } : { kind: "auto" };
          persist();
          say(`router: auto ${state.mode.kind === "auto" ? "on" : "off"}`);
          break;
        case "pin":
          if (!arg || !findProvider(reg, arg)) return say(`router: unknown provider "${arg ?? ""}"`);
          state.mode = { kind: "pinned", provider: arg };
          persist();
          await applyProvider(ctx, arg);
          say(`router: pinned ${arg}`);
          break;
        case "unpin":
          if (state.mode.kind === "pinned") {
            state.mode = { kind: "auto" };
            persist();
          }
          say("router: unpinned");
          break;
        case "disable":
        case "enable": {
          if (!arg || !findProvider(reg, arg)) return say(`router: unknown provider "${arg ?? ""}"`);
          const set = new Set(state.disabled);
          sub === "disable" ? set.add(arg) : set.delete(arg);
          state.disabled = [...set];
          persist();
          say(`router: ${arg} ${sub}d for this session`);
          break;
        }
        case "list": {
          const active = new Set(activeProviders(reg, new Set(state.disabled)).map((p) => p.id));
          const lines = reg.providers.map(
            (p) => `${active.has(p.id) ? "●" : "○"} ${p.id.padEnd(12)} ${p.model}${p.id === reg.default ? "  (default)" : ""}`,
          );
          say(`router providers on ${reg.host} (${reg.source}):\n${lines.join("\n")}`);
          break;
        }
        case "why":
          say(
            state.last
              ? `router: ${state.last.provider} -> ${state.last.model ?? "?"} — ${state.last.reason}\n  complexity=${state.last.complexity} newTask=${state.last.newTask} background=${state.last.background}\n  p=${JSON.stringify(state.last.probabilities)}`
              : "router: no decision yet",
          );
          break;
        case "reload":
          reg = readRegistry();
          say(`router: reloaded ${reg.providers.length} providers from ${reg.source}`);
          break;
        default:
          say(
            `router: ${formatMode(state.mode)} current=${currentProviderId(ctx) ?? "none"} jev=${jev.configured ? "on" : "off"} host=${reg.host}`,
          );
      }
      status(ctx);
    },
  });
}

export default function neopokeRouter(pi: ExtensionAPI) {
  return createRouter(pi);
}

/** Append the actually-selected model so the assistant can report it truthfully instead of guessing. */
export function runtimeNote(systemPrompt: string, label: string | null): string {
  if (process.env.NEOPOKE_ROLE === "worker") return systemPrompt;
  const base = systemPrompt.replace(/\n\n## Runtime\n[\s\S]*$/, "");
  if (!label) return base;
  return `${base}\n\n## Runtime\nThe model producing this reply is \`${label}\` (selected per turn by the neopoke router). If asked which model you are, report exactly that; you cannot know it any other way.`;
}

function dbg(msg: string) {
  if (process.env.NEOPOKE_ROUTER_DEBUG) console.error(`[router] ${msg}`);
}

function splitModel(s: string): [string, string] {
  const i = s.indexOf("/");
  return [s.slice(0, i), s.slice(i + 1)];
}

function notify(ctx: ExtensionContext, msg: string, level: "info" | "error" | "warning") {
  if (ctx.hasUI) ctx.ui.notify(msg, level);
  else console.error(msg);
}
