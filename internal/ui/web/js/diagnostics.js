// The files of the root (GET /api/components) and the tasks of the manager itself: what 组件 (pane-comp.js) and the pages that need
// these files read and start.

import { T } from './copy.js';
import { S, update, newestFirst, hostCan } from './store.js';
import { api } from './api.js';
import * as A from './actions.js';

export function loadDiagnostics() {
  return api.get('/api/components').then((v) => { S.components = v; S.componentsError = null; update(); }).catch((e) => {
    S.componentsError = e;
    update();
    throw e;
  });
}

export const latestJob = (kind) => [...S.jobs.values()].filter((j) => j.kind === kind).sort(newestFirst)[0] || null;
export const activeJob = (kind) => [...S.jobs.values()].filter((j) => j.kind === kind && j.state === 'running').sort(newestFirst)[0] || null;

// a task just started from this window: its end is said when it comes (the stream may have been faster than the answer)
export async function startJob(request) {
  const job = await request;
  const seen = S.jobs.get(job.id);
  if (seen && seen.state !== 'running') A.notifyJob(seen);
  else {
    S.watch.add(job.id);
    A.onJob(job);
  }
  return job;
}

export const storeStatus = () => S.components?.play_store || null;
export const ksuStatus = () => S.components?.kernelsu || null;
// the runtimes of 补帧: none where this computer or the window program does not have it
export const frameRuntimes = () => (hostCan('frame_generation') && S.components?.frame_generation?.supported && S.components.frame_generation.runtimes) || [];

// ---- files chosen on this computer. The server checks sizes and hashes; its limit is eight files: five and the archive, with
// room for one given twice.
const MAX_IMPORT = 8;
let upload = null; // {kind, n, bytes} while the files are being handed to the server
export const sending = () => upload;
// kind -> why the last files were refused before they became a task: still there when the page is opened again
const refusals = new Map();
export const refusalOf = (kind) => refusals.get(kind) || null;
export function forgetRefusal(kind) {
  refusals.delete(kind);
  update();
}

const refusal = (message) => Object.assign(new Error(message), { advice: '' });

async function send(kind, path, files) {
  files = [...files];
  if (!files.length) return null;
  refusals.delete(kind);
  try {
    return await hand(kind, path, files);
  } catch (e) {
    refusals.set(kind, e);
    throw e;
  } finally {
    update();
  }
}
async function hand(kind, path, files) {
  if (upload || ['components', 'playstore-import', 'ksu-import', 'framegen-fetch'].some(activeJob)) throw refusal(T.comp.wait);
  if (files.length > MAX_IMPORT) throw refusal(T.comp.tooMany(MAX_IMPORT));
  const empty = files.find((f) => !f.size);
  if (empty) throw refusal(T.comp.empty(empty.name));
  const fd = new FormData();
  for (const f of files) fd.append('file', f, f.name);
  upload = { kind, n: files.length, bytes: files.reduce((n, f) => n + f.size, 0) };
  update();
  try {
    return await startJob(api.post(path, fd));
  } finally {
    upload = null;
  }
}
export const importPlayStore = (files) => send('playstore-import', '/api/components/import-playstore', files);
export const importKernelSU = (files) => send('ksu-import', '/api/components/import-ksu', files);
export function fetchKernelSU() {
  refusals.delete('ksu-import');
  return startJob(api.post('/api/components/fetch-ksu', {}));
}
export const fetchFrames = (id, sha) => startJob(api.post('/api/components/fetch-framegen', { id, accept_license: true, license_sha256: sha }));
export const removeFrames = (id) => api.post('/api/components/remove-framegen', { id }).finally(() => loadDiagnostics().catch(() => {}));
