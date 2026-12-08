/**
 * Environment URL tokens are stored hashed on the server, so the full URL is
 * only known at creation and rotation time. The browser keeps it for the
 * session so the overview can keep showing and copying it.
 */
const KEY = "exorails.tokens";

function read(): Record<string, string> {
  try {
    return JSON.parse(sessionStorage.getItem(KEY) ?? "{}");
  } catch {
    return {};
  }
}

export function rememberToken(envId: string, token: string) {
  try {
    const all = read();
    all[envId] = token;
    sessionStorage.setItem(KEY, JSON.stringify(all));
  } catch {
    /* storage unavailable */
  }
}

export function recallToken(envId: string): string | null {
  try {
    return read()[envId] ?? null;
  } catch {
    return null;
  }
}

export function forgetToken(envId: string) {
  try {
    const all = read();
    delete all[envId];
    sessionStorage.setItem(KEY, JSON.stringify(all));
  } catch {
    /* storage unavailable */
  }
}
