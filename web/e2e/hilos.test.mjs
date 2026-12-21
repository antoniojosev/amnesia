// Prueba e2e de los hilos abiertos junto al tablero, con un Chromium real y la aplicación REAL
// compilada, sin daemon: el «daemon de prueba» vive aquí. Playwright contesta la foto, el tablero
// y GET/PUT de los hilos, de modo que la prueba decide qué hilos hay y ve qué pide la interfaz.
//   node --test e2e/hilos.test.mjs   (o npm run test:e2e)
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
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-hilos-'));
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

/** Un hilo como lo devuelve GET /api/workspaces/{ws}/hilos?abiertos=1. */
const hilo = (id, nombre, extra = {}) => ({
  id, workspace: 'acme', nombre, estado: 'abierto', creado: hace(3600), carpeta: '/work/acme/web', sesiones: 1, vivas: 0, auto: false, ...extra,
});

/**
 * Abre la aplicación contra un daemon de prueba y va al tablero del workspace «acme». `daemon.hilos`
 * es lo que contesta el GET (la prueba lo cambia); `daemon.uniones` guarda cada PUT recibido; con
 * `antiguo` el daemon no conoce la ruta de los hilos (404).
 */
async function abrir({ hilos = [], antiguo = false, alUnir } = {}) {
  const ctx = await navegador.newContext({ viewport: { width: 1400, height: 800 } });
  const page = await ctx.newPage();
  const errores = [];
  page.on('pageerror', (e) => errores.push(String(e)));
  const daemon = { hilos, uniones: [], consultas: [] };
  const foto = {
    generada: hace(0),
    hosts: [{
      host: 'local', url: origen, propio: true, estado: 'despierto', version: 'test',
      tableros: [{ id: 'acme', nombre: 'Acme', prefijo: 'ACME', cursor: 1, tarjetas: [] }],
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
  await page.route(/\/api\/yo$/, (r) => r.fulfill({ json: { persona: 'ana', host: 'local' } }));
  await page.route(/\/api\/terminales(\?.*)?$/, (r) => r.fulfill({ json: [] }));
  await page.route(/\/api\/workspaces\/acme\/hilos(\?.*)?$/, (r) => {
    daemon.consultas.push(new URL(r.request().url()).search);
    if (antiguo) return r.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' });
    return r.fulfill({ json: daemon.hilos });
  });
  await page.route(/\/api\/workspaces\/acme\/sesiones\/[^/]+\/hilo$/, (r) => {
    const sesion = decodeURIComponent(new URL(r.request().url()).pathname.split('/').at(-2));
    const cuerpo = JSON.parse(r.request().postData() ?? '{}');
    daemon.uniones.push({ metodo: r.request().method(), sesion, ...cuerpo });
    alUnir?.(daemon, sesion, cuerpo.hilo);
    return r.fulfill({ json: { sesion: { id: sesion } } });
  });
  await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => ws.send(JSON.stringify(foto)));
  await page.routeWebSocket(/\/api\/terminales\/[^/]+\/ws$/, () => {});
  await page.goto(`${origen}/`);
  await page.locator('[aria-label="Tablero de acme"]').first().click(); // el riel: abre el tablero del workspace
  await page.locator('[data-tablero]').waitFor(ESPERA);
  // v2: la Lateral ya no tiene «Hilos»; los hilos del workspace se listan en Tablero › Sesiones.
  await page.locator('[data-modo="sesiones"]').click();
  await page.locator('[data-sesiones]').waitFor(ESPERA);
  return { ctx, page, daemon, errores };
}

const fila = (page, nombre) => page.locator('[data-sesion-fila]', { hasText: nombre });
const filaHilo = (page, id) => page.locator(`[data-hilo="${id}"]`);
const total = (page) => page.locator('[data-modo="sesiones"] .tj-segmento__n');

describe('hilos abiertos del workspace', () => {
  it('Sesiones lista los hilos del workspace con su nombre, sus sesiones, lo último y el que sigue en curso', async () => {
    const { ctx, page, daemon, errores } = await abrir({
      hilos: [
        hilo('login-1', 'Migra el login a OAuth', { sesiones: 3, vivas: 1, ultimo_agente: 'claude', resumen: 'Quedó el callback; falta el refresco del token.' }),
        hilo('docs-2', 'Notas del despliegue', { carpeta: '/work/acme/docs', sesiones: 1, ultimo_agente: 'codex' }),
      ],
    });
    await fila(page, 'Migra el login a OAuth').waitFor(ESPERA);
    assert.equal(await page.locator('[data-sesion-fila]').count(), 2);
    assert.equal(await total(page).innerText(), '2');

    const login = await fila(page, 'Migra el login a OAuth').innerText();
    assert.match(login, /\b3\b/, 'cuántas sesiones');
    assert.match(login, /falta el refresco del token/);
    // H08: viva en el daemon pero sin terminal que el sensor vea → no se sabe si trabaja: no pinta ◐.
    assert.doesNotMatch(login, /◐/, 'viva fuera de amnesia no es «trabajando»');
    const docs = await fila(page, 'Notas del despliegue').innerText();
    assert.match(docs, /\b1\b/);
    assert.match(docs, /○/, 'sin sesión en curso');
    assert.ok(daemon.consultas.length > 0 && daemon.consultas.every((q) => q.includes('semana=1')), `pide los de la semana: ${daemon.consultas}`);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('sin hilos lo dice, y un daemon que no los conoce no rompe la vista', async () => {
    const vacio = await abrir({ hilos: [] });
    await vacio.page.getByText('Sin hilos esta semana', { exact: false }).waitFor(ESPERA);
    assert.deepEqual(vacio.errores, []);
    await vacio.ctx.close();

    const viejo = await abrir({ antiguo: true });
    await viejo.page.getByText('Sin hilos esta semana', { exact: false }).waitFor(ESPERA);
    assert.equal(await total(viejo.page).innerText(), '0');
    assert.deepEqual(viejo.errores, []);
    await viejo.ctx.close();
  });

  // «Unir a…» vivía en la vista Hilos (vistas/Hilos.tsx + partes/HilosAbiertos.tsx). Desde el cambio a la
  // UI v2 esa vista ya no tiene entrada (la Lateral perdió «Hilos» y nada llama a estado.abrirHilos), y ni
  // la lista Sesiones ni el inspector del hilo ofrecen unir una sesión a otro hilo. Se omiten hasta que
  // «Unir a…» tenga sitio en la v2; los cuerpos se conservan tal cual (usan la vista Hilos, `[data-hilo]`).
  it.skip('«Unir a…»: el hilo creado solo propone el que se parece, se une con un clic y la lista se refresca', async () => {
    const { ctx, page, daemon, errores } = await abrir({
      hilos: [
        hilo('login-1', 'Migra el login a OAuth', { sesiones: 2 }),
        hilo('web-2', 'web (2)', { auto: true, vivas: 1, ultimo_agente: 'claude', propuesta: { sesion: 's-web', hilo: { id: 'login-1', nombre: 'Migra el login a OAuth' }, misma_carpeta: true } }),
      ],
      // El daemon real retira el hilo que se creó solo cuando su sesión se une a otro.
      alUnir: (d, _sesion, destino) => { d.hilos = d.hilos.filter((h) => h.id === destino); },
    });
    await filaHilo(page, 'web-2').waitFor(ESPERA);
    const boton = filaHilo(page, 'web-2').locator('[data-unir="login-1"]');
    assert.match(await boton.innerText(), /Unir a «Migra el login a OAuth»/);
    assert.equal(await filaHilo(page, 'login-1').locator('[data-unir]').count(), 0, 'solo el hilo creado solo se une a otro');

    await boton.click();
    await filaHilo(page, 'web-2').waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(daemon.uniones, [{ metodo: 'PUT', sesion: 's-web', hilo: 'login-1' }]);
    assert.equal(await page.locator('[data-hilo]').count(), 1);
    assert.equal(await page.locator('[data-hilos-total]').innerText(), '1');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it.skip('«Unir a…» también deja elegir otro hilo de la lista', async () => {
    const { ctx, page, daemon } = await abrir({
      hilos: [
        hilo('a-1', 'Checkout'),
        hilo('b-2', 'Reportes'),
        hilo('web-3', 'web', { auto: true, propuesta: { sesion: 's-3', hilo: { id: 'a-1', nombre: 'Checkout' }, misma_carpeta: false } }),
      ],
      alUnir: (d, _s, destino) => { d.hilos = d.hilos.filter((h) => h.id !== 'web-3' || destino === ''); },
    });
    const selector = filaHilo(page, 'web-3').locator('[data-unir-a]');
    await selector.waitFor(ESPERA);
    assert.deepEqual(await selector.locator('option').allInnerTexts(), ['Unir a…', 'Checkout', 'Reportes']);
    await selector.selectOption('b-2');
    await filaHilo(page, 'web-3').waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(daemon.uniones, [{ metodo: 'PUT', sesion: 's-3', hilo: 'b-2' }]);
    await ctx.close();
  });

  it.skip('un hilo creado solo sin propuesta también se puede unir a otro desde el selector', async () => {
    const { ctx, page, daemon } = await abrir({
      hilos: [
        hilo('a-1', 'Checkout', { carpeta: '/work/acme/api' }),
        hilo('web-3', 'web', { auto: true, sesion: 's-solo' }), // sin carpeta ni palabras en común: no hay propuesta
        hilo('hecho-4', 'Hecho a mano', { sesiones: 1 }), // un hilo no auto no ofrece unir
      ],
      alUnir: (d, _s, destino) => { d.hilos = d.hilos.filter((h) => h.id !== 'web-3' || destino === ''); },
    });
    const sel = filaHilo(page, 'web-3');
    await sel.waitFor(ESPERA);
    assert.equal(await sel.locator('[data-unir]').count(), 0, 'sin propuesta no hay botón directo');
    assert.equal(await filaHilo(page, 'hecho-4').locator('[data-unir-a]').count(), 0);
    const selector = sel.locator('[data-unir-a]');
    await selector.waitFor(ESPERA);
    await selector.selectOption('a-1');
    await sel.waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(daemon.uniones, [{ metodo: 'PUT', sesion: 's-solo', hilo: 'a-1' }]);
    await ctx.close();
  });

  it.skip('si unir falla muestra el error y deja el hilo donde estaba', async () => {
    const { ctx, page } = await abrir({
      hilos: [
        hilo('a-1', 'Checkout'),
        hilo('web-3', 'web', { auto: true, propuesta: { sesion: 's-3', hilo: { id: 'a-1', nombre: 'Checkout' }, misma_carpeta: true } }),
      ],
    });
    await page.route(/\/api\/workspaces\/acme\/sesiones\/s-3\/hilo$/, (r) => r.fulfill({ status: 409, contentType: 'application/json', body: '{"error":"el hilo está cerrado"}' }));
    await filaHilo(page, 'web-3').locator('[data-unir]').click();
    await page.getByText('el hilo está cerrado').waitFor(ESPERA);
    assert.equal(await filaHilo(page, 'web-3').count(), 1);
    await ctx.close();
  });
});
