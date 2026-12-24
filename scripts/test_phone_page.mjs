// node --test scripts/test_phone_page.mjs: the files of the phone page (internal/ui/phone/web): its colours are the desktop
// page's, it runs under the strict CSP of the phone port, and nothing of the desktop page or for development is in it.
import assert from 'node:assert/strict';
import { existsSync, readFileSync, readdirSync } from 'node:fs';
import { test } from 'node:test';

const web = new URL('../internal/ui/phone/web/', import.meta.url);
const read = (f, base = web) => readFileSync(new URL(f, base), 'utf8').replaceAll('\r\n', '\n');
const files = readdirSync(web, { recursive: true, withFileTypes: true }).filter((e) => e.isFile())
  .map((e) => (e.parentPath.replaceAll('\\', '/') + '/' + e.name).split('/phone/web/').pop().replace(/^\/+/, ''));
const scripts = files.filter((f) => f.endsWith('.js'));
const bare = (text) => text.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^:'"`])\/\/[^\n]*/g, '$1');
const tokens = read('css/tokens.css').replace(/\/\*[\s\S]*?\*\//g, '');
const css = tokens + read('css/phone.css').replace(/\/\*[\s\S]*?\*\//g, '');

const block = (text, selector) => {
  const at = text.indexOf(selector + ' {');
  assert.notEqual(at, -1, selector);
  return text.slice(at + selector.length + 2, text.indexOf('}', at));
};
const variables = (body) => Object.fromEntries([...body.matchAll(/(--[\w-]+):\s*([^;]+);/g)].map((m) => [m[1], m[2].trim()]));

test('the colours are the ones of the desktop page', () => {
  const desktop = read('../../web/tokens.css').replace(/\/\*[\s\S]*?\*\//g, '');
  const OWN = ['--move']; // of this page only
  for (const [ours, theirs] of [[block(tokens, ':root'), block(desktop, ':root')], [block(tokens, '[data-theme="dark"]'), block(desktop, ':root[data-theme="dark"]')]]) {
    const want = variables(theirs);
    for (const [name, value] of Object.entries(variables(ours))) if (!OWN.includes(name)) assert.equal(value, want[name], name);
  }
  // a colour that is taken in light and forgotten in dark would show the light one
  const light = Object.keys(variables(block(tokens, ':root')));
  const dark = variables(block(tokens, '[data-theme="dark"]'));
  const theirDark = variables(block(desktop, ':root[data-theme="dark"]'));
  assert.deepEqual(light.filter((name) => name in theirDark && !(name in dark)), []);
  assert.deepEqual(variables(tokens.slice(tokens.indexOf('@media'), tokens.indexOf('[data-theme="dark"]'))), dark, 'the phone\'s dark, and the dark part');
});

test('every variable that is used is defined, and the other way round', () => {
  const all = [css, ...scripts.map((f) => bare(read(f)))].join('\n');
  const defined = new Set([...css.matchAll(/(?<![\w-])(--[\w-]+)\s*:/g)].map((m) => m[1]));
  const set = new Set([...all.matchAll(/'(--[\w-]+)'/g)].map((m) => m[1])); // by a script
  const used = new Set([...all.matchAll(/var\((--[\w-]+)|getPropertyValue\('(--[\w-]+)'\)/g)].map((m) => m[1] || m[2]));
  assert.deepEqual([...used].filter((name) => !defined.has(name) && !set.has(name)), []);
  assert.deepEqual([...defined].filter((name) => !used.has(name)), []);
});

test('nothing the CSP of the phone port refuses', () => {
  const html = read('index.html').replace(/<!--[\s\S]*?-->/g, '');
  assert.doesNotMatch(html, /<script(?![^>]*\ssrc=)|<style|\sstyle=|\son\w+=|javascript:/i);
  for (const f of scripts) {
    const text = bare(read(f));
    assert.doesNotMatch(text, /\beval\(|new Function|\sstyle="|setAttribute\('style'|insertAdjacentHTML|document\.write|\bstyle:/, f);
    assert.doesNotMatch(text, /https?:\/\/(?!www\.w3\.org\/)/, f);
  }
  assert.doesNotMatch(css, /@import|url\(/);
});

test('all it asks for is there, and nothing else is in the folder', () => {
  const asked = new Set(['index.html']);
  for (const m of [read('index.html'), ...scripts.map((f) => read(f))].join('\n').matchAll(/["'`]\/p\/([\w/.-]+)["'`]/g)) asked.add(m[1]);
  for (const f of scripts) for (const m of read(f).matchAll(/from '\.\/([\w-]+\.js)'/g)) asked.add('js/' + m[1]);
  assert.deepEqual([...asked].filter((f) => !existsSync(new URL(f, web))), []);
  assert.deepEqual(files.filter((f) => !asked.has(f)), []); // the mock computer of ../dev above all
  for (const f of files.filter((f) => /\.(js|html)$/.test(f))) assert.doesNotMatch(read(f), /mock|__phone|\/dev\//, f);
});

test('what a module takes from another one is there, and is used', () => {
  const names = (list) => list.split(',').map((x) => x.trim()).filter(Boolean);
  const own = Object.fromEntries(scripts.map((f) => [f, bare(read(f))]));
  const given = Object.fromEntries(Object.entries(own).map(([f, s]) => [f, new Set([...s.matchAll(/^export (?:async )?(?:function|const|let|class) ([\w$]+)/gm)].map((m) => m[1]))]));
  const taken = new Set();
  for (const [f, s] of Object.entries(own)) {
    for (const m of s.matchAll(/import \{([^}]*)\} from '\.\/([\w-]+\.js)';/g)) {
      for (const name of names(m[1])) {
        assert.ok(given['js/' + m[2]]?.has(name), `${f}: ${name} of ${m[2]}`);
        assert.match(s.replace(m[0], ''), new RegExp(`(?<![\\w$.])${name.replace('$', '\\$')}\\b|\\.\\.\\.${name}\\b`), `${f}: ${name} is not used`);
        taken.add(`js/${m[2]} ${name}`);
      }
    }
  }
  const tests = readdirSync(new URL('./', import.meta.url)).filter((f) => /^test_phone_.*\.mjs$/.test(f)).map((f) => read(f, new URL('./', import.meta.url))).join('\n');
  const idle = Object.entries(given).flatMap(([f, set]) => [...set].filter((name) => !taken.has(`${f} ${name}`) && !new RegExp(`\\b${name}\\b`).test(tests)).map((name) => `${f} ${name}`));
  assert.deepEqual(idle, []);
});

test('every icon that is asked for is drawn', () => {
  const drawn = new Set([...read('js/dom.js').matchAll(/^ {2}(\w+): /gm)].map((m) => m[1]));
  const asked = new Set();
  for (const f of scripts) {
    for (const m of bare(read(f)).matchAll(/\bicon\('(\w+)'\)|\bicon\([^()]*\? '(\w+)' : '(\w+)'\)|\b(?:button|key)\('[^']*', [^,]+, '(\w+)'/g)) for (const name of m.slice(1)) if (name) asked.add(name);
  }
  assert.ok(asked.size > 10);
  assert.deepEqual([...asked].filter((name) => !drawn.has(name)), []);
});

test('under an upright picture there is room for one line about viewing only', () => {
  // js/geometry.js leaves 108 px there: 12 above and 16 below the box, 18 inside it on both sides, and a line
  assert.match(css, /\.m-rotor\[data-tall\] \.m-con \.m-ro span \{ display: none; \}/);
  assert.match(read('js/geometry.js'), /typing \? 140 : 108/);
});

test('it is for the phone and the computer in one network, and offers no other way in', () => {
  for (const f of files.filter((f) => /\.(js|css|html)$/.test(f))) assert.doesNotMatch(read(f), /\bvpn\b|remote access|networking app|远程|组网|公网/i, f);
});
