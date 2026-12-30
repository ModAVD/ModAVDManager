// node --test scripts/test_pane_manager.mjs: the pages of the manager itself in the panel on the right: 组件 (pane-comp.js), 许可协议
// (pane-lic.js), 问题反馈 (pane-feed.js), 设置 (pane-manager.js, update.js), and what opens them (panels.js). The page around them:
// pane_stub.mjs.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { beforeEach, test } from 'node:test';
import * as p from './pane_stub.mjs';

const { T, S, server, host, Element, closePane, paneAt, openPane, updatePane, inst, next, ON, isOff, type, key, posts, said, settle, fire } = p;
const { openComponents, openComponentFetch, openFeedback, openActivity, openManagerSettings, renderComponentsChip, runCheck } = await import('../internal/ui/web/js/panels.js');
const { loadPageState } = await import('../internal/ui/web/js/pagestate.js');
const { problems, unseenProblems } = await import('../internal/ui/web/js/problems.js');
const { collect } = await import('../internal/ui/web/js/notices.js');
const { openDialog } = await import('../internal/ui/web/js/ui.js');
const update = await import('../internal/ui/web/js/update.js');
const { update: notify } = await import('../internal/ui/web/js/store.js');
const { importPlayStore } = await import('../internal/ui/web/js/diagnostics.js');

// ---- the colours are read from tokens.css and painted on <html>
const tokens = readFileSync(new URL('../internal/ui/web/tokens.css', import.meta.url), 'utf8');
const rule = (selector) => {
  const at = tokens.indexOf('\n' + selector + ' {');
  const block = tokens.slice(at, tokens.indexOf('\n}', at));
  return { selectorText: selector, style: { getPropertyValue: (name) => new RegExp(`\\${name}: ([^;]+);`).exec(block)?.[1] || '' } };
};
let systemDark = false;
const html = new Element('html');
html.style = { setProperty() {}, removeProperty() {} };
Element.prototype.click = function () { fire(this, 'click'); };
Object.assign(document, { documentElement: html, styleSheets: [{ cssRules: [rule(':root'), rule(':root[data-theme="dark"]')] }] });
globalThis.matchMedia = () => ({ get matches() { return systemDark; }, addEventListener() {} });
const { paint } = await import('../internal/ui/web/js/paint.js');

// ---- the page
const IMAGE = '系统镜像 Android 37.0 Google Play x86_64';
const part = (id, installed, more) => ({ id, name: id, version: installed ? '1.0' : '', build: '', installed, ...more });
const item = (id, ok, more) => ({ id, title: id, ok, blocking: true, reason: '', advice: '', ...more });
const PASSED = [item('path', true, { reason: 'X:\\ModAVD' }), item('components', true), item('emulator', true, { reason: '0.57.0（37.2.10）' }), item('acceleration', true, { reason: 'WHPX' }),
  item('vulkan', true, { blocking: false, reason: '可用显卡：NVIDIA GeForce RTX 3060（独立显卡，Vulkan 1.3.277）' }), item('disk', true, { reason: '实例所在盘 E:\\ 剩余 412.6 GB' })];
const check = ({ items = {}, parts = {}, ready, ...more } = {}) => {
  const list = PASSED.map((x) => ({ ...x, ...items[x.id] })).concat(items.more || []);
  const components = [part('platform-tools', true), part('emulator', true), part('system-image', true, { name: IMAGE }), part('launcher', true, { optional: true }), part('ime', false, { optional: true })]
    .map((x) => ({ ...x, ...parts[x.id] })).concat(parts.more || []);
  return { ready: ready ?? !list.some((x) => x.blocking && x.ok === false), items: list, components, homepage_supported: true, system_image: { choice: false }, engine_checks: [{ kind: 'next', ready: true }], ...more };
};
const NO_IMAGE = { items: { components: { ok: false, reason: '缺少' } }, parts: { 'system-image': { installed: false } }, engine_checks: [{ kind: 'next', ready: false, missing: ['system-image'] }] };
const NO_VIRT = { ok: false, reason: 'WHPX is not installed', advice: 'BIOS', cause: 'no_virtualization' };
const FILES = { root: 'X', components: check().components.filter((x) => x.optional), play_store: { ready: false, archive: 'x86_64-34_r14.zip', files: [{ name: 'Phonesky.apk', size: 74664153, present: false }] },
  kernelsu: { install_supported: true, ready: false, download_available: true, kernel_version: '6.1.23', files: [{ name: 'kernelsu.ko', present: true, download_url: 'https://example/kernelsu.ko' }, { name: 'ksud', present: false }] } };
const LICENSE = { license: 'TERMS', license_source: 'mock', license_sha256: 'ab'.repeat(32) };
const licenses = () => server.sent.filter(([, path]) => path.startsWith('/api/components/license')).map(([, path]) => path.split('?')[1]);
const fetched = () => posts().filter(([path]) => path === '/api/components/fetch').map(([, body]) => body);
const plain = (x) => JSON.parse(JSON.stringify(x));

const at = (minute) => new Date(Date.UTC(2030, 5, 1, 8, minute)).toISOString();
const task = async (id, kind, index, state, more = {}) => {
  S.jobs.set(id, { id, kind, index, state, created_at: at(Number(id.slice(1))), finished_at: state === 'running' ? '' : at(Number(id.slice(1))), progress: null, result: null, error: null, warnings: [], ...more });
  updatePane();
  await settle();
};
const drop = async (id) => { S.jobs.delete(id); updatePane(); await settle(); };
const show = (...instances) => p.show(...instances).then(() => Object.assign(S.list, { engines: [{ kind: 'next' }], homepage_supported: true }));
const groups = () => all('.sec').map((x) => x.querySelector('h3')?.childNodes[0].textContent).filter(Boolean);
// the page only knows single selectors: one after the other makes '.ask .btn'
const all = (q, from = host) => q.split(' ').reduce((list, step) => list.flatMap((x) => p.all(step, x)), [from]);
const one = (q, from) => all(q, from)[0] || null;
const text = (q, from) => one(q, from)?.textContent;
const bare = (x) => x.replaceAll('\u2060', ''); // a mark for the translations that is not seen (copy.js)
const button = (words, from = host) => all('button', from).find((x) => bare(x.textContent) === words || x.getAttribute('aria-label') === words);
const names = (q) => all(q).map((x) => x.querySelector('.line-name')?.children[0]?.textContent);
const row = (name) => all('.line').find((x) => x.querySelector('.line-name')?.children[0]?.textContent === name || x.querySelector('.line-name')?.textContent === name);
const boxes = () => all('.notice').map((x) => { const [title, more] = one('.notice-text', x).children; return [x.className.replace('notice is-', ''), title.textContent, more.hidden ? '' : more.textContent]; });
const acts = (from = host) => all('.notice-acts', from).flatMap((x) => x.children.map((b) => b.textContent));
const click = async (el, more) => { p.pass(1000); fire(el, 'click', more); await settle(); };
const under = (name) => { const head = row(name); return host.querySelectorAll('.unfolded').find((x) => x.id === head.getAttribute('aria-controls')); };

beforeEach(async () => {
  await p.reset();
  for (const d of document.body.querySelectorAll('dialog')) if (d.open) fire(d, 'close');
  Object.assign(S, { check: check(), checkError: null, components: null, componentsError: null, list: null, loadError: null, info: { version: '1.2.3', root: { root: 'X:\\ModAVD' }, bug_report_supported: true },
    update: { current_version: 'v0.57.0', source: 'github', updatable: true, can_install: true }, logs: [] });
  Object.assign(server.answer, { 'GET /api/components': FILES, 'GET /api/check': () => S.next || check(), 'GET /api/check?refresh=1': () => S.next || check(), 'GET /api/components/source': { source: 'auto', mirror_urls: [] },
    'GET /api/components/license?source=auto': LICENSE, 'GET /api/diag/recent-instances': { instances: [] }, 'GET /api/boot-count': { enabled: true }, 'GET /api/page-state': { seen: [] },
    'POST /api/update/check': () => ({ ...S.update, checked: true }) });
  delete S.next;
  await show(next(0, ON), next(1));
  server.sent.length = 0;
});

// ---- the panel
test('one kind each: the page of the entry, the other in its place, and closed again', async () => {
  openComponents('', true);
  await settle();
  assert.deepEqual([paneAt(), host.getAttribute('aria-label'), p.focused() === host], [{ kind: 'comp', id: null, page: '' }, '组件', true]);
  assert.equal(host.querySelector('.pane-back').hidden, true);
  assert.equal(host.querySelector('h2').children[1].hidden, true, 'no name of an instance');
  openManagerSettings();
  await settle();
  assert.equal(text('h2'), '设置');
  openPane({ id: 0 });
  assert.equal(paneAt().kind, 'inst');
  openFeedback();
  assert.equal(text('h2'), '问题反馈');
  key(host, 'Escape');
  await settle();
  assert.equal(paneAt(), null);
});

test('without the list of the instances the pages are there all the same', async () => {
  S.list = null;
  S.loadError = new Error('x');
  for (const open of [openComponents, openFeedback, openManagerSettings]) {
    open();
    await settle();
    assert.equal(host.hidden, false);
  }
  openFeedback();
  await settle();
  assert.match(text('.pane-body'), /无法读取实例列表，日志中将不包含实例/);
});

test('from a dialog the page is behind it: the dialog closes first, and one that asks may stay', async () => {
  openDialog({ title: 'x', body: null });
  openComponents();
  assert.equal(paneAt(), null);
  await settle();
  assert.equal(paneAt().kind, 'comp');
  closePane();
  const ctl = openDialog({ title: 'x', body: null, beforeClose: async () => false });
  openActivity('j1');
  await settle();
  assert.equal(paneAt(), null);
  fire(ctl.el, 'close');
});

test('the 组件 entry is red while no instance can start, and says why', () => {
  const chip = new Element('button');
  const look = () => [chip.classList.contains('is-alarm'), chip.title];
  S.check = check({ items: { ...NO_IMAGE.items, vulkan: { ok: false, blocking: true } }, parts: { 'platform-tools': { installed: false }, 'system-image': { installed: false } } });
  renderComponentsChip(chip);
  assert.deepEqual(look(), [true, '组件 · 暂时无法开机。缺少 ADB 工具、系统镜像。「显卡」检查未通过']);
  S.check = check({ items: { vulkan: { ok: false } } });
  renderComponentsChip(chip);
  assert.deepEqual(look(), [false, '组件'], 'a hint is no alarm');
  S.check = null;
  renderComponentsChip(chip);
  assert.deepEqual(look(), [false, '组件']);
});

// ---- 组件
test('InstallerX counts the instances that have it, not the file in the package', async () => {
  const with1 = (installed) => ({ ...FILES, components: [...FILES.components, part('installer', installed, { optional: true, version: '' })] });
  const said = () => { const x = row('应用安装器'); return [x.querySelector('.line-value').textContent, x.querySelector('.fact-end').textContent]; };
  server.answer['GET /api/components'] = with1(true);
  await show(next(0, { installer: { actual: 'installerx' } }), next(1, { installer: { actual: 'stock' } }));
  openComponents();
  await settle();
  assert.deepEqual(said(), ['1 台实例使用中', '']);
  await show(next(1, { installer: { actual: 'stock' } }));
  assert.deepEqual(said(), ['暂无实例使用', '']);
  // an Android 14 instance has InstallerX from its execution bridge and does not say so
  await show(next(1, { installer: { actual: 'stock' } }), inst(2));
  assert.deepEqual(said(), ['', '']);
  // one that is starting does not know yet: neither "none" nor a number that is too small
  await show(next(1, { installer: { actual: 'unknown' } }));
  assert.deepEqual(said(), ['', '']);
  await show(next(0, { installer: { actual: 'installerx' } }), next(1, { installer: { actual: 'unknown' } }));
  assert.deepEqual(said(), ['', '']);
  server.answer['GET /api/components'] = with1(false);
  closePane();
  openComponents();
  await settle();
  assert.deepEqual(said(), ['', '未安装']);
});

test('everything is there: the verdict, and the rest folded', async () => {
  openComponents();
  await settle();
  assert.deepEqual(boxes(), [['ok', '组件已就绪，可以开机', '']]);
  assert.deepEqual(groups(), ['可选组件']);
  assert.deepEqual([button('下载组件'), names('.is-fold')], [undefined, ['6 项检查全部通过', '必需组件']]);
  assert.equal(text('.line-value', row('必需组件')), '3 / 3');
  assert.equal(under('6 项检查全部通过').hidden, true);
  await click(row('6 项检查全部通过'));
  assert.equal(row('6 项检查全部通过').getAttribute('aria-expanded'), 'true');
  const facts = all('.line', under('6 项检查全部通过')).map((x) => [text('.line-name', x), text('.line-value', x)]);
  assert.deepEqual(facts, [['安装位置', 'X:\\ModAVD'], ['组件', '完整'], ['模拟器', '0.57.0（37.2.10）'], ['硬件虚拟化', '可用'], ['显卡', 'NVIDIA GeForce RTX 3060'], ['磁盘', 'E 盘剩余 412.6 GB']]);
  // an update leaves what is unfolded unfolded, and the elements the same
  const was = one('.under .line').made;
  S.check = check({ items: { disk: { reason: 'E:\\ 9 GB' } } });
  updatePane();
  assert.deepEqual([one('.under .line').made, text('.line-value', row('磁盘'))], [was, 'E 盘剩余 9 GB']);
  // optional: what is there and what is not
  assert.deepEqual([text('.line-value', row('轻量桌面')), text('.tag', row('电脑输入法'))], ['1.0', '未安装']);
  assert.equal(row('Play 商店'), undefined, 'only for Android 14 instances');
});

test('the image is missing: which file, the button to the license, how much', async () => {
  S.check = check(NO_IMAGE);
  openComponents();
  await settle();
  assert.deepEqual(boxes(), [['err', '暂时无法开机', '缺少系统镜像']]);
  assert.match(text('.pane-body'), /共 2\.2 GB，下载前需要阅读并同意许可协议/);
  assert.equal(names('.is-fold')[0], '其余 5 项检查已通过');
  await click(row('必需组件'));
  assert.deepEqual(all('.line', under('必需组件')).map((x) => [text('.line-name', x), text('.tag', x)]), [['ADB 工具', undefined], ['模拟器', undefined], ['系统镜像', '未下载']]);
  await task('j1', 'components', -1, 'running', { progress: { step: 'downloading', done: 2 ** 30, total: 2.2 * 2 ** 30, remaining: 24 } });
  assert.equal(text('.tag', row('系统镜像')), '正在下载');
  assert.deepEqual([text('.task-head'), text('.task-line')], ['下载组件', '下载1.0 / 2.2 GB，剩余约 24 秒45%']);
  assert.deepEqual([button('下载组件'), isOff(button('重新检查'))], [undefined, true]);
  await click(button('取消'));
  assert.deepEqual(posts().at(-1)[0], '/api/jobs/j1/cancel');
  // it failed: why, and both ways lead through the license again
  await task('j1', 'components', -1, 'failed', { error: { message: '连接中断', advice: '检查网络' } });
  assert.deepEqual([boxes()[1], acts()], [['err', '下载未完成', '连接中断\n检查网络'], ['继续下载', '更换下载源']]);
  await click(button('继续下载'));
  assert.deepEqual([paneAt().page, fetched()], ['lic', []], 'nothing is downloaded that was not agreed to');
});

test('no virtualization: the two steps and the way to them; the other reasons of the same check have their own words', async () => {
  S.check = check({ items: { acceleration: NO_VIRT } });
  openComponents();
  await settle();
  assert.deepEqual(boxes(), [['err', '暂时无法开机', '电脑的虚拟化功能未开启']]);
  assert.equal(all('.ways li').length, 2);
  await click(button('打开'));
  assert.deepEqual([posts()[0], said()], [['/api/open', { what: 'windows-features' }], '已打开「启用或关闭 Windows 功能」']);
  S.check = check({ items: { acceleration: { ok: false, reason: '包不完整', advice: '请重新解压' } } });
  updatePane();
  assert.deepEqual([all('.way').length, boxes()], [0, [['err', '暂时无法开机', '「硬件虚拟化」检查未通过'], ['err', '硬件虚拟化', '包不完整\n请重新解压']]]);
  S.check = check({ items: { acceleration: { ...NO_VIRT, reason: 'KVM' } }, homepage_supported: undefined });
  updatePane();
  assert.deepEqual([all('.way').length, boxes()[1]], [0, ['err', '硬件虚拟化', 'KVM\nBIOS']], 'the steps are those of Windows');
});

test('hints: an instance can start, and what to know is there in full', async () => {
  S.check = check({ items: { vulkan: { ok: false, reason: '没有 Vulkan', advice: '更新驱动' }, disk: { ok: null, reason: '无法读取' } } });
  openComponents();
  await settle();
  assert.deepEqual(boxes(), [['ok', '组件已就绪，可以开机', ''], ['warn', '显卡', '没有 Vulkan\n更新驱动'], ['idle', '磁盘', '无法读取']]);
  S.check = check({ items: { more: [item('clock', false, { blocking: false, reason: '实例可能变慢', advice: '重启电脑' })] } });
  updatePane();
  assert.deepEqual(boxes(), [['ok', '组件已就绪，可以开机', ''], ['warn', '系统时钟', '实例可能变慢\n重启电脑']]);
});

test('only Android 14 instances: what is missing is for new ones', async () => {
  await show(inst(0));
  S.check = check({ ready: true, parts: { 'system-image': { installed: false }, more: [part('classic-system-image', true)] }, items: { more: [item('new-instance', false, { blocking: false, reason: '新建实例还缺：系统镜像', advice: '点「下载组件」' })] } });
  openComponents();
  await settle();
  assert.deepEqual(boxes(), [['ok', '组件已就绪，可以开机', ''], ['warn', 'new-instance', '新建实例还缺：系统镜像']], 'the button below does what the advice says');
  assert.ok(button('下载组件'));
  await click(row('必需组件'));
  assert.deepEqual(all('.tag', under('必需组件')).map((x) => x.textContent), ['新建时需要']);
});

test('what cannot be downloaded says what to do instead', async () => {
  S.check = check({ ...NO_IMAGE, items: { components: { ok: false }, emulator: { ok: false, reason: '没有模拟器', advice: '重新安装' } }, parts: { emulator: { installed: false } }, engine_checks: [{ kind: 'next', ready: false, missing: ['emulator'] }] });
  openComponents();
  await settle();
  assert.deepEqual([button('下载组件'), boxes().slice(1).map((x) => x[1])], [undefined, ['组件', '模拟器']]);
  S.list.manual_sdk_advice = '请手动放好 SDK';
  S.check = check(NO_IMAGE);
  updatePane();
  assert.deepEqual([button('下载组件'), boxes()[0]], [undefined, ['err', '暂时无法开机', '缺少系统镜像。请手动放好 SDK。']]);
  openComponentFetch();
  await settle();
  assert.equal(paneAt().page, '', 'no license for what is put there by hand');
});

test('checking again: said while it runs; a check that could not run says so', async () => {
  let answer;
  server.answer['GET /api/check?refresh=1'] = () => new Promise((done) => { answer = done; });
  openComponents();
  await settle();
  await click(button('重新检查'));
  assert.deepEqual([text('.task-head b'), boxes(), isOff(button('重新检查'))], ['正在检查', [], true]);
  answer(check(NO_IMAGE));
  await settle();
  assert.equal(boxes()[0][1], '暂时无法开机');
  server.refuse['GET /api/check?refresh=1'] = { status: 500, message: '探测失败', advice: '稍后重试' };
  await runCheck(true);
  await settle();
  assert.deepEqual(boxes()[0], ['err', '无法完成检查', '探测失败\n稍后重试']);
});

// ---- the files for Android 14 instances
test('the files of the Play Store and KernelSU: with an Android 14 instance only, and where this root offers them', async () => {
  openComponents();
  await settle();
  assert.equal(row('KernelSU'), undefined);
  await show(next(0), inst(1));
  updatePane();
  await settle();
  const buttons = (name) => all('button', row(name)).map((b) => bare(b.textContent));
  assert.deepEqual([buttons('Play 商店'), buttons('KernelSU')], [['选择文件…'], ['选择文件…', '下载']], 'Windows does not offer the store any more');
  S.components = { ...FILES, kernelsu: { ...FILES.kernelsu, download_available: false } };
  updatePane();
  assert.equal(row('KernelSU'), undefined);
  S.components = { ...FILES, kernelsu: { ...FILES.kernelsu, ready: true, version: '3.3.1', lkm_verification: 'trusted' } };
  updatePane();
  assert.deepEqual([buttons('KernelSU'), text('.line-value', row('KernelSU'))], [[], '3.3.1']);
  assert.match(host.textContent, /未与正式发布的版本核对/);
  delete S.list.engines; // a host with Android 14 instances only
  S.list.instances = [];
  updatePane();
  assert.deepEqual(buttons('Play 商店'), ['选择文件…', '下载']);
});

test('KernelSU opened from an instance goes to its row, as soon as it is known', async () => {
  await show(inst(0));
  let answer;
  server.answer['GET /api/components'] = () => new Promise((done) => { answer = done; });
  openComponents('ksu');
  await settle();
  assert.equal(row('KernelSU'), undefined);
  answer(FILES);
  await settle();
  assert.equal(p.focused().textContent, '选择文件…');
  assert.equal(p.focused().closest('.line') === row('KernelSU'), true);
  await click(button('下载', row('KernelSU')));
  assert.equal(posts()[0][0], '/api/components/fetch-ksu');
  await task('j2', 'ksu-import', -1, 'running');
  assert.equal(text('.file-row .task-head b'), '导入 KernelSU 组件');
  assert.deepEqual(all('.file-row .btn').map(isOff), [true, true, true], 'one at a time');
});

const file = (name, size = 3) => new File(['x'.repeat(size)], name);
test('files of the user are sent one part each; what the server would refuse is stopped before', async () => {
  server.answer['POST /api/components/import-playstore'] = { id: 'j3', kind: 'playstore-import', index: -1, state: 'running' };
  await importPlayStore([file('x86_64-34_r14.zip'), file('Phonesky.apk')]);
  const [, , body] = server.sent.find(([m]) => m === 'POST');
  assert.deepEqual(body.getAll('file').map((f) => f.name), ['x86_64-34_r14.zip', 'Phonesky.apk']);
  assert.ok(S.watch.has('j3'));
  await assert.rejects(importPlayStore([file('Phonesky.apk')]), /正在下载或导入组件/);
  S.jobs.clear();
  await assert.rejects(importPlayStore(Array.from({ length: 9 }, (_, k) => file(`f${k}.apk`))), /一次最多选择 8 个文件/);
  await assert.rejects(importPlayStore([file('Phonesky.apk'), file('empty.apk', 0)]), /「empty\.apk」是空文件/);
  assert.equal(posts().length, 1);
});

test('files on their way, or refused before there is a task: still said when the page is opened again', async () => {
  await show(next(0), inst(1));
  let refuse;
  server.answer['POST /api/components/import-playstore'] = () => new Promise((_, no) => { refuse = no; });
  const visit = async () => { openManagerSettings(); openComponents(); await settle(); };
  const lines = () => all('.file-row').map((x) => text('.task-head b', x) || one('.notice', x)?.textContent);
  await visit();
  const input = host.querySelectorAll('input').find((x) => x.getAttribute('type') === 'file');
  input.files = [file('x86_64-34_r14.zip')];
  fire(input, 'change');
  await visit();
  assert.deepEqual(lines(), ['正在传输 1 个文件（3 B）', undefined], 'in its own row only');
  openManagerSettings();
  refuse(new Error('磁盘已满'));
  await settle();
  await visit();
  assert.deepEqual([!!lines()[0], lines()[1]], [true, undefined]);
  await click(button('关闭', all('.file-row')[0]));
  await visit();
  assert.deepEqual(lines(), [undefined, undefined]);
});

// ---- what the 0.51 preview left
const junk = (...ids) => ({ blocked: false, instances: [], items: ids.map((id) => ({ id, bytes: 2 ** 30 })), bytes: ids.length * 2 ** 30 });
test('old files: listed with their size, deleted after the question, and only what it was about', async () => {
  server.answer['GET /api/components/legacy'] = junk('play-store');
  openComponents();
  await settle();
  assert.deepEqual([names('.line').includes('早期预览版的 Play 商店文件'), /可释放 1 GB/.test(host.textContent)], [true, true]);
  await click(button('清理'));
  assert.deepEqual([text('.ask p'), posts()], ['将删除早期预览版的 Play 商店文件，且无法恢复', []]);
  key(host, 'Escape');
  await settle();
  assert.deepEqual([one('.ask'), paneAt().kind], [null, 'comp'], 'Escape takes the question back first');
  await click(button('清理'));
  server.answer['GET /api/components/legacy'] = junk('system-image', 'play-store'); // more turns up meanwhile
  server.answer['POST /api/components/prune-legacy'] = { removed: [{}], removed_bytes: 2 ** 30 };
  await click(all('.ask .btn')[1]);
  assert.deepEqual([posts(), said()], [[['/api/components/prune-legacy', { ids: ['play-store'] }]], '已清理，释放 1 GB']);
  assert.ok(names('.line').includes('早期预览版的系统镜像和 Play 商店文件'), 'and the list is a new one');
});

test('old files: an error in the middle says so and starts over with a new list; nothing left claims nothing', async () => {
  server.answer['GET /api/components/legacy'] = junk('system-image', 'play-store');
  openComponents();
  await settle();
  await click(button('清理'));
  server.answer['GET /api/components/legacy'] = junk('play-store');
  server.refuse['POST /api/components/prune-legacy'] = { status: 500, message: '路径已变化', advice: '请检查', details: { removed_components: 'system-image', failed_component: 'play-store' } };
  await click(all('.ask .btn')[1]);
  assert.deepEqual(boxes().at(-1), ['err', '部分文件未能清理', '路径已变化\n请检查']);
  server.refuse = {};
  server.answer['GET /api/components/legacy'] = junk();
  server.answer['POST /api/components/prune-legacy'] = { removed: [], removed_bytes: 0 };
  await click(button('清理'));
  await click(all('.ask .btn')[1]);
  assert.deepEqual([posts().at(-1)[1], said(), groups().includes('可清理的文件')], [{ ids: ['play-store'] }, '', false]);
});

// ---- 许可协议
test('nothing can be agreed to before the text is there; what is sent is the hash of that text and its source', async () => {
  let answer;
  server.answer['GET /api/components/license?source=auto'] = () => new Promise((done) => { answer = done; });
  openComponentFetch({ type: 'click' });
  await settle();
  const agree = button('同意并下载');
  assert.deepEqual([text('h2'), agree.disabled, text('.task-line'), one('.lic')], ['许可协议', true, '正在获取许可协议', null]);
  fire(agree, 'click');
  answer(LICENSE);
  await settle();
  assert.deepEqual([agree.disabled, text('.lic'), text('.lic-from'), text('.pane-foot span')], [false, 'TERMS', '来自「mock」', '2.2 GB']);
  assert.deepEqual(fetched(), []);
  agree.focus();
  await click(agree);
  assert.equal(p.focused() === host, true, 'the focus stays in the panel, though the button that led here is gone');
  assert.deepEqual(server.sent.filter(([m]) => m === 'PUT').map((x) => x.slice(1)), [['/api/components/source', { source: 'auto', mirror_urls: [] }]]);
  assert.deepEqual(fetched(), [{ accept_license: true, source: 'auto', mirror_urls: [], license_sha256: 'ab'.repeat(32), engine: 'next' }]);
  assert.deepEqual(paneAt(), { kind: 'comp', id: null, page: '' }, '组件 shows how far it is');
});

// ---- the runtimes of 补帧
const withFrames = (ready = {}) => ({ ...FILES, frame_generation: { supported: true, runtimes: [['fsr', 'AMD FSR'], ['dlss', 'NVIDIA DLSS']].map(([id, name]) => ({ id, name, version: '1.2', ready: !!ready[id], download_bytes: 35 * 2 ** 20, license_url: 'https://example.com/' })) } });
const openFrames = async (ready) => { server.answer['GET /api/components'] = withFrames(ready); openComponents(); await settle(); };

test('a runtime of 补帧 is downloaded only after its own terms were on the page', async () => {
  let answer;
  server.answer['GET /api/components/framegen-license?id=dlss'] = () => new Promise((done) => { answer = done; });
  await openFrames();
  await click(button('下载', row('NVIDIA DLSS')));
  assert.deepEqual([text('h2'), button('同意并下载').disabled, one('.lic'), one('.choice')], ['许可协议', true, null, null], 'no source to choose');
  fire(button('同意并下载'), 'click');
  answer({ license: 'NVIDIA TERMS', license_sha256: 'cd'.repeat(32) });
  await settle();
  assert.deepEqual([text('.lic'), text('.lic-from'), button('同意并下载').disabled], ['NVIDIA TERMS', '来自「NVIDIA DLSS」', false]);
  const asked = () => posts().filter(([path]) => path === '/api/components/fetch-framegen').map(([, body]) => body);
  assert.deepEqual(asked(), []);
  await click(button('同意并下载'));
  assert.deepEqual(asked(), [{ id: 'dlss', accept_license: true, license_sha256: 'cd'.repeat(32) }]);
  assert.deepEqual(paneAt(), { kind: 'comp', id: null, page: '' });
  await task('j1', 'framegen-fetch', -1, 'running', { target: 'dlss' });
  assert.equal(all('.task-line').length, 1);
  await task('j1', 'framegen-fetch', -1, 'failed', { target: 'dlss', error: { code: 'components_unavailable', message: '下载失败', advice: '' } });
  assert.equal(boxes().filter(([, title]) => title === T.strip.getBad).length, 1, 'only at the one it was for');
});

test('not agreeing downloads nothing; terms that cannot be read can be asked for again', async () => {
  server.refuse['GET /api/components/framegen-license?id=fsr'] = { status: 502, message: '无法访问', advice: '' };
  await openFrames();
  await click(button('下载', row('AMD FSR')));
  assert.deepEqual([boxes().map(([, title]) => title), button('同意并下载').disabled], [['无法获取许可协议'], true]);
  delete server.refuse['GET /api/components/framegen-license?id=fsr'];
  server.answer['GET /api/components/framegen-license?id=fsr'] = { license: 'AMD', license_sha256: 'ef' };
  await click(button('重试'));
  assert.equal(text('.lic'), 'AMD');
  await click(button('不同意'));
  assert.deepEqual([posts(), paneAt().page], [[], '']);
});

test('a downloaded runtime can be removed, after a question; a window that uses it is said', async () => {
  await openFrames({ dlss: true });
  assert.equal(button('下载', row('NVIDIA DLSS')), undefined);
  await click(button('卸载', row('NVIDIA DLSS')));
  assert.deepEqual([text('.ask p') || text('.ask span'), posts()], [T.comp.framesDrop('NVIDIA DLSS'), []]);
  await click(all('.ask .btn')[0]);
  assert.deepEqual([one('.ask'), posts()], [null, []]);
  server.refuse['POST /api/components/remove-framegen'] = { status: 409, message: 'NVIDIA DLSS 正在使用，无法卸载', advice: '请关闭使用它的模拟器窗口，然后重试' };
  await click(button('卸载', row('NVIDIA DLSS')));
  await click(all('.ask .btn')[1]);
  assert.match(boxes().at(-1)[2], /正在使用/);
  delete server.refuse['POST /api/components/remove-framegen'];
  server.answer['GET /api/components'] = withFrames();
  await click(button('卸载', row('NVIDIA DLSS')));
  await click(all('.ask .btn')[1]);
  assert.deepEqual([posts().at(-1), !!button('下载', row('NVIDIA DLSS')), said()], [['/api/components/remove-framegen', { id: 'dlss' }], true, '已卸载 NVIDIA DLSS']);
});

test('another source: its own text; the button is off until that one is there, and a late answer of the first is not taken', async () => {
  const waiting = {};
  for (const source of ['auto', 'tencent']) server.answer['GET /api/components/license?source=' + source] = () => new Promise((done) => { waiting[source] = done; });
  openComponentFetch({ pick: true });
  await settle();
  const list = one('.choice');
  assert.equal(p.focused() === list, true);
  list.value = 'tencent';
  fire(list, 'change');
  await settle();
  assert.equal(text('.task-line'), '正在从「腾讯」获取许可协议');
  waiting.auto(LICENSE);
  await settle();
  assert.deepEqual([one('.lic'), button('同意并下载').disabled], [null, true]);
  waiting.tencent({ ...LICENSE, license: 'OTHER', license_sha256: 'cd' });
  await settle();
  assert.equal(text('.lic'), 'OTHER');
  await click(button('同意并下载'));
  assert.deepEqual([fetched()[0].source, fetched()[0].license_sha256], ['tencent', 'cd']);
});

test('an address of the user: asked for first, several are tried in order, and changed again the old text does not count', async () => {
  server.answer['GET /api/components/source'] = { source: 'custom', mirror_urls: [] };
  server.answer['GET /api/components/license?source=custom&mirror_urls=https%3A%2F%2Fa%2F&mirror_urls=https%3A%2F%2Fb%2F'] = LICENSE;
  openComponentFetch();
  await settle();
  assert.deepEqual([text('.lic-wait'), button('同意并下载').disabled, licenses()], ['输入下载地址后，此处将显示许可协议', true, []]);
  const url = one('.own-source .input');
  await type(url, 'https://a/, https://b/');
  key(url, 'Enter');
  await settle();
  assert.equal(button('同意并下载').disabled, false);
  url.value = 'https://c/'; // not left yet, so not read yet
  server.refuse['GET /api/components/license?source=custom&mirror_urls=https%3A%2F%2Fc%2F'] = { status: 502, message: '无法访问', advice: '' };
  await click(button('同意并下载'));
  assert.deepEqual([fetched(), boxes(), button('同意并下载').disabled], [[], [['err', '无法获取许可协议', '无法访问\n请更换下载源，或稍后重试']], true]);
  delete server.refuse['GET /api/components/license?source=custom&mirror_urls=https%3A%2F%2Fc%2F'];
  server.answer['GET /api/components/license?source=custom&mirror_urls=https%3A%2F%2Fc%2F'] = { license: 'x' };
  await click(button('重试'));
  assert.equal(button('同意并下载').disabled, true, 'a text without its hash cannot be agreed to');
});

test('不同意 downloads nothing; a refused download stays here and says why', async () => {
  S.check = check(NO_IMAGE);
  openComponents();
  await settle();
  await click(button('下载组件'));
  await click(button('不同意'));
  assert.deepEqual([paneAt().page, fetched(), server.sent.some(([m]) => m === 'PUT')], ['', [], false]);
  openComponentFetch({ engine: 'next' });
  await settle();
  server.refuse['POST /api/components/fetch'] = { status: 400, message: '协议已变化', advice: '请重新阅读' };
  await click(button('同意并下载'));
  assert.deepEqual([paneAt().page, boxes(), button('同意并下载').disabled], ['lic', [['err', '无法开始下载', '协议已变化\n请重新阅读']], false]);
  await task('j4', 'playstore-import', -1, 'running');
  await click(button('同意并下载'));
  assert.equal(boxes()[0][2], T.comp.wait);
});

test('which files: the new engine\'s, never the store\'s; a host without it has the Android 14 ones and the store if wanted', async () => {
  openComponentFetch({ engine: 'classic' });
  await settle();
  assert.equal(paneAt(), null, 'Windows does not offer Android 14 any more');
  openComponentFetch({ engine: 'next', playStore: true });
  await settle();
  await click(button('同意并下载'));
  assert.equal('play_store' in fetched()[0], false);
  S.jobs.clear();
  delete S.list.engines;
  openComponentFetch({ playStore: true });
  await settle();
  assert.deepEqual([text('.pane-foot span'), one('.switch').getAttribute('aria-checked')], ['1.5 GB', 'true']);
  await click(button('同意并下载'));
  assert.deepEqual([fetched()[1].play_store, 'engine' in fetched()[1]], [true, false]);
  S.jobs.clear();
  openComponentFetch();
  await settle();
  await click(button('同意并下载'));
  assert.equal('play_store' in fetched()[2], false);
});

test('while it is downloaded there is no second license', async () => {
  await task('j5', 'components', -1, 'running');
  openComponentFetch();
  await settle();
  assert.deepEqual([paneAt().page, text('.task-head b')], ['', '下载组件']);
});

// ---- 问题反馈: 导出日志
test('the logs: which instances, sent, how far, and where the file is', async () => {
  await show(next(0, { ...ON, title: '主号' }), next(1, { title: '' }), next(2));
  server.answer['GET /api/diag/recent-instances'] = { instances: [2] };
  openFeedback();
  await settle();
  assert.deepEqual([text('.line-value', row('包含的实例')), under('包含的实例').hidden], ['2 台', true]);
  await click(row('包含的实例'));
  const ticks = () => all('.is-pick').map((x) => [text('.line-name', x), x.getAttribute('aria-checked')]);
  assert.deepEqual(ticks(), [['主号', 'true'], ['emu-1', 'false'], ['实例 2', 'true']]);
  await click(all('.is-pick')[1]);
  assert.equal(text('.line-value', row('包含的实例')), '全部');
  await click(all('.is-pick')[0]);
  await click(all('.is-pick')[2]);
  await click(all('.is-pick')[1]);
  assert.equal(text('.line-value', row('包含的实例')), '不包含实例');
  await click(all('.is-pick')[1]);
  await click(button('导出日志'));
  assert.deepEqual(posts(), [['/api/diag/collect', { instances: [1] }]]);
  S.jobs.clear();
  await task('j6', 'collect-info', -1, 'running', { progress: { step: 'collect', message: 'x', done: 0, total: 0 } });
  assert.deepEqual([button('导出日志'), text('.task-head b'), text('.task-line')], [undefined, '导出日志', '收集日志']);
  // away and back: it is still there, and so is the choice
  openManagerSettings();
  openFeedback();
  await settle();
  assert.deepEqual([text('.task-head b'), text('.line-value', row('包含的实例'))], ['导出日志', '1 台']);
  await task('j6', 'collect-info', -1, 'done', { result: { zip_path: 'C:\\d\\a.zip', zip_bytes: 18 * 2 ** 20, zip_size: '18 MB', privacy_note: '不要公开：crash', problems: ['a', 'b'], mas_found: false } });
  assert.deepEqual([boxes()[0].slice(0, 2), acts()], [['ok', '日志已导出（18 MB）'], ['打开文件夹']]);
  await click(row('文件内容和隐私说明'));
  assert.match(under('文件内容和隐私说明').textContent, /C:\\d\\a\.zip不要公开：crash有 2 项未能收集.*AUTO-MAS/);
  await click(button('打开文件夹'));
  assert.deepEqual(posts().at(-1), ['/api/open', { what: 'collect-info', job: 'j6' }]);
  assert.ok(button('重新导出'));
  await click(row('包含的实例')); // as it was, for the tests below
  for (const box of [0, 1, 2]) if ((all('.is-pick')[box].getAttribute('aria-checked') === 'true') !== [true, false, true][box]) await click(all('.is-pick')[box]);
});

test('a choice is about that instance: a new one with its number is in the package like any other', async () => {
  await show(next(0, ON), next(3, ON));
  const count = async () => { openFeedback(); await settle(); return text('.line-value', row('包含的实例')); };
  const changed = async (...left) => { await show(...left); notify(); await settle(); };
  await count();
  await click(row('包含的实例'));
  await click(all('.is-pick')[1]);
  closePane();
  assert.equal(await count(), '1 台', 'kept while it is there');
  closePane();
  await changed(next(0, ON));
  await changed(next(0, ON), next(3, ON));
  assert.equal(await count(), '全部');
  // with the page open all the time
  await changed(next(0, ON));
  await changed(next(0, ON), next(3));
  assert.equal(text('.line-value', row('包含的实例')), '1 台', 'the new one does not run');
});

test('a file that is too large for GitHub, and an export that failed', async () => {
  openFeedback();
  for (const [bytes, tone] of [[25 * 2 ** 20, 'ok'], [31 * 2 ** 20, 'warn']]) {
    await task('j7', 'collect-info', -1, 'done', { result: { zip_path: 'a', zip_bytes: bytes } });
    assert.equal(boxes()[0][0], tone);
  }
  assert.match(boxes()[0][2], /超过 GitHub 附件 25 MB 的上限/);
  for (const [folder, said] of [[undefined, /^已保存到桌面，/], ['/home/bob', /^已保存到「\/home\/bob」，/]]) {
    await task('j7', 'collect-info', -1, 'done', { result: { zip_path: '/home/bob/a.zip', folder, zip_bytes: 1 } });
    assert.match(boxes()[0][2], said);
  }
  await task('j7', 'collect-info', -1, 'failed', { error: { message: '无法写入桌面' } });
  assert.deepEqual([boxes()[0].slice(0, 2), acts()[0]], [['err', '导出失败'], '重试']);
  assert.match(boxes()[0][2], /^无法写入桌面\n/);
  await task('j7', 'collect-info', -1, 'canceled');
  assert.deepEqual([boxes(), !!button('导出日志')], [[], true]);
});

test('完整系统报告: only where the host has it and with a running instance in the package', async () => {
  openFeedback();
  await settle();
  await click(row('包含的实例'));
  const flag = () => all('.switch')[0];
  const note = () => text('small', row('完整系统报告'));
  assert.deepEqual([isOff(flag()), note()], [false, '文件更大，并包含更多隐私信息']);
  await click(flag());
  assert.equal(flag().getAttribute('aria-checked'), 'true');
  await click(all('.is-pick')[0]);
  assert.deepEqual([isOff(flag()), flag().getAttribute('aria-checked'), note()], [true, 'false', '包含至少 1 台运行中的实例后才能开启']);
  await click(button('导出日志'));
  assert.deepEqual(posts().at(-1)[1], { instances: [] });
  S.jobs.clear();
  await click(all('.is-pick')[0]);
  await click(button('导出日志'));
  assert.deepEqual(posts().at(-1)[1], { instances: [0], bug_report: true });
  S.jobs.clear();
  await p.change(0, p.OFF);
  assert.equal(note(), '至少 1 台实例运行中时才能开启');
  await p.change(0, ON);
  for (const info of [{}, null]) {
    S.info = info;
    updatePane();
    assert.equal(row('完整系统报告'), undefined);
    await click(button('导出日志'));
    assert.equal('bug_report' in posts().at(-1)[1], false, 'an old choice does not get past the host');
    S.jobs.clear();
  }
  S.info = { bug_report_supported: true };
  updatePane();
  await click(flag());
});

test('复制配置信息 copies, and shows what was copied', async () => {
  server.answer['GET /api/diag/report-config'] = { text: 'root=X' };
  const nav = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
  const copied = [];
  Object.defineProperty(globalThis, 'navigator', { configurable: true, value: { clipboard: { writeText: async (x) => { copied.push(x); } } } });
  openFeedback();
  await settle();
  assert.equal(all('pre').length, 0);
  await click(row('复制配置信息'));
  assert.deepEqual([copied, said(), text('pre')], [['root=X'], '已复制', 'root=X']);
  if (nav) Object.defineProperty(globalThis, 'navigator', nav);
});

// ---- 问题反馈: 操作记录
const MEM = { code: 'insufficient_memory', message: '实例 0 启动失败', advice: '调小内存' };
const recs = () => all('.rec');
const rec = (title) => recs().find((x) => text('.rec-name b', x) === title);
const marked = () => all('.rec.is-target').map((x) => text('.rec-name b', x));
const unseen = () => unseenProblems().map((x) => x.job || 'inst ' + x.inst);

test('a click on 问题反馈 lands on the newest failure, with why and what to do; all that is listed is seen then', async () => {
  await show(next(0, { title: '主号' }), next(1));
  await task('j11', 'stop', 1, 'failed', { error: { message: '关机超时', advice: '重试' } });
  await task('j12', 'start', 0, 'failed', { error: { ...MEM, output: 'raw line 1\nraw line 2' } });
  await task('j13', 'clone', 1, 'done');
  assert.deepEqual(unseen(), ['j12', 'j11']);
  openFeedback();
  await settle();
  assert.deepEqual([marked(), p.focused() === rec('主号：开机')], [['主号：开机'], true]);
  const box = one('.notice', rec('主号：开机'));
  const details = rec('主号：开机').querySelector('.under');
  assert.equal(details.hidden, true);
  assert.match(details.textContent, /raw line 1\nraw line 2/);
  assert.doesNotMatch(box.textContent, /raw line/);
  assert.deepEqual([text('b', box), all('span', box)[0].textContent], ['电脑可用内存不足，此实例无法开机', '请关闭其他程序后重新开机，或在此实例的设置中减少内存']);
  assert.deepEqual(acts(rec('主号：开机')), ['重新开机', '减少内存']);
  assert.deepEqual(unseen(), []);
  await click(button('重新开机'));
  assert.equal(posts()[0][0], '/api/instances/0/start');
  await drop([...S.jobs.keys()].find((id) => !/^j1[123]$/.test(id)));
  await click(button('减少内存'));
  assert.deepEqual([paneAt().kind, paneAt().id, p.focused().getAttribute('aria-label')], ['inst', 0, '内存']);
});

test('opened for one record only that one is seen; at its row, one mark at a time', async () => {
  await show(next(0, { title: '主号' }), next(6, { title: '命令行', status: 'create_failed', creation_error: '开机超时', creation_log: 'X:\\a.log' }));
  await task('j21', 'start', 0, 'failed', { error: { message: '无法启动' } });
  await task('j22', 'stop', 0, 'done');
  assert.deepEqual(unseen(), ['j21', 'inst 6']);
  openActivity(null, 6);
  await settle();
  assert.deepEqual([marked(), p.focused() === recs()[0], unseen()], [['命令行：新建'], true, ['j21']]);
  assert.match(rec('命令行：新建').querySelector('.under').textContent, /开机超时\n日志：X:\\a\.log/);
  updatePane(); // whatever comes later
  assert.deepEqual(unseen(), ['j21']);
  openActivity('j21', 6);
  await settle();
  assert.deepEqual([marked(), unseen()], [['主号：开机'], []]);
  openActivity('j99', 6);
  assert.deepEqual(marked(), ['命令行：新建']);
  openActivity('j99');
  assert.deepEqual([marked(), p.focused().textContent], [[], '操作记录']);
});

test('asked for no record it is like 问题反馈: all are seen', async () => {
  await task('j31', 'install', 0, 'failed', { error: { message: 'x' } });
  await task('j32', 'stop', 0, 'failed', { error: { message: 'y' } });
  openActivity();
  await settle();
  assert.deepEqual(unseen(), []);
});

test('what was seen is kept by the back end, the newest 200; more failures than are listed at once do not come back', async () => {
  let kept = Array.from({ length: 200 }, (_, k) => 'job:old' + k + '@');
  server.answer['GET /api/page-state'] = () => ({ seen: [...kept] });
  server.answer['PUT /api/page-state'] = ({ see = [], unsee = [] }) => { kept = [...kept.filter((x) => ![...see, ...unsee].includes(x)), ...see].slice(-200); return {}; };
  await loadPageState(() => {});
  for (let n = 101; n <= 205; n++) S.jobs.set('k' + n, { id: 'k' + n, kind: 'start', index: 0, state: 'failed', created_at: at(n), error: MEM });
  assert.deepEqual([problems().length, unseen().length], [100, 100]);
  openFeedback();
  await settle();
  assert.deepEqual([unseen(), kept.length, kept.at(-1), kept.includes('job:k106@' + at(106)), kept.includes('job:old0@')], [[], 200, 'job:k205@' + at(205), true, false]);
  // the ids start over with the manager: the same id of another time is another task
  S.jobs.clear();
  await task('k205', 'start', 0, 'failed', { created_at: at(300), error: MEM });
  assert.deepEqual(unseen(), ['k205']);
});

test('what fails while the page is open is listed and not seen, until 知道了, 查看详情 or the page opened again', async () => {
  await task('j35', 'stop', 0, 'failed', { error: { message: 'x' } });
  await task('j36', 'start', 1, 'running');
  openFeedback();
  await settle();
  assert.deepEqual(unseen(), []);
  await task('j36', 'start', 1, 'failed', { error: MEM });
  await task('j37', 'install', 0, 'failed', { error: { message: 'y' } });
  await task('j38', 'clone', 0, 'failed', { error: { message: 'z' } });
  updatePane();
  assert.deepEqual([recs().length, unseen()], [4, ['j38', 'j37', 'j36']]);
  collect({}).find((x) => x.key.startsWith('job:j38')).got.run(); // 知道了
  assert.deepEqual(unseen(), ['j37', 'j36']);
  openActivity('j37'); // 查看详情, with the page open
  await settle();
  assert.deepEqual(unseen(), ['j36']);
  closePane();
  openFeedback();
  await settle();
  assert.deepEqual(unseen(), []);
  // opened for one record: the same
  openActivity('j35');
  await task('j39', 'install', 1, 'failed', { error: { message: 'w' } });
  assert.deepEqual(unseen(), ['j39']);
});

test('nothing went wrong: at the top, and nothing yet says so', async () => {
  openFeedback();
  await settle();
  assert.deepEqual([marked(), /暂无记录/.test(host.textContent)], [[], true]);
  await task('j41', 'start', 0, 'canceled', { error: { code: 'canceled', message: '已停止等待' } });
  assert.deepEqual([problems(), text('small', recs()[0]), all('.notice').length], [[], '已取消', 0]);
});

test('done: how long, what came of it, and what to know without unfolding', async () => {
  await show(next(0, { title: '主号' }));
  openFeedback();
  await task('j51', 'start', 0, 'done', { result: { launched: true, total_seconds: 24.83, boot_seconds: 16.1, warnings: ['设置甲'] }, warnings: ['设置甲', '设置乙'] });
  await task('j52', 'disk-reclaim', 0, 'done', { result: { trim_confirmed: true, compact: { freed_bytes: 6.4 * 2 ** 30 } } });
  await task('j53', 'stop', 0, 'done', { result: { method: 'console_kill' }, finished_at: at(54) });
  S.logs = [{ time: at(51), level: 'info', msg: '等安卓开机', job_id: 'j51' }];
  updatePane();
  const [stop, tidy, start] = recs();
  assert.deepEqual([text('small', start), text('small', tidy), text('small', stop)], ['24.8 秒', '已释放 6.4 GB', '1 分钟']);
  assert.deepEqual(all('.rec-warns li', start).map((x) => x.textContent), ['设置甲', '设置乙'], 'each once');
  assert.match(text('.rec-warns', stop), /安卓系统未能正常关机，最近几秒的数据可能丢失/);
  const more = one('.rec-more', start);
  await click(more);
  assert.equal(more.getAttribute('aria-expanded'), 'true');
  assert.deepEqual(all('dl div', start).map((x) => x.textContent), ['启动安卓系统16.1 秒', '总耗时24.8 秒']);
  assert.match(text('.loglines', start), /等安卓开机/);
  assert.equal(all('.rec').some((x) => /mas_/.test(x.textContent)), false, 'never the name of the file');
});

test('under way: the step of the card and the status line, and ✕ does what 取消 there does', async () => {
  await show(next(0, { ...ON, status: 'starting', title: '主号' }), next(1));
  openFeedback();
  await task('j61', 'start', 0, 'running', { progress: { step: 'boot', message: '实例 0 等安卓开机', done: 420, total: 1000 } });
  await task('j62', 'disk-reclaim', 1, 'running', { progress: { step: 'reclaim_trim', done: 475, total: 1000 } });
  const boot = rec('主号：开机');
  assert.deepEqual([text('.task-line', boot), text('time', boot)], ['启动安卓系统42%', undefined]);
  assert.equal(text('.task-line', rec('实例 1：释放空间')), '回收空间35%', 'never further than the step');
  await click(button('取消开机'));
  assert.deepEqual(posts()[0], ['/api/instances/0/stop', { force: false }]);
  S.jobs.delete([...S.jobs.keys()].at(-1));
  updatePane();
  await click(one('.rec-more', boot));
  await click(button('停止等待'));
  assert.equal(posts().at(-1)[0], '/api/jobs/j61/cancel', 'the emulator goes on');
  await click(button('取消', rec('实例 1：释放空间')));
  assert.equal(posts().at(-1)[0], '/api/jobs/j62/cancel');
});

test('a creation that was not finished: 继续新建, or 删除 after a question in its place', async () => {
  await show(next(3, { title: '新的', status: 'create_failed' }));
  await task('j71', 'create', 3, 'failed', { error: { code: 'timeout', message: '开机超时（1200 秒）' } });
  openFeedback();
  await settle();
  assert.deepEqual([boxes(), acts()], [[['err', '首次开机时中断', '安卓系统未能在规定时间内启动。请继续新建；如果仍然失败，可以导出日志并反馈问题。']], ['继续新建', '删除']]);
  await click(button('删除'));
  assert.deepEqual([/将删除「新的」/.test(text('.ask p')), server.sent.some(([m]) => m === 'DELETE')], [true, false]);
  key(p.focused(), 'Escape');
  await settle();
  assert.deepEqual([one('.ask'), acts()], [null, ['继续新建', '删除']]);
  await click(button('继续新建'));
  assert.equal(posts()[0][0], '/api/instances/3/resume');
  S.jobs.clear();
  await task('j72', 'create', 3, 'canceled', { error: { message: '已取消' } });
  assert.deepEqual([boxes(), problems()], [[['idle', '已取消新建', '']], []]);
  await task('j73', 'resume', 3, 'failed', { error: MEM });
  assert.deepEqual([boxes()[0][1], acts()], ['电脑可用内存不足，首次开机时中断', ['继续新建', '删除']], 'the buttons are on the latest one only');
  await click(button('删除'));
  await click(all('.ask .btn')[1]);
  assert.deepEqual([server.sent.filter(([m]) => m === 'DELETE').map((x) => x[1]), S.list.instances.length], [['/api/instances/3?confirm=1'], 0]);
});

test('files missing at a start: the image can be downloaded, the engine itself cannot', async () => {
  openFeedback();
  for (const [missing, wanted, more] of [['system-image', true], ['emulator', false], ['emulator,system-image', false], ['system-image', false, { engine: undefined }]]) {
    await p.change(0, { ...p.OFF, engine: 'next', ...more });
    await task('j81', 'start', 0, 'failed', { error: { code: 'not_ready', message: 'x', details: { missing_components: missing } } });
    assert.equal(acts().includes('下载组件'), wanted, missing);
  }
  await p.change(0, { engine: 'next' });
  await task('j81', 'start', 0, 'failed', { error: { code: 'not_ready', message: 'x', details: { missing_components: 'system-image' } } });
  await click(button('下载组件'));
  assert.deepEqual([paneAt().kind, paneAt().page], ['comp', 'lic']);
});

test('an import: a line for every game, also of one that failed, with what a retry does', async () => {
  openFeedback();
  await task('j91', 'import-game', 0, 'failed', { error: { message: '已中断' }, result: [
    { package: 'a.game', name: '甲', apk_bytes: 2 ** 20, resource_bytes: 2 ** 30, skipped_dirs: ['files/locked'] },
    { package: 'b.game', incomplete: true, error: '磁盘错误', resources_done: ['files'], resources_left: ['obb'], retry: 'safe' },
    { package: 'c.game', apk_hash: 'mismatch', incomplete: true, retry: 'overwrite' }] });
  await click(one('.rec-more'));
  const [, a, b, c] = one('.say-text', recs()[0]).textContent.split('\n').slice(-4);
  assert.equal(a, '甲：已导入 1.0 GB，已跳过无法读取的文件夹：files/locked');
  assert.equal(b, 'b.game：导入失败：磁盘错误，已导入的数据：files，未导入的数据：obb，可以直接重试，已导入的安装包会保留');
  assert.match(c, /^c\.game：导入未完成，安装包与来源不一致，.*「覆盖已安装的游戏」/);
  assert.doesNotMatch(b, /覆盖/);
});

test('消息: appended while the page is open, cut at the front like the buffer', async () => {
  const line = (n) => ({ time: at(n), level: n % 2 ? 'info' : 'error', msg: 'm' + n, job_id: '' });
  S.logs = [line(1), line(2)];
  openFeedback();
  await settle();
  await click(row('消息'));
  const lines = () => all('.ll').map((x) => x.childNodes[1].textContent);
  assert.deepEqual([lines(), all('.ll.error').length], [['m1', 'm2'], 1]);
  const [first] = all('.ll');
  S.logs.push(line(3));
  updatePane();
  assert.deepEqual([lines(), all('.ll')[0] === first], [['m1', 'm2', 'm3'], true]);
  S.logs = S.logs.slice(1);
  updatePane();
  assert.deepEqual(lines(), ['m2', 'm3']);
});

// ---- 设置: 更新
const openSettings = async (view = {}) => {
  Object.assign(S.update, view);
  openManagerSettings();
  updatePane();
  await settle();
};
const NEWER = { checked: true, latest_version: 'v0.58.0', update_available: true, latest_size: 338 * 2 ** 20 };

test('设置 asks for an update once when it is opened, and has these groups', async () => {
  let answer;
  server.answer['POST /api/update/check'] = () => new Promise((done) => { answer = done; });
  openManagerSettings();
  await settle();
  assert.deepEqual([boxes(), all('.radios button').map(isOff)], [[['idle', '正在检查更新', '当前版本 0.57.0']], [true, true, true, true]]);
  answer({ ...S.update, checked: true });
  await settle();
  assert.deepEqual([boxes(), acts()], [[['ok', '已是最新版本', '0.57.0']], ['检查更新']]);
  assert.deepEqual(posts().filter(([path]) => path === '/api/update/check').length, 1);
  assert.deepEqual(groups(), ['更新', '颜色', '通用', '存储空间']);
  assert.match(host.textContent, /安装位置X:\\ModAVD/);
  assert.match(text('.about'), /^ModAVD 管理器 1\.2\.3GitHub 主页$/);
});

test('a new version: at once with nothing running, else after a question about the instances that run now', async () => {
  await show(next(0), next(1));
  await openSettings(NEWER);
  assert.deepEqual(boxes(), [['ok', '可更新到 0.58.0', '当前版本 0.57.0，更新包大小 338 MB']]);
  server.answer['POST /api/update/apply'] = { id: 'j100', kind: 'update', index: -1, state: 'running', created_at: at(1) };
  await click(button('更新'));
  assert.deepEqual(posts().at(-1), ['/api/update/apply', { confirmed: [] }]);
  await task('j100', 'update', -1, 'running', { progress: { step: 'downloading', done: 142 * 2 ** 20, total: 338 * 2 ** 20 } });
  assert.deepEqual([text('.task-head'), text('.task-line'), button('更新')], ['更新到 0.58.0', '下载142 / 338 MB42%', undefined]);
  await drop('j100');
  await show(next(0, ON), next(1, ON), next(2));
  updatePane();
  await click(button('更新'));
  assert.match(text('.ask p'), /需要将 2 台正在运行的实例关机/);
  await click(button('取消'));
  assert.equal(posts().filter(([path]) => path === '/api/update/apply').length, 1);
  await click(button('更新'));
  await p.change(2, ON); // started since: the user has not agreed to that one
  await click(button('关机并更新'));
  assert.deepEqual(posts().at(-1), ['/api/update/apply', { confirmed: [0, 1] }]);
});

test('cancel a full package download from Settings, History or the status line, then retry', async () => {
  await openSettings(NEWER);
  const notice = () => collect({ cancelJob: (id) => { canceled = id; } }).find((x) => x.key === 'jobj100');
  let canceled;
  await task('j100', 'update', -1, 'running', { progress: { step: 'downloading', done: 65536, total: 73 * 2 ** 20 } });
  assert.equal(text('.task-line'), '下载64 KB / 73 MB<1%');
  assert.equal(notice().progress.percent, '<1%');
  assert.equal(Number(one('.task-meter').getAttribute('aria-valuenow')), 65536 / (73 * 2 ** 20) * 100);
  await task('j100', 'update', -1, 'running', { progress: { step: 'downloading', done: 1, total: 100 } });
  assert.equal(notice().progress.percent, '1%');
  await task('j100', 'update', -1, 'running', { progress: { step: 'downloading', done: 72 * 2 ** 20, total: 73 * 2 ** 20 } });
  assert.equal(notice().progress.percent, '98%');
  const { onJob } = await import('../internal/ui/web/js/actions.js');
  const retry = { ...S.jobs.get('j100'), progress: { step: 'downloading', done: 2 ** 20, total: 73 * 2 ** 20 } };
  onJob(retry);
  assert.equal(notice().progress.percent, '98%', 'ignore an older snapshot');
  onJob(retry, true);
  assert.equal(notice().progress.percent, '1%', 'follow a retry on the stream');
  onJob({ ...retry, progress: { step: 'downloading', done: 0, total: 338 * 2 ** 20 } }, true);
  assert.equal(notice().progress.share, null, 'full download has its own scale');
  notice().acts[0].run();
  assert.equal(canceled, 'j100');
  await click(button('取消'));
  assert.equal(posts().at(-1)[0], '/api/jobs/j100/cancel');
  openActivity();
  await settle();
  await click(button('取消', recs()[0]));
  assert.equal(posts().filter(([path]) => path === '/api/jobs/j100/cancel').length, 2);
  for (const step of ['extracting', 'stopping', 'handoff']) {
    await task('j100', 'update', -1, 'running', { progress: { step } });
    assert.deepEqual([notice().acts.length, button('取消', recs()[0])], [0, undefined]);
  }
  await task('j100', 'update', -1, 'canceled', { error: { message: '已取消' }, warnings: ['准备重试'] });
  assert.equal(update.updateNow().warning, '');
  await openSettings(NEWER);
  assert.equal(boxes()[0][0], 'ok');
  assert.ok(button('更新'));
});

test('canceling an update takes effect immediately across views and rolls back on refusal', async () => {
  await openSettings(NEWER);
  const { cancelJob, onJob } = await import('../internal/ui/web/js/actions.js');
  const notice = () => collect({ cancelJob }).find((x) => x.key === 'jobj108');
  const path = 'POST /api/jobs/j108/cancel';
  await task('j108', 'update', -1, 'running', { progress: { step: 'downloading', done: 1, total: 10 } });
  const download = S.jobs.get('j108');
  server.refuse[path] = '稍后再试';
  await click(button('取消'));
  assert.ok(button('取消'));
  delete server.refuse[path];
  let reply;
  server.answer[path] = () => new Promise(resolve => { reply = resolve; });
  const cancel = notice().acts[0].run;
  await click(button('取消'));
  await cancel(); // a second click before the first request has returned
  assert.equal(posts().filter(([p]) => p === '/api/jobs/j108/cancel').length, 2, 'one refusal and one pending request');
  assert.equal(text('.task-line'), '正在取消');
  assert.equal(button('取消'), undefined);
  assert.deepEqual([notice().word, notice().acts.length], ['正在取消', 0]);
  openActivity();
  await settle();
  assert.equal(text('.task-line', recs()[0]), '正在取消');
  reply({ ...download, progress: { step: 'canceling' } });
  await settle();
  onJob(download, true);
  assert.deepEqual([notice().word, notice().acts.length], ['正在取消', 0]);
  onJob({ ...download, state: 'canceled' }, true);
  await settle();
  assert.equal(notice(), undefined);
});

test('an engine that lost files: what the update does, and no empty version', async () => {
  await openSettings({ ...NEWER, current_version: '', engine_damaged: true, message: '引擎文件不完整，安装 0.58.0 可以补齐' });
  assert.deepEqual(boxes(), [['ok', '可更新到 0.58.0', '引擎文件不完整，安装 0.58.0 可以补齐\n更新包大小 338 MB']]);
});

test('an unknown version alone does not turn the check result into a repair note', async () => {
  await openSettings({ ...NEWER, current_version: '', message: '有新版本 0.58.0' });
  assert.deepEqual(boxes(), [['ok', '可更新到 0.58.0', '更新包大小 338 MB']]);
});

test('an older source cannot repair the engine but a staged package still can', async () => {
  const message = '引擎文件不完整，更新源上还没有可以补齐的版本';
  await openSettings({ ...NEWER, current_version: '', engine_damaged: true, update_available: false, message });
  assert.deepEqual([boxes(), acts(), button('更新')], [[['warn', message, '']], ['检查更新'], undefined]);
  await openSettings({ prepared_update: true, prepared_version: 'v0.59.0', message: '引擎文件不完整，安装 0.59.0 可以补齐' });
  assert.deepEqual(boxes(), [['ok', '可更新到 0.59.0', '引擎文件不完整，安装 0.59.0 可以补齐']]);
  assert.ok(button('更新'));
});

test('a version that only GitHub has yet is mentioned, next to an update and without one', async () => {
  await openSettings({ ...NEWER, github_newer: 'v0.58.1' });
  assert.deepEqual(boxes(), [['ok', '可更新到 0.58.0', '当前版本 0.57.0，更新包大小 338 MB\nGitHub 已发布 0.58.1，Mirror 酱尚未同步']]);
  await openSettings({ latest_version: 'v0.57.0', update_available: false });
  assert.deepEqual([boxes(), acts()], [[['ok', '已是最新版本', '0.57.0\nGitHub 已发布 0.58.1，Mirror 酱尚未同步']], ['检查更新']]);
  S.update.github_newer = '';
});

test('the update did not go through: why, that nothing changed, and 重试', async () => {
  await show(next(0));
  await openSettings(NEWER);
  await task('j101', 'update', -1, 'failed', { error: { message: '文件大小不对', advice: '重试' } });
  assert.deepEqual([boxes(), acts()], [[['err', '更新失败', '文件大小不对\n重试\n当前仍为版本 0.57.0，实例数据不受影响']], ['重试']]);
  server.refuse['POST /api/update/apply'] = { status: 422, message: '没有 tools', advice: '' };
  await click(button('重试'));
  assert.match(boxes()[0][2], /^没有 tools/);
  server.refuse = {};
  await drop('j101');
  await update.checkUpdate();
  await settle();
  assert.equal(boxes()[0][1], '可更新到 0.58.0');
});

test('the source cannot be reached: what to try, by the source; a saved credential that is refused is named by the server', async () => {
  await openSettings({ error: { message: '超时', advice: '检查代理' } });
  assert.deepEqual([boxes()[0][1], acts()], ['无法连接更新源', ['重试']]);
  assert.match(boxes()[0][2], /指定更新代理.*公开下载无需 GitHub token/);
  await openSettings({ source: 'mirrorchyan' });
  assert.match(boxes()[0][2], /请检查网络连接和 CDK/);
  await openSettings({ source: 'github', github_token_set: true });
  assert.equal(boxes()[0][2], '超时\n检查代理');
  S.update.error = null;
});

test('the source cannot be reached, but the new version is here already: it can be installed', async () => {
  await show(next(0));
  await openSettings({ error: { message: '超时', advice: '' }, prepared_update: true, prepared_version: 'v0.58.0' });
  assert.deepEqual([boxes()[0][1], acts()], ['无法连接更新源', ['重试']]);
  await click(button('更新'));
  assert.deepEqual(posts().at(-1), ['/api/update/apply', { confirmed: [] }]);
});

test('the source is changed: what the one before has answered goes at once', async () => {
  await openSettings({ error: { message: '超时', advice: '' } });
  assert.equal(boxes()[0][1], '无法连接更新源');
  let answer;
  server.answer['POST /api/update/settings'] = (body) => ({ ...S.update, source: body.source });
  server.answer['POST /api/update/check'] = () => new Promise((done) => { answer = done; });
  await click(all('.radios button')[1]);
  assert.equal(boxes()[0][1], '正在检查更新');
  answer({ ...S.update, error: null, ...NEWER });
  await settle();
  assert.equal(boxes()[0][1], '可更新到 0.58.0');
});

test('another version has to come first: which one and how; it cannot be installed from here', async () => {
  await openSettings({ ...NEWER, updater_upgrade_required: true, required_updater: 'v0.57.5', advice: '请下载 0.57.5 版整包' });
  assert.deepEqual([boxes(), acts(), button('更新')], [[['warn', '需要先更新到 0.57.5', '完成后可以继续更新到 0.58.0\n请下载 0.57.5 版整包']], ['打开下载页面'], undefined]);
  await openSettings({ current_version: '', engine_damaged: true, prepared_update: true, prepared_version: 'v0.57.1' });
  assert.deepEqual([boxes()[0][1], acts(), button('更新')], ['需要先更新到 0.57.5', ['打开下载页面'], undefined]);
  const opened = [];
  const was = Element.prototype.click;
  Element.prototype.click = function () { opened.push(this.getAttribute('href')); };
  await click(button('打开下载页面'));
  Element.prototype.click = was;
  assert.deepEqual(opened, ['https://github.com/ModAVD/ModAVD/releases/tag/v0.57.5']);
});

test('a failed update: the raw error is folded under the words, also after the manager was reopened', async () => {
  const more = () => one('.notice-more');
  await openSettings({ last_update_failure: { code: 'internal', message: '更新中断', advice: '请再次运行更新', output: 'rename a b: Access is denied.' } });
  assert.deepEqual(boxes(), [['err', '更新失败', '更新中断\n请再次运行更新\n当前仍为版本 0.57.0，实例数据不受影响']]);
  assert.deepEqual([more().hidden, more().textContent], [false, '详细信息rename a b: Access is denied.']);
  await openSettings({ last_update_failure: { code: 'busy', message: '文件被占用', advice: '' } });
  assert.equal(more(), null, 'nothing to unfold');
  await openSettings({ last_update_failure: null, updatable: false, not_updatable_reason: '实例清单的内容无法识别', advice: '请先修复 mas-avd.json' });
  assert.match(boxes()[0][2], /实例清单的内容无法识别\n请先修复 mas-avd\.json$/);
});

test('a manager that cannot update itself says so, and has no button for it', async () => {
  await openSettings({ ...NEWER, can_install: false });
  assert.deepEqual([button('更新'), boxes()[0][2]], [undefined, '当前版本 0.57.0，更新包大小 338 MB\n此管理器不支持自动更新，请通过命令行更新']);
  await openSettings({ can_install: true, updatable: false, not_updatable_reason: '使用了 sdkRoot' });
  assert.match(boxes()[0][2], /使用了 sdkRoot$/);
  assert.equal(button('更新'), undefined);
});

test('the update source; a CDK or token is sent, never shown: only its end, until it is cleared', async () => {
  server.answer['POST /api/update/settings'] = (body) => {
    const v = { ...S.update };
    if (body.source) v.source = body.source;
    if ('cdk' in body) Object.assign(v, { cdk_set: !!body.cdk, cdk_tail: body.cdk.slice(-4) });
    if ('github_token' in body) Object.assign(v, { github_token_set: !!body.github_token, github_token_tail: body.github_token.slice(-4) });
    return v;
  };
  await openSettings();
  const saved = () => posts().filter(([path]) => path === '/api/update/settings').at(-1)[1];
  const checks = () => posts().filter(([path]) => path === '/api/update/check').length;
  const field = () => one('.field-row input[type="password"]');
  assert.deepEqual([field().getAttribute('type'), field().getAttribute('placeholder'), isOff(button('保存'))], ['password', 'GitHub token（公开下载可留空）', true]);
  await type(field(), 'half');
  await click(all('.radios button')[1]);
  assert.deepEqual([saved(), field().value, field().getAttribute('placeholder')], [{ source: 'mirrorchyan' }, '', 'CDK']);
  assert.equal(checks(), 2, 'the new source is asked at once');
  await type(field(), ' secret-cdk-7F2A ');
  await key(field(), 'Enter');
  assert.deepEqual([saved(), said(), field(), checks()], [{ cdk: 'secret-cdk-7F2A' }, '已保存', null, 3]);
  assert.deepEqual([text('.line-value', row('CDK')), host.textContent.includes('secret')], ['•••• 7F2A', false]);
  await click(button('清除'));
  assert.deepEqual([saved(), field().value, row('CDK'), checks()], [{ cdk: '' }, '', undefined, 4]);
  server.refuse['POST /api/update/settings'] = { status: 400, message: '兑换码格式不正确', advice: '' };
  await type(field(), 'bad key');
  await click(button('保存'));
  assert.deepEqual([text('.tip.is-bad'), field().value], ['兑换码格式不正确', 'bad key'], 'what was typed stays');
  assert.equal(checks(), 4, 'nothing was changed');
  server.refuse = {};
  await click(all('.radios button')[0]);
  assert.equal(one('.tip.is-bad'), null);
});

test('the update channel: previews come with a warning, and going back says that nothing is downgraded', async () => {
  server.answer['POST /api/update/settings'] = (body) => ({ ...S.update, channel: body.channel });
  await openSettings();
  const channel = () => all('.radios button').slice(2);
  const sent = () => posts().filter(([path]) => path === '/api/update/settings').map(([, body]) => body);
  const checks = () => posts().filter(([path]) => path === '/api/update/check').length;
  assert.deepEqual(channel().map((b) => b.textContent), ['正式版', '预览版']);
  assert.equal(host.textContent.includes('预览版会早于正式版发布'), false);
  await click(channel()[1]);
  assert.deepEqual([sent(), checks()], [[{ channel: 'beta' }], 2], 'the channel is asked at once');
  assert.equal(host.textContent.includes('预览版会早于正式版发布'), true);
  update.onUpdate({ ...S.update, current_version: 'v0.58.0-beta.2' });
  await click(channel()[0]);
  assert.deepEqual(sent().at(-1), { channel: 'stable' });
  assert.equal(host.textContent.includes('当前仍为预览版 0.58.0-beta.2'), true);
  server.refuse['POST /api/update/settings'] = { status: 503, message: '实例清单正在使用', advice: '请稍后再试' };
  await click(channel()[1]);
  assert.equal(text('.tip.is-bad'), '实例清单正在使用\n请稍后再试');
  server.refuse = {};
});

const proxyField = () => one('input[aria-label="更新代理"]');
const mirrorField = () => one('input', under('GitHub 下载镜像'));
const settingsWrites = () => posts().filter(([path]) => path === '/api/update/settings').map(([, body]) => body);
const checkCount = () => posts().filter(([path]) => path === '/api/update/check').length;

test('the proxy draft survives an initial check, broadcasts and a slow save, with no implicit or duplicate writes', async () => {
  let checked, saved;
  server.answer['POST /api/update/check'] = () => new Promise((done) => { checked = done; });
  server.answer['POST /api/update/settings'] = () => new Promise((done) => { saved = done; });
  await openSettings();
  assert.equal(proxyField(), null);
  await click(row('更新代理'));
  const field = proxyField();
  assert.equal(field.getAttribute('placeholder'), '127.0.0.1:7890');
  assert.equal(text('.line-value', row('更新代理')), '自动');
  await type(field, ' 127.0.0.1:7890 ');
  assert.ok(host.textContent.includes(T.upd.addressWait));
  assert.equal(isOff(button('保存代理')), true);
  await key(field, 'Enter');
  await click(button('保存代理'));
  assert.deepEqual(settingsWrites(), []);
  server.answer['POST /api/update/check'] = () => ({ ...S.update, checked: true });
  checked({ ...S.update, checked: true });
  await settle();
  update.onUpdate({ ...S.update, proxy_set: true });
  updatePane();
  assert.equal(proxyField(), field);
  assert.equal(field.value, ' 127.0.0.1:7890 ');
  await key(field, 'Enter', { isComposing: true });
  assert.deepEqual(settingsWrites(), []);
  await key(field, 'Enter');
  await click(button('保存代理'));
  await click(button('恢复自动'));
  assert.deepEqual(settingsWrites(), [{ proxy: '127.0.0.1:7890' }]);
  await type(field, 'socks5://127.0.0.1:1080');
  saved({ ...S.update, proxy_set: true });
  await settle();
  assert.equal(field.value, 'socks5://127.0.0.1:1080');
  assert.equal(checkCount(), 2);
});

test('an update proxy is retried, saved separately and cleared only by the explicit reset button', async () => {
  server.answer['POST /api/update/settings'] = ({ proxy }) => ({ ...S.update, proxy_set: !!proxy });
  await openSettings();
  await click(row('更新代理'));
  const field = proxyField();
  assert.match(host.textContent, /HTTP.*HTTPS.*SOCKS5/);
  server.refuse['POST /api/update/settings'] = { status: 400, message: '请填写端口', advice: '' };
  await type(field, 'http://localhost');
  await click(button('保存代理'));
  assert.deepEqual([text('.tip.is-bad'), field.value, checkCount()], ['请填写端口', 'http://localhost', 1]);
  server.refuse = {};
  await type(field, 'https://localhost:8443');
  await click(button('保存代理'));
  assert.deepEqual([field.value, text('.line-value', row('更新代理')), one('.tip.is-bad'), checkCount()], ['', '已指定', null, 2]);
  assert.equal(host.textContent.includes('localhost'), false);
  await type(field, '  ');
  await key(field, 'Enter');
  await click(button('保存代理'));
  assert.equal(settingsWrites().length, 2);
  await click(button('恢复自动'));
  assert.deepEqual(settingsWrites(), [{ proxy: 'http://localhost' }, { proxy: 'https://localhost:8443' }, { proxy: '' }]);
  assert.deepEqual([button('恢复自动'), text('.line-value', row('更新代理')), checkCount()], [undefined, '自动', 3]);
});

test('a custom proxy keeps update errors visible without credentials and is independent of source and key changes', async () => {
  server.answer['POST /api/update/settings'] = (body) => ({ ...S.update, source: body.source || S.update.source });
  await openSettings({ proxy_set: true, error: { message: '代理连接失败', advice: '请检查代理程序' } });
  assert.equal(boxes()[0][2], '代理连接失败\n请检查代理程序');
  update.onUpdate({ ...S.update, error: { message: '连接失败' } });
  updatePane();
  assert.equal(boxes()[0][2], '连接失败\n' + T.upd.proxyCheck);
  await click(row('更新代理'));
  await type(proxyField(), 'socks5://127.0.0.1:1080');
  await click(all('.radios button')[1]);
  await type(one('input[type="password"]'), 'sample-cdk');
  await click(button('保存'));
  assert.deepEqual(settingsWrites(), [{ source: 'mirrorchyan' }, { cdk: 'sample-cdk' }]);
  assert.equal(proxyField().value, 'socks5://127.0.0.1:1080');
  assert.equal(text('.line-value', row('更新代理')), '已指定');
  await task('j103', 'update', -1, 'running');
  await click(button('恢复自动'));
  await key(proxyField(), 'Enter');
  assert.equal(settingsWrites().length, 2);
});

test('the GitHub mirror changes mode independently of the proxy, without a version check', async () => {
  server.answer['POST /api/update/settings'] = (body) => ({
    ...S.update,
    ...('github_mirror' in body ? { github_mirror_mode: body.github_mirror === 'off' ? 'off' : body.github_mirror ? 'custom' : 'auto' } : { proxy_set: !!body.proxy }),
  });
  await openSettings({ source: 'mirrorchyan', cdk_set: true });
  const status = () => [text('.line-value', row('更新代理')), text('.line-value', row('GitHub 下载镜像')), checkCount()];
  const action = (name) => button(name, under('GitHub 下载镜像'));
  assert.deepEqual(status(), ['自动', '自动', 1], 'missing mode defaults to automatic');
  assert.equal(under('GitHub 下载镜像').hidden, true);
  await click(row('GitHub 下载镜像'));
  await click(row('更新代理'));
  assert.equal(mirrorField().getAttribute('placeholder'), 'https://mirror.example/');
  assert.ok(isOff(action('恢复自动')));
  await type(mirrorField(), 'off');
  await key(mirrorField(), 'Enter');
  await click(action('保存前缀'));
  assert.deepEqual(settingsWrites(), [], 'the prefix input cannot turn mirrors off');
  await type(proxyField(), '127.0.0.1:7890');
  const prefix = 'https://mirror.example/packages';
  await type(mirrorField(), ' ' + prefix + ' ');
  await click(row('GitHub 下载镜像'));
  await click(button('保存代理'));
  assert.deepEqual(status(), ['已指定', '自动', 2]);
  await click(row('GitHub 下载镜像'));
  assert.equal(mirrorField().value, ' ' + prefix + ' ');
  await type(proxyField(), 'socks5://localhost:1080');
  await key(mirrorField(), 'Enter');
  assert.deepEqual(status(), ['已指定', '自定义优先', 2]);
  assert.equal(mirrorField().value, '');
  assert.equal(host.textContent.includes(prefix), false);
  await key(mirrorField(), 'Enter');
  await click(action('仅用官方'));
  assert.deepEqual(status(), ['已指定', '仅用官方', 2]);
  assert.ok(isOff(action('仅用官方')));
  await click(action('仅用官方'));
  await click(action('恢复自动'));
  assert.deepEqual(status(), ['已指定', '自动', 2]);
  assert.equal(proxyField().value, 'socks5://localhost:1080');
  assert.deepEqual(settingsWrites(), [{ proxy: '127.0.0.1:7890' }, { github_mirror: prefix }, { github_mirror: 'off' }, { github_mirror: '' }]);
});

test('a rejected mirror prefix stays editable and its error belongs only to the mirror', async () => {
  await openSettings({ proxy_set: true });
  await click(row('GitHub 下载镜像'));
  await click(row('更新代理'));
  server.refuse['POST /api/update/settings'] = { status: 400, message: '请检查镜像地址', advice: '' };
  await type(mirrorField(), 'https://mirror.example/?a');
  await click(button('保存前缀'));
  assert.equal(text('.tip.is-bad', under('GitHub 下载镜像')), '请检查镜像地址');
  assert.equal(one('.tip.is-bad', under('更新代理')), null);
  assert.equal(mirrorField().value, 'https://mirror.example/?a');
  server.refuse = {};
  server.answer['POST /api/update/settings'] = () => ({ ...S.update, github_mirror_mode: 'custom' });
  await type(mirrorField(), 'https://mirror.example/');
  await click(button('保存前缀'));
  assert.equal(one('.tip.is-bad'), null);
  assert.equal(checkCount(), 1);
  assert.deepEqual(settingsWrites(), [{ github_mirror: 'https://mirror.example/?a' }, { github_mirror: 'https://mirror.example/' }]);
});

test('a mirror mode broadcast keeps the prefix draft, and a running update blocks mode changes', async () => {
  await openSettings({ github_mirror_mode: 'off' });
  assert.equal(text('.line-value', row('GitHub 下载镜像')), '仅用官方');
  await click(row('GitHub 下载镜像'));
  await type(mirrorField(), 'https://mirror.example/');
  update.onUpdate({ ...S.update, github_mirror_mode: 'custom' });
  updatePane();
  assert.equal(text('.line-value', row('GitHub 下载镜像')), '自定义优先');
  assert.equal(mirrorField().value, 'https://mirror.example/');
  await task('j104', 'update', -1, 'running');
  await click(button('仅用官方'));
  await click(button('恢复自动', under('GitHub 下载镜像')));
  await key(mirrorField(), 'Enter');
  assert.deepEqual(settingsWrites(), []);
});

test('update proxy and mirror controls and guidance have English translations', () => {
  const en = JSON.parse(readFileSync(new URL('../internal/i18n/locales/en/web.json', import.meta.url), 'utf8'));
  for (const key of ['proxy', 'addressAuto', 'proxySet', 'proxySave', 'addressReset', 'proxyNote', 'addressWait', 'proxyCheck', 'githubMirror', 'mirrorOff', 'mirrorCustom', 'mirrorSave', 'mirrorNotice', 'mirrorNote']) {
    assert.ok(en[T.upd[key]], key);
  }
  assert.match(en[T.upd.proxyNote], /HTTP.*HTTPS.*SOCKS5/);
  assert.match(en[T.upd.mirrorNotice], /download URL.*IP address.*credentials/);
  assert.match(en[T.upd.mirrorNote], /HTTPS.*GitHub/);
});

test('the result of an update is claimed once, also by another window, and asked for again when that failed', async () => {
  const done = { id: 'a'.repeat(32), ok: true, updated: true, version: 'v0.57.0' };
  let calls = 0;
  server.answer['POST /api/update/handoff/take'] = () => { calls++; if (calls === 1) throw new Error('gone'); return calls === 2 ? done : null; };
  update.onUpdate({ ...S.update, handoff: done });
  await settle();
  update.onUpdate({ ...S.update, handoff: done });
  await settle();
  update.onUpdate({ ...S.update, handoff: done });
  await settle();
  assert.equal(calls, 2);
  await openSettings({ handoff: null });
  assert.deepEqual(boxes(), [['ok', '已更新到 0.57.0', '']]);
  const failed = { id: 'b'.repeat(32), ok: false, error: { message: '文件被占用', advice: '关闭后重试' } };
  server.answer['POST /api/update/handoff/take'] = failed;
  update.onUpdate({ ...S.update, handoff: failed });
  await settle();
  assert.match(boxes()[0].slice(1).join(), /更新失败,文件被占用\n关闭后重试/);
  server.answer['POST /api/update/handoff/take'] = { id: 'c'.repeat(32), ok: true };
  update.onUpdate({ ...S.update, handoff: { id: 'c'.repeat(32) } });
  await settle();
});

// ---- 设置: the rest
test('颜色: a pick is on the page at once and saved, the usual one as none; a swatch follows the theme of Windows', async () => {
  await openSettings();
  const swatch = (id) => host.querySelectorAll('[role="radio"]').find((x) => x.dataset.v === id);
  const checked = () => host.querySelectorAll('.swatches').flatMap((x) => x.children).filter((x) => x.getAttribute('aria-checked') === 'true').map((x) => x.dataset.v);
  const saved = () => server.sent.filter(([m, path]) => m === 'PUT' && path === '/api/theme').map(([, , body]) => body.color);
  assert.deepEqual([checked(), text('.sec-now')], [['coral'], '珊瑚']);
  await click(swatch('sea'));
  assert.deepEqual([checked(), text('.sec-now'), saved()], [['sea'], '海蓝', ['sea']]);
  await click(swatch('coral'));
  assert.deepEqual(saved(), ['sea', '']);
  await key(swatch('coral'), 'ArrowRight');
  const light = swatch('sea').style.background;
  systemDark = true;
  paint();
  assert.notEqual(swatch('sea').style.background, light);
  const row1 = swatch('sea');
  closePane();
  const kept = row1.style.background;
  systemDark = false;
  paint('coral');
  assert.equal(row1.style.background, kept, 'gone with the page');
});

test('更多颜色: a code of the user; without a picker of the screen it says so', async () => {
  await openSettings();
  await click(row('更多颜色'));
  assert.equal(all('.swatches.more button').length, 36);
  assert.match(under('更多颜色').textContent, /当前浏览器不支持屏幕取色/);
  const code = one('.input', under('更多颜色'));
  await type(code, '#2F6F');
  assert.equal(text('.sec-now'), '珊瑚');
  await type(code, '#2F6FDE');
  assert.equal(text('.sec-now'), '自定义');
  paint('coral');
});

test('语言: a choice that cannot be saved goes back', async () => {
  let reloads = 0;
  globalThis.location = { reload: () => reloads++ };
  await openSettings();
  const list = one('.choice');
  assert.deepEqual(list.querySelectorAll('option').map((x) => x.textContent).filter(Boolean), ['跟随系统（中文）', '中文', 'English']);
  server.refuse['PUT /api/locale'] = 'x';
  list.value = 'en';
  fire(list, 'change');
  await settle();
  assert.deepEqual([list.value, list.disabled, reloads], ['auto', false, 0]);
  server.refuse = {};
  server.answer['PUT /api/locale'] = { language: 'zh-CN', preference: 'auto' };
  list.value = 'zh-CN';
  fire(list, 'change');
  await settle();
  assert.equal(reloads, 1);
});

test('语言: what is not saved yet comes through the reload, once', async () => {
  const kept = new Map();
  Object.defineProperty(globalThis, 'sessionStorage', { configurable: true, value: { getItem: (k) => kept.get(k) ?? null, setItem: (k, v) => kept.set(k, v), removeItem: (k) => kept.delete(k) } });
  globalThis.location = { reload() {} };
  server.answer['PUT /api/locale'] = { language: 'zh-CN', preference: 'zh-CN' };
  const create = await import('../internal/ui/web/js/draft.js');
  p.edits.change(S.list.instances[0], 'memory_mb', 4096);
  p.edits.keepDraft(1, 'proxy', { enabled: true });
  create.startDraft();
  create.setDraft('name', '小号');
  await openSettings();
  const list = one('.choice');
  list.value = 'zh-CN';
  fire(list, 'change');
  await settle();
  const page = async (name, n) => import(`../internal/ui/web/js/${name}.js?page=${n}`); // the modules as the new page has them
  const [edits, draft] = [await page('edits', 2), await page('draft', 2)];
  assert.deepEqual([edits.changed(S.list.instances[0]), edits.valueOf(S.list.instances[0], 'memory_mb'), edits.draftOf(1, 'proxy')], [['memory_mb'], 4096, { enabled: true }]);
  assert.equal(draft.draft().name, '小号');
  assert.equal(kept.size, 0);
  assert.deepEqual([(await page('edits', 3)).changed(S.list.instances[0]), (await page('draft', 3)).draft()], [[], null]);
  // what is being made has a task: it is not filled in twice
  const { carryOver } = await import('../internal/ui/web/js/carry.js');
  const making = await page('draft', 4);
  making.startDraft();
  making.draft().busy = 'send';
  carryOver();
  assert.equal(kept.has('carry.draft'), false);
  create.dropDraft();
  p.edits.keepDraft(1, 'proxy', {});
});

test('发送使用统计: the saved choice, a change, and back when it was refused', async () => {
  let answer;
  server.answer['GET /api/boot-count'] = () => new Promise((done) => { answer = done; });
  server.answer['PUT /api/boot-count'] = (body) => body;
  await openSettings();
  const flag = () => one('.switch');
  assert.equal(isOff(flag()), true, 'not before it is known');
  answer({ enabled: true });
  await settle();
  const now = () => [flag().getAttribute('aria-checked'), isOff(flag())];
  assert.deepEqual(now(), ['true', false]);
  await click(flag());
  assert.deepEqual([now(), server.sent.at(-1)[2]], [['false', false], { enabled: false }]);
  server.refuse['PUT /api/boot-count'] = 'refused';
  await click(flag());
  assert.deepEqual(now(), ['false', false]);
  assert.match(host.querySelector('.pane-link').getAttribute('href'), /guide\/privacy$/);
});

const USAGE = { total_bytes: 10 * 2 ** 30, free_bytes: 400 * 2 ** 30, instances_bytes: 9 * 2 ** 30, components_bytes: 2 ** 30, cache_bytes: 0, logs_bytes: 0, other_bytes: 0, unreadable: 3, skipped_links: 1,
  instances: [{ index: 1, total_bytes: 2 ** 30, data_bytes: 2 ** 30, overlay_bytes: 0, other_bytes: 0 }, { index: 0, total_bytes: 8 * 2 ** 30, data_bytes: 7 * 2 ** 30, overlay_bytes: 2 ** 30, other_bytes: 0 }] };
test('storage totals include external instances but free space is for the installation drive', async () => {
  server.answer['GET /api/usage'] = { ...USAGE, external_instances: true };
  await openSettings();
  await click(button('查看占用'));
  assert.ok(host.textContent.includes(T.storage.total));
  assert.match(text('.use-total'), /X 盘剩余 400 GB/);
});

test('存储空间 is counted when it is asked for, each instance by its name; leaving the page ends the count', async () => {
  let answer;
  server.answer['GET /api/usage'] = () => new Promise((done) => { answer = done; });
  await openSettings();
  assert.equal(server.sent.some(([, path]) => path === '/api/usage'), false);
  await click(button('查看占用'));
  assert.deepEqual([text('.task-line'), button('查看占用')], ['正在统计', undefined]);
  answer(USAGE);
  await settle();
  assert.equal(text('.use-total'), '已占用10.0 GBX 盘剩余 400 GB');
  assert.match(host.textContent, /有 3 项无法读取，未计入\n已跳过 1 个链接/);
  await click(row('实例'));
  assert.deepEqual(all('.line', under('实例')).map((x) => x.textContent), ['实例 0数据 7.0 GB，系统 1.0 GB，其他 0 B8.0 GB', '实例 1数据 1.0 GB，系统 0 B，其他 0 B1.0 GB']);
  await click(button('重新统计'));
  assert.equal(one('.use-total'), null, 'the old numbers are gone while it counts again');
  openComponents();
  answer(USAGE);
  await settle();
  // from the status line: it starts at once
  openManagerSettings('usage');
  await settle();
  assert.equal(text('.task-line'), '正在统计');
});

// ---- the remote access module: a file the user has built
const PHONE = { enabled: false, port: 20080, listening: false, error: '', suggest_port: 0, addresses: [], networks: [], devices: [] };
const module = async (remote, error = '') => { S.phone = { ...PHONE, error, ...(remote && { remote }) }; notify(); await settle(); };
const fileRows = () => all('.file-row').filter((x) => one('.line-name', x)?.children[0].textContent === T.comp.mod);
const choose = async (f) => { const [input] = fileRows()[0].querySelectorAll('input'); input.files = [f]; fire(input, 'change'); await settle(); };

test('the remote access module: only a file of the user, asked about before it is taken; no way to download one', async () => {
  await show(next(0));
  await module(null, 'unsupported');
  openComponents();
  await settle();
  assert.equal(fileRows().length, 0);
  await module(null);
  const [mine] = fileRows();
  assert.deepEqual(all('button', one('.line', mine)).map((x) => bare(x.textContent)), [T.comp.modSrc, T.comp.file]);
  assert.doesNotMatch(mine.textContent, /下载|公网|Tailscale|组网/);
  await click(button(T.comp.modSrc, mine));
  assert.deepEqual(posts().pop(), ['/api/open', { what: 'module-source' }]);
  server.sent.length = 0;
  server.answer['POST /api/phone/remote'] = () => ({ ...PHONE, remote: { version: '0.1.0', enabled: false, state: 'off' } });
  await choose(file('modavd-remote.exe'));
  assert.deepEqual([posts().length, text('p', one('.ask', mine))], [0, T.comp.modAsk]);
  await click(button(T.act.cancel, mine));
  assert.deepEqual([posts().length, all('.ask', mine).length], [0, 0]);
  await choose(file('modavd-remote.exe'));
  await click(button(T.comp.modYes, mine));
  assert.equal(posts().at(-1)[0], '/api/phone/remote');
  assert.deepEqual([text('.line-value', mine), all('button', one('.line', mine)).map((x) => x.textContent)], ['0.1.0', [T.comp.modOut]]);
});

test('the remote access module: a refusal is said, one that has changed is imported again, and it can be removed', async () => {
  await show(next(0));
  await module({ version: '0.1.0', enabled: false, state: 'changed' });
  openComponents();
  await settle();
  const [mine] = fileRows();
  assert.deepEqual([all('button', one('.line', mine)).map((x) => bare(x.textContent)), text('b', one('.notice', mine))], [[T.comp.modSrc, T.comp.file, T.comp.modOut], T.phone.awayChanged]);
  server.refuse['POST /api/phone/remote'] = '所选文件不是远程访问模块';
  await choose(file('other.exe'));
  await click(button(T.comp.modYes, mine));
  assert.match(one('.notice', mine).textContent, /所选文件不是远程访问模块/);
  server.answer['DELETE /api/phone/remote'] = () => ({ ...PHONE });
  await click(button(T.comp.modOut, one('.line', mine)));
  assert.equal(text('p', one('.ask', mine)), T.comp.modAskOut);
  await click(button(T.comp.modOut, one('.ask', mine)));
  assert.deepEqual([S.phone.remote, all('button', one('.line', mine)).map((x) => bare(x.textContent))], [undefined, [T.comp.modSrc, T.comp.file]]);
});

// ---- the same pages on other computers: what a page offers is what the back end declares
const on = (name, more = {}) => {
  const { root, info, caps } = p.HOSTS[name];
  S.info = { ...S.info, bug_report_supported: name === 'windows', ...info, ...more.info };
  if (!info.window_start) delete S.info.window_start;
  return (...list) => p.show(...list.map((x) => ({ ...x, engine_caps: x.engine === 'next' ? { ...x.engine_caps, ...caps, ...more.caps } : x.engine_caps })))
    .then(() => { S.list = { root: 'X:\\ModAVD', instances: S.list.instances, preview_engines: true, engines: [{ kind: 'next' }], ...root, ...(root.capabilities && { capabilities: { ...root.capabilities, ...more.capabilities } }) }; notify(); return settle(); });
};
const FRAMES = { frame_generation: { supported: true, runtimes: [{ id: 'fsr', name: 'AMD FSR', version: '1', ready: true, download_bytes: 1 }] } };
const PICTURE = { frame_generation: 'off', frame_multiplier: 2, super_resolution: 'off' };

test('组件 without virtualization: the steps of Windows on Windows only, elsewhere the advice of the check', async () => {
  for (const [name, steps] of [['older', 2], ['windows', 2], ['linux', 0], ['macos', 0]]) {
    closePane();
    await on(name)(next(0));
    S.check = check({ items: { acceleration: { ...NO_VIRT, reason: '硬件虚拟化（KVM）不可用', advice: '请确认已启用 KVM' } } });
    openComponents();
    await settle();
    assert.equal(all('.ways li').length, steps, name);
    const said = collect({}).find((x) => x.key === 'root');
    if (steps) assert.deepEqual([boxes().length, said.title, said.text], [1, T.strip.noVirt, T.strip.virtWhy], name);
    else assert.deepEqual([boxes()[1], said.title, said.text], [['err', '硬件虚拟化', '硬件虚拟化（KVM）不可用\n请确认已启用 KVM'], T.strip.notReady, '硬件虚拟化（KVM）不可用\n请确认已启用 KVM'], name);
  }
});

test('组件: a download only where the manager can fetch the files, also without words about putting them there by hand', async () => {
  for (const [name, more, there] of [['older', {}, true], ['windows', {}, true], ['macos', {}, true], ['linux', {}, false], ['macos', { capabilities: { components_fetch: false } }, false]]) {
    closePane();
    await on(name, more)(next(0));
    S.check = check(NO_IMAGE);
    openComponents();
    await settle();
    assert.equal(!!button('下载组件'), there, name);
    openComponentFetch({ engine: 'next' });
    await settle();
    assert.equal(paneAt().page, there ? 'lic' : '', name);
  }
});

test('the runtimes of 补帧 and the settings with them: on Windows only', async () => {
  for (const [name, there] of [['older', true], ['windows', true], ['linux', false], ['macos', false]]) {
    closePane();
    await on(name)(next(0, { config: PICTURE }));
    S.components = { ...FILES, ...FRAMES };
    server.answer['GET /api/components'] = S.components;
    openComponents();
    await settle();
    assert.equal(!!row('AMD FSR'), there, name);
    openPane({ id: 0 });
    await settle();
    assert.equal(groups().includes('窗口画面'), there, name);
  }
});

test('问题反馈: without an export the folder of the logs, without a desktop not even that', async () => {
  for (const [name, more, logs, folder] of [['older', {}, true, false], ['windows', {}, true, false], ['macos', {}, true, false], ['linux', {}, true, false],
    ['linux', { capabilities: { reports: false } }, false, true], ['linux', { capabilities: { reports: false, open_folders: false } }, false, false]]) {
    closePane();
    await on(name, more)(next(0));
    openFeedback();
    await settle();
    assert.deepEqual([button('导出日志'), row('复制配置信息'), row('包含的实例')].map(Boolean), [logs, logs, logs], name);
    assert.deepEqual([!!row('打开日志文件夹'), !!row('查看反馈方法')], [folder, true], name);
    assert.equal(all('.tip').some((x) => x.textContent === T.feed.before), logs, name);
  }
  closePane();
  await on('linux', { capabilities: { reports: false } })(next(0));
  openFeedback();
  await settle();
  await click(row('打开日志文件夹'));
  assert.deepEqual(posts().at(-1), ['/api/open', { what: 'logs' }]);
});

// a Linux package: the manager in it installs the exact package that the check found
const LINUX = { linux_package: true, package_id: '' };

test('更新: a Linux package, without what needs a saved secret', async () => {
  await on('linux')(next(0));
  server.answer['POST /api/update/check'] = () => ({ ...S.update, ...NEWER, package_id: 'v0.58.0@digest' });
  await openSettings(LINUX);
  await settle();
  assert.deepEqual(boxes(), [['ok', '可更新到 0.58.0', '当前版本 0.57.0，更新包大小 338 MB']]);
  // the source, and the CDK or token for it, are what is missing; the rest is there
  assert.deepEqual([row('更新源'), one('.field-row input[type="password"]'), row('CDK')], [undefined, null, undefined]);
  assert.deepEqual([row('更新通道'), row('更新代理'), row('GitHub 下载镜像')].map(Boolean), [true, true, true]);
  server.answer['POST /api/update/apply'] = { id: 'j120', kind: 'update', index: -1, state: 'running', created_at: at(1) };
  await click(button('更新'));
  assert.deepEqual(posts().at(-1), ['/api/update/apply', { confirmed: [], package_id: 'v0.58.0@digest' }]);
  await drop('j120');
  // a check that failed offers nothing old
  await openSettings({ ...LINUX, update_available: false, latest_version: '', error: { message: '请先关闭 modavd mcp（pid 12）', advice: '' } });
  assert.deepEqual([button('更新'), acts()], [undefined, ['重试']]);
  S.update.error = null;
});

test('更新: a Linux root that is no package is up to the user, with the reason', async () => {
  await on('linux')(next(0));
  Object.assign(S.update, { ...LINUX, can_install: false, updatable: false, current_version: '', not_updatable_reason: '这个根目录不是整包', advice: '请手动替换' });
  server.sent.length = 0;
  openManagerSettings();
  await settle();
  assert.deepEqual([boxes(), acts(), posts()], [[['idle', '此安装需要手动更新', '这个根目录不是整包\n请手动替换']], [], []]);
  assert.deepEqual([all('.radios'), row('更新源'), row('更新通道'), row('更新代理'), row('GitHub 下载镜像'), button('保存')], [[], undefined, undefined, undefined, undefined, undefined]);
  assert.deepEqual(groups(), ['更新', '颜色', '通用', '存储空间']);
});

test('更新: where the manager cannot update nothing is asked and nothing is offered but the words', async () => {
  await on('macos', { capabilities: { update: false } })(next(0));
  server.sent.length = 0;
  openManagerSettings();
  await settle();
  assert.deepEqual([boxes(), acts()], [[['idle', '此平台需要手动更新', '当前版本 0.57.0']], []]);
  assert.deepEqual(posts(), []);
  assert.deepEqual([all('.radios'), row('更新源'), row('更新通道'), row('更新代理'), row('GitHub 下载镜像'), button('保存')], [[], undefined, undefined, undefined, undefined, undefined]);
  notify(); // whatever comes later
  await settle();
  assert.equal(row('更新源'), undefined);
  assert.deepEqual(groups(), ['更新', '颜色', '通用', '存储空间']);
  for (const name of ['older', 'windows', 'macos']) {
    closePane();
    await on(name)(next(0));
    server.sent.length = 0;
    openManagerSettings();
    await settle();
    assert.deepEqual([posts().map(([path]) => path), !!row('更新源'), !!row('更新代理')], [['/api/update/check'], true, true], name);
  }
});

test('更新: a manager that cannot install says what the server found, not that the network is to blame', async () => {
  await on('macos')(next(0));
  await openSettings({ can_install: false, error: { code: 'update_unavailable', message: '最近的发布里没有本机能用的整包', advice: '' } });
  assert.deepEqual([boxes(), acts()], [[['err', '无法检查更新', '最近的发布里没有本机能用的整包']], ['重试']]);
  S.update.error = null;
});

test('folders: a button for them only where the manager can open one', async () => {
  for (const [name, more, there] of [['older', {}, true], ['windows', {}, true], ['linux', {}, true], ['macos', {}, true], ['linux', { capabilities: { open_folders: false } }, false]]) {
    closePane();
    await on(name, more)(next(0, { path: 'X:\\a.avd' }));    openPane({ id: 0 });
    await settle();
    assert.equal(!!button('打开文件夹'), there, name);
    openPane({ id: 0, page: 'info' });
    await settle();
    assert.equal(!!button('打开文件夹'), there, name);
    openManagerSettings();
    await settle();
    assert.equal(!!button('打开安装位置'), there, name);
  }
});

test('the settings of an instance: what each computer can do with it', async () => {
  const seen = {};
  for (const name of ['older', 'windows', 'linux', 'macos']) {
    closePane();
    await on(name)(next(0, ON));
    openPane({ id: 0 });
    await settle();
    seen[name] = ['后台运行', '强制关机', '显示帧率', '机型', '应用 root 权限', '应用代理', '复制实例'].filter((x) => button(x) || row(x));
  }
  assert.deepEqual(seen, {
    older: ['后台运行', '强制关机', '显示帧率', '机型', '应用 root 权限', '应用代理', '复制实例'],
    windows: ['后台运行', '强制关机', '显示帧率', '机型', '应用 root 权限', '应用代理', '复制实例'],
    linux: ['后台运行', '强制关机', '显示帧率', '机型'],
    macos: ['后台运行'],
  });
  assert.ok(button('删除'));
  // a device that came with a copied instance can be taken back
  await on('macos')(next(0, { config: { device_profile: 'pixel-9' } }));
  assert.ok(row('机型'));
});

test('the window of a running instance: opened where its program is there, closed also when it has gone since', async () => {
  const shown = async (name, more, window) => {
    closePane();
    await on(name, more)(next(0, { ...ON, window }));
    openPane({ id: 0 });
    await settle();
    return ['后台运行', '打开窗口'].filter((x) => button(x)).join();
  };
  for (const name of ['older', 'windows', 'linux', 'macos']) assert.deepEqual([await shown(name, {}, true), await shown(name, {}, false)], ['后台运行', '打开窗口'], name);
  for (const name of ['linux', 'macos']) assert.deepEqual([await shown(name, { info: { window_start: false } }, true), await shown(name, { info: { window_start: false } }, false)], ['后台运行', ''], name);
  const none = { caps: { window_show: false, window_detach: false } };
  assert.deepEqual([await shown('linux', none, true), await shown('linux', none, false)], ['', ''], 'no display');
  // off, 后台开机 is there everywhere
  await on('macos')(next(0));
  assert.ok(button('后台开机'));
});