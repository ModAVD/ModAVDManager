// node --test scripts/test_phone_copy.mjs: the texts of the phone page (internal/ui/phone/web/js/copy.js): the Chinese ones
// against docs/ui-text.md, both languages with the same keys, each text used, and no words anywhere else.
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { test } from 'node:test';
import { TEXTS, languageOf } from '../internal/ui/phone/web/js/copy.js';
import { flat, mistakes } from './copy_rules.mjs';

const web = new URL('../internal/ui/phone/web/', import.meta.url);
const scripts = readdirSync(new URL('js/', web)).filter((f) => f !== 'copy.js');
const read = (f) => readFileSync(new URL(f, web), 'utf8');
const bare = (js) => js.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^:'"`])\/\/[^\n]*/g, '$1');

test('the Chinese texts follow the writing rules', () => assert.deepEqual(mistakes(flat(TEXTS.zh)), []));

test('both languages have the same texts, with the same things to fill in', () => {
  const shape = (part) => Object.fromEntries(Object.entries(part).map(([k, v]) => [k, typeof v === 'object' ? shape(v) : typeof v === 'function' ? v.length : 'text']));
  assert.deepEqual(shape(TEXTS.en), shape(TEXTS.zh));
  for (const [id, text] of flat(TEXTS.en)) {
    assert.doesNotMatch(text, /[\u3000-\u9fff\uff00-\uffef]/, id);
    assert.ok(text.trim(), id);
  }
});

test('every text is used, and every text a module asks for is there', () => {
  const used = new Set();
  const whole = new Set();
  for (const f of scripts) {
    for (const m of bare(read('js/' + f)).matchAll(/(?<![\w$.])T\.(\w+)(?:\.(\w+)|(\[))/g)) {
      assert.ok(TEXTS.zh[m[1]], `${f}: T.${m[1]}`);
      if (m[3]) { whole.add(m[1]); continue; }
      assert.ok(TEXTS.zh[m[1]][m[2]], `${f}: T.${m[1]}.${m[2]}`);
      used.add(`${m[1]}.${m[2]}`);
    }
  }
  assert.deepEqual(flat(TEXTS.zh).map(([id]) => id).filter((id) => !used.has(id) && !whole.has(id.split('.')[0])), []);
});

test('no words outside copy.js', () => {
  for (const f of ['index.html', ...scripts.map((f) => 'js/' + f)]) assert.doesNotMatch(bare(read(f)).replace(/<!--[\s\S]*?-->/g, ''), /[\u4e00-\u9fff]/, f);
});

test('the language is the phone\'s first one', () => {
  for (const tags of ['zh-CN', 'zh', ['zh-Hant-TW', 'en'], 'ZH-hk']) assert.equal(languageOf(tags), 'zh', String(tags));
  for (const tags of ['en-US', ['en', 'zh-CN'], ['ja'], 'zhuang', '', undefined, []]) assert.equal(languageOf(tags), 'en', String(tags));
});
