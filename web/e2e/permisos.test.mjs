// Prueba e2e de los permisos desde la interfaz, con un Chromium real y la aplicación REAL compilada,
// sin daemon: el «daemon de prueba» vive en esta prueba. Playwright contesta /api/foto/ws, el
// WebSocket /api/permisos/ws (por donde el daemon real manda lo pendiente y las reglas) y las
// decisiones (POST /api/permisos/{id}/decision), de modo que la prueba decide qué pide el agente,
// cuándo y qué ve el daemon de lo que la persona hace en la ventana.
//   node --test e2e/permisos.test.mjs   (o npm run test:e2e)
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
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-permisos-'));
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
const DESTRUCTIVOS = ['rm -rf', 'git push --force', 'git reset --hard', 'DROP', 'TRUNCATE'];

/** Un permiso como lo manda el daemon. */
const permiso = (id, extra = {}) => ({
  id, sesion: 'ses-1', terminal: 'sh-1', workspace: 'acme', agente: 'claude', herramienta: 'Write',
  detalle: 'Escribir notas.txt (contenido completo)\n+hola\n+adiós\n', fecha: hace(5), ...extra,
});
const regla = (id, extra = {}) => ({ id, sesion: 'ses-1', terminal: 'sh-1', workspace: 'acme', herramienta: 'Write', desde: hace(60), ...extra });
const estado = (pendientes = [], reglas = []) => ({
  tipo: 'estado', pendientes, reglas, espera_s: 60, destructivos: { '': DESTRUCTIVOS, acme: DESTRUCTIVOS },
});

/**
 * Abre la aplicación contra un daemon de prueba. Devuelve `daemon`: `emitir(estado)` lo empuja por el
 * WebSocket de permisos, `conectados` cuenta las pestañas conectadas (lo que el daemon real usa para
 * decidir si el hook espera) y `decisiones`/`borradas` anotan lo que la persona hizo.
 */
async function abrir({ terminales = [], sinPermisosWS = false, estadoInicial } = {}) {
  const ctx = await navegador.newContext({ viewport: { width: 1400, height: 900 } });
  const page = await ctx.newPage();
  const errores = [];
  page.on('pageerror', (e) => errores.push(String(e)));
  const daemon = { sockets: [], conectados: 0, decisiones: [], borradas: [], estadoActual: estadoInicial ?? estado(), respuestaDecision: { status: 200, body: { ok: true, regla: false } } };
  daemon.emitir = (e) => { daemon.estadoActual = e; for (const ws of daemon.sockets) ws.send(JSON.stringify(e)); };
  const foto = {
    generada: hace(0),
    hosts: [{
      host: 'local', url: origen, propio: true, estado: 'despierto', version: 'test', tableros: [], sesiones: [],
      workspaces: [{ nombre: 'acme', host: 'local', raiz: '/work/acme', repos: [], contexto: [], tablero: 'acme', prefijo: 'ACME', identidad_propia: true }],
    }],
    resumen: [{ host: 'local', propio: true, estado: 'despierto' }],
  };
  await page.route(/\/api\//, (r) => r.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
  await page.route(/\/api\/yo$/, (r) => r.fulfill({ json: { persona: 'ana', host: 'local' } }));
  await page.route(/\/api\/terminales(\?.*)?$/, (r) => r.fulfill({ json: terminales }));
  await page.route(/\/api\/permisos\/[^/]+\/decision$/, async (r) => {
    const id = decodeURIComponent(new URL(r.request().url()).pathname.split('/').at(-2));
    daemon.decisiones.push({ id, ...JSON.parse(r.request().postData() ?? '{}') });
    await r.fulfill({ status: daemon.respuestaDecision.status, contentType: 'application/json', body: JSON.stringify(daemon.respuestaDecision.body) });
  });
  await page.route(/\/api\/permisos\/reglas\/[^/]+$/, async (r) => {
    daemon.borradas.push(decodeURIComponent(new URL(r.request().url()).pathname.split('/').at(-1)));
    await r.fulfill({ json: { ok: true } });
  });
  await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => ws.send(JSON.stringify(foto)));
  await page.routeWebSocket(/\/api\/terminales\/[^/]+\/ws$/, () => {});
  if (!sinPermisosWS) {
    await page.routeWebSocket(/\/api\/permisos\/ws$/, (ws) => {
      daemon.sockets.push(ws);
      daemon.conectados++;
      ws.onClose(() => { daemon.conectados--; daemon.sockets = daemon.sockets.filter((x) => x !== ws); });
      ws.send(JSON.stringify(daemon.estadoActual));
    });
  }
  await page.goto(`${origen}/`);
  await page.getByRole('button', { name: 'Atención', exact: true }).waitFor();
  return { ctx, page, daemon, errores };
}

const ventana = (page) => page.locator('[data-ventana-permiso]');
// Sin escudo en la Barra (H30): la vista de permisos se abre desde la Bandeja.
async function abrirVistaPermisos(page) {
  await page.getByRole('button', { name: 'Bandeja', exact: true }).click();
  await page.locator('[data-ir-permisos]').click();
}
const ESPERA = { timeout: 8000 };
const pausa = (ms) => new Promise((ok) => setTimeout(ok, ms));
async function esperarHasta(cond, ms = 8000) {
  for (let t = 0; !cond(); t += 50) {
    if (t > ms) assert.fail('no ocurrió a tiempo');
    await pausa(50);
  }
}

describe('la ventana del permiso', () => {
  it('con la interfaz abierta el daemon la cuenta como conectada, y un pedido abre la ventana con el diff completo y los tres botones', async () => {
    const { ctx, page, daemon, errores } = await abrir();
    await esperarHasta(() => daemon.conectados === 1);
    assert.equal(await ventana(page).count(), 0, 'sin pedidos no hay ventana');

    daemon.emitir(estado([permiso('p1')]));
    await ventana(page).waitFor(ESPERA);
    assert.match(await ventana(page).innerText(), /«Write» pide permiso/);
    assert.match(await ventana(page).innerText(), /claude · sh-1 · acme/);
    const detalle = ventana(page).locator('[data-detalle]');
    assert.equal(await detalle.innerText(), 'Escribir notas.txt (contenido completo)\n+hola\n+adiós');
    // El diff se colorea: añadidas en verde.
    const color = await detalle.locator('div', { hasText: '+hola' }).first().evaluate((e) => getComputedStyle(e).color);
    assert.equal(color, 'rgb(92, 189, 139)');
    for (const d of ['rechazar', 'aprobar', 'siempre']) assert.equal(await ventana(page).locator(`[data-decision="${d}"]`).count(), 1, `botón ${d}`);
    assert.match(await ventana(page).locator('[data-decision="siempre"]').innerText(), /Siempre «Write» en esta sesión/);
    assert.match(await ventana(page).locator('[data-restante]').innerText(), /Si no decides en \d+ s, el agente te lo pregunta en su terminal/);
    // Ningún botón tiene el foco: una tecla de más no aprueba nada.
    assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('role')), 'dialog');
    assert.equal(await page.evaluate(() => document.activeElement?.tagName), 'DIV');
    assert.deepEqual(daemon.decisiones, []);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('la confirmación de dar contexto a un host remoto usa la misma ventana, con «Siempre» por host y sin plazo', async () => {
    const pedido = permiso('c1', {
      tipo: 'contexto', destino: 'qa-server', agente: 'terminal', herramienta: 'dar contexto a qa-server',
      detalle: 'Un programa de esta terminal, conectada a qa-server con ssh, pregunta qué contexto de amnesia tiene.\nSe le daría solo:\n- la tarjeta ACME-142 «Login»',
    });
    const { ctx, page, daemon, errores } = await abrir({ estadoInicial: estado([pedido]) });
    await ventana(page).waitFor(ESPERA);
    assert.match(await ventana(page).innerText(), /Dar contexto a «qa-server»/);
    assert.doesNotMatch(await ventana(page).innerText(), /pide permiso/);
    assert.match(await ventana(page).locator('[data-detalle]').innerText(), /la tarjeta ACME-142 «Login»/);
    assert.match(await ventana(page).locator('[data-decision="aprobar"]').innerText(), /Dar contexto esta vez/);
    assert.match(await ventana(page).locator('[data-decision="siempre"]').innerText(), /Siempre para «qa-server»/);
    assert.equal(await ventana(page).locator('[data-restante]').count(), 0, 'no hay plazo: quien preguntó ya siguió');
    assert.equal(await ventana(page).locator('[data-nota-contexto]').count(), 1);
    await ventana(page).locator('[data-decision="siempre"]').click();
    await esperarHasta(() => daemon.decisiones.length === 1);
    assert.deepEqual(daemon.decisiones, [{ id: 'c1', decision: 'siempre' }]);
    // La regla «siempre para este host» aparece en la vista de permisos sin hablar de sesiones.
    daemon.emitir(estado([], [regla('r1', { tipo: 'contexto', destino: 'qa-server', herramienta: 'contexto a qa-server', sesion: '', terminal: undefined })]));
    await ventana(page).waitFor({ state: 'detached' });
    await abrirVistaPermisos(page);
    const fila = page.locator('[data-vista-permisos] [data-regla="r1"]');
    await fila.waitFor(ESPERA);
    assert.match(await fila.innerText(), /siempre\s+contexto a qa-server\s+cualquier terminal/i);
    assert.doesNotMatch(await fila.innerText(), /sesión/);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('Aprobar manda la decisión, y la ventana se va cuando el daemon da el permiso por resuelto', async () => {
    const { ctx, page, daemon, errores } = await abrir({ estadoInicial: estado([permiso('p1')]) });
    await ventana(page).waitFor(ESPERA);
    await ventana(page).locator('[data-decision="aprobar"]').click();
    await esperarHasta(() => daemon.decisiones.length === 1);
    assert.deepEqual(daemon.decisiones, [{ id: 'p1', decision: 'aprobar' }]);
    daemon.emitir(estado());
    await ventana(page).waitFor({ state: 'detached' });
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('Rechazar y Siempre mandan su decisión', async () => {
    const { ctx, page, daemon } = await abrir({ estadoInicial: estado([permiso('p1')]) });
    await ventana(page).waitFor(ESPERA);
    await ventana(page).locator('[data-decision="rechazar"]').click();
    await esperarHasta(() => daemon.decisiones.length === 1);
    daemon.emitir(estado([permiso('p2', { herramienta: 'Bash', detalle: 'make test' })]));
    await page.locator('[data-ventana-permiso="p2"]').waitFor(ESPERA);
    await page.locator('[data-ventana-permiso="p2"] [data-decision="siempre"]').click();
    await esperarHasta(() => daemon.decisiones.length === 2);
    assert.deepEqual(daemon.decisiones, [{ id: 'p1', decision: 'rechazar' }, { id: 'p2', decision: 'siempre' }]);
    await ctx.close();
  });

  it('una pregunta con opciones abre «te pregunta»: se elige por pregunta, «Otra respuesta» escribe, y Responder manda las respuestas', async () => {
    const pregunta = permiso('q1', {
      herramienta: 'AskUserQuestion', tipo: 'pregunta', detalle: '¿Qué base de datos?\n  · Postgres\n  · SQLite',
      preguntas: [
        { texto: '¿Qué base de datos?', cabecera: 'Base', opciones: [{ etiqueta: 'Postgres', descripcion: 'la de siempre' }, { etiqueta: 'SQLite' }] },
        { texto: '¿Qué módulos?', multiple: true, opciones: [{ etiqueta: 'auth' }, { etiqueta: 'pagos' }, { etiqueta: 'informes' }] },
      ],
    });
    const { ctx, page, daemon, errores } = await abrir({ estadoInicial: estado([pregunta]) });
    const v = page.locator('[data-ventana-pregunta="q1"]');
    await v.waitFor(ESPERA);
    assert.match(await v.innerText(), /claude te pregunta/);
    assert.equal(await v.locator('[data-decision="aprobar"]').count(), 0, 'una pregunta no se aprueba');
    assert.equal(await v.locator('[data-decision="responder"]').isDisabled(), true, 'sin respuestas no se manda');
    await v.locator('[data-pregunta="0"] [data-opcion="Postgres"]').click();
    await v.locator('[data-pregunta="1"] [data-opcion="auth"]').click();
    await v.locator('[data-pregunta="1"] [data-opcion="otra"]').click();
    await v.locator('[data-otra="1"]').fill('facturación');
    await v.locator('[data-decision="responder"]').click();
    await esperarHasta(() => daemon.decisiones.length === 1);
    assert.deepEqual(daemon.decisiones, [{ id: 'q1', decision: 'responder', respuestas: { '¿Qué base de datos?': 'Postgres', '¿Qué módulos?': 'auth, facturación' } }]);
    daemon.emitir(estado([permiso('q2', { herramienta: 'AskUserQuestion', tipo: 'pregunta', detalle: '¿Seguimos?', preguntas: [{ texto: '¿Seguimos?', opciones: [{ etiqueta: 'Sí' }] }] })]));
    await page.locator('[data-ventana-pregunta="q2"] [data-decision="terminal"]').click();
    await esperarHasta(() => daemon.decisiones.length === 2);
    assert.deepEqual(daemon.decisiones[1], { id: 'q2', decision: 'terminal' });
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('un comando destructivo se ve completo, avisa que siempre pregunta y no ofrece «Siempre»', async () => {
    const cmd = 'cd build && rm -rf node_modules dist && git push --force origin main';
    const { ctx, page, daemon } = await abrir({ estadoInicial: estado([permiso('p1', { herramienta: 'Bash', detalle: cmd, destructivo: 'rm -rf' })]) });
    await ventana(page).waitFor(ESPERA);
    assert.equal(await ventana(page).locator('[data-detalle]').innerText(), cmd, 'el comando completo, sin recortar ni colorear como diff');
    assert.match(await ventana(page).locator('[data-destructivo]').innerText(), /Coincide con «rm -rf»: es destructivo y siempre te lo pregunta/);
    assert.equal(await ventana(page).locator('[data-decision="siempre"]').isDisabled(), true, '«Siempre» deshabilitado en lo destructivo');
    assert.equal(await ventana(page).locator('[data-decision="aprobar"]').count(), 1);
    // Una línea que empieza por «-» en un comando no es un cambio: no se pinta de rojo.
    daemon.emitir(estado([permiso('p2', { herramienta: 'Bash', detalle: 'ls\n-x' })]));
    await page.locator('[data-ventana-permiso="p2"]').waitFor(ESPERA);
    const c = await page.locator('[data-ventana-permiso="p2"] [data-detalle] div').nth(1).evaluate((e) => getComputedStyle(e).color);
    assert.notEqual(c, 'rgb(224, 100, 100)');
    await ctx.close();
  });

  it('con varios pedidos va uno a uno, el más antiguo primero, y avisa de la cola', async () => {
    const { ctx, page, daemon } = await abrir({
      estadoInicial: estado([permiso('b', { fecha: hace(2), herramienta: 'Edit' }), permiso('a', { fecha: hace(9), herramienta: 'Bash', detalle: 'make' })]),
    });
    await ventana(page).waitFor(ESPERA);
    assert.equal(await ventana(page).getAttribute('data-ventana-permiso'), 'a');
    assert.match(await ventana(page).locator('[data-cola]').innerText(), /1 de 2/);
    daemon.emitir(estado([permiso('b', { fecha: hace(2), herramienta: 'Edit' })]));
    await page.locator('[data-ventana-permiso="b"]').waitFor(ESPERA);
    assert.equal(await ventana(page).locator('[data-cola]').count(), 0);
    await ctx.close();
  });

  it('un estado nuevo del daemon no recrea la ventana ni le quita el foco', async () => {
    const { ctx, page, daemon } = await abrir({ estadoInicial: estado([permiso('p1')]) });
    await ventana(page).waitFor(ESPERA);
    await page.evaluate(() => document.querySelector('[data-ventana-permiso]').setAttribute('data-marca', '1'));
    daemon.emitir(estado([permiso('p1')]));
    daemon.emitir(estado([permiso('p1'), permiso('p2', { fecha: hace(0) })]));
    await page.locator('[data-cola]').waitFor(ESPERA);
    assert.equal(await page.locator('[data-ventana-permiso][data-marca]').count(), 1, 'es la misma ventana');
    assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('role')), 'dialog');
    await ctx.close();
  });

  it('si el daemon rechaza la decisión por inexistente (ya la tomó otra pestaña) no queda un error en pantalla', async () => {
    const { ctx, page, daemon, errores } = await abrir({ estadoInicial: estado([permiso('p1')]) });
    daemon.respuestaDecision = { status: 404, body: { error: 'el permiso ya no está pendiente' } };
    await ventana(page).waitFor(ESPERA);
    await ventana(page).locator('[data-decision="aprobar"]').click();
    await ventana(page).waitFor({ state: 'detached' });
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('un error al decidir se muestra y deja volver a intentar', async () => {
    const { ctx, page, daemon } = await abrir({ estadoInicial: estado([permiso('p1')]) });
    daemon.respuestaDecision = { status: 500, body: { error: 'falló algo' } };
    await ventana(page).waitFor(ESPERA);
    await ventana(page).locator('[data-decision="aprobar"]').click();
    await ventana(page).getByRole('alert').getByText('falló algo').waitFor(ESPERA);
    assert.equal(await ventana(page).locator('[data-decision="aprobar"]').isDisabled(), false);
    await ctx.close();
  });
});

describe('aplazar y la vista de permisos', () => {
  it('Esc o «Más tarde» cierran la ventana sin decidir; la vista de permisos lo sigue listando y deja decidirlo', async () => {
    const { ctx, page, daemon, errores } = await abrir({ terminales: [], estadoInicial: estado([permiso('p1', { herramienta: 'Bash', detalle: 'make deploy\n--fuerte' })], [regla('r1')]) });
    await ventana(page).waitFor(ESPERA);
    await page.keyboard.press('Escape');
    await ventana(page).waitFor({ state: 'detached' });
    assert.deepEqual(daemon.decisiones, [], 'aplazar no decide');
    assert.equal(await page.locator('[data-insignia-bandeja]').innerText(), '1');

    await abrirVistaPermisos(page);
    const vista = page.locator('[data-vista-permisos]');
    await vista.waitFor(ESPERA);
    const acme = vista.locator('[data-permisos-ws="acme"]');
    assert.deepEqual(await acme.locator('[data-destructivo-ws]').allInnerTexts(), DESTRUCTIVOS, 'los destructivos que rigen en el workspace');
    const term = acme.locator('[data-permisos-terminal="sh-1"]');
    assert.match(await term.locator('[data-pendiente="p1"]').innerText(), /Bash\s+make deploy/);
    assert.match(await term.locator('[data-regla="r1"]').innerText(), /siempre\s+Write/i);

    await term.locator('[data-ver-pendiente]').click();
    await ventana(page).waitFor(ESPERA);
    assert.equal(await ventana(page).getAttribute('data-ventana-permiso'), 'p1');
    await ventana(page).locator('[data-decision="despues"]').click();
    await ventana(page).waitFor({ state: 'detached' });

    await term.locator('[data-quitar-regla]').click();
    await esperarHasta(() => daemon.borradas.length === 1);
    assert.deepEqual(daemon.borradas, ['r1']);
    daemon.emitir(estado([permiso('p1', { herramienta: 'Bash', detalle: 'make deploy' })]));
    await term.locator('[data-regla]').waitFor({ state: 'detached' });
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('sin pedidos ni reglas la vista lo dice, y los destructivos de cada workspace siguen a la vista', async () => {
    const { ctx, page } = await abrir({
      estadoInicial: { tipo: 'estado', pendientes: [], reglas: [], espera_s: 60, destructivos: { '': DESTRUCTIVOS, acme: ['kubectl delete'] } },
    });
    await abrirVistaPermisos(page);
    await page.locator('[data-sin-permisos]').waitFor(ESPERA);
    assert.deepEqual(await page.locator('[data-permisos-ws="acme"] [data-destructivo-ws]').allInnerTexts(), ['kubectl delete']);
    await ctx.close();
  });

  it('la tarjeta flotante de una terminal bloqueada ofrece «Aprobar» cuando esa terminal espera un permiso', async () => {
    const t = { id: 'sh-1', cmd: ['/usr/bin/claude'], dir: '/work/acme', pid: 1, inicio: hace(60), clientes: 0, viva: true, codigo: 0,
      estado: { agente: 'blocked', app: 'claude-code', motivo: 'permission', detalle: 'approve Write', comando: 'claude', fase: 'corriendo', desde: hace(5) } };
    const { ctx, page, daemon } = await abrir({ terminales: [t] });
    const aviso = page.locator('[data-aviso-terminales]');
    await aviso.waitFor(ESPERA);
    assert.equal(await aviso.locator('[data-hueco="aprobar"]').isDisabled(), true, 'sin permiso pendiente queda apagado');
    daemon.emitir(estado([permiso('p1')]));
    await ventana(page).waitFor(ESPERA);
    await page.keyboard.press('Escape');
    await ventana(page).waitFor({ state: 'detached' });
    await aviso.locator('[data-aprobar-permiso="p1"]').click();
    await ventana(page).waitFor(ESPERA);
    await ctx.close();
  });
});

describe('compatibilidad', () => {
  it('un daemon sin la ruta de permisos (antiguo) no rompe nada: sin ventana, sin errores, la vista vacía', async () => {
    const { ctx, page, errores } = await abrir({ sinPermisosWS: true });
    await pausa(800);
    assert.equal(await ventana(page).count(), 0);
    await abrirVistaPermisos(page);
    await page.locator('[data-sin-permisos]').waitFor(ESPERA);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('un estado con listas nulas (Go) o mensajes raros no rompe la ventana', async () => {
    const { ctx, page, daemon, errores } = await abrir();
    await esperarHasta(() => daemon.conectados === 1);
    for (const ws of daemon.sockets) {
      ws.send('no es json');
      ws.send(JSON.stringify({ tipo: 'otra-cosa' }));
      ws.send(JSON.stringify({ tipo: 'estado', pendientes: null, reglas: null }));
    }
    daemon.emitir(estado([permiso('p1')]));
    await ventana(page).waitFor(ESPERA);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('cuando se pierde la conexión con el daemon la ventana se va (ya no hay quien espere) y vuelve al reconectar', async () => {
    const { ctx, page, daemon } = await abrir({ estadoInicial: estado([permiso('p1')]) });
    await ventana(page).waitFor(ESPERA);
    for (const ws of daemon.sockets) ws.close();
    await ventana(page).waitFor({ state: 'detached' });
    await ventana(page).waitFor(ESPERA); // reconecta y el daemon vuelve a mandar lo pendiente
    await ctx.close();
  });
});
