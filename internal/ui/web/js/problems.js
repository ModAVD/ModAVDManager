// What went wrong and has not been looked at (ModAVD/ModAVD#381). A problem is a task of this manager that failed (any kind:
// 开机, 关机, 新建, 下载组件, 导入, 导出 …; one the user canceled is not), or an instance whose creation was not finished with no
// task of this manager behind it (created from the command line). What always holds (no graphics acceleration, disk space)
// is no problem here. The status line shows the ones not seen; 问题反馈 lists them all, and listed there is seen, except when
// it was opened for one of them (查看详情): then only that one is.
// The keys seen are kept by the back end (pagestate.js): the next start of the manager does not bring the same ones back.
import { gap, quote, cap } from './i18n.js';
import { S, instance, jobsSorted, update } from './store.js';
import { KIND, label, defaultName } from './format.js';
import { isSeen, see } from './pagestate.js';

const MAX = 100; // fewer than are remembered as seen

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
// ids start over with the manager; an instance by its number and its creation error, forgotten when it is deleted).
export function problems() {
  const out = jobsSorted().filter((j) => j.state === 'failed').map((j) => ({ key: `job:${j.id}@${j.created_at || ''}`, job: j.id, text: jobName(j) }));
  for (const inst of createFailures()) {
    out.push({ key: createKey(inst), inst: inst.index, text: quote(label(inst)) });
  }
  return out.slice(0, MAX); // more than what is remembered could never all be seen
}

const createKey = (inst) => `${inst.index}:create:${inst.creation_log || inst.creation_error || ''}`;
// what the same thing is called when the manager has been started again and its task is gone
function later(p) {
  const job = p.job && S.jobs.get(p.job);
  const inst = job && ['create', 'resume'].includes(job.kind) && instance(job.index);
  return inst?.status === 'create_failed' ? [createKey(inst)] : [];
}

// the problems not seen yet
export const unseenProblems = () => problems().filter((p) => !isSeen(p.key));

// The oldest of the record go first, so the newest failures are what stays: the ones marked now go in at the end, the
// oldest of them first (problems() is newest first).
export function markSeen(list) {
  if (list.every((p) => isSeen(p.key))) return;
  see(list.flatMap((p) => [p.key, ...later(p)]).reverse());
  update();
}
