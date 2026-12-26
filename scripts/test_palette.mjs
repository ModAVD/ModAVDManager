// node --test scripts/test_palette.mjs: the colour variables (tokens.css) and the interface colour (palette.js).
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { test } from 'node:test';
import { NAMES, PRESETS, GRID, DEFAULT, byId, chipOf, contrast, derive, ofHex, over, parse } from '../internal/ui/web/js/palette.js';

const web = new URL('../internal/ui/web/', import.meta.url);
const tokens = readFileSync(new URL('tokens.css', web), 'utf8').replaceAll('\r\n', '\n').replace(/\/\*[\s\S]*?\*\//g, '');

const block = (selector) => {
  const at = tokens.indexOf(selector + ' {');
  assert.notEqual(at, -1, selector);
  return tokens.slice(at + selector.length + 2, tokens.indexOf('}', at));
};
const variables = (body) => Object.fromEntries([...body.matchAll(/(--[\w-]+):\s*([^;]+);/g)].map((m) => [m[1], m[2].trim()]));
const LIGHT = variables(block(':root'));
const DARK = { ...LIGHT, ...variables(block(':root[data-theme="dark"]')) };
const THEMES = [['light', LIGHT, false], ['dark', DARK, true]];

const rgb = (values, name) => {
  const v = parse(values[name]);
  assert.ok(v, `${name}: ${values[name]}`);
  return v;
};
// a tint lies on a card
const ground = (values, name) => {
  const v = rgb(values, name);
  return over(v.rgb, v.a, rgb(values, '--tile').rgb);
};

test('the dark values are the same whether the system or the user asked for them', () => {
  const lines = (body) => body.split('\n').map((l) => l.trim()).filter(Boolean);
  assert.deepEqual(lines(block(':root:not([data-theme="light"])')), lines(block(':root[data-theme="dark"]')));
});

test('every colour an interface colour changes is a plain value in both themes', () => {
  for (const [theme, values] of THEMES) {
    for (const name of NAMES) {
      assert.ok(values[name], `${theme} ${name} is not in tokens.css`);
      if (name.startsWith('--shadow')) assert.match(values[name], /rgba\(\d+, \d+, \d+, [\d.]+\)/);
      else assert.ok(parse(values[name]), `${theme} ${name}: ${values[name]}`);
    }
  }
});

test('no style sheet and no module uses a variable that is not defined', () => {
  const css = tokens + readFileSync(new URL('app.css', web), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');
  const defined = new Set([...css.matchAll(/(?<![\w-])(--[\w-]+)\s*:/g)].map((m) => m[1]));
  const files = readdirSync(new URL('js/', web)).map((f) => [f, readFileSync(new URL('js/' + f, web), 'utf8')]);
  for (const [file, text] of [['css', css], ...files]) {
    for (const m of text.matchAll(/var\((--[\w-]+)|getPropertyValue\('(--[\w-]+)'\)/g)) assert.ok(defined.has(m[1] || m[2]), `${file}: ${m[1] || m[2]}`);
  }
});

test('the default colour changes nothing', () => {
  assert.equal(byId('').id, DEFAULT);
  assert.equal(byId(undefined).id, DEFAULT);
  for (const [, values, dark] of THEMES) assert.deepEqual(derive(values, byId(DEFAULT), dark), {});
});

test('a saved colour is a name, a hue with its chroma, or a code; anything else shows the default', () => {
  for (const p of [...PRESETS, ...GRID]) assert.equal(byId(p.id).id, p.id);
  assert.deepEqual(byId('208-100'), { id: '208-100', h: 208, c: 0.1 });
  assert.equal(byId('#2f6fde').id, '#2F6FDE');
  for (const junk of ['blue', '400-10', '20-900', '#12', '"><script>', 7, null, {}]) assert.equal(byId(junk).id, DEFAULT, String(junk));
  assert.equal(ofHex('2F6FDE').id, '#2F6FDE');
  assert.equal(ofHex('#2F6FD'), null);
  // a grey code is graphite of that lightness, not a colour with a hue out of rounding
  assert.ok(ofHex('#808080').c < 0.03);
});

test('text stays readable in every interface colour, in both themes', () => {
  const codes = ['#000000', '#FFFFFF', '#FFFF00', '#00FF00', '#0000FF', '#FF00FF', '#808080', '#2F6FDE'].map(ofHex);
  for (const p of [...PRESETS, ...GRID, ...codes]) {
    for (const [theme, base, dark] of THEMES) {
      const v = { ...base, ...derive(base, p, dark) };
      const at = `${p.id} ${theme}`;
      const c = (name) => rgb(v, name).rgb;
      const pairs = [
        ['--on-coral', c('--coral'), 4.5], ['--coral', c('--tile'), 3], // the main button, and a bar on a card
        ['--coral-ink', c('--desk'), 4.5], ['--coral-ink', ground(v, '--coral-tint'), 4.5], ['--coral-ink', ground(v, '--coral-tint-2'), 4.5],
        ['--ink', c('--tile'), 7], ['--ink', c('--desk'), 7],
        ['--ink-2', c('--tile'), 4.5], ['--ink-2', c('--panel'), 4.5], ['--ink-2', c('--desk'), 4.5], ['--ink-2', c('--well'), 4.5],
        ['--ink-3', c('--tile'), 4.5], ['--ink-3', c('--panel'), 4.5],
        ['--alarm', ground(v, '--alarm-tint'), 4.5], ['--warn', ground(v, '--warn-tint'), 4.5], ['--ok', ground(v, '--ok-tint'), 4.5],
        ['--on-alarm', c('--alarm'), 4.5],
      ];
      for (const [text, under, least] of pairs) {
        const got = contrast(c(text), under);
        assert.ok(got >= least, `${at}: ${text} has ${got.toFixed(2)}, not ${least}`);
      }
    }
  }
});

test('black is as dark as the darkest grey, not the lightness of the default colour', () => {
  for (const [theme, base, dark] of THEMES) {
    const light = (id) => rgb({ ...base, ...derive(base, byId(id), dark) }, '--coral').rgb.reduce((a, b) => a + b);
    assert.ok(Math.abs(light('#000000') - light('#010101')) < 0.1, theme);
  }
});

test('an error keeps its colour whatever is picked', () => {
  for (const p of [...PRESETS, ...GRID]) for (const [, base, dark] of THEMES) for (const name of Object.keys(derive(base, p, dark))) assert.doesNotMatch(name, /alarm|warn|--ok/);
});

test('a swatch shows the main colour it stands for', () => {
  assert.deepEqual(chipOf(LIGHT, byId(DEFAULT), false), { fill: LIGHT['--coral'], tick: LIGHT['--on-coral'] });
  const sea = derive(LIGHT, byId('sea'), false);
  assert.deepEqual(chipOf(LIGHT, byId('sea'), false), { fill: sea['--coral'], tick: sea['--on-coral'] });
});
