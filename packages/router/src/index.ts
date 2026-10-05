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
import { activeProviders, findProvider, loadRegistry, type ProviderEntry, type Registry, type SubprocessProvider } from "./registry.ts";
import { buildQuestions, decide, type Decision, type RouteState } from "./decide.ts";
import { HARNESS_PROVIDER_ID, makeHarnessStream, type HarnessSessionStore } from "./harness.ts";
import { recentTurns } from "./transcript.ts";
import { loadNeopokeEnv } from "./env.ts";

const ENTRY_TYPE = "neopoke-router";

interface RouterState {
  auto: boolean;
  pinned?: string;
  sticky?: string; // subprocess provider id whose harness session is live
  disabled: string[];
  harnessSessions: Record<string, string>;
  last?: Decision & { at: string; prompt: string; model?: string };
}

// Workers run under a separate user with no Jev key; they stay on pi's default model.
const freshState = (): RouterState => ({ auto: process.env.NEOPOKE_ROLE !== "worker", disabled: [], harnessSessions: {} });

export default function neopokeRouter(pi: ExtensionAPI) {
  loadNeopokeEnv();
  let reg: Registry = loadRegistry();
  const jev = new JevClient();
  const log = new DecisionLog(
    process.env.NEOPOKE_DECISIONS ?? join(process.env.NEOPOKE_HOME ?? join(homedir(), ".neopoke"), "decisions.jsonl"),
  );
  let state: RouterState = freshState();
  let applying = false; // true while we call pi.setModel ourselves

  const sessions: HarnessSessionStore = {
    get: (id) => state.harnessSessions[id],
    set: (id, sid) => {
      if (state.harnessSessions[id] !== sid) {
        state.harnessSessions[id] = sid;
        persist();
      }
    },
    clear: (id) => {
      delete state.harnessSessions[id];
      persist();
    },
  };

  function persist() {
    pi.appendEntry(ENTRY_TYPE, state);
  }

  function registerHarness() {
    const subs = reg.providers.filter((p): p is SubprocessProvider => p.kind === "subprocess");
    if (subs.length === 0) return;
    pi.registerProvider(HARNESS_PROVIDER_ID, {
      name: "neopoke harness (CLI agents)",
      baseUrl: "local://harness",
      apiKey: "local",
      api: "neopoke-harness",
      models: subs.map((p) => ({
        id: p.id,
        name: `${p.id} (${p.command[0]})`,
        reasoning: false,
        input: ["text"],
        cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
        contextWindow: 200_000,
        maxTokens: 32_000,
      })),
      streamSimple: (model, context, options) => {
        dbg(`harness streamSimple ${model.id} messages=${context.messages.length}`);
        const p = reg.providers.find((x): x is SubprocessProvider => x.kind === "subprocess" && x.id === model.id);
        if (!p) throw new Error(`unknown harness ${model.id}`);
        return makeHarnessStream(p, sessions, process.cwd())(model, context, options);
      },
    });
  }
  registerHarness();

  function currentProviderId(ctx: ExtensionContext): string | null {
    const m = ctx.model;
    if (!m) return null;
    if (m.provider === HARNESS_PROVIDER_ID) return findProvider(reg, m.id) ? m.id : null;
    const key = `${m.provider}/${m.id}`;
    return reg.providers.find((p) => p.kind === "pi" && p.model === key)?.id ?? null;
  }

  async function applyProvider(ctx: ExtensionContext, id: string, thinking?: Decision["thinking"]): Promise<string | null> {
    const p = findProvider(reg, id);
    if (!p) return null;
    const model = p.kind === "pi" ? ctx.modelRegistry.find(...splitModel(p.model)) : ctx.modelRegistry.find(HARNESS_PROVIDER_ID, p.id);
    if (!model) {
      notify(ctx, `router: model for "${id}" not found in pi (${p.kind === "pi" ? p.model : "harness"})`, "error");
      return null;
    }
    applying = true;
    try {
      const alreadyActive = ctx.model?.provider === model.provider && ctx.model?.id === model.id;
      dbg(`applyProvider ${id} -> ${model.provider}/${model.id} alreadyActive=${alreadyActive}`);
      if (!alreadyActive) {
        const ok = await pi.setModel(model);
        dbg(`setModel returned ${ok}`);
        if (!ok) {
          notify(ctx, `router: no auth for ${model.provider}/${model.id}`, "error");
          return null;
        }
      }
      if (thinking && p.kind === "pi") pi.setThinkingLevel(thinking);
    } finally {
      applying = false;
    }
    if (p.kind === "subprocess") state.sticky = p.id;
    return `${model.provider}/${model.id}`;
  }

  function status(ctx: ExtensionContext) {
    if (!ctx.hasUI) return;
    const cur = currentProviderId(ctx) ?? "?";
    const mode = state.pinned ? `pin:${state.pinned}` : state.sticky ? `sticky:${state.sticky}` : state.auto ? "auto" : "manual";
    const conf = state.last ? ` ${state.last.confidence.toFixed(2)}` : "";
    ctx.ui.setStatus("router", `router ${mode}→${cur}${conf}`);
  }

  // ---- routing ----------------------------------------------------------------

  pi.on("session_start", async (_ev, ctx) => {
    state = freshState();
    for (const e of ctx.sessionManager.getEntries() as any[]) {
      if (e?.type === "custom" && e.customType === ENTRY_TYPE && e.data) state = { ...freshState(), ...e.data };
    }
    status(ctx);
  });

  pi.on("model_select", async (ev, ctx) => {
    if (applying || ev.source !== "set") return;
    if (state.auto && !state.pinned) {
      state.auto = false;
      persist();
      notify(ctx, "router: auto routing paused because you picked a model. `/router auto on` to resume.", "info");
    }
    status(ctx);
  });

  pi.on("before_agent_start", async (event, ctx) => {
    dbg(
      `before_agent_start auto=${state.auto} pinned=${state.pinned} sticky=${state.sticky} model=${ctx.model?.provider}/${ctx.model?.id}`,
    );
    const current = ctx.model ? `${ctx.model.provider}/${ctx.model.id}` : null;
    const withRuntime = (label: string | null) => ({ systemPrompt: runtimeNote(event.systemPrompt, label ?? current) });
    if (!state.auto) return withRuntime(current);
    if (state.pinned) {
      const label = await applyProvider(ctx, state.pinned);
      status(ctx);
      return withRuntime(label);
    }
    if (state.sticky) {
      const label = await applyProvider(ctx, state.sticky);
      status(ctx);
      return withRuntime(label);
    }

    const currentId = currentProviderId(ctx);
    const exclude = new Set(state.disabled);
    if (state.last && (state.last as any).failed) exclude.add(state.last.provider);
    const providers = activeProviders(reg, exclude);
    if (providers.length === 0) return withRuntime(current);
    if (providers.length === 1) {
      // Nothing to choose between: skip the Jev call and just make sure it is active.
      const label = await applyProvider(ctx, providers[0]!.id);
      status(ctx);
      return withRuntime(label);
    }

    const decision = await route(ctx, providers, currentId, event.prompt);
    const label = await applyProvider(ctx, decision.provider, decision.thinking);
    state.last = { ...decision, model: label ?? undefined, at: new Date().toISOString(), prompt: event.prompt.slice(0, 200) };
    persist();
    status(ctx);

    if (decision.switched && ctx.hasUI) notify(ctx, `router: ${decision.provider} (${decision.reason})`, "info");
    return withRuntime(label);
  });

  pi.on("agent_end", async (ev: any, _ctx) => {
    const msgs: any[] = ev?.messages ?? [];
    const last = [...msgs].reverse().find((m) => m?.role === "assistant");
    if (process.env.NEOPOKE_ROUTER_DEBUG && last)
      console.error(
        `[router] answered by ${last.provider}/${last.model} stop=${last.stopReason} decision=${state.last?.provider ?? "-"} (${state.last?.reason ?? "-"})`,
      );
    if (last?.stopReason === "error" && state.last) {
      (state.last as any).failed = true;
      if (state.sticky === state.last.provider) state.sticky = undefined;
      persist();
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
    const jevState: RouteState = { current_provider: current, recent_turns: recentTurns(messages), prompt };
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
          state.auto = arg !== "off";
          if (state.auto) state.pinned = undefined;
          persist();
          say(`router: auto ${state.auto ? "on" : "off"}`);
          break;
        case "pin":
          if (!arg || !findProvider(reg, arg)) return say(`router: unknown provider "${arg ?? ""}"`);
          state.pinned = arg;
          state.auto = true;
          persist();
          await applyProvider(ctx, arg);
          say(`router: pinned ${arg}`);
          break;
        case "unpin":
          state.pinned = undefined;
          state.sticky = undefined;
          persist();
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
            (p) =>
              `${active.has(p.id) ? "●" : "○"} ${p.id.padEnd(12)} ${p.kind === "pi" ? p.model : p.command.join(" ")}${p.id === reg.default ? "  (default)" : ""}`,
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
          reg = loadRegistry();
          pi.unregisterProvider(HARNESS_PROVIDER_ID);
          registerHarness();
          say(`router: reloaded ${reg.providers.length} providers from ${reg.source}`);
          break;
        default:
          say(
            `router: ${state.auto ? "auto" : "manual"}${state.pinned ? ` pin=${state.pinned}` : ""}${state.sticky ? ` sticky=${state.sticky}` : ""} current=${currentProviderId(ctx) ?? "none"} jev=${jev.configured ? "on" : "off"} host=${reg.host}`,
          );
      }
      status(ctx);
    },
  });
}

/** Append the actually-selected model so the assistant can report it truthfully instead of guessing. */
function runtimeNote(systemPrompt: string, label: string | null): string {
  if (!label) return systemPrompt;
  return `${systemPrompt}\n\n## Runtime\nThe model producing this reply is \`${label}\` (selected per turn by the neopoke router). If asked which model you are, report exactly that; you cannot know it any other way.`;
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
