// What is not saved yet, on its way through a reload of the page (another language). It is in the storage of this window only
// from right before the reload until the module it belongs to has read it.

const leaving = new Map(); // name -> what to take along, as JSON can hold it; null: nothing

// carry: name it once, where the module starts. Answers what came through the reload, or null
export function carry(name, get) {
  leaving.set(name, get);
  try {
    const kept = sessionStorage.getItem('carry.' + name);
    sessionStorage.removeItem('carry.' + name);
    return kept ? JSON.parse(kept) : null;
  } catch { return null; } // storage blocked: it is lost, as when the window closes
}

// right before location.reload()
export function carryOver() {
  for (const [name, get] of leaving) {
    const what = get();
    try { if (what) sessionStorage.setItem('carry.' + name, JSON.stringify(what)); } catch { /* storage blocked */ }
  }
}
