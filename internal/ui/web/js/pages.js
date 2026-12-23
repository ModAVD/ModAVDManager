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
import { root } from './pane-root.js';
import { ksu } from './pane-ksu.js';
import { play } from './pane-play.js';
import { gles } from './pane-gles.js';
import { bridge } from './pane-bridge.js';
import { keymap } from './pane-keymap.js';
import { keymapVendor } from './pane-keymap-vendor.js';
import { keymapMacro } from './pane-keymap-macro.js';
import { apps } from './pane-apps.js';
import { importing } from './pane-import.js';
import { proxy } from './pane-proxy.js';
import { phone } from './pane-phone.js';
import { comp } from './pane-comp.js';
import { lic } from './pane-lic.js';
import { feed } from './pane-feed.js';
import { manager } from './pane-manager.js';

export const PAGES = {
  inst: settings,
  phone,
  'inst.keymap': keymap,
  'inst.keymap.vendor': keymapVendor,
  'inst.keymap.macro': keymapMacro,
  'inst.disk': disk,
  'inst.boss': boss,
  'inst.model': model,
  'inst.clone': clone,
  'inst.info': info,
  'inst.log': log,
  new: create,
  batch,
  'inst.root': root,
  'inst.ksu': ksu,
  'inst.play': play,
  'inst.gles': gles,
  'inst.bridge': bridge,
  'inst.apps': apps,
  'inst.import': importing,
  'inst.proxy': proxy,
  comp,
  'comp.lic': lic,
  feed,
  set: manager,
};
