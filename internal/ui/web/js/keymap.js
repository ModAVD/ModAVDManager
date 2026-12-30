// The key mapping of an instance: one document on the server, with a revision (internal/keymap/README.md), and what the
// emulator's window can do with it (capabilities). The pages 按键映射, 从其他模拟器导入 and 宏 (pane-keymap*.js) read it from here
// and change it through here, so they all show the same.
//
// Every change is saved at once. It is a function of the document, not a finished document: when somebody else has saved in
// between (the emulator's window has an editor too), the document is read again and the change is made to that one, unless
// what it is about is not the same any more.

import { usesWheelAim, usesExtendedKeys, needsMacroControls } from './keymap-bindings.js';
import { api, ApiError } from './api.js';
import { h, btn } from './dom.js';
import { T } from './copy.js';
import { S, instance, subscribe, update } from './store.js';
import { openDialog } from './ui.js';

export const MOST = 128; // schemes, and macros, of an instance
export const MAX_FILE = 8 * 1024 * 1024;

// ---- schemes
export const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);
export const byId = (list = [], id) => list.find((x) => x.id === id);
export const inUse = (doc) => (doc?.enabled && byId(doc.profiles, doc.activeProfileId)) || null;
export const usesBack = (profile) => !!profile?.bindings.some((b) => b.action.type === 'guestKey' && b.action.key === 'ESCAPE');
export const usesCursorSwipe = (profile) => !!profile?.bindings.some((b) => b.action.type === 'swipeToCursor');
export const needsLiveSelection = (profile) => usesBack(profile) || usesCursorSwipe(profile) || usesExtendedKeys(profile) || usesWheelAim(profile);
export const usesMacros = (profile) => !!profile?.bindings.some((b) => b.action.type === 'macroRef');
export const usersOf = (doc, macro) => doc.profiles.filter((p) => p.bindings.some((b) => b.action.macroId === macro.id));

// the picture the positions of a new scheme are measured on: the screen of the instance as it starts
export function reference(config = {}) {
  const { width, height, orientation } = config;
  const portrait = orientation === 'portrait';
  if (portrait === height > width) return { width, height, rotation: 0 };
  return { width: height, height: width, rotation: portrait ? 90 : 270 };
}

// the scheme was made for a screen of another shape
export function misfit(profile, config) {
  const v = profile?.viewport;
  const screen = reference(config);
  return !!v && !!screen.width && !!screen.height && (v.rotation !== screen.rotation ||
    Math.abs(v.width * screen.height - v.height * screen.width) > Math.max(v.width, v.height));
}

// a name nothing in the list has yet: 基建, 基建 2, 基建 3
export function freeName(name, list = []) {
  const taken = new Set(list.map((x) => x.name.toLowerCase()));
  if (!taken.has(name.toLowerCase())) return name;
  for (let n = 2; ; n++) {
    const tail = ' ' + n;
    const next = [...name].slice(0, 128 - tail.length).join('') + tail;
    if (!taken.has(next.toLowerCase())) return next;
  }
}

// the same keys at the same places doing the same, whatever it is called
const content = (profile, macros) => JSON.stringify([profile.viewport, profile.bindings.map(({ trigger, action }) => {
  const macro = action.type === 'macroRef' && byId(macros, action.macroId);
  return [trigger, macro ? { ...macro, id: '', name: '' } : action];
})]);
export const isThere = (doc, profile, macros) => profile.bindings.length > 0 && doc.profiles.some((p) => content(p, doc.macros) === content(profile, macros));

// ---- changes, and the ones that take them back
export const useScheme = (id, next = false) => (doc) => {
  if (id && !byId(doc.profiles, id)) return null;
  // Android 17: an older window cannot load these profiles even if the selection is off.
  const keep = next && needsLiveSelection(byId(doc.profiles, doc.activeProfileId)) ? '' : doc.activeProfileId;
  return { ...doc, enabled: !!id, activeProfileId: id || keep };
};
// back to the selection of before, while the one that was made stands
export const useAgain = (before, after) => (doc) => (doc.enabled !== after.enabled || doc.activeProfileId !== after.activeProfileId ? null
  : { ...doc, enabled: before.enabled, activeProfileId: before.activeProfileId });

// what an import has added, and the change that removes it while nothing of it was touched
export const addedTo = (before, after) => ({ profiles: after.profiles.filter((p) => !byId(before.profiles, p.id)), macros: (after.macros || []).filter((m) => !byId(before.macros, m.id)) });
export const without = ({ profiles, macros }) => (doc) => {
  if (!profiles.every((p) => same(byId(doc.profiles, p.id), p)) || !macros.every((m) => same(byId(doc.macros, m.id), m))) return null;
  if (byId(profiles, doc.activeProfileId)) return null; // in use by now
  const rest = { ...doc, profiles: doc.profiles.filter((p) => !byId(profiles, p.id)) };
  if (doc.macros) rest.macros = doc.macros.filter((m) => !byId(macros, m.id));
  return rest;
};

// swap: one scheme or macro (kind) as it was shown becomes another; swap back is its undo
export const swap = (kind, from, to) => (doc) => {
  const at = (doc[kind] || []).findIndex((x) => x.id === from.id);
  if (at < 0 || !same(doc[kind][at], from)) return null;
  return { ...doc, [kind]: doc[kind].with(at, to) };
};

// trade: swap it now; the answer is the undo. What the server has made of it counts, it may write the same differently
export async function trade(k, kind, from, to) {
  const { after } = await k.write(swap(kind, from, to));
  return () => k.write(swap(kind, byId(after[kind], from.id), from));
}

// ---- the document
const known = new Map(); // index -> what is known; it is there at once when a page is opened again
const conflict = (e) => e?.details?.reason === 'revision_conflict';

// with the instance its document goes: another one may get the number
subscribe(() => { for (const k of known.keys()) if (S.list && !instance(k)) known.delete(k); });

export function keymapOf(i) {
  if (!known.has(i)) known.set(i, make(i));
  return known.get(i);
}

function make(i) {
  const path = `/api/instances/${i}/keymap`;
  const k = { i, path, doc: null, caps: null, error: null, busy: 0 };
  let asked = 0; // an answer that was asked for before a change is not the news any more
  let line = Promise.resolve();

  const next = () => instance(i)?.engine === 'next';
  const has = (...features) => k.caps?.protocol === 1 && (!next() || k.caps.source === 'live') && features.every((f) => k.caps.execute?.includes(f) && k.caps.edit?.includes(f));
  k.canBack = () => has('guestKey.v1') && !!k.caps.guestKeys?.includes('ESCAPE');
  k.canWheelAim = () => next() && !!k.caps?.runtime && has('keymap.v1', 'wheelAim.v1');
  k.canExtendedKeys = () => next() && !!k.caps?.runtime && has('keymap.v1', 'extendedKeys.v1');
  k.canCursorSwipe = () => next() && !!k.caps?.runtime && has('keymap.v1', 'swipeToCursor.v1');
  // release: there is a macro that goes on when the key is let go
  k.canControls = () => next() && !!k.caps?.runtime && has('keymap.v2', 'macro.once.v2', 'macro.controls.v2');
  k.canMacro = (release = !!k.doc?.macros?.some((m) => m.onRelease), controls = !!k.doc && needsMacroControls(k.doc)) =>
    (!controls || k.canControls()) && next() && !!k.caps?.runtime && has('keymap.v2', 'macro.once.v2', ...(release ? ['macro.pressRelease.v2'] : []));
  // a scheme that can be neither chosen nor put back now: the server takes it only while the window says that it can do it
  k.locked = (profile) => (usesWheelAim(profile) && !k.canWheelAim()) || (usesExtendedKeys(profile) && !k.canExtendedKeys()) || (usesBack(profile) && !k.canBack()) || (usesCursorSwipe(profile) && !k.canCursorSwipe()) || (usesMacros(profile) && !k.canMacro());

  k.look = async (signal) => {
    const caps = await api.get(path + '/capabilities', { signal }).catch(() => null);
    if (signal?.aborted) return;
    k.caps = caps;
    update();
  };

  k.read = async (signal) => {
    const mine = ++asked;
    const [doc, caps] = await Promise.allSettled([api.get(path, { signal }), api.get(path + '/capabilities', { signal })]);
    if (mine !== asked || signal?.aborted) return;
    k.error = doc.reason || null;
    if (doc.value?.profiles) k.doc = doc.value;
    k.caps = caps.value ?? null;
    update();
  };

  // The window takes a while to notice a new document: ask it a few times.
  async function follow() {
    const mine = asked;
    for (const wait of [0, 700, 1500, 3000]) {
      if (wait) await new Promise((done) => { setTimeout(done, wait); });
      if (mine !== asked) return;
      await k.look();
      if (!k.caps?.runtime || applied(k)) return;
    }
  }

  // adopt: the document the server has answered to a change
  k.adopt = (doc) => {
    k.doc = doc;
    asked++;
    void follow();
    update();
  };

  // one after the other; send() makes the request from the document as it is then. The answer is that document (before) and
  // what the server has made of it (after): an undo compares these two, so that what was done elsewhere in between stays
  function turn(send, again = true) {
    const mine = line.then(async () => {
      k.busy++;
      update();
      try {
        let before = k.doc;
        let after;
        try { after = await send(); } catch (e) {
          if (!again || !conflict(e)) throw e;
          await k.read();
          before = k.doc;
          after = await send();
        }
        k.adopt(after);
        return { before, after };
      } finally {
        k.busy--;
        update();
      }
    });
    line = mine.catch(() => {});
    return mine;
  }
  const stop = () => { throw new ApiError(409, 'moved', T.keymap.moved); };
  // the revision is the one of the document that is sent: a draft of an older one is a conflict, with what to do about it
  const put = (doc, upgrade) => api.put(`${path}?revision=${doc.revision}${upgrade ? '&upgrade=2' : ''}`, doc);

  // write(change): change answers the document as it is to be, or null when that cannot be done to it any more
  k.write = (change, { upgrade = false } = {}) => turn(async () => {
    const doc = change(k.doc) || stop();
    return put({ ...doc, revision: k.doc.revision }, upgrade);
  });
  // save(doc): a finished document of this revision (the macro editor): a conflict is its own business
  k.save = (doc, upgrade = false) => turn(() => put(doc, upgrade), false);
  // post(action, …): a change the server makes. still(doc): whether it can still be made
  k.post = (action, { params = {}, body = new Blob([]), still = null } = {}) => turn(() => {
    if (still && !still(k.doc)) stop();
    return api.post(`${path}/${action}?${new URLSearchParams({ ...params, revision: k.doc.revision })}`, body);
  });
  // exported(what): the file of a scheme or a macro as it is saved
  k.exported = async (what) => {
    const get = () => api.get(`${path}/export?${new URLSearchParams({ ...what, revision: k.doc.revision })}`, { raw: true });
    try { return await get(); } catch (e) {
      if (e.status !== 409) throw e;
      await k.read();
      return get();
    }
  };
  return k;
}

// applied: the window says that it uses what is saved
export function applied({ doc, caps }) {
  const run = caps?.source === 'live' && caps.runtime;
  if (!run || !doc) return false;
  if (!doc.enabled) return run.state !== 'active';
  return run.state === 'active' && run.appliedRevision === doc.revision && run.activeProfileId === doc.activeProfileId;
}

// ---- files, and the question of the dialogs that are still there
export async function download(response, filename) {
  const url = URL.createObjectURL(response.blob ? await response.blob() : response);
  h('a', { href: url, download: filename }).click();
  setTimeout(() => URL.revokeObjectURL(url), 10000);
}
export const fileName = (name, kind) => `${name.replace(/[<>:"/\\|?*\p{Cc}]/gu, '_').slice(0, 80)}.modavd-${kind}.json`;

export function confirmChange(title, action) {
  return new Promise((resolve) => {
    let accepted = false;
    const ok = btn('btn btn-danger', action, () => { accepted = true; dialog.close(); });
    const dialog = openDialog({ title, alert: true, focus: '.btn-ghost', actions: { ok } });
    dialog.onClose.push(() => resolve(accepted));
  });
}
