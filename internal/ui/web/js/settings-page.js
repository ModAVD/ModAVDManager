import { t, cap, localeView, setPreference } from './i18n.js';
import { h, icon, btn, setText, showError } from './dom.js';
import { S, subscribe, ksuOffered } from './store.js';
import { openDialog, toastError } from './ui.js';
import { openFolder } from './actions.js';
import { loadDiagnostics, storeBox, fillStoreBox, ksuBox, fillKSUBox } from './diagnostics.js';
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

export function openManagerSettings(target) {
  if (current) {
    current.go(target);
    return;
  }
  const update = createUpdatePanel();
  const updates = section('manager-update', t('更新'), update.body, update.foot);
  const store = storeBox('check');
  const ksu = ksuBox();
  const error = h('div', { class: 'form-error', role: 'alert', hidden: true });
  const list = h('div', { class: 'diag-components', 'data-empty': t('正在读取组件状态…') });
  const optional = section('manager-optional', t('可选组件'), error, store.el, ksu.el, list);
  const path = h('span', { class: 'diag-path' });
  const folder = btn('btn btn-secondary btn-sm', [icon('folder'), t('打开目录')], () => openFolder('root'));
  const general = section('manager-general', t('通用'), h('div', { class: 'fields' },
    h('label', { class: 'f-label', for: 'upd-lang', text: t('语言') }), languageSelect(),
    h('span', { class: 'f-label', text: t('根目录') }), h('div', { class: 'f-ctl' }, path, h('div', null, folder))));
  const ctl = openDialog({ title: t('设置'), cls: 'dlg-check', light: true,
    body: h('div', { class: 'dlg-body' }, updates, optional, general) });

  let pending = target;
  function focusTarget() {
    let element;
    if (pending === 'update') {
      element = updates.firstElementChild;
    } else {
      const box = pending === 'playStore' ? store : pending === 'ksu' ? ksu : null;
      if (!box || box.el.hidden) return;
      element = [box.get || box.download, box.own].find((button) =>
        !button.disabled && !button.closest('[hidden]') && button.getAttribute('aria-disabled') !== 'true') || box.el;
    }
    pending = null;
    element.scrollIntoView({ block: 'nearest' });
    element.focus({ preventScroll: true });
  }

  current = { go(next) { pending = next; focusTarget(); } };
  let components;
  let shownError;
  const render = () => {
    const root = S.info?.root?.root || S.list?.root || '';
    setText(path, root);
    folder.disabled = !root;
    store.el.hidden = !S.components?.play_store;
    if (!store.el.hidden) fillStoreBox(store);
    ksu.el.hidden = !ksuOffered();
    if (!ksu.el.hidden) fillKSUBox(ksu);
    if (shownError !== S.componentsError) {
      shownError = S.componentsError;
      if (shownError) showError(error, shownError);
      error.hidden = !shownError;
    }
    if (components !== S.components) {
      components = S.components;
      const rows = (components?.components || []).filter((component) => component.optional && (component.id !== 'play-store' || !components.play_store));
      list.replaceChildren(...rows.map((component) => h('div', { class: 'comp-row' },
        h('span', { text: component.name || component.id }),
        h('span', { class: 'v', text: [component.version, component.build].filter(Boolean).join(' · ') }),
        h('span', { class: 'pill tone-' + (component.installed ? 'ok' : 'idle'),
          text: cap(component.installed ? t('已安装') : t('未安装')) }))));
    }
    list.hidden = !list.childElementCount && !!(components || shownError);
    focusTarget();
  };
  const unsubscribe = subscribe(render);
  ctl.onClose.push(() => { unsubscribe(); update.dispose(); current = null; });
  render();
  loadDiagnostics().catch(() => {});
}
