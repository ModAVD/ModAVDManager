import { T } from './copy.js';
import { api } from './api.js';
import { h, btn } from './dom.js';
import { openDialog } from './ui.js';
import { confirmChange, download, fileName, freeName, MAX_FILE } from './keymap.js';

// Events in older drafts are shared. Only allocate rows whose time or position changes.
export function editTimeline(events, index, action, value) {
  const row = events[index];
  let result;
  if (action === 'delay') {
    const delta = (events[index - 1]?.atMs || 0) + value - row.atMs;
    if (!Number.isInteger(value) || value < 0 || events.at(-1).atMs + delta > 3600000) throw new Error(T.recordings.large);
    result = events.map((e, i) => i < index ? e : { ...e, atMs: e.atMs + delta });
  } else if (action === 'point') {
    result = events.map((e, i) => i === index ? { ...row, point: value } : e);
  } else if (action === 'append') {
    const offset = events.at(-1).atMs;
    if (events.length + value.length > 60000 || offset + value.at(-1).atMs > 3600000) throw new Error(T.recordings.large);
    result = events.concat(value.map(e => ({ ...e, atMs: e.atMs + offset })));
  } else if (action === 'before') {
    result = events.slice(index).map(e => ({ ...e, atMs: e.atMs - row.atMs }));
  } else if (action === 'after') {
    result = events.slice(0, index + 1);
  } else if (action === 'remove') {
    let first = index, last = index;
    if (row.op === 'touchDown' || row.op === 'touchUp') {
      while (first > 0 && !(events[first].slot === row.slot && events[first].op === 'touchDown')) first--;
      while (last + 1 < events.length && !(events[last].slot === row.slot && events[last].op === 'touchUp')) last++;
    }
    result = events.filter((e, i) => i < first || i > last || e.slot !== row.slot);
  } else {
    throw new Error(T.recordings.cut);
  }
  if (!result.length) throw new Error(T.recordings.last);
  const held = new Set();
  for (const e of result) {
    if (e.op === 'systemKey') continue;
    if (held.has(e.slot) === (e.op === 'touchDown')) throw new Error(T.recordings.cut);
    if (e.op === 'touchUp') held.delete(e.slot);
    else held.add(e.slot);
  }
  if (held.size) throw new Error(T.recordings.cut);
  return result;
}

const path = i => '/api/instances/' + i + '/keymap/recordings';
const read = (i, signal) => api.get(path(i), { signal });
const write = (i, lib) => api.put(path(i) + '?revision=' + lib.revision, lib);
const exchange = recordings => ({ format: 'modavd-record', schemaVersion: 1, revision: 0, recordings });
function saveFile(data, name, kind = 'record') {
  const file = new Blob([JSON.stringify(data)], { type: 'application/json' });
  if (file.size > MAX_FILE) throw new Error(T.keymap.big);
  return download(file, fileName(name, kind));
}
const sameScreen = (a, b) => ['width', 'height', 'rotation', 'displayId'].every(k => a[k] === b[k]);

export function addRecordings(list, items) {
  if (list.length + items.length > 128) throw new Error(T.recordings.full);
  const result = list.slice();
  for (const item of items) result.push({ ...item, name: freeName(item.name, result), id: crypto.randomUUID() });
  return result;
}

export async function openRecordings(index, targets, signal) {
  let saved = await read(index, signal);
  if (signal?.aborted) return;

  const button = (text, run, props) => btn('btn btn-secondary', text, () => void attempt(run), props);
  const bar = (...children) => h('div', { class: 'keymap-actions macro-toolbar' }, ...children);
  const option = (value, text) => h('option', { value, text });
  const select = (title, options) => h('select', { class: 'input', 'aria-label': title }, options);
  const fields = h('fieldset', { class: 'keymap-profiles' });
  const status = h('p', { class: 'dlg-sub', role: 'status' });
  const error = h('div', { class: 'form-error', role: 'alert', hidden: true });
  const undo = button(T.recordings.undo, () => restore(past, future));
  const redo = button(T.recordings.redo, () => restore(future, past));
  const save = btn('btn btn-primary', T.recordings.save, () => void attempt(async () => {
    reset(await write(index, { ...saved, recordings: list }));
    status.textContent = T.recordings.saved;
  }));
  const discard = () => confirmChange(T.recordings.confirmDiscard, T.macroEditor.discard);
  let list = saved.recordings, current = 0, page = 0;
  const past = [], future = [];
  // Escape reaches the dialog before the focused input fires change.
  let pendingEdit = null;
  const dirty = () => !!pendingEdit || list !== saved.recordings;
  let destination = String(targets[0]?.[0]), source;
  const ctl = openDialog({ title: T.recordings.title, cls: 'dlg-keymap-macros',
    beforeClose() {
      if (ctl.busy) return false;
      // Opening the confirmation blurs the field and would reset invalid input.
      if (pendingEdit && !pendingEdit.reportValidity()) return false;
      return !dirty() || discard();
    },
    body: h('div', { class: 'dlg-body' }, fields, error),
    actions: { left: bar(undo, redo, status), ok: save } });
  render();

  function reset(lib) {
    saved = lib;
    list = lib.recordings;
    past.length = future.length = 0;
    render();
  }
  function update() {
    save.disabled = ctl.busy || !dirty() || pendingEdit?.validity?.valid === false;
    undo.disabled = ctl.busy || !past.length;
    redo.disabled = ctl.busy || !future.length;
    if (status.textContent !== T.recordings.saved && status.textContent !== T.recordings.done)
      status.textContent = dirty() ? T.recordings.changed : '';
  }
  function trackEdit(input, changed) {
    input.addEventListener('input', () => {
      pendingEdit = changed() ? input : null;
      status.textContent = '';
      update();
    });
    input.addEventListener('change', () => {
      pendingEdit = null;
      update();
    });
  }
  async function attempt(run) {
    if (ctl.busy) return;
    status.textContent = '';
    error.hidden = true;
    try {
      const pending = run();
      if (pending?.then) {
        ctl.busy = fields.disabled = true;
        update();
        await pending;
      }
    } catch (e) {
      error.hidden = false;
      error.textContent = e.message;
    } finally {
      ctl.busy = fields.disabled = false;
      update();
    }
  }
  function restore(from, to) {
    to.push({ list, current, page });
    ({ list, current, page } = from.pop());
    render();
  }
  function commit(items) {
    status.textContent = '';
    past.push({ list, current, page });
    if (past.length > 10) past.shift();
    future.length = 0;
    list = items;
  }
  function change(items, next = current) {
    commit(items);
    if (current !== next) page = 0;
    current = next;
    render();
  }
  const append = items => change(addRecordings(list, items), list.length);
  function input(title, value, min, max, step, apply) {
    const el = h('input', { type: 'number', class: 'input', 'aria-label': title, value, min, max, step, required: true });
    // Show a compact coordinate without rounding a stored sample on blur.
    if (max === 1) {
      const compact = () => Number(value.toFixed(5));
      el.value = compact();
      el.onfocus = () => { el.value = value; };
      el.onblur = () => { if (el.valueAsNumber === value) el.value = compact(); };
    }
    trackEdit(el, () => el.valueAsNumber !== value);
    el.onchange = () => {
      const n = el.valueAsNumber;
      const valid = el.reportValidity();
      if (valid && n !== value) void attempt(() => {
        apply(n);
        value = n;
      });
      el.value = value;
    };
    return el;
  }
  function render() {
    pendingEdit = null;
    const prev = fields.querySelector('.recording-table');
    const top = prev?.scrollTop || 0;
    status.textContent = '';
    current = Math.max(0, Math.min(list.length - 1, current));
    // A blur can run between pointerdown and click, or during Tab. Keep
    // controls mounted and let their handlers see the latest immutable draft.
    let rec = list[current];
    function patch(data) {
      rec = { ...rec, ...data };
      commit(list.map((r, i) => i === current ? rec : r));
      update();
    }
    const picker = select(T.recordings.title, list.map((r, i) => option(i, r.name)));
    picker.value = String(current);
    picker.onchange = () => { current = Number(picker.value); page = 0; render(); };
    const file = h('input', { type: 'file', accept: '.modavd-record.json,.json', hidden: true });
    file.onchange = () => void attempt(async () => {
      const source = file.files[0];
      if (!source) return;
      file.value = '';
      if (source.size > MAX_FILE) throw new Error(T.keymap.big);
      const lib = await api.post('/api/keymap/recordings/preview', new Blob([source]));
      if (!lib.recordings.length) throw new Error(T.recordings.blank);
      append(lib.recordings);
    });
    fields.replaceChildren(bar(rec && picker, file, button(T.keymap.file, () => file.click()),
      rec && button(T.act.copy, () => append([rec])),
      rec && button(T.act.del, async () => {
        if (await confirmChange(T.recordings.delete, T.act.del)) change(list.filter(r => r !== rec));
      }), button(T.recordings.reload, async () => {
        if (!dirty() || await discard()) reset(await read(index));
      })));
    update();
    if (!rec) return fields.append(h('p', { class: 'dlg-sub', text: T.recordings.empty }));
    const name = h('input', { class: 'input', value: rec.name, required: true, maxlength: 128 });
    trackEdit(name, () => name.value !== rec.name);
    name.onchange = () => {
      const next = name.value.trim();
      if (next && next !== rec.name) {
        patch({ name: next });
        picker.children[current].textContent = next;
      }
      name.value = rec.name;
    };
    const { viewport, events } = rec;
    const label = (title, field) => h('label', null, title, field);
    const summary = h('span', { class: 'dlg-sub' });
    function updateSummary() {
      summary.textContent = T.macroEditor.summary({ ...viewport, count: rec.events.length, ms: rec.events.at(-1).atMs });
    }
    updateSummary();
    fields.append(h('div', { class: 'macro-heading' }, label(T.recordings.name, name), summary));
    const mode = select(T.recordings.mode, [option('count', T.recordings.count), option('duration', T.recordings.durationMode), option('manual', T.recordings.manual)]);
    const setting = (title, key, min, max, step = 1) => label(title, input(title, rec.playback[key], min, max, step,
      n => patch({ playback: { ...rec.playback, [key]: n } })));
    const limit = h('span', { class: 'macro-limit' });
    function updateLimit() {
      limit.replaceChildren();
      if (mode.value === 'count') limit.append(setting(T.recordings.limit, 'loopCount', 1, 10000));
      if (mode.value === 'duration') limit.append(setting(T.recordings.duration, 'loopDurationMs', 1, 86400000));
    }
    mode.value = rec.playback.loopMode;
    mode.onchange = () => {
      const { speed, loopIntervalMs } = rec.playback;
      const next = { speed, loopIntervalMs, loopMode: mode.value };
      if (mode.value === 'count') next.loopCount = 1;
      if (mode.value === 'duration') next.loopDurationMs = 10000;
      patch({ playback: next });
      updateLimit();
    };
    updateLimit();
    fields.append(h('div', { class: 'macro-options' }, h('div', { class: 'macro-run' },
      setting(T.recordings.speed, 'speed', 0.5, 4, 'any'), mode, limit,
      setting(T.recordings.gap, 'loopIntervalMs', 20, 60000))));
    const edit = (i, action, value) => {
      patch({ events: editTimeline(rec.events, i, action, value) });
      if (action === 'delay') {
        updateSummary();
        for (const refresh of refreshTimes) refresh();
      } else if (action !== 'point') render();
    };
    const refreshTimes = [];
    const pages = Math.ceil(events.length / 32);
    page = Math.min(page, pages - 1);
    const rows = events.slice(page * 32, (page + 1) * 32).map((e, n) => {
      const i = page * 32 + n;
      const op = e.op === 'systemKey' ? e.key : T.recordings[e.op];
      const xy = axis => e.point && input(axis ? 'Y' : 'X', e.point[axis], 0, 1, 'any',
        v => {
          const point = rec.events[i].point.slice();
          point[axis] = v;
          edit(i, 'point', point);
        });
      const time = h('span', { text: String(e.atMs) });
      const before = button(T.recordings.cutBefore, () => edit(i, 'before'), { disabled: i === 0 && !e.atMs });
      refreshTimes.push(() => {
        time.textContent = String(rec.events[i].atMs);
        before.disabled = i === 0 && !rec.events[i].atMs;
      });
      return h('tr', null, [String(i + 1), time, op, String(e.slot ?? '–'),
        input(T.recordings.delay, e.atMs - (events[i - 1]?.atMs || 0), 0, 3600000, 1, v => edit(i, 'delay', v)),
        xy(0), xy(1), bar(before,
          button(T.recordings.cutAfter, () => edit(i, 'after'), { disabled: i === events.length - 1 }),
          button(e.op === 'touchDown' || e.op === 'touchUp' ? T.recordings.gesture : T.recordings.remove, () => edit(i, 'remove')))]
        .map(cell => h('td', null, cell)));
    });
    fields.append(h('div', { class: 'macro-table recording-table' }, h('table', null,
      h('thead', null, h('tr', null, ['#', T.recordings.at, T.recordings.op, T.recordings.finger, T.recordings.delay, 'X', 'Y', ''].map(text => h('th', { text })))),
      h('tbody', null, rows))));
    const table = fields.querySelector('.recording-table');
    if (prev?.dataset.key === rec.id + '/' + page) table.scrollTop = top;
    table.dataset.key = rec.id + '/' + page;
    if (pages > 1) fields.append(bar(button(T.recordings.prev, () => { page--; render(); }, { disabled: page === 0 }),
      (page + 1) + ' / ' + pages, button(T.recordings.next, () => { page++; render(); }, { disabled: page + 1 === pages })));
    const others = list.filter(r => r !== rec && sameScreen(viewport, r.viewport));
    if (others.length) {
      const choice = select(T.recordings.source, others.map(r => option(r.id, r.name)));
      choice.value = others.find(r => r.id === source)?.id || others[0].id;
      choice.onchange = () => { source = choice.value; };
      fields.append(bar(choice, button(T.recordings.merge, () =>
        edit(0, 'append', others.find(r => r.id === choice.value).events))));
    }
    if (targets.length) {
      const dest = select(T.recordings.target, targets.map(([i, title]) => option(i, title)));
      dest.value = destination;
      dest.onchange = () => { destination = dest.value; };
      fields.append(bar(dest, button(T.recordings.copyTo, async () => {
        const lib = await read(dest.value);
        await write(dest.value, { ...lib, recordings: addRecordings(lib.recordings, [rec]) });
        status.textContent = T.recordings.done;
      })));
    }
    fields.append(bar(button(T.keymap.exp, () => saveFile(exchange([rec]), rec.name)),
      button(T.recordings.all, () => saveFile(exchange(list), T.recordings.title)),
      button(T.recordings.convert, async () => saveFile(await api.post('/api/keymap/recordings/macro', exchange([rec])), rec.name, 'macro'),
        { title: T.recordings.normal })));
  }
}
