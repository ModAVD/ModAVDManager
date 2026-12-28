// The HTTP contract (internal/ui/API.md): JSON in and out, errors as {error:{code,message,advice,details?,output?}}.

export class ApiError extends Error {
  // details: the machine-readable extras of some errors (details.reason says which way out to offer)
  constructor(status, code, message, advice, details, output) {
    super(message);
    this.status = status;
    this.code = code;
    this.advice = advice || '';
    this.details = details || {};
    this.output = output || '';
  }
}

import { t } from './i18n.js';

const RELOGIN = t('请关闭窗口并重新打开 ModAVD');

export async function request(method, path, body, opt = {}) {
  const init = { method, credentials: 'same-origin', cache: 'no-store', headers: {} };
  if (body instanceof FormData || (typeof Blob !== 'undefined' && body instanceof Blob)) init.body = body;
  else if (body !== undefined) {
    init.headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }
  if (opt.signal) init.signal = opt.signal;
  if (opt.keepalive) init.keepalive = true; // it is still sent when the page goes
  let res;
  try {
    res = await fetch(path, init);
  } catch (e) {
    // a caller's own abort or AbortSignal.timeout(): not "the server is gone"
    if (e && (e.name === 'AbortError' || e.name === 'TimeoutError')) throw e;
    throw new ApiError(0, 'network', t('无法连接 ModAVD 后台程序'), RELOGIN);
  }
  if (!res.ok) throw await toError(res);
  if (opt.raw) return res;
  const ct = res.headers.get('Content-Type') || '';
  if (ct.includes('json')) return res.json();
  return res.text();
}

async function toError(res) {
  if (res.status === 401) return new ApiError(401, 'unauthorized', t('与 ModAVD 后台程序的连接已断开'), RELOGIN);
  let e = null;
  try { e = (await res.json()).error; } catch { /* not JSON */ }
  return new ApiError(res.status, (e && e.code) || 'http_' + res.status,
    (e && e.message) || t('操作失败，没能识别原因'), e && e.advice, e && e.details, (e && e.output) || (!e?.message ? 'HTTP ' + res.status : ''));
}

// The page takes each early read once. A retry or refresh always goes to the server.
const earlyReads = new Map();
export function prefetch(path) {
  const read = request('GET', path);
  read.catch(() => {}); // app.js may not be loaded yet. The first get still receives the error.
  earlyReads.set(path, read);
}

export const api = {
  get(p, o) {
    const read = earlyReads.get(p);
    if (read) earlyReads.delete(p);
    return read && !o ? read : request('GET', p, undefined, o);
  },
  post: (p, b = {}, o) => request('POST', p, b, o),
  patch: (p, b) => request('PATCH', p, b),
  put: (p, b, o) => request('PUT', p, b, o),
  del: (p) => request('DELETE', p, {}), // non-GET bodies are JSON (API.md), even an empty one
};

// /api/events with reconnects. EventSource retries by itself after a dropped stream; when it gives up (CLOSED, e.g.
// after a 401) we open a new one with backoff and let the caller find out why. reconnect() starts over right away.
export function connectEvents(on) {
  let retry = 0;
  let es = null;
  let timer = 0;
  const open = () => {
    clearTimeout(timer);
    const me = (es = new window.EventSource('/api/events'));
    me.onopen = () => { retry = 0; on.open(); };
    me.onerror = () => {
      if (me !== es) return;
      if (me.readyState === 2) {
        me.close();
        timer = setTimeout(open, Math.min(10000, 1000 * 2 ** retry++));
        on.lost(true);
      } else on.lost(false);
    };
    for (const type of ['instances', 'job', 'log', 'update', 'proxy', 'apps', 'phone']) {
      me.addEventListener(type, (ev) => {
        if (me !== es) return;
        let d;
        try { d = JSON.parse(ev.data); } catch { return; }
        on[type](d);
      });
    }
  };
  open();
  return {
    reconnect() {
      if (es) es.close();
      retry = 0;
      open();
    },
  };
}
