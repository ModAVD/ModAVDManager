// node --test scripts/test_copy.mjs: the texts of the page (js/copy.js) against the rules a machine can check in
// docs/ui-text.md, and whether each one is used.
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { test } from 'node:test';
import { T } from '../internal/ui/web/js/copy.js';
import { flat, mistakes } from './copy_rules.mjs';
import { request } from '../internal/ui/web/js/api.js';

test('an unrecognized error keeps its status in details, not the user message', async (t) => {
  const mock = t.mock.method(globalThis, 'fetch', async () => new Response('private response body', { status: 503 }));
  await assert.rejects(request('GET', '/test'), err =>
    err.status === 503 && err.code === 'http_503' && err.message === '操作失败，没能识别原因' && err.output === 'HTTP 503');
  mock.mock.mockImplementation(async () => Response.json({
    error: { code: 'not_ready', message: '实例未就绪', output: 'source detail', details: { reason: 'busy' } }
  }, { status: 409 }));
  await assert.rejects(request('GET', '/test'), err =>
    err.code === 'not_ready' && err.message === '实例未就绪' && err.details.reason === 'busy' && err.output === 'source detail');
});

const web = new URL('../internal/ui/web/', import.meta.url);
const texts = flat(T);

test('the texts follow the writing rules', () => assert.deepEqual(mistakes(texts), []));

test('every text is used, and every text a module asks for is there', () => {
  const files = ['index.html', ...readdirSync(new URL('js/', web)).filter((f) => f !== 'copy.js').map((f) => 'js/' + f)];
  const used = new Set();
  const whole = new Set(); // T.doing[kind]: any of them
  for (const file of files) {
    const text = readFileSync(new URL(file, web), 'utf8');
    for (const m of text.matchAll(/(?<![\w$.])T\.(\w+)(?:\.(\w+)|(\[))|data-copy(?:-label)?="(\w+)\.(\w+)"/g)) {
      const [section, key] = [m[1] || m[4], m[2] || m[5]];
      assert.ok(T[section], `${file}: T.${section}`);
      if (m[3]) whole.add(section);
      else {
        assert.ok(T[section][key], `${file}: T.${section}.${key}`);
        used.add(`${section}.${key}`);
      }
    }
  }
  const unused = texts.map(([id]) => id.split('.').slice(0, 2).join('.')).filter((id) => !used.has(id) && !whole.has(id.split('.')[0]));
  assert.deepEqual(unused, []);
});

// The catalog has one English per text: where the number can be 1, no plural noun stands after it.
test('in English, a count of one reads right', () => {
  const en = JSON.parse(readFileSync(new URL('../../i18n/locales/en/web.json', web), 'utf8'));
  for (const key of ['{n} 台正在开机', '{n} 台正在新建', '{n} 台正在关机']) assert.doesNotMatch(en[key].replace('{n}', '1'), /\b1 \w+s\b/, key);
});

test('macro dialogs use the shared copy catalog', () => {
  for (const file of ['keymap-macros', 'keymap-macro-commands', 'keymap-macro-steps', 'keymap-bindings']) {
    const source = readFileSync(new URL('js/' + file + '.js', web), 'utf8');
    assert.doesNotMatch(source, /\bt\(\s*['"`]/, file);
  }
});

test('index.html has no words of its own', () => {
  const html = readFileSync(new URL('index.html', web), 'utf8').replace(/<!--[\s\S]*?-->/g, '');
  assert.doesNotMatch(html, /[\u4e00-\u9fff]/);
});
