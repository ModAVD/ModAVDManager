// The page's colours: the theme (data-theme on <html>, none while it follows the system) and the interface colour
// (palette.js computes it). The back end keeps both for the Windows user (GET / PUT /api/theme) and writes them into the
// <html> tag it serves; first-paint.js paints from there before anything is shown. The page cannot keep them itself: its
// storage belongs to an address whose port changes at every start.
//
// Nothing here runs on import: the page's tests load modules that import this one without a document.

import { NAMES, byId, derive, chipOf } from './palette.js';

const DARK = '(prefers-color-scheme: dark)';
const base = {};
let color = '';

export function isDark() {
  const theme = document.documentElement.dataset.theme;
  return theme === 'dark' || (theme !== 'light' && matchMedia(DARK).matches);
}

// One theme's colours as tokens.css has them, read from the style sheet: what the elements show may be painted over.
function baseOf(dark) {
  const key = dark ? 'dark' : 'light';
  if (base[key]) return base[key];
  const selector = dark ? ':root[data-theme="dark"]' : ':root';
  const out = {};
  for (const sheet of document.styleSheets) {
    for (const rule of sheet.cssRules) {
      if (rule.selectorText !== selector) continue;
      for (const name of NAMES) {
        const value = rule.style.getPropertyValue(name).trim();
        if (value) out[name] = value;
      }
    }
  }
  return (base[key] = out);
}

export const currentColor = () => byId(color);

// onPaint: fn runs after every change of the colour or the theme, until the answer is called.
const watchers = new Set();
export function onPaint(fn) {
  watchers.add(fn);
  return () => watchers.delete(fn);
}

// paint shows the interface colour with this id (without one: the one already shown, after the theme changed).
export function paint(id = color) {
  color = id;
  const dark = isDark();
  const values = derive(baseOf(dark), byId(color), dark);
  const { style } = document.documentElement;
  for (const name of NAMES) {
    if (values[name]) style.setProperty(name, values[name]);
    else style.removeProperty(name);
  }
  for (const fn of watchers) fn();
}

// chip is what the swatch of a colour shows in the theme that is on: {fill, tick}.
export const chip = (p) => chipOf(baseOf(isDark()), p, isDark());

// followSystem repaints when Windows changes between light and dark and the page follows it.
export function followSystem() {
  matchMedia(DARK).addEventListener('change', () => paint());
}
