import { Copy, SignIn } from "@phosphor-icons/react";
import { useState } from "react";
import type { Api, Host } from "./api.ts";
import { useAction } from "./hooks.ts";
import { toast } from "./ui.tsx";

/** Hands over the terminal command that signs Claude Code in again where the task runs;
 *  Hanz runs it on his Mac and signs in himself. */
export function ClaudeLogin({ api, host, onDone, compact }: { api: Api; host?: Host | null; onDone?: () => void; compact?: boolean }) {
  const [command, setCommand] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const login = useAction(async () => {
    const r = await api.openLogin(host ?? "ec2");
    setCommand(r.command);
    void navigator.clipboard.writeText(r.command).then(() => setCopied(true), () => {});
  });
  const { busy, error } = login;
  const open = () => void login.run();
  return (
    <div className={`login-flow ${compact ? "compact" : ""}`}>
      {!command ? (
        <button className="btn btn-primary" disabled={busy} onClick={open}>
          <SignIn size={14} />
          {busy ? "Getting it…" : "Sign in again"}
        </button>
      ) : (
        <>
          <ol className="login-steps">
            <li>Paste it in a terminal on the Mac.</li>
            <li>Pick your Claude account, sign in in the browser, and paste the code back. If Claude opens at its prompt instead, type /login.</li>
            {onDone && <li>Come back and carry on.</li>}
          </ol>
          <button
            className="code-copy"
            onClick={() =>
              void navigator.clipboard.writeText(command).then(
                () => setCopied(true),
                () => toast("Couldn't copy the command."),
              )
            }
          >
            <code>{command}</code>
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
