// Google Sign-In (Identity Services). A Google ID token only lasts an hour, so after
// signing in the browser pairs itself as a device, like the iOS app, and keeps that
// long-lived token. The Google token is kept too, for the one thing a device token
// can't do: pairing another device.
import { API, CLIENT_ID } from "./api.ts";

declare global {
  interface Window {
    google?: any;
  }
}

const GOOGLE = "neo-board-token";
const DEVICE = "neo-board-device";

function read(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function write(key: string, t: string | null) {
  try {
    if (t) localStorage.setItem(key, t);
    else localStorage.removeItem(key);
  } catch {}
}

/** A Google ID token with at least a minute left. */
export function googleToken(): string | null {
  const t = read(GOOGLE);
  if (!t) return null;
  try {
    const exp = JSON.parse(atob(t.split(".")[1]!.replace(/-/g, "+").replace(/_/g, "/"))).exp as number;
    return exp * 1000 > Date.now() + 60_000 ? t : null;
  } catch {
    return null;
  }
}

/** The credential to call the daemon with: this browser's device token, else a fresh Google token. */
export function savedToken(): string | null {
  return read(DEVICE) ?? googleToken();
}

/** The daemon turned the token down: drop it so the next sign-in starts clean. */
export function forget(token: string) {
  if (read(DEVICE) === token) write(DEVICE, null);
  if (read(GOOGLE) === token) write(GOOGLE, null);
}

function browserName() {
  const ua = navigator.userAgent;
  const os = /iPhone|iPad/.test(ua) ? "iOS" : /Android/.test(ua) ? "Android" : /Mac/.test(ua) ? "Mac" : /Windows/.test(ua) ? "Windows" : "Linux";
  const app = /Edg\//.test(ua) ? "Edge" : /Firefox\//.test(ua) ? "Firefox" : /Chrome\//.test(ua) ? "Chrome" : /Safari\//.test(ua) ? "Safari" : "Browser";
  return `Web · ${app} on ${os}`;
}

/** Pair this browser with a Google token; null if the daemon can't be reached or refuses. */
async function pairBrowser(google: string): Promise<string | null> {
  try {
    const res = await fetch(API + "/api/devices", {
      method: "POST",
      headers: { authorization: `Bearer ${google}`, "content-type": "application/json" },
      body: JSON.stringify({ name: browserName() }),
    });
    if (!res.ok) return null;
    return ((await res.json()) as { token: string }).token;
  } catch {
    return null;
  }
}

function gis(): Promise<any> {
  return new Promise((resolve) => {
    const tick = () => (window.google?.accounts?.id ? resolve(window.google.accounts.id) : setTimeout(tick, 50));
    tick();
  });
}

/** Set up sign-in; `onToken` fires with the credential to use after every sign-in. */
export async function initAuth(onToken: (t: string) => void) {
  const id = await gis();
  id.initialize({
    client_id: CLIENT_ID,
    auto_select: true,
    use_fedcm_for_prompt: true,
    callback: async (r: { credential: string }) => {
      write(GOOGLE, r.credential);
      if (!read(DEVICE)) write(DEVICE, await pairBrowser(r.credential));
      onToken(read(DEVICE) ?? r.credential);
    },
  });
  return {
    button: (el: HTMLElement) => id.renderButton(el, { theme: "filled_black", size: "large", shape: "pill", text: "signin_with" }),
    prompt: () => id.prompt(),
    signOut: () => {
      write(GOOGLE, null);
      write(DEVICE, null);
      id.disableAutoSelect();
    },
  };
}

export type Auth = Awaited<ReturnType<typeof initAuth>>;
