// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
// The time of a game import in the page's words (ModAVD/ModAVD#576): the line of the import dialog. The number comes
// from the back end (POST /api/game-sources/estimate) and the wording rounds the way emu.ImportDurationText does:
// "不到 1 分钟" below a minute, then "约 N 分钟", from an hour on "约 N 小时 M 分钟". The time left while an import
// runs needs nothing here: the back end puts it in the progress message (emu.Progress.Line), which the cards and the
// activity list show as they show every message. Kept apart from format.js: it needs nothing but t().
import { t } from './i18n.js';

export function etaText(sec) {
  if (!(sec >= 60)) return t('不到 1 分钟');
  const minutes = Math.round(Math.min(sec, 100 * 3600) / 60);
  if (minutes < 60) return t('约 {m} 分钟', { m: minutes });
  const h = Math.floor(minutes / 60);
  const m = minutes % 60;
  return m ? t('约 {h} 小时 {m} 分钟', { h, m }) : t('约 {h} 小时', { h });
}

// the line in the import dialog, before the user confirms
export const estimateText = (sec) => t('预计用时：{time}', { time: etaText(sec) });

// the same line while the back end is still counting what is ticked
export const estimatingText = () => t('正在估算…');
