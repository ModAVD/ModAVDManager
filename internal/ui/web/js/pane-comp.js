// 组件: whether this computer can start instances (GET /api/check), what to do when it cannot, and the files for it. What keeps
// it from starting is on top; what is fine is folded away.

import { T } from './copy.js';
import { h, icon, btn, attr, setText, keyed } from './dom.js';
import { comma, enumComma, stop, gap, lang } from './i18n.js';
import { S, update, hostCan, canFetchComponents, ksuOffered } from './store.js';
import { api } from './api.js';
import { fmtBytes, shortBytes } from './format.js';
import { bootGateHint } from './bootgate.js';
import { requiredComponents, hasNextEngine, partName } from './images.js';
import { runCheck, openComponentFetch, openFrameFetch, SDK_SIZE } from './panels.js';
import { activeJob, latestJob, loadDiagnostics, storeStatus, ksuStatus, importPlayStore, importKernelSU, fetchKernelSU, frameRuntimes, removeFrames, sending, refusalOf, forgetRefusal } from './diagnostics.js';
import { whyTask, isFull, inRoot } from './receipts.js';
import { section, question, taskRow, notice, showIn, showUsage } from './pane-parts.js';
import { foldRow, rows, roaming, rootTask } from './pane-bits.js';
import { toast, toastError } from './ui.js';
import { phoneSupported, importModule, removeModule } from './phone.js';

// The Android 14 files are for the instances that have it. Where the new engine runs (Windows) an empty list, or one with only
// new instances, shows that they are not needed; a host without it has only Android 14 instances.
export function showClassicOptions(list) {
  if (!hasNextEngine(list)) return true;
  return !Array.isArray(list?.instances) || list.instances.some((x) => x?.engine !== 'next');
}

const itemName = (it) => T.comp.item[it.id] || it.title;
// what a passed check found, in short; all of it is the hover text
function found(it) {
  const reason = it.reason || '';
  switch (it.id) {
    case 'acceleration': return T.comp.can;
    case 'components': return T.comp.full;
    // 可用显卡：NVIDIA GeForce RTX 3060（独立显卡，Vulkan 1.3.277）
    case 'vulkan': return reason.replace(/^[^:：]*[:：]\s*/, '').replace(/\s*[（(][^（()）]*Vulkan [\d.]+[)）]/g, '');
    case 'disk': {
      const m = /([A-Za-z]):.*?([\d.]+) GB/.exec(reason);
      return m ? T.comp.left(m[1].toUpperCase(), Number(m[2])) : reason;
    }
    default: return reason;
  }
}

// What the page says about a check: {virt, missing (names), wrong (the items that did not pass and need words of their own),
// passed, fetch: the missing files can be downloaded here}
function readCheck(c) {
  const items = c.items || [];
  const need = requiredComponents(c);
  const canFetch = c.system_image?.choice === false || (c.engine_checks || []).some((e) => e.kind === 'next') || !(c.engine_checks || []).length;
  const fetch = canFetchComponents() && canFetch && need.some((x) => !x.installed && ['platform-tools', 'system-image'].includes(x.id));
  // the steps are for Windows; elsewhere the check's own words say what to do
  const virt = hostCan('windows_features', !!c.homepage_supported) && items.some((x) => x.ok === false && x.blocking && x.cause === 'no_virtualization');
  const wrong = items.filter((x) => x.ok !== true && !(virt && x.cause === 'no_virtualization') && !(fetch && x.id === 'components'));
  return { need, fetch, virt, wrong, passed: items.filter((x) => x.ok === true), missing: need.filter((x) => !x.installed && x.id !== 'emulator').map(partName) };
}

export const comp = {
  title: T.page.comp,
  open(ctx) {
    const { signal } = ctx;
    const verdict = notice();
    const checking = taskRow();

    // ---- hardware virtualization is off: what to do
    const how = section(T.comp.how, h('ol', { class: 'ways' },
      h('li', null, h('span', { text: T.comp.way1 }), btn('btn btn-secondary btn-sm', T.act.open, async () => {
        try {
          await api.post('/api/open', { what: 'windows-features' });
          toast({ title: T.comp.opened });
        } catch (e) { toastError(e); }
      })),
      h('li', null, h('span', { text: T.comp.way2 }))), h('p', { class: 'tip', text: T.comp.bios }));

    // ---- required files are missing: the license, then the download
    const fetching = taskRow();
    const fetchBad = notice();
    const get = btn('btn btn-primary is-wide is-lead', [icon('download'), T.act.getComp], () => openComponentFetch(), { 'data-page': 'lic' });
    const getTip = h('p', { class: 'tip is-mid' });
    const getBox = section('', fetching.el, fetchBad.el, get, getTip);

    // ---- the checks and the required files
    const wrongBox = h('div');
    const wrong = new Map();
    const passRows = rows();
    const pass = foldRow('', passRows.el);
    const needRows = rows();
    const need = foldRow(T.comp.need, needRows.el);
    const lists = section('', wrongBox, pass.el, need.el);

    // ---- optional files
    const optBad = notice();
    const own = rows();
    const shop = fileRow({ name: T.page.play, kind: 'playstore-import', status: storeStatus, accept: '.zip,.apk,.der', send: importPlayStore,
      get: () => openComponentFetch({ playStore: true }), canGet: () => !hasNextEngine(S.list), about: (st) => [T.comp.pack(st.archive || 'x86_64-34_r14.zip')] });
    const ksu = fileRow({ name: T.page.ksu, kind: 'ksu-import', status: ksuStatus, accept: '.ko,.apk,.zip,*/*', send: importKernelSU,
      get: () => fetchKernelSU().catch(toastError), canGet: () => true, why: (st) => (st?.download_available ? '' : T.comp.unreleased),
      about: (st) => (st.ready ? [{ official: T.comp.official, trusted: T.comp.trusted }[st.lkm_verification]] : [st.kernel_version && T.comp.kernel(st.kernel_version)]) });
    const frames = { fsr: frameRow('fsr'), xess: frameRow('xess'), dlss: frameRow('dlss') };
    const mod = moduleRow();
    const optional = section(T.comp.opt, optBad.el, own.el, shop.el, ksu.el, ...Object.values(frames).map((x) => x.el), mod.el);
    const goals = { playStore: shop, ksu, ...frames };
    let goal = null; // the row to go to, as soon as it is there

    const junk = junkBox(signal);

    const again = btn('btn btn-secondary is-wide', [icon('refresh'), h('span', { text: T.comp.again })], () => { if (again.getAttribute('aria-disabled') !== 'true') runCheck(true); });
    const end = h('section', { class: 'sec is-end' }, again);

    loadDiagnostics().catch(() => {});
    if (!S.check && !S.checking) runCheck(false);

    function go() {
      const row = goal && goals[goal];
      if (!row || row.el.hidden) return;
      goal = null;
      row.focus();
    }

    return {
      body: [section('', verdict.el, checking.el), how, getBox, lists, optional, junk.el, end],
      update() {
        const c = S.check;
        const job = activeJob('components');
        const x = c && readCheck(c);
        checking.set(S.checking ? { title: T.comp.checking, progress: roaming() } : null);
        verdict.set(S.checking ? null : S.checkError ? { tone: 'err', title: T.comp.bad, text: [S.checkError.message, S.checkError.advice].filter(Boolean).join('\n') } : x && verdictOf(c, x));
        attr(again, 'aria-disabled', S.checking || job ? 'true' : null);

        how.hidden = !x?.virt;

        const last = job ? null : latestJob('components');
        const failed = last?.state === 'failed' && x?.fetch ? last : null;
        getBox.hidden = !job && !x?.fetch;
        fetching.set(job ? rootTask(job) : null);
        // both lead to the license: nothing is downloaded that was not agreed to
        fetchBad.set(failed ? { tone: 'err', title: T.strip.getBad, text: whyTask(failed).text,
          acts: [{ text: T.strip.getOn, run: () => openComponentFetch() }, { text: T.comp.mirror, run: () => openComponentFetch({ pick: true }) }, isFull(failed) && inRoot(failed) && showUsage].filter(Boolean) } : null);
        showIn(get, !job && !failed);
        getTip.hidden = !!job || !!failed;
        setText(getTip, T.comp.get(SDK_SIZE[hasNextEngine(S.list) ? 'next' : 'classic']));

        lists.hidden = !x || !(x.wrong.length || x.passed.length || x.need.length);
        if (x) {
          keyed(wrongBox, wrong, x.wrong, (it) => it.id, () => notice(), (n, it) => n.set({ tone: it.ok === false ? (it.blocking ? 'err' : 'warn') : 'idle', title: itemName(it),
            text: [it.reason, !(x.fetch && it.id === 'new-instance') && it.advice].filter(Boolean).join('\n') }));
          pass.shown(x.passed.length > 0);
          pass.set('', x.passed.length === (c.items || []).length ? T.comp.pass(x.passed.length) : T.comp.rest(x.passed.length));
          passRows.set(x.passed.map((it) => ({ key: it.id, name: itemName(it), value: found(it), title: it.reason })));
          need.shown(x.need.length > 0);
          need.set(`${x.need.filter((p) => p.installed).length} / ${x.need.length}`);
          // only Android 14 instances: what is missing is for new ones, nothing is wrong
          const later = (c.items || []).some((it) => it.id === 'new-instance' && it.ok === false && !it.blocking) && (c.items || []).some((it) => it.id === 'components' && it.ok === true);
          needRows.set(x.need.map((p) => ({ key: p.id, name: partName(p), title: p.name, value: [p.version, p.build].filter(Boolean).join(' · '), ok: p.installed,
            note: p.id === 'classic-system-image' && !p.installed ? T.gate.image : '',
            ...(!p.installed && (job && ['system-image', 'platform-tools'].includes(p.id) ? { tag: T.comp.getting, tone: 'warn' } : later ? { tag: T.comp.later } : { tag: T.comp.no, tone: 'err' })) })));
        }

        const classic = S.loadError || showClassicOptions(S.list);
        optBad.set(S.componentsError ? { tone: 'err', title: T.comp.optBad, text: [S.componentsError.message, S.componentsError.advice].filter(Boolean).join('\n') } : null);
        const extra = (S.components?.components || []).filter((p) => p.optional && p.id !== 'play-store' && p.id !== 'kernelsu');
        // InstallerX is of use where an instance has it, not by being in the package. An Android 14 instance does not say
        // which installer it has, and one that is starting does not know yet: with one of those there is no number to give.
        const insts = S.list?.instances || [];
        const told = insts.length > 0 && insts.every((inst) => ['installerx', 'stock'].includes(inst.installer?.actual));
        const users = insts.filter((inst) => inst.installer?.actual === 'installerx').length;
        const inUse = { value: !told ? '' : users ? T.comp.used(users) : T.comp.unused, ok: false };
        own.set(extra.map((p) => ({ key: p.id, name: T.comp.own[p.id]?.[0] || p.name || p.id, note: T.comp.own[p.id]?.[1], value: [p.version, p.build].filter(Boolean).join(' · '), ok: p.installed, ...(!p.installed ? { tag: T.val.no } : p.id === 'installer' && inUse) })));
        shop.set(!!classic && !!S.components?.play_store);
        ksu.set(!!classic && ksuOffered());
        for (const id of Object.keys(frames)) frames[id].set(frameRuntimes().find((x) => x.id === id));
        mod.set(phoneSupported());
        optional.hidden = optBad.el.hidden && !extra.length && shop.el.hidden && ksu.el.hidden && mod.el.hidden && !frameRuntimes().length;
        junk.set();
        go();
      },
      // playStore, ksu, fsr, xess, dlss: the row with these files
      show(field) { goal = field; go(); },
      escape: () => Object.values(frames).some((x) => x.escape()) || mod.escape() || junk.escape(),
    };
  },
};

function verdictOf(c, x) {
  if (c.ready) return { tone: 'ok', title: T.comp.ok };
  const manual = x.missing.length > 0 && !x.fetch && (S.list?.manual_sdk_advice || (c.engine_checks || []).filter((g) => !g.ready && g.missing?.length).map(bootGateHint)[0]);
  const others = x.wrong.filter((it) => it.blocking && it.ok === false && it.id !== 'components').map((it) => T.comp.failed(itemName(it)));
  const why = [x.missing.length > 0 && T.comp.missing(x.missing.join(enumComma())), x.virt && T.strip.noVirt, ...others].filter(Boolean).join(lang() === 'en' ? stop() + gap() : comma());
  return { tone: 'err', title: T.comp.cant, text: manual ? why + stop() + gap() + manual.replace(/[。.]?$/, stop()) : why };
}

// The files of the Play Store or of KernelSU: chosen from this computer, or downloaded.
//   status(), GET /api/components' part of it; send(files), import them; get(), download them, where canGet(); why(status), why that
//   cannot be done now; about(status), what to know about the files
function fileRow({ name, kind, status, accept, send, get, canGet, why = () => '', about }) {
  const busy = (b) => b.getAttribute('aria-disabled') === 'true';
  const input = h('input', { type: 'file', multiple: true, accept, hidden: true, tabindex: '-1', 'aria-hidden': 'true' });
  input.addEventListener('change', () => {
    const files = [...input.files];
    input.value = '';
    send(files).catch(() => {}); // why is in refusalOf
  });
  const file = btn('btn btn-secondary btn-sm', T.comp.file, () => { if (!busy(file)) input.click(); });
  const down = btn('btn btn-secondary btn-sm', T.comp.down, () => { if (!busy(down)) get(); });
  const version = h('span', { class: 'line-value' });
  const tick = h('span', { class: 'fact-end' }, icon('check'));
  const note = h('small', { text: T.comp.a14 });
  const line = h('div', { class: 'line' }, h('span', { class: 'line-name' }, h('span', { text: name }), note), version, tick, file, down);
  const task = taskRow();
  const bad = notice();
  const tips = h('div');
  const list = rows();
  const files = foldRow(T.comp.files, tips, list.el);
  const el = h('div', { class: 'file-row' }, line, task.el, bad.el, files.el, input);
  let said = null;
  return {
    el,
    focus() {
      const to = [file, down].find((b) => !b.hidden && !busy(b)) || files.head;
      el.scrollIntoView({ block: 'nearest' });
      to.focus({ preventScroll: true });
    },
    set(shown) {
      showIn(el, shown);
      if (!shown) return;
      const st = status();
      const job = activeJob(kind);
      const up = sending();
      const last = job ? null : latestJob(kind);
      const refused = refusalOf(kind); // before it became a task
      const taken = !!(up || activeJob('components') || activeJob('playstore-import') || activeJob('ksu-import') || activeJob('framegen-fetch'));
      setText(version, st?.ready ? st.version : '');
      version.hidden = !st?.ready || !st.version;
      tick.hidden = !st?.ready;
      showIn(file, !st?.ready);
      showIn(down, !st?.ready && canGet());
      attr(file, 'aria-disabled', taken ? 'true' : null);
      attr(down, 'aria-disabled', taken || why(st) ? 'true' : null);
      attr(down, 'title', why(st) || null);
      task.set(job ? rootTask(job) : up?.kind === kind ? { title: T.comp.sending(up.n, fmtBytes(up.bytes)), progress: roaming() } : null);
      const failed = st?.ready || job || up ? null : refused ? { title: T.strip.bad, text: [refused.message, refused.advice].filter(Boolean).join('\n'), close: () => forgetRefusal(kind) }
        : last?.state === 'failed' ? { title: T.strip.bad, text: whyTask(last).text } : null;
      bad.set(failed && { tone: 'err', ...failed });
      const words = st ? about(st).filter(Boolean) : [];
      if (said !== words.join('\n')) {
        said = words.join('\n');
        tips.replaceChildren(...words.map((text) => h('p', { class: 'tip', text })));
      }
      list.set((st?.files || []).map((f) => ({ key: f.name, name: f.name, href: f.download_url, value: f.size ? fmtBytes(f.size) : '', ok: f.present })));
      files.shown(!!st && (words.length > 0 || !!st.files?.length));
    },
  };
}

// A runtime of 补帧: downloaded from its vendor once its terms are agreed to (pane-lic.js), and removed here.
function frameRow(id) {
  let error = null;
  let asking = false; // 卸载 was clicked
  let busy = false;
  let title = '';
  const off = (b) => b.getAttribute('aria-disabled') === 'true';
  const down = btn('btn btn-secondary btn-sm', T.comp.down, () => { if (!off(down)) openFrameFetch(id); }, { 'data-page': 'lic' });
  const out = btn('btn btn-secondary btn-sm', T.play.remove, () => { if (off(out)) return; asking = true; error = null; update(); });
  const name = h('span');
  const from = h('small');
  const version = h('span', { class: 'line-value' });
  const tick = h('span', { class: 'fact-end' }, icon('check'));
  const line = h('div', { class: 'line' }, h('span', { class: 'line-name' }, name, h('small', { text: T.comp.frames[id] }), from), version, tick, down, out);
  const leave = () => { asking = false; update(); };
  const ask = question(() => { if (!busy) leave(); }, async () => {
    if (busy) return;
    busy = true;
    update();
    try {
      await removeFrames(id);
      toast({ icon: 'trash', title: T.comp.framesGone(title) });
    } catch (e) { error = e; }
    busy = asking = false;
    update();
  });
  const task = taskRow();
  const bad = notice();
  const el = h('div', { class: 'file-row' }, line, ask.el, task.el, bad.el);
  return {
    el,
    focus() {
      el.scrollIntoView({ block: 'nearest' });
      if (!down.hidden) down.focus({ preventScroll: true });
    },
    escape() {
      if (!asking) return false;
      if (!busy) leave();
      return true;
    },
    set(rt) {
      showIn(el, !!rt);
      if (!rt) return;
      title = rt.name;
      const job = activeJob('framegen-fetch');
      const last = job ? null : latestJob('framegen-fetch');
      const taken = job || sending() || ['components', 'playstore-import', 'ksu-import'].some(activeJob) ? 'true' : null;
      setText(name, rt.name);
      setText(from, T.comp.framesFrom(fmtBytes(rt.download_bytes)));
      from.hidden = rt.ready;
      setText(version, rt.version);
      version.hidden = tick.hidden = !rt.ready;
      showIn(down, !rt.ready);
      showIn(out, rt.ready);
      attr(down, 'aria-disabled', taken);
      attr(out, 'aria-disabled', taken || busy ? 'true' : null);
      ask.set(asking && rt.ready ? { text: T.comp.framesDrop(rt.name), yes: T.play.remove, bad: true, disabled: busy } : null);
      task.set(job?.target === id ? rootTask(job) : null);
      const failed = !rt.ready && last?.target === id && last.state === 'failed';
      bad.set(error ? { tone: 'err', title: T.strip.bad, text: [error.message, error.advice].filter(Boolean).join('\n'), close: () => { error = null; update(); } }
        : failed ? { tone: 'err', title: T.strip.getBad, text: whyTask(last).text } : null);
    },
  };
}

// The remote access module: a program the user has built. There is no download, only where the source is.
function moduleRow() {
  let picked = null; // the file that was chosen, until the user has said that it is their own
  let leaving = false; // 移除 was clicked
  let busy = false;
  let error = null;
  const input = h('input', { type: 'file', accept: '.exe', hidden: true, tabindex: '-1', 'aria-hidden': 'true' });
  input.addEventListener('change', () => {
    [picked = null] = input.files;
    input.value = '';
    leaving = false;
    error = null;
    update();
  });
  const src = btn('btn btn-secondary btn-sm', T.comp.modSrc, () => api.post('/api/open', { what: 'module-source' }).catch(toastError));
  const file = btn('btn btn-secondary btn-sm', T.comp.file, () => { if (!busy) input.click(); });
  const out = btn('btn btn-secondary btn-sm', T.comp.modOut, () => { if (busy) return; leaving = true; picked = error = null; update(); });
  const version = h('span', { class: 'line-value' });
  const tick = h('span', { class: 'fact-end' }, icon('check'));
  const line = h('div', { class: 'line' }, h('span', { class: 'line-name' }, h('span', { text: T.comp.mod }), h('small', { text: T.comp.modNote })), version, tick, src, file, out);
  const cancel = () => { picked = null; leaving = false; update(); };
  const run = async (job, done) => {
    if (busy) return;
    busy = true;
    update();
    try { await job(); toast(done); } catch (e) { error = e; }
    busy = leaving = false;
    picked = null;
    update();
  };
  const ask = question(() => { if (!busy) cancel(); }, () => void (leaving ? run(removeModule, { title: T.comp.modGone, icon: 'trash' })
    : run(() => importModule(picked), { title: T.comp.modIn, text: T.comp.modNow })));
  const bad = notice();
  const el = h('div', { class: 'file-row' }, line, ask.el, bad.el, input);
  return {
    el,
    escape() {
      if (!picked && !leaving) return false;
      if (!busy) cancel();
      return true;
    },
    set(shown) {
      showIn(el, shown);
      if (!shown) return;
      const now = S.phone.remote;
      const usable = !!now && now.state !== 'changed';
      setText(version, usable ? now.version : '');
      version.hidden = tick.hidden = !usable;
      showIn(src, !usable);
      showIn(file, !usable);
      showIn(out, !!now);
      for (const b of [file, out]) attr(b, 'aria-disabled', busy ? 'true' : null);
      ask.set(leaving ? { text: T.comp.modAskOut, yes: T.comp.modOut, bad: true, disabled: busy } : picked ? { text: T.comp.modAsk, yes: T.comp.modYes, disabled: busy } : null);
      bad.set(error ? { tone: 'err', title: T.strip.bad, text: [error.message, error.advice].filter(Boolean).join('\n'), close: () => { error = null; update(); } }
        : now?.state === 'changed' ? { tone: 'warn', title: T.phone.awayChanged, text: '' } : null);
    },
  };
}

// What the 0.51 preview left behind, listed by the server only when no instance needs it any more. Deleted is what the user has
// seen in the question, not what a later answer lists.
function junkBox(signal) {
  let found = null; // {items, bytes}
  let asked = null;
  let working = false;
  let error = null;
  const nameOf = (x) => T.comp.junkName(x.items.some((it) => it.id !== 'play-store'), x.items.some((it) => it.id === 'play-store'));
  const name = h('span');
  const note = h('small');
  const clean = btn('btn btn-secondary btn-sm', T.comp.clean, () => { if (!found?.items.length) return; asked = found; error = null; update(); });
  const line = h('div', { class: 'line' }, h('span', { class: 'line-name' }, name, note), clean);
  const leave = () => { asked = null; update(); requestAnimationFrame(() => clean.focus({ preventScroll: true })); };
  const ask = question(() => { if (!working) leave(); }, () => void prune());
  const bad = notice();
  const el = section(T.comp.junk, line, ask.el, bad.el);

  async function read() {
    found = null; // never offer an old list after an error
    const x = await api.get('/api/components/legacy', { signal });
    found = x && !x.blocked && x.items?.length ? { items: x.items, bytes: x.bytes || 0 } : null;
  }
  async function prune() {
    if (working || !asked) return;
    working = true;
    update();
    try {
      const r = await api.post('/api/components/prune-legacy', { ids: asked.items.map((it) => it.id) });
      if (r?.removed?.length) toast({ title: T.comp.cleaned(shortBytes(r.removed_bytes || 0)) }); // else somebody else has
    } catch (e) {
      error = e;
    }
    // even after an error some of it can be gone: the next try starts with a new list and a new question
    await read().catch(() => {});
    working = false;
    asked = null;
    update();
  }
  read().then(update, () => {});

  return {
    el,
    escape() {
      if (!asked) return false;
      if (!working) leave();
      return true;
    },
    set() {
      showIn(el, !!found || !!asked || !!error);
      line.hidden = !!asked || !found;
      if (found) {
        setText(name, nameOf(found));
        setText(note, T.comp.junkNote(shortBytes(found.bytes)));
      }
      ask.set(asked ? { text: T.comp.junkAsk(nameOf(asked)), yes: working ? T.comp.cleaning : T.comp.clean, bad: true, disabled: working } : null);
      bad.set(error ? { tone: 'err', title: error.details?.failed_component ? T.comp.uncleaned : T.strip.bad, text: [error.message, error.advice].filter(Boolean).join('\n'), close: () => { error = null; update(); } } : null);
    },
  };
}
