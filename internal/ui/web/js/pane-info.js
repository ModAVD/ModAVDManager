// 实例信息 of an instance: what it is, to read and to copy.

import { cap } from './i18n.js';
import { T } from './copy.js';
import { h, btn, ibtn, setText } from './dom.js';
import { api } from './api.js';
import { S, hostCan } from './store.js';
import { can, engineCapsOf, isSharedDisk } from './enginecaps.js';
import { fmtBytes, diskUsage, parseTime, softwareSetting } from './format.js';
import { viewState } from './cardlook.js';
import { section, notice } from './pane-parts.js';
import { readModels, modelName } from './pane-model.js';
import * as A from './actions.js';

// a fact: its name, the value and a note under it, and what can be done with it. set('') leaves the row out
function fact(name, ...tools) {
  const value = h('span');
  const note = h('small');
  const el = h('div', { class: 'fact' }, h('dt', { text: cap(name) }), h('dd', null, h('span', { class: 'fact-value' }, value, note), tools));
  return { el, set(text, more = '') {
    el.hidden = !text;
    setText(value, text);
    setText(note, more);
    note.hidden = !more;
  } };
}

function stateOf(inst) {
  const v = viewState(inst);
  if (v.key === 'online' && !v.held) {
    const from = parseTime(inst.started_at);
    if (from == null) return T.st.on;
    const min = Math.max(0, Math.floor((Date.now() - from) / 60000));
    return (inst.window === false ? T.info.upBare : T.info.up)(min < 1 ? T.info.now : min < 60 ? T.info.min(min) : T.info.hour(Math.floor(min / 60), min % 60));
  }
  if (v.held || v.key === 'stopping') return T.st.stop;
  return { starting: T.st.boot, error: T.st.fail }[v.key] || T.st.off;
}

export const info = {
  title: T.page.info,
  open(ctx) {
    const { id: i, signal } = ctx;
    const copy = (name, of) => ibtn('copy', name, () => A.copy(of(ctx.inst())));

    const wrong = notice(); // a broken section of what is saved keeps the instance from starting
    const state = fact(T.info.state);
    const pid = fact(T.info.pid);
    const number = fact(T.info.no);
    const adb = fact(T.info.adb, copy(T.info.copyAdb, (x) => x.adb_address));
    const serial = fact(T.info.serial, copy(T.info.copySerial, (x) => x.serial));
    const ports = fact(T.info.port);
    const server = fact(T.info.server);
    const android = fact(T.info.os);
    const device = fact(T.page.model);
    const screen = fact(T.set.res);
    const gpu = fact(T.info.gpu);
    const shm = fact(T.info.shm);
    const path = fact(T.info.path, copy(T.info.copyPath, (x) => x.path), hostCan('open_folders') && ibtn('folder', T.act.folder, () => A.openFolder('instance', i)));

    // The files of the storage are looked at once, when the user asks: the list never does.
    const failed = notice();
    let files = null;
    let reading = false;
    let error = null;
    const more = btn('link-btn', T.act.detail, () => void readFiles());
    const used = fact(T.info.used, more);
    const rows = ['', T.info.backing + ' · '].map((of) => ({ size: fact(of + T.info.size), real: fact(of + T.info.real), sparse: fact(of + T.info.sparse) }));
    async function readFiles() {
      if (reading) return;
      reading = true;
      error = null;
      try {
        const found = await api.get(`/api/instances/${i}/disk`, { signal });
        if (found?.index !== i) throw new Error(T.info.filesBad);
        files = found;
      } catch (e) { error = e; }
      reading = false;
      if (!signal.aborted) page.update(ctx.inst());
    }

    if (!modelName(ctx.inst())) readModels(i, signal).then(() => page.update(ctx.inst())).catch(() => { /* the row is left out */ });

    const list = (...facts) => h('dl', { class: 'facts' }, facts.map((x) => x.el));
    const page = {
      body: [wrong.el, section(T.info.run, list(state, pid, number)), section(T.info.link, list(adb, serial, ports, server)),
        section(T.set.sys, list(android, device, screen, gpu, shm)), section(T.info.where, list(used, ...rows.flatMap((r) => Object.values(r)), path), failed.el)],
      update(inst) {
        const cfg = inst.config || {};
        const p = inst.ports || {};
        const bad = inst.regional?.error;
        wrong.set(bad ? { tone: 'err', title: T.info.regional, text: bad + '\n' + T.info.regionalDo } : null);
        state.set(cap(stateOf(inst)), inst.initialized === false && inst.status === 'offline' ? T.card.first : '');
        pid.set(inst.pid ? 'PID ' + inst.pid : '');
        number.set(String(inst.index));
        adb.set(inst.adb_address);
        serial.set(inst.serial);
        ports.set(p.console ? cap(T.info.ports(p.console, p.grpc)) : '');
        server.set(S.list?.adb_server_port ? String(S.list.adb_server_port) : '');
        android.set(engineCapsOf(inst)?.known === false ? '' : inst.engine === 'next' ? '17' : '14');
        device.set(inst.engine === 'next' && cfg.device_profile ? modelName(inst) : '');
        screen.set(cfg.width ? T.info.screen(cfg.width, cfg.height, cfg.dpi) : '');
        gpu.set(inst.renderer || cap(inst.status === 'online' ? T.info.unknown : T.info.later), !inst.renderer ? '' : inst.renderer_stale ? T.info.stale : softwareSetting(inst) ? T.info.soft : inst.software_renderer ? T.strip.softWhy : '');
        const ready = inst.screencap?.shm_ready;
        shm.set(cap(ready ? T.info.yes : T.info.laterHas), ready ? inst.screencap.shm : '');
        const space = inst.data_space;
        used.set(isSharedDisk(space) || space?.host_bytes >= 0 || can(inst, 'diskInfo') ? diskUsage(space, false) : '');
        more.hidden = !can(inst, 'diskInfo') || !!files;
        [files, files?.backing].forEach((x, k) => {
          rows[k].size.set(x?.logical_bytes > 0 ? fmtBytes(x.logical_bytes) : '');
          rows[k].real.set(x?.on_disk_bytes != null ? fmtBytes(x.on_disk_bytes) : '');
          rows[k].sparse.set(x?.sparse == null ? '' : cap(x.sparse ? T.info.isYes : T.info.isNo));
        });
        const warnings = files?.warnings;
        failed.set(error ? { tone: 'err', title: error.message, text: error.advice }
          : warnings?.length ? { tone: 'warn', title: warnings[0], text: warnings.slice(1).join('\n') } : null);
        path.set(inst.path);
      },
    };
    return page;
  },
};