// Requests to the computer. An error carries a code and no words: {"error":{"code":"…"}}.

export class Refused extends Error {
  // status 0 with the code offline: nobody answered
  constructor(status, code, data = {}) {
    super(code);
    this.status = status;
    this.code = code;
    this.data = data;
  }
}

export const heard = { at: 0 }; // when the computer last answered anything

export async function refusal(res) {
  let error = {};
  try { error = (await res.json()).error || {}; } catch { /* not ours: a proxy's page, or nothing */ }
  return new Refused(res.status, error.code || 'http', error);
}

// request: the response itself, or a Refused. It gives up after timeout ms, and when signal says so.
export async function request(method, path, { body, timeout = 8000, signal } = {}) {
  const stop = new AbortController();
  const id = setTimeout(() => stop.abort(), timeout);
  const quit = () => stop.abort();
  signal?.addEventListener('abort', quit);
  if (signal?.aborted) quit();
  try {
    const res = await fetch(path, {
      method, signal: stop.signal, cache: 'no-store', credentials: 'same-origin',
      ...(body === undefined ? {} : { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }),
    });
    heard.at = performance.now();
    if (!res.ok) throw await refusal(res);
    return res;
  } catch (e) {
    throw e instanceof Refused ? e : new Refused(0, 'offline');
  } finally {
    clearTimeout(id);
    signal?.removeEventListener('abort', quit);
  }
}

export async function call(method, path, options) {
  const res = await request(method, path, options);
  try { return await res.json(); } catch { return null; }
}
