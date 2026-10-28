import { ArrowClockwise, Browser, DeviceMobile, Key, SignIn, Warning } from "@phosphor-icons/react";
import { useEffect, useRef, useState, type FormEvent } from "react";
import type { Api, LiveLogin, LoginPhase, Logins, SiteLogin, Status } from "./api.ts";
import { ago, Button, StatusIcon } from "./ui.tsx";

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
  if (!data) return error ? null : <div className="table-wrap skeleton" style={{ height: 240 }} />;
  const waiting = data.sites.find((s) => s.waitingForCode);
  return (
    <>
      {!data.browser && (
        <div className="callout warn compact">
          <Warning size={16} weight="fill" />
          <span>The browser isn't answering, so logins can't run right now.</span>
        </div>
      )}
      {waiting && <Passcode key={waiting.site} api={api} site={waiting} live={data.live} onSent={refresh} />}
      {data.live && <LiveSession api={api} live={data.live} />}
      <SiteList api={api} sites={data.sites} onChanged={refresh} />
    </>
  );
}

function Passcode({ api, site, live, onSent }: { api: Api; site: SiteLogin; live: LiveLogin | null; onSent: () => void }) {
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);
  const [sent, setSent] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const field = useRef<HTMLInputElement>(null);
  useEffect(() => field.current?.focus(), []);
  const digits = code.replace(/[\s-]/g, "");
  const valid = /^\d{4,10}$/.test(digits);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!valid || busy) return;
    setBusy(true);
    setErr(null);
    api.enterCode(digits).then(
      () => {
        setBusy(false);
        setSent(true);
        setCode("");
        onSent();
      },
      (e: Error) => {
        setBusy(false);
        setErr(e.message);
      },
    );
  };
  // Duo showing its code box again after a code went in means it turned that one down.
  const again = sent && live?.site === site.site && live.phase === "code";
  return (
    <form className="passcode" onSubmit={submit}>
      <div className="passcode-head">
        <DeviceMobile size={20} />
        <div>
          <h2>Duo passcode for {site.hosts[0] ?? site.site}</h2>
          <p>
            {sent && !again
              ? "Code entered. Waiting for Duo to accept it."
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
        <Browser size={18} />
        <h2>{live.running ? "Logging in" : "Last login"}</h2>
        <span className="chip">{live.site ?? new URL(live.url).host}</span>
        <span className={`lozenge lz-${phase.status}`}>
          <StatusIcon status={phase.status} size={12} />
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
      <div className="empty-state">
        <Key size={28} />
        <p>No sites configured. Add one to the sites.logins setting.</p>
      </div>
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
  const [busy, setBusy] = useState<"login" | "check" | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const run = (what: "login" | "check") => {
    setBusy(what);
    setErr(null);
    (what === "login" ? api.startLogin(site.site) : api.checkLogin(site.site)).then(
      () => {
        setBusy(null);
        onChanged();
      },
      (e: Error) => {
        setBusy(null);
        setErr(e.message);
      },
    );
  };
  const state = sessionState(site);
  return (
    <div className="site">
      <StatusIcon status={state.status} size={16} />
      <div className="site-main">
        <div className="site-title">
          <span className="site-name">{site.site}</span>
          {site.hosts.map((h) => (
            <span key={h} className="chip">
              {h}
            </span>
          ))}
        </div>
        <div className="site-sub">{state.text}</div>
        {site.last && !site.last.ok && !site.running && <div className="site-sub bad">{site.last.message}</div>}
        {site.pausedUntil && !site.running && (
          <div className="site-sub">
            Automatic logins paused until {new Date(site.pausedUntil).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" })}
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
          <ArrowClockwise size={16} />
          {busy === "check" ? "Checking…" : "Check"}
        </Button>
        <Button variant="secondary" onClick={() => run("login")} disabled={!!busy || !!site.running || !site.credentials}>
          <SignIn size={16} />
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
