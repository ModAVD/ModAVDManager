// What can be done to an instance besides the two buttons on its card: the entries of its settings page (pane-settings.js).
// Which of them there are, what each says now, when it cannot be used and why. What the instance does not support is not
// here at all; what only needs it to be started or shut down is here and says so.
//
// An entry: {key, icon, label, value: what it is set to, note: a line under the name, title, disabled, run}, or with items
// instead of run: the actions behind it, {label, icon, disabled, hint, title, run}. One action is done at once, of several
// the user picks from a menu. An entry that has become a page of the panel has page instead: the name of that page.

import { t } from './i18n.js';
import { T } from './copy.js';
import { h, icon } from './dom.js';
import { S, ksuOffered } from './store.js';
import { can, engineCapsOf } from './enginecaps.js';
import { label, shortBytes } from './format.js';
import * as A from './actions.js';
import { api } from './api.js';
import * as ui from './ui.js';
import { bootGate, bootGateFetch, bootGateHint, openBootGate } from './bootgate.js';
import { viewState, look, HOLDS } from './cardlook.js';
import { openProxy, markOf } from './proxy.js';
import { openLogs } from './viewer.js';
import { openPlayStore, openGSFID } from './playstore.js';
import { openKernelSU, openKernelSUModules } from './kernelsu.js';
import { openGLES32, GLES32_NOTE } from './gles32.js';
import { openStorage } from './storage.js';
import { openBossKey } from './boss-key.js';
import { openModel } from './model.js';
import { openClone } from './clone.js';
import { openInfo } from './info.js';

const $apk = () => document.getElementById('apkInput');

// the one file input of the page: the instance it was opened for is kept on it
export function initApkInput() {
  $apk().addEventListener('change', () => {
    const file = $apk().files[0];
    $apk().value = '';
    if (file) A.install(Number($apk().dataset.index), file);
  });
}

// 安装 APK…, here and in the menu of the row of apps
export function apkItem(inst, v) {
  const off = inst.status !== 'online';
  return { label: T.menu.apk, icon: 'apk', disabled: !!v.held || off || v.kind === 'install', title: off ? T.card.apkOff : '', run: () => pickApk(inst.index) };
}

function pickApk(i) {
  $apk().dataset.index = String(i);
  $apk().click();
}

// 开机; an instance whose execution bridge could not be updated asks first, then goes back to the old one and starts
export function startOrRestore(inst, explicit = false) {
  const i = inst.index;
  const next = inst.engine === 'next';
  if (!inst.bridge_recovery && !(next && explicit) || inst.bridge_retry && !explicit) return A.start(i);
  const ctl = ui.openDialog({
    title: next ? t('停用执行桥？') : t('恢复执行桥？'), cls: 'dlg-store', form: true,
    sub: label(inst),
    body: h('div', { class: 'dlg-body' }, h('p', { class: 'store-q', text: next ? t('将改用系统自带的版本并开机，应用和数据不受影响。停用后，需要通过命令行才能重新安装。') : t('将恢复到更新前的版本并开机，应用和数据不受影响。有新版本时会再次自动更新。') })),
    actions: { ok: h('button', { type: 'submit', class: 'btn btn-primary', text: next ? T.act.unbridge : T.act.mend }) },
    onSubmit() {
      ctl.close();
      A.restoreBridge(i);
    },
  });
}

// held: 关机 was clicked and can still be taken back: the server takes nothing else until it is done or taken back.
// taken: something is being done to it. off: what changes the whole instance has to wait.
function stateOf(inst) {
  const v = viewState(inst);
  const held = !!v.held;
  const taken = held || !!v.kind;
  const off = taken || ['starting', 'stopping', 'creating', 'createfail'].includes(v.key);
  return { v, held, taken, off, running: !!inst.running || v.key === 'starting' };
}

// ---- the large buttons on top
export function quickRows(inst) {
  const i = inst.index;
  const { v, held, taken, off } = stateOf(inst);
  const online = inst.status === 'online';
  const gate = bootGate(inst);
  return [
    { key: 'apps', icon: 'apk', label: T.page.apps, items: [
      { ...apkItem(inst, v), hint: online ? '' : T.menu.on },
      S.info?.game_sessions && can(inst, 'boot') && { label: T.menu.play, icon: 'screen',
        disabled: off || !!inst.busy || !!inst.bridge_recovery || !!gate,
        hint: inst.bridge_recovery ? T.menu.mended : bootGateHint(gate),
        run: async () => (await import('./play.js')).openGame(inst) },
    ].filter(Boolean) },
    !!S.list?.game_import_supported && { key: 'import', icon: 'import', label: T.page.import, disabled: !online || taken,
      title: !online ? T.menu.importOff : taken ? T.menu.taken : '', run: async () => (await import('./game-import.js')).openGameImport(i) },
    { key: 'log', icon: 'file', label: T.page.log, run: () => openLogs(i) },
    { key: 'folder', icon: 'folder', label: T.act.folder, run: () => A.openFolder('instance', i) },
  ].filter(Boolean);
}

// the storage of it can be given another limit
export const canGrow = (inst) => can(inst, 'change') && (!engineCapsOf(inst) || !!engineCapsOf(inst).disk?.grow);
const hasModels = (inst) => can(inst, 'change') && inst.engine === 'next' && typeof inst.config?.device_profile === 'string';

// ---- 更多. read is what the page has asked the server for: {scheme: the name of the key mapping in use, model: that of the
// chosen device, boss: this manager has boss keys}
export function moreRows(inst, read = {}) {
  const i = inst.index;
  const { taken } = stateOf(inst);
  const proxy = inst.app_proxy;
  const used = inst.data_space?.host_bytes;
  const running = inst.status !== 'offline';
  return [
    S.list?.keymap_supported && can(inst, 'keymap') && { key: 'keymap', icon: 'keymap', label: T.page.keymap, value: read.scheme,
      disabled: taken, title: taken ? T.menu.taken : '', run: async () => (await import('./keymap.js')).openKeymap(i) },
    can(inst, 'appProxy') && { key: 'proxy', icon: 'cat', label: T.page.proxy,
      value: markOf(inst)?.tone === 'err' ? T.val.broken : proxy?.enabled ? T.unit.apps(proxy.apps || 0) : T.val.off,
      title: engineCapsOf(inst)?.proxy_next_boot ? T.menu.proxyLater : '', run: () => openProxy(i) },
    (can(inst, 'compact') || canGrow(inst)) && { key: 'disk', icon: 'disk', label: T.page.disk,
      value: used >= 0 ? T.card.disk(shortBytes(used)) : '', run: () => openStorage(i) },
    can(inst, 'change') && (inst.boss_key || read.boss) && { key: 'boss', icon: 'eyeOff', label: T.page.boss, value: inst.boss_key || T.val.noKey, run: () => openBossKey(i) },
    hasModels(inst) && { key: 'model', icon: 'phone', label: T.page.model, value: inst.config.device_profile === 'default' ? T.model.sys : read.model, run: () => openModel(i) },
    // the whole instance is copied, its storage included: it has to be off
    inst.engine === 'next' && can(inst, 'clone') && { key: 'clone', icon: 'copy', label: T.page.clone, value: running ? T.menu.off : '',
      disabled: running || taken, title: !running && taken ? T.menu.taken : '', run: () => openClone(i) },
  ].filter(Boolean);
}

// ---- 系统
export function systemRows(inst) {
  const i = inst.index;
  const { off } = stateOf(inst);
  const root = inst.next_app_root;
  const ksu = can(inst, 'kernelsu') ? ksuItems(inst, i, off) : [];
  return [
    inst.engine === 'next' && root && { key: 'root', icon: 'lock', label: T.page.root, value: root.unreadable || root.settings_invalid ? '' : root.enabled ? T.val.on : T.val.off,
      note: rootNote(root), items: [rootItem(inst, i, off), rootAppItem(i, off)] },
    !!ksu.length && { key: 'ksu', icon: 'shield', label: T.page.ksu, value: inst.kernelsu ? T.val.enabled : inst.kernelsu_partial ? T.val.half : T.val.disabled, items: ksu },
    can(inst, 'store') && { key: 'play', icon: 'bag', label: T.page.play, value: inst.play_store ? T.val.yes : inst.play_store_partial ? T.val.part : T.val.no,
      items: storeItems(inst, i, off) },
    can(inst, 'gles') && glesRow(inst, i, off),
    bridgeRow(inst, i, off),
    { key: 'info', icon: 'info', label: T.page.info, run: () => openInfo(i) },
  ].filter(Boolean);
}

// The execution bridge: only where there is something to do about it: putting back the old one after an update that failed,
// or, on the new engine, going on without it.
function bridgeRow(inst, i, off) {
  if (!can(inst, 'bridge') || !(inst.bridge_recovery || inst.engine === 'next' && inst.bridge && inst.bridge !== 'off')) return null;
  const { running } = stateOf(inst);
  const gate = bootGate(inst);
  return { key: 'bridge', icon: 'swap', label: T.page.bridge, value: inst.bridge_recovery ? T.val.failed : T.val.enabled,
    disabled: running || off || !!inst.busy || !!gate, title: running ? T.menu.off : bootGateHint(gate) || (off ? T.menu.taken : ''),
    run: () => { if (!openBootGate(inst)) startOrRestore(inst, true); } };
}

const rootNote = (state) => (state.unreadable ? t('无法读取配置文件，当前授权保持不变')
  : state.settings_invalid ? (state.cleanup_pending ? t('配置无效，无法自动收回授权') : t('配置无效，当前授权保持不变'))
    : state.cleanup_pending ? t('将在下次开机时收回') : state.blocked && !state.enabled ? T.menu.ksu : '');

function rootAppItem(i, off) {
  return {
    label: T.menu.rootApp, icon: 'info', disabled: off, hint: off ? T.menu.taken : '',
    async run() {
      try {
        const state = await api.get('/api/instances/' + i + '/app-root');
        const installed = state?.manager_installed;
        ui.toast({ title: installed == null ? t('无法确认 KernelSU 应用是否已安装') : installed ? t('KernelSU 应用已安装') : t('KernelSU 应用未安装') });
      } catch (e) { ui.toastError(e); }
    },
  };
}

function rootItem(inst, i, off) {
  const state = inst.next_app_root;
  if (state.unreadable || state.settings_invalid) {
    return { label: T.menu.rootOn, icon: 'lock', disabled: true, title: state.unreadable ? '' : t('请检查 modavd.toml 中 [guest] 下的 next_app_root') };
  }
  const enable = !state.enabled && !state.cleanup_pending;
  const blocked = !!state.blocked && enable;
  return {
    label: enable ? T.menu.rootOn : T.menu.rootOff, icon: 'lock',
    disabled: off || blocked, title: blocked ? t('请将 next_kernelsu 改为 on 或 auto，然后重新开机') : '',
    run() {
      const ok = h('button', { type: 'submit', class: 'btn btn-primary', text: enable ? t('允许') : inst.running ? t('收回并重启') : t('收回') });
      const ctl = ui.openDialog({
        title: enable ? t('允许应用申请 root 权限？') : t('收回 root 权限？'), cls: 'dlg-store', form: true,
        body: h('div', { class: 'dlg-body' },
          h('p', { class: 'store-q', text: label(inst) }),
          h('p', { text: enable ? t('将在实例中安装 KernelSU 应用，请在其中选择要授权的应用')
            : inst.running ? t('将收回已授予的全部 root 权限，并重启此实例，约需几分钟。请先保存游戏进度。') : t('将收回已授予的全部 root 权限') }),
          enable && h('div', { class: 'note-box tone-warn' }, icon('alert'),
            h('span', { text: t('获得 root 权限的应用可以读取和修改此实例中的全部数据') })),
          !inst.running && h('p', { text: t('下次开机时生效') })),
        actions: { ok },
        onSubmit() { ctl.close(); return A.appRoot(i, enable); },
      });
    },
  };
}

// Only classic gets the writable system from its bridge. With the store: 卸载 and 复制设备编号 (the running guest's, to
// register it); after an install that failed half way (partial): 安装 to finish it and 卸载 to take it out.
function storeItems(inst, i, off) {
  const needsBridge = can(inst, 'bridge') && inst.bridge === 'off';
  const add = { label: T.menu.shopIn, icon: 'plus', disabled: off || needsBridge,
    hint: needsBridge ? T.menu.bridge : '', run: () => openPlayStore(i, 'install') };
  const remove = { label: T.menu.shopOut, icon: 'x', disabled: off, run: () => openPlayStore(i, 'uninstall') };
  if (inst.play_store) {
    const online = inst.status === 'online';
    return [remove, { label: T.menu.gsf, icon: 'copy', disabled: off || !online, hint: online ? '' : T.menu.on, run: () => openGSFID(i) }];
  }
  return inst.play_store_partial ? [add, remove] : [add];
}

// KernelSU: 启用 only where the root offers it (ksuOffered: its files are there, or the official module can be
// downloaded). An instance that has KernelSU, even partly, keeps 停用 (the way back to the stock boot) whatever the root.
function ksuItems(inst, i, off) {
  const remove = { label: T.menu.ksuOff, icon: 'x', disabled: off, run: () => openKernelSU(i, 'uninstall') };
  if (inst.kernelsu) {
    return [{ label: T.menu.mods, icon: 'download', disabled: off, run: () => openKernelSUModules(i) }, remove];
  }
  const enable = ksuOffered() ? [{ label: T.menu.ksuOn, icon: 'plus', disabled: off, run: () => openKernelSU(i, 'install') }] : [];
  return inst.kernelsu_partial ? [...enable, remove] : enable;
}

// The OpenGL ES version the instance reports (InstanceInfo.gles32). A change boots it cold once (gles32.js asks first); the
// line lives in the execution bridge's writable system overlay, so without the bridge it cannot be raised. Going back stays
// possible whatever the bridge says.
function glesRow(inst, i, off) {
  const on = !!inst.gles32;
  const noBridge = !on && inst.bridge === 'off';
  return { key: 'gles', icon: 'screen', label: T.page.gles, value: on ? '3.2' : '3.1', disabled: off || noBridge,
    title: noBridge ? T.menu.bridge : off ? T.menu.taken : GLES32_NOTE, run: () => openGLES32(i, on ? 'off' : 'on') };
}

// ---- the two buttons at the end

// The left one: 后台开机 while the instance is off, 强制关机 while it is not.
export function powerRow(inst) {
  const { v, held, running } = stateOf(inst);
  if (running || held || v.key === 'stopping') {
    // 正在关机 only because the guest stopped answering and nobody is stopping it (InstanceInfo.closing_itself): a window
    // closed, Android powered off, or an emulator that hangs and is no longer ended for it, for as long as it hangs
    // (ModAVD/ModAVD#352). 强制关机 stays open then; a stop that we, the command line or another process run keeps it
    // grey. A job of this page other than a start would only get busy back, so it keeps it grey too.
    const selfClosing = v.key === 'stopping' && inst.closing_itself === true && (!v.kind || v.kind === 'start');
    return { force: true, disabled: held || !running || (v.key === 'stopping' && !selfClosing), title: '', run: () => A.stop(inst.index, true) };
  }
  // the same judgment as the card's 开机. While the bridge has to be put back first, only the card's button does it
  const gate = bootGate(inst);
  const { power } = look(inst, v, { gate: gate && { fetch: bootGateFetch(gate), why: bootGateHint(gate) } });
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
