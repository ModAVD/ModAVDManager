import { t } from './i18n.js';
import { api } from './api.js';
import { h, btn } from './dom.js';
import { S } from './store.js';
import { label } from './format.js';
import { openDialog } from './ui.js';

export async function maybeShowClassicHint(inst, openGameImport) {
  // An absent engine is Classic in InstanceInfo; known Next and unknown engines must not spend the hint.
  if (!inst || (inst.engine !== undefined && inst.engine !== 'classic')) return;
  // Use the create form's engine list, not the presence of an instance or of a preview flag.
  if (!S.list?.engines?.some((engine) => engine.kind === 'next')) return;
  let claim;
  try { claim = await api.post('/api/classic-migration-hint', {}); } catch { return; } // a settings failure must not affect boot
  if (!claim?.show) return;
  const ctl = openDialog({
    title: t('经典引擎不再更新'),
    sub: t('建议新建安卓 17 实例，用「导入游戏」把游戏搬过去。'),
    actions: {
      cancel: false,
      left: btn('btn btn-ghost', t('关闭'), () => ctl.close()),
      ok: btn('btn btn-primary', t('导入游戏'), () => {
        ctl.close();
        openMigrationImport(openGameImport);
      }),
    },
  });
}

function openMigrationImport(openGameImport) {
  const next = (S.list?.instances || []).filter((inst) => inst.engine === 'next');
  const online = next.filter((inst) => inst.status === 'online');
  if (online.length === 1) {
    openGameImport(online[0].index);
    return;
  }
  // Import already requires a running target; never start one or open a Classic target on the user's behalf.
  if (!online.length) {
    openDialog({
      title: t('导入游戏'),
      sub: next.length ? t('请先开机一台安卓 17 实例，再从它的「更多操作」里导入游戏。')
        : t('请先新建并开机一台安卓 17 实例，再从它的「更多操作」里导入游戏。'),
    });
    return;
  }
  const dest = h('select', { class: 'select', 'aria-label': t('目标实例') },
    online.map((inst) => h('option', { value: String(inst.index), text: label(inst) })));
  const picker = openDialog({
    title: t('导入游戏'),
    sub: t('选择要导入游戏的安卓 17 实例。'),
    body: h('div', { class: 'dlg-body' }, dest),
    actions: { ok: btn('btn btn-primary', t('继续'), () => {
      picker.close();
      openGameImport(Number(dest.value));
    }) },
    focus: 'select',
  });
}
