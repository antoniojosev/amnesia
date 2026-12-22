// Prueba e2e de Alertas y Bandeja v2 (P9) con un Chromium real y la aplicación REAL compilada, sin daemon:
// el nivel lo fija el evento (pregunta, sesión caída y host = interrumpe; revisión y subtareas = insignia),
// la Bandeja trae solo lo tuyo, la insignia azul se apaga al ver la tarjeta o con «Marcar visto», lo que
// interrumpe sale en toast una sola vez (no si ya lo estás viendo) y la notificación del sistema no lleva
// detalle.
//   node --test e2e/alertas.test.mjs   (o npm run test:e2e)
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
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-alertas-'));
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
const tarjeta = (id, titulo, estado, extra = {}) => ({ id, titulo, estado, bloqueada: false, tipo: 'trabajo', actualizada: hace(120), spec_version: 1, casillas_pendientes: 0, repo: 'web', ...extra });
const sesion = (tarjetaId, estado, extra = {}) => ({ id: `s-${tarjetaId}`, agente: 'claude', tablero: 'acme', tarjeta: tarjetaId, terminal: `t-${tarjetaId}`, worktree: '/w', estado, desde: hace(60), spec_vista: 1, tocado: false, ...extra });

function fotoCon(tarjetas, sesiones, { empresaDormido = true } = {}) {
  return {
    generada: hace(0),
    hosts: [{
      host: 'local', url: origen, propio: true, estado: 'despierto', version: 'test',
      tableros: [{ id: 'acme', nombre: 'Acme', prefijo: 'ACME', cursor: 9, tarjetas }], sesiones,
      workspaces: [{ nombre: 'acme', host: 'local', raiz: '/work/acme', repos: ['web'], contexto: [], tablero: 'acme', prefijo: 'ACME', identidad_propia: true }],
    }],
    resumen: [{ host: 'local', propio: true, estado: 'despierto' }, ...(empresaDormido ? [{ host: 'empresa', propio: false, estado: 'dormido' }] : [])],
  };
}

const BASE = [
  tarjeta('ACME-1', 'Migrar consultas', 'en-curso'),
  tarjeta('ACME-2', 'Panel admin', 'en-curso'),
  tarjeta('ACME-3', 'Exportar CSV', 'revision'),
  tarjeta('ACME-4', 'Lo de Beto', 'revision', { responsable: 'beto' }),
  tarjeta('ACME-5', 'Ya hecha', 'hecho'),
  tarjeta('ACME-6', 'Madre', 'en-curso', { hijas: 2, hijas_hechas: 2 }),
];
const SESIONES = [
  sesion('ACME-1', 'te-necesita', { necesita: 'pregunta' }), sesion('ACME-2', 'falló'), sesion('ACME-3', 'terminada'),
  sesion('ACME-4', 'terminada'), sesion('ACME-6', 'idle'),
];

// Notification de mentira: anota título y cuerpo. `oculta` simula la pestaña del navegador sin foco.
function falsa(oculta) {
  window.__notificaciones = [];
  class N { constructor(titulo, op) { window.__notificaciones.push({ titulo, cuerpo: op?.body }); } close() {} static requestPermission() { return Promise.resolve('granted'); } }
  N.permission = 'granted';
  window.Notification = N;
  try { localStorage.setItem('amnesia.notificar', '1'); } catch { /* sin almacenamiento */ }
  if (oculta) document.hasFocus = () => false;
  window.__abiertos = [];
  window.open = (url) => { window.__abiertos.push(url); return null; };
}

async function abrir({ oculta = false, actualizacion } = {}) {
  const ctx = await navegador.newContext({ viewport: { width: 1500, height: 950 } });
  await ctx.addInitScript(falsa, oculta);
  const page = await ctx.newPage();
  const errores = [];
  page.on('pageerror', (e) => errores.push(String(e)));
  const daemon = { foto: fotoCon(BASE, SESIONES), sockets: [] };
  await page.route(/\/api\//, (q) => q.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
  await page.route(/\/api\/tableros\/acme$/, (q) => q.fulfill({ json: { id: 'acme', prefijo: 'ACME', nombre: 'Acme', personas: [], cursor: 9, columnas: [{ id: 'en-curso', nombre: 'En curso', rol: 'en-curso' }, { id: 'revision', nombre: 'Revisión', rol: 'revision' }, { id: 'hecho', nombre: 'Hecho', rol: 'hecho' }] } }));
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-\d+$/, (q) => {
    const id = new URL(q.request().url()).pathname.split('/').at(-1);
    const t = daemon.foto.hosts[0].tableros[0].tarjetas.find((x) => x.id === id);
    return q.fulfill({ json: { ...t, tablero: 'acme', origen: { tipo: 'manual' }, entorno: {}, despliegue: {}, spec: [], bitacora: [], decisiones: [], problemas: [], sesiones: [], repos: [], creada: hace(9000), estado_desde: hace(3600) } });
  });
  await page.route(/\/api\/yo$/, (q) => q.fulfill({ json: { persona: 'ana', host: 'local' } }));
  if (actualizacion) await page.route(/\/api\/actualizacion$/, (q) => q.fulfill({ json: actualizacion }));
  await page.route(/\/api\/terminales(\?.*)?$/, (q) => q.fulfill({ json: [] }));
  await page.route(/\/api\/workspaces\/acme\/hilos(\?.*)?$/, (q) => q.fulfill({ json: [] }));
  await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => { daemon.sockets.push(ws); ws.send(JSON.stringify(daemon.foto)); });
  await page.routeWebSocket(/\/api\/terminales\/[^/]+\/ws$/, () => {});
  const publicar = (foto) => { daemon.foto = foto; for (const ws of daemon.sockets) ws.send(JSON.stringify(foto)); };
  await page.goto(`${origen}/`);
  await page.locator('[data-insignia-bandeja]').waitFor(ESPERA);
  return { ctx, page, daemon, errores, publicar };
}

const bandeja = (page) => page.locator('[data-bandeja]');
async function abrirBandeja(page) {
  if (!(await bandeja(page).count())) await page.getByRole('button', { name: 'Bandeja', exact: true }).click();
  await bandeja(page).waitFor(ESPERA);
}
const titulos = (page, seccion) => page.locator(`[data-bandeja-seccion="${seccion}"] [data-alerta-id] .b-fila__titulo`).allInnerTexts();

describe('Alertas y Bandeja v2', () => {
  it('el nivel lo fija el evento y la Bandeja trae solo lo tuyo; lo silencioso no llega', async () => {
    const { ctx, page, errores } = await abrir();
    assert.equal(await page.locator('[data-insignia-bandeja]').getAttribute('data-insignia-bandeja'), 'atencion');
    assert.equal(await page.locator('[data-insignia-bandeja]').innerText(), '3');
    await abrirBandeja(page);
    assert.deepEqual((await titulos(page, 'necesitan')).sort(), ['ACME-1 · Migrar consultas', 'ACME-2 · Panel admin', 'empresa']);
    assert.deepEqual((await titulos(page, 'novedades')).sort(), ['ACME-3 · Exportar CSV', 'ACME-6 · Madre']);
    const todo = await bandeja(page).innerText();
    assert.doesNotMatch(todo, /ACME-4|ACME-5/, 'ni lo de otra persona ni lo silencioso');
    assert.match(await page.locator('[data-alerta="pregunta"]').innerText(), /espera tu respuesta[\s\S]*Responder/);
    assert.match(await page.locator('[data-alerta="caida"]').innerText(), /se detuvo[\s\S]*Ver terminal/);
    assert.match(await page.locator('[data-alerta="host"]').innerText(), /no responde[\s\S]*Reintentar/);
    assert.deepEqual(await page.evaluate(() => window.__notificaciones), [], 'lo que ya estaba al cargar no avisa');
    assert.equal(await page.locator('[data-toast]').count(), 0);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('la insignia azul se apaga al ver la tarjeta y con «Marcar visto», y se recuerda', async () => {
    const { ctx, page, errores } = await abrir();
    await abrirBandeja(page);
    await page.locator('[data-alerta="revision"]').click();
    await page.locator('[data-segmento="terminal"]').waitFor(ESPERA);
    await abrirBandeja(page);
    assert.deepEqual(await titulos(page, 'novedades'), ['ACME-6 · Madre']);
    await page.locator('[data-marcar-visto]').click();
    // R16: una sección sin nada no se pinta.
    await page.locator('[data-bandeja-seccion="novedades"]').waitFor({ state: 'detached', ...ESPERA });
    assert.equal(await page.locator('[data-marcar-visto]').getAttribute('aria-disabled'), 'true');
    await page.reload();
    await abrirBandeja(page);
    assert.deepEqual(await titulos(page, 'novedades'), []);
    // Lo que interrumpe no se apaga por verlo: solo al resolverse.
    assert.equal((await titulos(page, 'necesitan')).length, 3);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('lo nuevo que interrumpe sale en toast una vez y no si ya lo estás viendo; se resuelve y desaparece', async () => {
    const { ctx, page, errores, publicar } = await abrir();
    // Abrir ACME-7 antes de que te necesite: luego no habrá toast porque ya lo estás viendo.
    const con7 = (estado7) => fotoCon([...BASE, tarjeta('ACME-7', 'Mirando', 'en-curso'), tarjeta('ACME-8', 'Otra', 'en-curso')],
      [...SESIONES, sesion('ACME-7', estado7, estado7 === 'te-necesita' ? { necesita: 'pregunta' } : {}), sesion('ACME-8', 'trabajando')]);
    publicar(con7('trabajando'));
    await page.locator('[aria-label="Tablero de acme"]').first().click();
    await page.locator('[data-tarjeta="ACME-7"]').dblclick();
    await page.locator('[data-segmento="terminal"]').waitFor(ESPERA);
    publicar(con7('te-necesita'));
    await page.waitForFunction(() => document.querySelector('[data-insignia-bandeja]')?.textContent === '4');
    await page.waitForTimeout(300);
    assert.equal(await page.locator('[data-toast]').count(), 0, 'ya lo estás viendo');
    // ACME-8 pasa a necesitarte con otra tarjeta abierta: toast con su acción, una sola vez.
    const f = con7('te-necesita');
    f.hosts[0].sesiones = f.hosts[0].sesiones.map((s) => (s.tarjeta === 'ACME-8' ? { ...s, estado: 'falló' } : s));
    publicar(f);
    const toast = page.locator('[data-toast]');
    await toast.waitFor(ESPERA);
    assert.match(await toast.innerText(), /ACME-8 · Otra · la sesión se detuvo[\s\S]*Ver terminal/);
    publicar({ ...f, generada: hace(0) });
    await page.waitForTimeout(300);
    assert.equal(await toast.count(), 1, 'nada avisa dos veces');
    // Se resuelve: el toast y la alerta se van.
    f.hosts[0].sesiones = f.hosts[0].sesiones.map((s) => (s.tarjeta === 'ACME-8' ? { ...s, estado: 'trabajando' } : s));
    publicar({ ...f });
    await toast.waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('sin foco, la notificación del sistema dice quién te necesita pero nunca el detalle', async () => {
    const { ctx, page, publicar } = await abrir({ oculta: true });
    await page.waitForTimeout(300);
    const f = fotoCon([...BASE, tarjeta('ACME-9', 'Borrar la tabla de clientes en prod', 'en-curso')], [...SESIONES, sesion('ACME-9', 'te-necesita', { necesita: 'pregunta' })]);
    publicar(f);
    await page.waitForFunction(() => window.__notificaciones.length > 0, null, ESPERA);
    const n = await page.evaluate(() => window.__notificaciones);
    assert.equal(n.length, 1);
    assert.equal(n[0].titulo, 'ACME-9 te necesita');
    assert.equal(n[0].cuerpo, 'Un agente espera tu respuesta.');
    assert.doesNotMatch(JSON.stringify(n), /Borrar|clientes|prod/);
    await ctx.close();
  });
  it('una versión nueva es novedad azul hasta verla; la de seguridad lo dice; al día o apagada no hay nada', async () => {
    const NUEVA = { activa: true, actual: 'v0.1.1', ultima: 'v0.2.0', hay: true, seguridad: true, url: 'https://github.com/antoniojosev/amnesia/releases/tag/v0.2.0', publicada: hace(3600) };
    const { ctx, page, errores } = await abrir({ actualizacion: NUEVA });
    await abrirBandeja(page);
    await page.locator('[data-alerta="version"]').waitFor(ESPERA);
    assert.ok((await titulos(page, 'novedades')).includes('amnesia v0.2.0'));
    assert.match(await page.locator('[data-alerta="version"]').innerText(), /actualización de seguridad · tienes v0\.1\.1[\s\S]*Ver novedades/);
    assert.equal(await page.locator('[data-toast]').count(), 0, 'una novedad no interrumpe');
    await page.locator('[data-alerta="version"] [data-accion-alerta]').click();
    assert.deepEqual(await page.evaluate(() => window.__abiertos), [NUEVA.url], 'abre las notas de la release');
    await abrirBandeja(page);
    assert.equal(await page.locator('[data-alerta="version"]').count(), 0, 'vista: ya no está');
    await page.reload();
    await page.locator('[data-insignia-bandeja]').waitFor(ESPERA);
    await abrirBandeja(page);
    await page.locator('[data-alerta]').first().waitFor(ESPERA);
    assert.equal(await page.locator('[data-alerta="version"]').count(), 0, 'y se recuerda al recargar');
    assert.deepEqual(errores, []);
    await ctx.close();

    // Sin seguridad, y «Marcar visto» también la apaga.
    const b = await abrir({ actualizacion: { ...NUEVA, ultima: 'v0.3.0', seguridad: false } });
    await abrirBandeja(b.page);
    await b.page.locator('[data-alerta="version"]').waitFor(ESPERA);
    assert.ok((await titulos(b.page, 'novedades')).includes('amnesia v0.3.0'));
    assert.match(await b.page.locator('[data-alerta="version"]').innerText(), /hay una versión nueva · tienes v0\.1\.1/);
    await b.page.locator('[data-marcar-visto]').click();
    assert.equal(await b.page.locator('[data-alerta="version"]').count(), 0);
    await b.ctx.close();

    for (const actualizacion of [
      { activa: true, actual: 'v0.2.0', ultima: 'v0.2.0', hay: false, seguridad: false },
      { activa: false, actual: 'dev', hay: false, seguridad: false },
      undefined, // daemon anterior: 404
    ]) {
      const c = await abrir({ actualizacion });
      await abrirBandeja(c.page);
      await c.page.locator('[data-alerta]').first().waitFor(ESPERA);
      await c.page.waitForTimeout(300);
      assert.equal(await c.page.locator('[data-alerta="version"]').count(), 0, JSON.stringify(actualizacion));
      assert.deepEqual(c.errores, []);
      await c.ctx.close();
    }
  });
});
