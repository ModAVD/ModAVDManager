import { api } from './api.js';
import { h, btn, showError } from './dom.js';
import { T } from './copy.js';
import { openDialog } from './ui.js';

// A reversible view of onPress. Never pass command text to the scheduler.
const formats = new Map([
  ['tap', ['slot', 'point', 'durationMs']], ['hold', ['slot', 'point', 'durationMs']],
  ['swipe', ['slot', 'from', 'to', 'durationMs']], ['wait', ['durationMs']],
  ['touchDown', ['slot', 'point']], ['touchMove', ['slot', 'point']],
  ['systemKey', ['key']], ['touchUp', ['slot']], ['releaseMacroTouches', []],
]);

export function commandsFor(steps) {
  return steps.map(s => [s.op, ...formats.get(s.op).flatMap(key => s[key])].join(' ')).join('\n');
}

export function parseCommands(text) {
  const steps = [], lines = [];
  const fail = (line, reason) => {
    throw Object.assign(new Error(T.macroCommands.line(line, reason)), { line });
  };
  if (text.length > 65536) fail(1, T.macroCommands.tooLong);
  for (const [i, raw] of text.split('\n').entries()) {
    if (!raw.trim()) continue;
    const [op, ...args] = raw.trim().split(/\s+/);
    const fields = formats.get(op);
    if (!fields) fail(i + 1, T.macroCommands.unsupported);
    if (steps.length === 256) fail(i + 1, T.macroCommands.tooMany);
    const read = (min, max, integer) => {
      const value = args.shift() || '';
      const n = Number(value);
      if (!/^(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?$/i.test(value) || !(n >= min && n <= max) ||
          (integer && !Number.isInteger(n))) fail(i + 1, T.macroCommands.invalid);
      return n;
    };
    const step = { op };
    for (const field of fields) {
      if (field === 'key') {
        step.key = args.shift();
        if (!['BACK', 'HOME'].includes(step.key)) fail(i + 1, T.macroCommands.invalid);
      } else if (field === 'slot') step.slot = read(0, 7, true);
      else if (field === 'durationMs') step.durationMs = read(1, 10000, true);
      else step[field] = [read(0, 1), read(0, 1)];
    }
    if (args.length) fail(i + 1, T.macroCommands.invalid);
    steps.push(step);
    lines.push(i + 1);
  }
  if (!steps.length) fail(1, T.macroCommands.empty);
  return { steps, lines };
}

export function editCommands(macro, phase, apply, confirmChange) {
  const initial = commandsFor(macro[phase]);
  const input = h('textarea', { class: 'input keymap-macro', rows: 11, spellcheck: 'false', wrap: 'off',
    'aria-label': T.macroCommands.title, value: initial });
  const error = h('div', { class: 'form-error', hidden: true, role: 'alert' });
  const help = h('details', null, h('summary', { text: T.macroCommands.format }),
    h('p', { class: 'dlg-sub', text: T.macroCommands.hint }),
    h('pre', { text: [...formats].map(([op, args]) => [op, ...args.map(k =>
      ({ point: 'x y', from: 'x1 y1', to: 'x2 y2', durationMs: 'ms' })[k] || k)].join(' ')).join('\n') }));
  let applied = false;
  input.oninput = () => { error.hidden = true; };
  const ok = btn('btn btn-primary', T.macroCommands.apply, async () => {
    if (dialog.busy) return;
    dialog.busy = input.readOnly = ok.disabled = true;
    let lines;
    try {
      const parsed = parseCommands(input.value);
      lines = parsed.lines;
      const result = await api.post('/api/keymap/native-preview', { format: 'modavd-macro', schemaVersion: 2,
        macros: [{ ...macro, [phase]: parsed.steps }] });
      apply(result.macros[0][phase]);
      applied = true;
    } catch (e) {
      const match = e.details?.field?.match(/\.(onPress|onRelease)\[(\d+)\]/);
      const index = match?.[1] === phase ? match[2] : undefined;
      const line = e.line || lines?.[index];
      showError(error, e);
      if (line) {
        const rows = input.value.split('\n');
        const start = rows.slice(0, line - 1).reduce((n, s) => n + s.length + 1, 0);
        input.focus();
        input.setSelectionRange(start, start + rows[line - 1].length);
      }
    } finally {
      dialog.busy = input.readOnly = ok.disabled = false;
      if (applied) dialog.close();
    }
  });
  const dialog = openDialog({ title: T.macroCommands.edit, focus: 'textarea',
    sub: macro.onRelease && (phase === 'onPress' ? T.macroEditor.press : T.macroEditor.release),
    body: h('div', { class: 'dlg-body keymap-profiles' }, input, error, help), actions: { ok },
    beforeClose: () => !dialog.busy && (applied || input.value === initial ||
      confirmChange(T.macroCommands.confirmDiscard, T.macroEditor.discard)) });
}
