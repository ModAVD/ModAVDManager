// What the page remembers between two runs: how the cards lie, which apps are on them, and which notices and failures have
// been looked at. The back end keeps it for this user and this installation (GET / PUT /api/page-state): the manager listens on
// another port every time, so the browser's own storage would be empty. Nobody is bothered when it cannot be read or saved: the
// page goes by its defaults.

import { api } from './api.js';
import { update } from './store.js';

const PATH = '/api/page-state';
const SEEN_MAX = 200; // the server's limits: how many keys, and how long one is
const KEY_MAX = 300;
const APPS_MAX = 200; // for one instance
const SAVE_MS = 300;
const PREVIEW_FPS = [15, 30, 60];

let asked = false;
let known = true; // false while the page waits for the answer: a second at most
let layout = null; // a change that is not saved yet
let touched = false; // the layout was changed on this page: an answer that comes later does not undo that
let fps = PREVIEW_FPS[0];
let fpsChange = null;
let fpsTouched = false;
let seen = new Set(); // oldest first
let added = new Set(); // the changes of it that are not saved yet
let dropped = new Set();
let answered = false; // the saved state has been read
let chosen = {}; // index -> the packages the user wants on its card
let chosenChanged = false;
let timer = 0;
let last = Promise.resolve(); // one save after the other

const cut = (key) => (key.length > KEY_MAX ? [...key].slice(0, KEY_MAX).join('') : key);

// loadPageState asks once. take(layout) gets the saved one, also when it comes late; the promise is done after a second at
// the latest, answer or not.
export function loadPageState(take, wait = 1000) {
  known = false;
  asked = true;
  const reading = api.get(PATH).then((state) => {
    seen = new Set([...(state.seen || []), ...seen]);
    chosen = { ...state.apps, ...chosen };
    answered = true;
    if (chosenChanged) later();
    if (!fpsTouched && PREVIEW_FPS.includes(state.preview_fps) && fps !== state.preview_fps) {
      fps = state.preview_fps;
      update();
    }
    if (state.layout && !touched) take(state.layout);
  }).catch(() => {});
  addEventListener('pagehide', () => save(true));
  return Promise.race([reading, new Promise((done) => setTimeout(done, wait))]).then(() => { known = true; });
}

export function saveLayout(now) {
  if (!asked) return; // a host with its own cards: there is nothing of ours to ask
  layout = now;
  touched = true;
  later();
}

// The target is for the enlarged desktop preview only, not the emulator's own frame rate.
export const previewFPS = () => fps;
export function choosePreviewFPS(value) {
  fps = value;
  fpsTouched = true;
  fpsChange = value;
  if (asked) later();
  update();
}
export const previewFPSChoices = PREVIEW_FPS;

// isSeen: also while it is not known, so that nothing is shown that goes away again at once
export const isSeen = (key) => !known || seen.has(cut(key));

// see: these have been looked at. The newest are at the end and the oldest go.
export function see(keys) {
  for (const key of keys.map(cut)) {
    for (const set of [seen, added, dropped]) set.delete(key);
    seen.add(key);
    added.add(key);
  }
  seen = new Set([...seen].slice(-SEEN_MAX));
  if (asked) later();
}

// unsee: what these were about is over, so the next time is news again
export function unsee(keys) {
  const gone = keys.map(cut).filter((key) => seen.delete(key));
  for (const key of gone) {
    added.delete(key);
    dropped.add(key);
  }
  if (gone.length && asked) later();
}

// forget what was seen and chosen of the instances that are not among these numbers any more: a new one may get the number of
// one of them. A key about an instance starts with its number and a colon.
export function forgetOthers(numbers) {
  chosen = Object.fromEntries(Object.entries(chosen).filter(([i]) => numbers.includes(Number(i))));
  unsee([...seen].filter((key) => /^\d+:/.test(key) && !numbers.includes(parseInt(key, 10))));
}

// chosenApps: the packages the user wants on the card of instance i, in his order; null when he has not chosen any yet (an
// empty list is a choice)
export const chosenApps = (i) => chosen[i] || null;

export function chooseApps(i, packages) {
  chosen = { ...chosen, [i]: packages.slice(-APPS_MAX) };
  chosenChanged = true;
  if (asked) later();
}

function later() {
  clearTimeout(timer);
  timer = setTimeout(() => save(), SAVE_MS);
}

function save(leaving = false) {
  clearTimeout(timer);
  const put = () => {
    const now = { layout, see: [...added].slice(-SEEN_MAX), unsee: [...dropped].slice(-SEEN_MAX), preview_fps: fpsChange };
    // saved as a whole, so not before it is known what was chosen earlier
    if (chosenChanged && answered) now.apps = chosen;
    const body = Object.fromEntries(Object.entries(now).filter(([, v]) => (Array.isArray(v) ? v.length : v)));
    if (!Object.keys(body).length) return undefined;
    if (now.apps) chosenChanged = false;
    layout = null;
    fpsChange = null;
    added = new Set();
    dropped = new Set();
    // not saved: it goes along with the next change
    return api.put(PATH, body, { keepalive: leaving }).catch(() => {
      layout ||= now.layout;
      fpsChange ??= now.preview_fps;
      chosenChanged ||= !!now.apps;
      added = new Set([...now.see.filter((key) => !dropped.has(key)), ...added]);
      dropped = new Set([...now.unsee.filter((key) => !added.has(key)), ...dropped]);
    });
  };
  if (leaving) put();
  else last = last.then(put);
}
