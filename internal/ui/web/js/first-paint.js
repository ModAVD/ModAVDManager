// Loaded by index.html with blocking="render": the window opens in the user's colours instead of changing to them.
import { paint, followSystem } from './paint.js';

paint(document.documentElement.dataset.color || '');
followSystem();
