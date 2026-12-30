// 设置 of the manager: its update and where that comes from, the colour, the language and the like, what takes up the disk. Light and
// dark are in the top bar.

import { T } from './copy.js';
import { h, icon, btn, ibtn, attr, setText, keyed } from './dom.js';
import { lang, localeView, setPreference, comma } from './i18n.js';
import { S, update, instance, hostCan } from './store.js';
import { api } from './api.js';
import { carryOver } from './carry.js';
import { fmtBytes, shortBytes, label } from './format.js';
import { DEFAULT, PRESETS, GRID, byId, ofHex } from './palette.js';
import { paint, currentColor, chip, onPaint } from './paint.js';
import { updateNow, updateBusy, updateByHand, checkUpdate, installUpdate, sourceNow, setSource, channelNow, setChannel, setKey, setUpdateAddress, addressError } from './update.js';
import { section, line, toggle, radios, choice, question, taskRow, notice, meter, showIn } from './pane-parts.js';
import { foldRow, link, roaming, rootTask } from './pane-bits.js';
import { toast, toastError } from './ui.js';
import * as A from './actions.js';

const HOME = 'https://github.com/ModAVD/ModAVD';
const inPageLang = (path) => `https://modavd.github.io/${lang() === 'en' ? 'en/' : ''}${path}`;

export const manager = {
  title: T.page.set,
  open(ctx) {
    const parts = [updatePart(), colorPart(), generalPart(ctx), usagePart(ctx), aboutPart()];
    const [upd,,, usage] = parts;
    if (!updateByHand()) void checkUpdate(); // once, whenever the page is opened
    return {
      body: parts.map((x) => x.el),
      update() { for (const x of parts) x.set?.(); },
      show(field) {
        if (field === 'usage') void usage.count();
        else if (field === 'update') upd.focus();
      },
      escape: () => upd.escape(),
      close() { for (const x of parts) x.close?.(); },
    };
  },
};

// ---- 更新
function updatePart() {
  let asked = null; // the running instances the question is about: the ones the user agrees to have shut down
  const state = notice();
  const task = taskRow();
  const go = btn('btn btn-primary is-wide is-lead', [icon('download'), T.upd.title], () => start());
  const ask = question(() => leave(), () => {
    const list = asked;
    leave();
    void installUpdate(list);
  });
  const warning = h('p', { class: 'tip', hidden: true });

  const source = radios(T.upd.src, [['github', 'GitHub'], ['mirrorchyan', T.upd.mirror]], (value) => { if (updateBusy()) update(); else void setSource(value); });
  const key = h('input', { type: 'password', class: 'input is-mono', autocomplete: 'off', spellcheck: 'false', maxlength: '256' });
  const save = btn('btn btn-secondary', T.act.save, () => void keep());
  const typing = h('div', { class: 'field-row' }, key, save);
  const tail = h('span', { class: 'line-value is-mono' });
  const clear = btn('btn btn-secondary btn-sm', T.act.clear, async () => {
    if (updateBusy()) return;
    if (!await setKey('')) return;
    toast({ title: T.upd.cleared });
    key.focus({ preventScroll: true });
  });
  const keyName = h('span');
  const kept = h('div', { class: 'line' }, h('span', { class: 'line-name' }, keyName), tail, clear);
  const bad = h('p', { class: 'tip is-bad', role: 'alert', hidden: true });
  const channel = radios(T.upd.channel, Object.entries(T.upd.channels), (value) => { if (updateBusy()) update(); else void setChannel(value); });
  const channelNote = h('p', { class: 'tip' });
  const channelBad = h('p', { class: 'tip is-bad', role: 'alert', hidden: true });
  const proxy = updateAddress('proxy', {
    name: T.upd.proxy, placeholder: '127.0.0.1:7890', save: T.upd.proxySave, note: T.upd.proxyNote,
  });
  const mirror = updateAddress('github_mirror', {
    name: T.upd.githubMirror, placeholder: 'https://mirror.example/', save: T.upd.mirrorSave, note: T.upd.mirrorNote,
  });
  const from = line(T.upd.src, source.el).el;
  const el = section(T.upd.title, state.el, task.el, go, ask.el, warning, from, kept, typing, bad,
    line(T.upd.channel, channel.el).el, channelNote, channelBad, proxy.el, mirror.el);
  const own = [...el.children].slice(2); // all but the title and what the page says about it
  let now = {};
  let was = '';

  function start() {
    if (updateBusy()) return;
    const running = (S.list?.instances || []).filter((x) => x.running).map((x) => x.index);
    if (!running.length) return void installUpdate(running);
    asked = running;
    update();
  }
  function leave() {
    asked = null;
    update();
  }
  async function keep() {
    const value = key.value.trim();
    if (!value || updateBusy()) return;
    if (!await setKey(value)) return;
    key.value = '';
    update();
    toast({ title: T.save.ok });
  }
  key.addEventListener('input', () => attr(save, 'aria-disabled', key.value.trim() && !updateBusy() ? null : 'true'));
  key.addEventListener('keydown', (e) => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); void keep(); } });
  const again = { text: T.upd.check, run: () => void checkUpdate() };

  return {
    el,
    focus() {
      el.scrollIntoView({ block: 'start' });
      [go, ...state.el.querySelectorAll('button')].find((b) => !b.hidden && !b.closest('[hidden]'))?.focus({ preventScroll: true });
    },
    escape() {
      if (!asked) return false;
      leave();
      return true;
    },
    set() {
      now = updateNow();
      if (asked && !now.can) asked = null;
      const src = sourceNow();
      const cur = now.cur ? T.upd.cur(now.cur) : '';
      const text = (...x) => x.filter(Boolean).join('\n');
      if (updateByHand()) {
        const root = hostCan('update') && S.update;
        state.set({ tone: 'idle', title: root ? T.upd.manualRoot : T.upd.manual, text: root ? text(cur, root.not_updatable_reason, root.advice) : cur });
        for (const x of own) x.hidden = true;
        return;
      }
      const byHand = S.update?.can_install === false; // there may be no package for this computer at all: the server says what is wrong
      const box = {
        check: () => ({ tone: 'idle', title: T.upd.checking, text: cur }),
        leave: () => ({ tone: 'idle', title: T.upd.leave }),
        // the words are for what usually is wrong; a credential the source refused is named by the server
        bad: () => ({ tone: 'err', title: byHand ? T.upd.unchecked : T.upd.bad, text: byHand ? text(now.error.message, now.error.advice) : S.update?.proxy_set ? text(now.error.message, now.error.advice || T.upd.proxyCheck)
          : src.set && now.error.advice ? text(now.error.message, now.error.advice) : src.mirror ? T.upd.badMir : T.upd.badGh, acts: [{ text: T.act.retry, run: () => void checkUpdate() }] }),
        fail: () => ({ tone: 'err', title: T.upd.fail, text: text(now.error.message, now.error.advice, now.cur && T.upd.failNote(now.cur)), more: now.error.output, acts: [{ text: T.act.retry, run: () => (now.can ? start() : void checkUpdate()) }] }),
        min: () => ({ tone: 'warn', title: T.upd.min(now.min), text: text(T.upd.minNote(now.latest), now.advice), acts: [{ text: T.upd.page, run: () => link('', `${HOME}/releases/tag/v${now.min}`).click() }] }),
        has: () => ({ tone: 'ok', title: T.upd.has(now.latest), text: text(now.repair, now.size ? (now.cur ? T.upd.curSize(now.cur, shortBytes(now.size)) : T.upd.size(shortBytes(now.size))) : cur, now.ahead && T.upd.ahead(now.ahead), now.why) }),
        missing: () => ({ tone: 'warn', title: now.repair, text: now.why, acts: [again] }),
        new: () => ({ tone: now.done || now.checked ? 'ok' : 'idle', title: now.done ? T.upd.done(now.done) : now.checked ? T.upd.latest : cur, text: text(!now.done && now.checked && now.cur, now.ahead && T.upd.ahead(now.ahead), now.why), acts: [again] }),
      }[now.is];
      state.set(box && !asked ? box() : null);
      task.set(now.job && now.is === 'run' ? rootTask(now.job, now.latest ? T.upd.to(now.latest) : T.job.update) : now.is === 'start' ? { title: now.latest ? T.upd.to(now.latest) : T.job.update, progress: roaming() } : null);
      // what was downloaded before can be installed without the source
      showIn(go, (now.is === 'has' || now.is === 'bad') && now.can && !asked);
      ask.set(asked ? { text: T.upd.ask(asked.length), yes: T.upd.yes } : null);
      setText(warning, now.warning);
      warning.hidden = !now.warning;

      const busy = updateBusy();
      source.set(src.source);
      for (const b of source.el.children) attr(b, 'aria-disabled', busy ? 'true' : null);
      if (was !== src.source) { // what was typed is for the other one
        if (was) key.value = '';
        was = src.source;
      }
      const secrets = hostCan('update_credentials'); // without them there is one source and nothing to type for it
      from.hidden = !secrets;
      showIn(kept, secrets && src.set);
      showIn(typing, secrets && !src.set);
      setText(keyName, src.mirror ? 'CDK' : 'GitHub token');
      setText(tail, '•••• ' + src.tail);
      attr(key, 'aria-label', src.mirror ? T.upd.cdk : 'GitHub token');
      attr(key, 'placeholder', src.mirror ? 'CDK' : T.upd.token);
      attr(clear, 'aria-disabled', busy ? 'true' : null);
      attr(save, 'aria-disabled', busy || !key.value.trim() ? 'true' : null);
      setText(bad, src.error ? text(src.error.message, src.error.advice) : '');
      bad.hidden = !src.error;
      const chan = channelNow();
      channel.set(chan.channel);
      for (const b of channel.el.children) attr(b, 'aria-disabled', busy ? 'true' : null);
      const note = chan.channel === 'beta' ? T.upd.channelBeta : chan.back && T.upd.channelBack(chan.back);
      setText(channelNote, note || '');
      channelNote.hidden = !note;
      setText(channelBad, chan.error ? text(chan.error.message, chan.error.advice) : '');
      channelBad.hidden = !chan.error;
      proxy.set();
      mirror.set();
    },
  };
}

// Each address is a local draft. The server only reports the mode.
function updateAddress(field, labels) {
  const mirror = field === 'github_mirror';
  const mode = () => mirror ? S.update?.github_mirror_mode || 'auto' : S.update?.proxy_set ? 'custom' : 'auto';
  const modes = { auto: T.upd.addressAuto, custom: mirror ? T.upd.mirrorCustom : T.upd.proxySet, off: T.upd.mirrorOff };
  const address = h('input', { class: 'input is-mono', autocomplete: 'off', spellcheck: 'false', placeholder: labels.placeholder, 'aria-label': labels.name });
  const keep = btn('btn btn-secondary', labels.save, () => void save());
  const reset = btn('btn btn-secondary', T.upd.addressReset, () => void save('auto'));
  const off = mirror && btn('btn btn-secondary', T.upd.mirrorOff, () => void save('off'));
  const bad = h('p', { class: 'tip is-bad', role: 'alert', hidden: true });
  const note = h('p', { class: 'tip' });
  const row = foldRow(labels.name, mirror && h('p', { class: 'tip' }, T.upd.mirrorNotice),
    h('div', { class: 'field-row' }, address, keep), bad, h('div', { class: 'field-row' }, reset, off), note);
  function draft() {
    const value = address.value.trim();
    // Typing the reserved value "off" into the prefix field must not change modes.
    return mirror && !/^https:\/\//i.test(value) ? '' : value;
  }
  async function save(next = 'custom') {
    const value = next === 'custom' ? draft() : next === 'off' ? 'off' : '';
    if (updateBusy() || (next === 'custom' ? !value : next === mode())) return;
    if (!await setUpdateAddress(field, value)) return;
    if (next === 'custom' && address.value.trim() === value) address.value = '';
    set();
    toast({ title: mirror || value ? T.save.ok : T.upd.cleared });
  }
  function set() {
    const busy = updateBusy();
    const error = addressError(field);
    const current = mode();
    row.set(modes[current]);
    showIn(reset, mirror || current !== 'auto');
    attr(reset, 'aria-disabled', busy || current === 'auto' ? 'true' : null);
    if (off) attr(off, 'aria-disabled', busy || current === 'off' ? 'true' : null);
    attr(keep, 'aria-disabled', busy || !draft() ? 'true' : null);
    setText(note, address.value.trim() && updateNow().is === 'check' ? T.upd.addressWait : labels.note);
    setText(bad, error ? [error.message, error.advice].filter(Boolean).join('\n') : '');
    bad.hidden = !error;
  }
  address.addEventListener('input', set);
  address.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.isComposing) {
      e.preventDefault();
      void save();
    }
  });
  return { el: row.el, set };
}

// ---- 颜色: what is picked is on the page at once and saved for this Windows user; nothing to confirm
function colorPart() {
  const now = h('span', { class: 'sec-now' });
  const code = h('input', { class: 'input is-mono', maxlength: '7', spellcheck: 'false', autocomplete: 'off', placeholder: '#2F6FDE', 'aria-label': T.pal.code });
  const all = [];
  const tints = []; // a swatch shows what its colour looks like in the theme that is on
  const show = () => {
    const { id } = currentColor();
    setText(now, T.pal[id] || T.pal.own);
    for (const row of all) {
      const on = row.find((b) => b.dataset.v === id);
      for (const b of row) {
        attr(b, 'aria-checked', b === on);
        b.tabIndex = b === (on || row[0]) ? 0 : -1; // one stop per row for Tab, the arrows go on from there
      }
    }
  };
  const pick = (id) => {
    paint(id);
    show();
    api.put('/api/theme', { color: id === DEFAULT ? '' : id }).catch(toastError);
  };
  const swatches = (colors, name, cls, title) => {
    const row = colors.map((p, i) => {
      const b = btn('', icon('check'), () => { code.value = ''; pick(p.id); }, { role: 'radio', title: name(p, i), 'aria-label': name(p, i), 'data-v': p.id });
      tints.push(() => {
        const { fill, tick } = chip(p);
        b.style.background = fill;
        b.style.color = tick;
      });
      return b;
    });
    all.push(row);
    return h('div', { class: cls, role: 'radiogroup', 'aria-label': title,
      onkeydown: (e) => {
        const step = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key];
        if (!step) return;
        e.preventDefault();
        const next = row[(row.indexOf(document.activeElement) + step + row.length) % row.length];
        next.click();
        next.focus();
      } }, row);
  };
  const strengths = [T.pal.vivid, T.pal.soft, T.pal.plain];
  code.addEventListener('input', () => { const p = ofHex(code.value); if (p) pick(p.id); });
  const canPick = typeof EyeDropper === 'function';
  const dropper = canPick && btn('btn btn-secondary', [icon('drop'), T.pal.pick], async () => {
    let got;
    try { got = await new EyeDropper().open(); } catch { return; } // Escape: nothing picked
    code.value = got.sRGBHex.toUpperCase();
    pick(byId(code.value).id);
  });
  const more = foldRow(T.pal.more, swatches(GRID, (_, i) => strengths[Math.floor(i / 12)](i % 12 + 1), 'swatches more', T.pal.more), h('div', { class: 'field-row' }, code, dropper),
    !canPick && h('p', { class: 'tip', text: T.pal.noPick }));
  const el = section(T.pal.title, swatches(PRESETS, (p) => T.pal[p.id], 'swatches', T.pal.title), more.el);
  el.firstElementChild.append(now);
  show();
  const tint = () => { for (const fn of tints) fn(); };
  tint();
  return { el, close: onPaint(tint) };
}

// ---- 通用
function generalPart({ signal }) {
  const locale = localeView();
  const languages = locale.languages || [];
  const saved = locale.preference || 'auto';
  const names = [{ options: [['auto', T.gen.auto(languages.find((x) => x.code === locale.system)?.name || locale.system)], ...languages.map((x) => [x.code, x.name])] }];
  const language = choice(T.gen.lang, async (value) => {
    language.el.disabled = true;
    try {
      await setPreference(value);
      carryOver();
      location.reload();
    } catch (e) {
      language.el.disabled = false;
      language.set(names, saved);
      toastError(e);
    }
  });
  language.set(names, saved);

  const path = h('span', { class: 'line-value is-mono' });
  const folder = ibtn('folder', T.gen.openRoot, () => { if (folder.getAttribute('aria-disabled') !== 'true') A.openFolder('root'); });

  // the daily count of starts (internal/bootcount): off limits until the saved choice is known
  let stat = null;
  let asking = false;
  const ask = async (request) => {
    asking = true;
    update();
    try { stat = !!(await request()).enabled; } catch (e) { if (!signal.aborted) toastError(e); } finally {
      asking = false;
      update();
    }
  };
  const flag = toggle(T.gen.stat, (on) => void ask(() => api.put('/api/boot-count', { enabled: on })));
  void ask(() => api.get('/api/boot-count', { signal }));

  return {
    el: section(T.gen.title, line(T.gen.lang, language.el).el, h('div', { class: 'line' }, h('span', { class: 'line-name', text: T.gen.root }), path, folder),
      h('div', { class: 'line' }, h('span', { class: 'line-name' }, h('span', { text: T.gen.stat }), h('small', { text: T.gen.statNote })),
        link(T.gen.privacy, inPageLang('guide/privacy')), flag.el)),
    set() {
      const root = S.info?.root?.root || S.list?.root || '';
      setText(path, root);
      attr(path, 'title', root || null);
      attr(folder, 'aria-disabled', root ? null : 'true');
      folder.hidden = !hostCan('open_folders');
      flag.set(stat === true, stat == null || asking);
    },
  };
}

// ---- 存储空间: counted when it is asked for
const PARTS = [['instances_bytes', T.usage.inst], ['components_bytes', T.usage.prog], ['cache_bytes', T.usage.cache], ['logs_bytes', T.usage.log], ['other_bytes', T.usage.other]];

function usagePart({ signal }) {
  let data = null;
  let working = false;
  const see = btn('btn btn-secondary is-wide is-lead', [icon('disk'), T.strip.usage], () => void count());
  const bar = meter();
  const again = ibtn('refresh', T.usage.again, () => void count());
  const total = h('b');
  const free = h('span');
  const fills = PARTS.map((_, i) => h('i', { class: 'use-' + i }));
  const chart = h('div', { class: 'use', role: 'img' }, fills);
  const mark = (i) => h('i', { class: 'use-dot use-' + i });
  const list = h('div');
  const each = new Map();
  const insts = foldRow(T.usage.inst, list);
  insts.head.prepend(mark(0));
  const sizes = PARTS.slice(1).map(() => h('span', { class: 'line-value' }));
  const others = sizes.map((size, i) => h('div', { class: 'line' }, mark(i + 1), h('span', { class: 'line-name', text: PARTS[i + 1][1] }), size));
  const notes = h('p', { class: 'tip' });
  const result = h('div', { hidden: true }, h('div', { class: 'use-total' }, h('span', null, h('small', { text: T.usage.used }), total), free, again), chart, insts.el, others, notes, h('p', { class: 'tip', text: T.usage.tip }));
  const el = section(T.page.disk, see, bar.el, result);
  bar.set(roaming(T.usage.ing));

  async function count() {
    if (working) return;
    working = true;
    data = null;
    update();
    try {
      data = await api.get('/api/usage', { signal });
    } catch (e) { if (!signal.aborted) toastError(e); } finally {
      working = false;
      update();
    }
    if (data && !signal.aborted) requestAnimationFrame(() => el.scrollIntoView({ block: 'nearest' }));
  }

  return {
    el,
    count() {
      el.scrollIntoView({ block: 'nearest' });
      return count();
    },
    set() {
      showIn(see, !working && !data);
      showIn(bar.el, working);
      showIn(result, !!data);
      if (!data) return;
      setText(total, fmtBytes(data.total_bytes));
      const drive = /^([a-z]):/i.exec(S.list?.root || '')?.[1].toUpperCase();
      const gb = Math.round(data.free_bytes / 2 ** 30);
      setText(free, data.free_bytes == null ? '' : drive ? T.comp.left(drive, gb) : T.usage.left(gb));
      PARTS.forEach(([key], i) => { fills[i].style.flexGrow = String(Math.max(data[key], data.total_bytes / 200)); fills[i].hidden = !data[key]; });
      attr(chart, 'aria-label', PARTS.map(([key, name]) => name + ' ' + fmtBytes(data[key])).join(comma()));
      insts.shown(data.instances.length > 0);
      insts.set(fmtBytes(data.instances_bytes));
      sizes.forEach((size, i) => setText(size, fmtBytes(data[PARTS[i + 1][0]])));
      keyed(list, each, [...data.instances].sort((a, b) => b.total_bytes - a.total_bytes), (x) => x.index, () => {
        const r = { name: h('span'), note: h('small'), size: h('span', { class: 'line-value' }) };
        r.el = h('div', { class: 'line' }, h('span', { class: 'line-name' }, r.name, r.note), r.size);
        return r;
      }, (r, x) => {
        setText(r.name, label(instance(x.index) || x));
        setText(r.note, T.usage.parts(fmtBytes(x.data_bytes), fmtBytes(x.overlay_bytes), fmtBytes(x.other_bytes)));
        setText(r.size, fmtBytes(x.total_bytes));
      });
      setText(notes, [data.external_instances && T.storage.total, data.unreadable > 0 && T.usage.unread(data.unreadable), data.skipped_links > 0 && T.usage.links(data.skipped_links)].filter(Boolean).join('\n'));
      notes.hidden = !notes.textContent;
    },
  };
}

function aboutPart() {
  const version = h('span');
  return {
    el: h('section', { class: 'sec about' }, version, link(T.gen.home, HOME)),
    set() { setText(version, T.gen.about(S.info?.version || '').trim()); },
  };
}
