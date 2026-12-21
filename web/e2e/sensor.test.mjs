// Prueba e2e del sensor en la interfaz, con un Chromium real y la aplicación REAL compilada
// (web/index.html), sin daemon: el «daemon de prueba» vive en esta prueba. Playwright contesta
// /api/foto/ws, GET /api/terminales y el WebSocket de cada terminal, de modo que la prueba
// decide qué estado dice el sensor de cada terminal y cuándo lo cambia.
//   node --test e2e/sensor.test.mjs   (o npm run test:e2e)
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
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-sensor-'));
  await build({ root: web, logLevel: 'warn', configFile: false, plugins: [solid()], build: { outDir: dist, emptyOutDir: true, target: 'es2022' } });
  ({ servidor, origen } = await servirDirectorio(dist));
  navegador = await chromium.launch({ executablePath: buscarChromium(), headless: true, args: ['--no-sandbox'] });
});

after(async () => {
  await navegador?.close();
  await new Promise((ok) => (servidor ? servidor.close(ok) : ok()));
  if (dist) rmSync(dist, { recursive: true, force: true });
});

// P5: ámbar es el único color de atención; trabajando y terminado se leen por el glifo.
const AMBAR = 'rgb(226, 165, 63)';
const hace = (s) => new Date(Date.now() - s * 1000).toISOString();

/** Una terminal como la devuelve GET /api/terminales; `estado` undefined = daemon antiguo. */
const terminal = (id, cmd, estado, extra = {}) => ({
  id, cmd: [cmd], dir: '/work/acme', pid: 100, inicio: hace(600), clientes: 0, viva: true, codigo: 0,
  ...(estado ? { estado } : {}), ...extra,
});
const bloqueado = (detalle = 'approve Write: notas.txt') => ({
  agente: 'blocked', app: 'claude-code', motivo: 'permission', detalle, comando: 'claude', fase: 'corriendo', desde: hace(5),
});
const trabajando = { agente: 'working', app: 'claude-code', comando: 'claude', fase: 'corriendo', desde: hace(5) };
const libre = { agente: '', comando: '', desde: hace(60) };

/**
 * Abre la aplicación contra un daemon de prueba. Devuelve `daemon`: la lista de terminales que
 * ve el sensor (se cambia desde la prueba) y `emitir(id, estado)`, que actualiza la lista y lo
 * empuja por el WebSocket de la terminal si hay una pestaña conectada, como hace el daemon real.
 */
async function abrir({ terminales, init, initArg, tarjeta, colgar } = {}) {
  const ctx = await navegador.newContext({ viewport: { width: 1400, height: 800 } });
  if (init) await ctx.addInitScript(init, initArg);
  const page = await ctx.newPage();
  const errores = [];
  page.on('pageerror', (e) => errores.push(String(e)));
  const daemon = { terminales: terminales ?? [], sockets: new Map(), sondeos: 0 };
  daemon.emitir = (id, estado) => {
    const t = daemon.terminales.find((x) => x.id === id);
    if (t) t.estado = estado;
    daemon.sockets.get(id)?.send(JSON.stringify({ tipo: 'estado', estado }));
  };
  // Con `colgar`, GET /api/terminales no contesta: lo que llega entonces solo puede venir por el WebSocket.
  daemon.colgar = !!colgar;
  // Con `retener`, el siguiente GET /api/terminales espera (`soltar()`) y contesta con la lista tal como estaba al pedirla.
  daemon.retener = false;
  daemon.retenidas = 0;
  const foto = {
    generada: hace(0),
    hosts: [{
      host: 'local', url: origen, propio: true, estado: 'despierto', version: 'test',
      tableros: tarjeta ? [{ id: 'acme', nombre: 'Acme', prefijo: 'ACME', cursor: 1, tarjetas: [tarjeta.resumen] }] : [],
      sesiones: tarjeta ? [tarjeta.sesion] : [],
      workspaces: tarjeta ? [{ nombre: 'acme', host: 'local', raiz: '/work/acme', repos: [], contexto: [], tablero: 'acme', prefijo: 'ACME', identidad_propia: true }] : [],
    }],
    resumen: [{ host: 'local', propio: true, estado: 'despierto' }],
  };
  // Lo que no se contesta aquí responde vacío; los específicos se registran después y ganan.
  await page.route(/\/api\//, (r) => r.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
  if (tarjeta) {
    const r = tarjeta.resumen;
    await page.route(new RegExp(`/api/tableros/acme/tarjetas/${r.id}$`), (q) => q.fulfill({ json: {
      ...r, tablero: 'acme', origen: { tipo: 'manual' }, entorno: {}, despliegue: {}, spec: [], bitacora: [], decisiones: [], problemas: [],
      sesiones: [], creada: r.actualizada, estado_desde: r.actualizada,
    } }));
  }
  await page.route(/\/api\/yo$/, (r) => r.fulfill({ json: { persona: 'ana', host: 'local' } }));
  await page.route(/\/api\/terminales(\?.*)?$/, async (r) => {
    daemon.sondeos++;
    if (daemon.colgar) await new Promise(() => {});
    if (r.request().method() !== 'GET') return r.fulfill({ status: 404, body: '{}' });
    if (daemon.retener) {
      const vieja = structuredClone(daemon.terminales);
      daemon.retener = false;
      daemon.retenidas++;
      await new Promise((ok) => { daemon.soltar = ok; });
      return r.fulfill({ json: vieja });
    }
    return r.fulfill({ json: daemon.terminales });
  });
  await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => ws.send(JSON.stringify(foto)));
  await page.routeWebSocket(/\/api\/terminales\/[^/]+\/ws$/, (ws) => {
    const id = decodeURIComponent(new URL(ws.url()).pathname.split('/').at(-2));
    daemon.sockets.set(id, ws);
    const t = daemon.terminales.find((x) => x.id === id);
    if (t?.estado) ws.send(JSON.stringify({ tipo: 'estado', estado: t.estado }));
  });
  await page.goto(`${origen}/`);
  await page.getByRole('button', { name: 'Atención' }).waitFor();
  return { ctx, page, daemon, errores };
}

// La Terminal general no tiene botón en la UI v2 por ahora: se abre con ⌃`.
const abrirDock = (page) => page.keyboard.press('Control+Backquote');
const pestanaDock = (page, etiqueta) => page.locator('div[style*="border-radius: 7px 7px 0px 0px"]', { hasText: etiqueta }).first();
const sombra = (loc) => loc.evaluate((e) => getComputedStyle(e).boxShadow);
const glifo = (loc) => loc.locator('[data-glifo]').innerText();
const columna = (page, g) => page.locator(`[data-grupo="${g}"]`);
const verAtencion = (page) => page.getByRole('button', { name: 'Atención' }).click();
const aviso = (page) => page.locator('[data-aviso-terminales]');
const ESPERA = { timeout: 8000 };
const pausa = (ms) => new Promise((ok) => setTimeout(ok, ms));
async function esperarHasta(cond, ms = 8000) {
  for (let t = 0; !cond(); t += 50) {
    if (t > ms) assert.fail('no ocurrió a tiempo');
    await pausa(50);
  }
}

describe('pestañas con color por estado', () => {
  it('una terminal que emite blocked pone su pestaña ámbar y la lista la Mesa en «Te necesitan»', async () => {
    const { ctx, page, daemon, errores } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', libre)] });
    await abrirDock(page);
    const tab = pestanaDock(page, 'zsh');
    await tab.waitFor();
    assert.equal(await tab.getAttribute('data-atencion'), null, 'sin nada que decir, la pestaña queda normal');

    // El sensor del daemon ve el bloqueo y lo empuja por el WebSocket de la terminal abierta
    // (sin sondeo de por medio: así se prueba ese camino y no el de GET /api/terminales).
    daemon.colgar = true;
    await esperarHasta(() => daemon.sockets.has('sh-1'));
    daemon.emitir('sh-1', bloqueado());
    await page.waitForSelector('[data-atencion="necesita"]');
    assert.equal(await tab.getAttribute('data-atencion'), 'necesita');
    assert.ok((await sombra(tab)).includes(AMBAR), `la pestaña debe estar ámbar: ${await sombra(tab)}`);

    await verAtencion(page);
    const need = columna(page, 'need');
    await need.locator('[data-terminal="sh-1"]').waitFor();
    assert.match(await need.locator('[data-terminal="sh-1"]').innerText(), /pide permiso: approve Write: notas\.txt/);
    assert.equal(await columna(page, 'work').locator('[data-terminal]').count(), 0);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('el sondeo cubre una terminal que ninguna pestaña tiene abierta: tarjeta flotante y Mesa', async () => {
    const { ctx, page, errores } = await abrir({ terminales: [terminal('sh-2', '/bin/bash', bloqueado('approve Bash: make deploy'))] });
    await aviso(page).waitFor(ESPERA);
    assert.match(await aviso(page).innerText(), /te necesita/);
    assert.match(await aviso(page).innerText(), /approve Bash: make deploy/);

    // «Aprobar» está apagado hasta que el agente pida un permiso con la interfaz abierta; «Mandar a…» ya es
    // un botón de verdad (lo prueba e2e/mandar.test.mjs).
    assert.equal(await aviso(page).locator('[data-hueco="aprobar"]').isDisabled(), true);
    assert.equal(await aviso(page).locator('[data-hueco="mandar"]').count(), 0);
    assert.equal(await aviso(page).locator('[data-mandar="sh-2"]').isEnabled(), true);
    assert.equal(await aviso(page).locator('[data-mandar="sh-2"]').innerText(), 'Mandar a…');

    await verAtencion(page);
    await columna(page, 'need').locator('[data-terminal="sh-2"]').waitFor();

    // «Ver el error» abre la pestaña (con la Terminal general) y la tarjeta ya no estorba.
    await aviso(page).getByRole('button', { name: 'Ver el error' }).click();
    const tab = pestanaDock(page, 'bash');
    await tab.waitFor();
    assert.equal(await tab.getAttribute('data-atencion'), 'necesita');
    await aviso(page).waitFor({ state: 'detached' });
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('descartar el aviso lo quita sin tocar la pestaña ni la Mesa', async () => {
    const { ctx, page } = await abrir({ terminales: [terminal('sh-2', '/bin/bash', bloqueado())] });
    await aviso(page).waitFor(ESPERA);
    await aviso(page).getByRole('button', { name: 'Descartar el aviso' }).click();
    await aviso(page).waitFor({ state: 'detached' });
    await verAtencion(page);
    await columna(page, 'need').locator('[data-terminal="sh-2"]').waitFor();
    await ctx.close();
  });

  it('un comando largo que terminó con error te necesita; con éxito, termina en verde; corriendo, trabaja', async () => {
    const largo = { agente: '', comando: 'make', fase: 'termino', largo: true, desde: hace(20) };
    const { ctx, page, errores } = await abrir({
      terminales: [
        terminal('sh-1', '/bin/zsh', { ...largo, codigo: 2 }),
        terminal('sh-2', '/bin/bash', { ...largo, comando: 'npm', codigo: 0 }),
        terminal('sh-3', '/bin/fish', { agente: '', comando: 'sleep', fase: 'corriendo', largo: true, desde: hace(40) }),
        // Terminó con error pero la shell no marcó el código (sin OSC 133): no hay certeza, no se avisa.
        terminal('sh-4', '/bin/dash', { ...largo, comando: 'cargo' }),
        // Un comando corto no cuenta aunque haya fallado.
        terminal('sh-5', '/bin/ksh', { agente: '', comando: 'ls', fase: 'termino', codigo: 1, desde: hace(10) }),
      ],
    });
    await abrirDock(page);
    await pestanaDock(page, 'zsh').waitFor();
    await page.waitForSelector('[data-atencion="necesita"]');
    assert.equal(await pestanaDock(page, 'zsh').getAttribute('data-atencion'), 'necesita');
    assert.equal(await pestanaDock(page, 'bash').getAttribute('data-atencion'), 'listo');
    assert.equal(await pestanaDock(page, 'fish').getAttribute('data-atencion'), 'trabaja');
    assert.equal(await glifo(pestanaDock(page, 'bash')), '✓');
    assert.equal(await glifo(pestanaDock(page, 'fish')), '◐');
    assert.equal(await sombra(pestanaDock(page, 'bash')), 'none', 'sin tinte: solo «te necesita» lo lleva');
    assert.equal(await pestanaDock(page, 'dash').getAttribute('data-atencion'), null);
    assert.equal(await pestanaDock(page, 'ksh').getAttribute('data-atencion'), null);

    await verAtencion(page);
    const need = columna(page, 'need');
    await need.locator('[data-terminal="sh-1"]').waitFor();
    assert.match(await need.locator('[data-terminal="sh-1"]').innerText(), /«make» terminó con error \(código 2\)/);
    assert.equal(await need.locator('[data-terminal]').count(), 1);
    assert.equal(await columna(page, 'work').locator('[data-terminal="sh-3"]').count(), 1);
    assert.equal(await columna(page, 'work').locator('[data-terminal]').count(), 1);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('en la Lista también salen en «Te necesitan» y «Trabajando»', async () => {
    const { ctx, page } = await abrir({
      terminales: [terminal('sh-1', '/bin/zsh', bloqueado()), terminal('sh-3', '/bin/fish', trabajando)],
    });
    await page.getByRole('button', { name: 'Lista' }).click();
    await page.locator('[data-terminal="sh-1"][data-atencion="necesita"]').waitFor(ESPERA);
    await page.locator('[data-terminal="sh-3"][data-atencion="trabaja"]').waitFor();
    await ctx.close();
  });

  it('una terminal de una tarjeta que ya está en «Trabajando» no se repite', async () => {
    const resumen = { id: 'ACME-142', titulo: 'Probar el sensor', estado: 'en-curso', bloqueada: false, tipo: 'feature', actualizada: hace(30), spec_version: 1, casillas_pendientes: 0 };
    const sesion = { id: 'ses-1', agente: 'claude', tablero: 'acme', tarjeta: 'ACME-142', terminal: 'acme-142', worktree: '', estado: 'trabajando', desde: hace(30), spec_vista: 1, tocado: false };
    const { ctx, page } = await abrir({
      tarjeta: { resumen, sesion },
      terminales: [terminal('acme-142', '/usr/bin/claude', trabajando, { tarjeta: 'ACME-142' }), terminal('sh-3', '/bin/fish', trabajando)],
    });
    await verAtencion(page);
    const work = columna(page, 'work');
    await work.locator('[data-terminal="sh-3"]').waitFor(ESPERA);
    assert.equal(await work.locator('[data-terminal="acme-142"]').count(), 0, 'la terminal de la tarjeta ya está en su tarjeta');
    assert.match(await work.innerText(), /ACME-142/);
    // Los contadores de Inicio cuentan lo mismo que la columna: la tarjeta y su terminal son uno solo.
    await page.getByRole('group', { name: 'Modo de Inicio' }).getByRole('button', { name: 'Inicio' }).click();
    assert.equal(await page.locator('[data-contador="work"]').innerText(), '◐ 2 trabajando');
    assert.equal(await page.locator('[data-contador="idle"]').count(), 0, 'los ceros no se pintan (H20)');
    await ctx.close();
  });
});

describe('el sensor no toca lo que la persona está usando ni se cuelga', () => {
  it('un sondeo no recrea la tarjeta flotante ni las filas de la Mesa, y el foco sigue donde estaba', async () => {
    const { ctx, page, daemon, errores } = await abrir({ terminales: [terminal('sh-2', '/bin/bash', bloqueado()), terminal('sh-3', '/bin/fish', trabajando)] });
    await aviso(page).locator('[data-aviso-terminal="sh-2"]').waitFor(ESPERA);
    await verAtencion(page);
    await columna(page, 'need').locator('[data-terminal="sh-2"]').waitFor();
    await columna(page, 'work').locator('[data-terminal="sh-3"]').waitFor();
    // Se marcan los nodos y se pone el foco en «Ver el error» de la tarjeta flotante.
    await page.evaluate(() => {
      for (const n of document.querySelectorAll('[data-aviso-terminal], [data-terminal]')) n.setAttribute('data-marca', '1');
    });
    await aviso(page).getByRole('button', { name: 'Ver el error' }).focus();
    const antes = daemon.sondeos;
    await esperarHasta(() => daemon.sondeos >= antes + 2);
    await pausa(300); // el último sondeo ya se aplicó
    assert.equal(await page.locator('[data-aviso-terminal][data-marca]').count(), 1, 'la tarjeta flotante sigue siendo la misma');
    assert.equal(await page.locator('[data-terminal][data-marca]').count(), 2, 'las tarjetas de la Mesa siguen siendo las mismas');
    assert.equal(await page.evaluate(() => document.activeElement?.textContent), 'Ver el error', 'el foco no se pierde');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('un host que no contesta no acumula sondeos: uno a la vez y cortado a los pocos segundos', async () => {
    const { ctx, page, daemon, errores } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', libre)], colgar: true });
    await esperarHasta(() => daemon.sondeos >= 1);
    await pausa(4300); // pasa al menos un tic del intervalo (3 s) con el primer sondeo todavía colgado
    assert.equal(daemon.sondeos, 1, 'no se lanza otro sondeo mientras el anterior sigue en curso');
    await esperarHasta(() => daemon.sondeos >= 2, 6000); // al cortar el primero se vuelve a intentar
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('un mensaje del WebSocket más nuevo que un sondeo en curso no se pisa con su respuesta vieja', async () => {
    const { ctx, page, daemon, errores } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', libre)] });
    await abrirDock(page);
    const tab = pestanaDock(page, 'zsh');
    await tab.waitFor();
    await esperarHasta(() => daemon.sockets.has('sh-1'));
    // El siguiente sondeo se pide con la terminal libre y su respuesta se retiene.
    daemon.retener = true;
    await esperarHasta(() => daemon.retenidas === 1);
    // Mientras tanto la terminal se bloquea y el daemon lo empuja por su WebSocket.
    daemon.emitir('sh-1', bloqueado());
    await page.waitForSelector('[data-atencion="necesita"]');
    // Se suelta la respuesta vieja (y ningún otro sondeo contesta): no debe devolver la pestaña a normal.
    daemon.colgar = true;
    daemon.soltar();
    await pausa(500);
    assert.equal(await tab.getAttribute('data-atencion'), 'necesita');
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});

describe('la tarjeta flotante no avisa de lo que ya tienes a la vista', () => {
  const resumen = { id: 'ACME-142', titulo: 'Probar el sensor', estado: 'en-curso', bloqueada: false, tipo: 'feature', actualizada: hace(30), spec_version: 1, casillas_pendientes: 0 };
  const sesion = { id: 'ses-1', agente: 'claude', tablero: 'acme', tarjeta: 'ACME-142', terminal: 'acme-142', worktree: '', estado: 'te-necesita', desde: hace(30), spec_vista: 1, tocado: false };

  it('con la terminal de una tarjeta abierta en su superficie Terminal, solo avisa de las otras pestañas', async () => {
    const { ctx, page, errores } = await abrir({
      tarjeta: { resumen, sesion },
      terminales: [
        terminal('acme-142', '/usr/bin/claude', bloqueado(), { tarjeta: 'ACME-142' }),
        terminal('acme-142-sh2', '/bin/bash', bloqueado('approve Bash: ls'), { tarjeta: 'ACME-142' }),
      ],
    });
    // Antes de abrir la tarjeta ambas esperan.
    await aviso(page).locator('[data-aviso-terminal="acme-142"]').waitFor(ESPERA);
    await aviso(page).locator('[data-aviso-terminal="acme-142-sh2"]').waitFor();

    await verAtencion(page);
    await page.getByText('Probar el sensor').first().click();
    await page.getByText('shell 2', { exact: true }).waitFor(ESPERA);
    // Abierta su pestaña (la del agente), esa ya no se avisa; la de la shell sigue sin verse y sí.
    await aviso(page).locator('[data-aviso-terminal="acme-142"]').waitFor({ state: 'detached' });
    assert.equal(await aviso(page).locator('[data-aviso-terminal="acme-142-sh2"]').count(), 1);

    // Al cambiar a la pestaña de la shell, pasa al revés.
    await page.getByText('shell 2', { exact: true }).click();
    await aviso(page).locator('[data-aviso-terminal="acme-142-sh2"]').waitFor({ state: 'detached' });
    await aviso(page).locator('[data-aviso-terminal="acme-142"]').waitFor();
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});

describe('compatibilidad con daemons antiguos', () => {
  it('terminales sin el campo estado: sin colores, sin avisos, sin errores', async () => {
    const { ctx, page, daemon, errores } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh'), terminal('sh-2', '/bin/bash')] });
    await abrirDock(page);
    await pestanaDock(page, 'zsh').waitFor();
    await esperarHasta(() => daemon.sondeos >= 2);
    assert.equal(await page.locator('[data-atencion]').count(), 0);
    assert.equal(await aviso(page).count(), 0);
    await verAtencion(page);
    assert.equal(await page.locator('[data-terminal]').count(), 0);
    // Un mensaje de estado raro por el WebSocket tampoco rompe nada.
    daemon.sockets.get('sh-1')?.send(JSON.stringify({ tipo: 'estado' }));
    daemon.sockets.get('sh-1')?.send(JSON.stringify({ tipo: 'estado', estado: 'raro' }));
    await pausa(300);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('el daemon sin la ruta de terminales (404) deja la Mesa vacía de terminales sin romperla', async () => {
    const { ctx, page, errores } = await abrir();
    await verAtencion(page);
    await columna(page, 'need').waitFor();
    assert.equal(await page.locator('[data-terminal]').count(), 0);
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});

describe('notificación del navegador', () => {
  // Un Notification de mentira que anota lo que se le pide; el permiso ya está concedido y activado.
  // `inactiva` simula una pestaña del navegador que no está a la vista.
  const falsa = (inactiva) => {
    window.__notificaciones = [];
    class N { constructor(titulo, op) { window.__notificaciones.push({ titulo, cuerpo: op?.body }); } close() {} static requestPermission() { return Promise.resolve('granted'); } }
    N.permission = 'granted';
    window.Notification = N;
    try { localStorage.setItem('amnesia.notificar', '1'); } catch { /* sin almacenamiento */ }
    if (inactiva) {
      Object.defineProperty(document, 'visibilityState', { get: () => 'hidden' });
      document.hasFocus = () => false;
    }
  };
  const notificaciones = (page) => page.evaluate(() => window.__notificaciones);

  it('avisa una vez cuando una terminal empieza a necesitarte y la pestaña no está activa', async () => {
    const { ctx, page, daemon } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', libre)], init: falsa, initArg: true });
    await esperarHasta(() => daemon.sondeos >= 1);
    await pausa(300);
    assert.deepEqual(await notificaciones(page), [], 'nada pide atención todavía');
    daemon.terminales[0].estado = bloqueado('approve Write: notas.txt');
    await page.waitForFunction(() => window.__notificaciones.length > 0, null, ESPERA);
    await pausa(3500); // otro sondeo: no repite
    const n = await notificaciones(page);
    assert.equal(n.length, 1);
    assert.match(n[0].titulo, /te necesita/);
    // El cuerpo no lleva lo que pide aprobar: el SO guarda las notificaciones y las muestra con la pantalla bloqueada.
    assert.match(n[0].cuerpo, /pide permiso/);
    assert.doesNotMatch(n[0].cuerpo, /approve Write|notas\.txt/);
    await ctx.close();
  });

  it('con la pestaña activa no notifica, y lo que ya esperaba al cargar tampoco', async () => {
    const { ctx, page, daemon } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', bloqueado())], init: falsa, initArg: false });
    await aviso(page).waitFor(ESPERA);
    daemon.terminales.push(terminal('sh-2', '/bin/bash', bloqueado('approve Bash: ls')));
    await page.getByText('approve Bash: ls').first().waitFor(ESPERA);
    assert.deepEqual(await notificaciones(page), []);
    await ctx.close();
  });

  it('con la pestaña inactiva no avisa de lo que ya estaba pidiendo atención al cargar', async () => {
    const { ctx, page, daemon } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', bloqueado())], init: falsa, initArg: true });
    await aviso(page).waitFor(ESPERA);
    assert.deepEqual(await notificaciones(page), []);
    daemon.terminales.push(terminal('sh-2', '/bin/bash', bloqueado('approve Bash: ls')));
    await page.waitForFunction(() => window.__notificaciones.length > 0, null, ESPERA);
    assert.equal((await notificaciones(page)).length, 1);
    await ctx.close();
  });

  it('sin permiso concedido se ofrece pedirlo con un clic, no antes', async () => {
    const { ctx, page } = await abrir({
      terminales: [terminal('sh-1', '/bin/zsh', bloqueado())],
      init: () => {
        window.__pedidos = 0;
        class N { static requestPermission() { window.__pedidos++; return Promise.resolve('granted'); } }
        N.permission = 'default';
        window.Notification = N;
      },
    });
    await aviso(page).waitFor(ESPERA);
    assert.equal(await page.evaluate(() => window.__pedidos), 0, 'el permiso solo se pide desde un clic');
    await page.locator('[data-notificar]').click();
    assert.equal(await page.evaluate(() => window.__pedidos), 1);
    await ctx.close();
  });
});
