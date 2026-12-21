// Prueba e2e de «Cambiar de repo…» (Inspector ···), con un Chromium real y la aplicación REAL compilada,
// sin daemon: Playwright contesta la foto, el tablero, la tarjeta y POST …/repo, y la prueba ve qué pide
// la interfaz. Cubre el 409 por cambios sin commit (se listan y se confirma) y el resultado.
//   node --test e2e/cambiar-repo.test.mjs   (o npm run test:e2e)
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
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-cambiar-repo-'));
  await build({ root: web, logLevel: 'warn', configFile: false, plugins: [solid()], build: { outDir: dist, emptyOutDir: true, target: 'es2022' } });
  ({ servidor, origen } = await servirDirectorio(dist));
  navegador = await chromium.launch({ executablePath: buscarChromium(), headless: true, args: ['--no-sandbox'] });
});

after(async () => {
  await navegador?.close();
  await new Promise((ok) => (servidor ? servidor.close(ok) : ok()));
  if (dist) rmSync(dist, { recursive: true, force: true });
});

const hace = (s) => new Date(Date.now() - s * 1000).toISOString();
const ESPERA = { timeout: 8000 };
const resumen = { id: 'ACME-7', titulo: 'Cobro con tarjeta', estado: 'en-curso', bloqueada: false, tipo: 'feature', actualizada: hace(30), spec_version: 1, casillas_pendientes: 0 };

async function abrir() {
  const ctx = await navegador.newContext({ viewport: { width: 1400, height: 900 } });
  const page = await ctx.newPage();
  const errores = [];
  page.on('pageerror', (e) => errores.push(String(e)));
  const daemon = { pedidos: [], alMover: null };
  const foto = {
    generada: hace(0),
    hosts: [{
      host: 'local', url: origen, propio: true, estado: 'despierto', version: 'test',
      tableros: [{ id: 'acme', nombre: 'Acme', prefijo: 'ACME', cursor: 1, tarjetas: [resumen] }],
      sesiones: [],
      workspaces: [{ nombre: 'acme', host: 'local', raiz: '/work/acme', repos: ['web', 'pagos', 'api'], contexto: [], tablero: 'acme', prefijo: 'ACME', identidad_propia: true }],
    }],
    resumen: [{ host: 'local', propio: true, estado: 'despierto' }],
  };
  await page.route(/\/api\//, (r) => r.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
  await page.route(/\/api\/tableros\/acme$/, (r) => r.fulfill({ json: {
    id: 'acme', prefijo: 'ACME', nombre: 'Acme', personas: [], cursor: 1,
    columnas: [{ id: 'backlog', nombre: 'backlog' }, { id: 'en-curso', nombre: 'en curso' }],
  } }));
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-7$/, (q) => q.fulfill({ json: {
    ...resumen, tablero: 'acme', origen: { tipo: 'manual' }, entorno: {}, despliegue: {}, spec: [], bitacora: [], decisiones: [], problemas: [],
    sesiones: [], creada: resumen.actualizada, estado_desde: resumen.actualizada,
    repos: [{ repo: 'web', rama: 'feat/cobro', base: 'main', worktree: 'local:/work/acme/web-acme-7' }],
  } }));
  await page.route(/\/api\/yo$/, (r) => r.fulfill({ json: { persona: 'ana', host: 'local' } }));
  await page.route(/\/api\/terminales(\?.*)?$/, (r) => r.fulfill({ json: [] }));
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-7\/repo$/, (r) => {
    const cuerpo = JSON.parse(r.request().postData() ?? '{}');
    daemon.pedidos.push(cuerpo);
    if (daemon.alMover) return daemon.alMover(r, cuerpo);
    return r.fulfill({ json: { repo: cuerpo.repo, repo_anterior: 'web', worktree: '/work/acme/pagos-acme-7', worktree_anterior: '/work/acme/web-acme-7', rama: 'feat/acme-7-cobro', terminal: 'acme-7', sesion: 's2' } });
  });
  await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => ws.send(JSON.stringify(foto)));
  await page.routeWebSocket(/\/api\/terminales\/[^/]+\/ws$/, () => {});
  await page.goto(`${origen}/`);
  return { ctx, page, daemon, errores };
}

const hoja = (page) => page.locator('[data-hoja="cambiar-repo"]');

async function abrirCambiarRepo(page) {
  await page.getByRole('button', { name: 'Atención' }).waitFor(ESPERA);
  await page.getByText('Cobro con tarjeta').first().click();
  await page.locator('[data-mas-tarjeta]').click();
  await page.getByRole('menuitem', { name: /Cambiar de repo…/ }).click();
  await hoja(page).waitFor(ESPERA);
}

describe('«Cambiar de repo…» de una tarjeta', () => {
  it('ofrece los otros repos, pide confirmar si hay cambios sin commit y muestra dónde quedó', async () => {
    const { ctx, page, daemon, errores } = await abrir();
    daemon.alMover = (r, cuerpo) => (cuerpo.confirmar
      ? r.fulfill({ json: { repo: 'pagos', repo_anterior: 'web', worktree: '/work/acme/pagos-acme-7', worktree_anterior: '/work/acme/web-acme-7', rama: 'feat/acme-7-cobro', sesion: 's2', avisos: ['no se pudo resumir la conversación: sin red'] } })
      : r.fulfill({ status: 409, contentType: 'application/json', body: JSON.stringify({
        error: 'el worktree que se deja tiene cambios sin commit', sin_commit: { worktree: '/work/acme/web-acme-7', archivos: ['cobro.go', 'cobro_test.go'] },
      }) }));
    await abrirCambiarRepo(page);

    // El repo actual no se ofrece; los demás sí.
    await hoja(page).locator('[data-repo-opcion="pagos"]').waitFor(ESPERA);
    assert.deepEqual(await hoja(page).locator('[data-repo-opcion]').evaluateAll((xs) => xs.map((x) => x.getAttribute('data-repo-opcion'))), ['pagos', 'api'], 'web es el actual');
    await hoja(page).locator('[data-repo-opcion="pagos"]').click();
    const primaria = hoja(page).locator('.b-hoja__pie .b-boton--primaria');
    await primaria.click();

    // 409: se listan los archivos y el botón pasa a «Mover igual».
    await hoja(page).locator('[data-sin-commit]').waitFor(ESPERA);
    assert.match(await hoja(page).locator('[data-sin-commit]').innerText(), /2 cambios sin commit[\s\S]*cobro\.go · cobro_test\.go/);
    assert.match(await primaria.innerText(), /Mover igual/);
    await primaria.click();

    await hoja(page).locator('[data-repo-movido]').waitFor(ESPERA);
    assert.deepEqual(daemon.pedidos, [{ repo: 'pagos', confirmar: false }, { repo: 'pagos', confirmar: true }]);
    const texto = await hoja(page).locator('[data-repo-movido]').innerText();
    assert.match(texto, /trabaja en pagos/);
    assert.match(texto, /pagos-acme-7/);
    assert.match(texto, /web-acme-7 \(no se borró\)/);
    assert.match(await hoja(page).locator('[data-aviso]').innerText(), /sin red/);
    await hoja(page).getByRole('button', { name: 'Cerrar' }).click();
    await hoja(page).waitFor({ state: 'detached' });
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('un error del daemon se muestra y no cierra la hoja', async () => {
    const { ctx, page, daemon } = await abrir();
    daemon.alMover = (r) => r.fulfill({ status: 500, contentType: 'application/json', body: '{"error":"preparar el worktree de api: fatal: not a git repository"}' });
    await abrirCambiarRepo(page);
    await hoja(page).locator('[data-repo-opcion="api"]').click();
    await hoja(page).locator('.b-hoja__pie .b-boton--primaria').click();
    await hoja(page).locator('[data-error]').waitFor(ESPERA);
    assert.match(await hoja(page).locator('[data-error]').innerText(), /not a git repository/);
    assert.equal(await hoja(page).locator('[data-repo-movido]').count(), 0);
    await ctx.close();
  });
});
