// The key mapping of the mock back end (mock.js, ?mock=…) and of the tests of its pages (scripts/test_keymap_pages.mjs): the
// documents with their revisions and what the window reports, as internal/keymap does it, without its checks of every field.
// No DOM.

const copy = (x) => JSON.parse(JSON.stringify(x));
const VIEW = { displayId: 0, width: 1280, height: 720, rotation: 0 };
let ids = 0;
const id = () => 'k' + ++ids;

export const tap = (code, x, y) => ({ id: id(), trigger: { type: 'button', device: 'keyboard', code }, action: { type: 'hold', point: [x, y] } });
export const back = (code) => ({ id: id(), trigger: { type: 'button', device: 'keyboard', code }, action: { type: 'guestKey', key: 'ESCAPE', mode: 'pulse' } });
export const runs = (code, macroId) => ({ id: id(), trigger: { type: 'button', device: 'keyboard', code }, action: { type: 'macroRef', macroId } });
export const scheme = (key, name, bindings, viewport = VIEW) => ({ id: key, name, viewport, bindings });
const wheel = () => ({ id: id(), trigger: { type: 'directional', up: 'KeyW', down: 'KeyS', left: 'KeyA', right: 'KeyD' }, action: { type: 'joystick', center: [0.17, 0.66], radius: 0.16 } });
const step = (op, more = {}) => ({ op, ...more });
export const MACROS = () => [
  { id: 'm1', name: '连点', viewport: VIEW, mode: 'once', reentry: 'ignore', onPress: [step('tap', { slot: 0, point: [0.64, 0.84], durationMs: 60 }), step('wait', { durationMs: 120 }), step('tap', { slot: 0, point: [0.64, 0.84], durationMs: 60 }), step('wait', { durationMs: 120 })] },
  { id: 'm2', name: '放技能', viewport: VIEW, mode: 'pressRelease', reentry: 'ignore', onPress: [step('touchDown', { slot: 0, point: [0.8, 0.62] }), step('wait', { durationMs: 180 }), step('touchMove', { slot: 0, point: [0.8, 0.4] })], onRelease: [step('tap', { slot: 1, point: [0.5, 0.35], durationMs: 40 })] },
];
const BASE = () => scheme('a', '基建', [tap('KeyQ', 0.12, 0.22), tap('KeyE', 0.88, 0.22), tap('Digit1', 0.3, 0.8), tap('Digit2', 0.43, 0.8), tap('Digit3', 0.56, 0.8)]);
const FIGHT = () => scheme('b', '战斗', [wheel(), tap('Digit1', 0.64, 0.84), tap('Digit2', 0.75, 0.84), tap('KeyF', 0.88, 0.6)]);
export const v1 = () => ({ schemaVersion: 1, revision: 4, activeProfileId: 'a', enabled: true, showHints: false, hintOpacity: 0.75, profiles: [BASE(), FIGHT()] });
export const v2 = () => { const doc = { ...v1(), schemaVersion: 2, revision: 7, v1BackupRevision: 4, macros: MACROS() }; doc.profiles[0].bindings.push(runs('Space', 'm1')); return doc; };

const ALL = ['keymap.v1', 'keymap.v2', 'guestKey.v1', 'macro.once.v2', 'macro.pressRelease.v2'];
const VENDOR = [
  [{ row: 1, kind: 'ClassKeyboardPoint', key: 'KeyD', supported: true }, tap('KeyD', 0.19, 0.21)], [{ row: 2, kind: 'ClassKeyboardPoint', key: 'Space', supported: true }, tap('Space', 0.37, 0.49)],
  [{ row: 3, kind: 'ClassKeyboardDisc', keys: ['KeyW', 'KeyS', 'KeyA', 'KeyD'], layout: true }, wheel()], [{ row: 4, kind: 'ClassKeyboardCurve', key: 'Digit1', layout: true }, tap('Digit1', 0.81, 0.72)],
  [{ row: 5, kind: 'ClassMouseDrag', key: 'MouseRight', supported: false, reason: 'unsupported_action' }], [{ row: 6, kind: 'ClassKeyboardMacros', key: 'KeyF', supported: false, reason: 'unverified_behavior', diagnostics: [{ line: 2, code: 'unmapped_tap_retrigger' }] }],
];

// keymapMock({runtime}): handle(method, url, body (a text), instance) answers {status, json}. window: what the window reports
// instead of being up to date: a state, 'old' (it knows nothing) or 'other' (it still has another scheme)
export function keymapMock({ window: says = '', sources = true } = {}) {
  const docs = new Map();
  const backups = new Map(); // index -> the document before the first macro
  const mock = { says, sources, docs, handle };
  const docOf = (inst) => { if (!docs.has(inst.index)) docs.set(inst.index, inst.engine === 'next' ? v2() : v1()); return docs.get(inst.index); };
  const no = (status, code, message, details) => ({ status, json: { error: { code, message, details } } });
  const caps = (inst) => {
    const next = inst.engine === 'next';
    if (inst.status !== 'online') return { source: 'offline', protocol: 1, execute: next ? [] : ALL, edit: next ? [] : ALL, guestKeys: next ? [] : ['ESCAPE'] };
    if (next && (inst.window === false || mock.says === 'old')) return { source: 'unknown', protocol: 1, execute: [], edit: [], guestKeys: [] };
    const doc = docOf(inst);
    const run = mock.says === 'other' ? { state: 'active', appliedRevision: doc.revision - 1, activeProfileId: 'b' } : mock.says && mock.says !== 'old' ? { state: mock.says }
      : doc.enabled ? { state: 'active', appliedRevision: doc.revision, activeProfileId: doc.activeProfileId } : { state: 'disabled' };
    const features = next ? [...ALL, 'swipeToCursor.v1', 'extendedKeys.v1', 'wheelAim.v1', 'macro.controls.v2'] : ALL;
    return { source: 'live', protocol: 1, execute: features, edit: features, guestKeys: ['ESCAPE'], ...(next && { runtime: run }) };
  };
  const free = (name, list) => { let n = 1; let next = name; while (list.some((x) => x.name === next)) next = `${name} (${++n})`; return next; };

  function handle(method, url, body, inst) {
    const q = url.searchParams;
    const p = url.pathname;
    if (p === '/api/keymap/native-preview' || p === '/api/keymap/draft-export') {
      let x;
      try { x = JSON.parse(body); } catch { return no(400, 'invalid_argument', '按键方案不是有效的 JSON'); }
      if (!x.profiles && !x.macros) return no(400, 'invalid_argument', '按键方案文件无效');
      return { status: 200, json: x };
    }
    if (p === '/api/keymap/vendor-sources') {
      const [vendor, install, index] = ['vendor', 'sourceInstall', 'sourceIndex'].map((k) => q.get(k));
      if (!mock.sources) return { status: 200, json: [] };
      if (!install) return { status: 200, json: [{ kind: vendor, id: vendor + '1', path: vendor === 'mumu' ? 'D:\\MuMu' : 'D:\\LDPlayer9' }] };
      if (!index) return { status: 200, json: vendor === 'mumu' ? [{ index: 0, name: '明日方舟' }] : [{ index: 0, name: '主号' }, { index: 1, name: '小号' }] };
      return { status: 200, json: index === '1' ? [] : [{ id: 'f1', name: 'com.hypergryph.arknights_1280x720.kmp' }, { id: 'f2', name: 'com.example.app0_1920x1080.kmp' }] };
    }
    if (p === '/api/keymap/ldplayer-macro-preview') return { status: 200, json: { family: 'ldplayer-macro-text', rows: [{ row: 1, kind: 'ClassKeyboardMacros', supported: false, macroTimeline: [] }] } };

    const action = p.split('/keymap')[1].replace(/^\//, '');
    const doc = docOf(inst);
    if (action === 'capabilities') return { status: 200, json: caps(inst) };
    if (action === 'macro-backups') return { status: 200, json: [6] };
    if (action.startsWith('macro-backups/')) return { status: 200, json: { format: 'modavd-macro', schemaVersion: 2, macros: MACROS() } };
    if (action === 'vendor-preview' || action === 'vendor-draft' || (action === 'import' && q.has('vendor'))) {
      const us = q.get('keyboardLayout') === 'us-qwerty';
      const rows = VENDOR.map(([{ layout, ...row }]) => (layout ? { ...row, supported: us, ...(!us && { reason: 'keyboard_layout_required' }) } : row));
      const bindings = VENDOR.filter((_, n) => rows[n].supported).map(([, b]) => copy(b));
      const candidate = { format: 'modavd-keymap', schemaVersion: 1, profiles: [scheme('v', '明日方舟（雷电）', bindings)] };
      if (action !== 'import') return { status: 200, json: { source: 'ldplayer', family: 'ldplayer-keyboard-mappings-json', viewport: VIEW, rows, candidate, candidateHash: 'c' + us, sourceHash: 's', partial: true } };
      if (q.get('candidateHash') !== 'c' + us) return no(409, 'busy', '预览已过期，请重新预览');
      body = JSON.stringify(candidate);
    }
    if (method === 'GET' && !action) return { status: 200, json: copy(doc) };
    if (action === 'export') {
      if (q.has('revision') && Number(q.get('revision')) !== doc.revision) return no(409, 'busy', '来源实例的方案已变化，请重新选择');
      if (q.has('macro')) return { status: 200, json: { format: 'modavd-macro', schemaVersion: 2, macros: doc.macros.filter((m) => m.id === q.get('macro')) } };
      const one = doc.profiles.find((x) => x.id === q.get('profile'));
      const used = (doc.macros || []).filter((m) => one.bindings.some((b) => b.action.macroId === m.id));
      return { status: 200, json: { format: 'modavd-keymap', schemaVersion: used.length ? 2 : 1, profiles: [one], ...(used.length && { macros: used }) } };
    }

    // a change
    if (!action && JSON.parse(body).revision !== Number(q.get('revision'))) return no(400, 'invalid_argument', '草稿版本必须与预期版本一致');
    if (Number(q.get('revision')) !== doc.revision) return no(409, 'busy', `按键映射已更新（当前版本 ${doc.revision}，草稿版本 ${q.get('revision')}）`, { reason: 'revision_conflict' });
    const now = caps(inst);
    const able = now.source === 'live' && now.execute.includes('macro.once.v2');
    let to = copy(doc);
    if (!action) {
      to = JSON.parse(body);
      delete to.replacementBackup;
      if (to.schemaVersion !== doc.schemaVersion) { if (q.get('upgrade') !== '2') return no(400, 'invalid_argument', '请先确认升级到 v2，回退请使用恢复操作'); to.v1BackupRevision = doc.revision; backups.set(inst.index, copy(doc)); }
      if (to.schemaVersion === 2 && !able && JSON.stringify(to.macros) !== JSON.stringify(doc.macros)) return no(422, 'not_ready', '请打开支持单次宏的新引擎窗口，再重新加载方案');
    } else if (action === 'import' || action === 'replace') {
      const x = JSON.parse(body);
      if (x.schemaVersion === 2 && doc.schemaVersion !== 2) {
        if (q.get('upgrade') !== '2') return no(400, 'invalid_argument', '请先确认升级到 v2，回退请使用恢复操作');
        backups.set(inst.index, copy(doc));
        Object.assign(to, { schemaVersion: 2, macros: [], v1BackupRevision: doc.revision });
      }
      const names = new Map();
      for (const m of x.macros || []) { names.set(m.id, id()); to.macros.push({ ...m, id: names.get(m.id), name: free(m.name, to.macros) }); }
      const made = (x.profiles || []).map((one) => ({ ...one, id: id(), bindings: one.bindings.map((b) => ({ ...b, id: id(), action: b.action.macroId ? { ...b.action, macroId: names.get(b.action.macroId) } : b.action })) }));
      delete to.replacementBackup;
      if (action === 'import') for (const one of made) to.profiles.push({ ...one, name: free(one.name, to.profiles) });
      else {
        const at = to.profiles.findIndex((one) => one.id === q.get('profile'));
        to.replacementBackup = { profile: to.profiles[at], replacedRevision: doc.revision + 1, enabled: to.enabled };
        to.profiles[at] = { ...made[0], id: q.get('profile') };
        if (to.activeProfileId === q.get('profile')) to.enabled = false;
      }
    } else if (action === 'undo-replace') {
      const { profile, enabled } = to.replacementBackup;
      to.profiles[to.profiles.findIndex((one) => one.id === profile.id)] = profile;
      to.enabled = enabled;
      delete to.replacementBackup;
    } else if (action === 'restore-v1') {
      if (mock.asks && !q.has('disabled')) return no(422, 'not_ready', '当前窗口无法确认备份中的 Android 返回操作', { reason: 'restore_requires_disable' });
      to = copy(backups.get(inst.index) || v1());
      if (q.has('disabled')) Object.assign(to, { enabled: false, activeProfileId: '' });
    }
    to.revision = doc.revision + 1;
    docs.set(inst.index, to);
    return { status: 200, json: copy(to) };
  }
  return mock;
}
