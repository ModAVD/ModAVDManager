// The menu behind 更多操作 on a card and a list row, until the panel on the right takes its entries over. What the card's own
// buttons do (开机, 关机, 继续新建, 取消; 打开文件夹 and 删除 while they are there) is not repeated here. 后台开机, the start
// without a window, is only here (the maintainer on 12-23).

import { t } from './i18n.js';
import { T } from './copy.js';
import { h, icon } from './dom.js';
import { S, ksuOffered } from './store.js';
import { can, engineCapsOf } from './enginecaps.js';
import { label } from './format.js';
import * as A from './actions.js';
import { api } from './api.js';
import * as ui from './ui.js';
import { bootGate, bootGateHint, openBootGate } from './bootgate.js';
import { viewState } from './cardlook.js';
import { openSettings, openDelete } from './forms.js';
import { openProxy } from './proxy.js';
import { openLogs } from './viewer.js';
import { openPlayStore, openGSFID } from './playstore.js';
import { openKernelSU, openKernelSUModules } from './kernelsu.js';
import { openGLES32, GLES32_NOTE } from './gles32.js';
import { openDiskReclaim } from './disk-reclaim.js';

const $apk = () => document.getElementById('apkInput');

// the one file input of the page: the instance it was opened for is kept on it
export function initApkInput() {
  $apk().addEventListener('change', () => {
    const file = $apk().files[0];
    $apk().value = '';
    if (file) A.install(Number($apk().dataset.index), file);
  });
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

export function menuItems(c) {
  const inst = c.inst;
  const i = c.i;
  const v = viewState(inst);
  const held = !!v.held; // 关机 was clicked: the server takes nothing else until it is done or taken back
  const busy = held || v.key === 'starting' || v.key === 'stopping' || v.key === 'creating';
  const running = inst.running || v.key === 'starting';
  const fresh = v.key === 'creating' || v.key === 'createfail'; // create's setup is not done
  const gate = bootGate(inst);
  const onCard = (act) => c.acts.power === act || c.acts.show === act;
  // 关机中 only because the guest stopped answering and nobody is stopping it (InstanceInfo.closing_itself): a window
  // closed, Android powered off, or an emulator that hangs and is no longer ended for it, for as long as it hangs
  // (ModAVD/ModAVD#352). 强制关机 stays open then; a stop that we, the command line or another process run keeps it
  // grey. A job of this page other than a start would only get busy back, so it keeps it grey too.
  const selfClosing = v.key === 'stopping' && inst.closing_itself === true && (!v.kind || v.kind === 'start');
  // no 重启 and no 显示 / 隐藏窗口: the manager never switches how an instance runs
  return [
    // where the card's button is 开机 or 重新开机
    onCard('start') && (!inst.bridge_recovery || inst.bridge_retry) && { label: T.act.bare, icon: 'monitorOff', title: T.card.bareWhy, run: () => A.start(i, true) },
    // while it has to be put back before a start, the main button does it
    (inst.bridge_recovery ? inst.bridge_retry || !onCard('start') : inst.engine === 'next' && inst.bridge && inst.bridge !== 'off') && can(inst, 'bridge') &&
      { label: inst.engine === 'next' ? T.menu.bridgeOff : T.menu.bridgeBack, icon: 'refresh',
      disabled: running || busy || fresh || (held || !!v.kind) || !!inst.busy || !!gate,
      hint: running ? T.menu.off : bootGateHint(gate), run: () => { if (!openBootGate(inst)) startOrRestore(inst, true); } },
    v.key !== 'creating' && { label: T.act.force, icon: 'bolt', disabled: held || !running || (v.key === 'stopping' && !selfClosing), run: () => A.stop(i, true),
      hint: T.menu.forceHint, title: T.menu.forceWhy },
    { sep: true },
    S.info?.game_sessions && can(inst, 'boot') && { label: T.menu.play, icon: 'screen',
      disabled: fresh || busy || (held || !!v.kind) || !!inst.busy || !!inst.bridge_recovery || !!gate,
      hint: inst.bridge_recovery ? T.menu.mended : bootGateHint(gate),
      run: async () => (await import('./play.js')).openGame(inst) },
    !!(S.list && S.list.game_import_supported) && { label: T.page.import, icon: 'download', disabled: inst.status !== 'online' || (held || !!v.kind), run: async () => (await import('./game-import.js')).openGameImport(i) },
    { label: T.menu.apk, icon: 'download', disabled: held || inst.status !== 'online' || v.kind === 'install', run: () => pickApk(i) },
    ...(can(inst, 'store') ? storeItems(inst, i, fresh || busy || (held || !!v.kind)) : []),
    ...(can(inst, 'kernelsu') ? ksuItems(inst, i, fresh || busy || (held || !!v.kind)) : []),
    inst.engine === 'next' && inst.next_app_root && appRootItem(inst, i, fresh || busy || (held || !!v.kind)),
    inst.engine === 'next' && inst.next_app_root && appRootStatusItem(i, fresh || busy || (held || !!v.kind)),
    can(inst, 'gles') && glesItem(inst, i, fresh || busy || (held || !!v.kind)),
    // 整理 now does the whole reclaim: it may boot a stopped instance (and shut it down again) or shut a running
    // one down and start it again, so both states are offered (disk-reclaim.js asks before shutting one down).
    can(inst, 'compact') && { label: T.menu.free, icon: 'disk',
      disabled: !(inst.status === 'offline' || inst.status === 'online') || (held || !!v.kind),
      hint: inst.status === 'offline' || inst.status === 'online' ? '' : T.menu.wait,
      title: T.menu.freeWhy,
      run: () => openDiskReclaim(i) },
    // 复制 copies the whole instance (data disk included), so it must be off too
    inst.engine === 'next' && can(inst, 'clone') && { label: T.page.clone, icon: 'copy', disabled: inst.status !== 'offline' || fresh || (held || !!v.kind), hint: inst.status !== 'offline' ? T.menu.off : '', run: () => A.clone(i) },
    !!inst.adb_address && { label: T.menu.adb, icon: 'copy', run: () => A.copy(inst.adb_address) }, // the A after the name, for the keyboard
    { label: T.menu.logs, icon: 'file', run: () => openLogs(i) },
    !onCard('folder') && { label: T.act.folder, icon: 'folder', run: () => A.openFolder('instance', i) },
    { sep: true },
    can(inst, 'change') && { label: T.page.set, icon: 'gear', disabled: fresh, run: () => openSettings(i) },
    S.list?.keymap_supported && can(inst, 'keymap') && { label: T.page.keymap, icon: 'window', disabled: fresh || (held || !!v.kind), run: async () => (await import('./keymap.js')).openKeymap(i) },
    can(inst, 'appProxy') && { label: T.page.proxy, icon: 'cat', disabled: fresh,
      title: engineCapsOf(inst)?.proxy_next_boot ? T.menu.proxyLater : '', run: () => openProxy(i) },
    !onCard('delete') && { label: T.act.del, icon: 'trash', danger: true, disabled: running || busy, hint: running || busy ? T.menu.off : '', run: () => openDelete(i) },
  ];
}

function appRootStatusItem(i, held) {
  return {
    label: T.menu.rootApp, icon: 'gear', disabled: held,
    async run() {
      try {
        const state = await api.get('/api/instances/' + i + '/app-root');
        const installed = state?.manager_installed;
        ui.toast({ title: installed == null ? t('无法确认 KernelSU 应用是否已安装') : installed ? t('KernelSU 应用已安装') : t('KernelSU 应用未安装') });
      } catch (e) { ui.toastError(e); }
    },
  };
}

function appRootItem(inst, i, held) {
  const state = inst.next_app_root;
  if (state.unreadable) {
    return { label: T.menu.rootOn, icon: 'gear', hint: t('无法读取配置文件，当前授权保持不变'), disabled: true };
  }
  if (state.settings_invalid) {
    return {
      label: T.menu.rootOn, icon: 'gear', disabled: true,
      hint: state.cleanup_pending ? t('配置无效，无法自动收回授权') : t('配置无效，当前授权保持不变'),
      title: t('请检查 modavd.toml 中 [guest] 下的 next_app_root'),
    };
  }
  const enable = !state.enabled && !state.cleanup_pending;
  const blocked = state.blocked && enable;
  const hint = blocked ? T.menu.ksu : state.cleanup_pending ? t('将在下次开机时收回') : '';
  return {
    label: enable ? T.menu.rootOn : T.menu.rootOff, icon: 'gear', hint,
    disabled: held || blocked, title: blocked ? t('请将 next_kernelsu 改为 on 或 auto，然后重新开机') : '',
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

// Only classic gets the writable system from its bridge. With the store:
// 卸载 and 复制设备编号 (the running guest's, to register it); after an
// install that failed half way (partial): 安装 to finish it and 卸载 to take it out. held: setup not done, a boot or
// stop, or a job on the instance.
function storeItems(inst, i, held) {
  const needsBridge = can(inst, 'bridge') && inst.bridge === 'off';
  const add = { label: T.menu.shopIn, icon: 'plus', disabled: held || needsBridge,
    hint: needsBridge ? T.menu.bridge : '', run: () => openPlayStore(i, 'install') };
  const remove = { label: T.menu.shopOut, icon: 'x', disabled: held, run: () => openPlayStore(i, 'uninstall') };
  if (inst.play_store) {
    const online = inst.status === 'online';
    return [remove, { label: T.menu.gsf, icon: 'copy', disabled: held || !online, hint: online ? '' : T.menu.on, run: () => openGSFID(i) }];
  }
  return inst.play_store_partial ? [add, remove] : [add];
}

// KernelSU (实验): 启用 only where the root offers it (ksuOffered: its files are there, or the official module can be
// downloaded). An instance that has KernelSU, even partly, keeps 停用 (the way back to the stock boot) whatever the root.
function ksuItems(inst, i, held) {
  const remove = { label: T.menu.ksuOff, icon: 'x', disabled: held, run: () => openKernelSU(i, 'uninstall') };
  if (inst.kernelsu) {
    return [{ label: T.menu.mods, icon: 'download', disabled: held, run: () => openKernelSUModules(i) }, remove];
  }
  const enable = ksuOffered() ? [{ label: T.menu.ksuOn, icon: 'plus', disabled: held, run: () => openKernelSU(i, 'install') }] : [];
  return inst.kernelsu_partial ? [...enable, remove] : enable;
}

// 报告 GLES 3.2（实验）: InstanceInfo.gles32. Boots the instance cold once (gles32.js asks first); the line lives in the
// execution bridge's writable system overlay, so without the bridge it cannot be turned on. Turning it off stays
// possible whatever the bridge says. held: as for the store's items.
function glesItem(inst, i, held) {
  const on = !!inst.gles32;
  const noBridge = !on && inst.bridge === 'off';
  return { label: on ? T.menu.gles31 : T.menu.gles32, icon: on ? 'x' : 'plus', disabled: held || noBridge,
    hint: noBridge ? T.menu.bridge : T.menu.glesHint, title: GLES32_NOTE, run: () => openGLES32(i, on ? 'off' : 'on') };
}
