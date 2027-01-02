// node --test scripts/test_create_ui.mjs: 新建实例 (the card draft-card.js, the page pane-create.js, and draft.js behind them), the
// desk without a card (blank.js), and 批量设置 (pane-batch.js, batch.js) with the bar of 多选. The page around them: pane_stub.mjs.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { beforeEach, test } from 'node:test';
import * as p from './pane_stub.mjs';

const { T, S, subscribe, server, host, openPane, closePane, updatePane, paneAt, show, change, job, inst, next, ON, OFF, all, one, text, button, isOff, click, type, key, patches, posts, said, settle, fire } = p;
const { initDraft, openDraft, allOptions, tend } = await import('../internal/ui/web/js/draft-card.js');
const { draft, dropDraft } = await import('../internal/ui/web/js/draft.js');
const { initBlank } = await import('../internal/ui/web/js/blank.js');
const { initMulti, updateMulti, stopPicking, leavePicking, isPicking } = await import('../internal/ui/web/js/multi.js');
const { allCards, renderGrid } = await import('../internal/ui/web/js/cards.js');
const { adopt, desk } = await import('../internal/ui/web/js/desk.js');
const { initArrange } = await import('../internal/ui/web/js/arrange.js');
const { collect } = await import('../internal/ui/web/js/notices.js');
const { update } = await import('../internal/ui/web/js/store.js');
const { h } = await import('../internal/ui/web/js/dom.js');

const page = document.body;
const grid = page.querySelector('main').children[0];
const pickButton = h('button');
page.append(pickButton);
const went = []; // where the buttons lead
initDraft({ fetch: () => went.push('fetch'), help: () => went.push('help') }, () => pickButton);
initMulti(pickButton, page, grid);
pickButton.addEventListener('click', () => pickButton.onclick());
initArrange(grid, isPicking);
subscribe(() => { tend(); renderGrid(); updateMulti(); updatePane(); }); // as app.js does
// what is on the page, never the elements themselves in an assertion: a failing one would write out the whole page

const ENGINE = { kind: 'next', ...p.NEXT, data_encryption_option: true };
const part = (id, installed = true, more = {}) => ({ id, name: id, installed, ...more });
const WHOLE = { components: [part('platform-tools'), part('emulator'), part('system-image')] };
const REPORT = 'GET /api/components?engine=next';
const CREATE = 'POST /api/instances';
const later = () => { let done; const wait = new Promise((r) => { done = r; }); return { wait, done }; };
const made = (index, more = {}) => ({ id: 'new' + index, index, kind: 'create', state: 'running', created_at: '2031-01-01T00:00:00Z', progress: { step: 'queued', done: 0, total: 1000 }, ...more });

// the desk with these instances, on a computer that has the new engine
const start = async (...instances) => {
  await show(...instances);
  S.list.engines = [ENGINE];
};
const redraw = async () => { update(); await settle(); };
const { onJob } = await import('../internal/ui/web/js/actions.js');
// the server says that the running task of an instance is over; nothing is drawn for it
const over = (i, kind, more) => onJob({ ...[...S.jobs.values()].find((j) => j.index === i && j.kind === kind && j.state === 'running'), ...more });
const open = async () => { openDraft(); await settle(); };
const card = () => one('.is-draft', grid);
const name = () => one('.input', card());
const main = () => one('.is-go', card());
const list = (label, from = host) => all('select', from).find((x) => x.getAttribute('aria-label') === label);
const pick = async (label, value, from) => { const el = list(label, from); el.value = String(value); fire(el, 'change'); await settle(); };
const choose = async (label, words) => click(all('.radios').find((x) => x.getAttribute('aria-label') === label).children.find((x) => x.textContent === words));
const chosen = (label) => all('.radios').find((x) => x.getAttribute('aria-label') === label).children.find((x) => x.getAttribute('aria-checked') === 'true')?.textContent;
const flip = (label) => all('.switch').find((x) => x.getAttribute('aria-label') === label);
const values = (el) => el.querySelectorAll('option').map((x) => x.value).filter(Boolean);
const sent = () => posts().filter(([path]) => path === '/api/instances').map(([, body]) => body);
const notes = () => all('small, .tip').map((x) => x.textContent);
const limit = () => all('.input').find((x) => x.getAttribute('aria-label') === '存储容量上限，单位 GB');
const foot = () => all('.pane-foot')[0];
const why = () => { const n = one('.notice'); return n && [n.querySelector('b').textContent, n.querySelector('.notice-text').children[1].textContent]; };

beforeEach(async () => {
  stopPicking();
  if (draft()?.made) S.jobs.clear();
  await settle();
  dropDraft();
  await p.reset();
  await settle();
  server.answer[REPORT] = WHOLE;
  went.length = 0;
});

// ---- the card
test('新建实例 puts a card on the desk, ready to be named; it is no card of an instance', async () => {
  await start(next(0), next(1));
  await open();
  assert.deepEqual([text('h2', card()), name().placeholder ?? name().getAttribute('placeholder')], ['新实例', '输入名称']);
  assert.equal(p.focused() === name(), true);
  assert.deepEqual([all('select', card()).map((x) => x.getAttribute('aria-label')), list('处理器', card()).value, list('内存', card()).value, button('新建', card()) === main()], [['处理器', '内存'], '6', '6144', true]);
  assert.equal(allCards().length, 2);
  assert.equal(grid.lastElementChild === card(), true, 'after the others');
  assert.equal(card().card, undefined, 'nothing to pick or to drag');
  await open();
  assert.equal(all('.is-draft', grid).length, 1, 'one at a time');
  await key(name(), 'Escape');
  assert.deepEqual([!!card(), p.focused() === pickButton], [false, true], 'and the focus is not lost');
});

test('it has a place in every way to arrange the cards, and leaves nothing behind in what is saved', async () => {
  await start(next(0), next(1), next(2));
  for (const mode of ['auto', 'free', 'list']) {
    adopt({ mode });
    await open();
    const at = ['left', 'top', 'width', 'height'].map((k) => parseFloat(card().style[k]));
    assert.ok(at.every((n) => n >= 0) && at[2] > 150 && at[3] > 150, `${mode}: ${at}`);
    for (const c of allCards()) {
      const o = ['left', 'top', 'width', 'height'].map((k) => parseFloat(c.el.style[k]));
      assert.ok(at[0] >= o[0] + o[2] || o[0] >= at[0] + at[2] || at[1] >= o[1] + o[3] || o[1] >= at[1] + at[3], `${mode}: over ${c.i}`);
    }
    dropDraft();
    await settle();
  }
  const { goFree } = await import('../internal/ui/web/js/desk.js');
  adopt({});
  await open();
  goFree();
  assert.deepEqual(Object.keys(desk.sizes), ['0', '1', '2']);
  assert.deepEqual(desk.order, []);
});

test('the first instance of all: the card alone, in the middle', async () => {
  await start();
  await open();
  assert.ok(parseFloat(card().style.left) > 50);
  assert.equal(parseFloat(card().style.width), 380);
});

test('新建 looks at the components and then asks for it; the card stays until the instance is there', async () => {
  await start(next(0));
  const wait = later();
  server.answer[REPORT] = () => wait.wait;
  server.answer[CREATE] = made(1);
  await open();
  await type(name(), ' 主号 ');
  await pick('内存', 4096, card());
  await pick('处理器', 3, card());
  await click(main());
  assert.deepEqual([main().textContent, isOff(main()), main().getAttribute('aria-busy'), card().querySelector('.draft-form').inert, isOff(button('取消', card()))], ['正在新建', true, 'true', true, false]);
  await click(main());
  wait.done(WHOLE);
  await settle();
  assert.deepEqual(sent(), [{ memory_mb: 4096, cpu: 3, fps: 60, engine: 'next', title: '主号', resolution: 1080, dpi: 280 }]);
  assert.equal(server.sent.filter(([, path]) => path === '/api/components?engine=next').length, 1);
  assert.ok(card() && isOff(button('取消', card())), 'it is on its way');
  S.list.instances.push(next(1, { status: 'creating' }));
  await redraw();
  assert.equal(!!card(), false);
  assert.equal(S.watch.has('new1'), true);
});

test('Enter in the name is 新建; 取消 while the components are looked at drops the answer', async () => {
  await start(next(0));
  const wait = later();
  server.answer[REPORT] = () => wait.wait;
  await open();
  await key(name(), 'Enter', { isComposing: true });
  assert.equal(main().textContent, '新建');
  await key(name(), 'Enter');
  assert.equal(main().textContent, '正在新建');
  await click(button('取消', card()));
  assert.equal(!!card(), false);
  wait.done(WHOLE);
  await settle();
  assert.deepEqual([sent(), paneAt()], [[], null]);
});

test('no language, time zone or Play Store is chosen here or sent (ModAVD/ModAVD#372)', async () => {
  await start();
  S.list.regional_supported = true;
  server.answer[CREATE] = made(0);
  await open();
  await click(button('全部选项', card()));
  assert.doesNotMatch(host.textContent, /语言|时区|Play|引擎/);
  await click(button('新建', foot()));
  for (const k of ['language', 'time_zone', 'play_store', 'data_encryption', 'data_partition_gb', 'count', 'title']) assert.equal(k in sent()[0], false, k);
});

test('a host without the new engine makes an Android 14 instance, with no question about components', async () => {
  await show();
  server.answer[CREATE] = made(0);
  await open();
  assert.deepEqual(values(list('内存', card())), ['3072', '4096', '5120', '6144', '8192']);
  assert.deepEqual(values(list('处理器', card())), ['2', '4', '6']);
  await click(main());
  assert.deepEqual([sent()[0].engine, server.sent.some(([, path]) => /components/.test(path))], ['classic', false]);
});

test('nine instances: a sentence instead of a card', async () => {
  await start(...[0, 1, 2, 3, 4, 6, 7, 8, 9].map((i) => next(i)));
  await open();
  assert.deepEqual([!!card(), said()], [false, T.top.fullWhy]);
});

test('the default name has the number the server takes: after the highest, a gap only when nothing is left there (ModAVD/ModAVD#658)', async () => {
  for (const [there, number] of [[[0, 1, 3], 4], [[0, 2, 3, 4, 6, 7, 8, 9], 1], [[0, 1, 2, 3, 4], 6], [[], 0]]) {
    await start(...there.map((i) => next(i)));
    await open();
    await click(button('全部选项', card()));
    assert.equal(text('.draft-look h2', card()), `默认名称：emu-${number}`);
    dropDraft();
    await settle();
  }
});

// ---- 全部选项
const storageInput = () => all('input').find((x) => x.getAttribute('placeholder') === T.storage.placeholder);
test('storage is offered only by a capable engine and a blank field uses the default', async () => {
  await start(next(0));
  await open();
  await click(button('全部选项', card()));
  assert.equal(notes().includes(T.storage.tip), false);
  S.list.engines = [{ ...ENGINE, storage_dir: true }];
  await redraw();
  assert.equal(notes().includes(T.storage.tip), true);
  assert.match(T.storage.tip, /NTFS 或 ReFS/);
  assert.ok(notes().some((x) => /Windows.*无法使用或编辑按键映射/.test(x)));
  await type(storageInput(), '   ');
  server.answer[CREATE] = made(1);
  await click(button('新建', foot()));
  assert.equal('storage_dir' in sent()[0], false);
});

test('a storage choice follows the draft back to the card and into a batch', async () => {
  await start(next(0));
  S.list.engines = [{ ...ENGINE, storage_dir: true }];
  await open();
  await click(button('全部选项', card()));
  await type(storageInput(), ' D:\\Games Folder ');
  await click(button('增加 1 台'));
  await click(host.querySelector('.pane-x'));
  server.answer[CREATE] = { jobs: [made(1), made(2)] };
  await click(main());
  assert.deepEqual([sent()[0].count, sent()[0].storage_dir], [2, 'D:\\Games Folder']);
});

test('全部选项: the same form in the panel, and the card shows what it will be', async () => {
  await start(next(0));
  await open();
  await type(name(), '甲');
  await click(button('全部选项', card()));
  assert.deepEqual(paneAt(), { kind: 'new', id: null, page: '' });
  assert.equal(host.getAttribute('aria-label'), '新建实例');
  const input = one('.input');
  assert.deepEqual([input.value, p.focused() === input], ['甲', true]);
  assert.deepEqual([!!name(), text('.draft-look h2', card()), text('.draft-look .card-cfg', card())], [false, '甲', '6 核 · 6 GB · 60 帧']);
  assert.deepEqual(values(list('帧率')), ['15', '30', '60', '90', '120']);
  await type(input, '乙');
  assert.equal(text('.draft-look h2', card()), '乙');
  assert.equal(isOff(button('减少 1 台')), true);
  assert.equal(notes().includes(T.create.several), false);
  await click(button('增加 1 台'));
  assert.ok(notes().includes('将依次新建，名称后自动添加序号'));
  await pick('帧率', 30);
  assert.deepEqual(values(list('分辨率')), ['1080', '720', '1080t', '720t', '0']);
  await pick('分辨率', '720t');
  assert.equal(list('显示大小（DPI）').value, '240', 'with its usual density');
  await choose('存储容量', '设置上限');
  await click(flip('数据加密'));
  const sum = '6 核 · 6 GB · 30 帧 · 720p · 竖屏 · 上限 64 GB · 加密 · 2 台';
  assert.equal(text('.draft-look .card-cfg', card()), sum);
  assert.equal(button('新建 2 台', foot()) !== undefined, true);
  // closed, the card is a form again: one line in the place of the two lists
  const back = allOptions();
  assert.deepEqual([back.textContent, back.inHidden()], ['全部选项', false], 'the focus can go there');
  await click(host.querySelector('.pane-x'));
  assert.deepEqual([!!list('内存', card()), text('.draft-sum', card()), main().textContent, name().value], [false, sum, '新建 2 台', '乙']);
  server.answer[CREATE] = { jobs: [made(1), made(2)] };
  await click(main());
  assert.deepEqual(sent(), [{ memory_mb: 6144, cpu: 6, fps: 30, engine: 'next', title: '乙', resolution: 720, dpi: 240, orientation: 'portrait', data_partition_gb: 64, count: 2, data_encryption: 'encrypted' }]);
  assert.deepEqual([S.watch.has('new1'), S.watch.has('new2'), S.jobs.size], [true, true, 2]);
});

test('several are one batch: the status line ends all of it with one request; what one says before the answer is there is kept', async () => {
  const member = (i, more = {}) => made(i, { index: i, batch_id: 'b1', batch_stage: i === 1 ? 'active' : 'queued', ...more });
  await start(next(0));
  await open();
  await click(button('全部选项', card()));
  await click(button('增加 1 台'));
  await click(button('增加 1 台'));
  server.answer[CREATE] = { batch_id: 'b1', cancel_requested: false, jobs: [member(1), member(2), member(3)] };
  onJob(member(1, { state: 'done', result: {} }), true); // its end came with the event stream first
  await click(button('新建 3 台', foot()));
  assert.deepEqual([S.createBatches.get('b1').jobs.size, S.watch.has('new1'), S.watch.has('new2')], [3, false, true]);
  assert.equal(S.jobs.get('new1').state, 'done');
  const asked = [];
  const whole = collect(new Proxy({}, { get: (_, what) => (...args) => (what === 'gate' ? null : void asked.push([what, ...args])) })).find((x) => x.members?.length === 2);
  assert.equal(whole.acts[0].text, '取消');
  whole.acts[0].run();
  assert.deepEqual(asked, [['cancelBatch', 'b1']]);
});
test('no more than there are numbers left; one that is made elsewhere meanwhile counts', async () => {
  await start(...[0, 1, 2, 3, 4, 6].map((i) => next(i)));
  await open();
  await click(button('全部选项', card()));
  await click(button('增加 1 台'));
  await click(button('增加 1 台'));
  await click(button('增加 1 台'));
  assert.deepEqual([text('output'), isOff(button('增加 1 台'))], ['3', true]);
  S.list.instances.push(next(7), next(8));
  await change(0, {});
  assert.deepEqual([text('output'), !!button('新建', foot())], ['1', true]);
  S.list.instances.push(next(9));
  await change(0, {});
  assert.deepEqual([why(), isOff(button('新建', foot()))], [[T.top.full, '删除不需要的实例后才能新建'], true]);
});

test('a size that cannot be: said in red where it is, and 新建 goes there', async () => {
  await start(next(0));
  await open();
  await click(button('全部选项', card()));
  assert.ok(notes().includes('按实际使用量占用电脑磁盘，最多 256 GB'));
  await choose('存储容量', '设置上限');
  const gb = limit();
  const note = () => all('.line').find((x) => x.contains(gb)).querySelector('small');
  assert.deepEqual([gb.value, note().textContent], ['64', '新建后只能增大']);
  for (const bad of ['', '15', '513', '6x']) {
    await type(gb, bad);
    assert.deepEqual([note().textContent, note().classList.contains('is-bad'), gb.getAttribute('aria-invalid'), isOff(button('新建', foot()))], ['请输入 16–512', true, 'true', true], bad);
  }
  closePane();
  await settle();
  await click(main());
  assert.deepEqual([paneAt()?.kind, sent()], ['new', []]);
  assert.equal(p.focused() === limit(), true);
  await type(limit(), '77');
  server.answer[CREATE] = made(1);
  await click(button('新建', foot()));
  assert.equal(sent()[0].data_partition_gb, 77);
});

test('what the engine cannot do is not there: no encryption, and storage of one size', async () => {
  await start();
  S.list.engines = [{ ...ENGINE, data_encryption_option: undefined, disk: { grow: false } }];
  server.answer[CREATE] = made(0);
  await open();
  assert.equal(list('内存', card()).value, '6144', 'the size is nothing special there');
  await click(button('全部选项', card()));
  assert.deepEqual([!!flip('数据加密'), all('.radios').some((x) => x.getAttribute('aria-label') === '存储容量')], [false, false]);
  assert.ok(notes().includes('新建后无法更改'));
  await click(button('新建', foot()));
  assert.deepEqual([sent()[0].data_partition_gb, 'data_encryption' in sent()[0]], [64, false]);
});

test('取消 in the panel drops it all and closes the panel', async () => {
  await start(next(0));
  await open();
  await click(button('全部选项', card()));
  await click(button('取消', foot()));
  assert.deepEqual([!!card(), paneAt(), draft()], [false, null, null]);
  assert.equal(openPane({ kind: 'new' }), false);
});

// ---- what is in the way
const CHECK = (missing, items = []) => ({ ready: false, items, engine_checks: [{ kind: 'next', ready: false, missing }] });

test('choosing another drive lets the server check its space without bypassing other create checks', async () => {
  await start(next(0));
  S.list.engines = [{ ...ENGINE, storage_dir: true }];
  S.check = { ...CHECK([], [{ id: 'disk', ok: false, blocking: true, reason: '空间不足' }]), root: 'C:\\ModAVD' };
  await open();
  await click(button('全部选项', card()));
  for (const path of ['   ', 'c:\\Games', 'D:relative']) {
    await type(storageInput(), path);
    assert.ok(why(), path);
  }
  await type(storageInput(), ' D:\\Games ');
  assert.equal(why(), null);
  S.check.items.push({ id: 'acceleration', blocking: true, ok: false });
  await redraw();
  assert.ok(why());
  S.check.items.pop();
  await redraw();
  server.answer[CREATE] = made(1);
  await click(button('新建', foot()));
  assert.equal(sent()[0].storage_dir, 'D:\\Games');
});

test('components are missing: the button is the download, and the page says it; what was typed stays', async () => {
  await start(next(0));
  S.check = CHECK(['system-image']);
  await open();
  await type(name(), '甲');
  assert.equal(main().textContent, '下载组件');
  await click(main());
  assert.deepEqual([went, sent()], [['fetch'], []]);
  await click(button('全部选项', card()));
  assert.deepEqual([why(), !!button('下载组件', one('.notice')), !!button('下载组件', foot())], [['缺少组件', '下载系统镜像（2.2 GB）后才能新建'], true, true]);
  // the download is seen here too
  S.jobs.set('c', { id: 'c', kind: 'components', index: -1, state: 'running', created_at: '2031-01-01T00:00:00Z', progress: { step: 'downloading', done: 45, total: 100, remaining: 60 } });
  await change(0, {});
  assert.deepEqual([text('.task-line'), !!button('下载组件', one('.notice'))], ['下载剩余约 60 秒45%', false]);
  S.jobs.clear();
  S.check = { ready: true, engine_checks: [{ kind: 'next', ready: true }] };
  await change(0, {});
  assert.deepEqual([why(), one('.input').value, !!button('新建', foot())], [null, '甲', true]);
});

test('virtualization is off, or something else is wrong with the computer: 查看帮助 leads to 组件', async () => {
  await start(next(0));
  S.check = CHECK([], [{ id: 'acceleration', ok: false, blocking: true, reason: 'WHPX' }]);
  await open();
  assert.equal(main().textContent, '查看帮助');
  await click(main());
  assert.deepEqual(went, ['help']);
  await click(button('全部选项', card()));
  assert.deepEqual(why(), ['电脑的虚拟化功能未开启', '开启后才能新建']);
  S.check = CHECK([], [{ id: 'disk', ok: false, blocking: true, reason: 'E 盘剩余 3 GB，低于开机所需的 8 GB', advice: '清理 E 盘' }]);
  await change(0, {});
  assert.deepEqual(why(), ['暂时无法新建', 'E 盘剩余 3 GB，低于开机所需的 8 GB\n清理 E 盘']);
  S.check = CHECK(['emulator']);
  await change(0, {});
  assert.deepEqual([why(), !!button('查看帮助', foot())], [['暂时无法新建', T.gate.engine], true]);
});

test('the last check knew nothing of it: 新建 finds out, says it, and asks for a new check', async () => {
  await start(next(0));
  S.check = { ready: true, engine_checks: [{ kind: 'next', ready: true }] };
  server.answer[REPORT] = { components: [part('platform-tools'), part('emulator'), part('system-image', false)] };
  const check = later();
  server.answer['GET /api/check?refresh=1'] = () => check.wait;
  await open();
  await click(main());
  assert.deepEqual([paneAt()?.kind, why(), !!button('下载组件', foot()), sent()], ['new', ['缺少组件', '下载系统镜像（2.2 GB）后才能新建'], true, []]);
  server.answer[REPORT] = WHOLE;
  server.answer[CREATE] = made(1);
  check.done({ ready: true, engine_checks: [{ kind: 'next', ready: true }] });
  await settle();
  assert.equal(why(), null, 'downloaded meanwhile');
  await click(button('新建', foot()));
  assert.equal(sent().length, 1);
});

test('the engine itself is missing or no longer whole: ModAVD has to be installed again, there is no download', async () => {
  for (const components of [[part('emulator', false), part('system-image')], [part('platform-tools')], [...WHOLE.components, part('kernelsu-next', false, { optional: true })]]) {
    await start(next(0));
    server.answer[REPORT] = { components };
    await open();
    await click(main());
    assert.deepEqual([why(), sent(), !!button('新建', foot())], [[T.gate.engineT, T.gate.engineX], [], true]);
    await type(one('.input'), '乙');
    assert.equal(why(), null, 'it was about another choice');
    dropDraft();
    await settle();
  }
});

test('a computer where the SDK is installed by hand: its own advice', async () => {
  await start(next(0));
  S.list.manual_sdk_advice = 'Install the SDK manually';
  server.answer[REPORT] = { components: [part('emulator'), part('system-image', false)] };
  await open();
  await click(main());
  assert.deepEqual([why(), went], [['缺少组件', 'Install the SDK manually'], []]);
});

test('the server says no, or it fails before there is an instance: the reason, and all that was chosen is still there', async () => {
  await start(next(0));
  server.refuse[CREATE] = { status: 409, code: 'busy', message: '没有空闲的实例编号', advice: '先删除一台' };
  await open();
  await type(name(), '甲');
  await click(main());
  assert.deepEqual([paneAt()?.kind, why(), one('.input').value], ['new', ['新建失败', '没有空闲的实例编号\n先删除一台'], '甲']);
  server.refuse = {};
  server.answer[CREATE] = made(1);
  await click(button('新建', foot()));
  assert.equal(why(), null);
  S.jobs.set('new1', made(1, { state: 'failed', error: { code: 'precheck_failed', message: 'E 盘空间不足', advice: '清理 E 盘' } }));
  await redraw();
  assert.deepEqual([why(), one('.input').value, !!button('新建', foot())], [['新建失败', 'E 盘空间不足\n清理 E 盘'], '甲', true]);
});

// ---- the desk without a card
test('no instance, and a list that cannot be read: 重试 stays the same button', async () => {
  const el = { box: h('div'), none: h('div'), failed: h('div') };
  el.box.append(el.none, el.failed);
  page.append(el.box);
  let tries = 0;
  const blank = initBlank({ ...el, retry: async () => { tries++; } });
  blank('none');
  assert.deepEqual([el.box.hidden, el.none.hidden, el.failed.hidden], [false, false, true]);
  blank('failed', { code: 'network', message: '无法连接', advice: '重新打开' });
  const again = button('重试', el.failed);
  assert.deepEqual([text('h2', el.failed), text('p', el.failed)], ['无法读取实例', 'ModAVD 后台程序未响应，请重试']);
  again.focus();
  await click(again);
  blank('failed', { code: 'internal', message: 'E 盘不可用', advice: '请重新连接' });
  assert.deepEqual([tries, p.focused() === again, text('p', el.failed)], [1, true, 'E 盘不可用\n请重新连接']);
  blank('');
  assert.equal(el.box.hidden, true);
  el.box.remove();
});

// ---- 批量设置
const dock = () => one('.dock', page);
const cardOf = (i) => allCards().find((c) => c.i === i).el;
const select = async (...l) => { if (!isPicking()) await click(pickButton); for (const i of l) await click(cardOf(i)); };
const batchPage = async (...l) => { await select(...l); await click(button('批量设置', dock())); };
const sum = () => foot() && [foot().querySelector('b').textContent, foot().querySelector('small').hidden ? '' : foot().querySelector('small').textContent];
const undo = (label) => button(`撤销对「${label}」的修改`);
const mixed = (label) => all('.line').find((x) => x.querySelector('.line-name').textContent.startsWith(label)).querySelectorAll('.mixed').some((x) => !x.inHidden());

test('批量设置 is there while something is picked, says how many, and closes with 多选', async () => {
  await start(next(0), next(1));
  await select();
  assert.equal(isOff(button('批量设置', dock())), true);
  await select(0);
  await click(button('批量设置', dock()));
  assert.deepEqual([text('.pane-title'), button('批量设置', dock()).getAttribute('aria-expanded')], ['批量设置已选择 1 台', 'true']);
  await click(cardOf(1));
  assert.equal(text('.pane-title'), '批量设置已选择 2 台');
  await click(cardOf(0));
  await click(cardOf(1));
  assert.equal(text('.none'), '请先在左侧选择实例');
  await click(button('完成', dock()));
  assert.deepEqual([paneAt(), isPicking()], [null, false]);
  assert.equal(openPane({ kind: 'batch' }), false);
});

test('what differs says so; the lists have what all of them can have; what only some have says that', async () => {
  await start(next(0), inst(1, { config: { memory_mb: 4096, orientation: 'portrait', app_keepalive: true } }));
  await batchPage(0, 1);
  assert.deepEqual([list('内存').value, list('内存').querySelector('option').textContent, list('处理器').value], ['', '多个值', '6']);
  assert.deepEqual([values(list('内存')), values(list('处理器')), values(list('帧率'))], [['3072', '4096', '5120', '6144', '8192'], ['2', '4', '6'], ['15', '30', '60']]);
  assert.deepEqual([list('分辨率').value, list('分辨率').querySelector('option').textContent], ['', '多个值']);
  assert.deepEqual([flip('保持应用运行').getAttribute('aria-checked'), flip('保持应用运行').getAttribute('role')], ['mixed', 'checkbox']);
  assert.ok(notes().includes('不适用于安卓 14 实例'));
  assert.equal(!!foot(), false, 'nothing is changed yet');
  await click(cardOf(0));
  assert.equal(!!flip('智能优化内存'), false);
  assert.deepEqual([flip('保持应用运行').getAttribute('aria-checked'), flip('保持应用运行').getAttribute('role')], ['true', 'switch']);
});

test('only what was touched is sent, and only to the ones that have it differently', async () => {
  await start(next(0, ON), next(1, { config: { memory_mb: 4096, dpi_setting: 320 } }), inst(2, { config: { resolution: 1080, dpi_setting: 400 } }), next(3));
  await batchPage(0, 1, 2);
  await pick('内存', 4096);
  await pick('分辨率', '1080');
  await click(flip('智能优化内存'));
  assert.deepEqual(sum(), ['3 台：内存 4 GB，分辨率 1080p，显示大小 280，智能优化内存：已开启', '1 台正在运行，下次开机后生效']);
  assert.ok(notes().includes(T.set.resTip));
  await click(button('保存', foot()));
  assert.deepEqual(patches(), [
    [0, { memory_mb: 4096, resolution: 1080, dpi: 280, smart_memory_optimization: true }],
    [1, { resolution: 1080, dpi: 280, smart_memory_optimization: true }],
    [2, { memory_mb: 4096 }], // Android 14, and its own density stays
  ]);
  assert.deepEqual([said(), !!foot(), isPicking()], ['已修改 3 台，其中 1 台重启后生效', false, true]);
});

test('the words for every setting; the arrow takes one back, 不保存 all of them', async () => {
  await start(next(0), next(1));
  await batchPage(0, 1);
  assert.equal(!!undo('处理器'), false);
  await pick('处理器', 4);
  await pick('帧率', 30);
  await pick('分辨率', '720t');
  await pick('显示大小（DPI）', 320);
  await choose('声音', '窗口打开时');
  await click(flip('保持应用运行'));
  assert.equal(sum()[0], '2 台：处理器 4 核，显示大小 320，竖屏，帧率 30 帧，声音：窗口打开时，保持应用运行：已开启');
  await click(undo('处理器'));
  assert.deepEqual([list('处理器').value, p.focused() === list('处理器'), !!undo('处理器')], ['6', true, false]);
  await click(undo('声音'));
  assert.equal(sum()[0], '2 台：显示大小 320，竖屏，帧率 30 帧，保持应用运行：已开启');
  await click(button('不保存', foot()));
  assert.deepEqual([!!foot(), list('分辨率').value, patches()], [false, '720', []]);
  await pick('处理器', 4);
  await pick('处理器', 6);
  assert.equal(!!foot(), false, 'the same as before is no change');
});

test('a value that an instance picked later cannot have is chosen again before anything is saved, and never sent to it', async () => {
  const old = inst(1, { config: { memory_mb: 4096, cpu: 4 } });
  await start(next(0), old);
  await batchPage(0);
  await pick('帧率', 90);
  await click(cardOf(1));
  assert.deepEqual([list('帧率').value, list('帧率').querySelector('option').textContent, values(list('帧率'))], ['', '请重新选择', ['15', '30', '60']]);
  assert.deepEqual([sum(), isOff(button('保存', foot()))], [['部分所选实例不支持已选择的值，请重新选择「帧率」', ''], true]);
  await click(button('保存', foot()));
  assert.deepEqual(patches(), []);
  // without the one it counts again; with it another one is chosen
  await click(cardOf(1));
  assert.deepEqual([list('帧率').value, sum()[0], isOff(button('保存', foot()))], ['90', '1 台：帧率 90 帧', false]);
  await click(cardOf(1));
  await pick('帧率', 30);
  assert.equal(sum()[0], '2 台：帧率 30 帧');
  await click(button('保存', foot()));
  assert.deepEqual(patches(), [[0, { fps: 30 }], [1, { fps: 30 }]]);
});

test('the same for the memory and the processor, all named; the arrow takes one back, and the rest can be saved', async () => {
  await start(next(0), inst(1, { config: { memory_mb: 4096, cpu: 4 } }));
  await batchPage(0);
  await pick('内存', 1536);
  await pick('处理器', 3);
  await pick('分辨率', '720t');
  await click(cardOf(1));
  assert.equal(sum()[0], '部分所选实例不支持已选择的值，请重新选择「处理器」「内存」');
  await click(undo('内存'));
  assert.equal(sum()[0], '部分所选实例不支持已选择的值，请重新选择「处理器」');
  await click(undo('处理器'));
  await click(button('保存', foot()));
  assert.deepEqual(patches(), [[0, { orientation: 'portrait' }], [1, { orientation: 'portrait' }]]);
});

test('保存 in the bar leads to what has to be chosen again; nothing is saved and nothing starts', async () => {
  await start(next(0), inst(1));
  await batchPage(0);
  await pick('帧率', 90);
  await click(host.querySelector('.pane-x'));
  await click(cardOf(1));
  await click(button('开机', dock()));
  assert.equal(asked(), '1 项修改尚未保存不保存保存');
  await click(button('保存', dock()));
  assert.deepEqual([patches(), posts(), asked(), isPicking(), paneAt()?.kind, p.focused() === list('帧率')], [[], [], '', true, 'batch', true]);
});

test('one that is refused is named with the reason, the others are saved, and 保存 tries it again', async () => {
  await start(next(0), next(1), next(2));
  await batchPage(0, 1, 2);
  server.refuse['PATCH /api/instances/1'] = '正在复制';
  await pick('处理器', 2);
  await click(button('保存', foot()));
  assert.equal(said(), '无法保存「实例 1」的设置｜实例 1：正在复制\n已修改 2 台');
  assert.equal(sum()[0], '1 台：处理器 2 核');
  server.refuse = {};
  server.sent.length = 0;
  await click(button('保存', foot()));
  assert.deepEqual([patches(), !!foot()], [[[1, { cpu: 2 }]], false]);
  await pick('处理器', 4);
  for (const i of [0, 2]) server.refuse[`PATCH /api/instances/${i}`] = '不行';
  await click(button('保存', foot()));
  assert.match(said(), /2 台的设置无法保存｜实例 0：不行\n实例 2：不行\n已修改 1 台/);
});

test('an instance that is being made, was not finished, or is of an unknown version is left alone', async () => {
  await start(next(0), next(1, { status: 'create_failed' }), inst(2, { engine: 'other', engine_caps: { known: false, disk: {} } }));
  await batchPage(1, 2);
  assert.deepEqual([text('.none'), !!list('内存')], [T.batch.cant, false]);
  await click(cardOf(0));
  await pick('处理器', 2);
  await click(button('保存', foot()));
  assert.deepEqual(patches().map(([i]) => i), [0]);
});

test('卡片大小 is done at once for all that are picked, with 撤销; not in the list', async () => {
  await start(next(0), next(1), next(2));
  adopt({ mode: 'free', sizes: { 0: 'S' } });
  await batchPage(0, 1);
  assert.equal(chosen('卡片大小'), undefined);
  await choose('卡片大小', '大');
  assert.deepEqual([desk.sizes, said()], [{ 0: 'L', 1: 'L' }, '2 张卡片的大小已改为「大」']);
  p.receipt().acts[0].run();
  await settle();
  assert.deepEqual(desk.sizes, { 0: 'S' });
  adopt({ mode: 'list' });
  await change(0, {});
  assert.equal(all('.radios').some((x) => x.getAttribute('aria-label') === '卡片大小'), false);
});

test('立即重启 asks first; each shuts down and starts again in the way it was running', async () => {
  await start(next(0, ON), next(1, { ...ON, window: false }), next(2));
  await batchPage(0, 1, 2);
  await pick('处理器', 2);
  await click(button('保存', foot()));
  const again = p.receipt().acts[0];
  assert.deepEqual([said(), again.text], ['已修改 3 台，其中 2 台重启后生效', '立即重启']);
  const question = () => collect({}).find((x) => x.key === 'ask');
  again.run();
  assert.deepEqual([question().title, question().word, question().text, question().acts.map((a) => a.text)], ['将重启 2 台实例', '请先保存游戏进度', '约需几分钟', ['重启', '取消']]);
  question().acts[1].run();
  assert.deepEqual([question(), posts()], [undefined, []]);
  again.run();
  question().acts[0].run();
  await settle();
  assert.deepEqual(posts(), [['/api/instances/0/stop', { force: false }], ['/api/instances/1/stop', { force: false }]]);
  await change(0, OFF);
  over(0, 'stop', { state: 'done', result: {} });
  over(1, 'stop', { state: 'failed', error: { message: '超时' } });
  for (let k = 0; k < 20; k++) await null; // no frame is drawn while the window is minimized
  assert.deepEqual(posts().slice(2), [['/api/instances/0/start', {}]], 'one that did not shut down is not started');
  await change(1, OFF);
  assert.equal(question(), undefined);
});

test('the one without a window starts without one; one that could not start again is not offered', async () => {
  await start(next(0, { ...ON, window: false }), inst(1, ON));
  S.check = { ready: true, engine_checks: [{ kind: 'next', ready: true }, { kind: 'classic', ready: false, missing: ['system-image'] }] };
  await batchPage(0, 1);
  await pick('处理器', 2);
  await click(button('保存', foot()));
  p.receipt().acts[0].run();
  const question = collect({}).find((x) => x.key === 'ask');
  assert.equal(question.title, '将重启 1 台实例');
  question.acts[0].run();
  await settle();
  over(0, 'stop', { state: 'done', result: {} });
  await settle();
  assert.deepEqual(posts(), [['/api/instances/0/stop', { force: false }], ['/api/instances/0/start', { headless: true }]]);
});

// ---- not saved yet, and something else was clicked (7-12)
const asked = () => { const row = all('.dock-row', dock())[0]; return row.getAttribute('role') === 'alertdialog' ? row.textContent : ''; };

test('完成, 开机 and 关机 with changes that are not saved: first the question, then what was clicked', async () => {
  await start(next(0), next(1));
  await batchPage(0, 1);
  await pick('处理器', 2);
  await pick('帧率', 30);
  await click(host.querySelector('.pane-x'));
  assert.equal(button('批量设置', dock()).classList.contains('is-dotted'), true, 'seen while the panel is closed');
  await click(button('完成', dock()));
  assert.deepEqual([asked(), isPicking()], ['2 项修改尚未保存不保存保存', true]);
  await key(p.focused(), 'Escape');
  assert.deepEqual([asked(), isPicking()], ['', true], 'Escape goes back');
  await click(button('开机', dock()));
  assert.deepEqual([asked() !== '', posts()], [true, []]);
  await click(button('保存', dock()));
  assert.deepEqual([patches().length, posts().map(([path]) => path), isPicking()], [2, ['/api/instances/0/start', '/api/instances/1/start'], false]);
});

test('Escape answers the question first, also while the panel is open beside it', async () => {
  await start(next(0), next(1));
  await batchPage(0, 1);
  await pick('处理器', 2);
  await click(button('完成', dock()));
  await key(p.focused(), 'Escape');
  assert.deepEqual([asked(), paneAt()?.kind, isPicking(), sum()[0]], ['', 'batch', true, '2 台：处理器 2 核']);
  await key(p.focused(), 'Escape');
  assert.deepEqual([paneAt(), isPicking()], [null, true], 'then the panel');
});

test('不保存 goes on without them; what could not be saved keeps 多选 on', async () => {
  await start(next(0, ON), next(1, ON));
  await batchPage(0, 1);
  await pick('处理器', 2);
  await click(button('关机', dock()));
  await click(button('不保存', dock()));
  assert.deepEqual([patches(), posts().length, isPicking()], [[], 2, false]);
  S.jobs.clear();
  server.sent.length = 0;
  await change(0, {});
  await batchPage(0, 1);
  server.refuse['PATCH /api/instances/1'] = '正在复制';
  await pick('处理器', 2);
  await click(button('完成', dock()));
  await click(button('保存', dock()));
  assert.deepEqual([asked(), isPicking(), sum()[0]], ['', true, '1 台：处理器 2 核']);
});

test('the second click of a double click on 关机 does not answer the question it has brought up', async () => {
  await start(next(0, ON), next(1, ON));
  await batchPage(0, 1);
  await pick('处理器', 2);
  await click(button('关机', dock()));
  for (const words of ['不保存', '保存']) fire(button(words, dock()), 'click'); // no time has passed
  await settle();
  assert.deepEqual([asked() !== '', patches(), posts(), sum()[0]], [true, [], [], '2 台：处理器 2 核']);
  await click(button('不保存', dock()));
  assert.equal(posts().length, 2);
});

test('set back to what they have it is no change for one picked later; a density chosen with a resolution stays', async () => {
  await start(next(0), next(1, { config: { cpu: 4, dpi_setting: 320 } }));
  await batchPage(0);
  await pick('处理器', 4);
  await pick('处理器', 6);
  await click(cardOf(1));
  assert.deepEqual([list('处理器').value, !!foot()], ['', false], 'the two differ, and nothing is changed');
  await click(cardOf(1));
  await pick('分辨率', '1080');
  await pick('显示大小（DPI）', 240);
  await click(undo('分辨率'));
  await click(cardOf(1));
  assert.equal(!!foot(), false, 'nor is the density that came with a resolution, when that is taken back');
  await click(cardOf(1));
  await pick('分辨率', '1080');
  await pick('显示大小（DPI）', 240);
  await click(button('保存', foot()));
  assert.deepEqual(patches(), [[0, { resolution: 1080, dpi: 240 }]]);
});

test('智能优化内存 alone does not wait for the next start of one that runs', async () => {
  await start(next(0, ON));
  await batchPage(0);
  await click(flip('智能优化内存'));
  assert.deepEqual(sum(), ['1 台：智能优化内存：已开启', '']);
  await pick('处理器', 2);
  assert.equal(sum()[1], '1 台正在运行，下次开机后生效');
});

test('多选 hides the card that is being filled in and gives it back; 新建实例 ends 多选, after the same question', async () => {
  await start(next(0), next(1));
  await open();
  await type(name(), '甲');
  await click(button('全部选项', card()));
  await click(pickButton);
  assert.deepEqual([!!card(), paneAt()], [false, null]);
  await click(button('完成', dock()));
  assert.equal(name().value, '甲');
  await batchPage(0);
  await pick('处理器', 2);
  leavePicking(openDraft);
  await settle();
  assert.ok(asked());
  await click(button('不保存', dock()));
  assert.deepEqual([isPicking(), paneAt(), name().value], [false, null, '甲']);
});

// The catalog has one English per text: where the number can be 1, it stands after what it counts.
test('in English, 批量设置 reads right with a count of one', () => {
  const en = JSON.parse(readFileSync(new URL('../internal/i18n/locales/en/web.json', import.meta.url), 'utf8'));
  for (const key of ['将重启 {n} 台实例', '处理器 {n} 核', '已修改 {n} 台，其中 {on} 台重启后生效']) assert.doesNotMatch(en[key].replace(/\{\w+\}/g, '1'), /\b1 (\w+s\b|of them take\b)/, key);
});

test('turning the same resolution keeps a DPI chosen before it: a new instance and several', async () => {
  await start(next(0), next(1));
  await open();
  await click(button('全部选项', card()));
  await pick(T.set.dpi, 320);
  await pick(T.set.res, '1080t');
  assert.equal(list(T.set.dpi).value, '320');
  await click(host.querySelector('.pane-x'));
  await batchPage(0, 1);
  await pick(T.set.dpi, 320);
  await pick(T.set.res, '720t');
  await click(button('保存', foot()));
  assert.deepEqual(patches(), [[0, { dpi: 320, orientation: 'portrait' }], [1, { dpi: 320, orientation: 'portrait' }]]);
});

test('the create panel submits custom pixels without a preset or forced density', async () => {
  await start(next(0));
  await open();
  await click(button('全部选项', card()));
  await pick(T.set.res, 0);
  const field = (key) => all('.input').find((el) => el.getAttribute('aria-label') === T.set[key]);
  await type(field('width'), '1024');
  await type(field('height'), '600');
  assert.equal(list(T.set.dpi).value, '240');
  server.answer[CREATE] = { job: made(1) };
  await click(host.querySelector('.pane-x'));
  await click(main());
  assert.deepEqual(sent(), [{ memory_mb: 6144, cpu: 6, fps: 60, engine: 'next', width: 1024, height: 600 }]);
});
