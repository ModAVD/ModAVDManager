// node --test scripts/test_pane_phone.mjs: 手机访问 in the panel (pane-phone.js), when the server is asked for codes
// (phone.js), what the status line says of a phone (notices.js), and the QR code (qr.js). The page around them: pane_stub.mjs.
import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';
import * as p from './pane_stub.mjs';

const { T, S, server, host, openPane, closePane, paneAt, show, next, ON, all, one, text, button, isOff, click, type, key, posts, said, receipt, settle, every } = p;
const { collect, holdReceipts, LEVEL } = await import('../internal/ui/web/js/notices.js');
const { onPhone } = await import('../internal/ui/web/js/phone.js');
const { seenText } = await import('../internal/ui/web/js/pane-phone.js');
const { qr, qrPath } = await import('../internal/ui/web/js/qr.js');

// ---- a server: what internal/phone does with the endpoints of this page
const LAN = { name: 'Wi-Fi', url: 'http://192.168.1.20:20080' };
const WIRE = { name: '以太网', url: 'http://10.0.0.8:20080' };
document.hasFocus = () => false; // the cards take no pictures
const realNow = Date.now;
let now = Date.UTC(2026, 11, 23, 12);
let view;
let sets; // codes given so far
let blocked; // too many wrong tries: only a renewal gives a new one
const at = (ms) => new Date(now + ms).toISOString();
const give = () => { sets++; view.pairing = { code: '48271' + sets, secret: 'secret' + sets, expires_at: at(120000) }; };
const answer = () => structuredClone(view);
const tell = async (more = {}) => { Object.assign(view, more); onPhone(answer()); await settle(); };
const seconds = async (n) => { for (let k = 0; k < n; k++) { now += 1000; for (const x of every) if (x?.ms === 1000) x.fn(); await settle(); } };
const asked = () => posts().filter(([path]) => path === '/api/phone/pairing').map(([, body]) => JSON.stringify(body));

beforeEach(async () => {
  Date.now = () => now;
  document.visibilityState = 'hidden';
  S.phone = null;
  await p.reset();
  document.visibilityState = 'visible';
  sets = 0;
  blocked = false;
  view = { enabled: false, port: 20080, listening: false, error: '', suggest_port: 0, addresses: [], networks: [], devices: [] };
  Object.assign(server.answer, {
    'PUT /api/phone': (body) => {
      Object.assign(view, body);
      if (view.enabled) Object.assign(view, { listening: true, error: '', suggest_port: 0, addresses: [LAN] });
      else { Object.assign(view, { listening: false, addresses: [] }); delete view.pairing; }
      return answer();
    },
    'POST /api/phone/pairing': (body) => {
      if (body.renew) blocked = false;
      if (body.open === false) delete view.pairing;
      else if (view.enabled && (body.renew || (!blocked && !(view.pairing && Date.parse(view.pairing.expires_at) > now)))) give();
      return answer();
    },
  });
  await show(next(0, ON), next(1));
  onPhone(answer());
  await settle();
});

const open = async () => { openPane({ kind: 'phone' }); await settle(); };
const on = async (more = {}) => { Object.assign(view, { enabled: true, listening: true, addresses: [LAN], ...more }); onPhone(answer()); await open(); };
const toggle = () => one('.switch');
const digits = () => text('.qr-digits');
const picture = () => one('.qr-code').querySelector('path').getAttribute('d');

test('a page of the manager: its own title and no arrow; another entry goes there', async () => {
  await on();
  assert.deepEqual([paneAt(), host.getAttribute('aria-label'), host.querySelector('.pane-back').hidden, host.querySelector('h2').textContent], [{ kind: 'phone', id: null, page: '' }, '手机访问', true, '手机访问']);
  openPane({ id: 0 }); // an instance instead
  assert.deepEqual([paneAt().kind, host.hidden], ['inst', false]);
  await open();
  await key(host, 'Escape');
  assert.equal(host.hidden, true);
  S.list = null; // the list of the instances could not be read: this page does not need it
  await open();
  await tell();
  assert.equal(paneAt().kind, 'phone');
});

test('off: the switch and what it is for; on: the codes at once', async () => {
  await open();
  assert.deepEqual([toggle().getAttribute('aria-checked'), text('.phone-what'), all('.qr').length, asked()], ['false', T.phone.off, 0, []]);
  await click(toggle());
  assert.deepEqual(server.sent[0], ['PUT', '/api/phone', { enabled: true }]);
  assert.deepEqual([toggle().getAttribute('aria-checked'), text('.phone-what'), asked(), digits(), text('.qr-address')], ['true', undefined, ['{"open":true}'], '482 711', '192.168.1.20:20080']);
  assert.equal(one('.qr-code').querySelector('svg').getAttribute('aria-label'), '192.168.1.20:20080 的二维码');
  assert.equal(picture(), qrPath(qr('http://192.168.1.20:20080/#p=secret1')));
  await click(toggle());
  assert.deepEqual([toggle().getAttribute('aria-checked'), all('.qr').length], ['false', 0]);
  await click(toggle());
  assert.equal(digits(), '482 712', 'switched on again: at once, too');
  server.refuse['PUT /api/phone'] = '保存手机访问的设置失败';
  await click(toggle());
  assert.match(said(), /保存手机访问的设置失败/);
  assert.deepEqual([toggle().getAttribute('aria-checked'), isOff(toggle())], ['true', false]);
});

test('the page says every 20 seconds that it is open, counts down, and has the next code when one runs out', async () => {
  await on();
  assert.deepEqual([asked().length, text('.qr-left')], [1, '2:00 后失效']);
  await seconds(19);
  assert.deepEqual([asked().length, text('.qr-left'), one('.qr-left u').style.transform], [1, '1:41 后失效', 'scaleX(0.842)']);
  await seconds(1);
  assert.equal(asked().length, 2);
  await seconds(99);
  assert.deepEqual([digits(), text('.qr-left')], ['482 711', '0:01 后失效']);
  await seconds(1);
  assert.deepEqual([digits(), text('.qr-left')], ['482 712', '2:00 后失效']);
});

test('used by a phone, or refused: the next code at once', async () => {
  await on();
  delete view.pairing;
  await tell({ devices: [{ id: 'a', name: '小米 14', last_seen: at(0), control: true }] });
  assert.deepEqual([asked().length, digits(), text('.device b')], [2, '482 712', '小米 14']);
});

test('five wrong tries: no code comes by itself, only by the button', async () => {
  await on();
  blocked = true;
  delete view.pairing;
  await tell();
  assert.deepEqual([asked().length, all('.qr').length, text('.notice b'), text('span', one('.notice-text'))], [2, 0, T.phone.spent, T.phone.spentNote]);
  await seconds(3);
  assert.equal(asked().length, 2, 'it does not ask again and again');
  await seconds(20);
  assert.deepEqual([asked().length, all('.qr').length], [3, 0], 'but the page is still open');
  p.pass(1000);
  await click(button(T.phone.renew));
  assert.deepEqual([asked().at(-1), digits(), all('.notice').length], ['{"renew":true}', '482 712', 0]);
});

test('closed: no codes any more; one after the other, whatever is slow', async () => {
  await on();
  closePane();
  await settle();
  assert.equal(asked().at(-1), '{"open":false}');
  await open();
  assert.deepEqual([asked().at(-1), digits()], ['{"open":true}', '482 712']);
  // the answer to "closed" takes a while, and the page is opened again meanwhile
  const quick = server.answer['POST /api/phone/pairing'];
  let release;
  server.answer['POST /api/phone/pairing'] = (body) => new Promise((r) => { release = () => r(quick(body)); });
  closePane();
  await settle();
  await open();
  assert.equal(asked().at(-1), '{"open":false}');
  server.answer['POST /api/phone/pairing'] = quick;
  release();
  await settle();
  assert.deepEqual([asked().at(-1), digits()], ['{"open":true}', '482 713']);
  closePane();
  await settle();
  const n = asked().length;
  await seconds(60);
  assert.equal(asked().length, n, 'nothing runs on');
  assert.equal(every.filter((x) => x?.ms === 1000).length, 0);
});

test('the timer runs only while a code can be seen, and writes only the time', async () => {
  const beats = () => every.filter((x) => x?.ms === 1000).length;
  await open();
  assert.equal(beats(), 0, 'off');
  await click(toggle());
  assert.equal(beats(), 1);
  await tell({ devices: PHONES() });
  assert.equal(beats(), 1, 'never two');
  const wrote = [];
  const { setAttribute, removeAttribute, insertBefore } = p.Element.prototype;
  Object.assign(p.Element.prototype, { setAttribute(k, v) { wrote.push(k); setAttribute.call(this, k, v); }, removeAttribute(k) { wrote.push(k); removeAttribute.call(this, k); }, insertBefore(...a) { wrote.push('insert'); insertBefore.apply(this, a); } });
  await seconds(45); // the page tells the server twice meanwhile and hears nothing new
  Object.assign(p.Element.prototype, { setAttribute, removeAttribute, insertBefore });
  assert.deepEqual([wrote, asked().length, text('.qr-left')], [[], 3, '1:15 后失效']);
  await tell({ listening: false, addresses: [], error: 'offline' });
  assert.equal(beats(), 0, 'offline');
  await tell({ listening: true, addresses: [LAN], error: '' });
  document.visibilityState = 'hidden';
  p.fire(document, 'visibilitychange');
  assert.equal(beats(), 0, 'behind a hidden window');
  document.visibilityState = 'visible';
  p.fire(document, 'visibilitychange');
  assert.equal(beats(), 1);
  closePane();
  assert.equal(beats(), 0, 'closed');
});

test('a code that has run out is not shown while the back end does not answer', async () => {
  await on();
  server.refuse['POST /api/phone/pairing'] = 'x';
  await seconds(121);
  assert.deepEqual([picture(), digits().trim(), one('.qr').getAttribute('aria-busy')], ['', '', 'true']);
});

test('the server hears that the page is gone whenever it knew of it, and only then', async () => {
  await open();
  closePane();
  await settle();
  assert.deepEqual(asked(), [], 'it was off all the time');
  await on();
  await click(toggle()); // off again, by then the page is known
  closePane();
  await settle();
  assert.deepEqual(asked(), ['{"open":true}', '{"open":false}']);
});

test('nobody sees the window: it stops saying so, and starts at once when it is back', async () => {
  await on();
  document.visibilityState = 'hidden';
  await seconds(50);
  assert.equal(asked().length, 1);
  document.visibilityState = 'visible';
  p.fire(document, 'visibilitychange');
  await settle();
  assert.equal(asked().length, 2);
  dispatch('pagehide');
  await settle();
  assert.equal(asked().at(-1), '{"open":false}');
});
const dispatch = (kind) => p.fire(document.body, kind);

test('the back end does not answer: not asked every second', async () => {
  server.refuse['POST /api/phone/pairing'] = 'x';
  await on();
  await seconds(4);
  assert.deepEqual([asked().length, one('.qr').getAttribute('aria-busy'), said()], [1, 'true', '']);
  server.refuse = {};
  await seconds(1);
  assert.deepEqual([asked().length, digits()], [2, '482 711']);
});

test('several network cards: the one the phone is in can be chosen, and the choice stays', async () => {
  await on();
  assert.equal(all('.choice').length, 0);
  await tell({ addresses: [LAN, WIRE] });
  const net = () => one('.choice');
  assert.deepEqual(net().querySelectorAll('option').filter((x) => x.value).map((x) => x.children.map((y) => y.textContent)), [['Wi-Fi', '192.168.1.20:20080'], ['以太网', '10.0.0.8:20080']]);
  net().value = WIRE.url;
  p.fire(net(), 'change');
  await settle();
  assert.deepEqual([text('.qr-address'), picture()], ['10.0.0.8:20080', qrPath(qr('http://10.0.0.8:20080/#p=secret1'))]);
  closePane();
  await open();
  assert.equal(text('.qr-address'), '10.0.0.8:20080');
  await tell({ addresses: [LAN] }); // that card is gone
  assert.deepEqual([all('.choice').length, text('.qr-address')], [0, '192.168.1.20:20080']);
});

test('the port is taken: another one is in the field, and what was typed stays', async () => {
  Object.assign(view, { enabled: true, error: 'port_in_use', suggest_port: 20081 });
  await tell();
  await open();
  const field = () => one('.phone-port input');
  assert.deepEqual([text('.notice b'), text('span', one('.notice-text')), field().value, all('.qr').length], ['无法开启手机访问', '端口 20080 已被其他程序占用。请使用其他端口，或关闭该程序。', '20081', 0]);
  await tell({ suggest_port: 20082 });
  assert.equal(field().value, '20082');
  await type(field(), '80');
  await tell({ suggest_port: 20083 });
  assert.equal(field().value, '80');
  const submit = async () => { p.fire(one('.phone-port'), 'submit'); await settle(); };
  await submit();
  assert.deepEqual([text('.phone-port .tip'), field().getAttribute('aria-invalid'), p.focused() === field(), server.sent.some(([m]) => m === 'PUT')], ['请输入 1024–65535', 'true', true, false]);
  await type(field(), '30000');
  assert.equal(text('.phone-port .tip'), undefined);
  await submit();
  assert.deepEqual(server.sent.filter(([m]) => m === 'PUT'), [['PUT', '/api/phone', { port: 30000 }]]);
  assert.deepEqual([all('.phone-port').length, digits()], [0, '482 711'], 'and the codes at once');
});

test('only some addresses have the port: the others can be used', async () => {
  await on({ addresses: [WIRE], error: 'port_in_use', suggest_port: 0 });
  assert.deepEqual([text('.notice b'), one('.phone-port input').value, text('.qr-address')], ['部分网络无法连接', '', '10.0.0.8:20080']);
});

test('offline says so and comes back by itself', async () => {
  await on({ listening: false, addresses: [], error: 'offline' });
  assert.deepEqual([text('.notice b'), text('span', one('.notice-text')), all('.qr').length, all('.phone-port').length], ['电脑未连接网络', T.phone.lanNote, 0, 0]);
  await tell({ error: '' });
  assert.deepEqual([text('.notice b'), text('span', one('.notice-text')), one('.notice').classList.contains('is-idle')], ['正在开启', undefined, true]);
  await tell({ listening: true, addresses: [LAN] });
  assert.deepEqual([all('.notice').length, digits()], [0, '482 711']);
});

const HOME = { id: '00c0ffee00c0ffee', name: 'Home-5G', adapter: 'Wi-Fi', state: 'public' };
const notices = () => all('.notice').map((x) => [text('b', x), all('button', x).map((b) => b.textContent)]);
const network = () => { // what the server does with a choice
  server.answer['POST /api/phone/network'] = ({ allow }) => {
    Object.assign(view, { networks: [{ ...HOME, state: allow ? 'allowed' : 'public' }], listening: allow, addresses: allow ? [LAN] : [], error: allow ? '' : 'public_network' });
    if (!allow) delete view.pairing;
    return answer();
  };
};
test('a public network: why it is not used, allowed after one question, and taken back', async () => {
  network();
  await on({ listening: false, addresses: [], error: 'public_network', networks: [HOME] });
  assert.deepEqual([notices(), text('span', one('.notice-text')), one('.notice').classList.contains('is-err'), all('.qr').length],
    [[['手机无法通过「Home-5G」连接', ['允许此网络']]], T.phone.netPublic, true, 0]);
  const allow = () => button('允许此网络', one('.notice'));
  allow().focus();
  await click(allow());
  assert.deepEqual([text('.ask p'), notices(), p.focused().textContent, posts()], [T.phone.netAsk, [], '取消', []]);
  await tell({ port: 20081 }); // news meanwhile: the question stays
  assert.equal(p.focused().textContent, '取消');
  await key(p.focused(), 'Escape');
  assert.deepEqual([all('.ask').length, host.hidden, p.focused() === allow()], [0, false, true], 'Escape closes only the question');
  await click(allow());
  p.fire(button('允许此网络', one('.ask')), 'click'); // the second click of a double click
  await settle();
  assert.deepEqual(posts(), []);
  await click(button('允许此网络', one('.ask')));
  assert.deepEqual([posts()[0], notices(), digits(), all('.ask').length], [['/api/phone/network', { id: HOME.id, allow: true }], [['已允许「Home-5G」', ['不再允许']]], '482 711', 0]);
  await click(button('不再允许'));
  assert.deepEqual([posts().filter(([x]) => x.endsWith('/network')).at(-1)[1], notices()[0][0], receipt().title, all('.qr').length], [{ id: HOME.id, allow: false }, '手机无法通过「Home-5G」连接', '已不再允许「Home-5G」', 0]);
  receipt().acts[0].run();
  await settle();
  assert.equal(notices()[0][0], '已允许「Home-5G」');
});

test('the computer has left the network meanwhile: said, and what is so is read again', async () => {
  await on({ listening: false, addresses: [], error: 'public_network', networks: [HOME] });
  await click(button('允许此网络'));
  server.refuse['POST /api/phone/network'] = { status: 404, code: 'not_found', message: '电脑已不在这个网络中' };
  view.networks = [];
  view.error = 'offline';
  server.answer['GET /api/phone'] = () => answer();
  await click(button('允许此网络', one('.ask')));
  assert.match(said(), /电脑已不在这个网络中/);
  assert.deepEqual([all('.ask').length, notices()], [0, [['电脑未连接网络', []]]]);
});

test('the network goes while it is asked about: the question goes too and does not come back', async () => {
  await on({ listening: false, addresses: [], error: 'public_network', networks: [HOME] });
  await click(button('允许此网络'));
  await tell({ networks: [], error: 'offline' });
  assert.deepEqual([all('.ask').length, p.focused() === host], [0, true]);
  await tell({ networks: [HOME], error: 'public_network' });
  assert.deepEqual([all('.ask').length, notices().length], [0, 1]);
});

test('one network card can be used and another not: both are seen', async () => {
  await on({ addresses: [WIRE], networks: [HOME] });
  assert.deepEqual([notices(), one('.notice').classList.contains('is-warn'), text('.qr-address')], [[['手机无法通过「Home-5G」连接', ['允许此网络']]], true, '10.0.0.8:20080']);
  await tell({ networks: [{ id: '', name: '', adapter: '以太网', state: 'unknown' }, { ...HOME, id: '' }] });
  assert.deepEqual([notices(), all('.notice-text').map((x) => text('span', x))], [[['手机无法通过「以太网」连接', []], ['手机无法通过「Home-5G」连接', []]], [T.phone.netUnknown, T.phone.netFixed]], 'without an id there is nothing to click');
  await click(toggle());
  assert.deepEqual(notices(), [], 'off: nothing to say about networks');
});

test('the kind of the network is not known, or it is behind a virtual adapter: one box', async () => {
  await on({ listening: false, addresses: [], error: 'network_unknown', networks: [{ id: '', name: '', adapter: 'Wi-Fi', state: 'unknown' }] });
  assert.deepEqual(notices(), [['手机无法通过「Wi-Fi」连接', []]]);
  await tell({ error: 'virtual_adapter', networks: [] });
  assert.deepEqual([notices(), text('span', one('.notice-text'))], [[['无法确认当前网络', []]], T.phone.virtNote]);
});

const PHONES = () => [{ id: 'a', name: '小米 14', last_seen: at(-86400000), control: true, using: 0 }, { id: 'b', name: 'iPhone', last_seen: at(-60000), control: false }];
test('the phones: what each may do, where it is, and taking it out with a way back', async () => {
  await on({ devices: PHONES() });
  const row = (k) => all('.device')[k];
  const allowed = (k) => row(k).querySelectorAll('button').find((x) => x.getAttribute('aria-checked') === 'true').textContent;
  assert.deepEqual([text('small', row(0)), one('small', row(0)).classList.contains('is-live'), allowed(0), allowed(1)], ['正在使用「实例 0」', true, '可操作', '仅查看']);
  assert.equal(one('.radios', row(0)).getAttribute('aria-label'), '「小米 14」的权限');
  server.answer['PATCH /api/phone/devices/b'] = (body) => { view.devices[1].control = body.control; return answer(); };
  await click(button('可操作', row(1)));
  assert.deepEqual([server.sent.at(-1), allowed(1)], [['PATCH', '/api/phone/devices/b', { control: true }], '可操作']);
  server.refuse['PATCH /api/phone/devices/b'] = '写不进去';
  await click(button('仅查看', row(1)));
  assert.match(said(), /写不进去/);
  assert.equal(allowed(1), '可操作', 'what is so');
  const kept = row(1);
  await tell({ devices: [...PHONES().map((x) => ({ ...x, using: undefined })), { id: 'c', name: 'Pixel', last_seen: at(0), control: true }] });
  assert.equal(row(1) === kept, true, 'the rows stay the same elements');
  assert.equal(all('.is-live').length, 0);

  const gone = view.devices[0];
  server.answer['DELETE /api/phone/devices/a'] = () => { view.devices = view.devices.slice(1); return answer(); };
  server.answer['POST /api/phone/devices/a/restore'] = () => { view.devices.push(gone); return answer(); };
  const x = button('移除「小米 14」');
  x.focus();
  await click(x);
  assert.deepEqual([all('.device').length, receipt().title, p.focused() === host], [2, '已移除「小米 14」', true]);
  receipt().acts[0].run();
  await settle();
  assert.equal(all('.device').length, 3);
});

test('a double click on ✕ takes out one phone, not the next one that moves there', async () => {
  await on({ devices: ['a', 'b', 'c'].map((id) => ({ id, name: id, last_seen: at(0), control: true })) });
  for (const id of ['a', 'b', 'c']) server.answer['DELETE /api/phone/devices/' + id] = () => { view.devices = view.devices.filter((x) => x.id !== id); return answer(); };
  const left = () => all('.device').map((x) => text('b', x)).join('');
  const x = () => button('移除「' + left()[0] + '」');
  await click(x());
  assert.equal(left(), 'bc');
  p.pass(300);
  p.fire(x(), 'click'); // where the first one was
  await settle();
  assert.equal(left(), 'bc');
  p.pass(200);
  p.fire(x(), 'click'); // half a second later it is meant
  await settle();
  assert.equal(left(), 'c');
});

test('撤销 of a removal goes before the server forgets the phone, also under the pointer', async () => {
  await on({ devices: PHONES() });
  server.answer['DELETE /api/phone/devices/a'] = () => { view.devices = view.devices.slice(1); return answer(); };
  await click(button('移除「小米 14」'));
  const shown = [];
  for (let k = 0; k < 12; k++) { now += 1000; holdReceipts(); shown.push(!!receipt()); }
  assert.deepEqual([shown.slice(0, 8), shown.slice(8)], [Array(8).fill(true), Array(4).fill(false)]);
});

test('a double click on an answer about a network is not the next answer', async () => {
  network();
  await on({ listening: false, addresses: [], error: 'public_network', networks: [HOME] });
  const again = async (words, from) => { p.pass(200); p.fire(button(words, from), 'click'); await settle(); };
  const sent = () => posts().filter(([x]) => x.endsWith('/network')).length;
  await click(button('允许此网络'));
  await click(button('取消', one('.ask')));
  await again('允许此网络');
  assert.equal(all('.ask').length, 0);
  await click(button('允许此网络'));
  await click(button('允许此网络', one('.ask')));
  await again('不再允许');
  assert.deepEqual([sent(), notices()[0][0]], [1, '已允许「Home-5G」']);
  await click(button('不再允许'));
  await again('允许此网络');
  assert.deepEqual([sent(), all('.ask').length], [2, 0]);
});

test('copying gives the address without the secret; 打开 leads to the firewall', async () => {
  await on();
  let copied = '';
  Object.defineProperty(globalThis, 'navigator', { configurable: true, value: { clipboard: { writeText: async (x) => { copied = x; } } } });
  await click(button('复制网址'));
  assert.deepEqual([copied, receipt().title], ['http://192.168.1.20:20080', '已复制']);
  await click(one('.is-fold'));
  await click(button('打开'));
  assert.deepEqual([posts().at(-1), said().includes(T.phone.fwOpen)], [['/api/open', { what: 'firewall' }], true]);
});

test('only the same network: no way in from elsewhere is offered', async () => {
  await on();
  assert.match(text('.tip'), /^手机和电脑需要连接同一网络。/);
  for (const error of ['', 'public_network', 'network_unknown', 'virtual_adapter', 'offline']) {
    await tell(error ? { error, listening: false, addresses: [], networks: error === 'public_network' ? [{ ...HOME, id: '' }] : [] } : {});
    assert.doesNotMatch(host.textContent, /组网|远程|公网|VPN|Tailscale/i);
    assert.deepEqual([all('.is-entry[data-page]').length, host.querySelectorAll('a').length], [0, 0]);
  }
  assert.deepEqual(Object.keys(p.PAGES).filter((x) => x.startsWith('phone')), ['phone']);
});

// ---- the remote access module: what is there once the user has imported one
const AWAY = { version: '0.1.0', enabled: true, state: 'ready', public: false, can_public: false, public_idle: false };
const MESH = { name: 'mesh', url: 'http://100.101.102.103:20080', via: 'mesh' };
const NET = { name: 'public', url: 'https://pc.example.ts.net', via: 'public' };
const switches = () => all('.switch').map((x) => [x.getAttribute('aria-label'), x.getAttribute('aria-checked')]);
const flip = (name) => click(all('.switch').find((x) => x.getAttribute('aria-label') === name));
const patches = () => server.sent.filter(([method, path]) => method === 'PATCH' && path === '/api/phone/remote').map(([, , body]) => body);
const notes = () => all('.notice').map((x) => x.querySelector('.notice-text').children.filter((c) => !c.hidden && c.className !== 'notice-acts').map((c) => c.textContent));

test('a module that was imported: its switch, and gone with it', async () => {
  server.answer['PATCH /api/phone/remote'] = (body) => { Object.assign(view.remote, body, body.enabled && { state: 'starting' }); return answer(); };
  await on({ remote: { ...AWAY, enabled: false, state: 'off' } });
  assert.deepEqual(switches(), [[T.phone.sw, 'true'], [T.phone.awaySw, 'false']]);
  await flip(T.phone.awaySw);
  assert.deepEqual([patches(), notes()], [[{ enabled: true }], [[T.phone.awayWait]]]);
  for (const [state, want] of [[{ state: 'failed', reason: 'setup' }, [T.phone.awayBad, T.phone.awayWhy.setup]], [{ state: 'failed', reason: 'new' }, [T.phone.awayBad, T.phone.awayWhy['']]],
    [{ state: 'ready', reason: 'no_public' }, [T.phone.awayWhy.no_public]], [{ state: 'changed', enabled: false }, [T.phone.awayChanged, T.phone.awayAgain]]]) {
    await tell({ remote: { ...AWAY, ...state } });
    assert.deepEqual(notes(), [want]);
  }
  delete view.remote;
  await tell();
  assert.doesNotMatch(host.textContent, /远程|公网/);
});

test('the internet: offered when the module allows it, and only after a question', async () => {
  server.answer['PATCH /api/phone/remote'] = (body) => { Object.assign(view.remote, body); return answer(); };
  await on({ remote: { ...AWAY } });
  assert.equal(switches().length, 2);
  await tell({ remote: { ...AWAY, can_public: true } });
  await flip(T.phone.openSw);
  assert.deepEqual([patches(), text('p', one('.ask'))], [[], T.phone.openAsk]);
  p.pass?.(1000);
  await click(button(T.act.cancel));
  assert.deepEqual([patches(), switches().at(-1)], [[], [T.phone.openSw, 'false']]);
  await flip(T.phone.openSw);
  p.pass?.(1000);
  await click(button(T.phone.openYes));
  assert.deepEqual([patches(), switches().at(-1)], [[{ public: true }], [T.phone.openSw, 'true']]);
  await flip(T.phone.openSw); // off without a question
  assert.deepEqual(patches().at(-1), { public: false });
  await tell({ remote: { ...AWAY, can_public: true, public_idle: true } });
  assert.match(host.textContent, new RegExp(T.phone.openIdle));
});

test('the QR code of a way through the module: no digits, and no advice about the same network', async () => {
  await on({ addresses: [LAN, MESH, NET], remote: { ...AWAY, public: true, can_public: true } });
  assert.deepEqual([digits(), all('.is-fold').length], ['482 711', 1]);
  const before = picture();
  const list = one('.choice');
  list.value = NET.url;
  list.onchange?.();
  p.fire(list, 'change');
  await settle();
  assert.deepEqual([text('.qr-address'), all('.qr-digits').length, all('.is-fold').length, text('dt'), picture() === before], ['pc.example.ts.net', 0, 0, T.phone.awayHow, false]);
  assert.doesNotMatch(all('.tip').map((x) => x.textContent).join(), /同一网络中/);
});

test('a phone that came through the module can only view: there is nothing to choose', async () => {
  await on({ remote: { ...AWAY }, devices: [{ id: 'f', name: 'Pixel', last_seen: at(-60000), control: false, via: 'public' }] });
  assert.match(text('small', one('.device')), /^公网 · /);
  assert.equal(all('.radios').length, 0);
});

test('a phone from elsewhere asks: the number both show, 允许查看 beside it, and its time', () => {
  S.phone = { ...view, enabled: true, confirm: { id: 'c1', number: '07', name: 'Pixel', via: 'public', expires_at: at(60000) }, devices: [] };
  const said = [];
  const [x] = collect({ answerFar: (...a) => said.push(a) });
  assert.deepEqual([x.level, x.k, x.title, x.word, x.brief, x.acts.map((a) => a.text)], [LEVEL.now, 'ask', '有手机请求通过公网连接', '07', '核对数字 07', ['允许查看', '拒绝']]);
  for (const a of x.acts) a.run();
  assert.deepEqual(said, [['c1', true], ['c1', false]]);
  now += 60000;
  assert.deepEqual(collect({}), []);
});

// ---- the status line
test('a phone that asks: the digits and 拒绝, before everything but what is wrong; it ends with its time', () => {
  S.phone = { ...view, enabled: true, request: { id: 'r1', code: '482716', expires_at: at(60000) }, devices: [] };
  const asks = [];
  const [x] = collect({ refusePhone: (id) => asks.push(id) });
  assert.deepEqual([x.level, x.k, x.icon, x.title, x.word, x.brief, x.text], [LEVEL.now, 'ask', 'phone', '有手机请求连接', '482 716', '配对码 482 716', '如果是你的手机，请在手机上输入此配对码']);
  assert.equal(x.acts[0].text, '拒绝');
  x.acts[0].run();
  assert.deepEqual(asks, ['r1']);
  now += 60000;
  assert.deepEqual(collect({}), []);
});

test('a phone at an instance: which one, and 断开连接; last of all', () => {
  S.phone = { ...view, enabled: true, devices: PHONES() };
  const cut = [];
  const list = collect({ cutPhone: (id) => cut.push(id) });
  assert.deepEqual(list.map((x) => [x.level, x.title, x.word, x.text, x.acts[0].text]), [[LEVEL.link, '手机正在使用', '实例 0', '手机和电脑操作的是同一台实例', '断开连接']]);
  list[0].acts[0].run();
  assert.deepEqual(cut, ['a']);
});

test('when a phone was seen', () => {
  const today = new Date(2026, 11, 23, 14, 0);
  const seen = (...a) => seenText(new Date(...a).toISOString(), today);
  assert.deepEqual([seen(2026, 11, 23, 9, 5), seen(2026, 11, 22, 23, 12), seen(2026, 11, 3, 0, 7), seen(2025, 11, 3, 8, 0), seenText('')], ['09:05', '昨天 23:12', '12月3日 00:07', '2025年12月3日 08:00', '']);
});

// ---- the QR code, read back the way a camera does it: the format, the mask, the bytes in their order, the check bytes
const MASKED = [(i, j) => (i + j) % 2, (i) => i % 2, (_, j) => j % 3, (i, j) => (i + j) % 3, (i, j) => (Math.floor(i / 2) + Math.floor(j / 3)) % 2,
  (i, j) => ((i * j) % 2) + ((i * j) % 3), (i, j) => (((i * j) % 2) + ((i * j) % 3)) % 2, (i, j) => (((i + j) % 2) + ((i * j) % 3)) % 2]; // i: row, j: column; dark where 0
const FORMATS = [0x5412, 0x5125, 0x5e7c, 0x5b4b, 0x45f9, 0x40ce, 0x4f97, 0x4aa0]; // level M, the table of the standard
const TABLE = [[16, 10, 1], [28, 16, 1], [44, 26, 1], [32, 18, 2], [43, 24, 2], [27, 16, 4]]; // data, check bytes, blocks
const EXP = [1];
for (let i = 1; i < 255; i++) EXP.push((EXP[i - 1] * 2) ^ (EXP[i - 1] > 127 ? 0x11d : 0));
const mul = (a, b) => (a && b ? EXP[(EXP.indexOf(a) + EXP.indexOf(b)) % 255] : 0);

function read({ size, dark }) {
  const version = (size - 17) / 4;
  const bit = (row, col) => Number(dark(col, row));
  let one1 = 0;
  let two = 0;
  for (const c of [0, 1, 2, 3, 4, 5, 7, 8]) one1 = one1 * 2 + bit(8, c);
  for (const r of [7, 5, 4, 3, 2, 1, 0]) one1 = one1 * 2 + bit(r, 8);
  for (let r = size - 1; r > size - 8; r--) two = two * 2 + bit(r, 8);
  for (let c = size - 8; c < size; c++) two = two * 2 + bit(8, c);
  assert.equal(one1, two, 'both copies of the format');
  const mask = FORMATS.indexOf(one1);
  assert.ok(mask >= 0, 'level M');
  assert.equal(bit(size - 8, 8), 1);
  const reserved = (r, c) => (r < 9 && c < 9) || (r < 9 && c >= size - 8) || (r >= size - 8 && c < 9) || r === 6 || c === 6
    || (version > 1 && Math.abs(r - (size - 7)) <= 2 && Math.abs(c - (size - 7)) <= 2);
  const bits = [];
  let up = true;
  for (let col = size - 1; col > 0; col -= 2, up = !up) {
    if (col === 6) col--;
    for (let k = 0; k < size; k++) for (const c of [col, col - 1]) {
      const r = up ? size - 1 - k : k;
      if (!reserved(r, c)) bits.push(bit(r, c) ^ Number(MASKED[mask](r, c) === 0));
    }
  }
  const [data, check, blocks] = TABLE[version - 1];
  const words = Array.from({ length: (data + check) * blocks }, (_, i) => parseInt(bits.slice(i * 8, i * 8 + 8).join(''), 2));
  const out = [];
  for (let b = 0; b < blocks; b++) {
    const block = [...Array.from({ length: data }, (_, i) => words[i * blocks + b]), ...Array.from({ length: check }, (_, i) => words[data * blocks + i * blocks + b])];
    for (let i = 0; i < check; i++) assert.equal(block.reduce((sum, x) => mul(sum, EXP[i]) ^ x, 0), 0, `block ${b}, syndrome ${i}`);
    out.push(...block.slice(0, data));
  }
  const all1 = out.map((x) => x.toString(2).padStart(8, '0')).join('');
  assert.equal(all1.slice(0, 4), '0100', 'bytes');
  const length = parseInt(all1.slice(4, 12), 2);
  return { mask, text: new TextDecoder().decode(Uint8Array.from({ length }, (_, i) => parseInt(all1.slice(12 + i * 8, 20 + i * 8), 2))) };
}

test('the QR code can be read back, in every version and with every mask', () => {
  const masks = new Set();
  for (let n = 0; n <= 106; n++) {
    const words = Array.from({ length: n }, (_, k) => String.fromCharCode(33 + ((k * 7 + n * 13) % 90))).join('');
    const it = qr(words);
    const back = read(it);
    assert.equal(back.text, words);
    masks.add(back.mask);
    assert.equal(it.size, 17 + 4 * (1 + [14, 26, 42, 62, 84, 106].findIndex((most) => n <= most)), 'the smallest that takes it');
  }
  assert.equal(masks.size, 8);
  assert.equal(read(qr('手机')).text, '手机');
  assert.throws(() => qr('x'.repeat(107)), RangeError);
});

test('its path has a rectangle for every run', () => {
  const rows = ['110', '011', '101'];
  assert.equal(qrPath({ size: 3, dark: (x, y) => rows[y]?.[x] === '1' }), 'M0 0h2v1H0zM1 1h2v1H1zM0 2h1v1H0zM2 2h1v1H2z');
});

test('restore the clock', () => { Date.now = realNow; });
