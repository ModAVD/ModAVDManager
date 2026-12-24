// 手机访问 for the mock (mock.js): what internal/phone does with the endpoints of the manager's page, without any port.
// ?phone=off (the default) | on | nets (two network cards) | port (the port is taken) | offline | none (a system without it) |
// using (a phone looks at the first instance) | public (Windows has the network as a public one) | public-nets (the same, with a
// second network card that is used) | public-fixed (one that cannot be allowed) | unknown (its kind is not known) | virtual
// (behind a virtual adapter) | starting | module (the remote access module was imported and runs) | module-setup (it is not set up).
// window.__phone plays the phone: far() asks through the module, ask() for a code, pair() with the one on the screen, wrong() five times.

const LIFE = 120000;
const LAN = { name: 'Wi-Fi', host: '192.168.1.20' };
const WIRE = { name: '以太网', host: '10.0.0.8' };

export function mockPhone(mode, emit) {
  const at = (ms) => new Date(ms).toISOString().replace(/\.\d+Z$/, 'Z');
  const s = { enabled: !['off', 'none'].includes(mode), port: 20080, codes: null, until: 0, request: null, removed: new Map(),
    devices: [{ id: 'a1', name: '小米 14', last_seen: at(Date.now() - 26 * 3600000), control: true }, { id: 'b2', name: 'iPhone', last_seen: at(Date.now() - 3 * 60000), control: false }] };
  if (mode === 'using') s.devices[0].using = 0;
  if (mode === 'new') s.devices = [];
  if (mode.startsWith('module')) {
    s.remote = { version: '0.1.0', enabled: true, state: mode === 'module' ? 'ready' : 'failed', ...(mode !== 'module' && { reason: 'setup' }), public: false, can_public: mode === 'module', public_idle: false };
    s.devices.push({ id: 'c3', name: 'Pixel 9', last_seen: at(Date.now() - 5 * 60000), control: false, via: 'mesh' });
  }
  const nets = { nets: [LAN, WIRE], port: [], offline: [], virtual: [], starting: [], 'public-nets': [WIRE] }[mode] || (/^(public|unknown)/.test(mode) ? [] : [LAN]);
  const place = mode.startsWith('public') ? { id: mode === 'public-fixed' ? '' : '00c0ffee00c0ffee', name: mode === 'public-fixed' ? '未识别的网络' : 'Home-5G', adapter: 'Wi-Fi', state: 'public' }
    : mode.startsWith('unknown') ? { id: '', name: '', adapter: 'Wi-Fi', state: 'unknown' } : null;
  const letters = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_';
  const fresh = () => ({ code: String(Math.floor(Math.random() * 1e6)).padStart(6, '0'), secret: Array.from({ length: 32 }, () => letters[Math.floor(Math.random() * 64)]).join(''), expires: Date.now() + LIFE, left: 5 });
  const isOpen = () => Date.now() < s.until;
  const valid = () => !!s.codes && s.codes.left > 0 && Date.now() < s.codes.expires;

  function view() {
    if (mode === 'none') return { enabled: false, port: 20080, listening: false, error: 'unsupported', suggest_port: 0, addresses: [], networks: [], devices: [] };
    if (s.request && Date.now() >= s.request.expires) s.request = null;
    if (s.confirm && Date.now() >= s.confirm.expires) s.confirm = null;
    const taken = mode === 'port' && s.port === 20080;
    const far = s.enabled && s.remote?.enabled && s.remote.state === 'ready' ? [{ name: 'mesh', url: 'http://100.101.102.103:20080', via: 'mesh' }, ...(s.remote.public ? [{ name: 'public', url: 'https://modavd.example.ts.net', via: 'public' }] : [])] : [];
    const here = !s.enabled ? [] : mode === 'port' && !taken ? [LAN] : place?.state === 'allowed' ? [LAN, ...nets] : nets;
    return { enabled: s.enabled, port: s.port, listening: here.length > 0, error: !s.enabled ? '' : taken ? 'port_in_use' : here.length ? '' : place ? { public: 'public_network', unknown: 'network_unknown' }[place.state] : { offline: 'offline', virtual: 'virtual_adapter' }[mode] || '',
      suggest_port: s.enabled && taken ? 20081 : 0, addresses: [...here.map(({ host, ...x }) => ({ ...x, url: `http://${host}:${s.port}` })), ...far],
      ...(s.remote && { remote: { ...s.remote } }), ...(s.confirm && { confirm: { ...s.confirm, expires_at: at(s.confirm.expires) } }), networks: s.enabled && place ? [{ ...place }] : [],
      ...(s.enabled && valid() && isOpen() && { pairing: { code: s.codes.code, secret: s.codes.secret, expires_at: at(s.codes.expires) } }),
      ...(s.enabled && valid() && s.request && { request: { id: s.request.id, code: s.codes.code, expires_at: at(s.request.expires) } }),
      devices: s.devices.map((x) => ({ ...x })) };
  }
  const tell = () => emit('phone', view());

  window.__phone = {
    ask() {
      if (!valid()) s.codes = fresh();
      s.request = { id: 'r' + Date.now(), expires: Date.now() + LIFE };
      s.codes.expires = s.request.expires;
      tell();
    },
    far() { s.confirm = { id: 'f' + Date.now(), number: '47', name: 'Pixel 9', via: 'mesh', expires: Date.now() + LIFE }; tell(); },
    pair() { s.codes = s.request = null; s.devices.push({ id: 'n' + Date.now(), name: 'Pixel 9', last_seen: at(Date.now()), control: true }); tell(); },
    wrong() { if (s.codes) s.codes.left = 0; s.request = null; tell(); },
    soon() { if (s.codes) s.codes.expires = Date.now() + 4000; tell(); },
  };

  // the answer: a view, or [status, code, message]
  return function answer(path, method, body) {
    if (path === '/api/phone' && method === 'GET') return view();
    if (mode === 'none') return [422, 'unsupported', '当前平台暂不支持手机访问'];
    const [, id, what] = /^\/api\/phone\/devices\/([^/]+)(?:\/(\w+))?$/.exec(path) || [];
    if (path === '/api/phone') {
      if (body.port !== undefined && !(body.port >= 1024 && body.port <= 65535)) return [400, 'invalid_argument', '端口必须在 1024 到 65535 之间'];
      if (body.port !== undefined) s.port = body.port;
      if (body.enabled !== undefined) s.enabled = body.enabled;
      if (!s.enabled) {
        s.codes = s.request = null;
        s.until = 0;
        for (const x of s.devices) delete x.using;
      }
    } else if (path === '/api/phone/remote') {
      if (method === 'POST') s.remote = { version: '0.1.0', enabled: false, state: 'off', public: false, can_public: false, public_idle: false };
      else if (!s.remote) return [404, 'not_found', '未导入远程访问模块'];
      else if (method === 'DELETE') { delete s.remote; s.devices = s.devices.filter((x) => !x.via); } else {
        Object.assign(s.remote, body);
        Object.assign(s.remote, { state: s.remote.enabled ? 'ready' : 'off', reason: '', public: s.remote.public && s.remote.enabled, can_public: s.remote.enabled });
      }
    } else if (path.startsWith('/api/phone/confirm/')) {
      if (body.allow) s.devices.push({ id: 'n' + Date.now(), name: s.confirm.name, last_seen: at(Date.now()), control: false, via: s.confirm.via });
      s.confirm = null;
    } else if (path === '/api/phone/network') {
      if (body.id !== place?.id || !place.id) return [404, 'not_found', '电脑已不在这个网络中'];
      place.state = body.allow ? 'allowed' : 'public';
    } else if (path === '/api/phone/pairing') {
      if (s.enabled && body.renew) s.codes = fresh();
      else if (s.enabled && body.open && !valid() && !(isOpen() && s.codes?.left === 0)) s.codes = fresh();
      s.until = s.enabled && (body.renew || body.open) ? Date.now() + 60000 : 0;
      if (!s.until && !s.request) s.codes = null;
    } else if (path.startsWith('/api/phone/request/')) {
      s.request = null;
      s.codes = isOpen() ? fresh() : null;
    } else if (what === 'restore') {
      if (!s.removed.has(id)) return [404, 'not_found', '找不到这台手机'];
      s.devices.push(s.removed.get(id));
      s.removed.delete(id);
    } else {
      const it = s.devices.find((x) => x.id === id);
      if (!it) return [404, 'not_found', '找不到这台手机'];
      if (what === 'disconnect') delete it.using;
      else if (method === 'PATCH') it.control = body.control;
      else if (method === 'DELETE') {
        delete it.using;
        s.removed.set(id, it);
        s.devices = s.devices.filter((x) => x !== it);
      }
    }
    tell();
    return view();
  };
}
