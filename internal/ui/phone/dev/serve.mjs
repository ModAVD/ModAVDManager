// node internal/ui/phone/dev/serve.mjs [port]: the phone page with the mock computer of mock.js, on 127.0.0.1 only.
// The paths and the headers are the phone port's: / is index.html, /p/… is web/….
import http from 'node:http';
import { readFile } from 'node:fs/promises';
import { extname } from 'node:path';

const port = Number(process.argv[2] || 4187);
const TYPES = { '.html': 'text/html; charset=utf-8', '.css': 'text/css; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.png': 'image/png' };
const HEADERS = {
  'Content-Security-Policy': "default-src 'none'; img-src 'self' blob: data:; style-src 'self'; script-src 'self'; connect-src 'self'; font-src 'self'; manifest-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'",
  'X-Content-Type-Options': 'nosniff', 'Referrer-Policy': 'no-referrer', 'Cache-Control': 'no-store',
};

http.createServer(async (req, res) => {
  const { pathname } = new URL(req.url, 'http://127.0.0.1');
  const file = pathname === '/' ? '../web/index.html' : pathname === '/dev/mock.js' ? 'mock.js' : /^\/p\/[\w/.-]+$/.test(pathname) && !pathname.includes('..') ? '../web/' + pathname.slice(3) : '';
  try {
    let body = await readFile(new URL(file || 'none', import.meta.url));
    if (pathname === '/') body = body.toString().replace('<script ', '<script type="module" src="/dev/mock.js"></script>\n<script ');
    res.writeHead(200, { ...HEADERS, 'Content-Type': TYPES[extname(file)] || 'application/octet-stream' }).end(body);
  } catch { res.writeHead(404, HEADERS).end(); }
}).listen(port, '127.0.0.1', () => console.log(`http://127.0.0.1:${port}/`));
