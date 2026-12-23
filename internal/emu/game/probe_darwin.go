package game

// P37 places the draw state on a Surface line. Keep the same small
// allowlist as other guests, without promoting hidden or starting surfaces.
const surfaceFilter = `sed -E 's/^[[:space:]]*Surface: shown=true[[:space:]]+mDrawState=/mDrawState=/' |
  `
