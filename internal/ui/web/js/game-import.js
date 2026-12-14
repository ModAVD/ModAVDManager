// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
import { t } from './i18n.js';
import { api, request } from './api.js';
import { h, showError } from './dom.js';
import { openDialog, toastError } from './ui.js';
import { instance } from './store.js';
import { quoted, fmtBytes } from './format.js';
import { importGames } from './actions.js';

function hasSelectedAncestor(path, selected) {
  for (const parent of selected) {
    if (path.startsWith(parent + '/')) return true;
  }
  return false;
}

// Load one level at a time. Expanding a folder never selects it for import.
function fileTree(source, pkg, rel, selected, signal, checks = new Map()) {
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
        const branch = item.directory ? fileTree(source, pkg, path, selected, signal, checks) : null;
        checks.set(path, input);
        syncCheck(path, input);
        input.onchange = () => {
          if (input.checked) selected.add(path); else selected.delete(path);
          if (branch) {
            for (const [child, check] of checks) {
              if (child.startsWith(path + '/')) syncCheck(child, check);
            }
          }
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
  const error = h('div', { class: 'form-error', hidden: true });
  const ok = h('button', { class: 'btn btn-primary', type: 'submit', disabled: true, text: t('导入') });
  let controller, games = [];
  let browsing = null; // the source whose browse may have started its instance
  let submitted = false;
  // endBrowse tells the back end this source is no longer being browsed, so an instance it started for
  // the list can be shut down again (game_import_boot.go). Best effort: the idle timeout is the fallback.
  const endBrowse = () => {
    const source = browsing;
    browsing = null;
    if (source) request('POST', '/api/game-sources/browse/end', source).catch(() => {});
  };
  const ctl = openDialog({
    title: t('导入游戏到{who}', { who: quoted(instance(i), i) }), form: true,
    body: h('div', { class: 'dlg-body game-import-body' }, source, hint,
      h('label', null, overwrite, ' ', t('覆盖导入（更新已安装的游戏并替换同名资源）')), list, error),
    actions: { ok },
    onSubmit() {
      const selected = games.filter(g => g.input.checked).map(g => {
        const paths = [...g.paths].sort();
        return { package: g.pkg, overwrite: overwrite.checked, data: paths.filter(p => !hasSelectedAncestor(p, paths)) };
      });
      if (!selected.length) return;
      const selectedSource = origin();
      submitted = true;
      ctl.close(); importGames(i, selectedSource, selected);
    },
  });
  ctl.onClose.push(() => { controller?.abort(); if (!submitted) endBrowse(); });
  if (!players.length) list.textContent = t('没有找到可导入的源实例');
  source.onchange = async () => {
    controller?.abort();
    endBrowse();
    controller = new AbortController();
    const signal = controller.signal;
    games = []; ok.disabled = true; error.hidden = true; list.replaceChildren();
    const picked = source.value ? players[Number(source.value)] : null;
    hint.textContent = picked?.kind === 'modavd' ? hintLocal() : hintTree();
    if (!source.value) return;
    list.textContent = t('正在读取源实例的应用…');
    const selectedSource = origin();
    browsing = selectedSource;
    try {
      // target: a local ModAVD source is only started for a target the import can go into.
      const packages = await request('POST', '/api/game-sources/browse', { ...selectedSource, target: i }, { signal });
      if (signal.aborted) return;
      list.replaceChildren();
      if (!packages.length) list.textContent = t('没有第三方应用');
      for (const item of packages) {
        const pkg = typeof item === 'string' ? item : item.package;
        const input = h('input', { type: 'checkbox' }), paths = new Set();
        let tree = null;
        if (selectedSource.player === 'modavd') {
          // A ModAVD instance moves the whole Android/data and Android/obb directories of the app.
          let text = typeof item === 'string' ? pkg : (item.name || pkg) + '（' + pkg + '）';
          if (typeof item !== 'string') {
            text += t('，安装包 {apk}，资源 {res}', { apk: fmtBytes(item.apk_bytes), res: fmtBytes(item.resource_bytes) });
            if (item.skipped_files) text += t('，{n} 个文件读不了会跳过', { n: item.skipped_files });
          }
          input.onchange = () => { ok.disabled = !games.some(g => g.input.checked); };
          list.append(h('label', { class: 'game-import-app' }, input, ' ', text, h('br')));
        } else {
          tree = fileTree(selectedSource, pkg, '', paths, signal);
          tree.hidden = true;
          input.onchange = () => { tree.hidden = !input.checked; ok.disabled = !games.some(g => g.input.checked); };
          list.append(h('div', null, h('label', null, input, ' ', pkg), tree));
        }
        games.push({ pkg, input, paths });
      }
    } catch (e) { if (!signal.aborted) { list.replaceChildren(); showError(error, e); } }
  };
}
