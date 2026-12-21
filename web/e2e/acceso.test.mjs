// Prueba e2e del acceso a la API (internal/acceso): con un Chromium real y la aplicación compilada, sin
// daemon. Un 401 «sin_credencial» del propio daemon enseña cómo entrar (lib/acceso.ts ignora los del proxy
// de otro host, /h/<host>/…, que son de ese host: sin vínculo).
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
const ESPERA = { timeout: 8000 };

before(async () => {
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-acceso-'));
  await build({ root: web, logLevel: 'warn', configFile: false, plugins: [solid()], build: { outDir: dist, emptyOutDir: true, target: 'es2022' } });
  ({ servidor, origen } = await servirDirectorio(dist));
  navegador = await chromium.launch({ executablePath: buscarChromium(), headless: true, args: ['--no-sandbox'] });
});

after(async () => {
  await navegador?.close();
  await new Promise((ok) => (servidor ? servidor.close(ok) : ok()));
  if (dist) rmSync(dist, { recursive: true, force: true });
});

const SIN = { status: 401, json: { error: 'falta la credencial de amnesia', codigo: 'sin_credencial' } };

describe('acceso a la API', () => {
  it('sin credencial enseña «amnesia open», no se cierra con Esc y «Copiar la orden» la copia', async () => {
    const ctx = await navegador.newContext({ viewport: { width: 1400, height: 900 } });
    await ctx.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: origen });
    const page = await ctx.newPage();
    const errores = [];
    page.on('pageerror', (e) => errores.push(String(e)));
    await page.route(/\/api\//, (q) => q.fulfill(SIN));
    await page.routeWebSocket(/\/ws$/, (ws) => ws.close());
    await page.goto(`${origen}/`);
    const hoja = page.locator('[data-hoja="sin-sesion"]');
    await hoja.waitFor(ESPERA);
    assert.equal((await hoja.locator('[data-orden]').innerText()).trim(), 'amnesia open');
    await page.keyboard.press('Escape');
    assert.ok(await hoja.isVisible(), 'Esc no la cierra');
    await hoja.getByRole('button', { name: 'Copiar la orden' }).click();
    await hoja.getByRole('button', { name: 'Copiada' }).waitFor(ESPERA);
    assert.equal(await page.evaluate(() => navigator.clipboard.readText()), 'amnesia open');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('Entornos: lista los hosts, vincula con un código y pregunta qué puede hacer allí el asistente', async () => {
    const ctx = await navegador.newContext({ viewport: { width: 1500, height: 950 } });
    const page = await ctx.newPage();
    const errores = [];
    page.on('pageerror', (e) => errores.push(String(e)));
    const hace = (seg) => new Date(Date.now() - seg * 1000).toISOString();
    const daemon = { vinculos: [], codigos: [], patches: [], concedidos: [{ id: 'c1', nombre: 'otro-orq', alcance: 'view', creado: hace(9000) }], revocados: [] };
    const foto = {
      generada: hace(0),
      hosts: [
        { host: 'local', url: origen, propio: true, estado: 'despierto', version: 'v2', tableros: [{ id: 'acme', nombre: 'Acme', prefijo: 'ACME', cursor: 1, tarjetas: [] }], sesiones: [],
          workspaces: [{ nombre: 'acme', host: 'local', raiz: '/work/acme', repos: ['web'], contexto: [], tablero: 'acme', prefijo: 'ACME', identidad_propia: true, puertos: [4000, 4099] }] },
        { host: 'trabajo', url: 'http://127.0.0.1:9811', propio: false, estado: 'despierto', version: 'v2', vinculado: true, alcance: 'control', tipo: 'linux', etiqueta: 'Empresa', tableros: [], sesiones: [],
          workspaces: [{ nombre: 'nimbo', host: 'trabajo', raiz: '/w/nimbo', repos: [], contexto: [], tablero: 'nub', prefijo: 'NUB', puertos: [4050, 4150] }] },
      ],
      resumen: [{ host: 'local', propio: true, estado: 'despierto' }],
    };
    await page.route(/\/api\//, (q) => q.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
    await page.route(/\/api\/yo$/, (q) => q.fulfill({ json: { persona: 'ana', host: 'local' } }));
    await page.route(/\/api\/tableros\/acme$/, (q) => q.fulfill({ json: { id: 'acme', prefijo: 'ACME', nombre: 'Acme', personas: [], cursor: 1, columnas: [{ id: 'en-curso', nombre: 'En curso', rol: 'en-curso' }] } }));
    await page.route(/\/api\/acceso\/yo$/, (q) => q.fulfill({ json: { clase: 'persona', modo: 'enforce', host: 'local' } }));
    await page.route(/\/api\/acceso\/vinculos$/, (q) => {
      if (q.request().method() === 'POST') {
        const { codigo, etiqueta } = q.request().postDataJSON();
        daemon.codigos.push({ codigo, etiqueta });
        if (!codigo.startsWith('amnesia-link-v1.')) return q.fulfill({ status: 400, json: { error: 'eso no es un código de vínculo de amnesia' } });
        daemon.vinculos.push({ host: 'nube', url: 'http://127.0.0.1:9812', alcance: 'control', agregado: hace(0) });
        return q.fulfill({ status: 201, json: { host: 'nube', alcance: 'control', version: 'v2' } });
      }
      return q.fulfill({ json: daemon.vinculos });
    });
    await page.route(/\/api\/acceso\/vinculos\/sugerencias$/, (q) => q.fulfill({ json: [{ host: 'nube', url: 'http://127.0.0.1:9812', version: 'v2' }] }));
    await page.route(/\/api\/aislamiento$/, (q) => q.fulfill({ json: q.request().url().includes('/h/trabajo/') ? []
      : [{ clave: 'docker', nivel: 'riesgo', texto: 'Este usuario está en el grupo docker', arreglo: 'Usa Docker sin root' }] }));
    await page.route(/\/api\/acceso\/concedidos$/, (q) => q.fulfill({ json: daemon.concedidos }));
    await page.route(/\/h\/nube\/api\/config$/, (q) => { daemon.patches.push(q.request().postDataJSON()); return q.fulfill({ json: { archivo: '', ajustes: [], valores: {} } }); });
    // La última ruta registrada gana: la general primero.
    await page.routeWebSocket(/\/ws$/, (ws) => ws.close());
    await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => ws.send(JSON.stringify(foto)));
    await page.goto(`${origen}/`);
    await page.locator('[aria-label="Tablero de acme"]').first().click();
    await page.keyboard.press('Control+,');
    await page.locator('[data-config-de="entornos"]').first().click();
    const lista = page.locator('[data-entornos]');
    await lista.locator('[data-entorno="trabajo"]').waitFor(ESPERA);
    assert.match(await lista.locator('[data-entorno="local"]').innerText(), /este entorno/);
    assert.match(await lista.locator('[data-entorno="trabajo"]').innerText(), /Empresa[\s\S]*otro usuario o entorno[\s\S]*control/);
    assert.match(await page.locator('[data-sugerencias]').innerText(), /nube · 127\.0\.0\.1:9812/);
    assert.match(await page.locator('[data-concedidos]').innerText(), /otro-orq[\s\S]*solo ver/);
    await lista.locator('[data-entorno="local"] [data-hallazgo="docker"]').waitFor(ESPERA);
    assert.equal(await lista.locator('[data-entorno="trabajo"] [data-hallazgo]').count(), 0);
    assert.match(await page.locator('[data-choques-puertos]').innerText(), /local\/acme \(4000–4099\) y Empresa\/nimbo \(4050–4150\)/);

    // Un texto que no es un código se rechaza con el mensaje del daemon.
    await page.locator('[data-codigo-vinculo]').fill('hola');
    await page.locator('[data-config-seccion="vincular"]').getByRole('button', { name: 'Vincular', exact: true }).click();
    await page.locator('[data-error-vinculo]').waitFor(ESPERA);
    assert.match(await page.locator('[data-error-vinculo]').innerText(), /no es un código/);

    await page.locator('[data-codigo-vinculo]').fill('amnesia-link-v1.abc');
    await page.locator('[data-config-seccion="vincular"]').getByRole('button', { name: 'Vincular', exact: true }).click();
    const pregunta = page.locator('[data-nivel-general]');
    await pregunta.waitFor(ESPERA);
    assert.match(await pregunta.innerText(), /asistente de la Terminal general en nube/);
    await pregunta.getByLabel(/Solo delegar/).check();
    await pregunta.getByRole('button', { name: 'Guardar' }).click();
    await pregunta.waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(daemon.patches, [{ cambios: { general_access: 'delegate' } }]);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('la Mesa junta las tarjetas de un cambio en varios workspaces, de cualquier host', async () => {
    const ctx = await navegador.newContext({ viewport: { width: 1500, height: 950 } });
    const page = await ctx.newPage();
    const errores = [];
    page.on('pageerror', (e) => errores.push(String(e)));
    const hace = (seg) => new Date(Date.now() - seg * 1000).toISOString();
    const tj = (id, titulo, grupo, extra = {}) => ({ id, titulo, estado: 'en-curso', bloqueada: false, tipo: 'trabajo', actualizada: hace(60), spec_version: 1, casillas_pendientes: 1, casillas_total: 2, ...(grupo ? { grupo } : {}), ...extra });
    const prima = { id: 'prima-v2', titulo: 'Prima v2' };
    const foto = {
      generada: hace(0),
      hosts: [
        { host: 'local', url: origen, propio: true, estado: 'despierto', version: 'v2', sesiones: [],
          tableros: [{ id: 'casa', nombre: 'Casa', prefijo: 'CASA', cursor: 1, tarjetas: [tj('CASA-1', 'Cliente web', prima, { casillas_pendientes: 0 }), tj('CASA-2', 'Otra cosa', null)] }],
          workspaces: [{ nombre: 'casa', host: 'local', raiz: '/w/casa', repos: ['web'], contexto: [], tablero: 'casa', prefijo: 'CASA' }] },
        { host: 'trabajo', url: 'http://127.0.0.1:9811', propio: false, estado: 'despierto', version: 'v2', vinculado: true, alcance: 'control', sesiones: [],
          tableros: [{ id: 'nub', nombre: 'Nimbo', prefijo: 'NUB', cursor: 1, tarjetas: [tj('NUB-7', 'Endpoint de prima', prima, { pr_estado: { numero: 41, estado: 'abierto', checks: 'ok', decision: '' } })] }],
          workspaces: [{ nombre: 'nimbo', host: 'trabajo', raiz: '/w/nimbo', repos: ['api'], contexto: [], tablero: 'nub', prefijo: 'NUB' }] },
      ],
      resumen: [{ host: 'local', propio: true, estado: 'despierto' }, { host: 'trabajo', propio: false, estado: 'despierto' }],
    };
    await page.route(/\/api\//, (q) => q.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
    await page.route(/\/api\/yo$/, (q) => q.fulfill({ json: { persona: 'ana', host: 'local' } }));
    await page.routeWebSocket(/\/ws$/, (ws) => ws.close());
    await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => ws.send(JSON.stringify(foto)));
    await page.goto(`${origen}/`);
    const cambio = page.locator('[data-cambio="prima-v2"]');
    await cambio.waitFor(ESPERA);
    const texto = await cambio.innerText();
    assert.match(texto, /Prima v2[\s\S]*1\/2 con casillas hechas/);
    assert.match(texto, /CASA-1[\s\S]*Cliente web/);
    assert.match(texto, /NUB-7[\s\S]*Endpoint de prima[\s\S]*PR #41/);
    assert.doesNotMatch(texto, /CASA-2/);
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});
