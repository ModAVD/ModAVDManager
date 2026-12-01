// 设置 → ModAVD 更新 (API.md "更新"): version and update state of this root, the update source and the Mirror 酱 CDK,
// a check on request, and 更新: the server's update job downloads and verifies, stops the instances and hands the swap
// to tools\modavd.exe; the manager then closes and is started again by it (update_apply.go), and that manager shows
// what happened (v.handoff). These settings are also `modavd update`'s; AUTO-MAS's own updater uses its own.

import { t, lang, paren, colon } from './i18n.js';
import { h, icon, btn, attr, setText, showError } from './dom.js';
import { S, update, subscribe } from './store.js';
import { api } from './api.js';
import { openDialog, toast, toastError } from './ui.js';
import { activeJob, progressText } from './diagnostics.js';
import { onJob, notifyJob } from './actions.js';
import { quoted } from './format.js';

const clock = (ms) => new Date(ms).toLocaleString(lang(), { hour12: false });
const ver = (v) => (v ? v.replace(/^v/, '') : '');
const PHASE = { idle: '', preparing: t('正在准备新版'), staged: t('新版已下载并核对好，待安装'), swapping: t('正在换上新版') };
const NOTE = t('点「更新」会先下载并核对新版（这时实例照常用），再正常关掉所有实例，管理器关闭、换上新版，换好后自动重新打开。用 AUTO-MAS 的也可以在 AUTO-MAS 里更新，它用 AUTO-MAS 设置里的更新源和 CDK；这里的更新源和 CDK 用于这里和命令行 modavd update。');
const NOTE_CLI = t('这个管理器不能自己更新：关掉所有实例和管理器后运行 tools\\modavd.exe update install。用 AUTO-MAS 的也可以在 AUTO-MAS 里更新，它用 AUTO-MAS 设置里的更新源和 CDK。');

let pending = null;

async function runUpdateRequest(request, run) {
  if (pending || S.update?.checking || activeJob('update')) return;
  pending = request;
  update();
  try {
    await run();
  } catch (e) {
    toastError(e);
  } finally {
    pending = null;
    update();
  }
}

export function loadUpdate() {
  return api.get('/api/update').then(onUpdate).catch(() => {});
}

// GET /api/update, the "update" event and every answer of the settings API.
export function onUpdate(v) {
  S.update = v;
  showHandoff(v.handoff);
  update();
}

// The server grants the notification to one page across all manager windows.
const handoffClaims = new Set();
async function showHandoff(x) {
  if (!x || !x.id || handoffClaims.has(x.id)) return;
  handoffClaims.add(x.id);
  try {
    const claimed = await api.post('/api/update/handoff/take', { id: x.id });
    if (!claimed) return;
    if (claimed.ok) toast({ title: claimed.updated ? t('已更新到 {version}', { version: ver(claimed.version) }) : (claimed.message || t('已经是最新版本')), timeout: 9000 });
    else toast({ tone: 'err', title: t('新版没有换上'), text: (claimed.error && claimed.error.message) || claimed.message, advice: claimed.error && claimed.error.advice, timeout: 15000 });
  } catch {
    handoffClaims.delete(x.id);
  }
}

// 更新 may be clicked: this manager can come back after the swap, the root can be updated, a check found a newer
// version (or one is already downloaded), and no update is running.
const installable = (v) => !!(v && v.can_install && v.updatable && (v.update_available || v.prepared_version)
  && !pending && !v.checking && !activeJob('update'));

function installTitle(v) {
  if (!v) return '';
  if (activeJob('update')) return t('正在更新');
  if (!v.can_install) return t('这个管理器不能自己更新');
  if (!v.updatable) return v.not_updatable_reason;
  if (!v.update_available && !v.prepared_version && (!v.checked || v.error)) return t('先点「检查更新」');
  return '';
}

// The confirmation, then the update job (its end: actions.js notify, which closes this window on a hand-off). With
// instances running, a second confirmation names them: the update shuts them all down normally (as 关机 does).
function confirmInstall(v) {
  const target = ver(v.prepared_version || v.latest_version);
  const runningList = ((S.list && S.list.instances) || []).filter((x) => x.running);
  const running = runningList.length;
  const body = running
    ? t('先下载并核对新版，这时实例照常用；然后正常关掉正在运行的 {n} 台实例（安卓正常关机），管理器关闭、换上新版，换好后自动重新打开管理器。', { n: running })
    : t('先下载并核对新版，这时实例照常用（现在没有实例在运行）；然后管理器关闭、换上新版，换好后自动重新打开管理器。');
  const apply = () => runUpdateRequest({ kind: 'install' }, async () => {
    // what the user just agreed to shut down: one started while the download runs makes the update stop and ask again
    const j = await api.post('/api/update/apply', { confirmed: runningList.map((x) => x.index) });
    const seen = S.jobs.get(j.id);
    if (seen && seen.state !== 'running') notifyJob(seen);
    else {
      S.watch.add(j.id);
      onJob(j);
    }
  });
  const confirmStop = () => {
    const names = runningList.map((x) => quoted(x, x.index)).join(lang() === 'en' ? ', ' : '');
    const stop = btn('btn btn-primary', [icon('stop'), t('关机并更新')], () => { second.close(); apply(); });
    const second = openDialog({
      title: t('要关掉 {n} 台实例', { n: running }), light: true,
      body: h('div', { class: 'dlg-body' },
        h('p', { text: t('更新会正常关掉{names}，和点「关机」一样。实例里正在跑的游戏和任务会中断，更新完要自己再开机。', { names }) })),
      actions: { ok: stop },
    });
  };
  const go = btn('btn btn-primary', [icon('download'), t('更新')], () => {
    dlg.close();
    if (running) confirmStop();
    else apply();
  });
  const dlg = openDialog({
    title: t('更新到 {target}', { target }), sub: t('ModAVD 整包：模拟器、组件、脚本和管理器'), light: true,
    body: h('div', { class: 'dlg-body' },
      h('p', { text: body }),
      h('p', { class: 'f-hint', text: t('实例的数据（avd 文件夹）和设置都不动。正在新建的实例要先等它建完；用 modavd mcp 的 AI 助手等程序也要先关掉。') })),
    actions: { ok: go },
  });
}

// The chip: 设置, with a dot when a check found a newer ModAVD.
export function renderUpdateChip(chip, badge) {
  const v = S.update;
  const fresh = !!(v && v.update_available);
  badge.hidden = !fresh;
  chip.title = fresh ? t('有新版本 ModAVD {version}', { version: ver(v.latest_version) }) : t('设置');
  chip.setAttribute('aria-label', fresh ? t('设置，有新版本 ModAVD {version}', { version: ver(v.latest_version) }) : chip.title);
}

export function createUpdatePanel() {
  const box = h('div', { class: 'form-error', role: 'alert', hidden: true });
  const kv = h('dl', { class: 'kv', hidden: true });
  const msg = h('p', { class: 'upd-msg', hidden: true });
  const radios = ['github', 'mirrorchyan'].map((value) => h('input', { type: 'radio', name: 'upd-src', value }));
  const seg = h('div', { class: 'seg', role: 'radiogroup', 'aria-labelledby': 'upd-src-l' },
    h('label', null, radios[0], h('span', { text: 'GitHub' })), h('label', null, radios[1], h('span', { text: t('Mirror 酱') })));
  const cdk = h('input', { type: 'password', id: 'upd-cdk', class: 'input', autocomplete: 'off', spellcheck: 'false', maxlength: '256' });
  const cdkState = h('p', { class: 'f-hint' });
  const save = btn('btn btn-secondary', t('保存 CDK'), () => cdk.value.trim() && saveSettings({ cdk: cdk.value.trim() }, t('已保存 CDK')));
  const clear = btn('btn btn-ghost', t('清除'), () => saveSettings({ cdk: '' }, t('已清除 CDK')));
  const fields = h('div', { class: 'fields' },
    h('span', { class: 'f-label', id: 'upd-src-l', text: t('更新源') }), h('div', { class: 'f-ctl' }, seg),
    h('label', { class: 'f-label', for: 'upd-cdk', text: t('Mirror 酱 CDK') }),
    h('div', { class: 'f-ctl' }, h('div', { class: 'upd-cdk' }, cdk, save, clear), cdkState));
  const note = h('p', { class: 'f-hint' });
  const when = h('span', { class: 'foot-note', role: 'status' });
  const checkBtn = btn('btn btn-secondary', [icon('refresh'), t('检查更新')], () =>
    runUpdateRequest({ kind: 'check' }, () => api.post('/api/update/check').then(onUpdate)));
  const installBtn = btn('btn btn-primary', [icon('download'), t('更新')], () => installable(S.update) && confirmInstall(S.update), { disabled: true });
  for (const r of radios) r.addEventListener('change', () => r.checked && saveSettings({ source: r.value }));

  function saveSettings(body, done) {
    return runUpdateRequest({ kind: 'settings', source: body.source }, async () => {
      onUpdate(await api.post('/api/update/settings', body));
      if (done) {
        cdk.value = '';
        toast({ title: done });
      }
    });
  }

  const render = () => {
    const v = S.update;
    const job = activeJob('update');
    const checking = v?.checking || pending?.kind === 'check';
    const installing = !!job || pending?.kind === 'install';
    const blocked = !!pending || checking || installing;
    for (const r of radios) {
      r.disabled = !v || blocked;
      r.checked = r.value === (pending?.source || v?.source || 'github');
    }
    cdk.disabled = save.disabled = clear.disabled = !v || blocked;
    clear.hidden = !v?.cdk_set;
    checkBtn.disabled = blocked;
    if (!v) return;
    const rows = [];
    if (v.not_updatable_reason) rows.push([t('不能更新'), v.not_updatable_reason]);
    if (v.checked && v.update_available) {
      const source = v.latest_source === 'mirrorchyan' ? t('Mirror 酱') : 'GitHub';
      rows.push([t('最新版本'), t('可以更新到 {version}', { version: ver(v.latest_version) }) + paren(source)]);
    }
    if (v.update_available && v.required_automas) rows.push([t('要求 AUTO-MAS'), t('{version} 或更新（用 AUTO-MAS 的才要）', { version: v.required_automas })]);
    const phase = PHASE[v.phase] || '';
    if (phase) rows.push([t('状态'), v.prepared_version ? phase + colon() + ver(v.prepared_version) : phase]);
    const lr = v.last_result;
    const failure = v.last_update_failure || (lr?.action && lr.ok === false ? { message: lr.error, advice: lr.advice } : null);
    if (failure) {
      rows.push([t('上次'), t('更新没成功：{reason}', { reason: failure.message || t('原因未知') }),
        failure.advice || t('处理上述原因后，再试一次更新。')]);
    }
    kv.replaceChildren(...rows.flatMap(([key, value, advice]) => [
      h('dt', { text: key }),
      h('dd', null, h('span', { class: 'v' }, value, advice && h('span', { class: 'dim', text: advice }))),
    ]));
    kv.hidden = rows.length === 0;
    // the server's own message when the rows above do not say it: after a successful check it only repeats 最新版本
    // or 已是最新; otherwise it is news (macOS: the files and signature verified, ready to install offline; a check
    // that failed with a version already prepared)
    const line = job ? progressText(job) : (!v.checked && v.message) || '';
    setText(msg, line);
    msg.hidden = !line;
    setText(note, v.can_install ? NOTE : NOTE_CLI);
    if (v.error && !checking) showError(box, v.error);
    else box.hidden = true;
    setText(cdkState, v.cdk_set ? t('已填（加密保存在本机，只有这个 Windows 用户能读）') : v.source === 'mirrorchyan' ? t('没填：没有 CDK 时只能从 GitHub 下载') : t('选 Mirror 酱时才用到'));
    cdk.placeholder = v.cdk_set ? t('已填，输入新的会替换') : t('粘贴 CDK');
    const current = v.checked && !checking && !v.error && !v.not_updatable_reason && !v.update_available && !v.prepared_version;
    setText(when, current ? t('已是最新') : v.checked_at ? t('检查于 {time}', { time: clock(v.checked_at) }) : '');
    checkBtn.replaceChildren(checking ? h('span', { class: 'spin' }) : icon('refresh'), checking ? t('正在检查…') : t('检查更新'));
    attr(checkBtn, 'aria-busy', checking || null);
    installBtn.replaceChildren(installing ? h('span', { class: 'spin' }) : icon('download'), installing ? t('正在更新…') : t('更新'));
    const can = installable(v);
    installBtn.disabled = !can;
    attr(installBtn, 'aria-disabled', can ? null : 'true');
    attr(installBtn, 'aria-busy', installing || null);
    attr(installBtn, 'title', installTitle(v) || null);
  };
  render();
  return {
    body: h('div', { class: 'upd-panel' }, msg, box, kv, fields, note),
    foot: h('footer', { class: 'dlg-foot' }, when, checkBtn, installBtn),
    dispose: subscribe(render),
  };
}
