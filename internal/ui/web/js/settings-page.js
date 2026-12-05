import { t, localeView, setPreference } from './i18n.js';
import { h, icon, btn, setText, showError } from './dom.js';
import { S, subscribe } from './store.js';
import { openDialog } from './ui.js';
import { api } from './api.js';
import { createUpdatePanel } from './update.js';

function languageSelect(error) {
  const locale = localeView();
  const languages = locale.languages || [];
  const system = languages.find((language) => language.code === locale.system);
  const select = h('select', { class: 'select', id: 'upd-lang' },
    h('option', { value: 'auto', text: t('跟随系统（{language}）', { language: system?.name || locale.system }) }),
    languages.map((language) => h('option', { value: language.code, text: language.name })));
  select.value = locale.preference || 'auto';
  select.addEventListener('change', async () => {
    select.disabled = true;
    error.hidden = true;
    try {
      await setPreference(select.value);
      location.reload();
    } catch (e) {
      select.disabled = false;
      select.value = locale.preference || 'auto';
      showError(error, e);
    }
  });
  return select;
}

function section(id, title, ...children) {
  return h('section', { class: 'manager-section', 'aria-labelledby': id },
    h('h3', { class: 'sec-title', id, text: title, tabindex: '-1' }), ...children);
}

let current = null;

// target 'update' focuses the update section when opening Settings from a deep link.
export function openManagerSettings(target) {
  if (current) {
    current.go(target);
    return;
  }
  const update = createUpdatePanel();
  const updates = section('manager-update', t('更新'), update.body);
  const sources = section('manager-update-source', t('更新源'), update.source);
  const path = h('span', { class: 'diag-path' });
  const error = h('div', { class: 'form-error', role: 'alert', hidden: true });
  const folder = btn('btn btn-secondary btn-sm', [icon('folder'), t('打开目录')], async () => {
    error.hidden = true;
    try { await api.post('/api/open', { what: 'root' }); }
    catch (e) { showError(error, e); }
  });
  const general = section('manager-general', t('通用'), h('div', { class: 'fields' },
    h('label', { class: 'f-label', for: 'upd-lang', text: t('语言') }), languageSelect(error),
    h('span', { class: 'f-label', text: t('根目录') }), h('div', { class: 'f-ctl upd-inline upd-root' }, path, folder)), error);
  const ctl = openDialog({ title: t('设置'), cls: 'dlg-check dlg-manager-settings', light: true,
    body: h('div', { class: 'dlg-body' }, updates, sources, general) });

  function go(target) {
    if (target !== 'update') return;
    const element = updates.firstElementChild;
    element.scrollIntoView({ block: 'nearest' });
    element.focus({ preventScroll: true });
  }

  current = { go };
  const render = () => {
    const root = S.info?.root?.root || S.list?.root || '';
    setText(path, root);
    folder.disabled = !root;
  };
  const unsubscribe = subscribe(render);
  ctl.onClose.push(() => { unsubscribe(); update.dispose(); current = null; });
  render();
  go(target);
  update.check();
}
