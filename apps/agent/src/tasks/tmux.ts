// tmux on either host, for durable tasks. On EC2 the daemon (user neo) drives the
// `ubuntu` user's tmux through one sudoers rule; on the Mac it goes over SSH through
// Tailscale. Everything else (Claude, the shell, a dev server) runs inside the panes.
import { spawn } from "node:child_process";
import type { TaskHost } from "./store.ts";

export interface HostConfig {
  /** how to run a command on the host: argv prefix before "tmux ..." */
  prefix: string[];
  /** tmux binary on the host */
  tmux: string;
  /** default working directory for new tasks (must be trusted by Claude Code) */
  workRoot: string;
  /** base URL the host's hooks use to reach the daemon */
  hookUrl: string;
  /** a neopoke checkout on the host, for the Claude status-line script */
  repo: string;
}

export interface Tmux {
  run(args: string[], input?: string): Promise<string>;
}

/** Reads a file on the host as the durable-task user (Claude's transcript lives in its home). */
export type ReadFile = (path: string) => Promise<string>;

/** POSIX single-quote a word for a remote shell. */
export function shq(s: string): string {
  return /^[\w@%+=:,./-]+$/.test(s) ? s : `'${s.replace(/'/g, `'\\''`)}'`;
}

/** Run a program on the host as the durable-task user (sudo on EC2, SSH to the Mac). */
export function hostRun(cfg: HostConfig, bin: string, args: string[], input?: string | Buffer, timeoutMs = 15_000): Promise<string> {
  // SSH joins argv into one remote command line, so quote it ourselves.
  const remote = cfg.prefix[0] === "ssh";
  const argv = remote ? [...cfg.prefix, [bin, ...args].map(shq).join(" ")] : [...cfg.prefix, bin, ...args];
  return new Promise((resolve, reject) => {
    const child = spawn(argv[0]!, argv.slice(1), { stdio: ["pipe", "pipe", "pipe"] });
    let out = "";
    let err = "";
    child.stdout.on("data", (d) => (out += d));
    child.stderr.on("data", (d) => (err += d));
    const timer = setTimeout(() => child.kill("SIGTERM"), timeoutMs);
    child.on("error", (e) => {
      clearTimeout(timer);
      reject(e);
    });
    child.on("close", (code) => {
      clearTimeout(timer);
      if (code === 0) resolve(out);
      else reject(new Error(`${bin.split("/").pop()} ${args[0] ?? ""} on ${remote ? "mac" : "ec2"}: ${err.trim() || `exit ${code}`}`));
    });
    // A command that exits before reading its input (cat on a missing file) closes the
    // pipe; that EPIPE must not become an uncaught error that takes the daemon down.
    child.stdin.on("error", () => {});
    child.stdin.end(input ?? "");
  });
}

export function hostTmux(cfg: HostConfig, timeoutMs = 15_000): Tmux {
  return { run: (args, input) => hostRun(cfg, cfg.tmux, args, input, timeoutMs) };
}

/** Host settings from the environment, with defaults for Hanz's two machines. */
export function hostConfigs(env: NodeJS.ProcessEnv, apiPort: () => number): Record<TaskHost, HostConfig> {
  return {
    ec2: {
      prefix: (env.NEOPOKE_DURABLE_EC2_PREFIX ?? "sudo -n -u ubuntu -H").split(" ").filter(Boolean),
      tmux: env.NEOPOKE_DURABLE_EC2_TMUX ?? "/usr/bin/tmux",
      workRoot: env.NEOPOKE_DURABLE_EC2_ROOT ?? "/home/ubuntu/projects",
      repo: env.NEOPOKE_REPO ?? "/opt/neopoke",
      get hookUrl() {
        return `http://127.0.0.1:${apiPort()}`;
      },
    },
    mac: {
      // accept-new: trust the Mac's host key on first contact (over the tailnet), pin it after.
      prefix: [
        "ssh",
        "-o",
        "BatchMode=yes",
        "-o",
        "ConnectTimeout=8",
        "-o",
        "StrictHostKeyChecking=accept-new",
        env.NEOPOKE_DURABLE_MAC_SSH ?? "hanzp@hanzs-macbook-pro",
      ],
      tmux: env.NEOPOKE_DURABLE_MAC_TMUX ?? "/opt/homebrew/bin/tmux",
      workRoot: env.NEOPOKE_DURABLE_MAC_ROOT ?? "~/projects",
      repo: env.NEOPOKE_DURABLE_MAC_REPO ?? "~/projects/neopoke",
      // The Mac reaches the daemon over the tailnet (tailscale serve, phase 3).
      hookUrl: env.NEOPOKE_TAILNET_URL ?? "https://neopoke.taila023d5.ts.net",
    },
  };
}
