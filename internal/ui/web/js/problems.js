// What went wrong and has not been looked at (ModAVD/ModAVD#381). A problem is a task of this manager that failed (any kind:
// 开机, 关机, 新建, 下载组件, 导入, 导出 …; one the user canceled is not), or an instance whose creation was not finished with no
// task of this manager behind it (created from the command line). What always holds (no graphics acceleration, disk space)
// is no problem here. The status line shows the ones not seen; 问题反馈 lists them all, and listed there is seen, except when
// it was opened for one of them (查看详情): then only that one is.
// The keys seen are kept in this browser profile, per root folder, the last SEEN_MAX of them: a reload does not bring the
// same ones back.
import { gap, quote, cap } from './i18n.js';
import { S, instance, jobsSorted, update } from './store.js';
import { KIND, label, defaultName } from './format.js';

const SEEN_MAX = 100;
const rootDir = () => S.info?.root?.root || S.list?.root || '';
const seenStore = (root) => 'modavd.feedback.seen:' + root;
let seen = null; // { root, keys }

// the keys seen on this root; null until the root is known (nothing lights up, nothing is marked before that)
function seenKeys() {
  const root = rootDir();
  if (!root) return null;
  if (seen?.root !== root) {
    let keys = [];
    try { keys = JSON.parse(localStorage.getItem(seenStore(root)) || '[]'); } catch { keys = []; } // storage blocked: nothing seen yet
    seen = { root, keys: new Set(Array.isArray(keys) ? keys.filter((k) => typeof k === 'string') : []) };
  }
  return seen;
}

// the instances that read 新建失败 with no 新建 / 重试初始化 task of this manager behind them (a canceled one counts:
// the user stopped it), by number
export function createFailures() {
  const jobs = [...S.jobs.values()];
  return (S.list?.instances || []).filter((inst) => inst.status === 'create_failed'
    && !jobs.some((j) => j.index === inst.index && (j.kind === 'create' || j.kind === 'resume')));
}

const jobName = (j) => {
  if (j.index < 0) return cap(KIND[j.kind] || j.kind);
  const inst = instance(j.index);
  return cap(KIND[j.kind] || j.kind) + gap() + quote(inst ? label(inst) : defaultName(j.index));
};

// The problems, newest task first, then the 新建失败 instances; key: what 「seen」 remembers (a job id with its time: the
// ids start over with the manager; an instance by number, name and its creation error).
export function problems() {
  const out = jobsSorted().filter((j) => j.state === 'failed').map((j) => ({ key: `job:${j.id}@${j.created_at || ''}`, job: j.id, text: jobName(j) }));
  for (const inst of createFailures()) {
    out.push({ key: `create:${inst.index}:${inst.name || ''}:${inst.creation_log || inst.creation_error || ''}`, inst: inst.index, text: quote(label(inst)) });
  }
  return out.slice(0, SEEN_MAX); // what the record can hold: more than that could never all be seen
}

// the problems not seen yet
export function unseenProblems() {
  const s = seenKeys();
  return s ? problems().filter((p) => !s.keys.has(p.key)) : [];
}

// The keys are kept oldest first and the record is cut at its front, so the newest failures are what stays: the ones
// marked now go in at the end, the oldest of them first (problems() is newest first, and at most SEEN_MAX long).
export function markSeen(list) {
  const s = seenKeys();
  const fresh = s ? list.filter((p) => !s.keys.has(p.key)) : [];
  if (!fresh.length) return;
  for (const p of [...list].reverse()) {
    s.keys.delete(p.key);
    s.keys.add(p.key);
  }
  const keys = [...s.keys].slice(-SEEN_MAX);
  s.keys = new Set(keys);
  try { localStorage.setItem(seenStore(s.root), JSON.stringify(keys)); } catch { /* storage blocked: seen until a reload */ }
  update();
}
