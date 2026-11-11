import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { client, type Api } from "./api.ts";
import { appToken, auth, signIn } from "./auth.ts";
import mark from "./logo-mark.svg";
import { Shell } from "./Shell.tsx";

const wantsDemo = import.meta.env.DEV && new URLSearchParams(location.search).has("demo");

export default function App() {
  const [demo, setDemo] = useState<Api | null>(null);
  useEffect(() => {
    // Dev-only preview with sample data; the import is dropped from production builds.
    if (wantsDemo) void import("./demo.ts").then((m) => setDemo(m.demoClient()));
  }, []);
  if (wantsDemo) return demo ? <Shell api={demo} auth={null} onExpired={() => {}} /> : null;
  return <Authed />;
}

function Authed() {
  const [token, setToken] = useState<string | null>(null);
  useEffect(() => {
    void appToken().then(setToken);
  }, []);
  const api = useMemo(() => (token ? client(token) : null), [token]);
  const expired = useCallback(() => signIn(), []);
  const pair = new URLSearchParams(location.search).get("pair");
  if (!api) return <main className="signin" />;
  if (pair) return <Pair api={api} name={pair} />;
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
