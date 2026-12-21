// Prueba e2e de «Seguir con…» (el relevo), con un Chromium real y la aplicación REAL compilada, sin
// daemon: el «daemon de prueba» vive aquí. Playwright contesta la foto, el tablero, la lista de hilos,
// la hoja de relevo y «seguir», de modo que la prueba decide qué hoja hay y ve qué pide la interfaz.
//   node --test e2e/relevo.test.mjs   (o npm run test:e2e)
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
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-relevo-'));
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

const HOJA = [
  '# Relevo: hilo «Migra el login»', '## Objetivo', '- migrar el login a OAuth', '## Hecho', '- última sesión: quedó el callback',
  '## Decisiones', '- Usar PKCE. Por qué: no hay secreto de cliente', '## Pendiente', '- refresco del token', '## Cómo probarlo',
  '- `npm test` (comando de tests del manifiesto del repo)', '## Ojo', '- hay 2 archivos sin commitear', '## Detalle',
  '- anexo (diff por archivo, porqué de cada decisión, momentos clave): /home/u/.amnesia/relevos/login-1.md', '',
].join('\n');

const hilo = (id, nombre, extra = {}) => ({
  id, workspace: 'acme', nombre, estado: 'abierto', creado: hace(3600), carpeta: '/work/acme/web', sesiones: 1, vivas: 0, auto: false, ...extra,
});

const resumenTarjeta = { id: 'ACME-142', titulo: 'Roles para fotos', estado: 'en-curso', bloqueada: false, tipo: 'feature', actualizada: hace(30), spec_version: 1, casillas_pendientes: 0 };

/**
 * Abre la aplicación contra un daemon de prueba. `daemon.relevos` guarda cada POST …/relevo,
 * `daemon.seguidos` cada POST …/seguir con su cuerpo; `daemon.alSeguir` decide la respuesta (por
 * defecto, una sesión nueva) y `daemon.terminales` es lo que contesta GET /api/terminales.
 */
async function abrir({ hilos = [], tarjeta = false } = {}) {
  const ctx = await navegador.newContext({ viewport: { width: 1400, height: 900 } });
  const page = await ctx.newPage();
  const errores = [];
  page.on('pageerror', (e) => errores.push(String(e)));
  const daemon = { hilos, relevos: [], seguidos: [], terminales: [], hoja: HOJA, avisos: [], alSeguir: null };
  const foto = {
    generada: hace(0),
    hosts: [{
      host: 'local', url: origen, propio: true, estado: 'despierto', version: 'test',
      tableros: [{ id: 'acme', nombre: 'Acme', prefijo: 'ACME', cursor: 1, tarjetas: tarjeta ? [resumenTarjeta] : [] }],
      sesiones: [],
      workspaces: [{ nombre: 'acme', host: 'local', raiz: '/work/acme', repos: [], contexto: [], tablero: 'acme', prefijo: 'ACME', identidad_propia: true }],
    }],
    resumen: [{ host: 'local', propio: true, estado: 'despierto' }],
  };
  await page.route(/\/api\//, (r) => r.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
  await page.route(/\/api\/tableros\/acme$/, (r) => r.fulfill({ json: {
    id: 'acme', prefijo: 'ACME', nombre: 'Acme', personas: [], cursor: 1,
    columnas: [{ id: 'backlog', nombre: 'backlog' }, { id: 'en-curso', nombre: 'en curso' }],
  } }));
  await page.route(new RegExp(`/api/tableros/acme/tarjetas/${resumenTarjeta.id}$`), (q) => q.fulfill({ json: {
    ...resumenTarjeta, tablero: 'acme', origen: { tipo: 'manual' }, entorno: {}, despliegue: {}, spec: [], bitacora: [], decisiones: [], problemas: [],
    sesiones: [], creada: resumenTarjeta.actualizada, estado_desde: resumenTarjeta.actualizada,
  } }));
  await page.route(/\/api\/yo$/, (r) => r.fulfill({ json: { persona: 'ana', host: 'local' } }));
  await page.route(/\/api\/terminales(\?.*)?$/, (r) => r.fulfill({ json: daemon.terminales }));
  await page.route(/\/api\/workspaces\/acme\/hilos(\?.*)?$/, (r) => r.fulfill({ json: daemon.hilos }));
  const relevoDe = (url) => ({
    sujeto: url.includes('/hilos/') ? 'hilo' : 'tarjeta', referencia: 'x', workspace: 'acme', titulo: 't', hoja: daemon.hoja,
    lineas: daemon.hoja.trim().split('\n').length, ruta_anexo: '/home/u/.amnesia/relevos/login-1.md', avisos: daemon.avisos,
  });
  await page.route(/\/relevo$/, (r) => {
    daemon.relevos.push(new URL(r.request().url()).pathname);
    return r.fulfill({ json: relevoDe(r.request().url()) });
  });
  await page.route(/\/seguir$/, (r) => {
    const ruta = new URL(r.request().url()).pathname;
    const cuerpo = JSON.parse(r.request().postData() ?? '{}');
    daemon.seguidos.push({ ruta, ...cuerpo });
    if (daemon.alSeguir) return daemon.alSeguir(r, ruta, cuerpo);
    return r.fulfill({ status: 201, json: {
      sesion: { id: 'ses-nueva', herramienta: cuerpo.agente }, terminal: 'ses-nueva', agente: cuerpo.agente, carpeta: '/work/acme/web',
      hoja: cuerpo.hoja, nota: `relevo de Claude a ${cuerpo.agente === 'opencode' ? 'OpenCode' : 'Claude'}`,
    } });
  });
  await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => ws.send(JSON.stringify(foto)));
  await page.routeWebSocket(/\/api\/terminales\/[^/]+\/ws$/, () => {});
  await page.goto(`${origen}/`);
  return { ctx, page, daemon, errores };
}

async function abrirTablero(page) {
  await page.locator('[aria-label="Tablero de acme"]').first().click(); // el riel: abre el tablero del workspace
  await page.locator('[data-tablero]').waitFor(ESPERA);
  await page.locator('[data-modo="sesiones"]').click(); // Tablero › Sesiones: la lista de hilos del workspace
  await page.locator('[data-sesiones]').waitFor(ESPERA);
}

/** «Seguir con…» de un hilo: se elige su fila en Sesiones y la acción está en el «···» de su inspector. */
async function seguirCon(page, nombre) {
  await page.locator('[data-sesion-fila]', { hasText: nombre }).click();
  await page.locator('[data-mas-hilo]').click();
  await page.getByRole('menuitem', { name: /Seguir con…/ }).click();
}
const hoja = (page) => page.locator('[data-seguir-con-hoja]');

describe('«Seguir con…» en un hilo', () => {
  it('muestra la hoja armada, se edita y lanza el agente elegido con lo que se ve', async () => {
    const { ctx, page, daemon, errores } = await abrir({ hilos: [hilo('login-1', 'Migra el login a OAuth', { ultimo_agente: 'claude' })] });
    await abrirTablero(page);
    await seguirCon(page, 'Migra el login a OAuth');
    await hoja(page).waitFor(ESPERA);
    await hoja(page).locator('[data-hoja]').waitFor(ESPERA);

    // La hoja es la que arma el daemon: secciones fijas, el anexo y las líneas.
    const texto = await hoja(page).locator('[data-hoja]').innerText();
    for (const seccion of ['## Objetivo', '## Hecho', '## Decisiones', '## Pendiente', '## Cómo probarlo', '## Ojo', '## Detalle']) assert.ok(texto.includes(seccion), seccion);
    assert.match(await hoja(page).locator('[data-anexo]').innerText(), /relevos\/login-1\.md/);
    assert.match(await hoja(page).locator('[data-lineas]').innerText(), /^\d+ líneas$/);
    assert.deepEqual(daemon.relevos, ['/api/workspaces/acme/hilos/login-1/relevo']);

    // «Editar la hoja» la vuelve editable; lo editado es lo que se lanza, con el agente elegido.
    assert.equal(await hoja(page).locator('[data-hoja-editor]').count(), 0);
    await hoja(page).locator('[data-editar-hoja]').click();
    const editor = hoja(page).locator('[data-hoja-editor]');
    assert.equal(await editor.inputValue(), HOJA);
    await editor.fill(`${HOJA}- Ojo extra: no toques el callback\n`);
    await hoja(page).locator('[data-agente="opencode"]').click();
    assert.equal(await hoja(page).locator('[data-agente="opencode"]').getAttribute('aria-pressed'), 'true');
    assert.match(await hoja(page).locator('.b-hoja__pie .b-boton--primaria').innerText(), /Seguir con OpenCode/);
    await hoja(page).locator('.b-hoja__pie .b-boton--primaria').click();
    await hoja(page).waitFor({ state: 'detached', ...ESPERA });

    assert.equal(daemon.seguidos.length, 1);
    assert.equal(daemon.seguidos[0].ruta, '/api/workspaces/acme/hilos/login-1/seguir');
    assert.equal(daemon.seguidos[0].agente, 'opencode');
    assert.ok(daemon.seguidos[0].hoja.endsWith('- Ojo extra: no toques el callback\n'), 'lleva la hoja editada');

    // La sesión nueva es una pestaña del hilo (la Terminal general es aparte): se abre el hilo.
    await page.locator('[data-hilo-abierto]').waitFor(ESPERA);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('sin tocar nada arranca Claude con la hoja tal cual', async () => {
    const { ctx, page, daemon } = await abrir({ hilos: [hilo('login-1', 'Migra el login a OAuth')] });
    await abrirTablero(page);
    await seguirCon(page, 'Migra el login a OAuth');
    await hoja(page).locator('[data-hoja]').waitFor(ESPERA);
    assert.equal(await hoja(page).locator('[data-agente="claude"]').getAttribute('aria-pressed'), 'true', 'Claude es el agente por defecto');
    await hoja(page).locator('.b-hoja__pie .b-boton--primaria').click();
    await hoja(page).waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(daemon.seguidos.map((s) => [s.agente, s.hoja]), [['claude', HOJA]]);
    await ctx.close();
  });

  it('cancelar no lanza nada, y un daemon que falla muestra el motivo sin perder la hoja editada', async () => {
    const { ctx, page, daemon } = await abrir({ hilos: [hilo('login-1', 'Migra el login a OAuth')] });
    await abrirTablero(page);
    await seguirCon(page, 'Migra el login a OAuth');
    await hoja(page).locator('[data-hoja]').waitFor(ESPERA);
    await hoja(page).getByRole('button', { name: 'Cancelar' }).click();
    await hoja(page).waitFor({ state: 'detached' });
    assert.deepEqual(daemon.seguidos, []);

    daemon.alSeguir = (r) => r.fulfill({ status: 422, contentType: 'application/json', body: '{"error":"el agente no está instalado en este host: opencode no está en el PATH"}' });
    await seguirCon(page, 'Migra el login a OAuth');
    await hoja(page).locator('[data-hoja]').waitFor(ESPERA);
    await hoja(page).locator('[data-editar-hoja]').click();
    await hoja(page).locator('[data-hoja-editor]').fill('# Relevo editado\n- mi cambio\n');
    await hoja(page).locator('[data-agente="opencode"]').click();
    await hoja(page).locator('.b-hoja__pie .b-boton--primaria').click();
    await hoja(page).locator('[data-error]').waitFor(ESPERA);
    assert.match(await hoja(page).locator('[data-error]').innerText(), /opencode no está en el PATH/);
    assert.equal(await hoja(page).locator('[data-hoja-editor]').inputValue(), '# Relevo editado\n- mi cambio\n', 'la hoja editada se conserva');
    await ctx.close();
  });

  it('si el daemon avisa de algo al lanzar, la hoja lo dice antes de cerrarse', async () => {
    const { ctx, page, daemon } = await abrir({ hilos: [hilo('login-1', 'Migra el login a OAuth')] });
    daemon.alSeguir = (r, _ruta, cuerpo) => r.fulfill({ status: 201, json: {
      sesion: { id: 'ses-nueva', herramienta: 'claude' }, terminal: 'ses-nueva', agente: 'claude', carpeta: '/work/acme/web', hoja: cuerpo.hoja,
      nota: 'relevo de Claude a Claude', avisos: ['la sesión s1 sigue en curso en este trabajo: dos agentes en la misma carpeta se pisan'],
    } });
    await abrirTablero(page);
    await seguirCon(page, 'Migra el login a OAuth');
    await hoja(page).locator('[data-hoja]').waitFor(ESPERA);
    await hoja(page).locator('.b-hoja__pie .b-boton--primaria').click();
    await hoja(page).locator('[data-seguir-lanzado]').waitFor(ESPERA);
    assert.match(await hoja(page).locator('[data-aviso]').innerText(), /dos agentes en la misma carpeta/);
    assert.match(await hoja(page).innerText(), /relevo de Claude a Claude/);
    await hoja(page).getByRole('button', { name: 'Cerrar' }).click();
    await hoja(page).waitFor({ state: 'detached' });
    await ctx.close();
  });
});

describe('«Seguir con…» en una tarjeta', () => {
  it('arma la hoja de la tarjeta, la lanza y muestra la sesión nueva como pestaña de su terminal', async () => {
    const { ctx, page, daemon, errores } = await abrir({ tarjeta: true });
    await page.getByRole('button', { name: 'Atención' }).waitFor(ESPERA);
    await page.getByText('Roles para fotos').first().click();
    // «Seguir con…» ya no está en la cabecera: vive en el «···» del inspector de la tarjeta.
    await page.locator('[data-mas-tarjeta]').click();
    await page.getByRole('menuitem', { name: /Seguir con…/ }).click();
    await hoja(page).locator('[data-hoja]').waitFor(ESPERA);
    assert.deepEqual(daemon.relevos, ['/api/tableros/acme/tarjetas/ACME-142/relevo']);

    // La terminal nueva es de esta tarjeta: al lanzar, el daemon la lista y la pestaña sale y queda activa.
    daemon.terminales = [{ id: 'ses-nueva', tarjeta: 'ACME-142', cmd: ['bash', '-c', "AMNESIA_MANAGED=1 'claude'"], dir: '/work/acme/web', pid: 1, inicio: hace(1), clientes: 0, viva: true, codigo: 0 }];
    await hoja(page).locator('.b-hoja__pie .b-boton--primaria').click();
    await hoja(page).waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(daemon.seguidos.map((s) => [s.ruta, s.agente]), [['/api/tableros/acme/tarjetas/ACME-142/seguir', 'claude']]);
    await page.getByText('relevo', { exact: true }).waitFor(ESPERA);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('Archivos y Git del hilo enseñan la carpeta donde trabaja, por las rutas del hilo', async () => {
    const { ctx, page } = await abrir({ hilos: [hilo('login-1', 'Migra el login a OAuth')] });
    const pedidas = [];
    await page.route(/\/api\/workspaces\/acme\/hilos\/login-1\/archivos/, (q) => {
      pedidas.push(new URL(q.request().url()).pathname);
      return q.fulfill({ json: { raiz_tipo: 'repo', solo_lectura: false, rama: 'main', entradas: [{ nombre: 'callback.ts', ruta: 'callback.ts', dir: false, marca: 'M' }] } });
    });
    await page.route(/\/api\/workspaces\/acme\/hilos\/login-1\/git$/, (q) => {
      pedidas.push(new URL(q.request().url()).pathname);
      return q.fulfill({ json: { raiz_tipo: 'repo', solo_lectura: false, repo: 'web', rama: 'main', base: 'main', rama_checkout: '', adelante: 0, atras: 0, sin_push: 0, sin_commit: 1, sin_commits: false, escribible: true,
        preparados: [], cambios: [{ ruta: 'callback.ts', estado: 'M', anadidas: 3, quitadas: 1 }], sin_seguimiento: [], commits: [] } });
    });
    await abrirTablero(page);
    await page.locator('[data-sesion-fila]', { hasText: 'Migra el login a OAuth' }).dblclick();
    await page.locator('[data-hilo-abierto]').waitFor(ESPERA);
    await page.locator('[data-hilo-abierto] [data-segmento="files"]').click();
    await page.locator('[data-hilo-abierto]').getByText('callback.ts').first().waitFor(ESPERA);
    assert.match(await page.locator('[data-hilo-abierto]').innerText(), /carpeta del hilo/);
    await page.locator('[data-hilo-abierto] [data-segmento="git"]').click();
    await page.waitForFunction(() => true);
    await page.locator('[data-hilo-abierto]').getByText('callback.ts').first().waitFor(ESPERA);
    assert.ok(pedidas.includes('/api/workspaces/acme/hilos/login-1/archivos'), `archivos: ${pedidas}`);
    assert.ok(pedidas.includes('/api/workspaces/acme/hilos/login-1/git'), `git: ${pedidas}`);
    await ctx.close();
  });
});

