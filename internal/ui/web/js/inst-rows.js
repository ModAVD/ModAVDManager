// What can be done to an instance besides the two buttons on its card: the entries of its settings page (pane-settings.js).
// Which of them there are, what each says now, when it cannot be used and why. What the instance does not support is not
// here at all; what only needs it to be started or shut down is here and says so.
//
// An entry: {key, icon, label, value: what it is set to, note: a line under the name, title, disabled, dirty: changed there and
// not saved, run}, or with items instead of run: the actions behind it, {label, icon, disabled, hint, title, run}. One action
// is done at once, of several the user picks from a menu. An entry that has become a page of the panel has page instead: the name of that page.

import { T } from './copy.js';
import { S, hostCan, ksuOffered, instanceArchiveOffered } from './store.js';
import { can, declares, engineCapsOf, isSharedDisk, canShowWindow, canCloseWindow } from './enginecaps.js';
import { label, diskUsage } from './format.js';
import * as A from './actions.js';
import { openPane } from './pane.js';
import { bootGate, bootGateFetch, bootGateHint } from './bootgate.js';
import { viewState, look, appsLook, HOLDS } from './cardlook.js';
import { markOf } from './proxy.js';
import { changed, draftOf, saved, valueOf } from './edits.js';

const $apk = () => document.getElementById('apkInput');

// the one file input of the page: the instance it was opened for is kept on it
export function initApkInput() {
  $apk().addEventListener('change', () => {
    const file = $apk().files[0];
    $apk().value = '';
    if (file) A.install(Number($apk().dataset.index), file);
  });
}

// noApk: why no APK can be installed now, '' when one can
export function noApk(inst, v = viewState(inst)) {
  if (inst.status !== 'online') return T.card.apkOff;
  return v.held || v.key === 'stopping' ? T.menu.wait : v.kind || inst.busy ? T.menu.taken : '';
}

// 安装 APK… in the menu of the row of apps
export function apkItem(inst, v) {
  const why = noApk(inst, v);
  return { label: T.menu.apk, icon: 'apk', disabled: !!why, title: why, run: () => pickApk(inst.index) };
}

export function pickApk(i) {
  if (S.info?.apk_dialog) return void A.pickInstall(i);
  $apk().dataset.index = String(i);
  $apk().click();
}

// 开机; while the execution bridge could not be updated, its page instead: it says what putting it back or turning it off does
export function startOrRestore(inst) {
  if (!inst.bridge_recovery || inst.bridge_retry) return void A.start(inst.index);
  openPane({ id: inst.index, page: 'bridge', field: 'go' });
}

// held: 关机 was clicked and can still be taken back: the server takes nothing else until it is done or taken back.
// taken: something is being done to it. off: what changes the whole instance has to wait.
export function stateOf(inst) {
  const v = viewState(inst);
  const held = !!v.held;
  const taken = held || !!v.kind;
  const off = taken || ['starting', 'stopping', 'creating', 'createfail'].includes(v.key);
  return { v, held, taken, off, running: !!inst.running || v.key === 'starting' };
}

// ---- the large buttons on top
export function quickRows(inst) {
  const i = inst.index;
  return [
    { key: 'apps', icon: 'apk', label: T.page.apps, page: 'apps' },
    !!S.list?.game_import_supported && { key: 'import', icon: 'import', label: T.page.import, page: 'import' },
    hostCan('open_folders') && { key: 'folder', icon: 'folder', label: T.act.folder, run: () => A.openFolder('instance', i) },
    windowRow(inst),
  ].filter(Boolean);
}

// With or without the emulator's window, one button for both: 后台开机 while the instance is off (grey until it has started),
// then its window on and off without a restart. Android 14 draws its window in the emulator itself: nothing to switch there.
function windowRow(inst) {
  if (inst.status !== 'online') {
    const start = powerRow(inst);
    return { key: 'window', icon: 'monitorOff', label: T.act.bare, disabled: start.force || start.disabled, title: start.force ? T.menu.taken : start.title, run: start.run };
  }
  const bare = inst.window === false;
  if (inst.engine !== 'next' || !(bare ? canShowWindow(inst) : canCloseWindow(inst))) return null;
  const { v, taken } = stateOf(inst);
  const busy = taken || v.key !== 'online'; // also while something else than this page shuts it down
  return { key: 'window', icon: bare ? 'window' : 'monitorOff', label: bare ? T.act.win : T.act.winOff, disabled: busy || A.isSwitching(inst.index),
    title: busy ? T.menu.taken : bare ? T.stage.winOnWhy : T.stage.winOffWhy, run: () => A.switchWindow(inst.index) };
}

// the storage of it can be given another limit
export const canGrow = (inst) => can(inst, 'change') && (!engineCapsOf(inst) || !!engineCapsOf(inst).disk?.grow);
// where no device can be chosen, one that came with a copied instance can still be taken back
const hasModels = (inst) => can(inst, 'change') && inst.engine === 'next' && typeof inst.config?.device_profile === 'string'
  && (declares(inst, 'device_profile') || saved(inst, 'device_profile') !== 'default');

// ---- 更多. read is what the page has asked the server for: {scheme: the name of the key mapping in use, model: that of the
// chosen device, boss: this manager has boss keys}
export function moreRows(inst, read = {}) {
  const i = inst.index;
  const { taken } = stateOf(inst);
  const proxy = inst.app_proxy;
  const shared = isSharedDisk(inst.data_space);
  const edited = changed(inst); // on those pages, and not saved yet
  return [
    S.list?.keymap_supported && can(inst, 'keymap') && { key: 'keymap', icon: 'keymap', label: T.page.keymap, value: read.scheme,
      disabled: taken, title: taken ? T.menu.taken : '', page: 'keymap' },
    can(inst, 'appProxy') && { key: 'proxy', icon: 'cat', label: T.page.proxy,
      value: markOf(inst)?.unreachable ? T.val.broken : proxy?.enabled ? T.unit.apps(proxy.apps || 0) : T.val.off,
      dirty: Object.keys(draftOf(i, 'proxy')).length > 0, page: 'proxy' },
    (can(inst, 'compact') || canGrow(inst)) && { key: 'disk', icon: 'disk', label: T.page.disk,
      value: shared || inst.data_space?.host_bytes >= 0 ? diskUsage(inst.data_space) : '', dirty: edited.includes('data_limit'), page: 'disk' },
    // on Windows a key that is set can be seen and changed also while there is no tray icon
    can(inst, 'change') && (read.boss || (inst.boss_key && hostCan('windows_features'))) && { key: 'boss', icon: 'eyeOff', label: T.page.boss, value: inst.boss_key || T.val.noKey, page: 'boss' },
    hasModels(inst) && { key: 'model', icon: 'phone', label: T.page.model, value: read.model,
      dirty: edited.some((key) => key === 'device_profile' || Object.hasOwn(T.model.fields, key)), page: 'model' },
    instanceArchiveOffered() && inst.engine === 'next' && { key: 'export-instance', icon: 'file', label: T.job['export-instance'],
      disabled: shared || inst.status !== 'offline' || inst.initialized === false || taken || !!inst.busy,
      note: shared ? T.disk.detach(i) : '',
      title: shared ? T.disk.detach(i) : inst.status !== 'offline' ? T.archive.off : (taken || inst.busy) ? T.menu.taken : '',
      run: async () => (await import('./instance-archive.js')).openInstanceArchive(i) },
    inst.engine === 'next' && can(inst, 'clone') && { key: 'clone', icon: 'copy', label: T.page.clone, page: 'clone' },
  ].filter(Boolean);
}

// What there is to say under 应用安装器: what the other choice is going to do, or why the chosen one is not there.
export function installerNote(inst) {
  const want = valueOf(inst, 'next_installer');
  const { actual, reason, failed } = inst.installer || {};
  if (want !== saved(inst, 'next_installer')) return want === 'installerx' ? T.installer.on : T.installer.off;
  if (failed) return reason === 'boot_failed' ? T.installer.boot : T.installer.bad;
  if (reason === 'module_disabled' && inst.config?.next_installer === 'installerx') return T.installer.why.module_disabled;
  if (want === 'stock') return actual === 'installerx' ? T.installer.back : '';
  return actual === 'stock' ? T.installer.why[reason] || T.installer.later : ''; // not known while it starts
}

// ---- 系统
export const hasRoot = (inst) => inst.engine === 'next' && !!inst.next_app_root && declares(inst, 'app_root');
// The execution bridge: where there is something to know or do about it: an update of it that failed, one that can be turned
// off (the new engine), or one that was turned off (Android 14, where it is there by itself).
export const hasBridge = (inst) => can(inst, 'bridge') && !!(inst.bridge_recovery || (inst.engine === 'next' ? inst.bridge && inst.bridge !== 'off' : inst.bridge === 'off'));

export function systemRows(inst) {
  const root = inst.next_app_root;
  return [
    hasRoot(inst) && { key: 'root', icon: 'lock', label: T.page.root, value: root.unreadable || root.settings_invalid ? '' : root.enabled ? T.val.on : T.val.off, note: rootNote(root), page: 'root' },
    // only where the root has its files or can get them (ksuOffered); an instance that has it, or something of it, keeps the way back
    can(inst, 'kernelsu') && (inst.kernelsu || inst.kernelsu_partial || ksuOffered()) && { key: 'ksu', icon: 'shield', label: T.page.ksu, value: inst.kernelsu ? T.val.enabled : T.val.disabled, page: 'ksu' },
    can(inst, 'store') && { key: 'play', icon: 'bag', label: T.page.play, value: inst.play_store ? T.val.yes : inst.play_store_partial ? T.val.part : T.val.no, page: 'play' },
    can(inst, 'gles') && { key: 'gles', icon: 'screen', label: T.page.gles, value: inst.gles32 ? '3.2' : '3.1', page: 'gles' },
    hasBridge(inst) && { key: 'bridge', icon: 'swap', label: T.page.bridge, value: inst.bridge_recovery ? T.val.failed : inst.bridge === 'off' ? T.val.unused : T.val.enabled, page: 'bridge' },
    { key: 'info', icon: 'info', label: T.page.info, page: 'info' },
  ].filter(Boolean);
}

const rootNote = (state) => (state.unreadable ? T.root.unread : state.settings_invalid ? (state.cleanup_pending ? T.root.wrongLeft : T.root.wrong)
  : state.blocked ? T.menu.ksu : state.cleanup_pending ? T.root.leftNote : ''); // without KernelSU no start takes anything back

// the card's look, with what keeps this computer from starting it
function lookOf(inst, v) {
  const gate = bootGate(inst);
  return look(inst, v, { gate: gate && { fetch: bootGateFetch(gate), why: bootGateHint(gate) } });
}
// what 打开 of one of its apps does now, and why not: the same as on the card (cardlook.js)
export const appsNow = (inst) => { const v = viewState(inst); return appsLook(inst, v, lookOf(inst, v)) || { act: '', why: '' }; };

// ---- 后台开机 and 强制关机

// What there is to do now: 强制关机 (force; at the end of the page) while the instance is on or on its way, 后台开机 (windowRow)
// while it is off.
export function powerRow(inst) {
  const { v, held, running } = stateOf(inst);
  // Export and copy take the start, stop and bridge locks even though the instance stays off.
  const busyOff = inst.status === 'offline' && !inst.running && (HOLDS.has(v.kind) || inst.busy === 'bridging');
  if (!busyOff && (running || held || v.key === 'stopping')) {
    // 正在关机 only because the guest stopped answering and nobody is stopping it (InstanceInfo.closing_itself): a window
    // closed, Android powered off, or an emulator that hangs and is no longer ended for it, for as long as it hangs
    // (ModAVD/ModAVD#352). 强制关机 stays open then; a stop that we, the command line or another process run keeps it
    // grey. A job of this page other than a start would only get busy back, so it keeps it grey too.
    const selfClosing = v.key === 'stopping' && inst.closing_itself === true && (!v.kind || v.kind === 'start');
    return { force: true, disabled: held || !running || (v.key === 'stopping' && !selfClosing), title: '', run: () => A.stop(inst.index, true) };
  }
  // the same judgment as the card's 开机. While the bridge has to be put back first, only the card's button does it
  const { power } = lookOf(inst, v);
  const mend = !!inst.bridge_recovery && !inst.bridge_retry;
  const disabled = power.act !== 'start' || !!power.off || mend;
  return { force: false, disabled, title: !disabled ? T.card.bareWhy : power.why || (inst.legacy_next_image ? T.card.old : mend ? T.menu.mended : T.menu.taken),
    run: () => A.start(inst.index, true) };
}

// What 删除 asks: {ok: it can be deleted now, text, yes: the word on the button, disabled, run: what has to be done first}
export function removal(inst) {
  const i = inst.index;
  const { v, held, taken, running } = stateOf(inst);
  if (held || v.key === 'stopping') return { text: T.multi.delOn, yes: T.st.stop, disabled: true };
  if (HOLDS.has(v.kind) || (taken && !running)) return { text: T.multi.delBusy, yes: T.act.del, disabled: true };
  if (!running) return { ok: true, text: T.set.delAsk(label(inst)), yes: T.act.del };
  const { power } = look(inst, v);
  const soon = power.act === 'stop-soon';
  if (soon || v.key !== 'starting') return { text: T.multi.delOn, yes: T.act.stop, run: () => (soon ? A.stopSoon(i) : A.stop(i)) };
  return { text: T.set.delBoot, yes: T.act.stopBoot, disabled: !!power.off, run: () => A.stop(i) };
}
