// Start a windowed game with the current guest's packages or its last
// snapshot. A saved list is a hint only. The guest rechecks every launch.
import { t } from './i18n.js';
import { api } from './api.js';
import { h, btn } from './dom.js';
import { label } from './format.js';
import { openDialog } from './ui.js';
import { play } from './actions.js';

export function openGame(inst) {
  const request = new AbortController();
  const list = h('div', { class: 'game-choices', role: 'group', 'aria-label': t('应用列表'), hidden: true });
  const note = h('p', { class: 'f-hint', role: 'status', text: t('正在读取应用列表…') });
  const input = h('input', { class: 'input', id: 'game-target', type: 'text', autocomplete: 'off', spellcheck: 'false',
    placeholder: 'com.example.game', oninput: update });
  const ok = h('button', { type: 'submit', class: 'btn btn-primary', text: t('启动游戏'), disabled: true });
  const choices = [];
  const ctl = openDialog({
    title: t('启动游戏'), sub: label(inst), cls: 'dlg-store', form: true, focus: '#game-target',
    body: h('div', { class: 'dlg-body game-picker' },
      h('label', { for: 'game-target', text: t('包名或包名/Activity') }), input, note, list),
    actions: { ok },
    async onSubmit() {
      const target = input.value.trim();
      if (!target || ctl.busy || ctl.closed) return;
      ctl.busy = true;
      update();
      try {
        if (await play(inst.index, target)) ctl.close();
      } finally {
        ctl.busy = false;
        if (!ctl.closed) update();
      }
    },
  });
  ctl.onClose.push(() => request.abort());

  function update() {
    const value = input.value.trim();
    ok.disabled = ctl.busy || !value;
    input.disabled = ctl.busy;
    for (const { button, pkg } of choices) {
      button.disabled = ctl.busy;
      button.setAttribute('aria-pressed', String(pkg === value));
    }
  }

  const manual = error => {
    note.textContent = [error?.message, t('暂无应用列表，可以直接输入包名。')].filter(Boolean).join(' ');
  };
  api.get(`/api/instances/${inst.index}/packages`, { signal: request.signal }).then(result => {
    if (ctl.closed) return;
    for (const item of result.packages || []) {
      const pkg = item.package;
      if (item.system || !pkg) continue;
      const button = btn('game-choice', [item.name && h('span', { text: item.name }), h('code', { text: pkg })], () => {
        input.value = pkg;
        update();
      });
      choices.push({ button, pkg });
      list.append(button);
    }
    if (!choices.length) return manual();
    note.textContent = result.cached ? t('上次记录的应用，开机后会重新检查') : t('从已安装的应用中选择');
    list.hidden = false;
    update();
  }).catch(error => { if (!ctl.closed && !request.signal.aborted) manual(error); });
}
