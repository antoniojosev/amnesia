// Prueba e2e del Tablero v2 (P3) con un Chromium real y la aplicación REAL compilada, sin daemon:
// barra T04 (buscador, «Filtros · N», ★ vistas guardadas), selección con un clic (inspector con la spec) y ↵ para abrir, columnas plegables
// recordadas, vistas guardadas y la revisión («Pasar a…» con confirmación, «Devolver…» con motivo).
//   node --test e2e/tablero.test.mjs   (o npm run test:e2e)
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
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-tablero-'));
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
const ana = { tipo: 'persona', id: 'ana' };

const r = (id, titulo, estado, extra = {}) => ({
  id, titulo, estado, bloqueada: false, tipo: 'trabajo', actualizada: hace(3600), spec_version: 1, casillas_pendientes: 0, repo: 'web', ...extra,
});
const TARJETAS = [
  r('ACME-1', 'Login con Google', 'en-curso', { responsable: 'ana', casillas_pendientes: 1, casillas_total: 3 }),
  r('ACME-2', 'Exportar a Excel', 'en-curso', { responsable: 'bob', repo: 'api' }),
  r('ACME-3', 'Onboarding de agentes', 'revision', { responsable: 'ana', casillas_pendientes: 2, casillas_total: 3 }),
  r('ACME-4', 'Logs de auditoría', 'revision', { responsable: 'bob', casillas_pendientes: 0, casillas_total: 2 }),
  r('ACME-5', 'Migrar colas', 'backlog'),
];
const spec = (casillas) => [{ version: 1, que: 'Qué', origen: { tipo: 'manual' }, ts: hace(9000), autor: ana, hecho_cuando: casillas }];
const detalle = (t, casillas = []) => ({
  ...t, tablero: 'acme', origen: { tipo: 'manual' }, entorno: {}, despliegue: {}, spec: spec(casillas), bitacora: [], decisiones: [], problemas: [],
  sesiones: [], creada: t.actualizada, estado_desde: t.actualizada,
});
const DETALLES = {
  'ACME-1': detalle(TARJETAS[0], [{ texto: 'Botón de Google', marcada: true }, { texto: 'Callback OAuth', marcada: true }, { texto: 'Tests', marcada: false }]),
  'ACME-3': detalle(TARJETAS[2], [{ texto: 'La respuesta 403 incluye el motivo', marcada: true }, { texto: 'Documentación', marcada: false }, { texto: 'e2e de pagos', marcada: false }]),
  'ACME-4': detalle(TARJETAS[3], [{ texto: 'Tabla propia', marcada: true }, { texto: 'Endpoint paginado', marcada: true }]),
};

async function abrir(ctx) {
  ctx ??= await navegador.newContext({ viewport: { width: 1600, height: 900 } });
  const page = await ctx.newPage();
  const errores = [];
  page.on('pageerror', (e) => errores.push(String(e)));
  const daemon = { acciones: [] };
  const foto = {
    generada: hace(0),
    hosts: [{
      host: 'local', url: origen, propio: true, estado: 'despierto', version: 'test',
      tableros: [{ id: 'acme', nombre: 'Acme', prefijo: 'ACME', cursor: 5, tarjetas: TARJETAS }],
      sesiones: [{ id: 's-1', agente: 'claude', tablero: 'acme', tarjeta: 'ACME-1', terminal: 'acme-1', worktree: '/w', estado: 'te-necesita', desde: hace(20), motivo: 'pide permiso para Bash', necesita: 'permiso', spec_vista: 1, tocado: true }],
      workspaces: [{ nombre: 'acme', host: 'local', raiz: '/work/acme', repos: ['web', 'api'], contexto: [], tablero: 'acme', prefijo: 'ACME', identidad_propia: true }],
    }],
    resumen: [{ host: 'local', propio: true, estado: 'despierto' }],
  };
  await page.route(/\/api\//, (q) => q.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
  await page.route(/\/api\/tableros\/acme$/, (q) => q.fulfill({ json: {
    id: 'acme', prefijo: 'ACME', nombre: 'Acme', personas: [], cursor: 5,
    columnas: [{ id: 'backlog', nombre: 'Backlog' }, { id: 'en-curso', nombre: 'En curso', rol: 'en-curso' }, { id: 'revision', nombre: 'Revisión', rol: 'revision' }, { id: 'hecho', nombre: 'Hecho', rol: 'hecho' }],
  } }));
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-\d$/, (q) => {
    const id = new URL(q.request().url()).pathname.split('/').at(-1);
    return q.fulfill({ json: DETALLES[id] ?? detalle(TARJETAS.find((t) => t.id === id)) });
  });
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-\d\/(casilla|mover|nota)$/, (q) => {
    const partes = new URL(q.request().url()).pathname.split('/');
    daemon.acciones.push({ id: partes.at(-2), accion: partes.at(-1), cuerpo: JSON.parse(q.request().postData() ?? '{}') });
    return q.fulfill({ json: { ok: true, avisos: [] } });
  });
  await page.route(/\/api\/yo$/, (q) => q.fulfill({ json: { persona: 'ana', host: 'local' } }));
  await page.route(/\/api\/terminales(\?.*)?$/, (q) => q.fulfill({ json: [] }));
  await page.route(/\/api\/workspaces\/acme\/hilos(\?.*)?$/, (q) => q.fulfill({ json: [] }));
  await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => ws.send(JSON.stringify(foto)));
  await page.routeWebSocket(/\/api\/terminales\/[^/]+\/ws$/, () => {});
  await page.goto(`${origen}/`);
  await page.locator('[aria-label="Tablero de acme"]').first().click();
  await page.locator('[data-tarjeta="ACME-1"]').waitFor(ESPERA);
  return { ctx, page, daemon, errores };
}

const visibles = (page) => page.locator('[data-tarjeta]').evaluateAll((xs) => xs.map((x) => x.getAttribute('data-tarjeta')));

describe('Tablero v2', () => {
  it('«Filtros · N» abre el panel: persona, atención, columnas y repo; el botón cuenta y se pinta azul', async () => {
    const { ctx, page, errores } = await abrir();
    const boton = page.locator('[data-boton-filtros]');
    assert.equal((await boton.innerText()).replace(/\s+/g, ' ').trim(), 'Filtros ▾');
    await boton.click();
    const panel = page.locator('[data-panel-filtros]');
    assert.match(await panel.locator('[data-filtro="necesitan"]').innerText(), /Te necesitan\s*1/);
    await panel.locator('[data-persona="mias"]').click();
    assert.deepEqual((await visibles(page)).sort(), ['ACME-1', 'ACME-3']);
    await panel.locator('[data-filtro="necesitan"]').click();
    assert.deepEqual(await visibles(page), ['ACME-1']);
    assert.match(await boton.innerText(), /Filtros · 2/);
    assert.match(await boton.getAttribute('class'), /tb-boton-filtros--on/);
    await panel.locator('[data-limpiar]').click();
    assert.equal((await boton.innerText()).replace(/\s+/g, ' ').trim(), 'Filtros ▾');
    assert.equal(await panel.locator('[data-filtro^="repo:"]').count(), 0, 'el repo no se elige en el panel');
    await panel.locator('[data-filtro="col:revision"]').click();
    assert.equal(await page.locator('[data-columna="revision"]').count(), 0, 'una columna desmarcada no se pinta');
    assert.match(await boton.innerText(), /Filtros · 1/);
    await page.keyboard.press('Escape');
    await panel.waitFor({ state: 'detached', ...ESPERA });
    assert.equal(await page.locator('.tb-chip').count(), 0, 'sin chips de filtro');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('el repo se elige desde el buscador: al escribir sugiere «▦ repo · N · filtrar», queda como ficha y la × lo quita', async () => {
    const { ctx, page, errores } = await abrir();
    const entrada = page.locator('[data-buscar]');
    await entrada.click();
    await entrada.fill('ap');
    const sug = page.locator('[data-sugerencia-repo="api"]');
    await sug.waitFor(ESPERA);
    assert.match(await sug.innerText(), /api[\s\S]*1 · filtrar/);
    await sug.click();
    await page.locator('[data-ficha-repo="api"]').waitFor(ESPERA);
    assert.equal(await entrada.inputValue(), '', 'al elegir se vacía el texto');
    assert.deepEqual(await visibles(page), ['ACME-2']);
    assert.equal((await page.locator('[data-boton-filtros]').innerText()).replace(/\s+/g, ' ').trim(), 'Filtros ▾', 'el repo no cuenta en el botón: se ve en el campo');
    // ↵ sobre la primera sugerencia también elige; Backspace con el campo vacío quita la última ficha.
    await entrada.fill('we');
    await page.locator('[data-sugerencia-repo="web"]').waitFor(ESPERA);
    await entrada.press('Enter');
    await page.locator('[data-ficha-repo="web"]').waitFor(ESPERA);
    assert.deepEqual((await visibles(page)).sort(), ['ACME-1', 'ACME-2', 'ACME-3', 'ACME-4']);
    await entrada.press('Backspace');
    await page.locator('[data-ficha-repo="web"]').waitFor({ state: 'detached', ...ESPERA });
    await page.locator('[data-ficha-repo="api"] button').click();
    await page.locator('[data-ficha-repo]').first().waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual((await visibles(page)).sort(), ['ACME-1', 'ACME-2', 'ACME-3', 'ACME-4']);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('buscador: «/» lo enfoca, filtra por título y un ID salta a la tarjeta', async () => {
    const { ctx, page, errores } = await abrir();
    await page.locator('body').press('/');
    const buscar = page.locator('[data-buscar]');
    assert.equal(await buscar.evaluate((el) => el === document.activeElement), true);
    await page.keyboard.type('excel');
    assert.deepEqual(await visibles(page), ['ACME-2']);
    assert.equal(await page.locator('[data-vacio-columna="revision"]').innerText(), 'sin coincidencias');
    await buscar.fill('3');
    assert.match(await page.locator('[data-pista-id]').innerText(), /ir a ACME-3/);
    await buscar.press('Enter');
    const sel = page.locator('[data-inspector-seleccion]');
    await sel.waitFor(ESPERA);
    assert.equal(await page.locator('[data-tarjeta="ACME-3"]').getAttribute('aria-selected'), 'true');
    assert.equal(await buscar.inputValue(), '', 'saltar limpia el buscador');
    assert.equal((await visibles(page)).length, 4, 'vuelven todas (backlog sigue plegada)');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('un clic selecciona y el inspector muestra la tarjeta con su spec; ↵ la abre y Esc quita la selección', async () => {
    const { ctx, page, daemon, errores } = await abrir();
    await page.locator('[data-tarjeta="ACME-1"]').click();
    const sel = page.locator('[data-inspector-seleccion]');
    await sel.waitFor(ESPERA);
    assert.equal(await page.locator('[data-tarjeta="ACME-1"]').getAttribute('aria-selected'), 'true');
    assert.equal(await page.locator('[data-tablero]').count(), 1, 'seleccionar no abre la tarjeta');
    const spec = page.locator('[data-spec-inspector]');
    await spec.getByText('Tests').waitFor(ESPERA);
    await spec.locator('.b-casilla', { hasText: 'Tests' }).click();
    await page.waitForTimeout(200);
    assert.deepEqual(daemon.acciones, [{ id: 'ACME-1', accion: 'casilla', cuerpo: { indice: 2, valor: true } }], 'la spec es marcable desde el tablero');
    await page.keyboard.press('Escape');
    await sel.waitFor({ state: 'detached', ...ESPERA });
    await page.locator('[data-tarjeta="ACME-2"]').click();
    await page.locator('body').press('Enter');
    await page.locator('[data-segmento="terminal"]').waitFor(ESPERA);
    assert.equal(await page.locator('[data-tablero]').count(), 0);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('las columnas se pliegan a una tira corta y se recuerdan; «★» lista solo las vistas guardadas, que se marcan modificadas', async () => {
    const { ctx, page, errores } = await abrir();
    // Backlog viene plegada de serie en la vista Todas; se pliega a mano otra (Hecho).
    assert.match(await page.locator('[data-columna-plegada="backlog"]').innerText(), /backlog[\s\S]*1/i);
    await page.getByRole('button', { name: 'Plegar Hecho' }).click();
    await page.locator('[data-columna-plegada="hecho"]').waitFor(ESPERA);
    // Otra pestaña del mismo navegador: la columna sigue plegada.
    const otra = await abrir(ctx);
    await otra.page.locator('[data-columna-plegada="hecho"]').waitFor(ESPERA);
    await otra.page.close(); // una pestaña en segundo plano frena la otra (rAF), y no hace falta más

    // Plegada: tira corta pegada arriba (R07 A), no de toda la altura.
    const alto = await page.locator('[data-columna-plegada="backlog"]').evaluate((el) => el.getBoundingClientRect().height);
    assert.ok(alto < 200, `la tira mide ${alto}px`);

    // Sin vistas de serie: «★» solo lista las guardadas.
    await page.locator('[data-vista]').click();
    assert.equal(await page.getByRole('menuitem', { name: 'sin vistas guardadas' }).count(), 1);
    assert.equal(await page.getByRole('menuitem', { name: /Revisión pendiente|Mi semana/ }).count(), 0);
    await page.keyboard.press('Escape');
    await page.locator('[data-boton-filtros]').click();
    await page.locator('[data-persona="mias"]').click();
    await page.locator('[data-guardar-vista]').click();
    const hoja = page.locator('[data-hoja="guardar-vista"]');
    await hoja.getByRole('button', { name: 'Guardar' }).click();
    assert.match(await hoja.innerText(), /Ponle un nombre/);
    await hoja.locator('input').fill('Mi revisión');
    await hoja.locator('input').press('Enter');
    await hoja.waitFor({ state: 'detached', ...ESPERA });
    assert.match(await page.locator('[data-vista]').innerText(), /★\s*Mi revisión$/);
    await page.locator('[data-boton-filtros]').click();
    await page.locator('[data-filtro="necesitan"]').click();
    await page.keyboard.press('Escape');
    assert.match(await page.locator('[data-vista]').innerText(), /Mi revisión\s*· modificada/);
    await page.locator('[data-vista]').click();
    assert.equal(await page.getByRole('menuitem', { name: /^✓?\s*Mi revisión$/ }).count(), 1);
    assert.equal(await page.getByRole('menuitem', { name: 'Guardar «Mi revisión»' }).count(), 1);
    assert.deepEqual([...errores, ...otra.errores], []);
    await ctx.close();
  });

  it('revisión: tarjeta uniforme; «Pasar a hecho» solo en la seleccionada, directo sin casillas pendientes y con confirmación si las hay', async () => {
    const { ctx, page, daemon, errores } = await abrir();
    const lista = page.locator('[data-tarjeta="ACME-4"]');
    assert.equal(await page.locator('[data-pasar]').count(), 0, 'sin selección no hay botones de revisión');
    assert.equal(await page.locator('[data-linea-revision]').count(), 0, 'la frase de revisión queda en el inspector');
    await lista.click();
    await lista.locator('[data-pasar]').click();
    await page.waitForTimeout(200);
    assert.deepEqual(daemon.acciones, [{ id: 'ACME-4', accion: 'mover', cuerpo: { a: 'hecho' } }]);

    const pendiente = page.locator('[data-tarjeta="ACME-3"]');
    await pendiente.click();
    assert.equal(await page.locator('[data-pasar]').count(), 1, 'solo la seleccionada');
    assert.equal(await pendiente.locator('[data-pasar]').innerText(), 'Pasar a hecho');
    await pendiente.locator('[data-pasar]').click();
    const hoja = page.locator('[data-hoja="pasar"]');
    await hoja.getByText('e2e de pagos').waitFor(ESPERA);
    assert.match(await hoja.innerText(), /Pasar a Hecho con 2 casillas sin marcar[\s\S]*Documentación[\s\S]*e2e de pagos/);
    assert.equal(daemon.acciones.length, 1, 'nada se mueve antes de confirmar');
    await hoja.getByRole('button', { name: 'Pasar a Hecho' }).click();
    await hoja.waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(daemon.acciones[1], { id: 'ACME-3', accion: 'mover', cuerpo: { a: 'hecho' } });
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('«Devolver…» pide motivo, ofrece destino y desmarca las casillas elegidas; el motivo queda en la bitácora', async () => {
    const { ctx, page, daemon, errores } = await abrir();
    await page.locator('[data-tarjeta="ACME-3"]').click();
    await page.locator('[data-tarjeta="ACME-3"] [data-devolver]').click();
    const hoja = page.locator('[data-hoja="devolver"]');
    await hoja.waitFor(ESPERA);
    assert.match(await hoja.innerText(), /Devolver a En curso/);
    assert.equal(await hoja.locator('[data-destino="en-curso"]').getAttribute('aria-pressed'), 'true');
    await hoja.getByRole('button', { name: /^Devolver\b(?! a)/ }).click();
    assert.match(await hoja.innerText(), /Di qué falta/);
    assert.equal(daemon.acciones.length, 0);
    await hoja.locator('textarea').fill('Falta la documentación y el 403 sin motivo.');
    await hoja.getByText('La respuesta 403 incluye el motivo').click();
    await hoja.locator('[data-destino="backlog"]').click();
    assert.match(await hoja.innerText(), /Devolver a Backlog/);
    await hoja.getByRole('button', { name: /^Devolver\b(?! a)/ }).click();
    await hoja.waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(daemon.acciones, [
      { id: 'ACME-3', accion: 'casilla', cuerpo: { indice: 0, valor: false } },
      { id: 'ACME-3', accion: 'mover', cuerpo: { a: 'backlog' } },
      { id: 'ACME-3', accion: 'nota', cuerpo: { texto: 'devuelta a Backlog: Falta la documentación y el 403 sin motivo.' } },
    ]);
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});
