// Prueba e2e de la Arena (P10) con un Chromium real y la aplicación REAL compilada, sin daemon: estados
// (sin arena → arrancando → lista → apagada; sin receta; caída), Logs como pestaña ▣ de solo lectura,
// recarga al terminar el turno del agente (no en cada sondeo), «la receta cambió · Reiniciar», receta por
// repo en Configuración (se guarda al momento) y levantar al pasar a revisión, apagado por defecto.
//   node --test e2e/arena.test.mjs   (o npm run test:e2e)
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
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-arena-'));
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
const sesion = (tarjetaId, estado) => ({ id: `s-${tarjetaId}`, agente: 'claude', tablero: 'acme', tarjeta: tarjetaId, terminal: `t-${tarjetaId}`, worktree: '/w', estado, desde: hace(60), spec_vista: 1, tocado: false });

function foto(tarjetas, sesiones = []) {
  return {
    generada: hace(0),
    hosts: [{
      host: 'local', url: origen, propio: true, estado: 'despierto', version: 'test',
      tableros: [{ id: 'acme', nombre: 'Acme', prefijo: 'ACME', cursor: 9, tarjetas }], sesiones,
      workspaces: [{ nombre: 'acme', host: 'local', raiz: '/work/acme', repos: ['web', 'api'], contexto: [], tablero: 'acme', prefijo: 'ACME', identidad_propia: true }],
    }],
    resumen: [{ host: 'local', propio: true, estado: 'despierto' }],
  };
}

const RECETA = { origen: 'ninguno', nivel: 1, stack: 'node', comando: 'pnpm dev', app: { listo: '/health' }, datos: { tipo: 'postgres', servicio: 'db', cargar: 'pnpm db:seed' } };
const VACIA = { origen: 'ninguno', nivel: 0 };

async function abrir({ receta = RECETA, entorno = { estado: 'vacio', workspace: 'acme', repo: 'web' }, sesiones = [sesion('ACME-1', 'idle')] } = {}) {
  const ctx = await navegador.newContext({ viewport: { width: 1500, height: 950 } });
  const page = await ctx.newPage();
  const errores = [];
  page.on('pageerror', (e) => errores.push(String(e)));
  const d = {
    foto: foto([tarjeta('ACME-1', 'Migrar consultas', 'en-curso'), tarjeta('ACME-2', 'Exportar CSV', 'en-curso')], sesiones),
    entorno, receta: { web: receta, api: VACIA }, ciclo: [], guardadas: [], cargas: 0, sockets: [],
    // Tras «up», el siguiente GET dice «arrancando» y el otro «listo».
    tras: [],
  };
  const listo = () => ({ estado: 'listo', slug: 'acme-1', workspace: 'acme', repo: 'web', app: { puerto: 4703, url: `${origen}/arena-app` }, creado: hace(600), ultima_actividad: hace(30) });
  d.listo = listo;
  await page.route(/\/api\//, (q) => q.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
  await page.route(/\/api\/tableros\/acme$/, (q) => q.fulfill({ json: { id: 'acme', prefijo: 'ACME', nombre: 'Acme', personas: [], cursor: 9, columnas: [{ id: 'en-curso', nombre: 'En curso', rol: 'en-curso' }, { id: 'revision', nombre: 'Revisión', rol: 'revision' }] } }));
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-\d+$/, (q) => {
    const id = new URL(q.request().url()).pathname.split('/').at(-1);
    const t = d.foto.hosts[0].tableros[0].tarjetas.find((x) => x.id === id);
    return q.fulfill({ json: { ...t, tablero: 'acme', origen: { tipo: 'manual' }, entorno: {}, despliegue: {}, spec: [], bitacora: [], decisiones: [], problemas: [], sesiones: [], repos: [{ repo: 'web' }], creada: hace(9000), estado_desde: hace(3600) } });
  });
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-\d+\/entorno$/, (q) => {
    if (d.tras.length) d.entorno = d.tras.shift();
    return q.fulfill({ json: d.entorno });
  });
  await page.route(/\/api\/tableros\/acme\/tarjetas\/(ACME-\d+)\/entorno\/(up|down|destroy)$/, (q) => {
    const [, id, accion] = new URL(q.request().url()).pathname.match(/(ACME-\d+)\/entorno\/(\w+)$/);
    d.ciclo.push(`${id}:${accion}`);
    if (accion === 'up') { d.entorno = { estado: 'arrancando', workspace: 'acme', repo: 'web', creado: hace(0) }; d.tras = [d.entorno, listo()]; }
    else d.entorno = { estado: accion === 'down' ? 'apagado' : 'vacio', slug: 'acme-1', apagado_en: hace(5) };
    return q.fulfill({ json: d.entorno });
  });
  await page.route(/\/entorno\/logs(\?.*)?$/, (q) => q.fulfill({ json: { miembros: [{ nombre: 'web', tipo: 'proceso' }], lineas: [{ seq: 1, miembro: 'web', texto: '> web@1.0.0 dev' }, { seq: 2, miembro: 'web', texto: '[db] conectado a acme_1', nivel: 'info' }], ultimo: 2 } }));
  await page.route(/\/entorno\/inspector\/peticiones(\?.*)?$/, (q) => q.fulfill({ json: { peticiones: [{ id: 9, hora: hace(3), metodo: 'GET', ruta: '/api/polizas', estado: 200, duracion_ms: 184 }] } }));
  await page.route(/\/api\/workspaces\/acme\/entornos\/(\w+)\/manifiesto$/, async (q) => {
    const repo = new URL(q.request().url()).pathname.split('/').at(-2);
    if (q.request().method() === 'PUT') { const r = q.request().postDataJSON(); d.guardadas.push({ repo, r }); d.receta[repo] = r; return q.fulfill({ json: resp(repo, r, true) }); }
    return q.fulfill({ json: resp(repo, d.receta[repo], false) });
  });
  const resp = (repo, r, propio) => ({ workspace: 'acme', repo, origen: r.origen, efectivo: r, propio: propio ? r : null, borrador: RECETA, stacks: [], avisos: [] });
  await page.route(/\/arena-app/, (q) => { d.cargas++; return q.fulfill({ contentType: 'text/html', body: `<h1>app ${d.cargas}</h1>` }); });
  await page.route(/\/api\/yo$/, (q) => q.fulfill({ json: { persona: 'ana', host: 'local' } }));
  await page.route(/\/api\/terminales(\?.*)?$/, (q) => q.fulfill({ json: [] }));
  await page.route(/\/api\/workspaces\/acme\/hilos(\?.*)?$/, (q) => q.fulfill({ json: [] }));
  await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => { d.sockets.push(ws); ws.send(JSON.stringify(d.foto)); });
  await page.routeWebSocket(/\/api\/terminales\/[^/]+\/ws$/, () => {});
  d.publicar = (f) => { d.foto = f; for (const ws of d.sockets) ws.send(JSON.stringify(f)); };
  await page.goto(`${origen}/`);
  return { ctx, page, d, errores };
}

async function abrirArena(page, titulo = 'Migrar consultas') {
  await page.locator('[aria-label="Tablero de acme"]').first().click();
  await page.locator('[data-tablero]').waitFor(ESPERA);
  await page.locator('.h-tarjeta', { hasText: titulo }).dblclick();
  // La cabecera ya no tiene el botón Arena: se abre desde el inspector (prop Arena).
  await page.locator('[data-arena-inspector]').click();
  await page.locator('[data-arena]').waitFor(ESPERA);
}
const estadoArena = (page) => page.locator('[data-arena]').getAttribute('data-arena');
const esperar = async (f, msg) => { for (let i = 0; i < 80; i++) { if (await f()) return; await new Promise((r) => setTimeout(r, 100)); } assert.fail(msg); };

describe('Arena v2', () => {
  it('sin arena → Levantar → arrancando → lista con la app; Logs es la pestaña ▣; Parar la deja apagada', async () => {
    const { ctx, page, d, errores } = await abrir();
    await abrirArena(page);
    assert.equal(await estadoArena(page), 'sin-arena');
    assert.match(await page.locator('[data-arena-cuerpo="sin-arena"]').innerText(), /no tiene arena[\s\S]*pnpm dev · :47xx · seed pnpm db:seed[\s\S]*Levantar/);
    assert.match(await page.locator('[data-prop="arena"]').innerText(), /sin arena[\s\S]*Levantar/);
    await page.locator('[data-arena-cuerpo] [data-arena-levantar]').click();
    await esperar(async () => (await estadoArena(page)) === 'arrancando' || (await estadoArena(page)) === 'lista', 'pasa a arrancando');
    await esperar(async () => (await estadoArena(page)) === 'lista', 'queda lista');
    assert.deepEqual(d.ciclo, ['ACME-1:up']);
    await page.frameLocator('[data-arena-iframe]').locator('h1').waitFor(ESPERA);
    assert.match(await page.locator('[data-arena-host]').innerText(), /localhost:\d+\/arena-app|127\.0\.0\.1:\d+\/arena-app/);
    assert.match(await page.locator('[data-arena-estado]').innerText(), /lista\s*· 10 min/);
    assert.match(await page.locator('[data-prop="arena"]').innerText(), /lista · :4703/);
    await esperar(async () => (await page.locator('[data-arena-peticion]').count()) === 1, 'pie con la última petición');
    assert.match(await page.locator('[data-arena-peticion]').innerText(), /GET \/api\/polizas 200 · 184 ms/);
    assert.match(await page.locator('[data-arena-regla]').innerText(), /recarga al terminar el turno del agente/);
    // Logs: pestaña ▣ en el panel de terminales, de solo lectura.
    await page.locator('[data-arena-logs]').click();
    await page.locator('[data-logs-arena]').waitFor(ESPERA);
    await esperar(async () => /solo lectura[\s\S]*web@1\.0\.0 dev[\s\S]*conectado a acme_1/.test(await page.locator('[data-logs-arena]').innerText()), 'logs en la pestaña ▣');
    assert.equal(await page.locator('[data-logs-arena] textarea, [data-logs-arena] .xterm').count(), 0, 'no es una PTY');
    // Parar conserva los datos: queda «apagada» con Levantar.
    await page.locator('[data-arena-inspector]').click();
    await page.locator('[data-arena-parar]').click();
    await esperar(async () => (await estadoArena(page)) === 'apagada', 'queda apagada');
    assert.match(await page.locator('[data-arena-cuerpo="apagada"]').innerText(), /Apagada hoy[\s\S]*se conserva[\s\S]*Levantar/);
    assert.deepEqual(d.ciclo, ['ACME-1:up', 'ACME-1:down']);
    // Destruir solo desde «···», con hoja.
    await page.locator('[data-arena-mas]').click();
    await page.getByRole('menuitem', { name: 'Destruir…' }).click();
    await page.locator('[data-hoja="destruir-arena"]').waitFor(ESPERA);
    assert.match(await page.locator('[data-hoja="destruir-arena"]').innerText(), /base propia \(postgres\)/);
    await page.locator('[data-hoja="destruir-arena"]').getByRole('button', { name: 'Destruir' }).click();
    await esperar(async () => d.ciclo.length === 3, 'destruye');
    assert.equal(d.ciclo[2], 'ACME-1:destroy');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('recarga una vez al terminar el turno del agente; si cambió la receta, no recarga y ofrece Reiniciar', async () => {
    const { ctx, page, d, errores } = await abrir({ entorno: null, sesiones: [sesion('ACME-1', 'trabajando')] });
    d.entorno = d.listo();
    await abrirArena(page);
    await page.frameLocator('[data-arena-iframe]').locator('h1').waitFor(ESPERA);
    await page.waitForTimeout(4500); // un sondeo entero: no recarga sola
    assert.equal(d.cargas, 1, 'los sondeos no recargan la vista');
    d.publicar(foto([tarjeta('ACME-1', 'Migrar consultas', 'en-curso', { actualizada: hace(1) }), tarjeta('ACME-2', 'Exportar CSV', 'en-curso')], [sesion('ACME-1', 'idle')]));
    await esperar(async () => d.cargas === 2, 'recarga al terminar el turno');
    assert.match(await page.locator('[data-arena-regla]').innerText(), /recargada al terminar el turno/);
    // Siguiente turno con la receta cambiada: línea ámbar, sin recargar.
    d.publicar(foto([tarjeta('ACME-1', 'Migrar consultas', 'en-curso', { actualizada: hace(0) }), tarjeta('ACME-2', 'Exportar CSV', 'en-curso')], [sesion('ACME-1', 'trabajando')]));
    await page.waitForTimeout(300);
    d.receta.web = { ...RECETA, comando: 'pnpm start' };
    d.publicar(foto([tarjeta('ACME-1', 'Migrar consultas', 'en-curso'), tarjeta('ACME-2', 'Exportar CSV', 'en-curso')], [sesion('ACME-1', 'idle')]));
    await page.locator('[data-arena-receta-cambio]').waitFor(ESPERA);
    assert.equal(d.cargas, 2, 'con la receta cambiada no recarga');
    await page.locator('[data-arena-receta-cambio]').getByRole('button', { name: 'Reiniciar' }).click();
    await esperar(async () => d.ciclo.join() === 'ACME-1:down,ACME-1:up', 'reinicia: parar y levantar');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('sin receta pide configurarla; caída avisa en la Bandeja y ofrece Reintentar', async () => {
    const { ctx, page, d, errores } = await abrir({ receta: VACIA });
    await abrirArena(page);
    await esperar(async () => (await estadoArena(page)) === 'sin-receta', 'sin receta');
    assert.match(await page.locator('[data-arena-cuerpo="sin-receta"]').innerText(), /web no dice cómo arrancar[\s\S]*nada que proponer[\s\S]*Configurar receta…/);
    d.entorno = { estado: 'caido', slug: 'acme-1', motivo: 'exit 1', ultima_actividad: hace(120) };
    await esperar(async () => (await estadoArena(page)) === 'caida', 'pasa a caída');
    assert.match(await page.locator('[data-arena-cuerpo="caida"]').innerText(), /Se cayó hace 2 min · exit 1[\s\S]*conectado a acme_1[\s\S]*Reintentar[\s\S]*Ver logs/);
    // La estás viendo: sin toast, pero queda en la Bandeja como «interrumpe».
    assert.equal(await page.locator('[data-toast]').count(), 0);
    assert.equal(await page.locator('[data-insignia-bandeja]').getAttribute('data-insignia-bandeja'), 'atencion');
    await page.getByRole('button', { name: 'Bandeja', exact: true }).click();
    assert.match(await page.locator('[data-alerta="arena"]').innerText(), /ACME-1 · Migrar consultas[\s\S]*la arena se cayó[\s\S]*Ver/);
    await page.keyboard.press('Escape');
    // Configurar receta… lleva a Configuración › Workspace › Arena.
    d.entorno = { estado: 'vacio' };
    await esperar(async () => (await estadoArena(page)) === 'sin-receta', 'vuelve a sin receta');
    await page.locator('[data-arena-cuerpo="sin-receta"]').getByRole('button', { name: 'Configurar receta…' }).click();
    await page.locator('[data-receta-arena]').waitFor(ESPERA);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('la receta se guarda al momento por repo; levantar al pasar a revisión está apagado por defecto', async () => {
    const { ctx, page, d, errores } = await abrir();
    await page.locator('[aria-label="Tablero de acme"]').first().click();
    await page.locator('[data-tablero]').waitFor(ESPERA);
    // Apagado por defecto: pasar a revisión no levanta nada.
    d.publicar(foto([tarjeta('ACME-1', 'Migrar consultas', 'revision'), tarjeta('ACME-2', 'Exportar CSV', 'en-curso')], [sesion('ACME-1', 'idle')]));
    await page.waitForTimeout(600);
    assert.deepEqual(d.ciclo, []);
    await page.keyboard.press('Control+,');
    await page.locator('[data-config-pestana="workspace"]').click();
    const receta = page.locator('[data-receta-arena]');
    await receta.scrollIntoViewIfNeeded();
    await esperar(async () => /propuesta leída de node/.test(await page.locator('[data-receta-origen]').innerText()), 'origen de la receta');
    assert.equal(await page.locator('[data-receta-comando]').inputValue(), 'pnpm dev');
    assert.match(await receta.innerText(), /PORT[\s\S]*DATABASE_URL[\s\S]*ARENA_URL/);
    assert.equal(await page.locator('[data-segmentado="receta-al-revisar"] [aria-checked="true"]').innerText(), 'apagado');
    // Datos: Ninguno escribe la receta propia al momento.
    await page.locator('[data-segmentado="receta-datos"]').getByRole('radio', { name: 'Ninguno' }).click();
    await esperar(async () => d.guardadas.length === 1, 'guarda la receta');
    assert.equal(d.guardadas[0].repo, 'web');
    assert.equal(d.guardadas[0].r.datos, null);
    assert.equal(d.guardadas[0].r.comando, 'pnpm dev');
    await esperar(async () => /receta propia del workspace/.test(await page.locator('[data-receta-origen]').innerText()), 'ahora es propia');
    // Salud con ↵.
    await page.locator('[data-receta-salud]').fill('/up');
    await page.locator('[data-receta-salud]').press('Enter');
    await esperar(async () => d.guardadas.length === 2, 'guarda la salud');
    assert.equal(d.guardadas[1].r.app.listo, '/up');
    // Encender «levantar al pasar a revisión» y mover otra tarjeta a revisión: se levanta sola.
    await page.locator('[data-segmentado="receta-al-revisar"]').getByRole('radio', { name: 'encendido' }).click();
    d.publicar(foto([tarjeta('ACME-1', 'Migrar consultas', 'revision'), tarjeta('ACME-2', 'Exportar CSV', 'revision')], [sesion('ACME-1', 'idle')]));
    await esperar(async () => d.ciclo.length === 1, 'levanta al pasar a revisión');
    assert.deepEqual(d.ciclo, ['ACME-2:up']);
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});
