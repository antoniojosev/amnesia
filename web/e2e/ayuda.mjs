// Piezas comunes de las pruebas e2e: dónde está el Chromium y un servidor estático para el build.
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import { createServer } from 'node:http';
import { homedir } from 'node:os';
import { extname, join, resolve } from 'node:path';

export const TIPOS = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.woff2': 'font/woff2' };

/** El Chromium se busca en AMNESIA_CHROMIUM, en PLAYWRIGHT_BROWSERS_PATH o en ~/.cache/ms-playwright (el más nuevo). */
export function buscarChromium() {
  if (process.env.AMNESIA_CHROMIUM) return process.env.AMNESIA_CHROMIUM;
  const base = process.env.PLAYWRIGHT_BROWSERS_PATH || join(homedir(), '.cache', 'ms-playwright');
  if (!existsSync(base)) return undefined;
  const candidatos = readdirSync(base)
    .filter((d) => /^chromium-\d+$/.test(d))
    .sort((a, b) => Number(b.split('-')[1]) - Number(a.split('-')[1]))
    .flatMap((d) => [join(base, d, 'chrome-linux64', 'chrome'), join(base, d, 'chrome-linux', 'chrome'),
      join(base, d, 'chrome-mac', 'Chromium.app', 'Contents', 'MacOS', 'Chromium')])
    .filter((p) => existsSync(p));
  return candidatos[0];
}

/** Sirve `dist` en 127.0.0.1 en un puerto libre; devuelve el servidor y su origen. */
export async function servirDirectorio(dist) {
  const servidor = createServer((req, res) => {
    const ruta = new URL(req.url, 'http://x').pathname;
    const f = resolve(dist, '.' + (ruta === '/' ? '/index.html' : ruta));
    if (!f.startsWith(dist + '/') || !existsSync(f) || !statSync(f).isFile()) { res.writeHead(404).end(); return; }
    res.writeHead(200, { 'content-type': TIPOS[extname(f)] || 'application/octet-stream' }).end(readFileSync(f));
  });
  await new Promise((ok) => servidor.listen(0, '127.0.0.1', ok));
  return { servidor, origen: `http://127.0.0.1:${servidor.address().port}` };
}
