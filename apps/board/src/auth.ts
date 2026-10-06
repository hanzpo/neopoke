// Google Sign-In (Identity Services). The ID token is the only credential; it lasts an
// hour, and One Tap refreshes it silently when the daemon starts answering 401.
import { CLIENT_ID } from "./api.ts";

declare global {
  interface Window {
    google?: any;
  }
}

const KEY = "neo-board-token";

export function savedToken(): string | null {
  try {
    const t = localStorage.getItem(KEY);
    if (!t) return null;
    const exp = JSON.parse(atob(t.split(".")[1]!.replace(/-/g, "+").replace(/_/g, "/"))).exp as number;
    return exp * 1000 > Date.now() + 60_000 ? t : null;
  } catch {
    return null;
  }
}

function save(t: string | null) {
  try {
    if (t) localStorage.setItem(KEY, t);
    else localStorage.removeItem(KEY);
  } catch {}
}

function gis(): Promise<any> {
  return new Promise((resolve) => {
    const tick = () => (window.google?.accounts?.id ? resolve(window.google.accounts.id) : setTimeout(tick, 50));
    tick();
  });
}

/** Set up sign-in; `onToken` fires with every fresh ID token. */
export async function initAuth(onToken: (t: string) => void) {
  const id = await gis();
  id.initialize({
    client_id: CLIENT_ID,
    auto_select: true,
    use_fedcm_for_prompt: true,
    callback: (r: { credential: string }) => {
      save(r.credential);
      onToken(r.credential);
    },
  });
  return {
    button: (el: HTMLElement) => id.renderButton(el, { theme: "filled_black", size: "large", shape: "pill", text: "signin_with" }),
    prompt: () => id.prompt(),
    signOut: () => {
      save(null);
      id.disableAutoSelect();
    },
  };
}

export type Auth = Awaited<ReturnType<typeof initAuth>>;
