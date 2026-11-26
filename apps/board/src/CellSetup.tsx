import { useEffect, useState } from "react";
import { appToken, auth, forgetCell, type CellState } from "./auth.ts";
import mark from "./logo-mark.svg";
import { Copy } from "@phosphor-icons/react";

export function CellSetup({ cell, onChange }: { cell: Exclude<CellState, { api: string }>; onChange: (c: CellState) => void }) {
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    const t = setInterval(async () => {
      const r = await appToken().catch(() => null);
      if (r && "token" in r && r.cell && JSON.stringify(r.cell) !== JSON.stringify(cell)) onChange(r.cell);
    }, 5000);
    return () => clearInterval(t);
  }, [cell, onChange]);
  const repair = async () => {
    setBusy(true);
    await forgetCell();
    const r = await appToken().catch(() => null);
    setBusy(false);
    if (r && "token" in r && r.cell) onChange(r.cell);
  };
  if ("offline" in cell) {
    const seen = cell.offline.seen_at;
    return (
      <main className="signin">
        <div className="signin-card cell">
          <img src={mark} alt="" className="mark-lg" />
          <h1>Your HQ is offline</h1>
          <p>{seen ? `Your server last checked in ${new Date(seen).toLocaleString()}.` : "Your server paired but never checked in."}</p>
          <button type="button" className="btn btn-secondary" disabled={busy} onClick={repair}>
            Pair a new server
          </button>
          <button type="button" className="cell-signout" onClick={() => auth.signOut()}>
            Sign out
          </button>
        </div>
      </main>
    );
  }
  const command = `curl -fsSL ${location.origin}/install.sh | sudo bash -s ${cell.setup.code}`;
  return (
    <main className="signin">
      <div className="signin-card cell">
        <img src={mark} alt="" className="mark-lg" />
        <h1>Set up your HQ</h1>
        <p>HQ runs on your own server. On a fresh Ubuntu VM, run:</p>
        <button className="code-copy" onClick={() => void navigator.clipboard.writeText(command).then(() => setCopied(true))}>
          <code>{command}</code>
          <Copy size={13} />
          {copied && <span className="copied">Copied</span>}
        </button>
        <p className="cell-note">The code works until {new Date(cell.setup.expires).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" })}. This page opens your board when the server checks in.</p>
        <button type="button" className="cell-signout" onClick={() => auth.signOut()}>
          Sign out
        </button>
      </div>
    </main>
  );
}
