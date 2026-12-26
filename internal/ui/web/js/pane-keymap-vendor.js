// 从其他模拟器导入: a scheme of LDPlayer that is on this computer, or a file. What can be taken over is said before anything is
// changed; the server decides that, key by key. Schemes of MuMu can only be looked at. The whole table, with what can be
// rewritten, is a dialog (keymap-vendor.js).

import { T } from './copy.js';
import * as i18n from './i18n.js';
import { h, icon, btn, attr, setText, keyed } from './dom.js';
import { api } from './api.js';
import { appName } from './apps.js';
import { section, choice, toggle, line, tip, meter, showIn } from './pane-parts.js';
import { progressOf } from './steps.js';
import { state, option, roam, fold, told, attempt, undoing } from './keymap-parts.js';
import { keymapOf, isThere, addedTo, without, download, MAX_FILE } from './keymap.js';
import { filePicker } from './pane-keymap.js';
import { openVendorKeymapImport, rowDecision, macroDiagnostic, controlName, keyName } from './keymap-vendor.js';

const LAYOUT = 'keyboard_layout_required';
const list = (what, signal) => api.get('/api/keymap/vendor-sources?' + new URLSearchParams(what), { signal });

// what a file is called: the app and the size of the screen it was made for (com.example.game_1280x720.kmp)
function schemeName(i, name) {
  const m = /^(.+)_(\d+)x(\d+)\.kmp$/.exec(name);
  return m ? `${appName(i, m[1])} · ${m[2]} × ${m[3]}` : name.replace(/\.(kmp|json)$/, '') || T.vendor.def;
}

export const keymapVendor = {
  title: T.page.vendor,
  open(ctx) {
    const { id: i, signal } = ctx;
    const k = keymapOf(i);
    const isNext = ctx.inst().engine === 'next';
    let sources = null; // null while they are read
    let from = null; // the one that is chosen
    let files = null; // its schemes
    let scheme = '';
    let qwerty = false;
    let found = null; // the preview, with the parameters it was made with
    let looking = false;
    let importing = false;
    let asked = 0;
    let how = '';

    // ---- where from
    const rows = new Map();
    const radios = h('div', { role: 'radiogroup', 'aria-label': T.vendor.from });
    const stops = roam(radios);
    const reading = meter();
    const noSource = tip();
    const sourceBad = tip('is-bad');
    const again = btn('btn btn-secondary btn-sm km-again', T.vendor.again, () => { if (sources) void readSources(); });
    const picker = filePicker('.json,.cfg,.kmp', (file) => void attempt(() => takeFile(file), (e) => sourceBad.set(e.message)));
    const pick = btn('btn btn-secondary km-wide', [icon('file'), T.vendor.file], () => picker.click());
    const fileTip = tip();
    const where = section(T.vendor.from, radios, reading.el, noSource.el, sourceBad.el, pick, fileTip.el, picker);
    where.firstElementChild.append(again);
    where.firstElementChild.classList.add('km-head');
    reading.set({ ...progressOf(''), text: T.vendor.reading });

    // ---- which one, and what can be taken over
    const which = choice(T.vendor.which, (v) => { scheme = v; void look(); });
    const noScheme = tip();
    const whichBox = section(T.vendor.which, which.el, noScheme.el);
    whichBox.classList.add('km-which');
    const result = state();
    const wait = meter();
    wait.set({ ...progressOf(''), text: T.vendor.looking });
    const bad = tip('is-bad');
    const us = toggle(T.vendor.qwerty, (on) => { qwerty = on; void look(); });
    const usRow = line(T.vendor.qwerty, us.el, { note: T.vendor.qwertyNote });
    const lost = h('ul', { class: 'km-lost' });
    const lostRows = new Map();
    const lostFold = fold(null, lost);
    const resultBox = section('', wait.el, result.el, bad.el, usRow.el, lostFold.el);
    const detail = btn('line is-entry', [h('span', { class: 'entry-ic' }, icon('info')), h('span', { class: 'line-name' }, h('span', { text: T.vendor.detail }), h('small', { text: isNext ? T.vendor.detailNote : T.vendor.detailOnly })), icon('right')], openDetail, { 'aria-haspopup': 'dialog' });
    const more = section('', detail);

    // ---- the lower end
    const yes = btn('btn btn-primary', '', () => { if (yes.getAttribute('aria-disabled') !== 'true') void bring(); });
    const foot = h('footer', { class: 'pane-foot', hidden: true }, h('span', { text: T.vendor.foot }), yes);

    const draw = () => { if (ctx.inst() && !signal.aborted) update(ctx.inst()); };

    async function readSources() {
      const file = sources?.find((x) => x.upload);
      sources = null;
      sourceBad.set('');
      draw();
      const brands = await Promise.allSettled([['ldplayer', T.vendor.ld], ['mumu', 'MuMu']].map(async ([vendor, brand]) => {
        const installs = await list({ vendor }, signal);
        const all = await Promise.all(installs.map(async (x) => (await list({ vendor, sourceInstall: x.id }, signal)).map((row) => ({
          id: [vendor, x.id, row.index].join(), vendor, install: x.id, index: row.index, name: T.vendor.source(brand, row.name || T.vendor.nr(row.index)), note: installs.length > 1 ? x.path : '' }))));
        return all.flat();
      }));
      if (signal.aborted) return;
      sources = [...brands.flatMap((x) => x.value || []), ...(file ? [file] : [])];
      const wrong = brands.find((x) => x.reason)?.reason;
      if (wrong) sourceBad.set([wrong.message, wrong.advice].filter(Boolean).join(i18n.gap()));
      const next = sources.find((x) => x.id === from?.id) || sources[0] || null;
      if (next) await choose(next);
      else draw();
    }

    async function choose(source) {
      const mine = ++asked;
      if (from?.id !== source.id) { scheme = ''; qwerty = false; }
      from = source;
      files = null;
      found = null;
      looking = false; // what was still read for the one before does not count any more
      bad.set('');
      if (source.vendor === 'mumu') return draw();
      if (source.upload) return look();
      looking = true;
      draw();
      try {
        const got = await list({ vendor: source.vendor, sourceInstall: source.install, sourceIndex: source.index }, signal);
        if (mine !== asked) return undefined;
        files = got;
        if (!files.some((x) => x.id === scheme)) scheme = files[0]?.id || '';
      } catch (e) {
        if (mine !== asked || e.name === 'AbortError') return undefined;
        bad.set([e.message, e.advice].filter(Boolean).join(i18n.gap()));
      }
      looking = false;
      return scheme ? look() : draw();
    }

    async function takeFile(file) {
      sourceBad.set('');
      if (file.size > MAX_FILE) throw new Error(T.keymap.big);
      const data = new Blob([await file.arrayBuffer()]);
      let vendor = 'ldplayer';
      try { if (JSON.parse(await data.text())?.keymaps) vendor = 'mumu'; } catch { /* the server says what is wrong with it */ }
      const source = { id: 'file' + file.name + data.size, vendor, name: file.name, note: '', upload: { name: file.name, data } };
      sources = [...(sources || []).filter((x) => !x.upload), source];
      await choose(source);
    }

    // look: what can be taken over, as the instance is now
    async function look() {
      const mine = ++asked;
      looking = true;
      bad.set('');
      draw();
      const params = { vendor: 'ldplayer', rotation: '0', ...(from.upload ? {} : { sourceInstall: from.install, sourceIndex: String(from.index), sourceFile: scheme }), ...(qwerty && { keyboardLayout: 'us-qwerty' }) };
      try {
        const answer = await api.post(`${k.path}/vendor-preview?${new URLSearchParams(params)}`, from.upload?.data || new Blob([]), { signal });
        if (mine !== asked) return;
        found = { params, ...answer };
      } catch (e) {
        if (mine !== asked || e.name === 'AbortError') return;
        found = null;
        bad.set([e.message, e.advice].filter(Boolean).join(i18n.gap()));
      }
      looking = false;
      draw();
    }

    async function bring() {
      const { params, candidate, candidateHash, sourceHash, partial } = found;
      const profile = candidate.profiles[0];
      if (isThere(k.doc, profile, candidate.macros)) return told('alert', T.keymap.has, null, { tone: 'warn' });
      importing = true;
      draw();
      return attempt(async () => {
        try {
          const { before, after } = await k.post('import', { body: from.upload?.data, params: { ...params, ...(candidateHash && { candidateHash }), ...(sourceHash && { sourceHash }), ...(partial && { allowPartial: 1 }) } });
          done(before, after);
        } catch (e) {
          if (e.status !== 409 || e.details?.reason === 'revision_conflict' || e.code === 'moved') throw e;
          // the file, or the window of the instance, is another one than was looked at
          importing = false;
          await (from.upload ? look() : choose(from));
          if (found) bad.set(T.vendor.changed);
        }
      }).finally(() => { importing = false; draw(); });
    }
    function done(before, after) {
      const added = addedTo(before, after);
      const undo = undoing(() => k.write(without(added)));
      if (!signal.aborted) ctx.back();
      told('keymap', T.vendor.done(added.profiles[0]?.name || ''), undo);
    }

    let opening = false;
    async function openDetail() {
      if (opening) return;
      opening = true;
      await k.read(signal); // the dialog imports to this revision: it has to be the one there is now
      opening = false;
      if (signal.aborted) return;
      const before = k.doc;
      openVendorKeymapImport(k.path, before.revision, (doc) => { k.adopt(doc); done(before, doc); }, download, isNext,
        from && { vendor: from.vendor, install: from.install, index: from.index, scheme, upload: from.upload, qwerty });
    }

    const make = (source) => { const r = option(() => { if (from?.id !== r.source.id) void choose(r.source); }); r.source = source; return r; };
    // why a key is left out: what it does there, and what stands in the way
    const reason = (row) => rowDecision(row, isNext) || macroDiagnostic(row.diagnostics?.[0]?.code) || T.vendor.whyNone;
    const makeLost = () => { const keys = h('span', { class: 'km-keys' }); const text = h('span'); const small = h('small'); return { keys, text, small, el: h('li', null, keys, h('span', { class: 'line-name' }, text, small)) }; };

    function update(inst) {
      const was = how;
      how = [inst.status, inst.window, inst.pid].join();
      if (was && was !== how && found) void look(); // another window can do other things
      const all = sources || [];
      showIn(reading.el, !sources);
      attr(again, 'aria-disabled', sources ? null : 'true');
      keyed(radios, rows, all, (x) => x.id, make, (r, x) => { r.source = x; r.set({ name: x.name, note: x.note, on: from?.id === x.id }); });
      radios.hidden = !all.length;
      stops();
      noSource.set(sources && !all.length ? T.vendor.noSrc : '');
      fileTip.set(sources && !from ? T.vendor.fileTip : '');

      const ld = from?.vendor === 'ldplayer';
      showIn(whichBox, ld && !from.upload && !!files);
      if (files) {
        which.set([{ options: files.map((x) => [x.id, schemeName(i, x.name)]) }], scheme);
        showIn(which.el, files.length > 0);
        noScheme.set(files.length ? '' : T.vendor.noScheme);
      }
      showIn(wait.el, looking && !found);
      const kept = found ? found.rows.filter((x) => x.supported).length : 0;
      const left = found ? found.rows.filter((x) => !x.supported) : [];
      const n = found?.candidate ? kept : 0;
      result.set(from?.vendor === 'mumu' ? { tone: 'warn', title: T.vendor.mumu }
        : !found ? null : { tone: n ? 'ok' : 'warn', title: n ? T.vendor.ok(n) : T.vendor.none, text: left.length ? T.vendor.skip(left.length) : '' });
      us.set(qwerty);
      showIn(usRow.el, ld && !!found && (qwerty || left.some((x) => x.reason === LAYOUT)));
      showIn(lostFold.el, ld && left.length > 0);
      lostFold.set({ name: T.vendor.badT(left.length) });
      keyed(lost, lostRows, left, (x) => x.row, makeLost, (r, x) => {
        const keys = [...new Set([x.key, x.secondKey, ...(x.keys || [])].filter(Boolean))].map(keyName).join(' ');
        setText(r.keys, keys);
        r.keys.hidden = !keys;
        setText(r.text, reason(x));
        setText(r.small, controlName(x.kind));
      });
      resultBox.hidden = [...resultBox.children].every((x) => x.hidden);
      more.hidden = !k.doc;

      showIn(foot, ld && n > 0);
      setText(yes, T.vendor.yes(n));
      attr(yes, 'aria-disabled', looking || importing || !k.doc ? 'true' : null);
      attr(yes, 'aria-busy', importing ? 'true' : null);
    }

    void readSources();
    if (!k.doc) void k.read(signal);
    addEventListener('focus', () => void k.read(signal), { signal }); // back from the emulator's window
    return { body: [where, whichBox, resultBox, more], foot, update };
  },
};
