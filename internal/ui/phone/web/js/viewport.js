// What the phone's keyboard does to the page: how high the page is without it, and when it has gone.

const LEAST = 120; // px: less than this is the browser's own bars coming and going

// makeViewport: gone() is called when the keyboard went away and stayed away, for browsers that leave the focus where it is
// then (Android's back). Not to be given on iOS: there the field loses the focus by itself, and the size is told so late
// that it may still be about the keyboard before. wait runs a function a moment later.
export function makeViewport({ gone = null, wait = (f) => setTimeout(f, 400) } = {}) {
  let wide = 0;
  let whole = 0;
  let low = false;
  return {
    get whole() { return whole; },
    // see: width and height of what is in sight; page, the height the browser lays the page out for, which the keyboard
    // does not change in most of them
    see({ width, height, page }) {
      let was = low;
      if (width !== wide) { wide = width; whole = 0; was = false; } // the phone was turned
      whole = Math.max(whole, height, page);
      low = height < whole - LEAST;
      if (was && !low && gone) wait(() => { if (!low) gone(); });
    },
  };
}
