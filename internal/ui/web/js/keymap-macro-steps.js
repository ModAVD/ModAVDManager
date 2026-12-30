import { h, btn } from './dom.js';
import { T } from './copy.js';

export function newStep(op = 'tap') {
  if (op === 'BACK' || op === 'HOME') return { op: 'systemKey', key: op };
  const step = { op };
  if (op !== 'wait' && op !== 'releaseMacroTouches') step.slot = 0;
  if (['tap', 'hold', 'touchDown', 'touchMove'].includes(op)) step.point = [0.5, 0.5];
  if (op === 'swipe') Object.assign(step, { from: [0.25, 0.5], to: [0.75, 0.5] });
  if (['tap', 'hold', 'swipe', 'wait'].includes(op)) step.durationMs = op === 'tap' ? 40 : 100;
  return step;
}

// Local visualization only. Execution and validation use the window and manager.
export function contactsAt(steps, time) {
  const fingers = new Map();
  let start = 0;
  for (const s of steps) {
    if (time < start) break;
    const end = start + (s.durationMs || 0);
    switch (s.op) {
      case 'touchDown': case 'touchMove': fingers.set(s.slot, s.point); break;
      case 'touchUp': fingers.delete(s.slot); break;
      case 'releaseMacroTouches': fingers.clear(); break;
      case 'tap': case 'hold':
        if (time < end) fingers.set(s.slot, s.point);
        break;
      case 'swipe':
        if (time < end) fingers.set(s.slot, s.from.map((v, i) => v + (s.to[i] - v) * (time - start) / s.durationMs));
        break;
    }
    start = end;
  }
  return fingers;
}

// Keep gaps and simultaneous boundaries visible, even when several slots
// press at the same instant. Invalid drafts still go through native validation.
export function contactSpans(steps, allowHeld = false) {
  const spans = new Map(), held = new Map();
  let ms = 0;
  function add(slot, start, end) {
    if (!Number.isInteger(slot) || slot < 0 || slot > 7 || (end !== null && !(end > start))) return;
    if (!spans.has(slot)) spans.set(slot, []);
    spans.get(slot).push([start, end]);
  }
  function release(slot) {
    add(slot, held.get(slot), ms);
    held.delete(slot);
  }
  for (const s of steps) {
    const duration = s.durationMs || 0;
    if (s.op === 'touchDown') held.set(s.slot, ms);
    else if (s.op === 'touchUp') release(s.slot);
    else if (s.op === 'releaseMacroTouches') held.forEach((_, slot) => release(slot));
    else if (s.op !== 'wait' && duration) add(s.slot, ms, ms + duration);
    ms += duration;
  }
  held.forEach((start, slot) => add(slot, start, allowHeld ? null : ms));
  return [...spans].sort(([a], [b]) => a - b);
}

const histories = new WeakMap();

export function stepEditor(macro, phase, changed, editText) {
  const steps = macro[phase];
  const other = (phase === 'onPress' ? macro.onRelease : macro.onPress) || [];
  const limit = 256 - other.length;
  const view = macro.viewport;
  const scale = Math.min(720 / view.width, 416 / view.height);
  const canvas = h('canvas', { width: Math.max(1, Math.round(view.width * scale)),
    height: Math.max(1, Math.round(view.height * scale)), 'aria-label': T.macroSteps.contacts });
  const timeline = h('canvas', { class: 'macro-timeline', width: 640, 'aria-label': T.macroSteps.timeline });
  const play = btn('btn btn-secondary', T.macroSteps.preview, toggle);
  const slider = h('input', { type: 'range', min: 0, value: '0', 'aria-label': T.macroSteps.time });
  const counter = h('output', { class: 'macro-time' });
  const rows = h('tbody');
  if (!histories.has(steps)) histories.set(steps, { past: [], future: [] });
  const { past, future } = histories.get(steps);
  const undo = btn('btn btn-secondary', T.act.undo, () => restore(past, future));
  const redo = btn('btn btn-secondary', T.macroSteps.redo, () => restore(future, past));
  const commands = btn('btn btn-secondary', T.macroCommands.edit, () => {
    stop();
    editText(next => {
      if (JSON.stringify(next) === JSON.stringify(steps)) return;
      checkpoint(0);
      steps.splice(0, steps.length, ...next);
      render(0);
    });
  });
  function checkpoint(i) {
    if (past.length === 40) past.shift();
    past.push({ steps: structuredClone(steps), index: i });
    future.length = 0;
  }
  function restore(stack, other) {
    if (!stack.length) return;
    const item = stack.pop();
    other.push({ steps: structuredClone(steps), index: item.index });
    steps.splice(0, steps.length, ...item.steps);
    render(Math.min(item.index, steps.length - 1));
  }
  const add = btn('btn btn-secondary', T.macro.addStep, () => {
    checkpoint(steps.length - 1);
    steps.push(newStep());
    render(steps.length - 1);
  });
  const table = h('div', { class: 'macro-table' }, h('table', null,
    h('thead', null, h('tr', null, [T.macroSteps.step, T.macroSteps.action, T.macroSteps.slot, T.macroSteps.percent, T.macroSteps.ms, T.macroSteps.adjust].map(
      text => h('th', { scope: 'col', text })))), rows));
  let frame, duration, pick, spans;
  const position = i => steps.slice(0, i).reduce((n, s) => n + (s.durationMs || 0), 0);
  function stop() {
    if (frame != null) cancelAnimationFrame(frame);
    frame = null;
    play.textContent = T.macroSteps.preview;
  }
  function draw(ms) {
    slider.value = Math.max(0, Math.min(duration, Math.round(ms)));
    counter.textContent = slider.value + ' / ' + duration + ' ms';
    const g = canvas.getContext('2d'), w = canvas.width, h = canvas.height;
    const color = name => getComputedStyle(canvas).getPropertyValue(name).trim();
    g.clearRect(0, 0, w, h);
    g.strokeStyle = color('--line');
    g.lineWidth = 1;
    g.beginPath();
    for (let i = 1; i < 6; i++) {
      g.moveTo(w * i / 6, 0); g.lineTo(w * i / 6, h);
      g.moveTo(0, h * i / 6); g.lineTo(w, h * i / 6);
    }
    g.stroke();
    g.textAlign = 'center';
    g.textBaseline = 'middle';
    g.font = 'bold 22px sans-serif';
    for (const [slot, xy] of contactsAt(steps, +slider.value)) {
      const x = xy[0] * (w - 1), y = xy[1] * (h - 1);
      if (!Number.isFinite(x + y)) continue;
      g.beginPath();
      g.arc(x, y, 21, 0, 2 * Math.PI);
      g.fillStyle = color('--coral-ink');
      g.fill();
      g.fillStyle = color('--tile');
      g.fillText(slot, x, y);
    }
    if (!timeline.hidden) drawTimeline(color);
  }
  const left = 48, track = timeline.width - left - 16;
  function drawTimeline(color) {
    const g = timeline.getContext('2d');
    const x = time => left + track * time / Math.max(1, duration);
    g.clearRect(0, 0, timeline.width, timeline.height);
    g.font = '24px monospace';
    g.textBaseline = 'middle';
    spans.forEach(([slot, times], i) => {
      const y = 26 + i * 38;
      g.fillStyle = color('--ink-2');
      g.fillText(slot, 16, y);
      g.fillStyle = color('--line');
      g.fillRect(left, y - 7, track, 14);
      g.fillStyle = color('--coral-ink');
      for (const [start, end] of times) {
        const finish = x(end ?? duration);
        g.fillRect(x(start), y - 7, Math.max(2, finish - x(start)), 14);
        if (end === null) {
          g.beginPath();
          g.moveTo(finish, y - 12);
          g.lineTo(finish + 14, y);
          g.lineTo(finish, y + 12);
          g.fill();
        }
      }
    });
    g.fillStyle = color('--ink');
    g.fillRect(x(+slider.value) - 1.5, 6, 3, timeline.height - 12);
  }
  function seek(event) {
    const rect = timeline.getBoundingClientRect();
    stop();
    draw((timeline.width * (event.clientX - rect.left) / rect.width - left) * duration / track);
  }
  timeline.onpointerdown = event => {
    if (event.button !== 0) return;
    timeline.setPointerCapture(event.pointerId);
    seek(event);
  };
  timeline.onpointermove = event => { if (timeline.hasPointerCapture(event.pointerId)) seek(event); };
  function toggle() {
    if (frame != null) { stop(); return; }
    play.textContent = T.macroSteps.pause;
    const start = performance.now();
    function step(now) {
      const ms = now - start;
      draw(ms);
      if (ms >= duration) stop();
      else frame = requestAnimationFrame(step);
    }
    frame = requestAnimationFrame(step);
  }
  function refresh(i) {
    stop();
    undo.disabled = !past.length || past.at(-1).steps.length > limit;
    redo.disabled = !future.length || future.at(-1).steps.length > limit;
    duration = position(steps.length);
    spans = contactSpans(steps, phase === 'onPress' && !!macro.onRelease);
    timeline.hidden = !spans.length;
    timeline.title = spans.some(([, times]) => times.at(-1)[1] === null) ? T.macroSteps.untilRelease : '';
    timeline.height = spans.length * 38 + 14;
    slider.max = duration;
    play.disabled = !duration || duration > 60000;
    draw(position(i));
    changed();
  }
  slider.addEventListener('input', () => { stop(); draw(+slider.value); });
  canvas.addEventListener('click', event => {
    if (!pick) return;
    const rect = canvas.getBoundingClientRect();
    pick([event.clientX - rect.left, event.clientY - rect.top].map((v, axis) =>
      Math.min(1, Math.max(0, v / Math.max(1, (axis ? rect.height : rect.width) - 1)))));
  });

  function row(s, i) {
    const label = name => T.macroSteps.stepLabel(i + 1, name);
    const op = h('select', { class: 'input', 'aria-label': label(T.macroSteps.action) },
      Object.entries(T.macro.kind).map(([value, text]) => h('option', { value, text })));
    op.value = s.op === 'systemKey' ? s.key : s.op;
    op.onchange = () => {
      checkpoint(i);
      const next = newStep(op.value);
      if ('slot' in next && 'slot' in s) next.slot = s.slot;
      if (next.point && s.point) next.point = s.point;
      steps[i] = next;
      render(i);
    };
    function number(name, value, min, max, step, update) {
      const input = h('input', { type: 'number', class: 'input', value, min, max, step, required: true, 'aria-label': label(name) });
      let editing = false;
      input.onblur = () => { editing = false; };
      input.oninput = () => {
        if (!editing) checkpoint(i);
        editing = true;
        update(input.valueAsNumber);
        refresh(i);
      };
      return input;
    }
    function positionInputs(field, name) {
      if (!s[field]) return null;
      const inputs = s[field].map((v, axis) =>
        number(name + (axis ? ' Y' : ' X'), Math.round(v * 10000) / 100, 0, 100, 'any', n => { s[field][axis] = n / 100; }));
      const select = () => {
        pick = xy => {
          checkpoint(i);
          s[field] = xy;
          inputs.forEach((input, axis) => { input.value = Math.round(xy[axis] * 10000) / 100; });
          refresh(i);
        };
        stop();
        draw(position(i));
      };
      for (const input of inputs) input.onfocus = select;
      return h('div', { class: 'macro-point' }, inputs);
    }
    const move = to => { checkpoint(i); [steps[i], steps[to]] = [steps[to], steps[i]]; render(to); };
    const action = (text, title, fn, disabled) => btn('icon-btn', text, fn, { disabled, title: label(title), 'aria-label': label(title) });
    return h('tr', null,
      h('th', { scope: 'row', text: i + 1 }), h('td', null, op),
      h('td', null, 'slot' in s && number(T.macroSteps.slot, s.slot, 0, 7, 1, n => { s.slot = n; })),
      h('td', null, positionInputs('point', T.macroSteps.point), positionInputs('from', T.macroSteps.from), positionInputs('to', T.macroSteps.to)),
      h('td', null, 'durationMs' in s && number(T.macroSteps.ms, s.durationMs, 1, 10000, 1, n => { s.durationMs = n; })),
      h('td', null, h('div', { class: 'macro-actions' },
        action('↑', T.macroSteps.up, () => move(i - 1), !i),
        action('↓', T.macroSteps.down, () => move(i + 1), i === steps.length - 1),
        action('+', T.macroSteps.copy, () => { checkpoint(i); steps.splice(i + 1, 0, structuredClone(s)); render(i + 1); }, steps.length >= limit),
        action('×', T.macroSteps.remove, () => { checkpoint(i); steps.splice(i, 1); render(Math.min(i, steps.length - 1)); }, steps.length === 1))));
  }

  function render(i) {
    pick = null;
    rows.replaceChildren(...steps.map(row));
    add.disabled = steps.length >= limit;
    refresh(i);
    if (table.isConnected) {
      const target = rows.children[i];
      target.querySelector('select').focus({ preventScroll: true });
      target.scrollIntoView({ block: 'nearest' });
    }
  }
  const viewBox = h('div', { class: 'macro-stage' }, canvas, timeline,
    h('div', { class: 'macro-player' }, play, slider, counter));
  const actions = h('div', { class: 'keymap-actions' }, add, commands, undo, redo);
  const controls = h('div', { class: 'macro-steps' }, table, actions);
  render(0);
  return { viewBox, controls, actions, stop, draw };
}
