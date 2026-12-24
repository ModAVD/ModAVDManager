// 手机访问 as this computer's page knows it: S.phone is the PhoneView of internal/ui/API.md, from GET /api/phone, the phone
// event and the answer to every change. The page itself is pane-phone.js; what the status line says is in notices.js.

import { S, update } from './store.js';
import { api } from './api.js';
import { toastError } from './ui.js';

let last = ''; // most answers say what is known already (the page asks every 20 seconds): nothing is drawn for them
export function onPhone(view) {
  const text = JSON.stringify(view);
  if (S.phone && text === last) return view;
  last = text;
  S.phone = view;
  update();
  return view;
}
export const loadPhone = () => api.get('/api/phone').then(onPhone).catch(() => { /* asked again when the event stream is back */ });
// this computer can do it: the entry in the top bar is there
export const phoneSupported = () => !!S.phone && S.phone.error !== 'unsupported';

const device = (id) => '/api/phone/devices/' + encodeURIComponent(id);
export const setPhone = (body) => api.put('/api/phone', body).then(onPhone);
export const allowNetwork = (id, allow) => api.post('/api/phone/network', { id, allow }).then(onPhone);
export const setControl = (id, control) => api.patch(device(id), { control }).then(onPhone);
export const removePhone = (id) => api.del(device(id)).then(onPhone);
export const restorePhone = (id) => api.post(device(id) + '/restore').then(onPhone);
// what is over meanwhile needs no word: only what is shown was old
const orGone = (e) => (e.code === 'not_found' ? loadPhone() : toastError(e));
export const cutPhone = (id) => api.post(device(id) + '/disconnect').then(onPhone).catch(orGone);
export const refusePhone = (id) => api.post(`/api/phone/request/${encodeURIComponent(id)}/refuse`).then(onPhone).catch(orGone);

export const answerFar = (id, allow) => api.post('/api/phone/confirm/' + encodeURIComponent(id), { allow }).then(onPhone).catch(orGone);

// the remote access module (S.phone.remote): there is none until the user has imported a file
export const importModule = (file) => {
  const form = new FormData();
  form.append('file', file, file.name);
  return api.post('/api/phone/remote', form).then(onPhone);
};
export const setModule = (body) => api.patch('/api/phone/remote', body).then(onPhone);
export const removeModule = () => api.del('/api/phone/remote').then(onPhone);

// 482 716
export const spaced = (code) => code.slice(0, 3) + ' ' + code.slice(3);
// ms until something runs out, by the clock of this computer, which is the server's too
export const leftOf = (at) => Math.max(0, Date.parse(at) - Date.now() || 0);

// ---- the codes
// The server gives codes only while a page shows them: it is told every 20 seconds, and right away when there is none
// (just switched on, used by a phone, run out, refused). After too many wrong tries it gives none to that: spent() then,
// and only renew() helps.
const EVERY = 20000;
let line = Promise.resolve(); // one after the other: a late "closed" must not undo the "open" that came after it
const pairing = (body) => {
  // keepalive: "closed" is still sent when the window goes right after the page
  const answer = line.then(() => api.post('/api/phone/pairing', body, { signal: AbortSignal.timeout(10000), keepalive: true })).then(onPhone);
  line = answer.catch(() => {});
  return answer;
};

// holdCodes(): a page that shows the codes is open. check() after every change and every second while they are seen; close()
// when it goes.
export function holdCodes() {
  let spent = false;
  let asking = false;
  let gone = false;
  let said = -Infinity; // when it was said last
  let pause = 0; // the least time until it is said again
  let told = false; // the server knows of this page: it has to hear that it is gone, also when phone access is off by then
  const say = async (body) => {
    if (gone || asking) return;
    asking = told = true;
    said = Date.now();
    try {
      const view = await pairing(body);
      const none = view.enabled && !view.pairing;
      if (none !== spent) update();
      spent = none;
      pause = leftOf(view.pairing?.expires_at) ? 0 : 1000; // a code in its last second is still the same one
    } catch (e) {
      pause = 5000;
      if (body.renew) toastError(e);
    } finally { asking = false; }
  };
  return {
    spent: () => spent,
    check() {
      const view = S.phone;
      if (!view?.enabled) {
        spent = false;
        said = -Infinity; // switched on again, it is said at once
        return;
      }
      const has = leftOf(view.pairing?.expires_at) > 0;
      if (has) spent = false;
      if (document.visibilityState === 'hidden') return; // nobody sees them: a minute later the server gives none any more
      const since = Date.now() - said;
      if (since >= EVERY || (!has && !spent && since >= pause)) void say({ open: true });
    },
    renew: () => say({ renew: true }),
    close() {
      gone = true;
      if (told) pairing({ open: false }).catch(() => { /* it forgets them by itself */ });
    },
    // the window goes: a request that is still sent then
    leave() { if (told) api.post('/api/phone/pairing', { open: false }, { keepalive: true }).catch(() => {}); },
  };
}
