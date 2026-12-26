// The mark of 应用代理 on the card (ModAVD/ModAVD#81): some apps of an instance go through a proxy, the others direct. The
// setting is the instance's (GET / PUT /api/instances/{i}/proxy, pane-proxy.js); how it does in a running instance is what the
// proxy event says (S.proxyMarks), which the server keeps from what the guest answers.

import { t } from './i18n.js';
import { S } from './store.js';

// The card's mark: shown while the setting is on with something listed. Running: the server's mark (the guest's
// state); otherwise when it takes effect.
export function markOf(inst) {
  const ap = inst.app_proxy;
  if (inst.status === 'online' && !inst.busy) {
    const m = S.proxyMarks[inst.index];
    // Turning it off is pending too while the currently booted guest still uses it.
    if (m && (ap?.enabled && ap.apps || inst.engine_caps?.proxy_next_boot && m.tone === 'info')) {
      return { tone: m.tone, text: m.text, unreachable: !!m.unreachable };
    }
    return ap?.enabled && ap.apps ? { tone: 'info', text: t('正在读取状态') } : null;
  }
  if (!ap || !ap.enabled || !ap.apps) return null;
  if (inst.running) return { tone: 'info', text: t('实例正在开机或关机') };
  return { tone: 'info', text: t('{apps} 个应用 → {server}，下次开机生效', { apps: ap.apps, server: ap.server }) };
}
