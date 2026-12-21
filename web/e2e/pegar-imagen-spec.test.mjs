// Prueba e2e de pegar una captura en el spec (Nueva tarjeta y Nuevo hilo) con un Chromium real y la
// aplicación REAL compilada, sin daemon: la imagen se sube como adjunto, queda ![captura N](adjunto:…) en el
// texto con su transcripción debajo, y eso es lo que se crea. Si transcribir falla, queda la imagen y se
// puede reintentar.
//   node --test e2e/pegar-imagen-spec.test.mjs   (o npm run test:e2e)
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
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-pegar-img-'));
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
const r = (id, titulo, extra = {}) => ({
  id, titulo, estado: 'en-curso', bloqueada: false, tipo: 'trabajo', actualizada: hace(3600), spec_version: 1, casillas_pendientes: 0, repo: 'web', ...extra,
});
// ACME-1 tiene la rama sin sesión (ya existe); ACME-2 la tiene abierta con su agente (otro worktree).
const TARJETAS = [
  r('ACME-1', 'Login con Google', { rama: 'feature/login-google', responsable: 'ana' }),
  r('ACME-2', 'Exportar a Excel', { rama: 'feature/exportar-excel' }),
];
const slug = (t) => t.toLowerCase().normalize('NFD').replace(/[̀-ͯ]/g, '').replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '');

async function abrir() {
  const ctx = await navegador.newContext({ viewport: { width: 1400, height: 950 } });
  const page = await ctx.newPage();
  const errores = [];
  page.on('pageerror', (e) => errores.push(String(e)));
  const daemon = { llamadas: [], subidas: [], transcribir: null };
  const foto = {
    generada: hace(0),
    hosts: [{
      host: 'local', url: origen, propio: true, estado: 'despierto', version: 'test',
      tableros: [{ id: 'acme', nombre: 'Acme', prefijo: 'ACME', cursor: 2, tarjetas: TARJETAS }],
      sesiones: [{ id: 's-2', agente: 'claude', tablero: 'acme', tarjeta: 'ACME-2', terminal: 'acme-2', worktree: '/w', estado: 'trabajando', desde: hace(60), spec_vista: 1, tocado: true }],
      workspaces: [{ nombre: 'acme', host: 'local', raiz: '/work/acme', repos: ['web', 'api'], contexto: [], tablero: 'acme', prefijo: 'ACME', identidad_propia: true }],
    }],
    resumen: [{ host: 'local', propio: true, estado: 'despierto' }],
  };
  const anotar = (q) => {
    const u = new URL(q.request().url());
    daemon.llamadas.push({ ruta: u.pathname.replace('/api/tableros/acme', ''), cuerpo: JSON.parse(q.request().postData() ?? '{}') });
  };
  await page.route(/\/api\//, (q) => q.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
  await page.route(/\/api\/tableros\/acme$/, (q) => q.fulfill({ json: {
    id: 'acme', prefijo: 'ACME', nombre: 'Acme', personas: ['ana'], cursor: 2,
    columnas: [{ id: 'por-hacer', nombre: 'Por hacer' }, { id: 'en-curso', nombre: 'En curso', rol: 'en-curso' }, { id: 'hecho', nombre: 'Hecho', rol: 'hecho' }],
  } }));
  await page.route(/\/api\/tableros\/acme\/sugerir-rama$/, (q) => {
    const c = JSON.parse(q.request().postData() ?? '{}');
    const tipo = c.tipo ?? 'feature';
    return q.fulfill({ json: { tipo, slug: slug(c.titulo), rama: `${tipo}/${slug(c.titulo)}`, origen: 'heuristica' } });
  });
  await page.route(/\/api\/tableros\/acme\/tarjetas$/, (q) => {
    anotar(q);
    const c = JSON.parse(q.request().postData() ?? '{}');
    return q.fulfill({ status: 201, json: { ...r('ACME-3', c.titulo), tablero: 'acme', origen: { tipo: 'manual' }, entorno: {}, despliegue: {}, spec: [], bitacora: [], decisiones: [], problemas: [], sesiones: [], creada: hace(0), estado_desde: hace(0) } });
  });
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-3\/(campo|nota|trabajar)$/, (q) => {
    anotar(q);
    return q.fulfill({ json: q.request().url().endsWith('trabajar') ? { terminal: 'acme-3', worktree: '/w3', rama: 'x', puerto: 0, retomada: false, existia: false } : { ok: true, avisos: [] } });
  });
  await page.route(/\/api\/workspaces\/acme\/adjuntos$/, async (q) => {
    daemon.subidas.push({ tipo: q.request().headers()['content-type'], bytes: (q.request().postDataBuffer() ?? Buffer.alloc(0)).length });
    const nombre = `20261105-12000${daemon.subidas.length}-abcdef0${daemon.subidas.length}.png`;
    return q.fulfill({ status: 201, json: { nombre, ref: `adjunto:${nombre}`, tipo: 'image/png', bytes: 68 } });
  });
  await page.route(/\/api\/workspaces\/acme\/adjuntos\/[^/]+\/transcribir$/, (q) => {
    if (daemon.transcribir) return daemon.transcribir(q);
    return q.fulfill({ json: { texto: 'Checkout - Error 500\nTypeError: cannot read total of undefined' } });
  });
  await page.route(/\/api\/workspaces\/acme\/hilos$/, (q) => {
    if (q.request().method() !== 'POST') return q.fulfill({ json: [] });
    anotar(q);
    return q.fulfill({ status: 201, json: { hilo: { id: 'ACME-H01', nombre: '', workspace: 'acme' }, terminal: 'ses-x', sesion: { id: 'x' } } });
  });
  await page.route(/\/api\/yo$/, (q) => q.fulfill({ json: { persona: 'ana', host: 'local' } }));
  await page.route(/\/api\/terminales(\?.*)?$/, (q) => q.fulfill({ json: [] }));
  await page.route(/\/api\/workspaces\/acme\/hilos(\?.*)?$/, (q) => q.fulfill({ json: [] }));
  await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => ws.send(JSON.stringify(foto)));
  await page.routeWebSocket(/\/api\/terminales\/[^/]+\/ws$/, () => {});
  await page.goto(`${origen}/`);
  await page.locator('[aria-label="Tablero de acme"]').first().click();
  await page.locator('[data-tarjeta="ACME-1"]').waitFor(ESPERA);
  await page.locator('body').press('n');
  const hoja = page.locator('[data-hoja="nueva-tarjeta"]');
  await hoja.waitFor(ESPERA);
  // Sin abrir claude: rama y worktree se crean al primer «Trabajar».
  if (await hoja.locator('[data-abrir-claude]').isChecked()) await hoja.locator('[data-abrir-claude]').uncheck();
  return { ctx, page, hoja, daemon, errores };
}

/** Con 8 repos o menos se eligen como chips; con más, desde la lista con búsqueda (H28). */
async function elegirRepo(hoja, repo = 'web') {
  const combo = hoja.locator('[data-nt-repo]');
  if (await combo.count()) {
    await combo.click();
    await hoja.page().locator(`[data-flotante="repos"] [data-repo-opcion="${repo}"]`).click();
  } else await hoja.locator(`[data-repo-opcion="${repo}"]`).click();
}
const primaria = (hoja) => hoja.locator('.b-hoja__pie .b-boton--primaria');

// PNG de 1×1 px.
const PNG = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';

/** Pega una imagen en el elemento como lo haría el navegador con Ctrl+V. */
async function pegarImagen(loc) {
  await loc.evaluate((el, b64) => {
    const bin = atob(b64), bytes = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
    const dt = new DataTransfer();
    dt.items.add(new File([bytes], 'captura.png', { type: 'image/png' }));
    el.focus();
    el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }));
  }, PNG);
}

describe('Pegar una captura en el spec', () => {
  it('se sube, queda referenciada con su transcripción y se crea así', async () => {
    const { ctx, hoja, daemon, errores } = await abrir();
    await hoja.locator('[data-nt-titulo]').fill('Arreglar checkout');
    const spec = hoja.locator('[data-nt-spec]');
    await spec.fill('Falla al pagar:');
    await pegarImagen(spec);
    await hoja.locator('[data-adjunto="1"][data-estado="listo"]').waitFor(ESPERA);
    const texto = await spec.inputValue();
    assert.match(texto, /^Falla al pagar:\n!\[captura 1\]\(adjunto:20261105-120001-abcdef01\.png\)\n\nCaptura 1, transcrita:\nCheckout - Error 500\nTypeError: cannot read total of undefined$/);
    assert.deepEqual(daemon.subidas, [{ tipo: 'image/png', bytes: 70 }]);
    assert.equal(await hoja.locator('[data-adjunto="1"] img').count(), 1, 'con miniatura');

    // Una segunda captura es la 2.
    await pegarImagen(spec);
    await hoja.locator('[data-adjunto="2"][data-estado="listo"]').waitFor(ESPERA);
    assert.match(await spec.inputValue(), /!\[captura 2\]\(adjunto:20261105-120002-abcdef02\.png\)/);

    await elegirRepo(hoja);
    await hoja.locator('[data-estado-rama="libre"]').waitFor(ESPERA);
    await primaria(hoja).click();
    await hoja.waitFor({ state: 'detached', ...ESPERA });
    const creada = daemon.llamadas.find((l) => l.ruta === '/tarjetas');
    assert.match(creada.cuerpo.spec, /!\[captura 1\]\(adjunto:20261105-120001-abcdef01\.png\)/);
    assert.match(creada.cuerpo.spec, /Captura 1, transcrita:\nCheckout - Error 500/);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('si transcribir falla queda la imagen, se avisa, y «Reintentar» la transcribe', async () => {
    const { ctx, hoja, daemon } = await abrir();
    const spec = hoja.locator('[data-nt-spec]');
    let veces = 0;
    daemon.transcribir = (q) => (++veces === 1
      ? q.fulfill({ status: 500, contentType: 'application/json', body: '{"error":"claude -p: sin red"}' })
      : q.fulfill({ json: { texto: 'Botón: Reintentar pago' } }));
    await pegarImagen(spec);
    await hoja.locator('[data-adjunto="1"][data-estado="error"]').waitFor(ESPERA);
    assert.equal(await spec.inputValue(), '![captura 1](adjunto:20261105-120001-abcdef01.png)\n\n', 'la imagen queda, sin marca colgando');
    assert.match(await hoja.locator('[data-adjunto="1"]').getAttribute('title'), /sin red/);
    await hoja.locator('[data-reintentar-transcripcion]').click();
    await hoja.locator('[data-adjunto="1"][data-estado="listo"]').waitFor(ESPERA);
    assert.match(await spec.inputValue(), /!\[captura 1\]\(adjunto:20261105-120001-abcdef01\.png\)\n\nCaptura 1, transcrita:\nBotón: Reintentar pago/);
    await ctx.close();
  });

  it('una imagen rechazada por el daemon no deja nada en el texto', async () => {
    const { ctx, page, hoja } = await abrir();
    await page.route(/\/api\/workspaces\/acme\/adjuntos$/, (q) => q.fulfill({ status: 415, contentType: 'application/json', body: '{"error":"lo pegado no es una imagen PNG, JPEG, GIF o WebP"}' }));
    const spec = hoja.locator('[data-nt-spec]');
    await spec.fill('Hola');
    await pegarImagen(spec);
    await hoja.locator('[data-adjunto="1"][data-estado="error"]').waitFor(ESPERA);
    assert.equal(await spec.inputValue(), 'Hola\n');
    assert.match(await hoja.locator('[data-adjunto="1"]').getAttribute('title'), /no es una imagen/);
    await ctx.close();
  });
});
