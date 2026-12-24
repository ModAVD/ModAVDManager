// 应用代理: the listed apps of an instance go through a proxy, the others direct (ModAVD/ModAVD#81). A page of the panel
// (pane.js). GET / PUT /api/instances/{i}/proxy; what is not saved yet stays with the instance (edits.js keepDraft).
//
// When a change is there: Android 17 takes it at its next start, Android 14 at once while it runs. The server's answer says
// which it was.

import { T } from './copy.js';
import { h, btn, attr, setText, keyed } from './dom.js';
import { api } from './api.js';
import { S, instance, update } from './store.js';
import { can } from './enginecaps.js';
import { toast, toastError } from './ui.js';
import { appIcon, appName, appsOf, needApps } from './apps.js';
import { draftOf, keepDraft } from './edits.js';
import { line, meter, notice, section, showIn, tip, toggle } from './pane-parts.js';
import { pick } from './pane-lists.js';
import { progressOf } from './steps.js';

const PAGE = 'proxy';
const GMS = 'com.google.android.gms';
const MAX_APPS = 64;
// Android's rule (appproxy.ValidPackage): two or more parts, each a letter then letters, digits or _
const PKG = /^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$/;
// The instance reaches this computer at 10.0.2.2 and the server keeps the address like that; people know it as 127.0.0.1
const shown = (server) => server.replace('//10.0.2.2:', '//127.0.0.1:');
const wire = (server) => server.replace(/\/\/(127\.0\.0\.1|localhost):/i, '//10.0.2.2:');
const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);
// The list says null for an instance that never had a setting, GET and taken() the empty one: both are the same, or the
// page would take every list for a change and read again
const summary = (inst) => JSON.stringify(inst.app_proxy ?? { enabled: false, server: '', apps: 0 });

// what 测试连接 found
function probed(r) {
  return r.udp === 'ok' ? { tone: 'ok', text: T.proxy.good } : { tone: 'warn', text: T.proxy.noUdp };
}

export const proxy = {
  title: T.page.proxy,
  has: (inst) => can(inst, 'appProxy'),
  open(ctx) {
    const { id: i, signal } = ctx;
    const now = () => update();
    let v = null; // the setting as it is saved
    let was = ''; // the summary of it in the list, to see when it is changed elsewhere
    let bad = null; // it could not be read
    let asking = ''; // read | probe | save: on its way
    let packages = null; // the guest's apps, or those of its last run; null when nobody knows
    let packagesOf = null; // which run they are of
    let noList = false;
    let extra = []; // listed, or typed here: one that is taken off stays, to be ticked again
    let wrong = ''; // what is wrong with the typed package

    // ---- the changes
    const draft = () => draftOf(i, PAGE);
    const saved = (key) => (key === 'server' ? shown(v.server) : v[key]);
    const value = (key) => draft()[key] ?? saved(key);
    // what is the same as what is saved is no change
    const isSaved = (key, x) => (key === 'apps' ? same([...x].sort(), [...v.apps].sort()) : x === saved(key));
    const put = (mine) => keepDraft(i, PAGE, Object.fromEntries(Object.entries(mine).filter(([key, x]) => !isSaved(key, x))));
    const set = (key, x) => put({ ...draft(), [key]: x });

    // ---- how it does, and on or off
    const state = notice();
    const again = { text: T.act.retry, run: () => { if (!asking) void read(); } };
    const reading = meter();
    const flip = toggle(T.proxy.sw, (on) => set('enabled', on));
    const first = section('', state.el, reading.el, line(T.proxy.sw, flip.el).el);

    // ---- the address
    const server = h('input', { class: 'input is-mono', autocomplete: 'off', spellcheck: 'false', 'aria-label': T.proxy.addr, placeholder: 'socks5://127.0.0.1:7890' });
    const sys = btn('btn btn-secondary', T.proxy.sys, () => void probe(true));
    const test = btn('btn btn-secondary', T.proxy.test, () => void probe(false));
    const found = tip();
    let result = null; // {tone, text}, until the address is changed
    // the address is the system's, whose setting has a user name and password: the back end leaves them out
    let dropped = false;
    const auth = tip('is-warn'); // said under what the test found: an HTTP proxy that asks for them still passes it
    const address = section(T.proxy.addr, server, h('div', { class: 'two' }, sys, test), found.el, auth.el);
    server.addEventListener('input', () => { result = null; dropped = false; set('server', server.value.trim()); });
    server.addEventListener('keydown', (e) => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); void probe(false); } });

    // ---- the apps
    const rows = new Map();
    const list = h('div');
    const note = tip('is-lead');
    const gms = h('div', { class: 'hint' }, h('span', { text: T.proxy.gms }), btn('btn btn-sm', T.proxy.gmsYes, () => tick(GMS, true)));
    const add = h('input', { class: 'input is-mono', autocomplete: 'off', spellcheck: 'false', 'aria-label': T.app.pkg, placeholder: T.proxy.pkg });
    const addIt = btn('btn btn-secondary', T.act.add, () => addTyped());
    const wrongTip = tip('is-bad');
    const which = section(' ', list, note.el, gms, h('div', { class: 'field-row' }, add, addIt), wrongTip.el, h('p', { class: 'tip', text: T.proxy.tip }));
    add.addEventListener('input', () => { wrong = ''; now(); });
    add.addEventListener('keydown', (e) => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); addTyped(); } });

    function tick(pkg, on) {
      const apps = value('apps');
      if (on && !apps.includes(pkg) && apps.length >= MAX_APPS) { wrong = T.proxy.max; return void now(); }
      wrong = '';
      if (!extra.includes(pkg)) extra.push(pkg);
      set('apps', on ? [...new Set([...apps, pkg])] : apps.filter((x) => x !== pkg));
      return undefined;
    }
    function addTyped() {
      const pkg = add.value.trim();
      if (!pkg) return;
      if (!PKG.test(pkg)) wrong = T.app.pkgBad;
      else {
        tick(pkg, true);
        if (!wrong) add.value = '';
      }
      now();
      if (wrong) add.focus();
    }

    // ---- the server
    const taken = (r) => { // an answer of GET or PUT: the card and the settings page follow it at once
      v = r;
      if (r.mark) S.proxyMarks[i] = r.mark;
      else delete S.proxyMarks[i];
      const inst = instance(i);
      if (inst) {
        inst.app_proxy = { enabled: r.enabled, server: r.server, apps: r.apps.length };
        was = summary(inst);
      }
      for (const pkg of [...r.apps, ...(draft().apps || [])]) if (!extra.includes(pkg)) extra.push(pkg);
    };
    async function read() {
      asking = 'read';
      if (noList) packagesOf = null; // the apps once more, too
      now();
      try {
        const r = await api.get(`/api/instances/${i}/proxy`, { signal });
        bad = null;
        taken(r);
        put(draft());
      } catch (e) {
        if (signal.aborted) return;
        bad = e;
        if (instance(i)) was = summary(instance(i));
      }
      asking = '';
      now();
    }

    // 使用系统代理 takes the address of this computer's own setting and tests that; 测试连接 what is in the field
    async function probe(system) {
      if (asking || (!system && !server.value.trim())) return;
      asking = 'probe';
      result = null;
      now();
      try {
        if (system) {
          dropped = false;
          try {
            const own = await api.get('/api/proxy/suggest', { signal });
            server.value = shown(own.server);
            set('server', server.value);
            dropped = !!own.auth_dropped;
          } catch (e) {
            if (e.code !== 'proxy_unavailable') throw e;
            result = needsAuth(e) || { tone: 'err', text: T.proxy.noSys };
          }
        }
        if (!result) {
          const typed = server.value.trim();
          const r = await api.post('/api/proxy/probe', { server: wire(typed) }, { signal });
          if (server.value.trim() === typed) { // with the kind that answered there
            server.value = shown(r.server);
            set('server', server.value);
            result = probed(r);
          }
        }
      } catch (e) {
        if (signal.aborted) return;
        result = refused(e);
        if (!result) toastError(e);
      }
      asking = '';
      now();
    }
    // a proxy that asks for a password: checking the address would not help
    const needsAuth = (e) => (e.details?.reason === 'proxy_auth' ? { tone: 'err', text: T.proxy.auth } : null);
    const refused = (e) => needsAuth(e) || (e.code === 'invalid_argument' ? { tone: 'err', text: T.proxy.addrBad } : e.code === 'proxy_unavailable' ? { tone: 'err', text: T.proxy.testBad } : null);

    async function readPackages(run) {
      packagesOf = run;
      try {
        packages = (await api.get(`/api/instances/${i}/packages`, { signal })).packages;
        noList = false;
      } catch (e) {
        if (signal.aborted) return;
        packages = null;
        noList = e.code !== 'busy'; // it is off and has never been asked: nothing is wrong
      }
      now();
    }

    // ---- saving
    const text = h('span', { role: 'status' });
    const discard = btn('btn btn-secondary', T.act.discard, () => {
      if (asking === 'save') return;
      result = null;
      dropped = false;
      wrong = '';
      extra = [...v.apps];
      keepDraft(i, PAGE, {});
    });
    const save = btn('btn btn-primary', T.act.save, () => void keep());
    const foot = h('footer', { class: 'pane-foot', hidden: true }, text, discard, save);
    async function keep() {
      if (asking) return;
      const sent = draft();
      asking = 'save';
      now();
      try {
        const r = await api.put(`/api/instances/${i}/proxy`, { ...sent, ...(sent.server != null && { server: wire(sent.server) }) });
        taken(r);
        // what was changed meanwhile stays a change
        keepDraft(i, PAGE, Object.fromEntries(Object.entries(draft()).filter(([key, x]) => !same(sent[key], x))));
        toast(receipt(r, instance(i)));
      } catch (e) {
        result = sent.server != null ? refused(e) : null;
        if (!result) toastError(e);
        else if (!signal.aborted) server.focus();
      }
      asking = '';
      now();
    }

    void read();

    return {
      body: [first, address, which],
      foot,
      update(inst) {
        needApps(inst); // the names and the pictures
        if (v && !asking && was !== summary(inst)) void read(); // changed from the command line
        const online = inst.status === 'online' && !inst.busy;
        const run = online ? inst.started_at_ms || inst.started_at || 'on' : 'off';
        if (packagesOf !== run) void readPackages(run);

        showIn(reading.el, !v && !bad);
        if (!v && !bad) reading.set({ ...progressOf(''), text: T.proxy.reading });
        const ready = !!v;
        for (const el of [flip.el.parentElement, address, which]) showIn(el, ready);
        if (!ready) {
          state.set(bad && { tone: 'err', title: bad.message, text: bad.advice, acts: [again] });
          showIn(foot, false);
          return;
        }

        state.set(stateOf(v, inst, online, asking === 'read' ? { ...again, text: T.proxy.testing } : again));
        flip.set(value('enabled'));

        if (document.activeElement !== server && server.value.trim() !== value('server')) server.value = value('server');
        attr(server, 'aria-invalid', result?.tone === 'err' ? 'true' : null);
        found.set(result ? result.text : T.proxy.addrTip);
        attr(found.el, 'class', 'tip' + (result ? ' is-' + result.tone : ''));
        auth.set(dropped && result && result.text !== T.proxy.auth ? T.proxy.auth : '');
        setText(test, asking === 'probe' ? T.proxy.testing : T.proxy.test);
        attr(sys, 'aria-disabled', asking ? 'true' : null);
        attr(test, 'aria-disabled', asking || !server.value.trim() ? 'true' : null);

        // the guest's apps, then the ones that are listed (or were) and are not among them
        const apps = value('apps');
        const known = packages || appsOf(i).filter((x) => !x.system);
        const has = new Set(known.map((x) => x.package));
        const all = [...known, ...extra.filter((pkg) => !has.has(pkg)).map((pkg) => ({ package: pkg, missing: !!packages }))];
        setText(which.firstChild, T.proxy.which(apps.length));
        keyed(list, rows, all, (x) => x.package, (x) => pick('checkbox', (on) => tick(x.package, on)), (x, app) => {
          const pkg = app.package;
          const name = appName(i, pkg) === pkg ? app.name || pkg : appName(i, pkg);
          const face = appsOf(i).find((q) => q.package === pkg)?.icon || '';
          if (x.face !== face + name) {
            x.face = face + name;
            x.lead.replaceChildren(appIcon({ name, package: pkg, icon: face }));
            x.lead.hidden = false;
          }
          x.set({ name, note: app.missing ? T.proxy.notIn : name === pkg ? '' : pkg, on: apps.includes(pkg) });
        });
        note.set(noList ? T.proxy.noList : all.length ? '' : packages ? T.app.noneHere : online ? '' : T.app.later);
        showIn(gms, apps.length > 0 && !apps.includes(GMS));
        wrongTip.set(wrong);
        attr(add, 'aria-invalid', wrong ? 'true' : null);
        attr(addIt, 'aria-disabled', add.value.trim() ? null : 'true');

        const n = Object.keys(draft()).length;
        const nextBoot = inst.engine_caps?.proxy_next_boot;
        showIn(foot, !!n);
        if (n) setText(text, (!inst.running ? T.save.changed : nextBoot ? T.proxy.changedNext : online ? T.proxy.changedNow : T.save.changed)(n));
        attr(discard, 'aria-disabled', asking === 'save' ? 'true' : null);
        attr(save, 'aria-disabled', asking ? 'true' : null); // keep() waits for whatever is on its way: said on the button
        attr(save, 'aria-busy', asking === 'save' ? 'true' : null);
      },
    };
  },
};

// The first line: what is saved, and how it does while the instance runs. again: the button that asks once more
function stateOf(v, inst, online, again) {
  const mark = online ? S.proxyMarks[inst.index] || v.mark : null;
  const n = v.apps.length;
  // the running one still has what was saved before
  const wait = mark?.tone === 'info' ? T.save.tagNext : '';
  if (!v.enabled) return { tone: 'idle', title: T.proxy.off, text: wait };
  if (!n) return { tone: 'warn', title: T.proxy.noApp, text: T.proxy.noAppNote };
  if (wait) return { tone: 'idle', title: T.proxy.picked(n), text: wait };
  if (mark?.unreachable) return { tone: 'err', title: T.proxy.bad, text: T.proxy.badNote(n), acts: [again] };
  if (mark?.tone === 'ok') return { tone: 'ok', title: T.proxy.on(n) };
  if (mark) return { tone: mark.tone, title: T.proxy.odd, text: mark.text, acts: [again] };
  return { tone: 'idle', title: T.proxy.later(n) };
}

function receipt(r, inst) {
  const text = (r.notes || []).join('\n');
  if (r.applied === 'failed') return { tone: 'err', title: T.proxy.okBad, text: r.error };
  if (r.applied === 'now' && r.mark?.tone === 'err' && !r.mark.unreachable) return { tone: 'warn', title: T.proxy.okBad, text: r.mark.text };
  if (inst?.engine_caps?.proxy_next_boot) return { title: inst.running ? T.save.next : T.save.ok, text };
  if (r.applied === 'now') return { title: T.proxy.okNow, text };
  if (r.applied === 'off') return { title: inst?.status === 'online' ? T.proxy.okNow : T.save.ok, text };
  return { title: T.proxy.okBoot, text };
}
