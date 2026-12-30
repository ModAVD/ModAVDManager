// What opens the pages of the manager itself in the panel on the right, the check they and the cards go by, and the 组件 entry
// in the top bar. The pages: pane-comp.js, pane-lic.js, pane-feed.js, pane-manager.js.

import { stop, gap, enumComma } from './i18n.js';
import { attr } from './dom.js';
import { T } from './copy.js';
import { api } from './api.js';
import { S, update, canFetchComponents } from './store.js';
import { unseenProblems } from './problems.js';
import { requiredComponents, hasNextEngine, partName } from './images.js';
import { activeJob } from './diagnostics.js';
import { leaveDialogs } from './ui.js';
import { openPane } from './pane.js';

const show = (where, byKey) => leaveDialogs(() => openPane(where, byKey));

// ---- the check
let refreshAgain = false;

// The check is the host's and the root's, the same for every instance (host memory is not checked).
// refresh: a new check, not the server's kept one. Asked while one runs (components just installed), it runs again after.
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

// ---- 组件. target: 'playStore' or 'ksu', the row with these files
export function openComponents(target = '', byKey = false) {
  show({ kind: 'comp', field: typeof target === 'string' ? target : '' }, byKey);
}

// what is downloaded: the image of the new instances, or on a host without them the Android 14 one
export const SDK_SIZE = { next: '2.2 GB', classic: '1.5 GB' };

// openComponentFetch: the license, and behind it the download. opts: engine, whose files ('next'; a host without the new engine
// has its own); playStore, the Play Store's files are wanted too (only such a host still offers them); pick, another source is
// wanted. While one runs, or where the files have to be put there by hand, 组件 says so.
export function openComponentFetch(opts) {
  const { engine, playStore = false, pick = false } = opts && typeof opts === 'object' ? opts : {};
  const next = hasNextEngine(S.list);
  const files = engine ? String(engine) : next ? 'next' : 'classic';
  if (files === 'classic' && next) return; // Windows: Android 14 downloads are retired
  if (!canFetchComponents() || activeJob('components') || activeJob('playstore-import')) return void openComponents();
  show({ kind: 'comp', page: 'lic', field: { files, named: !!engine, playStore, pick } });
}

// the terms of a runtime of 补帧, and behind them its download
export const openFrameFetch = (id) => show({ kind: 'comp', page: 'lic', field: { frames: id } });

// The 组件 entry in the top bar: plain while the root can boot; red, glowing on and off, while it cannot (ModAVD/ModAVD#381:
// no banner on the main page). Its name says why.
export function renderComponentsChip(chip) {
  const c = S.check;
  const blocked = !!c && c.ready === false;
  let why = [];
  if (blocked) {
    const missing = requiredComponents(c).filter((x) => !x.installed).map(partName);
    const failed = (c.items || []).filter((x) => x.blocking && x.ok === false && !(x.id === 'components' && missing.length));
    why = [missing.length && T.comp.missing(missing.join(enumComma())), ...failed.map((x) => T.comp.failed(T.comp.item[x.id] || x.title))].filter(Boolean);
  }
  // sentences of their own (中文 。, English ". "), not a comma list that puts a capital letter after a comma
  const name = blocked ? T.page.comp + ' · ' + [T.comp.cant, ...why].join(stop() + gap()) : T.page.comp;
  chip.classList.toggle('is-alarm', blocked);
  attr(chip, 'aria-label', name);
  attr(chip, 'title', name);
}

// ---- 问题反馈

// openFeedback: from the top bar. While a problem has not been seen it goes to the newest one (a failed task before an instance
// whose creation was not finished); all that is listed counts as seen then.
export function openFeedback(byKey = false) {
  const fresh = unseenProblems();
  const p = fresh.find((x) => x.job) || fresh[0];
  show({ kind: 'feed', field: p ? { job: p.job, inst: p.inst } : '' }, byKey);
}

// openActivity: at one record: the row of job (a task id) when it is listed, else that of inst (an instance whose creation failed
// with no task of this manager behind it), else the top of the records. A card, 查看详情 of a receipt and the status line come
// here. Only the one it was opened for is seen then, the status line goes on showing the others; asked for none, it is like
// 问题反馈.
export function openActivity(job, inst) {
  show({ kind: 'feed', field: { job, inst, one: job != null || inst != null, records: true } });
}

// ---- 设置. target: 'update', or 'usage': what takes up the disk is counted at once
export function openManagerSettings(target = '', byKey = false) {
  show({ kind: 'set', field: typeof target === 'string' ? target : '' }, byKey);
}
