// The apps of the instances, for the cards and whatever else shows them: the names and the icons the back end keeps (GET
// /api/instances/{i}/apps), and which of them the user has on a card. Opening one: openApp (actions.js); whether that can be
// done now: appsLook (cardlook.js).

import { api } from './api.js';
import { h } from './dom.js';
import { update } from './store.js';
import { chooseApps, chosenApps } from './pagestate.js';

const RETRY_MS = 30000;
const lists = new Map(); // index -> {apps, boot (the one they were asked in), old (ask again), fresh (from the guest), asking, next
// (not before), waits, sent (requests so far), read (the last of them answered with no reading of the guest under way)}

export const appsOf = (i) => lists.get(i)?.apps || [];
// what is known of them: 'ing' (being read), 'bad' (that did not work, it is tried again), 'none' (nobody has read them yet: it
// has not run since the manager can do that), or '' (they are what appsOf says)
export function appsState(i) {
  const { asking, reading, bad, at } = lists.get(i) || {};
  return bad ? 'bad' : at ? '' : asking || reading || at == null ? 'ing' : 'none';
}
const has = (i, pkg) => appsOf(i).some((x) => x.package === pkg);
export const appName = (i, pkg) => appsOf(i).find((x) => x.package === pkg)?.name || pkg;

function listOf(i) {
  if (!lists.has(i)) lists.set(i, { apps: [], boot: null, old: true, asking: false, next: 0, waits: new Set(), sent: 0, read: 0 });
  return lists.get(i);
}

// needApps: called with every update by what shows the apps of an instance. It asks the first time, after a change
// (appsChanged) and once in every boot: after a start from the command line the back end reads the apps when it is asked.
export function needApps(inst) {
  const i = inst.index;
  const boot = inst.status === 'online' && !inst.busy && !inst.adb_unavailable ? inst.started_at_ms || inst.started_at || '' : null;
  const list = listOf(i);
  if (list.asking || Date.now() < list.next || !(list.old || (boot != null && boot !== list.boot))) return;
  void load(i, list, boot);
}

async function load(i, list, boot) {
  const query = list.fresh ? '?fresh=1' : '';
  Object.assign(list, { asking: true, old: false, fresh: false });
  const n = ++list.sent;
  try {
    const got = await api.get(`/api/instances/${i}/apps${query}`);
    Object.assign(list, { apps: got.apps || [], at: got.at || '', reading: !!got.reading, bad: false });
    if (!got.reading) list.read = n;
    list.next = 0;
    if (boot != null) list.boot = boot;
  } catch {
    Object.assign(list, { old: true, bad: true, next: Date.now() + RETRY_MS });
  }
  list.asking = false;
  for (const look of [...list.waits]) look();
  if (list.waits.size && list.old && !list.next) return load(i, list, boot);
  update();
}

// appNamed: done when the name of an app is known, when a list asked for from now on is complete without it (an input method
// or a plug-in has no entry on the desktop; the guest could not be read), or after ms: of one that was just installed the back
// end hears it a moment after the installation is over (it says so: appsChanged).
export function appNamed(i, pkg, ms = 5000) {
  if (has(i, pkg)) return Promise.resolve();
  const list = listOf(i);
  const before = list.sent;
  return new Promise((done) => {
    const end = () => { clearTimeout(timer); list.waits.delete(look); done(); };
    const look = () => { if (has(i, pkg) || list.read > before) end(); };
    const timer = setTimeout(end, ms);
    list.waits.add(look);
    Object.assign(list, { old: true, next: 0 }); // a request on its way may be answered with the list of before
    if (!list.asking) void load(i, list, null);
  });
}

// appsChanged: the apps of this instance, or of any (no number), may be others now. They are read again where they are shown.
export function appsChanged(i) {
  for (const [index, list] of lists) {
    if (i != null && i !== index) continue;
    Object.assign(list, { old: true, next: 0 });
    if (list.waits.size && !list.asking) void load(index, list, null);
  }
  update();
}

// readApps: have the guest asked again, for what was installed or uninstalled inside it. What is known stays until there is news.
export function readApps(i) {
  Object.assign(listOf(i), { old: true, next: 0, fresh: true });
  update();
}

// only these instances are there: a new one may get the number of one that is gone
export function keepApps(numbers) {
  for (const i of [...lists.keys()]) if (!numbers.includes(i)) lists.delete(i);
}

// ---- on the card

// cardApps: what the user has chosen, in his order; before he has, the apps he installed, in the order of the list. One that
// is uninstalled is not shown, and is there again when it comes back.
export function cardApps(i) {
  const apps = appsOf(i);
  const chosen = chosenApps(i);
  return chosen ? chosen.map((pkg) => apps.find((x) => x.package === pkg)).filter(Boolean) : apps.filter((x) => !x.system);
}

// toggleApp puts an app on the card or takes it off, and answers whether it is there now
export function toggleApp(i, pkg) {
  const now = chosenApps(i) || cardApps(i).map((x) => x.package);
  const on = !now.includes(pkg);
  chooseApps(i, on ? [...now, pkg] : now.filter((x) => x !== pkg));
  update();
  return on;
}

// ---- the picture

// appIcon: the icon of an app, its corners cut by the style (.app-ic); without one, or when it cannot be loaded, a letter: the
// first of the name, or of the last part of a package name
export function appIcon({ name, package: pkg, icon }) {
  const el = h('span', { class: 'app-ic', 'aria-hidden': 'true' });
  const letter = () => {
    el.className = 'app-ic is-letter';
    el.textContent = name && name !== pkg ? [...name][0] : pkg.split('.').at(-1)[0].toUpperCase();
  };
  if (icon) el.append(h('img', { src: '/api/app-icons/' + icon, alt: '', draggable: 'false', onerror: letter }));
  else letter();
  return el;
}
