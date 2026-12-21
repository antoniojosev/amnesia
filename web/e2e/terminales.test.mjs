// Prueba e2e de la zona 3 · Terminales (P5), con un Chromium real y la aplicación REAL compilada, sin
// daemon: el «daemon de prueba» vive aquí. Contesta la foto, GET/DELETE /api/terminales, el WebSocket
// de cada terminal y el de permisos, y anota qué cierres pide la interfaz (y si los fuerza).
//   node --test e2e/terminales.test.mjs   (o npm run test:e2e)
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
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-terminales-'));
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
const terminal = (id, cmd, estado, extra = {}) => ({
  id, cmd: [cmd], dir: '/home/ana', pid: 100, inicio: hace(600), clientes: 0, viva: true, codigo: 0,
  ...(estado ? { estado } : {}), ...extra,
});
const enPrompt = { agente: '', comando: 'zsh', fase: 'termino', desde: hace(60) };
const corriendo = (comando) => ({ agente: '', comando, fase: 'corriendo', largo: true, desde: hace(2400) });
const bloqueado = { agente: 'blocked', app: 'claude-code', motivo: 'permission', detalle: 'Bash: rm -rf dist/', comando: 'claude', fase: 'corriendo', desde: hace(20) };

const resumen = { id: 'ACME-142', titulo: 'Consultas app', estado: 'en-curso', bloqueada: false, tipo: 'feature', actualizada: hace(30), spec_version: 1, casillas_pendientes: 0 };
const sesion = { id: 'ses-1', agente: 'claude', tablero: 'acme', tarjeta: 'ACME-142', terminal: 'acme-142', worktree: '', estado: 'te-necesita', desde: hace(20), spec_vista: 1, tocado: false };
const permiso = (id, extra = {}) => ({
  id, sesion: 'ses-1', terminal: 'acme-142', workspace: 'acme', tarjeta: 'ACME-142', agente: 'claude', herramienta: 'Bash',
  detalle: 'rm -rf dist/', destructivo: 'rm -rf', fecha: hace(20), ...extra,
});

async function abrir({ terminales = [], pendientes = [] } = {}) {
  const ctx = await navegador.newContext({ viewport: { width: 1400, height: 900 } });
  const page = await ctx.newPage();
  const errores = [];
  page.on('pageerror', (e) => errores.push(String(e)));
  const daemon = { terminales, cierres: [] };
  const foto = {
    generada: hace(0),
    hosts: [{
      host: 'local', url: origen, propio: true, estado: 'despierto', version: 'test',
      tableros: [{ id: 'acme', nombre: 'Acme', prefijo: 'ACME', cursor: 1, tarjetas: [resumen] }],
      sesiones: [sesion],
      workspaces: [{ nombre: 'acme', host: 'local', raiz: '/work/acme', repos: ['bodega'], contexto: [], tablero: 'acme', prefijo: 'ACME', identidad_propia: true }],
    }],
    resumen: [{ host: 'local', propio: true, estado: 'despierto' }],
  };
  await page.route(/\/api\//, (r) => r.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
  await page.route(/\/api\/yo$/, (r) => r.fulfill({ json: { persona: 'ana', host: 'local' } }));
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-142$/, (q) => q.fulfill({ json: {
    ...resumen, tablero: 'acme', origen: { tipo: 'manual' }, entorno: {}, despliegue: {}, spec: [], bitacora: [], decisiones: [], problemas: [],
    sesiones: [], creada: resumen.actualizada, estado_desde: resumen.actualizada,
  } }));
  await page.route(/\/api\/terminales(\?.*)?$/, (r) => r.fulfill({ json: daemon.terminales.filter((t) => t.viva) }));
  // DELETE /api/terminales/{id}[?forzar=1]: un agente vivo sin forzar responde 409, como el daemon real.
  await page.route(/\/api\/terminales\/[^/?]+(\?.*)?$/, async (r) => {
    if (r.request().method() !== 'DELETE') return r.fulfill({ status: 404, body: '{}' });
    const u = new URL(r.request().url());
    const id = decodeURIComponent(u.pathname.split('/').at(-1));
    const forzar = u.searchParams.get('forzar') === '1';
    daemon.cierres.push({ id, forzar });
    const t = daemon.terminales.find((x) => x.id === id);
    if (t?.agenteVivo && !forzar) return r.fulfill({ status: 409, contentType: 'application/json', body: '{"error":"la terminal tiene una sesión viva"}' });
    if (t) t.viva = false;
    return r.fulfill({ json: { ok: true } });
  });
  await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => ws.send(JSON.stringify(foto)));
  await page.routeWebSocket(/\/api\/terminales\/[^/]+\/ws$/, () => {});
  await page.routeWebSocket(/\/api\/permisos\/ws$/, (ws) => ws.send(JSON.stringify({ tipo: 'estado', pendientes, reglas: [], espera_s: 60, destructivos: { '': ['rm -rf'] } })));
  await page.goto(`${origen}/`);
  await page.getByRole('button', { name: 'Atención', exact: true }).waitFor();
  return { ctx, page, daemon, errores };
}

const ESPERA = { timeout: 8000 };
const pestana = (page, texto) => page.locator('div[style*="border-radius: 7px 7px 0px 0px"]', { hasText: texto }).first();
const hoja = (page) => page.locator('[data-hoja="cerrar-terminal"]');
const todas = (page) => page.locator('[data-flotante="todas-terminales"]');
const abrirDock = (page) => page.locator('[data-riel-terminal]').click();

describe('Terminal general como gestor', () => {
  it('se abre desde el riel; cada pestaña lleva su alcance, su glifo y lo que corre en primer plano', async () => {
    const { ctx, page, errores } = await abrir({ terminales: [
      terminal('sh-1', '/bin/zsh', enPrompt),
      terminal('sh-2', '/bin/zsh', corriendo('pnpm dev'), { dir: '/work/acme/bodega' }),
      terminal('sh-3', '/bin/pwsh', undefined, { dir: '/work/acme' }),
    ] });
    await abrirDock(page);
    await pestana(page, 'pnpm dev').waitFor(ESPERA);
    assert.match(await pestana(page, 'pnpm dev').locator('[data-alcance]').innerText(), /bodega ›/);
    assert.equal(await pestana(page, 'pnpm dev').locator('[data-glifo]').innerText(), '◐');
    assert.equal(await pestana(page, 'pwsh').locator('[data-alcance]').innerText(), 'acme ›');
    assert.equal(await pestana(page, 'pwsh').locator('[data-glifo]').innerText(), '·', 'sin sensor');
    const zsh1 = page.locator('div[style*="border-radius: 7px 7px 0px 0px"]').filter({ hasText: 'zsh' }).filter({ hasNotText: 'pnpm' }).first();
    assert.equal(await zsh1.locator('[data-alcance]').innerText(), '~');
    assert.equal(await zsh1.locator('[data-glifo]').innerText(), '>');
    assert.equal(await page.getByText('alcance: todos los workspaces').count(), 0, 'el chip decorativo desaparece');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('«×» sin proceso vivo cierra sin preguntar; con proceso vivo, la hoja nombra el proceso y nada se cierra hasta confirmar', async () => {
    const { ctx, page, daemon, errores } = await abrir({ terminales: [
      terminal('sh-1', '/bin/zsh', enPrompt),
      terminal('sh-2', '/bin/bash', corriendo('vitest --watch')),
    ] });
    await abrirDock(page);
    await pestana(page, 'vitest').waitFor(ESPERA);

    await pestana(page, 'vitest').getByRole('button', { name: /Cerrar/ }).click();
    await hoja(page).waitFor(ESPERA);
    assert.match(await hoja(page).innerText(), /Hay un proceso en marcha: vitest --watch \(hace 40 min\)/);
    assert.deepEqual(daemon.cierres, [], 'nada se cierra sin confirmar');
    await hoja(page).getByRole('button', { name: 'Cancelar' }).click();
    assert.equal(await hoja(page).count(), 0);
    assert.deepEqual(daemon.cierres, []);

    await pestana(page, 'vitest').getByRole('button', { name: /Cerrar/ }).click();
    await hoja(page).getByRole('button', { name: 'Terminar y cerrar' }).click();
    await pestana(page, 'vitest').waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(daemon.cierres, [{ id: 'sh-2', forzar: true }]);

    const zsh = pestana(page, 'zsh');
    await zsh.getByRole('button', { name: /Cerrar/ }).click();
    await zsh.waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(daemon.cierres.at(-1), { id: 'sh-1', forzar: false });
    assert.equal(await hoja(page).count(), 0, 'sin proceso vivo no hay hoja');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('«Todas ▾» lista toda terminal viva agrupada y cierra sin ir a ella; un agente vivo sin sensor pregunta por el 409', async () => {
    const { ctx, page, daemon, errores } = await abrir({ terminales: [
      terminal('acme-142', '/usr/bin/claude', undefined, { tarjeta: 'ACME-142', agenteVivo: true }),
      terminal('acme-142-sh1', '/bin/zsh', corriendo('vitest --watch'), { tarjeta: 'ACME-142' }),
      terminal('sh-1', '/bin/zsh', enPrompt),
    ] });
    await abrirDock(page);
    await page.locator('[data-todas]').click();
    await todas(page).waitFor(ESPERA);
    const texto = await todas(page).innerText();
    assert.match(texto, /Tarjetas · acme/i);
    assert.match(texto, /Sueltas/i);
    assert.match(await todas(page).locator('[data-terminal="local/acme-142-sh1"]').innerText(), /ACME-142[\s\S]*shell[\s\S]*vitest --watch/);
    assert.match(await todas(page).locator('[data-terminal="local/acme-142"]').innerText(), /sin sensor/);
    assert.match(await page.locator('[data-todas]').innerText(), /3/);

    // El agente sin sensor: el daemon dice 409 y entonces sí se pregunta, nombrando al agente.
    await todas(page).locator('[data-terminal="local/acme-142"]').getByRole('button', { name: /Cerrar/ }).click();
    await hoja(page).waitFor(ESPERA);
    assert.match(await hoja(page).innerText(), /Cerrar «claude» de ACME-142/);
    assert.match(await hoja(page).innerText(), /el agente/);
    assert.deepEqual(daemon.cierres, [{ id: 'acme-142', forzar: false }]);
    await hoja(page).getByRole('button', { name: 'Terminar y cerrar' }).click();
    await hoja(page).waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(daemon.cierres.at(-1), { id: 'acme-142', forzar: true });
    assert.notEqual(await page.locator('[data-vista-tarjeta], [data-superficie="terminal"]').count(), 1, 'cerrar desde la lista no lleva a la terminal');
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});

describe('Terminal de la tarjeta', () => {
  it('un permiso pone la franja ámbar con «Decidir», la cola «k de N» y la ventana; lo destructivo no ofrece «siempre»', async () => {
    const { ctx, page, errores } = await abrir({
      // Una shell suelta además: «Todas ▾» solo sale con más de una terminal viva (H31).
      terminales: [terminal('acme-142', '/usr/bin/claude', bloqueado, { tarjeta: 'ACME-142' }), terminal('sh-1', '/bin/zsh', enPrompt)],
      pendientes: [permiso('p1'), permiso('p2', { terminal: 'otra', fecha: hace(10), destructivo: undefined, herramienta: 'Write' })],
    });
    // La ventana sale siempre (D-07); «Más tarde» la cierra y deja la franja.
    const ventana = page.locator('[data-ventana-permiso]');
    await ventana.waitFor(ESPERA);
    assert.equal(await ventana.locator('[data-decision="siempre"]').isDisabled(), true);
    await ventana.locator('[data-decision="despues"]').click();
    // La siguiente de la cola también se aplaza para ver la tarjeta.
    await page.locator('[data-ventana-permiso="p2"]').waitFor(ESPERA);
    await page.locator('[data-decision="despues"]').click();
    await ventana.waitFor({ state: 'detached', ...ESPERA });

    await abrirDock(page);
    await page.locator('[data-todas]').click();
    await todas(page).locator('[data-terminal="local/acme-142"]').click();
    const franja = page.locator('[data-franja]');
    await franja.waitFor(ESPERA);
    assert.match(await franja.innerText(), /«Bash» pide permiso: rm -rf dist\//);
    assert.match(await franja.innerText(), /1 de 2/);
    // En la tarjeta, las pestañas son píldoras (.tj-pestana).
    assert.equal(await page.locator('.tj-pestana', { hasText: 'claude' }).first().getAttribute('data-atencion'), 'necesita');
    await franja.locator('[data-decidir]').click();
    await page.locator('[data-ventana-permiso="p1"]').waitFor(ESPERA);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('«+ ▾» ofrece qué y dónde; lo que el daemon aún no abre sale deshabilitado con su motivo', async () => {
    const { ctx, page, errores } = await abrir({ terminales: [terminal('acme-142', '/usr/bin/claude', bloqueado, { tarjeta: 'ACME-142' }), terminal('sh-1', '/bin/zsh', enPrompt)] });
    await abrirDock(page);
    await page.locator('[data-todas]').click();
    await todas(page).locator('[data-terminal="local/acme-142"]').click();
    await page.locator('[data-franja]').waitFor(ESPERA);
    await page.locator('[data-mas-menu]').first().click();
    const menu = page.locator('[data-flotante="nueva-terminal"]');
    await menu.waitFor(ESPERA);
    assert.match(await menu.innerText(), /Nueva terminal[\s\S]*Shell[\s\S]*claude[\s\S]*opencode[\s\S]*Terminal externa[\s\S]*Dónde/i);
    assert.equal(await menu.locator('[data-donde="wt"]').innerText().then((t) => t.includes('✓')), true, 'por defecto, el worktree');
    assert.equal(await menu.locator('[data-abrir="opencode"]').getAttribute('aria-disabled'), 'true');
    assert.match(await menu.locator('[data-abrir="opencode"]').getAttribute('title'), /Seguir con…/);
    assert.equal(await menu.locator('[data-abrir="claude"]').getAttribute('aria-disabled'), 'true', 'ya hay un claude en la tarjeta');
    await page.keyboard.press('Escape');
    await menu.waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});

describe('Terminal general como ventana (T02)', () => {
  const ventana = (page) => page.locator('[data-terminal-general]');
  const linea = (page) => page.locator('[data-riel-terminal] [data-riel-linea]');

  it('sin pestañas: un solo nombre, «Abre una terminal con +», sin línea de estado ni «Todas ▾»', async () => {
    const { ctx, page, errores } = await abrir({ terminales: [] });
    assert.equal(await linea(page).count(), 0, 'sin pestañas ni ventana no hay línea en el Riel');
    await page.keyboard.press('Control+Backquote');
    await ventana(page).waitFor(ESPERA);
    const texto = await ventana(page).innerText();
    assert.match(texto, /Terminal general/i);
    assert.match(texto, /Abre una terminal con \+/);
    assert.doesNotMatch(texto, /sesión aislada/);
    assert.equal(await page.locator('[data-todas]').count(), 0);
    assert.equal(await ventana(page).getAttribute('data-modo'), 'abierta', 'por defecto, flotante');
    assert.equal(await linea(page).getAttribute('data-riel-linea'), 'abierta');
    await page.keyboard.press('Control+Backquote');
    await ventana(page).waitFor({ state: 'detached', ...ESPERA });
    assert.equal(await page.locator('nav[aria-label="Riel"]').getByRole('button', { name: 'Inicio', exact: true }).count(), 1, 'el Riel llama Inicio a su primer icono');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('maximizar, acoplar y cerrar (= minimizar) no matan terminales; se arrastra sin salirse y recuerda caja y modo', async () => {
    const { ctx, page, daemon, errores } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', enPrompt), terminal('sh-2', '/bin/bash', bloqueado)] });
    await abrirDock(page);
    await pestana(page, 'zsh').waitFor(ESPERA);
    // Arrastrar por la barra de título hacia fuera: se queda dentro de la ventana del navegador.
    const barra = page.locator('.tg-titulo');
    const b = await barra.boundingBox();
    await page.mouse.move(b.x + 20, b.y + 8);
    await page.mouse.down();
    await page.mouse.move(-400, -400, { steps: 4 });
    await page.mouse.up();
    const caja = await ventana(page).boundingBox();
    assert.ok(caja.x >= 0 && caja.y >= 0, `dentro de la ventana: ${caja.x},${caja.y}`);

    await page.locator('[data-terminal-maximizar]').click();
    assert.equal(await ventana(page).getAttribute('data-modo'), 'maximizada');
    const max = await ventana(page).boundingBox();
    assert.ok(max.x >= 56, 'maximizada no tapa el Riel');
    await page.locator('[data-terminal-acoplar]').click();
    assert.equal(await ventana(page).getAttribute('data-modo'), 'acoplada');
    await page.locator('[data-terminal-cerrar]').click();
    await ventana(page).waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(daemon.cierres, [], 'cerrar la ventana no cierra terminales');
    // Una pestaña pide algo: la línea del Riel es ámbar y la ventana no se abre sola.
    assert.equal(await linea(page).getAttribute('data-riel-linea'), 'atencion');
    const guardado = await page.evaluate(() => JSON.parse(localStorage.getItem('amnesia.terminalGeneral')));
    assert.equal(guardado.modo, 'cerrada');
    assert.equal(guardado.ultima, 'acoplada');
    // Vuelve a abrirse en la última disposición.
    await abrirDock(page);
    assert.equal(await ventana(page).getAttribute('data-modo'), 'acoplada');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('es aparte de los hilos: no recoge sus sesiones, y claude desde «▾» abre suelto en una shell, sin hilo', async () => {
    const { ctx, page, daemon, errores } = await abrir({ terminales: [
      terminal('sh-1', '/bin/zsh', enPrompt),
      terminal('ses-abcd1234', 'claude', corriendo('claude'), { dir: '/work/acme/bodega' }),
    ] });
    const pedidos = [];
    await page.route(/\/api\/terminales$/, async (r) => {
      if (r.request().method() !== 'POST') return r.fallback();
      pedidos.push(r.request().postDataJSON());
      const t = terminal('sh-2', '/bin/zsh', corriendo('claude'), { dir: '/work/acme' });
      daemon.terminales.push(t);
      return r.fulfill({ status: 201, json: t });
    });
    await abrirDock(page);
    await pestana(page, 'zsh').waitFor(ESPERA);
    assert.doesNotMatch(await page.locator('.tg-pestanas').innerText(), /claude/i, 'la sesión del hilo no entra en la Terminal general');
    await page.locator('[data-mas-menu]').first().click();
    const menu = page.locator('[data-flotante="nueva-terminal"]');
    await menu.waitFor(ESPERA);
    assert.equal(await menu.locator('[data-abrir="claude"]').getAttribute('aria-disabled'), null);
    assert.equal(await menu.locator('[data-abrir="opencode"]').getAttribute('aria-disabled'), null);
    assert.doesNotMatch(await menu.innerText(), /crea hilo/);
    await menu.locator('[data-abrir="claude"]').click();
    await pestana(page, 'claude 1').waitFor(ESPERA);
    assert.deepEqual(pedidos, [{ agente: 'claude' }], 'sin workspace activo, en «~»');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('minimizada: la vista previa del Riel lista cada pestaña con su estado y abre la ventana en la elegida', async () => {
    const { ctx, page, errores } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', enPrompt), terminal('sh-2', '/bin/bash', corriendo('pnpm dev'))] });
    await abrirDock(page);
    await pestana(page, 'pnpm dev').waitFor(ESPERA);
    await page.locator('[data-terminal-minimizar]').click();
    await ventana(page).waitFor({ state: 'detached', ...ESPERA });
    assert.equal(await linea(page).getAttribute('data-riel-linea'), 'pestanas');
    await page.locator('[data-riel-terminal]').hover();
    const previa = page.locator('[data-riel-previa]');
    await previa.waitFor(ESPERA);
    assert.match(await previa.innerText(), /zsh[\s\S]*bash[\s\S]*pnpm dev/);
    await previa.locator('[data-previa-pestana="local/sh-2"]').click();
    await ventana(page).waitFor(ESPERA);
    assert.equal(await pestana(page, 'pnpm dev').getAttribute('data-pestana-activa'), '');
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});
