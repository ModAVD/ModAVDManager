import { h, btn, showError } from './dom.js';
import { T } from './copy.js';
import { openDialog } from './ui.js';

const extendedKeys = [
  ...Array.from({ length: 24 }, (_, i) => ['F' + (i + 1), 'F' + (i + 1)]),
  ...['Insert', 'Delete', 'Home', 'End', 'PageUp', 'PageDown'].map(k => [k, k]),
  ['Minus', '-'], ['Equal', '='], ['BracketLeft', '['], ['BracketRight', ']'],
  ['Semicolon', ';'], ['Quote', "'"], ['Backquote', '`'], ['Backslash', '\\'], ['IntlBackslash', 'ISO \\'],
  ['Comma', ','], ['Period', '.'], ['Slash', '/'],
  ...[...'0123456789'].map(k => ['Numpad' + k, 'Num ' + k]),
  ['NumpadAdd', 'Num +'], ['NumpadSubtract', 'Num -'], ['NumpadMultiply', 'Num *'],
  ['NumpadDivide', 'Num /'], ['NumpadDecimal', 'Num .'], ['NumpadEnter', 'Num Enter'],
];
const extendedCodes = new Set([...extendedKeys.map(([code]) => code), 'MouseMiddle']);
export const isExtendedKey = code => extendedCodes.has(code);
export const usesExtendedKeys = (profile) => !!profile?.bindings.some(({ trigger: tr }) =>
  [tr?.code, tr?.up, tr?.down, tr?.left, tr?.right].some(isExtendedKey));

export const isWheel = code => code === 'MouseWheelUp' || code === 'MouseWheelDown';
export const usesWheelAim = profile => !!profile?.bindings.some(b => isWheel(b.trigger?.code) || b.action?.type === 'aim');

const modifiers = ['Control', 'Shift', 'Alt'];
export function macroTrigger(m, code, held) {
  if (isWheel(code) && (m.mode === 'holdLoop' || m.mode === 'pressRelease' || m.onRelease)) return null;
  if (modifiers.includes(code)) {
    if (held.length || m.onRelease) return null;
    return { type: 'modifier', key: code, mode: m.mode === 'holdLoop' ? 'immediateHold' : 'isolatedTap' };
  }
  return { type: 'button', device: code.startsWith('Mouse') ? 'mouse' : 'keyboard', code, modifiers: held };
}

export function needsMacroControls({ macros = [], profiles = [] }) {
  return macros.some(m => m.loopIntervalMs || m.reentry === 'restart' ||
      [...m.onPress, ...(m.onRelease || [])].some(s => s.op === 'systemKey')) ||
    profiles.some(p => p.bindings.some(b => b.action.type === 'macroRef' && b.trigger?.type === 'modifier'));
}

export function macroMode(m) {
  if (m.mode === 'holdLoop') return T.macroEditor.holdLoop;
  if (m.mode === 'toggleLoop') return T.macroEditor.toggleLoop;
  if (m.reentry === 'restart') return T.macroEditor.restartBadge;
  return '';
}

export const keys = () => [
  ...[...'ABCDEFGHIJKLMNOPQRSTUVWXYZ'].map(k => ['Key' + k, k]),
  ...[...'0123456789'].map(k => ['Digit' + k, k]),
  ['Space', T.macroEditor.space], ['Enter', 'Enter'], ['Tab', 'Tab'], ['Escape', 'Esc'], ['Backspace', 'Backspace'],
  ['ArrowUp', '↑'], ['ArrowDown', '↓'], ['ArrowLeft', '←'], ['ArrowRight', '→'],
  ...modifiers.map(k => [k, k === 'Control' ? 'Ctrl' : k]),
  ...extendedKeys,
  ['MouseWheelUp', T.macroEditor.wheelUp], ['MouseWheelDown', T.macroEditor.wheelDown],
  ['MouseMiddle', T.macroEditor.middle], ['MouseRight', T.macroEditor.right], ['MouseBack', T.macroEditor.back], ['MouseForward', T.macroEditor.forward],
];

export function keyLabel(tr) {
  if (tr.type === 'modifier') return tr.key === 'Control' ? 'Ctrl' : tr.key;
  const names = new Map(keys());
  if (tr.type === 'directional') return [tr.up, tr.down, tr.left, tr.right].map(k => names.get(k) || k).join(' / ');
  return [...(tr.modifiers || []).map(m => m === 'Control' ? 'Ctrl' : m), names.get(tr.code) || tr.code].join(' + ');
}

export function reservedShortcut(code, modifiers) {
  const alt = modifiers.includes('Alt');
  return (code === 'F11' && !modifiers.length) ||
    (code === 'Delete' && alt && modifiers.includes('Control')) ||
    (code === 'Escape' && (alt || modifiers.includes('Control'))) ||
    (alt && (code === 'Tab' || code === 'Space' || code === 'F4'));
}

// The binding of the profile that has the trigger already.
export const takenBy = (profile, trigger) => profile.bindings.find(({ trigger: tr }) => {
  if (trigger.type === 'modifier') return tr.type === 'modifier' ? tr.key === trigger.key :
    trigger.mode === 'immediateHold' && tr.modifiers?.includes(trigger.key);
  if (tr.type === 'directional') return !trigger.modifiers.length && [tr.up, tr.down, tr.left, tr.right].includes(trigger.code);
  if (tr.type === 'modifier') return tr.mode === 'immediateHold' && trigger.modifiers.includes(tr.key);
  return tr.code === trigger.code && [...(tr.modifiers || [])].sort().join() === [...trigger.modifiers].sort().join();
});

// Capture only while this button has focus. Use the physical code and the
// modifiers at key-down, then wait for that same key's release to commit.
// on(listening), hold(key that is down), wrong(reserved, code), done({code, modifiers})
export function keyEar(record, { on, hold, wrong, done }) {
  let listening = false, pending, bare;
  function cancel() {
    if (!listening) return;
    listening = false;
    pending = bare = null;
    on(false);
  }
  record.onblur = cancel;
  record.onwheel = e => {
    if (!listening || pending || !e.deltaY) return;
    e.preventDefault();
    e.stopPropagation();
    bare = null;
    if (e.metaKey || e.getModifierState('AltGraph')) return wrong(false);
    cancel();
    done({ code: e.deltaY < 0 ? 'MouseWheelUp' : 'MouseWheelDown', modifiers: modifiers.filter(k => e.getModifierState(k)) });
  };
  record.onkeydown = e => {
    if (!listening) return;
    e.preventDefault();
    e.stopPropagation();
    if (e.repeat || pending) return;
    if (modifiers.includes(e.key)) {
      bare = !bare && !e.metaKey && !e.isComposing && !e.getModifierState('AltGraph') &&
        !modifiers.some(k => k !== e.key && e.getModifierState(k)) ? { key: e.key, code: e.code } : null;
      return;
    }
    bare = null;
    const code = e.code;
    if (e.isComposing || e.key === 'Process' || e.metaKey || e.getModifierState('AltGraph') ||
        !keys().some(([k]) => k === code && !k.startsWith('Mouse'))) {
      wrong(false);
      return;
    }
    const held = modifiers.filter(key => e.getModifierState(key));
    if (reservedShortcut(code, held)) {
      wrong(true, code);
      return;
    }
    pending = { code, modifiers: held };
    hold(pending);
  };
  record.onkeyup = e => {
    if (!listening) return;
    e.preventDefault();
    e.stopPropagation();
    if (bare && bare.code === e.code) {
      const key = { code: bare.key, modifiers: [] };
      cancel();
      done(key);
      return;
    }
    if (!pending || e.code !== pending.code) return;
    const key = pending;
    cancel();
    done(key);
  };
  return { cancel, toggle() {
    if (listening) { cancel(); return; }
    record.focus();
    listening = true;
    on(true);
  } };
}

export function captureKey(select, mods, error) {
  const label = h('span', { class: 'dlg-sub', role: 'status', hidden: true });
  const record = btn('btn btn-secondary', T.macroEditor.record, () => ear.toggle());
  const ear = keyEar(record, {
    on(listening) {
      if (listening) error.hidden = true;
      record.textContent = listening ? T.macroEditor.cancelRecord : T.macroEditor.record;
      record.setAttribute('aria-pressed', String(listening));
      label.hidden = !listening;
      label.textContent = listening ? T.macroEditor.recordHint : '';
    },
    hold(key) {
      error.hidden = true;
      label.textContent = T.macroEditor.releaseKey(keyLabel(key));
    },
    wrong: (reserved, code) => showError(error, {
      message: code === 'F11' ? T.keymap.f11 : reserved ? T.macroEditor.reserved : T.macroEditor.chooseKey,
    }),
    done({ code, modifiers }) {
      select.value = code;
      for (const m of mods) m.checked = modifiers.includes(m.value);
    },
  });
  return { record, label };
}

export function macroSummary(m) {
  const ms = steps => steps.reduce((n, s) => n + (s.durationMs || 0), 0);
  if (m.onRelease) return T.macroEditor.phases({
    ...m.viewport, down: m.onPress.length, up: m.onRelease.length, pressMs: ms(m.onPress), releaseMs: ms(m.onRelease),
  });
  const detail = T.macroEditor.summary({ ...m.viewport, count: m.onPress.length, ms: ms(m.onPress) });
  return [macroMode(m), detail].filter(Boolean).join(' · ');
}

function actionLabel(a, macro) {
  switch (a.type) {
    case 'tap': return T.macro.kind.tap + ' · ' + a.durationMs + ' ms';
    case 'hold': return T.macro.kind.hold;
    case 'swipe': return T.macro.kind.swipe + ' · ' + a.durationMs + ' ms';
    case 'swipeToCursor': return T.keymap.cursorSwipe + ' · ' + a.durationMs + ' ms';
    case 'aim': return T.keymap.aim;
    case 'joystick': return T.keymapPreview.joystick;
    case 'ldPlayerJoystick': return T.keymapPreview.wheel;
    case 'systemKey': return a.key === 'HOME' ? T.keymapPreview.home : T.keymapPreview.back;
    case 'guestKey': return a.mode === 'pulse' ? T.keymapPreview.pulse : T.keymapPreview.hold;
    case 'sequence': return T.macroEditor.sequence + ' · ' + a.steps.reduce((n, s) => n + s.durationMs, 0) + ' ms';
    case 'macroRef': return (macroMode(macro) || (macro.onRelease ? T.keymapPreview.twoPhase : T.keymapPreview.macro)) + ' · ' + macro.name;
    default: return a.type;
  }
}

export function bindingPoints(action, macro) {
  if (action.center || action.point) return [action.center || action.point];
  if (action.from) return action.to ? [action.from, action.to] : [action.from];
  const steps = macro ? [...macro.onPress, ...(macro.onRelease || [])] : action.steps || [];
  return steps.flatMap(s => s.point ? [s.point] : s.from ? [s.from, s.to] : []);
}

// Draw the working coordinates in the file, never a vendor button label
// position. System actions stay in the list without synthetic coordinates.
export function inspectBindings(profile, macros = []) {
  const v = profile.viewport;
  const library = new Map(macros.map(m => [m.id, m]));
  const entries = profile.bindings.map(({ trigger, action }) => {
    const macro = library.get(action.macroId);
    return { trigger: keyLabel(trigger), label: actionLabel(action, macro), radius: action.radius,
      points: bindingPoints(action, macro), swipe: action.type === 'swipe' };
  });
  const scale = Math.min(1200 / v.width, 680 / v.height);
  const canvas = h('canvas', { width: Math.max(1, Math.round(v.width * scale)),
    height: Math.max(1, Math.round(v.height * scale)), 'aria-label': T.keymap.frame });
  const detail = h('div', { class: 'keymap-point-detail', role: 'status' });
  const buttons = entries.map((entry, i) => btn('btn btn-ghost', [
    h('strong', { text: entry.trigger }), h('span', { text: entry.label }),
  ], () => select(i)));
  const list = h('div', { class: 'keymap-point-list' }, buttons);
  const title = h('p', { class: 'dlg-sub', text: T.keymapPreview.source(v) });
  openDialog({ title: profile.name, cls: 'dlg-keymap-points', body: h('div', { class: 'dlg-body keymap-points' },
    list, h('div', { class: 'keymap-point-view' }, title, h('div', { class: 'keymap-map' }, canvas), detail)) });
  function select(index) {
    buttons.forEach((button, i) => button.setAttribute('aria-pressed', String(i === index)));
    const { trigger, label, points, radius, swipe } = entries[index];
    const coords = pt => Math.round(pt[0] * (v.width - 1)) + ', ' + Math.round(pt[1] * (v.height - 1));
    detail.replaceChildren(h('strong', { text: trigger + ' · ' + label }),
      points.length > 0 && h('p', { text: points.map(coords).join(' → ') }));
    const g = canvas.getContext('2d'), w = canvas.width, height = canvas.height;
    const color = key => getComputedStyle(canvas).getPropertyValue(key).trim();
    g.clearRect(0, 0, w, height);
    const path = ([x, y]) => [x * (w - 1), y * (height - 1)];
    g.beginPath();
    g.strokeStyle = color('--line');
    g.lineWidth = 2;
    for (let i = 1; i < 6; ++i) {
      g.moveTo(w * i / 6, 0); g.lineTo(w * i / 6, height);
      g.moveTo(0, height * i / 6); g.lineTo(w, height * i / 6);
    }
    g.stroke();
    if (!points.length) return;
    g.fillStyle = color('--ink-3');
    entries.forEach((e, i) => {
      if (index === i || !e.points.length) return;
      g.beginPath();
      g.arc(...path(e.points[0]), 9, 0, Math.PI * 2);
      g.fill();
    });
    if (radius || swipe) {
      g.beginPath();
      g.strokeStyle = color('--coral-ink');
      g.lineWidth = 4;
      if (radius) g.arc(...path(points[0]), radius * Math.min(w, height), 0, 2 * Math.PI);
      else { g.moveTo(...path(points[0])); g.lineTo(...path(points[1])); }
      g.stroke();
    }
    g.textAlign = 'center';
    g.textBaseline = 'middle';
    g.font = 'bold 23px sans-serif';
    points.forEach((pt, i) => {
      const xy = path(pt);
      g.beginPath();
      g.fillStyle = color('--coral-ink');
      g.arc(...xy, 21, 0, 2 * Math.PI);
      g.fill();
      g.fillStyle = color('--tile');
      g.fillText(i + 1, ...xy);
    });
  }
  select(0);
}
