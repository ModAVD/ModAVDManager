// The picture's quality: what each choice asks the computer for, and when 自动 goes one down.

export const LEVELS = {
  low: { edge: 960, fps: 10, q: 60 },
  std: { edge: 1280, fps: 15, q: 75 },
  high: { edge: 1600, fps: 20, q: 85 },
};
export const CHOICES = ['auto', 'low', 'std', 'high'];

const WINDOW = 4000; // ms looked at in one go
const BUSY = 0.75; // of it spent waiting for the rest of a picture that has begun: the line cannot carry more
const BREAKS = 30000; // two breaks within this

// makeAuto: level is what to ask for now. The line is too slow when most of the time goes into pictures that have
// begun and not arrived (the computer sends the next one only when the last is out), or when it breaks again and again.
// It only goes down; the next instance opened begins at the top again.
export function makeAuto() {
  const auto = { level: 'std', chunk, broke };
  let from = null;
  let last = 0;
  let busy = 0;
  let full = 0;
  let broken = -Infinity;
  const down = () => {
    from = null;
    full = 0;
    broken = -Infinity;
    if (auto.level === 'low') return false;
    auto.level = 'low';
    return true;
  };
  // chunk: bytes came at now; waiting, a picture had begun before them. True: the level went down.
  function chunk(now, waiting) {
    if (from == null) { from = last = now; busy = 0; return false; }
    if (waiting) busy += now - last;
    last = now;
    if (now - from < WINDOW) return false;
    full = busy / (now - from) > BUSY ? full + 1 : 0;
    from = now;
    busy = 0;
    return full >= 2 ? down() : false;
  }
  function broke(now) {
    from = null;
    const again = now - broken < BREAKS;
    broken = now;
    return again ? down() : false;
  }
  return auto;
}
