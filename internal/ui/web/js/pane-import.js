// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
// 导入游戏: games from a vendor instance, local ADB port or Android 14 instance of this root. A page of the panel
// (pane.js): from where, which games and which of their folders, then how far it is and how it went.
//
// Browsing a discovered source may start it. None is chosen automatically, and the back end is told when the page is
// done with it (browse/end): it shuts down again what it has started for that.

import { colon, enumComma } from './i18n.js';
import { T } from './copy.js';
import { h, btn, ibtn, attr, setText, keyed } from './dom.js';
import { api, request } from './api.js';
import * as A from './actions.js';
import { S, instance, update } from './store.js';
import { label, shortBytes } from './format.js';
import { viewState } from './cardlook.js';
import { appIcon, appName } from './apps.js';
import { appsNow } from './inst-rows.js';
import { markSeen, unseenProblems } from './problems.js';
import { driveOf, inRoot, isFull, whyTask } from './receipts.js';
import { progressOf } from './steps.js';
import { gate, lastOf, line, meter, notice, section, showIn, showUsage, taskOf, taskRow, tip, toggle } from './pane-parts.js';
import { pick, roving, unfold } from './pane-lists.js';

const KIND = ['import-game'];
// what this page has sent, by the id of the task: for its name, and to try the rest again
const sent = new Map(); // job id -> {name, source, games}
const over = new Set(); // ids of the imports whose end the user has seen

const keyOf = (p) => [p.kind, p.installation, p.index].join('|');
const makerOf = (p) => p.kind === 'adb' ? 'ADB' : p.edition || (p.kind === 'mumu' ? 'MuMu' : T.imp.ld);
// MuMu 12 · 主号; of a ModAVD instance its name. The number only where two would read the same
function namesOf(list) {
  const plain = list.map((p) => (p.kind === 'modavd' ? label(instance(p.index) || { index: p.index, title: p.name }) : [makerOf(p), p.index >= 0 && p.name].filter(Boolean).join(' · ')));
  const numbered = plain.map((name, k) => (plain.indexOf(name) !== plain.lastIndexOf(name) ? `${name} (${list[k].index})` : name));
  // Instance numbers are local to each installation. A refresh can change their order.
  return numbered.map((name, k) => {
    const id = list[k].installation;
    if (!id || numbered.indexOf(name) === numbered.lastIndexOf(name)) return name;
    const others = list.filter((p, j) => numbered[j] === name && p.installation !== id);
    let short = id.slice(0, 8);
    while (short.length < id.length && others.some((p) => p.installation?.startsWith(short))) short = id.slice(0, short.length + 1);
    return `${name} · #${short}`;
  });
}
const under = (path, set) => [...set].some((x) => path.startsWith(x + '/'));
const dataOf = (g) => [...g.paths].sort().filter((x) => !under(x, g.paths)); // a folder covers what is in it
const TOP = { files: T.imp.files, cache: T.imp.cache };
const nameOf = (path) => TOP[path] || path;

export const importing = {
  title: T.page.import,
  has: () => !!S.list?.game_import_supported,
  open(ctx) {
    const { id: i, signal } = ctx;
    const now = () => update();
    let list = null; // the sources; null until they are read
    let direct = null; // selected explicitly, never returned by automatic discovery
    let connecting = false, portError = null;
    let names = [];
    let reading = false;
    let badFrom = null;
    let from = ''; // the chosen one, by keyOf
    let games = null; // what it has: {pkg, name, size, item, on, paths, ready, tree}
    let badGames = null;
    let ac = null; // reading the games of the chosen source
    let browsing = null; // the source that may have been started for this page
    let overwrite = false;
    let sum = null; // {bytes, seconds} of what is ticked, or 'ing'
    let sumAC = null;
    let starting = ''; // the name of the source, while the request is on its way

    const need = gate(ctx, 'on', T.menu.importOff);
    const gated = section('', need.el);

    // ---- while it runs, and how it went
    const task = taskRow();
    const busy = section('', task.el, h('p', { class: 'tip', text: T.imp.bg }));
    const said = notice();
    const again2 = toggle(T.imp.over, (on) => { overwrite = on; now(); });
    const over2 = line(T.imp.over, again2.el, { note: T.imp.overNote });
    const does = (cls, text, run) => { const b = btn(cls + ' is-full', text, () => { if (b.getAttribute('aria-disabled') !== 'true') run(); }); return b; };
    const play = does('btn btn-primary', T.imp.open, () => {
      const { good } = ended();
      if (good.length === 1) void A.openApp(i, good[0].package);
      else ctx.go('apps');
    });
    const retry = does('btn btn-primary', T.act.retry, () => {
      const { job, good } = ended();
      const { name, source, games: all } = sent.get(job.id);
      const rest = all.filter((g) => !good.some((x) => x.package === g.package)).map((g) => ({ ...g, overwrite: g.overwrite || overwrite }));
      void send(name, source, rest); // the end stays until that is taken: refused, it is there again
    });
    const other = does('btn btn-secondary', T.imp.again, () => { settle(ended().job); void readSources(); });
    const done = section('', said.el, over2.el, h('div', { class: 'stack' }, play, retry, other));

    // ---- from where
    const refresh = btn('btn btn-secondary btn-mini', T.imp.refresh, () => { if (refresh.getAttribute('aria-disabled') !== 'true') void readSources(); });
    const wait = meter();
    const radios = h('div', { role: 'radiogroup', 'aria-label': T.imp.from });
    const rows = new Map();
    const tabs = roving(radios);
    const noFrom = tip('is-lead');
    const wrongFrom = notice();
    const folder = btn('btn btn-secondary btn-mini', T.imp.chooseFolder, () => void chooseFolder());
    const manual = line(T.imp.manual, folder, { note: T.imp.folderNote });
    const sources = section(T.imp.from, wait.el, radios, noFrom.el, wrongFrom.el, manual.el);
    sources.firstChild.append(refresh);

    const port = h('input', { class: 'input', inputmode: 'numeric', autocomplete: 'off', 'aria-label': T.imp.port,
      placeholder: T.imp.port, oninput: () => {
        portError = null;
        clearDirect();
        now();
      } });
    const connect = btn('btn btn-secondary', T.imp.connect, () => void connectPort());
    const portNotice = notice();
    const directBox = section(T.imp.adb, h('p', { class: 'tip', text: T.imp.portHelp }),
      h('div', { class: 'import-port' }, port, connect), portNotice.el);
    port.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') { e.preventDefault(); void connectPort(); }
    });

    // ---- which games
    const waitGames = meter();
    const gameList = h('div');
    const gameRows = new Map();
    const noGame = tip('is-lead');
    const wrongGames = notice();
    const which = section(T.imp.games, waitGames.el, gameList, noGame.el, wrongGames.el);
    const flip = toggle(T.imp.over, (on) => { overwrite = on; now(); });
    const adbData = h('p', { class: 'tip', text: T.imp.adbData });
    const opts = section('', adbData, line(T.imp.over, flip.el, { note: T.imp.overNote }).el, h('p', { class: 'tip', text: T.imp.tip }));

    // ---- how much, how long, and off it goes
    const lack = notice();
    const total = h('span', { role: 'status' });
    const go = btn('btn btn-primary', T.imp.go, () => {
      if (!browsing || go.getAttribute('aria-disabled') === 'true') return;
      const all = ticked().map((g) => ({ package: g.pkg, overwrite, data: dataOf(g) }));
      const source = browsing;
      browsing = null; // the import has the source now
      void send(names[list.findIndex((p) => keyOf(p) === from)], source, all);
    });
    const foot = h('div', { class: 'import-foot' }, lack.el, h('footer', { class: 'pane-foot' }, total, go));

    const ticked = () => (games || []).filter((g) => g.on);
    const chosen = () => list?.find((p) => keyOf(p) === from);
    const origin = () => {
      const { kind, index, installation } = chosen();
      const source = { player: kind, source: index, installation };
      if (kind === 'mumu' || kind === 'ldplayer') source.browse_id = crypto.randomUUID();
      return source;
    };

    async function chooseFolder() {
      if (reading) return;
      reading = true;
      now();
      try {
        const added = await request('POST', '/api/game-sources/pick', {}, { signal });
        if (signal.aborted || !added.length) return;
        // A scan can change the list of instances. Never start one automatically.
        leaveSource();
        list = [...added, ...(list || []).filter((p) => p.installation !== added[0].installation)];
        names = namesOf(list);
        badFrom = null;
      } catch (e) {
        if (!signal.aborted) badFrom = e;
      } finally {
        reading = false;
        if (!signal.aborted) now();
      }
    }

    function clearDirect() {
      if (!direct) return;
      if (chosen() === direct) leaveSource();
      list = list.filter((p) => p !== direct);
      direct = null;
      names = namesOf(list);
    }

    async function connectPort() {
      if (connecting) return;
      const raw = port.value.trim();
      const n = Number(raw);
      if (!/^\d{1,5}$/.test(raw) || !n || n > 65535 || n === 5037) {
        portError = T.imp.portRange;
        port.focus();
        now();
        return;
      }
      leaveSource();
      clearDirect();
      portError = null;
      connecting = true;
      now();
      try {
        const p = await request('POST', '/api/game-sources/adb', { port: n }, { signal });
        if (signal.aborted) return;
        direct = p;
        list = [direct, ...(list || [])];
        names = namesOf(list);
        choose(keyOf(direct));
      } catch (e) {
        if (!signal.aborted) portError = e.message;
      } finally {
        connecting = false;
        if (!signal.aborted) now();
      }
    }

    async function readSources() {
      if (reading) return;
      reading = true;
      badFrom = null;
      now();
      try {
        const found = await api.get('/api/game-sources?target=' + i, { signal });
        list = Array.isArray(found) ? found : [];
      } catch (e) {
        if (signal.aborted) return;
        badFrom = e;
        list = [];
      }
      if (direct) list = [direct, ...list];
      names = namesOf(list);
      reading = false;
      if (from && !chosen()) leaveSource();
      else if (from && badGames && chosen()?.kind !== 'adb') void readGames();
      now();
    }

    // tell the back end that this source is not looked at any more. Best effort: it gives up by itself after a while
    function leaveSource() {
      ac?.abort();
      sumAC?.abort();
      if (browsing) request('POST', '/api/game-sources/browse/end', browsing).catch(() => {});
      browsing = null;
      overwrite = false;
      from = '';
      games = badGames = sum = null;
    }

    function choose(key) {
      if (key === from) return;
      leaveSource();
      from = key;
      void readGames();
    }

    async function readGames() {
      ac?.abort();
      ac = new AbortController();
      const mine = ac.signal;
      const source = browsing || origin();
      games = badGames = sum = null;
      browsing = source;
      now();
      try {
        // target: an instance of this root is only started for one that the import can go into
        const all = await request('POST', '/api/game-sources/browse', { ...source, target: i, names: true }, { signal: mine });
        if (mine.aborted) return;
        games = all.map((x) => {
          const item = typeof x === 'string' ? { package: x } : x;
          const whole = source.player === 'modavd'; // all of its Android/data and Android/obb go along
          return { pkg: item.package, name: item.name?.trim() || item.package, whole, item, on: false, paths: new Set(), ready: whole, tree: whole ? null : makeTree(source, item.package, mine) };
        });
        for (const g of games) if (g.tree) g.tree.of = g;
      } catch (e) {
        if (mine.aborted) return;
        badGames = e;
      }
      now();
    }

    // The folders of one game: each level is read when it is opened. The first one is read when the game is ticked, and its
    // files folder, which has the resources, is ticked then: it is said in the row, and can be taken off.
    function makeTree(source, pkg, mine) {
      const checks = []; // every row that is there: {path, x}
      const tree = { of: null, first: null };
      const sync = () => {
        const { paths } = tree.of;
        for (const { path, x } of checks) {
          const all = under(path, paths);
          x.set({ name: x.name, on: all || paths.has(path), off: all });
        }
        tree.fold.set(!tree.of.ready ? '' : dataOf(tree.of).map(nameOf).join(enumComma()) || T.imp.noDir);
      };
      const level = (path) => {
        const box = h('div', { class: 'tree' });
        const say = tip('is-lead');
        box.append(say.el);
        let asked = null; // what this level has, or will have: all who ask get the same; null when it could not be read
        const load = () => (asked ||= (async () => {
          say.set(T.imp.readingDir);
          try {
            const items = await request('POST', '/api/game-sources/browse', { ...source, package: pkg, path }, { signal: mine });
            say.set(items.length ? '' : T.imp.emptyDir);
            for (const item of items) box.append(entry(path ? path + '/' + item.name : item.name, item));
            sync();
            return items;
          } catch (e) {
            asked = null; // asked again, it is read again
            if (!mine.aborted) say.set(source.player === 'adb' ? e.message || T.imp.checkFailed : T.imp.badDir);
            return null;
          }
        })());
        return { box, load, error: () => say.el.textContent };
      };
      const entry = (path, { name, directory }) => {
        const x = pick('checkbox', (on) => {
          const { paths } = tree.of;
          if (on) paths.add(path); else paths.delete(path);
          sync();
          void count();
        });
        x.name = nameOf(path) === path ? name : nameOf(path);
        checks.push({ path, x });
        if (!directory) return h('div', { class: 'branch' }, x.el);
        const inner = level(path);
        inner.box.hidden = true;
        const open = ibtn('chevron', T.imp.unfold(name), () => {
          inner.box.hidden = !inner.box.hidden;
          attr(open, 'aria-expanded', String(!inner.box.hidden));
          if (!inner.box.hidden) void inner.load();
        }, 'icon-btn sm is-unfold');
        attr(open, 'aria-expanded', 'false');
        return h('div', { class: 'branch' }, h('div', { class: 'branch-row' }, open, x.el), inner.box);
      };
      const top = level('');
      tree.fold = unfold(T.imp.dirs, top.box, () => void tree.begin());
      tree.sync = sync;
      // Until the folders are known the game is not ready, so it is not imported without its resources. Where they could
      // not be read, opening the row or ticking the game again reads them once more.
      tree.begin = async () => {
        if (tree.of.ready) return;
        tree.fold.set('');
        const items = await top.load();
        if (mine.aborted || tree.of.ready) return;
        if (!items) return void tree.fold.set(source.player === 'adb' ? top.error() || T.imp.checkFailed : T.imp.badDir);
        if (items.some((x) => x.name === 'files' && x.directory)) tree.of.paths.add('files');
        tree.of.ready = true;
        sync();
        now();
        void count();
      };
      return tree;
    }

    // How much and how long, asked of the back end at every change: for MuMu and LDPlayer it counts on the source, which takes
    // a while. An answer that is not for the last change is dropped; one that does not come holds nothing back.
    async function count() {
      sumAC?.abort();
      sum = null;
      now();
      const all = ticked();
      if (!all.length || all.some((g) => !g.ready)) return;
      sumAC = new AbortController();
      const mine = sumAC.signal;
      sum = 'ing';
      try {
        const got = await request('POST', '/api/game-sources/estimate', { ...browsing, target: i, games: all.map((g) => (g.whole
          ? { package: g.pkg, apk_bytes: g.item.apk_bytes, resource_bytes: g.item.resource_bytes } : { package: g.pkg, data: dataOf(g) })) }, { signal: mine });
        if (!mine.aborted) sum = got;
      } catch { if (!mine.aborted) sum = null; }
      now();
    }

    async function send(name, source, all) {
      starting = name;
      sumAC?.abort();
      now();
      const job = await A.importGames(i, source, all);
      starting = '';
      if (job) {
        sent.set(job.id, { name, source, games: all });
        // of the ones before nothing is shown again
        for (const j of [...S.jobs.values()]) if (j.index === i && KIND.includes(j.kind) && j.id !== job.id) settle(j);
        leaveSource();
      } else if (from && !browsing) {
        browsing = source;
        void count();
      } else if (source.browse_id) {
        request('POST', '/api/game-sources/browse/end', source).catch(() => {});
      }
      now();
    }

    // the end of the last import, as long as it has not been seen to
    function ended() {
      const job = lastOf(i, KIND);
      if (!job || job.state === 'running' || over.has(job.id)) return null;
      const all = Array.isArray(job.result) ? job.result : [];
      const good = all.filter((g) => !g.error && !g.incomplete);
      // Of an import this page did not send only the target is known, with the folders in it, whose names may have spaces. One
      // that is done has an answer for every game.
      const wanted = job.state === 'done' ? 0 : sent.get(job.id)?.games.length || (job.target || '').split(' ').slice(1).filter(Boolean).length;
      return { job, all, good, failed: Math.max(wanted, all.length, job.state === 'failed' ? 1 : 0) - good.length };
    }
    function settle(job) {
      over.add(job.id);
      overwrite = false;
      markSeen(unseenProblems().filter((p) => p.job === job.id));
      now();
    }
    function sayEnd({ job, all, good, failed }) {
      if (!failed) {
        const skipped = good.some((g) => g.skipped_dirs?.length || g.skipped_files);
        return { tone: skipped ? 'warn' : 'ok', title: T.imp.ok, text: [skipped && T.imp.skipped, T.imp.okNote].filter(Boolean).join('\n') };
      }
      const differs = job.error?.code === 'already_exists' || all.some((g) => g.retry === 'overwrite');
      const each = all.filter((g) => g.error && g.retry !== 'overwrite').map((g) => (g.name || appName(i, g.package)) + colon() + g.error);
      const why = isFull(job) || (!differs && !each.length) ? [whyTask(job, instance(i)).text] : each;
      return { tone: good.length ? 'warn' : 'err', title: good.length ? T.done.importPart(good.length, failed) : T.imp.bad, text: [...why, differs && T.imp.differs].filter(Boolean).join('\n'),
        acts: isFull(job) && inRoot(job) ? [showUsage] : [], differs };
    }

    // one that failed and was put away on the status line meanwhile is over
    const old = ended();
    if (old?.job.state === 'failed' && !unseenProblems().some((p) => p.job === old.job.id)) over.add(old.job.id);

    // two with the same name are told apart by their packages
    const noteOf = (g) => [(!g.whole || games.some((x) => x !== g && x.name === g.name)) && g.name !== g.pkg && g.pkg,
      g.whole && T.imp.sizeOf(shortBytes((g.item.apk_bytes || 0) + (g.item.resource_bytes || 0)))].filter(Boolean).join(' · ');
    const sourceNote = (p) => (p.kind === 'adb' ? T.imp.adb : p.kind === 'modavd' ? T.imp.own : p.error_code ? T.imp.no : p.running ? T.imp.on : T.imp.off);

    return {
      body: [gated, busy, done, sources, directBox, which, opts],
      foot,
      update(inst) {
        const v = viewState(inst);
        const doing = taskOf(inst, KIND);
        const end = doing || starting ? null : ended();
        const closed = need.set(inst);
        showIn(gated, closed && !doing && !end);
        showIn(busy, !!doing);
        const name = starting || sent.get(v.job?.id)?.name;
        task.set(doing && { ...doing, title: name ? T.imp.ing(name) : T.doing['import-game'] });

        showIn(done, !!end);
        if (end) {
          const x = sayEnd(end);
          said.set(x);
          const can = appsNow(inst);
          showIn(over2.el, !!x.differs && sent.has(end.job.id));
          again2.set(overwrite);
          showIn(play, !end.failed);
          attr(play, 'aria-disabled', can.act ? null : 'true');
          attr(play, 'title', can.why || null);
          showIn(retry, !!end.failed && sent.has(end.job.id));
          attr(retry, 'aria-disabled', closed || v.kind || inst.busy ? 'true' : null);
          attr(retry, 'title', closed ? T.menu.importOff : v.kind || inst.busy ? T.menu.taken : null);
        }

        const form = !closed && !doing && !end && !starting;
        if (form && !list && !reading) void readSources();
        showIn(sources, form);
        showIn(directBox, form);
        port.disabled = connecting;
        attr(connect, 'aria-disabled', connecting ? 'true' : null);
        setText(connect, connecting ? T.imp.connecting : T.imp.connect);
        portNotice.set(portError && { tone: 'err', title: T.imp.connectFailed, text: portError });
        attr(refresh, 'aria-disabled', reading ? 'true' : null);
        attr(folder, 'aria-disabled', reading ? 'true' : null);
        showIn(wait.el, reading);
        if (reading) wait.set({ ...progressOf(''), text: T.imp.reading });
        const shown = reading ? (direct ? [direct] : []) : list || [];
        keyed(radios, rows, shown, keyOf, (p) => pick('radio', () => choose(keyOf(p))), (x, p) => {
          x.set({ name: names[list.indexOf(p)], note: sourceNote(p), on: keyOf(p) === from, off: connecting || p.index < 0 || !!p.error_code, title: p.error });
        });
        tabs();
        noFrom.set(!reading && !badFrom && list && !list.length ? T.imp.noFrom : '');
        wrongFrom.set(badFrom && { tone: 'err', title: T.imp.badFrom, text: [badFrom.message, badFrom.advice].filter(Boolean).join('\n') });

        const has = form && (!reading || chosen()?.kind === 'adb') && !!from;
        showIn(which, has);
        showIn(waitGames.el, has && !games && !badGames);
        if (has && !games && !badGames) waitGames.set({ ...progressOf(''), text: T.app.reading });
        noGame.set(games && !games.length ? T.imp.noGame : '');
        wrongGames.set(badGames && { tone: 'err', title: T.app.bad, text: [badGames.message, badGames.advice].filter(Boolean).join('\n'), acts: [{ text: T.act.retry, run: () => void readGames() }] });
        keyed(gameList, gameRows, games || [], (g) => from + g.pkg, (g) => {
          const x = pick('checkbox', (on) => {
            g.on = on;
            if (g.tree) { g.tree.fold.el.hidden = !on; if (on) void g.tree.begin(); }
            void count();
          });
          if (g.tree) { g.tree.fold.el.hidden = !g.on; g.tree.sync(); }
          return { el: h('div', { class: 'game' }, x.el, g.tree?.fold.el), x };
        }, ({ x }, g) => x.set({ name: g.name, on: g.on, lead: x.lead.hidden && appIcon({ name: g.name, package: g.pkg }),
          note: noteOf(g) }));
        showIn(opts, has && !!games?.length);
        showIn(adbData, chosen()?.kind === 'adb');
        flip.set(overwrite);

        showIn(foot, has && !!games?.length);
        const counted = sum && sum !== 'ing' ? sum : null;
        const left = inst.data_space?.host_free_bytes || 0;
        const small = !!counted && left > 0 && counted.bytes > left;
        lack.set(small ? { tone: 'err', title: T.imp.full, text: T.imp.need(shortBytes(counted.bytes), driveOf(inst.path || S.list?.root), shortBytes(left)), acts: [showUsage] } : null);
        setText(total, sum === 'ing' ? T.imp.counting : counted ? T.imp.foot(shortBytes(counted.bytes), counted.seconds) : '');
        const taken = !!(v.kind || inst.busy);
        attr(go, 'aria-disabled', !ticked().length || ticked().some((g) => !g.ready) || small || taken ? 'true' : null);
        attr(go, 'title', taken ? T.menu.taken : null);
      },
      close() {
        const end = ended();
        if (end && !end.failed) over.add(end.job.id);
        leaveSource();
      },
    };
  },
};
