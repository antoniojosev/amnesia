// Prueba e2e de Inicio sin workspaces (V3), con un Chromium real y la aplicación REAL compilada, sin daemon:
// la foto llega por un WebSocket falso. Sin workspaces, Inicio ofrece «Nuevo workspace» (y n lo abre);
// con uno, vuelve a Recientes y Empezar.
//   node --test e2e/inicio.test.mjs   (o npm run test:e2e)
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

const web = join(dirname(fileURLToPath(import.meta.url)), '..');
let dist, servidor, navegador, origen;

before(async () => {
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-inicio-'));
  await build({ root: web, logLevel: 'warn', configFile: false, plugins: [solid()], build: { outDir: dist, emptyOutDir: true, target: 'es2022' } });
  ({ servidor, origen } = await servirDirectorio(dist));
  navegador = await chromium.launch({ executablePath: buscarChromium(), headless: true, args: ['--no-sandbox'] });
});

after(async () => {
  await navegador?.close();
  await new Promise((ok) => (servidor ? servidor.close(ok) : ok()));
  if (dist) rmSync(dist, { recursive: true, force: true });
});

async function abrir({ workspaces }) {
  const ctx = await navegador.newContext({ viewport: { width: 1400, height: 900 } });
  const page = await ctx.newPage();
  const errores = [];
  page.on('pageerror', (e) => errores.push(String(e)));
  const foto = {
    generada: new Date().toISOString(),
    hosts: [{
      host: 'local', url: origen, propio: true, estado: 'despierto', version: 'test',
      tableros: workspaces.length ? [{ id: 'acme', nombre: 'Acme', prefijo: 'ACME', cursor: 0, tarjetas: [] }] : [],
      sesiones: [],
      workspaces,
    }],
    resumen: [{ host: 'local', propio: true, estado: 'despierto' }],
  };
  await page.route(/\/api\//, (r) => r.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
  await page.route(/\/api\/yo$/, (r) => r.fulfill({ json: { persona: 'ana', host: 'local' } }));
  await page.route(/\/api\/terminales(\?.*)?$/, (r) => r.fulfill({ json: [] }));
  await page.route(/\/api\/distros$/, (r) => r.fulfill({ json: [] }));
  await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => ws.send(JSON.stringify(foto)));
  await page.routeWebSocket(/\/api\/permisos\/ws$/, (ws) => ws.send(JSON.stringify({ tipo: 'estado', pendientes: [], reglas: [], espera_s: 60, destructivos: {} })));
  await page.goto(`${origen}/`);
  await page.getByRole('button', { name: 'Atención', exact: true }).waitFor();
  return { ctx, page, errores };
}

const ESPERA = { timeout: 8000 };
const hojaWs = (page) => page.locator('[data-hoja="nuevo-workspace"]');
const ACME = { nombre: 'acme', host: 'local', raiz: '/work/acme', repos: ['bodega'], contexto: [], tablero: 'acme', prefijo: 'ACME', identidad_propia: true };

describe('Inicio sin workspaces (V3)', () => {
  it('ofrece «Nuevo workspace» en vez de Nueva tarjeta y Añadir repo; el botón, n y la paleta lo abren', async () => {
    const { ctx, page, errores } = await abrir({ workspaces: [] });
    const primer = page.locator('[data-primer-workspace]');
    await primer.waitFor(ESPERA);
    assert.match(await primer.innerText(), /Empieza creando un workspace/);
    assert.equal(await page.getByRole('button', { name: 'Nueva tarjeta' }).count(), 0);
    assert.equal(await page.getByRole('button', { name: 'Añadir repo' }).count(), 0);
    assert.equal(await page.getByText('Aún no hay tarjetas.').count(), 0, 'sin Recientes vacíos');

    await primer.locator('[data-nuevo-workspace-inicio]').click();
    await hojaWs(page).waitFor(ESPERA);
    await page.keyboard.press('Escape');
    await hojaWs(page).waitFor({ state: 'detached', ...ESPERA });

    await page.locator('body').click({ position: { x: 700, y: 120 } });
    await page.keyboard.press('n');
    await hojaWs(page).waitFor(ESPERA);
    assert.equal(await page.locator('[data-hoja="nueva-tarjeta"]').count(), 0, 'n no abre Nueva tarjeta');
    await page.keyboard.press('Escape');
    await hojaWs(page).waitFor({ state: 'detached', ...ESPERA });

    await page.locator('[data-barra-buscar]').click();
    await page.keyboard.type('›');
    const orden = page.getByText('Nuevo workspace', { exact: true }).last();
    await orden.waitFor(ESPERA);
    assert.equal(await page.getByText('Nueva tarjeta', { exact: true }).count(), 0, 'la paleta no ofrece Nueva tarjeta');
    await orden.click();
    await hojaWs(page).waitFor(ESPERA);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('con un workspace vuelve a Recientes y Empezar, con Nueva tarjeta', async () => {
    const { ctx, page, errores } = await abrir({ workspaces: [ACME] });
    await page.getByText('Aún no hay tarjetas.').waitFor(ESPERA);
    assert.equal(await page.locator('[data-primer-workspace]').count(), 0);
    assert.equal(await page.getByRole('button', { name: 'Nueva tarjeta' }).count(), 1);
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});
