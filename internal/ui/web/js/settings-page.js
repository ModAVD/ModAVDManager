import { t, localeView, setPreference } from './i18n.js';
import { h, icon, btn, setText } from './dom.js';
import { S, subscribe } from './store.js';
import { openDialog, toastError } from './ui.js';
import { openFolder } from './actions.js';
import { createUpdatePanel } from './update.js';

function languageSelect() {
  const locale = localeView();
  const languages = locale.languages || [];
  const system = languages.find((language) => language.code === locale.system);
  const select = h('select', { class: 'select', id: 'upd-lang' },
    h('option', { value: 'auto', text: t('跟随系统（{language}）', { language: system?.name || locale.system }) }),
    languages.map((language) => h('option', { value: language.code, text: language.name })));
  select.value = locale.preference || 'auto';
  select.addEventListener('change', async () => {
    select.disabled = true;
    try {
      await setPreference(select.value);
      location.reload();
    } catch (e) {
      select.disabled = false;
      select.value = locale.preference || 'auto';
      toastError(e);
    }
  });
  return select;
}

function section(id, title, ...children) {
  return h('section', { class: 'manager-section', 'aria-labelledby': id },
    h('h3', { class: 'sec-title', id, text: title, tabindex: '-1' }), ...children);
}

let current = null;

// 设置: 更新, then 通用 (the language and the root folder). The components are under 组件 in the top bar (panels.js
// openComponents), not here. target 'update' lands on 更新.
export function openManagerSettings(target) {
  if (current) {
    current.go(target);
    return;
  }
  const update = createUpdatePanel();
  const updates = section('manager-update', t('更新'), update.body, update.foot);
  const path = h('span', { class: 'diag-path' });
  const folder = btn('btn btn-secondary btn-sm', [icon('folder'), t('打开目录')], () => openFolder('root'));
  const general = section('manager-general', t('通用'), h('div', { class: 'fields' },
    h('label', { class: 'f-label', for: 'upd-lang', text: t('语言') }), languageSelect(),
    h('span', { class: 'f-label', text: t('根目录') }), h('div', { class: 'f-ctl' }, path, h('div', null, folder))));
  const ctl = openDialog({ title: t('设置'), cls: 'dlg-check', light: true,
    body: h('div', { class: 'dlg-body' }, updates, general) });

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
}
