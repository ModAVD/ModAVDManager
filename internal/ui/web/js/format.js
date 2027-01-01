import { t, quote } from './i18n.js';
import { T } from './copy.js';
import { isSharedDisk } from './enginecaps.js';

// Formatting for people (text through t(); the Chinese text is the key).

export const KIND = { 'export-instance': t('导出实例'), 'import-instance': t('导入实例'), 'import-game': t('从模拟器导入游戏'), start: t('开机'), stop: t('关机'), install: t('安装 APK'), create: t('新建'), components: t('补全组件'), 'collect-info': t('收集问题信息'), 'disk-compact': t('整理磁盘'), 'disk-reclaim': t('回收并整理磁盘'), clone: t('复制实例'),
  'app-root': t('修改应用 root 设置'), 'playstore-install': t('补全 Google Play 商店'), 'playstore-uninstall': t('移除 Google Play 商店'), 'playstore-import': t('导入 Google Play 商店的文件'),
  'ksu-install': t('启用 KernelSU'), 'ksu-uninstall': t('移除 KernelSU'), 'ksu-import': t('导入 KernelSU 组件文件'), 'ksu-module-install': t('导入 KernelSU 模块'), 'ksu-module-remove': t('移除 KernelSU 模块'),
  'framegen-fetch': t('下载补帧组件'), 'bridge-restore': t('恢复执行桥'), 'gles32-on': t('开启报告 GLES 3.2'), 'gles32-off': t('关闭报告 GLES 3.2') };
const pad = (n) => String(n).padStart(2, '0');

export function fmtMem(mb, unit = ' GB') {
  if (!mb) return '—';
  return (mb % 1024 ? (mb / 1024).toFixed(1) : mb / 1024) + unit;
}

// The instance's own title; '' when it has none (a new instance's avd.ini.displayname is its file name mas_N).
export function ownTitle(inst) {
  const title = inst && inst.title ? inst.title.trim() : '';
  return title && title !== inst.name ? title : '';
}

// 「明日方舟」, or 「emu-0」 when the instance has no title of its own. mas_N is the file name, not shown as a name.
export function defaultName(i) {
  return `emu-${i}`;
}

export function label(inst) {
  if (!inst) return '';
  return ownTitle(inst) || defaultName(inst.index);
}

// 「明日方舟」, or 「emu-0」 when the instance has no title of its own.
export function quoted(inst, i) {
  return quote(inst ? label(inst) : defaultName(i));
}

export function parseTime(s) {
  if (!s) return null;
  const ms = Date.parse(s);
  return Number.isNaN(ms) ? null : ms;
}

export function clock(s) {
  const ms = typeof s === 'number' ? s : parseTime(s);
  if (ms == null) return '';
  const d = new Date(ms);
  const now = new Date();
  const hms = `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
  if (d.toDateString() === now.toDateString()) return hms;
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${hms}`;
}

export function dur(sec) {
  sec = Math.max(0, Math.round(sec));
  if (sec < 60) return t('{sec} 秒', { sec });
  const m = Math.floor(sec / 60);
  const s = sec % 60;
  if (m < 60) return s ? t('{m} 分 {s} 秒', { m, s }) : t('{m} 分钟', { m });
  return t('{h} 小时 {m} 分', { h: Math.floor(m / 60), m: m % 60 });
}

export function fmtBytes(n) {
  if (n == null || !(n >= 0)) return '—';
  if (n >= 2 ** 30) return (n / 2 ** 30).toFixed(1) + ' GB';
  if (n >= 2 ** 20) return Math.round(n / 2 ** 20) + ' MB';
  if (n >= 2 ** 10) return Math.round(n / 2 ** 10) + ' KB';
  return n + ' B';
}

// without a fraction that says nothing: 23 GB
export const shortBytes = (n) => fmtBytes(n).replace('.0 ', ' ');

// Progress messages start with "实例 8 " (in English "Instance 8 "; the back end translates them); on a card or job
// row that is already said, so the prefix goes. The first letter is raised again when the rest was a sentence.
export function stripInst(msg) {
  const s = (msg || '').replace(/^(?:实例|Instance)\s*\d+\s*(?:的|'s|[:：])?\s*/i, '');
  return s !== (msg || '') && /^[a-z]/.test(s) ? s[0].toUpperCase() + s.slice(1) : s;
}

export function pct(p) {
  if (!p || !p.total) return null;
  return Math.max(0, Math.min(100, (p.done / p.total) * 100));
}

// A full copy also needs room for the base. Its size may be missing even when we know the disk is shared.
export function diskBytes(space) {
  if (!(space?.host_bytes >= 0)) return -1;
  if (!isSharedDisk(space)) return space.host_bytes;
  return space.shared_bytes >= 0 ? space.host_bytes + space.shared_bytes : -1;
}

// Cards and settings include the label. The details and storage pages provide their own.
export function diskUsage(space, labeled = true) {
  const own = shortBytes(space?.host_bytes);
  if (isSharedDisk(space)) return T.card.sharedDisk(own, shortBytes(space.shared_bytes));
  return labeled ? T.card.disk(own) : own;
}

// The settings line of a card, 「6 核 · 6 GB · 60 帧 · 已占用 12.3 GB」: the size is what the instance takes on the computer
// now, split into private and shared space when applicable. Hover text adds a manual size limit.
export function cfgText(cfg, space, full = false) {
  cfg = cfg || {};
  const parts = [T.card.cfg(cfg.cpu || '—', fmtMem(cfg.memory_mb, ''), cfg.fps_invalid === true ? '—' : cfg.fps || '—')];
  if (full && cfg.data_disk_mode === 'manual') parts.push(T.card.limit(cfg.data_partition_gb || '—'));
  if (space?.host_bytes >= 0 || isSharedDisk(space)) parts.push(diskUsage(space));
  return parts.join(' · ');
}

// softwareSetting: the user has chosen to render without the graphics card (ModAVD/ModAVD#612).
// Classic writes host there but ignores the setting, an edit to software included.
export function softwareSetting(inst) {
  return inst.engine === 'next' && String(inst.gpu_mode ?? '').trim().toLowerCase() === 'software';
}
