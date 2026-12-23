// The pages of the panel on the right, by their place. What a page is: pane.js.

import { settings } from './pane-settings.js';
import { disk } from './pane-disk.js';
import { boss } from './pane-boss.js';
import { model } from './pane-model.js';
import { clone } from './pane-clone.js';
import { info } from './pane-info.js';
import { log } from './pane-log.js';
import { create } from './pane-create.js';
import { batch } from './pane-batch.js';

export const PAGES = {
  inst: settings,
  'inst.disk': disk,
  'inst.boss': boss,
  'inst.model': model,
  'inst.clone': clone,
  'inst.info': info,
  'inst.log': log,
  new: create,
  batch,
};
