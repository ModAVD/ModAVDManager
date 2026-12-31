// 应用: the apps of an instance: install one, open one, choose which are on the card. A page of the panel (pane.js).

import * as i18n from './i18n.js';
import { T } from './copy.js';
import { h, icon, btn, ibtn, attr, setText, keyed } from './dom.js';
import * as A from './actions.js';
import { S, update } from './store.js';
import { appIcon, appsOf, appsState, cardApps, needApps, readApps, toggleApp } from './apps.js';
import { appsNow, noApk, pickApk } from './inst-rows.js';
import { failedTask, gate, lastOf, meter, notice, section, showIn, taskOf, taskRow, tip } from './pane-parts.js';
import { unfold } from './pane-lists.js';
import { progressOf } from './steps.js';
import { canDrop } from './drop.js';

const TARGET = /^[A-Za-z]\w*(\.[A-Za-z]\w*)+(\/[\w.$]+)?$/; // a package, or one of its activities

export const apps = {
  title: T.page.apps,
  open(ctx) {
    const { id: i } = ctx;

    // ---- installing
    const need = gate(ctx, 'on', T.card.apkOff);
    const task = taskRow();
    const failed = notice();
    const add = btn('btn btn-primary is-full', [icon('apk'), h('span', { text: T.menu.apk })], () => { if (add.getAttribute('aria-disabled') !== 'true') pickApk(i); });
    const drag = tip('is-mid');
    const free = h('div', null, add, drag.el);
    const first = section('', failed.el, task.el, need.el, free);

    // ---- the lists
    const row = (app) => {
      const x = { icon: h('span'), name: h('span'), note: h('small') };
      x.send = ibtn('toDesktop', T.app.send, () => void A.sendToDesktop(i, app.package), 'icon-btn app-send');
      x.pin = ibtn('pin', '', () => toggleApp(i, app.package), 'icon-btn app-pin');
      x.open = btn('btn btn-secondary btn-sm', T.act.open, () => { if (x.open.getAttribute('aria-disabled') !== 'true') void A.openApp(i, app.package); });
      x.el = h('div', { class: 'line is-app' }, x.icon, h('span', { class: 'line-name' }, x.name, x.note), x.send, x.pin, x.open);
      return x;
    };
    const list = () => {
      const el = h('div');
      const rows = new Map();
      return { el, set(items, can, chosen) {
        keyed(el, rows, items, (app) => app.package, row, (x, app) => {
          const face = [app.name, app.icon].join('\n');
          if (x.face !== face) {
            x.face = face;
            x.icon.replaceChildren(appIcon(app));
          }
          setText(x.name, app.name);
          setText(x.note, app.name === app.package ? '' : app.package);
          x.note.hidden = app.name === app.package;
          const on = chosen.has(app.package);
          const say = on ? T.app.unpin : T.app.pin;
          x.pin.classList.toggle('is-on', on);
          attr(x.pin, 'title', say);
          attr(x.pin, 'aria-label', app.name + i18n.comma() + say);
          x.send.hidden = !S.info?.desktop_shortcut;
          const send = app.name + i18n.comma() + T.app.send;
          attr(x.send, 'title', send);
          attr(x.send, 'aria-label', send);
          attr(x.send, 'aria-busy', A.isSending(i, app.package) ? 'true' : null);
          attr(x.open, 'aria-label', T.act.open + i18n.quote(app.name));
          attr(x.open, 'aria-disabled', can.act ? null : 'true');
          attr(x.open, 'title', can.why || null);
          attr(x.open, 'aria-busy', A.isOpening(i, app.package) ? 'true' : null);
        });
      } };
    };
    const own = list();
    const count = h('span', { class: 'sec-more' });
    const none = tip('is-lead');
    const reading = meter();
    const again = btn('btn btn-secondary is-full', T.act.retry, () => readApps(i));
    const lead = btn('btn btn-secondary is-full', [icon('import'), h('span', { text: T.page.import })], () => ctx.go('import'), { 'data-page': 'import' });
    const mine = section(T.app.own, own.el, none.el, reading.el, again, lead);
    mine.firstChild.append(count);

    const system = list();
    const sys = unfold(T.app.sys, system.el);

    // ---- any app by its package, also with an activity; it need not have a place in the launcher
    const input = h('input', { class: 'input is-mono', autocomplete: 'off', spellcheck: 'false', 'aria-label': T.app.pkg, placeholder: 'com.example.game' });
    const names = h('datalist', { id: 'app-names' });
    const wrong = tip('is-bad');
    const go = btn('btn btn-secondary', T.act.open, () => openTyped());
    const byPkg = unfold(T.app.byPkg, [h('div', { class: 'field-row' }, input, go), wrong.el, names], () => input.focus({ preventScroll: true }));
    const typed = () => input.value.trim();
    function openTyped() {
      if (go.getAttribute('aria-disabled') === 'true') return;
      if (!TARGET.test(typed())) {
        wrong.set(T.app.pkgBad);
        attr(input, 'aria-invalid', 'true');
        input.focus();
        return;
      }
      // where games run in a session of their own (Linux), the back end waits for the game's window as well
      if (S.info?.game_sessions) void A.play(i, typed());
      else void A.openApp(i, typed());
    }
    input.addEventListener('input', () => { wrong.set(''); attr(input, 'aria-invalid', null); update(); });
    input.addEventListener('keydown', (e) => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); openTyped(); } });
    const bootTip = tip();
    const more = section('', sys.el, byPkg.el, bootTip.el);

    readApps(i); // one may have been installed in Android

    return {
      body: [first, mine, more],
      update(inst) {
        needApps(inst);
        const sending = A.sendingOf(i);
        const doing = taskOf(inst, ['install']);
        const closed = need.set(inst);
        const why = noApk(inst);
        task.set(doing && { title: T.app.ing(sending?.name || lastOf(i, ['install'])?.target || 'APK'), progress: doing.progress, cancel: sending?.stop });
        failed.set(doing ? null : failedTask(i, ['install']));
        showIn(free, !closed && !doing);
        attr(add, 'aria-disabled', why ? 'true' : null);
        attr(add, 'title', why || null);
        drag.set(canDrop() ? T.app.drag : '');

        const all = appsOf(i);
        const state = appsState(i);
        const can = appsNow(inst);
        const chosen = new Set(cardApps(i).map((x) => x.package));
        const users = all.filter((x) => !x.system);
        const theirs = all.filter((x) => x.system);
        const imports = !!S.list?.game_import_supported;
        const waits = !all.length && (state === 'ing' || (state === 'none' && inst.status === 'online'));
        own.set(users, can, chosen);
        setText(count, users.length ? T.app.count(users.length) : '');
        showIn(reading.el, waits);
        if (waits) reading.set({ ...progressOf(''), text: T.app.reading });
        const bad = !all.length && state === 'bad';
        none.set(users.length || waits ? '' : bad ? T.app.bad : state === 'none' ? T.app.later : imports ? T.app.none : T.app.noneHere);
        showIn(again, bad);
        showIn(lead, !users.length && !state && imports);

        showIn(sys.el, !!theirs.length);
        system.set(theirs, can, chosen);
        sys.set(T.app.count(theirs.length));
        attr(go, 'aria-disabled', can.act && typed() ? null : 'true');
        attr(go, 'title', can.why || null);
        bootTip.set(can.act === 'start' ? T.app.bootTip : '');
        if (S.info?.game_sessions) {
          attr(input, 'list', 'app-names');
          if (names.children.length !== users.length) names.replaceChildren(...users.map((x) => h('option', { value: x.package, label: x.name })));
        }
      },
    };
  },
};
