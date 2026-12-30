// The update of ModAVD (internal/ui/API.md 更新): what the settings page says about it and does. No DOM of its own but the mark in the
// top bar; the page is pane-manager.js.

import { S, update, hostCan } from './store.js';
import { T } from './copy.js';
import { api } from './api.js';
import { activeJob, latestJob, startJob } from './diagnostics.js';

const ver = (v) => (v ? v.replace(/^v/, '') : '');
let pending = null; // {kind: check | install | settings | channel | proxy | github_mirror, source, channel} while a request is on its way
let refused = null; // {kind, error}: the last one was refused
let handoffResult = null;

export function loadUpdate() {
  return api.get('/api/update').then(onUpdate).catch(() => {});
}

export function onUpdate(v) {
  S.update = v;
  claimHandoff(v.handoff);
  update();
}

// Keep the restart result on this page after the server broadcasts that it has been claimed.
const handoffClaims = new Set();
async function claimHandoff(x) {
  if (!x?.id || handoffClaims.has(x.id)) return;
  handoffClaims.add(x.id);
  try {
    const claimed = await api.post('/api/update/handoff/take', { id: x.id });
    if (claimed) {
      handoffResult = claimed;
      update();
    }
  } catch {
    handoffClaims.delete(x.id);
  }
}

// 可更新 next to the version in the top bar: it opens 设置 at the update
export function renderUpdatePill(pill) {
  const v = S.update;
  pill.hidden = !v?.update_available;
  if (!pill.hidden) pill.title = T.top.newer(ver(v.latest_version));
}

// ---- what is asked of the server, one at a time
const leaving = () => !!latestJob('update')?.result?.handoff; // the new version is being put in place: this window is about to close
const taken = () => !!pending || !!S.update?.checking || !!activeJob('update') || leaving();
export const updateBusy = () => !S.update || taken();
// nothing to ask or to press here: the platform has no update, or the root is not the Linux package that this manager could replace
export const updateByHand = () => !hostCan('update') || !!(S.update?.linux_package && !S.update.can_install);

async function run(request, action) {
  if (taken()) return false;
  pending = request;
  refused = null;
  update();
  try {
    await action();
    return true;
  } catch (error) {
    refused = { kind: request.kind, error };
    return false;
  } finally {
    pending = null;
    update();
  }
}

export const checkUpdate = () => run({ kind: 'check' }, () => api.post('/api/update/check').then(onUpdate));
// confirmed: the running instances the user agreed to have shut down. One that was started since is not among them: the server
// shuts down nothing then
export const installUpdate = (confirmed) => (installable(S.update) ? run({ kind: 'install' }, () => startJob(api.post('/api/update/apply', { confirmed, ...(S.update.linux_package && { package_id: S.update.package_id }) }))) : false);
async function save(body, kind = 'settings') {
  const done = await run({ kind, source: body.source, channel: body.channel }, () => api.post('/api/update/settings', body).then(onUpdate));
  // A version check never contacts the GitHub download mirror.
  if (done && kind !== 'github_mirror') void checkUpdate();
  return done;
}
export const setSource = (source) => save({ source });
export const setChannel = (channel) => save({ channel }, 'channel');
// the credential of the source that is chosen; empty: cleared
export const setKey = (value) => save({ [sourceNow().mirror ? 'cdk' : 'github_token']: value });
export const setUpdateAddress = (field, value) => save({ [field]: value }, field);
export const addressError = (field) => refused?.kind === field ? refused.error : null;

// the update channel, which belongs to this root: {channel, error: saving was refused, back: the preview that is still installed
// after going back to releases}
export function channelNow() {
  const v = S.update;
  const channel = pending?.channel || v?.channel || 'stable';
  const cur = ver(v?.current_version);
  return { channel, error: addressError('channel'), back: channel === 'stable' && cur.includes('-beta.') ? cur : '' };
}

const installable = (v) => !!(v?.can_install && v.updatable && !v.updater_upgrade_required && (v.update_available || v.prepared_update));

// ---- what the page shows
// the source: {source, mirror, set: a credential is saved, tail: its last four characters, error: saving was refused}
export function sourceNow() {
  const v = S.update;
  const source = pending?.source || v?.source || 'github';
  const mirror = source === 'mirrorchyan';
  return { source, mirror, set: !!(mirror ? v?.cdk_set : v?.github_token_set), tail: (mirror ? v?.cdk_tail : v?.github_token_tail) || '', error: refused?.kind === 'settings' ? refused.error : null };
}

// updateNow: {is, …}, the first that holds of
//   run     it is downloaded and prepared: job           leave   the new one is being put in place
//   start   asked for                                    check   the source is asked
//   bad     the source could not be asked: error, can    fail    the update did not go through: error
//   min     another version has to come first: min, advice
//   has     there is a new one: latest, size, can (it can be installed from here), why (not)
//   missing the engine is incomplete and neither the source nor a staged package can repair it
//   new     there is none; done: the version that was just installed; why
// cur: the version that is installed, empty when it cannot be told. repair: the server's message for an incomplete engine.
// ahead: a higher version that only GitHub has yet. warning: what the last task had to say
export function updateNow() {
  const v = S.update;
  const job = activeJob('update');
  const last = latestJob('update');
  const canceled = last?.state === 'canceled';
  const prepared = v?.prepared_update && !v.update_available;
  const now = { cur: ver(v?.current_version), latest: ver(prepared ? v.prepared_version : v?.latest_version), ahead: ver(v?.github_newer),
    repair: (v?.engine_damaged && v.message) || '', warning: canceled ? '' : (job || last)?.warnings?.at(-1) || '' };
  if (job) return { ...now, is: job.progress?.step === 'handoff' ? 'leave' : 'run', job };
  if (leaving()) return { ...now, is: 'leave' };
  if (pending?.kind === 'install') return { ...now, is: 'start' };
  if (!v || v.checking || pending?.kind === 'check') return { ...now, is: 'check' };
  const handoff = handoffResult && !handoffResult.ok ? handoffResult.error || handoffResult : v.last_update_failure;
  const error = refused?.kind === 'check' ? refused.error : v.error;
  if (error && refused?.kind !== 'install') return { ...now, is: 'bad', error, can: installable(v) };
  const failed = refused?.kind === 'install' ? refused.error : canceled ? null : last?.error || handoff;
  if (failed) return { ...now, is: 'fail', error: failed, can: installable(v) };
  if (v.updater_upgrade_required) return { ...now, is: 'min', min: ver(v.required_updater), advice: v.advice || '' };
  const why = !v.can_install ? T.upd.cannot : v.not_updatable_reason ? [v.not_updatable_reason, v.advice].filter(Boolean).join('\n') : '';
  if (now.latest && (v.update_available || v.prepared_update)) return { ...now, is: 'has', size: prepared ? 0 : v.latest_size || 0, can: installable(v), why };
  if (v.checked && v.engine_damaged) return { ...now, is: 'missing', why };
  return { ...now, is: 'new', checked: !!v.checked, done: handoffResult?.ok && handoffResult.updated ? ver(handoffResult.version) : '', why };
}
