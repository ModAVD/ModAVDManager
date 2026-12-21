import { t, comma, stop, gap, quote, paren } from './i18n.js';

// Formatting for people (text through t(); the Chinese text is the key).

export const KIND = { 'import-game': t('从模拟器导入游戏'), start: t('开机'), stop: t('关机'), install: t('安装 APK'), create: t('新建'), components: t('补全组件'), 'collect-info': t('收集问题信息'), 'disk-compact': t('整理磁盘'), 'disk-reclaim': t('回收并整理磁盘'), clone: t('复制实例'),
  'app-root': t('修改应用 root 设置'), 'playstore-install': t('补全 Google Play 商店'), 'playstore-uninstall': t('移除 Google Play 商店'), 'playstore-import': t('导入 Google Play 商店的文件'),
  'ksu-install': t('启用 KernelSU'), 'ksu-uninstall': t('移除 KernelSU'), 'ksu-import': t('导入 KernelSU 组件文件'), 'ksu-module-install': t('导入 KernelSU 模块'), 'ksu-module-remove': t('移除 KernelSU 模块'),
  'bridge-restore': t('恢复执行桥'), 'gles32-on': t('开启报告 GLES 3.2'), 'gles32-off': t('关闭报告 GLES 3.2') };
export const KIND_ICON = { 'import-game': 'download', start: 'power', stop: 'stop', install: 'download', create: 'plus', components: 'download', 'collect-info': 'file', 'disk-compact': 'disk', 'disk-reclaim': 'disk', clone: 'copy',
  'app-root': 'gear', 'playstore-install': 'plus', 'playstore-uninstall': 'x', 'playstore-import': 'download',
  'ksu-install': 'plus', 'ksu-uninstall': 'x', 'ksu-import': 'download', 'ksu-module-install': 'download', 'ksu-module-remove': 'x',
  'bridge-restore': 'refresh', 'gles32-on': 'plus', 'gles32-off': 'x' };
export const STATE = { running: t('进行中'), done: t('完成'), failed: t('失败'), canceled: t('已取消') };
export const STATE_TONE = { running: 'warn', done: 'ok', failed: 'err', canceled: 'idle' };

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

// importPartialHint is what the app list says about directories the shell cannot read: the import tries them
// again as the game's own user, so only what is still unreadable then is skipped.
export function importPartialHint(dirs) {
  return t('普通权限读不了，导入时改用游戏自己的身份再读，仍读不了的才跳过：{list}', { list: dirs.join('、') });
}

export function importUnreadableHint(n) {
  return t('，{n} 个文件普通权限读不了，导入时改用游戏自己的身份再读，仍读不了的才跳过', { n });
}

// The activity log and the toast must preserve the same launch evidence.
export function gameStatusText({ game, app }) {
  if (game.end) {
    switch (game.end) {
      case 'rebooted': return t('Android 已重启，游戏启动已中断');
      case 'stopped': return t('模拟器已退出，游戏启动已中断');
      case 'disconnected': return t('与游戏实例失去连接');
      case 'canceled': return t('已取消');
      default: return app?.message || t('游戏会话已中断');
    }
  }
  const status = game.window === 'drawn' ? t('游戏窗口已绘制')
    : game.window === 'timeout' ? t('游戏窗口绘制超时，请查看模拟器画面') : t('尚未确认游戏窗口已绘制，请查看模拟器画面');
  if (!game.activation_failed) return status;
  const separator = status.endsWith(stop()) ? gap() : stop() + gap();
  return status + separator + t('无法激活已有窗口，请在桌面切回模拟器');
}

// gameImportText is one line per app imported from another instance: what moved,
// what was skipped and how the APK hashes compared. A canceled or failed app
// also says which resource directories are in the target and how a retry goes.
export function gameImportText(r) {
  if (!Array.isArray(r)) return '';
  const lines = r.map((g) => {
    const name = g.name && g.name !== g.package ? `${g.name}（${g.package}）` : g.package;
    const parts = [t('安装包 {apk}', { apk: fmtBytes(g.apk_bytes) }), t('资源 {res}', { res: fmtBytes(g.resource_bytes) })];
    if (g.apk_hash === 'match') parts.push(t('安装包哈希一致'));
    else if (g.apk_hash === 'mismatch') parts.push(t('安装包哈希不一致'));
    else if (g.apk_hash === 'reused') parts.push(t('安装包已存在且相同'));
    if (g.skipped_files) parts.push(t('跳过 {n} 个读不了的文件', { n: g.skipped_files }));
    if (g.skipped_dirs?.length) parts.push(t('源端无权读取，已跳过目录：{list}', { list: g.skipped_dirs.join('、') }));
    if (g.incomplete) parts.push(t('没有搬完'));
    if (g.error) parts.push(g.error);
    if (g.resources_done?.length) parts.push(t('已写入资源：{list}', { list: g.resources_done.join('、') }));
    if (g.resources_left?.length) parts.push(t('未完成的资源：{list}', { list: g.resources_left.join('、') }));
    if (g.retry === 'safe') parts.push(t('可以直接重试：已装的安装包和源相同会留用'));
    else if (g.retry === 'overwrite') parts.push(t('重试请勾选「覆盖导入」：目标里已有不同的安装包，不会卸载它'));
    const line = name + '：' + parts.join('，');
    return g.notice ? line + '\n' + g.notice : line;
  });
  return lines.join('\n');
}

export function diskCompactText(r) {
  if (r.skipped) return t('预计可回收空间不足 {threshold}，已跳过重写。磁盘文件占用 {size}。', { threshold: fmtBytes(r.reclaim_threshold_bytes), size: fmtBytes(r.before_on_disk_bytes) });
  const delta = r.on_disk_delta_bytes ?? (r.after_on_disk_bytes - r.before_on_disk_bytes);
  const size = fmtBytes(delta > 0 ? delta : r.freed_bytes);
  const before = fmtBytes(r.before_on_disk_bytes);
  const after = fmtBytes(r.after_on_disk_bytes);
  return delta > 0 ? t('磁盘文件从 {before} 变为 {after}，增加 {size}。', { before, after, size })
    : t('磁盘文件从 {before} 变为 {after}，释放 {size}。', { before, after, size });
}

export function diskReclaimText(r) {
  if (!r) return '';
  const parts = [];
  if (r.compact) parts.push(diskCompactText(r.compact));
  if (r.reclaim_skipped) {
    parts.push(r.reclaim_message ? t('没回收，只整理：{why}', { why: r.reclaim_message }) : t('没回收，只整理。'));
  } else if (r.trim_confirmed) parts.push(t('回收已确认完成。'));
  else if (r.trim_timed_out) parts.push(t('回收没确认完成（等到上限），照常整理了磁盘。'));
  else if (r.trim_message) parts.push(t('回收没确认完成：{why}', { why: r.trim_message }));
  if (r.restarted) parts.push(t('实例已按原来的方式开回来。'));
  else if (r.stopped) parts.push(t('实例原来关着，做完已经关掉。'));
  return parts.join('\n');
}

// The Google Play Store jobs (API.md "Google Play 商店"): PlayStoreResult of an instance's install / uninstall (stopped:
// it was off and is off again; restarted: it was running and booted cold), PlayStoreImportResult of the root's import.
export function playStoreText(kind, r) {
  if (!r) return '';
  if (kind === 'playstore-import') {
    if (r.skipped) return t('五个文件本来就齐全，给的文件也核对无误，没有改动。');
    if (r.from === 'zip') return t('已从镜像压缩包取出五个文件，核对无误。');
    const n = (r.used || []).length;
    const kept = (r.kept || []).length;
    return kept ? t('已导入 {n} 个文件，原有的 {kept} 个留用，核对无误。', { n, kept }) : t('已导入 {n} 个文件，核对无误。', { n });
  }
  const done = kind === 'playstore-install' ? r.state === 'installed' : r.state === 'absent';
  const how = r.stopped ? t('实例照原样关着') : r.restarted ? t('实例冷启动过一次') : '';
  const base = kind === 'playstore-install' ? (done ? t('商店已放进实例') : t('商店只放进去了一部分，可以再补全一次'))
    : (done ? t('已移除商店，换回了系统原来的占位应用') : t('没有移除干净，可以再移除一次'));
  return how ? base + comma() + how + stop() : base + stop();
}

export function ksuText(kind, r) {
  if (!r) return '';
  if (kind === 'ksu-import') {
    if (r.from === 'download') {
      return r.skipped ? t('KernelSU 的正式组件已齐全，无需下载。') : t('KernelSU 组件已下载并校验。');
    }
    if (r.skipped) return t('五个文件本来就齐全，给的文件也核对无误，没有改动。');
    const n = (r.used || []).length;
    const kept = (r.kept || []).length;
    return kept ? t('已导入 {n} 个文件，原有的 {kept} 个留用，核对无误。', { n, kept }) : t('已导入 {n} 个文件，核对无误。', { n });
  }
  const how = r.stopped ? t('实例照原样关着') : r.restarted ? t('实例冷启动过一次') : '';
  let base = '';
  if (kind === 'ksu-install') base = r.installed ? t('KernelSU 与 meta-overlayfs 已启用') : t('KernelSU 未完全生效');
  else if (kind === 'ksu-uninstall') base = t('已恢复原版 ramdisk 启动');
  else if (kind === 'ksu-module-install') base = t('已刷入 {n} 个模块', { n: (r.installed || []).length });
  else if (kind === 'ksu-module-remove') base = t('已卸载模块 {id}', { id: r.id || '' });
  const text = how ? base + comma() + how + stop() : base + stop();
  const warnings = kind === 'ksu-uninstall' ? r.warnings || [] : [];
  return warnings.length ? text + gap() + warnings.join(gap()) : text;
}

// The GLES 3.2 jobs (API.md "报告 GLES 3.2"): GLES32Result of an instance's on / off (stopped: it was off and is off
// again; restarted: it was running and booted cold; prop: what the guest reports now).
export function gles32Text(kind, r) {
  if (!r) return '';
  const on = kind === 'gles32-on';
  const done = on ? r.state === 'on' : r.state === 'off';
  const how = r.stopped ? t('实例照原样关着') : r.restarted ? t('实例冷启动过一次') : '';
  const base = on ? (done ? t('实例现在报 GLES 3.2') : t('还没有生效，可以再开一次')) : (done ? t('实例改回报 GLES 3.1') : t('还没有改回来，可以再关一次'));
  const head = r.prop ? base + paren('ro.opengles.version=' + r.prop) : base;
  const text = how ? head + comma() + how + stop() : head + stop();
  return text + (done && (r.notes || []).length ? gap() + r.notes.join(gap()) : '');
}

export function uptime(started) {
  const ms = parseTime(started);
  if (ms == null) return '';
  const m = Math.floor((Date.now() - ms) / 60000);
  if (m < 1) return t('刚开机');
  if (m < 60) return t('已运行 {m} 分钟', { m });
  return t('已运行 {h} 小时 {m} 分', { h: Math.floor(m / 60), m: m % 60 });
}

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

const STOP_METHOD = {
  already_offline: t('本来就没在运行'),
  launching_kill: t('模拟器刚拉起、安卓还没开机，已直接关掉（不用保存数据）'),
  graceful: t('已正常关机'),
  sync_kill: t('没能正常关机，已先保存数据再关掉'),
  console_kill: t('没能先保存数据就关掉了'),
  force: t('已强制关机（先保存了数据）'),
};

export function stopMethod(m) {
  if (!m) return '';
  const term = m.endsWith('+terminate');
  const base = term ? m.slice(0, -'+terminate'.length) : m;
  const what = STOP_METHOD[base] || t('已关机（{base}）', { base });
  return term ? t('{what}，最后强行结束了模拟器进程', { what }) : what;
}

// The card's config line (ModAVD/ModAVD#376): short, 「6C · 6G · 60 Hz · 盘 64 GB · 占 12.3 GB」, cores first; full
// (the hover and screen-reader text), 「6 核 CPU · 内存 6 GB · 帧率 60 Hz · 数据盘 64 GB · 占用磁盘 12.3 GB」. The
// disk size only for a set size (自动扩盘 is the default, nothing to tell); 占 is what the data disk takes on the
// computer now (space.host_bytes, only what was written), left out when unknown.
export function cfgText(cfg, space, full = false) {
  cfg = cfg || {};
  const cpu = cfg.cpu || '—';
  const fps = cfg.fps_invalid === true ? '—' : cfg.fps || '—';
  const fields = [full ? t('{cpu} 核 CPU · 内存 {mem} · 帧率 {fps} Hz', { cpu, mem: fmtMem(cfg.memory_mb), fps })
    : `${cpu}C · ${fmtMem(cfg.memory_mb, 'G')} · ${fps} Hz`];
  if (cfg.data_disk_mode === 'manual') {
    const gb = cfg.data_partition_gb || '—';
    fields.push(full ? t('数据盘 {gb} GB', { gb }) : t('盘 {gb} GB', { gb }));
  }
  if (space && space.host_bytes >= 0) {
    const size = fmtBytes(space.host_bytes);
    fields.push(full ? t('占用磁盘 {size}', { size }) : t('占 {size}', { size }));
  }
  return fields.join(' · ');
}

// The renderer rows of 实例设置 (ModAVD/ModAVD#612), said as three things apart: the render setting the user chose
// (inst.gpu_mode, config.ini hw.gpu.mode), the renderer the guest reports (inst.renderer), and — when hardware was
// chosen but a software implementation came up — that the graphics driver sent it back to software rendering.
function gpuMode(inst) {
  // Classic writes host to config.ini but ignores this setting, including edits to software.
  return inst.engine === 'next' ? inst.gpu_mode : '';
}

export function gpuModeText(inst) {
  const mode = gpuMode(inst);
  switch (String(mode ?? '').trim().toLowerCase()) {
    case 'host': return t('硬件（host）');
    case 'software': return t('软件（software）');
    case '': return '';
    default: return String(mode).trim();
  }
}

// softwareSetting: the render setting is software (config.ini hw.gpu.mode).
export function softwareSetting(inst) {
  return String(gpuMode(inst) ?? '').trim().toLowerCase() === 'software';
}

// rendererNote is the note after the renderer string. A record made with another render setting is only the last
// result (the setting changed since, or the re-detection gave nothing): say that instead of blaming the driver. With
// the record matching the setting, the note is the driver problem behind a software renderer the setting did not
// ask for; '' when the setting chose software itself, or when nothing about the renderer was found.
export function rendererNote(inst) {
  if (inst.engine === 'next' && inst.renderer_stale) return t('上次检测的结果，下次开机会重新检测');
  if (!inst.software_renderer || softwareSetting(inst)) return '';
  return t('显卡驱动有问题，退回了软件渲染');
}
