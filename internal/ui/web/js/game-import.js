// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
import { t } from './i18n.js';
import { api, request } from './api.js';
import { h, showError } from './dom.js';
import { openDialog, toastError } from './ui.js';
import { instance } from './store.js';
import { quoted, fmtBytes, importPartialHint, importUnreadableHint } from './format.js';
import { importGames } from './actions.js';
import { estimateText, estimatingText } from './import-eta.js';

function hasSelectedAncestor(path, selected) {
  for (const parent of selected) {
    if (path.startsWith(parent + '/')) return true;
  }
  return false;
}

// Load one level at a time. Expanding a folder never selects it for import.
function fileTree(source, pkg, rel, selected, signal, checks = new Map(), changed = () => {}) {
  const summary = h('summary', { text: rel ? rel.split('/').pop() : t('选择 Android/data 资源…') });
  const tree = h('details', { class: 'game-resource-tree' }, summary);
  const syncCheck = (path, input) => {
    const inherited = hasSelectedAncestor(path, selected);
    input.checked = inherited || selected.has(path);
    input.disabled = inherited;
  };
  let loaded = false;
  tree.ontoggle = async () => {
    if (!tree.open || loaded) return;
    loaded = true;
    try {
      const rows = await request('POST', '/api/game-sources/browse', { ...source, package: pkg, path: rel }, { signal });
      if (signal.aborted) return;
      for (const item of rows) {
        const path = rel ? rel + '/' + item.name : item.name;
        const input = h('input', { type: 'checkbox', 'aria-label': path });
        const branch = item.directory ? fileTree(source, pkg, path, selected, signal, checks, changed) : null;
        checks.set(path, input);
        syncCheck(path, input);
        input.onchange = () => {
          if (input.checked) selected.add(path); else selected.delete(path);
          if (branch) {
            for (const [child, check] of checks) {
              if (child.startsWith(path + '/')) syncCheck(child, check);
            }
          }
          changed();
        };
        tree.append(branch ? h('div', { class: 'game-resource-folder' }, input, branch)
          : h('div', null, h('label', null, input, ' ', item.name)));
      }
      if (!rows.length) tree.append(t('目录为空'));
    } catch (e) {
      if (!signal.aborted) toastError(e);
      tree.open = false; loaded = false;
    }
  };
  return tree;
}

// The hint says what an import moves. A vendor emulator copies the folders picked
// in the tree; a local instance moves each app's whole Android/data and Android/obb.
const hintTree = () => t('选择源实例会按需启动它。勾选游戏会复制安装包和 OBB；Android/data 里勾选的文件夹会原样复制（游戏资源一般在 files 里，有的游戏存档也在这里）。登录状态和存在应用内部的存档、设置搬不过去，导入后要重新登录。导入期间请退出两边的游戏。');
const hintLocal = () => t('从本机实例导入会搬整份 Android/data/<包名> 和 Android/obb/<包名>；勾选「覆盖导入」会替换目标里这两个目录下的同名文件。登录状态和存在应用内部的存档、设置不会搬，导入后要重新登录。导入期间请退出两边的游戏。');

export async function openGameImport(i) {
  let players;
  // The sources an import into this instance can use: the back end lists this root's classic instances only when
  // the target is a new-engine instance, so a classic target never offers a source the import would refuse.
  try { players = await api.get('/api/game-sources?target=' + encodeURIComponent(i)); } catch (e) { toastError(e); return; }
  const source = h('select', { class: 'select', 'aria-label': t('源模拟器实例') },
    h('option', { value: '', text: t('选择源模拟器实例') }),
    players.map((p, i) => {
      const label = p.edition || (p.kind === 'mumu' ? 'MuMu' : p.kind === 'modavd' ? t('本机 ModAVD') : t('雷电'));
      return h('option', { value: String(i), disabled: !!p.error_code, text: p.index < 0 ? label + ' · ' + p.error : label + ' ' + p.index + ' · ' + p.name });
    }));
  const origin = () => {
    const { kind, index, installation } = players[Number(source.value)];
    return { player: kind, source: index, installation };
  };
  const overwrite = h('input', { type: 'checkbox' });
  const hint = h('p', { class: 'f-hint', text: hintTree() });
  const list = h('div');
  // the time of the ticked apps of a local ModAVD source (its listing has their sizes); empty for the others
  const eta = h('p', { class: 'f-hint game-import-eta', hidden: true });
  const error = h('div', { class: 'form-error', hidden: true });
  const ok = h('button', { class: 'btn btn-primary', type: 'submit', disabled: true, text: t('导入') });
  let controller, games = [];
  let browsing = null; // the source whose browse may have started its instance
  // The time of what is ticked, asked of the back end at every change. A local ModAVD source's listing has the sizes,
  // so they go back with the request; for MuMu and LDPlayer the back end counts the ticked apps and resource folders
  // on the source. While it counts the line says so; an answer that is not for the last change is dropped, and a
  // request that fails or takes too long only leaves the line out: it never holds the import back. Closing the
  // dialog gives the request up too, so the back end stops counting.
  let estimateSeq = 0, estimateCtl = null;
  const dataOf = (g) => { const paths = [...g.paths].sort(); return paths.filter(p => !hasSelectedAncestor(p, paths)); };
  const showEstimate = async (selectedSource) => {
    const seq = ++estimateSeq;
    estimateCtl?.abort();
    const picked = games.filter(g => g.input.checked);
    if (!picked.length) { eta.hidden = true; return; }
    estimateCtl = new AbortController();
    eta.textContent = estimatingText();
    eta.hidden = false;
    try {
      const rows = picked.map(g => g.item
        ? { package: g.pkg, apk_bytes: g.item.apk_bytes, resource_bytes: g.item.resource_bytes }
        : { package: g.pkg, data: dataOf(g) });
      const r = await request('POST', '/api/game-sources/estimate', { ...selectedSource, target: i, games: rows }, { signal: estimateCtl.signal });
      if (seq !== estimateSeq) return;
      eta.textContent = estimateText(r.seconds);
    } catch { if (seq === estimateSeq) eta.hidden = true; }
  };
  // This token is sent even if the response was lost. The backend releases
  // only this dialog, and an admitted import independently holds the source.
  const closeBrowse = (source) => {
    if (source) void request('POST', '/api/game-sources/browse/end', source).catch(toastError);
  };
  const endBrowse = () => {
    const source = browsing;
    browsing = null;
    closeBrowse(source);
  };
  const ctl = openDialog({
    title: t('导入游戏到{who}', { who: quoted(instance(i), i) }), form: true,
    body: h('div', { class: 'dlg-body game-import-body' }, source, hint,
      h('label', null, overwrite, ' ', t('覆盖导入（更新已安装的游戏并替换同名资源）')), list, eta, error),
    actions: { ok },
    onSubmit() {
      const selected = games.filter(g => g.input.checked).map(g => ({ package: g.pkg, overwrite: overwrite.checked, data: dataOf(g) }));
      if (!selected.length) return;
      const ticket = browsing;
      const selectedSource = ticket || origin();
      browsing = null;
      estimateSeq++; estimateCtl?.abort();
      ctl.close();
      void Promise.resolve(importGames(i, selectedSource, selected)).finally(() => closeBrowse(ticket)).catch(toastError);
    },
  });
  ctl.onClose.push(() => { controller?.abort(); estimateSeq++; estimateCtl?.abort(); endBrowse(); });
  if (!players.length) list.textContent = t('没有找到可导入的源实例');
  source.onchange = async () => {
    controller?.abort();
    endBrowse();
    controller = new AbortController();
    const signal = controller.signal;
    games = []; ok.disabled = true; error.hidden = true; list.replaceChildren();
    estimateSeq++; estimateCtl?.abort(); eta.hidden = true;
    const picked = source.value ? players[Number(source.value)] : null;
    hint.textContent = picked?.kind === 'modavd' ? hintLocal() : hintTree();
    if (!source.value) return;
    list.textContent = t('正在读取源实例的应用…');
    const selectedSource = origin();
    if (selectedSource.player === 'modavd') {
      browsing = { ...selectedSource, browse_id: crypto.randomUUID() };
    }
    try {
      // target: a local ModAVD source is only started for a target the import can go into.
      const packages = await request('POST', '/api/game-sources/browse', { ...(browsing || selectedSource), target: i, names: true }, { signal });
      if (signal.aborted) return;
      list.replaceChildren();
      if (!packages.length) list.textContent = t('没有第三方应用');
      for (const item of packages) {
        const pkg = typeof item === 'string' ? item : item.package;
        const name = typeof item === 'string' ? '' : (item.name || '').trim();
        const title = name && name !== pkg ? name + '（' + pkg + '）' : pkg;
        const input = h('input', { type: 'checkbox' }), paths = new Set();
        let tree = null;
        if (selectedSource.player === 'modavd') {
          // A ModAVD instance moves the whole Android/data and Android/obb directories of the app.
          let text = title;
          if (typeof item !== 'string') {
            text += t('，安装包 {apk}，资源 {res}', { apk: fmtBytes(item.apk_bytes), res: fmtBytes(item.resource_bytes) });
            if (item.skipped_files) text += importUnreadableHint(item.skipped_files);
            if (item.skipped_dirs?.length) text += '，' + importPartialHint(item.skipped_dirs);
          }
          input.onchange = () => { ok.disabled = !games.some(g => g.input.checked); showEstimate(selectedSource); };
          list.append(h('label', { class: 'game-import-app' }, input, ' ', text, h('br')));
        } else {
          tree = fileTree(selectedSource, pkg, '', paths, signal, new Map(), () => showEstimate(selectedSource));
          tree.hidden = true;
          input.onchange = () => { tree.hidden = !input.checked; ok.disabled = !games.some(g => g.input.checked); showEstimate(selectedSource); };
          list.append(h('div', null, h('label', null, input, ' ', title), tree));
        }
        games.push({ pkg, input, paths, item: selectedSource.player === 'modavd' && typeof item !== 'string' ? item : null });
      }
    } catch (e) { if (!signal.aborted) { endBrowse(); list.replaceChildren(); showError(error, e); } }
  };
}
