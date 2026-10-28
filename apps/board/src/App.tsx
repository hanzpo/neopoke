import { useCallback, useEffect, useMemo, useReducer, useRef, useState } from "react";
import { client, type Api } from "./api.ts";
import { forget, googleToken, initAuth, savedToken, type Auth } from "./auth.ts";
import mark from "./logo-mark.svg";
import { Shell } from "./Shell.tsx";

export default function App() {
  const [demo, setDemo] = useState<Api | null>(null);
  useEffect(() => {
    // Dev-only preview with sample data; the import is dropped from production builds.
    if (import.meta.env.DEV && new URLSearchParams(location.search).has("demo"))
      void import("./demo.ts").then((m) => setDemo(m.demoClient()));
  }, []);
  if (demo) return <Shell api={demo} auth={null} onExpired={() => {}} />;
  return <Authed />;
}

function Authed() {
  const [token, setToken] = useState<string | null>(savedToken());
  const [auth, setAuth] = useState<Auth | null>(null);
  // Bumped on every sign-in, so pairing notices a fresh Google token even when the
  // board's own credential (this browser's device token) didn't change.
  const [, signedIn] = useReducer((n: number) => n + 1, 0);
  useEffect(() => {
    void initAuth((t) => {
      setToken(t);
      signedIn();
    }).then(setAuth);
  }, []);
  const api = useMemo(() => (token ? client(token) : null), [token]);
  const expired = useCallback(() => {
    if (token) forget(token);
    setToken(savedToken());
    auth?.prompt();
  }, [auth, token]);
  const pair = new URLSearchParams(location.search).get("pair");
  if (pair) {
    // Pairing needs a real Google sign-in; a device token can't mint another one.
    const google = googleToken();
    return google ? <Pair api={client(google)} name={pair} /> : <SignIn auth={auth} />;
  }
  if (!api) return <SignIn auth={auth} />;
  return <Shell api={api} auth={auth} onExpired={expired} />;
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
        <p>{err ?? `Signing in “${name}” to agents. This page hands it back to the app.`}</p>
        {link && (
          <a className="btn btn-primary" href={link}>
            Open the app
          </a>
        )}
      </div>
    </main>
  );
}

function SignIn({ auth }: { auth: Auth | null }) {
  const el = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (auth && el.current) {
      auth.button(el.current);
      auth.prompt();
    }
  }, [auth]);
  return (
    <main className="signin">
      <div className="signin-card">
        <img src={mark} alt="" className="mark-lg" />
        <h1>Sign in to agents</h1>
        <p>
          Everything neo and its agents are working on. Use the Google account neo knows; the board only works from devices on your tailnet.
        </p>
        <div ref={el} className="gbutton" />
      </div>
    </main>
  );
}
