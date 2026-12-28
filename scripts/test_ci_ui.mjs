// node --test scripts/test_ci_ui.mjs
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { checkGroups } from './ci_ui.mjs';

const tracked = ['scripts/test_first.mjs', 'tests/ui/test_second.mjs'];
const plan = () => ({
  checks: [{ name: 'first', files: [tracked[0]] }],
  'create-cancel': [{ name: 'second', files: [tracked[1]] }],
});

test('each tracked entry can be assigned to either job, in either directory', () => {
  checkGroups(plan(), tracked);
  const swapped = plan();
  [swapped.checks, swapped['create-cancel']] = [swapped['create-cancel'], swapped.checks];
  checkGroups(swapped, tracked);
});

test('reject an unlisted entry in either directory', () => {
  for (const dir of ['scripts', 'tests/ui']) {
    assert.throws(() => checkGroups(plan(), [...tracked, dir + '/test_new.mjs']), /ungrouped UI tests: .*test_new/);
  }
});

test('reject duplicates within a group and across jobs', () => {
  for (const file of tracked) {
    const jobs = plan();
    jobs.checks[0].files.push(file);
    assert.throws(() => checkGroups(jobs, tracked), /duplicate UI test/);
  }
});

test('reject a stale path even when every tracked test is present', () => {
  const jobs = plan();
  jobs['create-cancel'][0].files.push('scripts/test_gone.mjs');
  assert.throws(() => checkGroups(jobs, tracked), /not a tracked UI test: .*test_gone/);
});

test('never invoke node --test without file arguments', () => {
  const jobs = plan();
  jobs.checks.push({ name: 'empty', files: [] });
  assert.throws(() => checkGroups(jobs, tracked), /empty UI group: empty/);
  assert.throws(() => checkGroups({ ...plan(), checks: [] }, tracked), /empty UI job: checks/);
});
