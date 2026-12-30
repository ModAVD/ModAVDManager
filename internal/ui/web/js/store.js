// The one state object and a render scheduler: update() batches every change into one frame.

export const S = {
  info: null, // GET /api/info
  list: null, // ListResult; null until the first load
  loadError: null, // ApiError when the first load failed
  jobs: new Map(), // id -> Job
  cancelingUpdate: null, // job id while the cancellation request is in flight
  createBatches: new Map(), // id -> the create jobs and aggregate cancel request for that batch
  watch: new Set(), // job ids started from this window (toast when they finish)
  logs: [], // {time, level, msg, job_id}
  check: null, // CheckResult
  checking: false,
  checkError: null,
  update: null, // GET /api/update and the "update" event
  components: null, // GET /api/components
  componentsError: null,
  conn: 'connecting', // connecting | open | lost | auth
  lostAt: 0, // when the event stream went down (0 while it is up)
  pending: {}, // index -> kind while the POST is in flight
  phone: null, // PhoneView: 手机访问 (phone.js)
  proxyMarks: {}, // index -> {index, tone, text}: the split-arrow mark of a running instance (the proxy event)
};

const subs = new Set();
let queued = false;

export function update() {
  if (queued) return;
  queued = true;
  requestAnimationFrame(() => {
    queued = false;
    for (const f of [...subs]) {
      try { f(S); } catch (e) { console.error(e); }
    }
  });
}

export function subscribe(f) {
  subs.add(f);
  return () => subs.delete(f);
}

export function instance(i) {
  return (S.list && S.list.instances.find((x) => x.index === i)) || null;
}

const jobNum = (j) => parseInt(String(j.id).replace(/\D/g, ''), 10) || 0;

export function newestFirst(a, b) {
  return (Date.parse(b.created_at) || 0) - (Date.parse(a.created_at) || 0) || jobNum(b) - jobNum(a);
}

export function jobsSorted() {
  return [...S.jobs.values()].sort(newestFirst);
}

export function lastJob(i, running) {
  let best = null;
  for (const j of S.jobs.values()) {
    if (j.index !== i || (running && j.state !== 'running')) continue;
    if (!best || newestFirst(j, best) < 0) best = j;
  }
  return best;
}

// The root check did not find a usable engine. To gate one instance, use its own bootGate instead.
export function rootBlocked() {
  return !!S.check && S.check.ready === false;
}

// KernelSU (实验) is offered on this root: the root has its files (ready), or the official module can be downloaded
// (download_available), as GET /api/components kernelsu says. While neither holds (the official module not yet
// published and nothing imported from the command line) the page shows no way in: not its block under 组件, not
// 「启用 KernelSU」 in an instance's menu. Unknown (the components not read yet) counts as not offered.
export function ksuOffered() {
  const k = S.components && S.components.kernelsu;
  return !!(k && k.install_supported && (k.ready || k.download_available));
}

// hostCan: whether this manager can do something on this computer at all, whatever the instance (RootInfo.capabilities).
// An older back end does not say: then it is old, what the page went by before.
export function hostCan(name, old = true) {
  return (S.info?.root?.capabilities || S.list?.capabilities)?.[name] ?? old;
}
// the required components can be downloaded here; elsewhere they are put there by hand
export const canFetchComponents = () => !S.list?.manual_sdk_advice && hostCan('components_fetch');

// No archive UI is offered until the back end advertises support for this host.
export function instanceArchiveOffered() {
  return !!((S.info?.root || S.list)?.instance_archive_supported);
}

// The engine entry points in the page need an engine beyond classic to offer
// (RootInfo.engines, built from engine.Spec) or the preview switch (for engines
// still behind it). Without either nothing new is shown and nothing new is sent,
// and the page is what it was.
export function previewEngines() {
  return !!(S.list && (S.list.preview_engines || (Array.isArray(S.list.engines) && S.list.engines.length)));
}
