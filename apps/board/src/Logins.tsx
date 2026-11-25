import { ArrowClockwise, Browser, DeviceMobile, SignIn, Warning } from "@phosphor-icons/react";
import { useEffect, useRef, useState, type FormEvent } from "react";
import type { Api, LiveLogin, LoginPhase, Logins, SiteLogin, Status } from "./api.ts";
import { useAction } from "./hooks.ts";
import { ago, Button, StatusIcon } from "./ui.tsx";
import { shortTime } from "./dates.ts";

const PHASE: Record<LoginPhase, { word: string; status: Status }> = {
  starting: { word: "Starting", status: "running" },
  signing_in: { word: "Signing in", status: "running" },
  duo: { word: "At Duo", status: "running" },
  code: { word: "Waiting for passcode", status: "blocked" },
  verifying: { word: "Checking passcode", status: "running" },
  done: { word: "Signed in", status: "done" },
  failed: { word: "Failed", status: "failed" },
};

/** neo's own website logins: each site's session, the browser's login as it happens, and
 *  the Duo passcode box, so the code never has to go through chat. */
export function LoginsView({ api, data, error, refresh }: { api: Api; data: Logins | null; error: string | null; refresh: () => void }) {
  if (!data) return error ? null : <div className="page"><div className="site-list skeleton" /></div>;
  const waiting = data.sites.find((s) => s.waitingForCode);
  return (
    <div className="page">
      {!data.browser && (
        <div className="callout">
          <Warning size={14} weight="fill" />
          <span>The browser isn't answering, so logins can't run right now.</span>
        </div>
      )}
      {waiting && <Passcode key={waiting.site} api={api} site={waiting} live={data.live} onSent={refresh} />}
      {data.live && <LiveSession api={api} live={data.live} />}
      <SiteList api={api} sites={data.sites} onChanged={refresh} />
    </div>
  );
}

type PasscodeStatus = "idle" | "submitting" | "waiting" | "rejected";

function Passcode({ api, site, live, onSent }: { api: Api; site: SiteLogin; live: LiveLogin | null; onSent: () => void }) {
  const [code, setCode] = useState("");
  const [status, setStatus] = useState<PasscodeStatus>("idle");
  const sawNonCode = useRef(false);
  const enter = useAction(async (digits: string) => {
    sawNonCode.current = false;
    setStatus("submitting");
    try {
      await api.enterCode(digits);
      setStatus("waiting");
      setCode("");
      onSent();
    } catch (e) {
      setStatus("idle");
      throw e;
    }
  });
  const { busy, error: err } = enter;
  const field = useRef<HTMLInputElement>(null);
  useEffect(() => field.current?.focus(), []);
  // Duo showing its code box again after leaving "code" (e.g. "verifying") means it turned that one down.
  useEffect(() => {
    if (status !== "waiting" || live?.site !== site.site) return;
    if (live.phase !== "code") {
      sawNonCode.current = true;
    } else if (sawNonCode.current) {
      setStatus("rejected");
    }
  }, [status, live?.site, live?.phase, site.site]);
  const digits = code.replace(/[\s-]/g, "");
  const valid = /^\d{4,10}$/.test(digits);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (valid) void enter.run(digits);
  };
  return (
    <form className="passcode" onSubmit={submit}>
      <div className="passcode-head">
        <DeviceMobile size={16} />
        <div>
          <h2>Duo passcode for {site.hosts[0] ?? site.site}</h2>
          <p>
            {status === "submitting" || status === "waiting"
              ? "Code entered. Waiting for Duo to accept it."
              : status === "rejected"
                ? "Duo didn't accept that code. Enter a new code."
                : `Duo texted you a code${site.running ? ` ${ago(site.running).toLowerCase()}` : ""}. The login waits up to 4 minutes.`}
          </p>
        </div>
      </div>
      <div className="passcode-row">
        <input
          ref={field}
          className="passcode-field"
          value={code}
          onChange={(e) => setCode(e.target.value)}
          inputMode="numeric"
          autoComplete="one-time-code"
          maxLength={13}
          placeholder="123456"
          aria-label="Duo passcode"
        />
        <Button variant="primary" type="submit" disabled={!valid || busy}>
          {busy ? "Entering…" : "Enter code"}
        </Button>
      </div>
      {err && <p className="form-error">{err}</p>}
    </form>
  );
}

function LiveSession({ api, live }: { api: Api; live: LiveLogin }) {
  const shot = useShot(api, live.shot_at);
  const phase = PHASE[live.phase] ?? PHASE.starting;
  const end = live.finished_at ?? Date.now() / 1000;
  const steps = [...live.steps].reverse();
  return (
    <section className="live">
      <header className="live-head">
        <Browser size={15} />
        <h2>{live.running ? "Logging in" : "Last login"}</h2>
        <span className="pill">{live.site ?? new URL(live.url).host}</span>
        <span className="status-label">
          <StatusIcon status={phase.status} />
          {phase.word}
        </span>
        <span className="live-time">{live.running ? seconds(end - live.started_at) : ago(new Date(end * 1000).toISOString())}</span>
      </header>
      <div className="live-body">
        <div className="live-shot">
          {shot ? <img src={shot} alt="The browser's login tab" /> : <span className="quiet">No picture yet</span>}
        </div>
        <ol className="live-steps">
          {steps.map((s, i) => (
            <li key={`${s.at}-${i}`} className={i === 0 && live.running ? "now" : ""}>
              <span className="live-step-time">{clock(s.at)}</span>
              <span>{s.text}</span>
            </li>
          ))}
        </ol>
      </div>
      {live.error && <p className="form-error live-error">{live.error}</p>}
    </section>
  );
}

/** The browser's latest login picture as an object URL, fetched again whenever a newer one is taken. */
function useShot(api: Api, shotAt: number | null): string | null {
  const [url, setUrl] = useState<string | null>(null);
  useEffect(() => {
    if (!shotAt) return;
    let live = true;
    api.loginShot().then(
      (b) => {
        if (!live || !b) return;
        const next = URL.createObjectURL(b);
        setUrl((old) => {
          if (old) URL.revokeObjectURL(old);
          return next;
        });
      },
      () => {},
    );
    return () => {
      live = false;
    };
  }, [api, shotAt]);
  useEffect(() => () => setUrl((old) => (old && URL.revokeObjectURL(old), null)), []);
  return url;
}

function SiteList({ api, sites, onChanged }: { api: Api; sites: SiteLogin[]; onChanged: () => void }) {
  if (!sites.length)
    return (
      <p className="view-empty">No sites configured. Add one to the sites.logins setting.</p>
    );
  return (
    <div className="site-list">
      {sites.map((s) => (
        <SiteRow key={s.site} api={api} site={s} onChanged={onChanged} />
      ))}
    </div>
  );
}

function SiteRow({ api, site, onChanged }: { api: Api; site: SiteLogin; onChanged: () => void }) {
  const [what, setWhat] = useState<"login" | "check">("login");
  const action = useAction(async (w: "login" | "check") => {
    setWhat(w);
    await (w === "login" ? api.startLogin(site.site) : api.checkLogin(site.site));
    onChanged();
  });
  const busy = action.busy ? what : null;
  const err = action.error;
  const run = (w: "login" | "check") => void action.run(w);
  const state = sessionState(site);
  return (
    <div className="site">
      <StatusIcon status={state.status} />
      <div className="site-main">
        <div className="site-title">
          <span className="site-name">{site.site}</span>
          {site.hosts.map((h) => (
            <span key={h} className="pill">
              {h}
            </span>
          ))}
        </div>
        <div className="site-sub">{state.text}</div>
        {site.last && !site.last.ok && !site.running && <div className="site-sub bad">{site.last.message}</div>}
        {site.pausedUntil && !site.running && (
          <div className="site-sub">
            Automatic logins paused until {shortTime(site.pausedUntil)}
          </div>
        )}
        {!site.credentials && (
          <div className="site-sub bad">No credentials: create secrets/site-{site.credentialsSite}.json on the server</div>
        )}
        {err && <div className="site-sub bad">{err}</div>}
      </div>
      <div className="site-actions">
        <Button
          variant="subtle"
          onClick={() => run("check")}
          disabled={!!busy || !!site.running}
          title="Check the session without logging in"
        >
          <ArrowClockwise size={14} />
          {busy === "check" ? "Checking…" : "Check"}
        </Button>
        <Button variant="secondary" onClick={() => run("login")} disabled={!!busy || !!site.running || !site.credentials}>
          <SignIn size={14} />
          {site.running ? "Logging in…" : "Log in"}
        </Button>
      </div>
    </div>
  );
}

function sessionState(s: SiteLogin): { status: Status; text: string } {
  if (s.waitingForCode) return { status: "blocked", text: "Waiting for the Duo passcode" };
  if (s.running) return { status: "running", text: `Logging in, started ${ago(s.running).toLowerCase()}` };
  const se = s.session;
  if (!se) return { status: "queued", text: "Session not checked since neo started" };
  const when = ago(se.at).toLowerCase();
  if (se.loggedIn) return { status: "done", text: se.how === "check" ? `Signed in, checked ${when}` : `Signed in ${when}` };
  if (se.how === "expired") return { status: "failed", text: `Session expired ${when}` };
  if (se.how === "check") return { status: "failed", text: `Signed out, checked ${when}` };
  return { status: "failed", text: `Login failed ${when}` };
}

const seconds = (s: number) => (s < 60 ? `${Math.round(s)}s` : `${Math.floor(s / 60)}m ${Math.round(s % 60)}s`);
const clock = (epoch: number) => new Date(epoch * 1000).toLocaleTimeString([], { hour: "numeric", minute: "2-digit", second: "2-digit" });
