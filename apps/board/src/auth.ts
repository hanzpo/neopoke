// Sign-in through auth.hanzpo.com. The board's Worker keeps the app's token in a cookie
// and hands it to the page at /.auth/token; the page sends it to the daemon, which
// checks it against auth.hanzpo.com's public key. No token sends the page to sign in.

export type Auth = { email?: string; signOut: () => void };

export const auth: Auth = {
  signOut: () => {
    location.href = "/.auth/logout";
  },
};

/** This board's token, or the sign-in link when no one is signed in. */
export async function appToken(): Promise<{ token: string } | { login: string }> {
  const res = await fetch(`/.auth/token?return=${encodeURIComponent(location.href)}`, { cache: "no-store" });
  const body = (await res.json().catch(() => ({}))) as { token?: string; login?: string };
  if (res.ok && body.token) {
    auth.email = emailOf(body.token);
    return { token: body.token };
  }
  return { login: body.login ?? `https://auth.hanzpo.com/login?return=${encodeURIComponent(location.href)}` };
}

/** Signed out of the daemon too: get a fresh sign-in. */
export function signIn() {
  location.href = `https://auth.hanzpo.com/login?return=${encodeURIComponent(location.href)}`;
}

function emailOf(token: string): string | undefined {
  try {
    const part = token.split(".")[1].replace(/-/g, "+").replace(/_/g, "/");
    return (JSON.parse(atob(part)) as { email?: string }).email;
  } catch {
    return undefined;
  }
}
