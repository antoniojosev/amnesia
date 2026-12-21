// Prueba e2e de los enlaces de las terminales (V5 y V6) en un Chromium real:
//   node --test e2e/enlaces.test.mjs
// Monta el Xterm.tsx real (e2e/pagina.tsx, WebSocket falso), imprime salida de compiladores, git y agentes, y pincha
// en las celdas: las rutas van a Archivos con su línea, los hashes a Git y, sin destino (Terminal general), nada.
import { after, before, describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { build } from 'vite';
import { chromium } from 'playwright-core';
import solid from 'vite-plugin-solid';
import { buscarChromium, servirDirectorio } from './ayuda.mjs';

const aqui = dirname(fileURLToPath(import.meta.url));
let dist, servidor, navegador, origen;

before(async () => {
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-'));
  await build({ root: aqui, logLevel: 'warn', configFile: false, plugins: [solid()], build: { outDir: dist, emptyOutDir: true, target: 'es2022' } });
  const srv = await servirDirectorio(dist);
  servidor = srv.servidor;
  origen = srv.origen;
  navegador = await chromium.launch({ executablePath: buscarChromium(), headless: true, args: ['--no-sandbox'] });
});

after(async () => {
  await navegador?.close();
  await new Promise((ok) => (servidor ? servidor.close(ok) : ok()));
  if (dist) rmSync(dist, { recursive: true, force: true });
});

async function abrir(query) {
  const ctx = await navegador.newContext({ viewport: { width: 900, height: 400 } });
  const page = await ctx.newPage();
  const abiertas = [];
  await ctx.exposeFunction('__ventana', (u) => abiertas.push(u));
  await ctx.addInitScript(() => { window.open = (u) => { window.__ventana(String(u)); return null; }; });
  await page.goto(`${origen}/${query}`);
  await page.waitForFunction(() => window.__t);
  return { ctx, page, abiertas };
}

/** Centro de la celda (col, fila), 0-based, según el tamaño que la terminal le mandó al daemon. */
async function celda(page, col, fila) {
  return page.evaluate(([c, f]) => {
    const tam = window.__t.registro.control.map((x) => JSON.parse(x)).filter((x) => x.tipo === 'tam').at(-1);
    const r = document.querySelector('.xterm-screen').getBoundingClientRect();
    const w = r.width / tam.cols, h = r.height / tam.rows;
    return { x: r.left + (c + 0.5) * w, y: r.top + (f + 0.5) * h };
  }, [col, fila]);
}

/** Pasa el ratón por la celda (xterm calcula el enlace al pasar) y hace clic. */
async function pinchar(page, col, fila) {
  const { x, y } = await celda(page, col, fila);
  await page.mouse.move(x, y - 3);
  await page.mouse.move(x, y);
  await page.waitForTimeout(120);
  await page.mouse.click(x, y);
  await page.waitForTimeout(80);
}

const LINEAS = [
  'web/src/lib/enlaces.ts:12:3 - error TS2304',
  'src/a.tsx(14,5): error TS1005',
  'commit 230b471 en main',
  'Mira https://example.com/x y README.md',
  'version 1.2.3 y ejemplo.com',
];
const imprimirLineas = (page) => page.evaluate((t) => window.__t.imprimir(t), LINEAS.join('\r\n'));

describe('enlaces en las terminales', () => {
  it('rutas a Archivos con su línea, hashes a Git y URL al navegador', async () => {
    const { ctx, page, abiertas } = await abrir('?destino=1');
    await imprimirLineas(page);
    await pinchar(page, 5, 0); // web/src/lib/enlaces.ts:12:3
    await pinchar(page, 30, 1); // fuera de la ruta: «error TS1005»
    await pinchar(page, 3, 1); // src/a.tsx(14,5)
    await pinchar(page, 9, 2); // 230b471
    await pinchar(page, 33, 3); // README.md
    await pinchar(page, 10, 3); // la URL
    await pinchar(page, 10, 4); // 1.2.3: no es una ruta
    await pinchar(page, 16, 4); // ejemplo.com: no es una ruta
    assert.deepEqual(await page.evaluate(() => window.__t.enlaces), [
      'archivo web/src/lib/enlaces.ts:12', 'archivo src/a.tsx:14', 'commit 230b471', 'archivo README.md',
    ]);
    assert.deepEqual(abiertas, ['https://example.com/x']);
    await ctx.close();
  });

  it('sin destino (Terminal general) solo las URL son enlaces', async () => {
    const { ctx, page, abiertas } = await abrir('');
    await imprimirLineas(page);
    await pinchar(page, 5, 0);
    await pinchar(page, 9, 2);
    await pinchar(page, 10, 3);
    assert.deepEqual(await page.evaluate(() => window.__t.enlaces), []);
    assert.deepEqual(abiertas, ['https://example.com/x']);
    await ctx.close();
  });
});
