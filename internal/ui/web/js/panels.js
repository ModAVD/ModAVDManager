// The top bar's 组件 (the check and the components) and 问题反馈 (export logs, recent tasks and messages).

import { t, comma, stop, gap, quote, cap, enumComma } from './i18n.js';
import { h, icon, btn, keyed, showError, setText, attr } from './dom.js';
import { api } from './api.js';
import { S, update, subscribe, instance, jobsSorted, ksuOffered } from './store.js';
import { openDialog } from './ui.js';
import { openComponentFetch, activeJob, latestJob, progressText, createExportPanel, loadDiagnostics, storeBox, fillStoreBox, ksuBox, fillKSUBox } from './diagnostics.js';
import { KIND, KIND_ICON, STATE, STATE_TONE, clock, dur, label, quoted, defaultName, parseTime, pct, stripInst, stopMethod, diskInfoText, diskTrimText, diskCompactText, playStoreText, ksuText, gles32Text } from './format.js';
import * as A from './actions.js';

const advice = (text) => h('div', { class: 'advice' }, icon('bulb'), h('span', { text }));

// ---- check
let refreshAgain = false;

// The check is the host's and the root's, the same for every instance (host memory is not checked).
// refresh: a new check, not the cached one. Asked while one runs (components just installed), it runs again after.
export async function runCheck(refresh) {
  if (S.checking) {
    if (refresh) refreshAgain = true;
    return;
  }
  S.checking = true;
  S.checkError = null;
  update();
  try {
    S.check = await api.get('/api/check' + (refresh ? '?refresh=1' : ''));
    S.checkedAt = Date.now();
  } catch (e) {
    S.checkError = e;
  }
  S.checking = false;
  update();
  if (refreshAgain) {
    refreshAgain = false;
    runCheck(true);
  }
}

function checkSummary(c) {
  if (!c) return null;
  const items = c.items || [];
  const blockers = items.filter((x) => x.blocking && x.ok === false);
  const hints = items.filter((x) => (x.ok === false && !x.blocking) || x.ok == null);
  const tone = !c.ready || blockers.length ? 'err' : hints.length ? 'warn' : 'ok';
  return { tone, blockers, hints, n: items.length };
}

// ok / not ok / not checked; a failed item that does not block the boot is only a hint
function itemView(it) {
  if (it.ok === false && !it.blocking) return ['warn', 'alert', cap(t('提示'))];
  return it.ok ? ['ok', 'ok', cap(t('通过'))] : it.ok === false ? ['err', 'bad', cap(t('未通过'))] : ['idle', 'unknown', cap(t('未查'))];
}

// what needs doing first: blocking failures, then hints, then not checked, then passed (server order within each)
const RANK = (it) => (it.ok === false ? (it.blocking ? 0 : 1) : it.ok == null ? 2 : 3);

function checkRow() {
  const r = { ic: h('span', { class: 'ci-ic' }), title: h('span'), tag: h('span', { class: 'tag', text: t('不影响开机') }), reason: h('div', { class: 'ci-reason' }), adv: h('div', { class: 'ci-advice' }), state: h('span', { class: 'ci-state' }) };
  r.el = h('li', { class: 'check-item', tabindex: '-1' }, r.ic, h('div', null, h('div', { class: 'ci-title' }, r.title, r.tag), r.reason, r.adv), r.state);
  return r;
}

// 补全组件 under the 组件 item when it did not pass: the button (license dialog), then the running job's progress
// with 取消, then, when the last fetch failed, why and 重试. Built once per row and only updated.
function fetchBox() {
  const b = { id: '' };
  b.go = btn('btn btn-secondary btn-sm', null, openComponentFetch);
  b.text = h('span');
  b.running = h('div', { class: 'diag-running', role: 'status', hidden: true }, h('span', { class: 'spin' }), b.text,
    btn('btn btn-ghost btn-sm', t('取消'), () => b.id && A.cancelJob(b.id)));
  b.err = h('div', { class: 'form-error', role: 'alert', hidden: true });
  b.el = h('div', { class: 'ci-fetch' }, b.running, b.err, b.go);
  return b;
}

function fillFetchBox(b) {
  const run = activeJob('components');
  const last = run ? null : latestJob('components');
  const failed = last && last.state === 'failed' ? last : null;
  b.running.hidden = !run;
  b.go.hidden = !!run;
  if (run) {
    b.id = run.id;
    setText(b.text, progressText(run));
  }
  const sig = failed ? failed.id : '';
  if (b.sig !== sig) {
    b.sig = sig;
    if (failed) showError(b.err, { message: t('补全组件没有成功：{reason}', { reason: failed.error?.message || t('原因未知') }), advice: failed.error?.advice });
    b.err.hidden = !failed;
    b.go.replaceChildren(icon(failed ? 'refresh' : 'download'), failed ? t('重试') : t('补全组件'));
  }
}

function fillCheckRow(r, it) {
  const [tone, ic, word] = itemView(it);
  r.el.className = 'check-item tone-' + tone;
  if (r.icn !== ic) r.ic.replaceChildren(icon((r.icn = ic)));
  setText(r.title, it.title);
  r.tag.hidden = it.blocking;
  setText(r.reason, it.reason);
  const a = it.ok !== true && it.advice ? it.advice : '';
  const needsFetch = it.id === 'components' && it.ok === false;
  if (needsFetch && !r.fetch) r.fetch = fetchBox();
  if (r.a !== a || r.fetchShown !== needsFetch) {
    r.a = a;
    r.fetchShown = needsFetch;
    r.adv.replaceChildren(a ? advice(a) : '', needsFetch ? r.fetch.el : '');
  }
  if (needsFetch) fillFetchBox(r.fetch);
  setText(r.state, word);
}

function checkPanel() {
  const sum = h('div', { class: 'check-sum' });
  const box = h('div', { class: 'form-error', role: 'alert', hidden: true });
  const list = h('ul', { class: 'check-list' });
  const passList = h('ul', { class: 'check-list' });
  const passText = h('span');
  const passed = h('details', { class: 'passed tone-ok', hidden: true },
    h('summary', null, icon('ok'), passText, h('span', { class: 'spacer' }), icon('chevron')), passList);
  const comps = h('details', { class: 'comps', hidden: true });
  const when = h('span', { class: 'foot-note' });
  const again = btn('btn btn-secondary', null, () => runCheck(true));
  const rows = new Map();
  const passRows = new Map();
  const sigs = [];

  const render = () => {
    const c = S.check;
    if (sigs[0] !== S.checking) {
      sigs[0] = S.checking;
      again.replaceChildren(S.checking ? h('span', { class: 'spin' }) : icon('refresh'), S.checking ? t('正在检查…') : t('重新检查'));
      attr(again, 'aria-busy', S.checking || null);
      attr(again, 'aria-disabled', S.checking || null);
    }
    setText(when, S.checking ? t('要几秒：硬件加速检查和 Vulkan 探测') : S.checkedAt ? t('检查于 {time}', { time: clock(S.checkedAt) }) : '');
    if (S.checkError) showError(box, S.checkError);
    box.hidden = !S.checkError;
    if (!c) {
      if (S.checking && !list.firstChild) {
        sum.replaceChildren(h('div', { class: 'sk sk-row' }));
        list.replaceChildren(...[1, 2, 3, 4, 5, 6, 7].map(() => h('li', { class: 'sk sk-row' })));
        sum.classList.add('skel');
        list.classList.add('skel');
      }
      return;
    }
    if (list.classList.contains('skel')) {
      list.replaceChildren();
      list.classList.remove('skel');
      sum.classList.remove('skel');
    }
    const s = checkSummary(c);
    const [head, line] = {
      err: [t('暂时不能开机'), t('{blockers} 项必需检查没通过，按下面的建议处理后再检查一次。', { blockers: s.blockers.length })],
      warn: [t('可以开机，有提示'), t('{hints} 项需要留意，不影响开机。', { hints: s.hints.length })],
      ok: [t('这台电脑可以开机'), t('{n} 项检查都通过了。', { n: s.n })],
    }[s.tone];
    sum.className = 'check-sum tone-' + s.tone;
    sum.replaceChildren(icon({ ok: 'ok', warn: 'alert', err: 'bad' }[s.tone]), h('div', null, h('strong', { text: head }), h('span', { text: line })));

    const items = [...(c.items || [])].sort((a, b) => RANK(a) - RANK(b));
    const good = items.filter((x) => x.ok === true);
    keyed(list, rows, items.filter((x) => x.ok !== true), (it) => it.id, checkRow, fillCheckRow);
    keyed(passList, passRows, good, (it) => it.id, checkRow, fillCheckRow);
    passed.hidden = !good.length;
    setText(passText, good.length === items.length ? t('查看详情') : t('其余 {n} 项已通过', { n: good.length }));

    const cs = (c.components || []).filter((x) => !x.optional);
    comps.hidden = !cs.length;
    const sig = JSON.stringify(cs);
    if (sig !== sigs[1]) {
      sigs[1] = sig;
      if (cs.some((x) => !x.installed)) comps.open = true;
      comps.replaceChildren(
        h('summary', null, t('必需组件'), h('span', { class: 'muted', text: t('{n} / {total} 已安装', { n: cs.filter((x) => x.installed).length, total: cs.length }) }), h('span', { class: 'spacer' }), icon('chevron')),
        ...cs.map((x) => h('div', { class: 'comp-row' },
          h('span', { text: x.name }),
          h('span', { class: 'v', text: [x.version, x.build].filter(Boolean).join(' · ') }),
          h('span', { class: 'pill tone-' + (x.installed ? 'ok' : 'err'), text: cap(x.installed ? t('已安装') : t('缺少')) }))));
    }
  };
  // focus(id): the row of that check item, the passed ones unfolded first when it is among them (ModAVD/ModAVD#368:
  // 组件 opened from a refused 开机 lands on the item that did not pass); null when there is no such row
  const focus = (id) => {
    const failed = rows.get(id);
    if (failed) return failed.el;
    const ok = passRows.get(id);
    if (!ok) return null;
    passed.open = true;
    return ok.el;
  };
  const un = subscribe(render);
  render();
  if (!S.check && !S.checking) runCheck(false);
  return { body: h('div', null, sum, box, list, passed, comps, h('div', { class: 'section-actions' }, when, again)), dispose: un, focus };
}

// The optional components of the root: the Google Play Store's files, KernelSU's (when this root offers it) and any
// other optional component the server lists. box(target) is the block of 'playStore' or 'ksu' while it is shown.
function optionalPanel() {
  const store = storeBox('check');
  const ksu = ksuBox();
  const error = h('div', { class: 'form-error', role: 'alert', hidden: true });
  const list = h('div', { class: 'diag-components', 'data-empty': t('正在读取组件状态…') });
  let components;
  let shownError;
  const render = () => {
    store.el.hidden = !S.components?.play_store;
    if (!store.el.hidden) fillStoreBox(store);
    ksu.el.hidden = !ksuOffered();
    if (!ksu.el.hidden) fillKSUBox(ksu);
    if (shownError !== S.componentsError) {
      shownError = S.componentsError;
      if (shownError) showError(error, shownError);
      error.hidden = !shownError;
    }
    if (components !== S.components) {
      components = S.components;
      const rows = (components?.components || []).filter((component) => component.optional && (component.id !== 'play-store' || !components.play_store));
      list.replaceChildren(...rows.map((component) => h('div', { class: 'comp-row' },
        h('span', { text: component.name || component.id }),
        h('span', { class: 'v', text: [component.version, component.build].filter(Boolean).join(' · ') }),
        h('span', { class: 'pill tone-' + (component.installed ? 'ok' : 'idle'),
          text: cap(component.installed ? t('已安装') : t('未安装')) }))));
    }
    list.hidden = !list.childElementCount && !!(components || shownError);
  };
  const un = subscribe(render);
  render();
  loadDiagnostics().catch(() => {});
  const box = (target) => {
    const b = target === 'playStore' ? store : target === 'ksu' ? ksu : null;
    return b && !b.el.hidden ? b : null;
  };
  return { body: h('div', null, error, store.el, ksu.el, list), dispose: un, render, box };
}

// The item that keeps the root from booting: the first blocking check that did not pass, else 组件 when a required
// component is missing; null while the root can boot.
function blocker() {
  const c = S.check;
  if (!c || c.ready !== false) return null;
  const first = (c.items || []).find((x) => x.blocking && x.ok === false);
  return first ? first.id : (c.components || []).some((x) => !x.installed && !x.optional) ? 'components' : null;
}

// ---- 组件: 电脑检查 (what blocks a boot, the required components and 补全组件) above, 可选组件 below
let comps = null;

// openComponents(target): the dialog at target: a check item id (its row), 'playStore' or 'ksu' (that block, once the
// components are read), or nothing: the item that keeps the root from booting, else the top. A click handler passes
// an event: ignored.
export function openComponents(target) {
  if (typeof target !== 'string') target = null;
  if (!comps?.ctl.isTop()) {
    const previous = comps;
    const check = checkPanel();
    const optional = optionalPanel();
    const sections = [[t('电脑检查'), check, 'components-check'], [t('可选组件'), optional, 'components-optional']].map(([title, panel, id]) =>
      h('section', { class: 'manager-section', 'aria-labelledby': id }, h('h3', { class: 'sec-title', id, text: title, tabindex: '-1' }), panel.body));
    const ctl = openDialog({ title: t('组件'), cls: 'dlg-check', light: true, body: h('div', { class: 'dlg-body' }, sections) });
    const self = { ctl, sections, check, optional, pending: null };
    // a block of 可选组件 shows up once GET /api/components answers: go there then (the first render after it)
    self.un = subscribe(() => { if (self.pending) goOptional(self); });
    comps = self;
    ctl.onClose.push(() => { check.dispose(); optional.dispose(); self.un(); comps = previous; });
  }
  if (target === 'playStore' || target === 'ksu') {
    comps.pending = target;
    goOptional(comps);
    return;
  }
  comps.pending = null;
  const item = target || blocker();
  const row = item && comps.check.focus(item);
  const destination = row || comps.sections[0].firstElementChild;
  destination.focus({ preventScroll: true });
  // a row: only as far as needed, so the summary above it stays in sight when it fits
  destination.scrollIntoView({ block: row ? 'nearest' : 'start' });
}

function goOptional(c) {
  c.optional.render();
  const box = c.optional.box(c.pending);
  if (!box) return;
  c.pending = null;
  const element = [box.get || box.download, box.own].find((button) =>
    button && !button.disabled && !button.closest?.('[hidden]') && button.getAttribute('aria-disabled') !== 'true') || box.el;
  element.scrollIntoView({ block: 'nearest' });
  element.focus({ preventScroll: true });
}

// The 组件 chip in the top bar: plain while the root can boot; red, glowing on and off, while it cannot (ModAVD/ModAVD#381:
// no banner on the main page). Its name says why: the missing components and the other checks that did not pass.
export function renderComponentsChip(chip, dot) {
  const c = S.check;
  const blocked = !!c && c.ready === false;
  let why = [];
  if (blocked) {
    const missing = (c.components || []).filter((x) => !x.installed && !x.optional).map((x) => x.name);
    const failed = (c.items || []).filter((x) => x.blocking && x.ok === false && !(x.id === 'components' && missing.length));
    why = [missing.length && t('缺少的组件：') + gap() + missing.join(enumComma()), ...failed.map((x) => x.title + t('未通过'))].filter(Boolean);
  }
  // the reasons are sentences of their own (中文 。, English ". "), not a comma list that puts a capital letter after a comma
  const name = blocked ? t('组件') + ' · ' + [t('这个目录现在还不能开机'), ...why].join(stop() + gap()) : t('组件');
  chip.classList.toggle('is-blocked', blocked);
  attr(chip, 'aria-label', name);
  attr(chip, 'title', name);
  dot.hidden = !blocked;
}

// ---- 问题反馈: 导出日志 and 最近任务和消息 (the check moved to 组件)
let feedback = null;

function showFeedback(target, { job } = {}) {
  if (!feedback?.ctl.isTop()) {
    const previous = feedback;
    const logs = createExportPanel();
    const activity = activityPanel();
    const panels = [[t('导出日志'), logs], [t('最近任务和消息'), activity]];
    const sections = panels.map(([title, panel]) => h('section', { class: 'manager-section' },
      h('h3', { class: 'sec-title', text: title, tabindex: '-1' }), panel.body));
    const ctl = openDialog({ title: t('问题反馈'), cls: 'dlg-check', light: true, body: h('div', { class: 'dlg-body' }, sections) });
    feedback = { ctl, sections, activity };
    ctl.onClose.push(() => { for (const [, panel] of panels) panel.dispose(); feedback = previous; });
  }
  const destination = feedback.activity.row(job) || feedback.sections[target].firstElementChild;
  destination.focus({ preventScroll: true });
  destination.scrollIntoView({ block: 'start' });
}

// openFeedback: 问题反馈, at 导出日志. The instances' own export is gone: the logs are exported from here only.
export function openFeedback() { showFeedback(0); }

export function openActivity(job) { showFeedback(1, { job }); }

// ---- activity
function activityPanel() {
  const list = h('ul', { class: 'jobs' });
  const empty = h('div', { class: 'act-empty' }, icon('pulse'), h('p', { text: t('还没有任务') }),
    h('p', { class: 'muted', text: t('新建、开机、关机、安装 APK 和磁盘操作都会显示在这里。') }));
  const logBox = h('div', { class: 'loglines', role: 'log', 'aria-label': t('最近的消息'), 'data-empty': t('暂无消息') });
  const rows = new Map();
  let shown = 0;
  let first = null;

  const render = () => {
    const jobs = jobsSorted();
    empty.hidden = jobs.length > 0;
    keyed(list, rows, jobs, (j) => j.id, jobRow, updateJob);
    // messages: append what is new; rebuild when the buffer was trimmed at the front
    const logs = S.logs;
    if (logs[0] !== first || logs.length < shown) { logBox.replaceChildren(); shown = 0; first = logs[0]; }
    if (logs.length !== shown) {
      const atEnd = logBox.scrollHeight - logBox.scrollTop - logBox.clientHeight < 24;
      logBox.append(...logs.slice(Math.max(shown, logs.length - 200)).map(logLine));
      while (logBox.childNodes.length > 200) logBox.firstChild.remove();
      shown = logs.length;
      if (atEnd) logBox.scrollTop = logBox.scrollHeight;
    }
    for (const r of rows.values()) fillJobLog(r);
  };
  const un = subscribe(render);
  render();
  logBox.scrollTop = logBox.scrollHeight;
  return { body: h('div', null, list, empty, h('h4', { class: 'sec-title', text: t('消息') }), logBox), row: id => rows.get(id)?.el, dispose: un };
}

const logLine = (l) => h('span', { class: 'll ' + (l.level === 'error' || l.level === 'warn' ? l.level : '') },
  h('span', { class: 'll-t', text: clock(l.time) }), l.msg);

function jobRow(j) {
  const r = { id: j.id };
  r.title = h('div', { class: 'job-title' });
  r.meta = h('div', { class: 'job-meta' });
  r.why = h('div', { class: 'job-why', hidden: true });
  r.pill = h('span', { class: 'pill' });
  r.msg = h('span');
  r.pctEl = h('span');
  r.fill = h('i');
  r.bar = h('div', { class: 'bar' }, r.fill);
  r.prog = h('div', { class: 'job-prog' }, h('div', { class: 'job-msg' }, r.msg, r.pctEl), r.bar);
  r.err = h('div', { class: 'job-err' });
  r.warn = h('ul', { class: 'job-warn' });
  r.res = h('div', { class: 'job-res' });
  r.cancel = btn('btn btn-secondary btn-sm', t('取消等待'), () => A.cancelJob(j.id));
  r.cancelHint = h('span', { class: 'muted', text: t('只停止等待，模拟器会继续开机。') });
  r.acts = h('div', { class: 'job-acts' }, r.cancel, r.cancelHint);
  r.logs = h('div', { class: 'loglines', 'data-empty': t('暂无消息') });
  r.sum = h('summary');
  r.det = h('details', null, r.sum, r.logs);
  r.det.addEventListener('toggle', () => fillJobLog(r));
  r.el = h('li', { class: 'job', tabindex: '-1' },
    h('div', { class: 'job-head' }, h('span', { class: 'job-ic' }, icon(KIND_ICON[j.kind] || 'pulse')), h('div', { class: 'job-titles' }, r.title, r.meta, r.why), r.pill),
    r.prog, r.err, r.warn, r.res, r.acts, r.det);
  return r;
}

function updateJob(r, j) {
  // components / collect-info belong to the root (index -1): no instance name
  const rootJob = j.index < 0;
  const inst = rootJob ? null : instance(j.index);
  const name = rootJob ? '' : inst ? label(inst) : defaultName(j.index);
  if (r.name !== name) {
    r.name = name;
    r.title.replaceChildren(rootJob ? cap(KIND[j.kind] || j.kind) : cap(KIND[j.kind] || j.kind) + gap() + quote(name));
  }
  // the name the user gave is what is shown; the file name and the number are the hover text, as on the card
  attr(r.title, 'title', inst ? `${inst.name} · ${t('编号 {index}', { index: inst.index })}` : null);
  const running = j.state === 'running';
  const t0 = parseTime(j.created_at);
  const took = t0 && ((parseTime(j.finished_at) || Date.now()) - t0) / 1000;
  const tookText = !took ? '' : running ? t('已进行 {time}', { time: dur(took) }) : j.kind === 'disk-trim' ? t('触发请求用时 {time}', { time: dur(took) }) : t('用时 {time}', { time: dur(took) });
  setText(r.meta, clock(j.created_at) + (tookText ? ' · ' + tookText : ''));
  setText(r.pill, j.kind === 'disk-trim' && j.state === 'done' ? t('已触发') : STATE[j.state] || j.state);
  attr(r.pill, 'class', 'pill tone-' + (STATE_TONE[j.state] || 'idle'));

  r.prog.hidden = !running;
  if (running) {
    const p = j.progress;
    // 补全 / 移除 Google Play 商店 report no percentage while they run (done 0 of 1000)
    const n = j.kind === 'playstore-install' || j.kind === 'playstore-uninstall' || j.kind.startsWith('gles32-') ? null : pct(p);
    setText(r.msg, (p && stripInst(p.message)) || (j.kind === 'stop' ? t('正在关机…') : j.kind === 'install' ? t('正在安装…')
      : j.kind === 'disk-info' ? t('正在查看磁盘占用…') : j.kind === 'disk-trim' ? t('正在触发磁盘回收…') : j.kind === 'disk-compact' ? t('正在整理磁盘…') : j.kind === 'clone' ? t('正在复制实例…')
      : j.kind === 'playstore-install' ? t('正在补全 Google Play 商店…') : j.kind === 'playstore-uninstall' ? t('正在移除 Google Play 商店…')
      : j.kind === 'gles32-on' ? t('正在开启报告 GLES 3.2…') : j.kind === 'gles32-off' ? t('正在关闭报告 GLES 3.2…')
      : j.kind === 'playstore-import' ? t('正在核对文件…') : t('进行中…')));
    setText(r.pctEl, n == null ? '' : Math.round(n) + '%');
    r.bar.classList.toggle('indet', n == null);
    r.fill.style.width = n == null ? '' : n.toFixed(1) + '%';
  }
  const cancelBackend = j.kind === 'import-game' || j.kind === 'components' || j.kind === 'collect-info' || j.kind === 'playstore-import';
  r.acts.hidden = !(running && (j.kind === 'start' || j.kind === 'disk-compact' || j.kind === 'clone' || cancelBackend));
  setText(r.cancel, j.kind === 'disk-compact' ? t('取消整理') : j.kind === 'clone' ? t('取消复制') : cancelBackend ? t('取消') : t('取消等待'));
  r.cancelHint.hidden = j.kind === 'disk-compact' || j.kind === 'clone' || cancelBackend;

  // 已取消: say why (stopped waiting, or a 关机 cut the boot short)
  const why = j.state === 'canceled' && j.error ? j.error.message || '' : '';
  setText(r.why, why);
  r.why.hidden = !why;

  const e = j.state === 'failed' && j.error;
  r.err.hidden = !e;
  const esig = e ? e.message + e.advice : '';
  if (r.esig !== esig) {
    r.esig = esig;
    r.err.replaceChildren(e ? h('strong', { text: e.message || t('没有成功') }) : '', e && e.advice ? advice(e.advice) : '');
  }
  const warns = [...new Set([...(j.warnings || []), ...((j.result && j.result.warnings) || [])])];
  r.warn.hidden = !warns.length;
  if (r.wsig !== warns.join()) {
    r.wsig = warns.join();
    r.warn.replaceChildren(...warns.map((w) => h('li', null, icon('alert'), h('span', { text: w }))));
  }
  const res = j.state === 'done' ? resultText(j) : '';
  setText(r.res, res);
  r.res.hidden = !res;

  let n = 0;
  for (const l of S.logs) if (l.job_id === j.id) n++;
  r.det.hidden = !n;
  if (r.n !== n) r.sum.replaceChildren(t('过程（{n} 条）', { n: (r.n = n) }), icon('chevron'));
}

function fillJobLog(r) {
  if (!r.det.open) return;
  const lines = S.logs.filter((l) => l.job_id === r.id);
  if (r.logs.childNodes.length === lines.length) return;
  r.logs.replaceChildren(...lines.map(logLine));
  r.logs.scrollTop = r.logs.scrollHeight;
}

function resultText(j) {
  const r = j.result;
  if (!r) return '';
  if (j.kind === 'stop') return stopMethod(r.method) + (r.seconds ? comma() + dur(r.seconds) : '') + stop();
  if (j.kind === 'install') {
    const name = r.package || r.apk || 'APK';
    return r.output ? t('已装好 {name}（{output}）', { name, output: r.output.trim() }) : t('已装好 {name}', { name });
  }
  if (j.kind === 'disk-info') return diskInfoText(r);
  if (j.kind === 'disk-trim') return diskTrimText();
  if (j.kind === 'disk-compact') return diskCompactText(r);
  if (j.kind === 'clone') return r.instance ? t('已复制成{copy}', { copy: quoted(r.instance, r.instance.index) }) : '';
  if (j.kind === 'components') return t('组件补全完成。');
  if (j.kind === 'collect-info') return r.zip_path ? t('问题包：{path}', { path: r.zip_path }) : t('问题包已生成。');
  if (j.kind.startsWith('playstore-')) return playStoreText(j.kind, r);
  if (j.kind.startsWith('ksu-')) return ksuText(j.kind, r);
  if (j.kind.startsWith('gles32-')) return gles32Text(j.kind, r);
  if (!r.launched) return t('模拟器本来就在运行，只重做了开机后的设置。');
  return [t('安卓开机 {boot}，共 {total}', { boot: dur(r.boot_seconds || 0), total: dur(r.total_seconds || 0) }), r.first_boot && t('完成了首次初始化'),
    r.zygote_restarted && t('挂了客体库补丁（安卓框架重启过一次）')].filter(Boolean).join(comma()) + stop();
}
