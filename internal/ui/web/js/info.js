// 实例信息 of an instance: numbers to read and copy. A small dialog, until it is a page of the panel.

import { t, cap } from './i18n.js';
import { T } from './copy.js';
import { h, btn, ibtn, showError } from './dom.js';
import { api } from './api.js';
import { S, subscribe, instance } from './store.js';
import { can } from './enginecaps.js';
import { openDialog } from './ui.js';
import { label, uptime, fmtBytes, gpuModeText, rendererNote } from './format.js';
import { errorBox } from './forms.js';
import * as A from './actions.js';

const MIN12 = t('约 1⁠–⁠2 分钟');

export function openInfo(i) {
  const inst0 = instance(i);
  if (!inst0) return;
  const kv = h('dl', { class: 'kv' });
  const box = errorBox();
  const ctl = openDialog({ title: T.page.info, sub: label(inst0), cls: 'dlg-info', light: true, body: h('div', { class: 'dlg-body' }, box, kv) });
  // a broken saved section still stops the instance's start: say so, though there are no fields for it
  if (inst0.regional?.error) showError(box, { message: t('语言/时区配置无效：{error}', { error: inst0.regional.error }), advice: t('修正 mas-avd.json 的 regional 设置后重试。') });

  // The details of the storage (GET /api/instances/{i}/disk) are read once, when 详情 is opened; the list poll never asks
  // for them. Each row is shown only when the back end could read it (never a placeholder).
  let disk = null;
  let reading = false;
  async function readDisk() {
    if (reading || disk) return;
    reading = true;
    render();
    try {
      const found = await api.get(`/api/instances/${i}/disk`);
      if (ctl.closed) return;
      if (!found || found.index !== i) throw new Error(t('读不到数据盘的信息，请稍后重试'));
      disk = found;
    } catch (e) {
      if (!ctl.closed) showError(box, e);
    } finally {
      reading = false;
      if (!ctl.closed) render();
    }
  }
  function diskRows() {
    if (!disk) return [];
    const rows = [];
    const add = (info, prefix) => {
      if (info.logical_bytes > 0) rows.push([prefix + t('逻辑大小'), fmtBytes(info.logical_bytes)]);
      if (info.on_disk_bytes != null) rows.push([prefix + t('宿主占用'), fmtBytes(info.on_disk_bytes)]);
      if (info.sparse != null) rows.push([prefix + t('稀疏文件'), info.sparse ? t('是') : t('否')]);
    };
    add(disk, '');
    if (disk.backing) add(disk.backing, t('后备盘') + ' · ');
    return rows;
  }
  const more = (inst) => (!can(inst, 'diskInfo') || disk ? null
    : btn('link-btn', reading ? t('读取中…') : t('详情'), readDisk, reading ? { 'aria-disabled': 'true' } : null));

  let sig = '';
  const render = () => {
    const inst = instance(i);
    if (!inst) return void ctl.close();
    const rows = infoRows(inst, more(inst), diskRows());
    const s = JSON.stringify(rows.map((r) => r.slice(0, 3))) + (reading ? '…' : '');
    if (s === sig) return undefined;
    sig = s;
    return kv.replaceChildren(...rows.flatMap(([k, v, extra, act]) => [h('dt', { text: cap(k) }),
      h('dd', null, h('span', { class: extra === 'mono' ? 'v mono' : 'v' }, v, extra && extra !== 'mono' && h('span', { class: 'dim', text: extra })), act)]));
  };
  ctl.onClose.push(subscribe(render));
  render();
}

function infoRows(inst, diskAction, diskRows = []) {
  const p = inst.ports || {};
  const cfg = inst.config || {};
  const shm = inst.screencap || {};
  const port = S.list && S.list.adb_server_port;
  const gpuMode = gpuModeText(inst);
  return [
    [t('编号'), String(inst.index)],
    [t('状态'), inst.status === 'online' ? t('运行中 · PID {pid} · {uptime}', { pid: inst.pid, uptime: uptime(inst.started_at) }) : inst.status === 'starting' ? t('开机中 · PID {pid}', { pid: inst.pid }) : t('已关机')],
    [t('adb 地址'), inst.adb_address, 'mono', ibtn('copy', t('复制 adb 地址'), () => A.copy(inst.adb_address))],
    [t('序列号'), inst.serial, port ? t('私有 adb server {port} 上', { port }) : ''],
    [t('端口'), t('控制台 {console} · adb {adb} · gRPC {grpc}', { console: p.console, adb: p.adb, grpc: p.grpc })],
    [t('数据盘'), cfg.data_disk_mode === 'manual' ? t('{gb} GB（指定大小）', { gb: cfg.data_partition_gb }) : t('自动扩盘（{gb} GB）', { gb: cfg.data_partition_gb }),
      inst.data_space && inst.data_space.host_bytes >= 0 ? t('电脑上实际占 {size}', { size: fmtBytes(inst.data_space.host_bytes) }) : '', diskAction],
    ...(inst.engine === 'next' ? [[t('数据盘加密'), cfg.data_encryption === 'none' ? t('未加密（明文保存，建好后不能更改）') : t('已加密（建好后不能更改）')]] : []),
    ...(inst.data_growth ? [[t('数据盘扩容'), inst.data_growth.message, inst.data_growth.advice || '']] : []),
    ...diskRows,
    [t('显示'), cfg.width ? `${cfg.width}×${cfg.height} · ${cfg.dpi} dpi` : '—'],
    ...(gpuMode ? [[t('渲染方式'), gpuMode]] : []),
    [t('渲染器'), inst.renderer || cap(inst.initialized ? t('未知') : t('首次开机后才知道')), rendererNote(inst)],
    [t('截图共享内存'), shm.shm || '—', shm.shm ? (shm.shm_ready ? t('已就绪') : t('未就绪')) : ''],
    [t('首次初始化'), inst.initialized ? t('已完成') : t('还没做（首次开机时做，{time}）', { time: MIN12 })],
    // the record in mas-avd.json (InstanceInfo.play_store, play_store_partial); the settings page adds or removes it
    inst.engine === 'next' && inst.play_store && !inst.legacy_next_image ? [t('Google Play 商店'), t('系统自带'), '']
      : inst.play_store_partial ? [t('Google Play 商店'), t('只装了一部分'), T.info.shopPart]
      : [t('Google Play 商店'), inst.play_store ? t('已补全') : t('没有'), inst.play_store || !can(inst, 'store') ? '' : T.info.shopNo],
    [t('报告 GLES 3.2'), cap(inst.gles32 ? t('开（实验）') : t('关')), inst.gles32 ? T.info.gles : ''],
    [t('路径'), inst.path, 'mono', ibtn('folder', t('打开实例目录'), () => A.openFolder('instance', inst.index))],
  ];
}
