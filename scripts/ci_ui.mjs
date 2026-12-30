// Run from any directory with Node 24: node scripts/ci_ui.mjs checks
// or node scripts/ci_ui.mjs create-cancel. Keep the same Node process boundaries
// and VM module options when moving a test between directories.
import { execFileSync, spawnSync } from 'node:child_process';
import { resolve } from 'node:path';

const root = resolve(import.meta.dirname, '..');
const jobs = {
  checks: [
    { name: 'UI test groups', files: ['scripts/test_ci_ui.mjs'] },
    { name: 'display coordinate tests', files: ['scripts/test_display_tap.mjs'] },
    { name: 'disk UI tests', files: [
      'scripts/test_compact_format.mjs',
      'scripts/test_card_cfg.mjs',
    ] },
    { name: 'theme UI tests', files: ['scripts/test_theme_ui.mjs'] },
    { name: 'look and text tests', files: [
      'scripts/test_palette.mjs',
      'scripts/test_cardlook.mjs',
      'scripts/test_copy.mjs',
      'scripts/test_notices.mjs',
      'scripts/test_statusline.mjs',
      'scripts/test_grid.mjs',
      'scripts/test_pagestate.mjs',
      'scripts/test_layout_ui.mjs',
      'scripts/test_pane_ui.mjs',
      'scripts/test_live.mjs',
      'scripts/test_apps_ui.mjs',
      'scripts/test_phone_copy.mjs',
      'scripts/test_phone_page.mjs',
      'scripts/test_phone_logic.mjs',
      'scripts/test_outbox.mjs',
      'scripts/test_typing.mjs',
      'scripts/test_fingers.mjs',
      'scripts/test_phone_ui.mjs',
      'scripts/test_phone_iphone.mjs',
      'scripts/test_phone_full.mjs',
      'scripts/test_pane_pages.mjs',
      'scripts/test_create_ui.mjs',
      'scripts/test_pane_system.mjs',
      'scripts/test_keymap_pages.mjs',
      'scripts/test_keymap_recordings.mjs',
      'scripts/test_pane_apps.mjs',
      'scripts/test_pane_manager.mjs',
      'scripts/test_pane_phone.mjs',
    ] },
    { name: 'window UI tests', files: ['scripts/test_window_ui.mjs'] },
    { name: 'engine UI tests', files: ['scripts/test_engine_ui.mjs'] },
    { name: 'page module UI tests', vm: true, files: [
      'scripts/test_gles32_ui.mjs',
      'scripts/test_kernelsu_ui.mjs',
      'scripts/test_playstore_ui.mjs',
      'scripts/test_topbar_ui.mjs',
    ] },
  ],
  'create-cancel': [
    { name: 'create cancellation menu tests', vm: true, files: [
      'scripts/test_create_cancel.mjs',
      'scripts/test_create_batch_ui.mjs',
    ] },
  ],
};

// Check both jobs together, even when running only one. Use the Git index
// so local scratch files do not become CI inputs.
export function checkGroups(plan, tracked) {
  const remaining = new Set(tracked);
  const seen = new Set();
  for (const job of ['checks', 'create-cancel']) {
    if (!plan[job]?.length) throw new Error('empty UI job: ' + job);
    for (const { name, files } of plan[job]) {
      if (!files.length) throw new Error('empty UI group: ' + name);
      for (const file of files) {
        if (seen.has(file)) throw new Error('duplicate UI test: ' + file);
        if (!remaining.delete(file)) throw new Error('not a tracked UI test: ' + file);
        seen.add(file);
      }
    }
  }
  if (remaining.size) throw new Error('ungrouped UI tests: ' + [...remaining].join(', '));
}

function run(job) {
  if (job !== 'checks' && job !== 'create-cancel') throw new Error('unknown UI job: ' + job);
  const tracked = execFileSync('git', [
    'ls-files', '-z', '--', ':(glob)scripts/test_*.mjs', ':(glob)tests/ui/test_*.mjs',
  ], { cwd: root, encoding: 'utf8' }).split('\0').filter(Boolean);
  checkGroups(jobs, tracked);

  for (const { name, vm, files } of jobs[job]) {
    console.log('::group::' + name);
    const args = vm ? ['--experimental-vm-modules', '--test'] : ['--test'];
    const result = spawnSync(process.execPath, [...args, ...files], { cwd: root, stdio: 'inherit' });
    console.log('::endgroup::');
    if (result.error) throw result.error;
    if (result.status !== 0) return result.status ?? 1;
  }
  return 0;
}

if (import.meta.main ?? (process.argv[1] === import.meta.filename)) process.exitCode = run(process.argv[2]);
