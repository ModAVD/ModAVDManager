// zoom.js as the modules around it see it while nothing is large (test_layout_ui.mjs has the real one); zoomIn, 查看画面.
export const zoomStub = (zoomIn = () => {}) => ({ zoomIn, zoomed: () => null, zoomOut: () => false,
  ...Object.fromEntries(['initZoom', 'dress', 'undress', 'dropStill', 'refresh', 'ratioOf', 'tap'].map((name) => [name, () => {}])) });
