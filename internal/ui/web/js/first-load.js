// Begin the two reads that renderGrid needs while the rest of the page's modules load.
// api.js waits for the locale and, in development, the mock backend as usual.
import { prefetch } from './api.js';

prefetch('/api/instances');
prefetch('/api/page-state');
