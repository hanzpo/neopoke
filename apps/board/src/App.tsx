import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { client, type Api } from "./api.ts";
import { appToken, auth, signIn, type CellState } from "./auth.ts";
import { CellSetup } from "./CellSetup.tsx";
import mark from "./logo-mark.svg";
import { Shell } from "./Shell.tsx";

const wantsDemo = new URLSearchParams(location.search).has("demo");

export default function App() {
  const [demo, setDemo] = useState<Api | null>(null);
  useEffect(() => {
    if (wantsDemo) void import("./demo.ts").then((m) => setDemo(m.demoClient()));
  }, []);
  if (wantsDemo) return demo ? <Shell api={demo} auth={null} onExpired={() => {}} /> : null;
  return <Authed />;
}

type AuthState =
  | { status: "checking" }
  | { status: "ready"; token: string; cell?: CellState }
  | { status: "signedOut"; login: string }
  | { status: "error"; message: string };

function Authed() {
  const [state, setState] = useState<AuthState>({ status: "checking" });
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    let live = true;
    setState({ status: "checking" });
    appToken().then(
      (r) => {
        if (!live) return;
        setState("token" in r ? { status: "ready", token: r.token, cell: r.cell } : { status: "signedOut", login: r.login });
      },
      (e: unknown) => {
        if (!live) return;
        setState({ status: "error", message: e instanceof Error ? e.message : "Couldn't check sign-in status." });
      },
    );
    return () => {
      live = false;
    };
  }, [attempt]);
  const token = state.status === "ready" ? state.token : null;
  const cell = state.status === "ready" ? state.cell : undefined;
  const base = cell && "api" in cell ? cell.api : undefined;
  const api = useMemo(() => (token && (!cell || base) ? client(token, base) : null), [token, cell, base]);
  const expired = useCallback(() => signIn(), []);
  const pair = new URLSearchParams(location.search).get("pair");
  if (state.status === "signedOut") return <Welcome login={state.login} />;
  if (state.status === "error") {
    return (
      <main className="signin">
        <div className="signin-card">
          <img src={mark} alt="" className="mark-lg" />
          <h1>Couldn't sign in</h1>
          <p>{state.message}</p>
          <button type="button" className="btn btn-primary" onClick={() => setAttempt((n) => n + 1)}>
            Try again
          </button>
        </div>
      </main>
    );
  }
  if (token && cell && !("api" in cell)) return <CellSetup cell={cell} onChange={(next) => setState({ status: "ready", token, cell: next })} />;
  if (!api) return <main className="signin" />;
  if (pair) return <Pair api={api} name={pair} />;
  return <Shell api={api} auth={auth} onExpired={expired} cell={!!cell} />;
}

function Welcome({ login }: { login: string }) {
  return (
    <main className="signin">
      <div className="welcome">
        <img src={mark} alt="" className="mark-lg" />
        <h1>Are you Hanz?</h1>
        <div className="welcome-choices">
          <div className="welcome-choice">
            <span>Yes</span>
            <a className="btn btn-primary" href={login}>
              Sign in with Google
            </a>
          </div>
          <div className="welcome-choice">
            <span>No</span>
            <a className="btn btn-secondary" href="/?demo">
              See demo data
            </a>
            <a className="welcome-own" href={login}>
              Run your own
            </a>
          </div>
        </div>
      </div>
    </main>
  );
}

/** Pairing a device (the iOS app opens this in a Safari sheet): mint a device token and
 *  hand it back through the app's own URL scheme, never anywhere else. */
function Pair({ api, name }: { api: Api; name: string }) {
  const [link, setLink] = useState<string | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const started = useRef(false);
  useEffect(() => {
    if (started.current) return;
    started.current = true;
    api.pairDevice(name).then(
      (d) => {
        const url = `agents://auth?token=${encodeURIComponent(d.token)}`;
        setLink(url);
        location.href = url;
      },
      (e: Error) => setErr(e.message),
    );
  }, [api, name]);
  return (
    <main className="signin">
      <div className="signin-card">
        <img src={mark} alt="" className="mark-lg" />
        <h1>{err ? "Couldn't pair" : "Pairing your device"}</h1>
        <p>{err ?? `Signing in “${name}” to Home. This page hands it back to the app.`}</p>
        {link && (
          <a className="btn btn-primary" href={link}>
            Open the app
          </a>
        )}
      </div>
    </main>
  );
}
