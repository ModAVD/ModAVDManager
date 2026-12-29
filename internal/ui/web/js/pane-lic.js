// 许可协议: the license of Google's files, before they are downloaded. The source is chosen first, because the license is read from
// it: what the user agrees to is the text that this source serves, and the server compares its hash with what it gets when it
// downloads (license_sha256). 同意并下载 can be clicked only while that text is on the page.

import { T } from './copy.js';
import { h, btn, setText } from './dom.js';
import { api } from './api.js';
import { activeJob, startJob, storeStatus, sending, frameRuntimes, fetchFrames } from './diagnostics.js';
import { SDK_SIZE } from './panels.js';
import { line, choice, toggle, notice, meter, showIn } from './pane-parts.js';
import { roaming } from './pane-bits.js';
import { shortBytes } from './format.js';

const SOURCES = [['auto', T.lic.auto], ['googledownloads_cn', T.lic.cn], ['tencent', T.lic.tx], ['google', 'Google'], ['custom', T.lic.own]];
const splitURLs = (text) => text.split(',').map((x) => x.trim()).filter(Boolean);

function licenseURL(source, urls) {
  const q = new URLSearchParams({ source });
  for (const u of urls) q.append('mirror_urls', u);
  return `/api/components/license?${q}`;
}

export const lic = {
  title: T.page.lic,
  open(ctx) {
    if (ctx.field?.frames) return vendorTerms(ctx, ctx.field.frames);
    const { signal } = ctx;
    const { files = 'next', named = false, playStore = false, pick: another = false } = ctx.field || {};
    let source = 'auto';
    let shown = null; // {sig, sha}: the text on the page, read from that source
    let seq = 0;
    let posting = false;

    const select = choice(T.lic.src, (value) => { source = value; load(); });
    const urls = h('input', { class: 'input is-mono', 'aria-label': T.lic.url, placeholder: 'https://', spellcheck: 'false', autocomplete: 'off' });
    const many = h('p', { class: 'tip', text: T.lic.many });
    const own = h('div', { class: 'own-source', hidden: true }, urls, many);
    const wait = h('p', { class: 'lic-wait', role: 'status' });
    const bar = meter();
    const bad = notice();
    const from = h('p', { class: 'lic-from' });
    const text = h('pre', { class: 'lic', tabindex: '0', role: 'region', 'aria-label': T.lic.text });
    // only the Android 14 files leave out the store: the image of the new engine comes with it
    let shop = playStore;
    const shopFlag = files === 'next' ? null : toggle(T.lic.shop, (on) => { shop = on; shopFlag.set(on); });
    const shopLine = shopFlag && line(T.lic.shop, shopFlag.el);

    const pick = () => {
      const list = source === 'custom' ? splitURLs(urls.value) : [];
      return { source, urls: list, sig: `${source}|${list.join(',')}` };
    };
    const lock = (on) => { posting = on; select.el.disabled = urls.disabled = on; };
    // what is in the place of the text: 'wait' (an address is missing), 'read' (on its way), 'bad', or the text itself
    const stage = (what) => {
      wait.hidden = what !== 'wait';
      showIn(bar.el, what === 'read');
      if (what !== 'bad') bad.set(null);
      showIn(text, what === 'text');
      from.hidden = what !== 'text';
    };
    const fail = (title, message) => bad.set({ tone: 'err', title, text: message, acts: [{ text: T.act.retry, run: () => { shown = null; load(); } }] });

    async function load() {
      const p = pick();
      own.hidden = p.source !== 'custom';
      if (shown?.sig === p.sig) return;
      const n = ++seq;
      shown = null;
      agree.disabled = true;
      if (p.source === 'custom' && !p.urls.length) {
        setText(wait, T.lic.wait);
        stage('wait');
        return;
      }
      stage('read');
      bar.set(roaming(p.source === 'auto' || p.source === 'custom' ? T.lic.ingAuto : T.lic.ing(SOURCES.find(([id]) => id === p.source)[1])));
      try {
        const v = await api.get(licenseURL(p.source, p.urls), { signal });
        if (n !== seq) return; // another choice was made meanwhile
        if (!v.license || !v.license_sha256) throw new Error('');
        setText(text, v.license);
        text.scrollTop = 0;
        setText(from, v.license_source ? T.lic.from(v.license_source) : '');
        stage('text');
        shown = { sig: p.sig, sha: v.license_sha256 };
        agree.disabled = false;
      } catch (e) {
        if (n !== seq || signal.aborted) return;
        stage('bad');
        fail(T.lic.bad, [e.message, e.advice || T.lic.badNote].filter(Boolean).join('\n'));
      }
    }

    const agree = btn('btn btn-primary', T.lic.yes, async () => {
      const p = pick();
      if (!shown || shown.sig !== p.sig) return void load(); // the choice changed after the text was read
      bad.set(null);
      // an import of the store's files holds the same lock: the server would answer busy
      if (activeJob('playstore-import') || sending()) return void bad.set({ tone: 'err', title: T.lic.refused, text: T.comp.wait });
      agree.disabled = true;
      lock(true);
      const body = { source: p.source, mirror_urls: p.urls };
      const fetchBody = { accept_license: true, ...body, license_sha256: shown.sha };
      if (files === 'next' || named) fetchBody.engine = files;
      try {
        await api.put('/api/components/source', body);
        if (files !== 'next' && shop && !storeStatus()?.ready) fetchBody.play_store = true;
        await startJob(api.post('/api/components/fetch', fetchBody));
        if (!signal.aborted) ctx.back(); // 组件 shows how far it is
      } catch (e) {
        if (signal.aborted) return;
        agree.disabled = false;
        lock(false);
        fail(T.lic.refused, [e.message, e.advice].filter(Boolean).join('\n'));
      }
    }, { disabled: true });
    const refuse = btn('btn btn-secondary', T.lic.no, ctx.back);

    urls.addEventListener('change', () => { if (!posting) load(); });
    urls.addEventListener('keydown', (e) => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); load(); } });

    const show = () => select.set([{ options: SOURCES }], source);
    show();
    lock(true);
    stage('read');
    bar.set(roaming(T.lic.ingAuto));
    // a source that cannot be reached shows its error here, and another one can be chosen
    api.get('/api/components/source', { signal }).catch(() => ({})).then((saved) => {
      if (signal.aborted) return;
      source = SOURCES.some(([id]) => id === saved.source) ? saved.source : 'auto';
      urls.value = (saved.mirror_urls || []).join(',');
      show();
      lock(false);
      if (another) select.el.focus({ preventScroll: true });
      load();
    });

    return {
      body: [line(T.lic.src, select.el).el, own, shopLine?.el, wait, bar.el, bad.el, from, text],
      foot: h('footer', { class: 'pane-foot' }, h('span', { text: SDK_SIZE[files] }), refuse, agree),
      update() {
        shopFlag?.set(shop);
        if (shopLine) shopLine.el.hidden = !!storeStatus()?.ready;
      },
      close() { seq++; },
    };
  },
};

// The terms of a runtime of 补帧 (id). There is one source, the vendor; the server checks the text against the one it knows.
function vendorTerms(ctx, id) {
  const { signal } = ctx;
  const rt = frameRuntimes().find((x) => x.id === id);
  let sha = '';
  const bar = meter();
  const bad = notice();
  const from = h('p', { class: 'lic-from', hidden: true });
  const text = h('pre', { class: 'lic', tabindex: '0', role: 'region', 'aria-label': T.lic.text, hidden: true });
  const fail = (title, e) => bad.set({ tone: 'err', title, text: [e.message, e.advice || T.lic.vendor].filter(Boolean).join('\n'), acts: [{ text: T.act.retry, run: () => void load() }] });

  async function load() {
    sha = '';
    agree.disabled = true;
    bad.set(null);
    showIn(bar.el, true);
    showIn(text, false);
    from.hidden = true;
    bar.set(roaming(T.lic.ingAuto));
    try {
      const v = await api.get(`/api/components/framegen-license?${new URLSearchParams({ id })}`, { signal });
      if (!v.license || !v.license_sha256) throw new Error('');
      setText(text, v.license);
      setText(from, T.lic.from(rt?.name || id));
      showIn(text, true);
      text.scrollTop = 0;
      from.hidden = false;
      sha = v.license_sha256;
      agree.disabled = false;
    } catch (e) {
      if (!signal.aborted) fail(T.lic.bad, e);
    } finally { showIn(bar.el, false); }
  }

  const agree = btn('btn btn-primary', T.lic.yes, async () => {
    if (!sha) return;
    agree.disabled = true;
    bad.set(null);
    try {
      await fetchFrames(id, sha);
      if (!signal.aborted) ctx.back(); // 组件 shows how far it is
    } catch (e) {
      if (signal.aborted) return;
      agree.disabled = false;
      fail(T.lic.refused, e);
    }
  }, { disabled: true });
  void load();
  return {
    body: [bar.el, bad.el, from, text],
    foot: h('footer', { class: 'pane-foot' }, h('span', { text: rt ? shortBytes(rt.download_bytes) : '' }), btn('btn btn-secondary', T.lic.no, ctx.back), agree),
    update() {},
  };
}
