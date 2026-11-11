import { Copy, SignIn } from "@phosphor-icons/react";
import { useState } from "react";
import type { Api, Host } from "./api.ts";

/** Opens Claude Code's login in a window on the server and hands over the command to
 *  attach to it from Rex, where Hanz signs in himself. */
export function ClaudeLogin({ api, host, onDone, compact }: { api: Api; host?: Host | null; onDone?: () => void; compact?: boolean }) {
  const [attach, setAttach] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const open = () => {
    setBusy(true);
    setError(null);
    api.openLogin(host ?? "ec2").then(
      (r) => {
        setAttach(r.attach);
        void navigator.clipboard.writeText(r.attach).then(() => setCopied(true), () => {});
      },
      (e: Error) => setError(e.message),
    ).finally(() => setBusy(false));
  };
  return (
    <div className={`login-flow ${compact ? "compact" : ""}`}>
      {!attach ? (
        <button className="btn btn-primary" disabled={busy} onClick={open}>
          <SignIn size={14} />
          {busy ? "Opening…" : "Open login"}
        </button>
      ) : (
        <>
          <ol className="login-steps">
            <li>Paste the command in a terminal on the Mac to open the window in Rex.</li>
            <li>Pick your Claude account, sign in in the browser, and paste the code back.</li>
            {onDone && <li>Come back and carry on.</li>}
          </ol>
          <button className="code-copy" onClick={() => void navigator.clipboard.writeText(attach).then(() => setCopied(true))}>
            <code>{attach}</code>
            <Copy size={13} />
            {copied && <span className="copied">Copied</span>}
          </button>
          {onDone && (
            <button className="btn btn-secondary" onClick={onDone}>
              Signed in, carry on
            </button>
          )}
        </>
      )}
      {error && <div className="form-error">{error}</div>}
    </div>
  );
}
