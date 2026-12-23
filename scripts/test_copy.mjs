// node --test scripts/test_copy.mjs: the texts of the page (js/copy.js) against the rules a machine can check in
// docs/ui-text.md, and whether each one is used.
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { test } from 'node:test';
import { T } from '../internal/ui/web/js/copy.js';

const web = new URL('../internal/ui/web/', import.meta.url);
const HOLE = '\u0001'; // stands for a name or a number in a text
const holes = (n) => Array.from({ length: n }, () => HOLE);
// [id, text] of every text, those in groups included (strip.group.starting). A text that takes the names of several
// instances is looked at with one and with two of them.
const flat = (part, path = '') => Object.entries(part).flatMap(([key, value]) => {
  if (typeof value === 'function') return [value(...holes(Math.max(1, value.length))), ...(path === 'done.' && value.length === 1 ? [value(holes(2))] : [])].map((text) => [path + key, text]);
  return typeof value === 'object' ? flat(value, `${path}${key}.`) : [[path + key, value]];
});
const texts = flat(T);

// words of the spoken language, and what this page calls differently
const SPOKEN = /好了|掉了|没|开着|关着|开起来|开不了|关不了|用不了|连不上|打不开|装不上|(?<!查)看(原因|办法|详情|占用)|装好|卸掉|关掉|去掉|删掉|清掉|换成|改成|接着|走代理|哪台|这台(?!电脑)|那台|几台|弄|搬|拿|腾出|试试|看看|一下|自己|别(?=在|用|让|把)|不让|怎么|咱|呗|啦|吧(?=$|。)|呢(?=$|。)|就能|就行|也行|都行|搞|老是|没事/;
const NOT_OURS = ['目录', '数据盘', '无头', '整理磁盘', '保活', '创建', '登陆', '帐号', '其它', '扫码'];

test('the texts follow the writing rules', () => {
  const wrong = [];
  for (const [id, text] of texts) {
    const say = (rule) => wrong.push(`${id}: ${rule}: ${text.replaceAll(HOLE, '{…}')}`);
    assert.equal(typeof text, 'string', id);
    if (SPOKEN.test(text)) say(`F, spoken: ${SPOKEN.exec(text)[0]}`);
    if (text !== '知道了' && /了(?=[，。；「」）]|$)/.test(text)) say('F, 了');
    if (/我们|您/.test(text)) say('B3');
    if (/[！!]|抱歉|对不起/.test(text)) say('B4');
    if (text.split(/[。；]/).some((s) => (s.match(/请/g) || []).length > 1)) say('B5, two 请 in a sentence');
    for (const word of NOT_OURS) if (text.includes(word)) say(`E, ${word}`);
    const stops = (text.match(/。/g) || []).length;
    if (stops === 1 && text.endsWith('。')) say('G1, one sentence takes no full stop');
    if (stops && !text.endsWith('。')) say('G1, two sentences: each takes one');
    if (/[\u4e00-\u9fff][A-Za-z0-9]|[A-Za-z0-9][\u4e00-\u9fff]/.test(text)) say('G3, a space between Chinese and Latin or digits');
    if (/[两三四五六七八九十][台个次种项步分秒条]/.test(text)) say('G4, digits');
    if (/…/.test(text) && id !== 'menu.apk') say('G5, no ellipsis but where a file is chosen next');
    if (/[\u4e00-\u9fff][,;:?()]/.test(text)) say('G, full-width punctuation');
    if (/^(act|st)\./.test(id) && [...text].length > 8) say('H1, too long for a button or a state');
  }
  assert.deepEqual(wrong, []);
});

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

test('index.html has no words of its own', () => {
  const html = readFileSync(new URL('index.html', web), 'utf8').replace(/<!--[\s\S]*?-->/g, '');
  assert.doesNotMatch(html, /[\u4e00-\u9fff]/);
});
