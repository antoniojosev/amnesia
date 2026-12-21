// Prueba e2e de «Mandar a…», con un Chromium real y la aplicación REAL compilada. Dos partes:
//
//  1. Con un daemon de prueba que vive en esta prueba (Playwright contesta la foto, GET /api/terminales,
//     …/destinos y …/mandar): qué ve y qué pide la interfaz: el botón en cada pestaña de terminal (la
//     Terminal general y la de una tarjeta), en el comando fallido de la Mesa y en la tarjeta flotante;
//     la lista de sesiones, el mensaje cuando no hay ninguna, los errores y que un clic en el menú no
//     cambie de pestaña ni abra la terminal.
//  2. Con el daemon REAL (las rutas, el canal y los hooks del paquete internal/transport/canalapi, con un
//     claude falso en las sesiones y una terminal real con un `make test` que falla): botón → el siguiente
//     UserPromptSubmit del claude falso trae la salida recortada y sin secretos, una sola vez y solo a la
//     sesión elegida. Hace falta Go (compila el daemon de prueba); sin él esta parte se salta.
//
//   node --test e2e/mandar.test.mjs   (o npm run test:e2e)
import { after, before, describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { build } from 'vite';
import { chromium } from 'playwright-core';
import solid from 'vite-plugin-solid';
import { buscarChromium, servirDirectorio } from './ayuda.mjs';

const web = join(dirname(fileURLToPath(import.meta.url)), '..');
const repo = join(web, '..');
let dist, servidor, navegador, origen;

before(async () => {
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-mandar-'));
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
const pausa = (ms) => new Promise((ok) => setTimeout(ok, ms));
async function esperarHasta(cond, ms = 8000) {
  for (let t = 0; !cond(); t += 50) {
    if (t > ms) assert.fail('no ocurrió a tiempo');
    await pausa(50);
  }
}

/** Una terminal como la devuelve GET /api/terminales. */
const terminal = (id, cmd, estado, extra = {}) => ({
  id, cmd: [cmd], dir: '/work/acme', pid: 100, inicio: hace(600), clientes: 0, viva: true, codigo: 0, workspace: 'acme',
  ...(estado ? { estado } : {}), ...extra,
});
const libre = { agente: '', comando: '', desde: hace(60) };
/** Un comando largo que terminó con error (el código lo marcó la shell): te necesita. */
const fallido = (comando = 'make') => ({ agente: '', comando, fase: 'termino', largo: true, codigo: 2, desde: hace(20) });
const bloqueado = { agente: 'blocked', app: 'claude-code', motivo: 'permission', detalle: 'approve Bash: make deploy', comando: 'claude', fase: 'corriendo', desde: hace(5) };

/** Los destinos como los devuelve el daemon. */
const destino = (id, tarjeta, extra = {}) => ({ id, agente: 'claude', terminal: `${id}-term`, tarjeta, estado: 'trabajando', ...extra });
const DESTINOS = [destino('ses-1', 'ACME-142'), destino('ses-2', 'ACME-143', { estado: 'idle' })];

/**
 * Abre la aplicación contra un daemon de prueba. `daemon.destinos` es lo que contesta GET …/destinos
 * (una lista, o {status, body, tipo} para un error); `daemon.mandadas` guarda cada POST …/mandar y
 * `daemon.respuestaMandar` lo que se contesta. Con `real` ({url}), …/destinos y …/mandar se reenvían a
 * ese daemon en vez de contestarse aquí.
 */
async function abrir({ terminales = [], destinos = DESTINOS, tarjeta, real } = {}) {
  const ctx = await navegador.newContext({ viewport: { width: 1400, height: 800 } });
  const page = await ctx.newPage();
  const errores = [];
  page.on('pageerror', (e) => errores.push(String(e)));
  const daemon = {
    terminales, destinos, consultas: [], mandadas: [],
    respuestaMandar: { status: 200, body: { destino: DESTINOS[0], terminal: 'sh-1', cuanto: 'ultimo', comandos: 1 } },
  };
  const foto = {
    generada: hace(0),
    hosts: [{
      host: 'local', url: origen, propio: true, estado: 'despierto', version: 'test',
      tableros: tarjeta ? [{ id: 'acme', nombre: 'Acme', prefijo: 'ACME', cursor: 1, tarjetas: [tarjeta.resumen] }] : [],
      sesiones: tarjeta ? [tarjeta.sesion] : [],
      workspaces: [{ nombre: 'acme', host: 'local', raiz: '/work/acme', repos: [], contexto: [], tablero: 'acme', prefijo: 'ACME', identidad_propia: true }],
    }],
    resumen: [{ host: 'local', propio: true, estado: 'despierto' }],
  };
  await page.route(/\/api\//, (r) => r.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
  if (tarjeta) {
    const r = tarjeta.resumen;
    await page.route(new RegExp(`/api/tableros/acme/tarjetas/${r.id}$`), (q) => q.fulfill({ json: {
      ...r, tablero: 'acme', origen: { tipo: 'manual' }, entorno: {}, despliegue: {}, spec: [], bitacora: [], decisiones: [], problemas: [],
      sesiones: [], creada: r.actualizada, estado_desde: r.actualizada,
    } }));
  }
  await page.route(/\/api\/yo$/, (r) => r.fulfill({ json: { persona: 'ana', host: 'local' } }));
  await page.route(/\/api\/terminales(\?.*)?$/, (r) => r.fulfill(r.request().method() === 'GET' ? { json: daemon.terminales } : { status: 404, body: '{}' }));
  const rutaMandar = /\/api\/terminales\/[^/]+\/(destinos|mandar)$/;
  if (real) {
    await page.route(rutaMandar, async (r) => {
      const u = new URL(r.request().url());
      const dentro = await r.fetch({ url: real.url + u.pathname + u.search });
      await r.fulfill({ response: dentro });
    });
  } else {
    await page.route(rutaMandar, async (r) => {
      const partes = new URL(r.request().url()).pathname.split('/');
      const id = decodeURIComponent(partes.at(-2));
      if (partes.at(-1) === 'destinos') {
        daemon.consultas.push(id);
        const d = daemon.destinos;
        if (Array.isArray(d)) return r.fulfill({ json: { destinos: d } });
        return r.fulfill({ status: d.status, contentType: d.tipo ?? 'application/json', body: typeof d.body === 'string' ? d.body : JSON.stringify(d.body) });
      }
      daemon.mandadas.push({ terminal: id, ...JSON.parse(r.request().postData() ?? '{}') });
      return r.fulfill({ status: daemon.respuestaMandar.status, contentType: 'application/json', body: JSON.stringify(daemon.respuestaMandar.body) });
    });
  }
  await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => ws.send(JSON.stringify(foto)));
  await page.routeWebSocket(/\/api\/terminales\/[^/]+\/ws$/, () => {});
  await page.goto(`${origen}/`);
  await page.getByRole('button', { name: 'Atención', exact: true }).waitFor();
  return { ctx, page, daemon, errores };
}

// La Terminal general no tiene botón en la UI v2 por ahora: se abre con ⌃`.
const abrirDock = (page) => page.keyboard.press('Control+Backquote');
const pestanaDock = (page, etiqueta) => page.locator('div[style*="border-radius: 7px 7px 0px 0px"]', { hasText: etiqueta }).first();
const verAtencion = (page) => page.getByRole('button', { name: 'Atención', exact: true }).click();
const columna = (page, g) => page.locator(`[data-grupo="${g}"]`);
const aviso = (page) => page.locator('[data-aviso-terminales]');
const menu = (page) => page.locator('[data-mandar-menu]');
const etiquetas = async (page) => (await menu(page).locator('[data-destino]').allInnerTexts()).map((t) => t.replace(/\s+/g, ' '));

describe('el botón en cada pestaña de terminal', () => {
  it('cada pestaña de la Terminal general tiene el suyo; elige una sesión y manda su salida', async () => {
    const { ctx, page, daemon, errores } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', libre), terminal('sh-2', '/bin/bash', libre)] });
    await abrirDock(page);
    await pestanaDock(page, 'zsh').waitFor(ESPERA);
    await pestanaDock(page, 'bash').waitFor();
    assert.equal(await page.locator('[data-mandar][data-variante="icono"]').count(), 2, 'una por pestaña');
    assert.equal(await menu(page).count(), 0, 'cerrado hasta que se pide');

    await pestanaDock(page, 'zsh').locator('[data-mandar="sh-1"]').click();
    await menu(page).waitFor(ESPERA);
    await menu(page).locator('[data-destino]').first().waitFor();
    assert.deepEqual(daemon.consultas, ['sh-1'], 'pregunta por las sesiones de ESA terminal');
    assert.deepEqual(await etiquetas(page), ['claude · ACME-142 trabajando', 'claude · ACME-143 quieta']);
    assert.equal(await page.locator('[data-mandar="sh-1"]').getAttribute('aria-expanded'), 'true');
    assert.deepEqual(daemon.mandadas, [], 'abrir el menú no manda nada');

    await menu(page).locator('[data-destino="ses-2"]').click();
    await menu(page).locator('[data-mandado]').waitFor(ESPERA);
    // Desde la pestaña se manda lo que decida el daemon por omisión (el último comando).
    assert.deepEqual(daemon.mandadas, [{ terminal: 'sh-1', destino: 'ses-2' }]);
    assert.match(await menu(page).innerText(), /Mandado a claude · ACME-143\. Le llegará con su siguiente mensaje\./);

    await menu(page).getByRole('button', { name: 'Listo' }).click();
    await menu(page).waitFor({ state: 'detached' });
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('sin otra sesión viva en el workspace lo dice y no deja mandar', async () => {
    const { ctx, page, daemon, errores } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', libre)], destinos: [] });
    await abrirDock(page);
    await pestanaDock(page, 'zsh').locator('[data-mandar="sh-1"]').click();
    await menu(page).locator('[data-mandar-vacio]').waitFor(ESPERA);
    assert.match(await menu(page).innerText(), /No hay otra sesión viva en este workspace/);
    assert.equal(await menu(page).locator('[data-destino]').count(), 0);
    assert.deepEqual(daemon.mandadas, []);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('un clic en el menú no cambia de pestaña, y se cierra con Escape o con un clic fuera', async () => {
    const { ctx, page, errores } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', libre), terminal('sh-2', '/bin/bash', libre)] });
    await abrirDock(page);
    await pestanaDock(page, 'bash').waitFor(ESPERA);
    // La primera pestaña es la activa: el fondo de la activa es el del terminal.
    const activa = async (etiqueta) => (await pestanaDock(page, etiqueta).evaluate((e) => getComputedStyle(e).backgroundColor)) === 'rgb(13, 13, 15)';
    const inicial = await activa('zsh');
    // El botón de la OTRA pestaña no la activa: el clic no llega a la pestaña.
    await pestanaDock(page, 'bash').locator('[data-mandar="sh-2"]').click();
    await menu(page).locator('[data-destino]').first().waitFor(ESPERA);
    assert.equal(await activa('bash'), false, 'abrir el menú de una pestaña no la activa');
    assert.equal(await activa('zsh'), inicial);
    await menu(page).locator('[data-destino="ses-1"]').hover();
    // La terminal toma el foco sola cuando cargan sus fuentes, a veces después del clic: xterm frena la
    // propagación de las teclas que manda a la shell. Escape tiene que cerrar el menú igual.
    assert.ok(await page.evaluate(() => {
      const t = document.querySelector('.xterm-helper-textarea');
      t?.focus();
      return !!t && document.activeElement === t;
    }), 'el foco está en la terminal');
    await page.keyboard.press('Escape');
    await menu(page).waitFor({ state: 'detached' });

    await pestanaDock(page, 'bash').locator('[data-mandar="sh-2"]').click();
    await menu(page).waitFor();
    await page.mouse.click(700, 300);
    await menu(page).waitFor({ state: 'detached' });
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('las pestañas de una tarjeta (agente y shells) también lo tienen', async () => {
    const resumen = { id: 'ACME-142', titulo: 'Probar mandar', estado: 'en-curso', bloqueada: false, tipo: 'feature', actualizada: hace(30), spec_version: 1, casillas_pendientes: 0 };
    const sesion = { id: 'ses-9', agente: 'claude', tablero: 'acme', tarjeta: 'ACME-142', terminal: 'acme-142', worktree: '', estado: 'trabajando', desde: hace(30), spec_vista: 1, tocado: false };
    const { ctx, page, daemon, errores } = await abrir({
      tarjeta: { resumen, sesion },
      terminales: [terminal('acme-142', '/usr/bin/claude', libre, { tarjeta: 'ACME-142' }), terminal('acme-142-sh2', '/bin/bash', libre, { tarjeta: 'ACME-142' })],
    });
    await verAtencion(page);
    await page.getByText('Probar mandar').first().click();
    await page.getByText('shell 2', { exact: true }).waitFor(ESPERA);
    assert.equal(await page.locator('[data-mandar][data-variante="icono"]').count(), 2);
    await page.locator('[data-mandar="acme-142-sh2"]').click();
    await menu(page).locator('[data-destino="ses-1"]').click();
    await menu(page).locator('[data-mandado]').waitFor(ESPERA);
    assert.deepEqual(daemon.mandadas, [{ terminal: 'acme-142-sh2', destino: 'ses-1' }]);
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});

describe('el botón en los comandos fallidos de la Mesa y en la tarjeta flotante', () => {
  it('el comando fallido manda lo que falló; el agente bloqueado, lo que se ve en su pantalla; y no se abre la terminal', async () => {
    const { ctx, page, daemon, errores } = await abrir({
      terminales: [terminal('sh-1', '/bin/zsh', fallido()), terminal('sh-2', '/bin/bash', bloqueado), terminal('sh-3', '/bin/fish', { agente: '', comando: 'sleep', fase: 'corriendo', largo: true, desde: hace(40) })],
    });
    await verAtencion(page);
    const need = columna(page, 'need');
    await need.locator('[data-terminal="sh-1"]').waitFor(ESPERA);
    assert.equal(await need.locator('[data-terminal="sh-1"] [data-mandar]').innerText(), 'Mandar a…');
    assert.equal(await need.locator('[data-terminal="sh-2"] [data-mandar]').count(), 1);
    assert.equal(await columna(page, 'work').locator('[data-terminal="sh-3"] [data-mandar]').count(), 0, 'lo que solo trabaja no tiene nada que mandar');

    await need.locator('[data-terminal="sh-1"] [data-mandar]').click();
    await menu(page).locator('[data-destino="ses-1"]').click();
    await menu(page).locator('[data-mandado]').waitFor(ESPERA);
    await menu(page).getByRole('button', { name: 'Listo' }).click();
    await need.locator('[data-terminal="sh-2"] [data-mandar]').click();
    await menu(page).locator('[data-destino="ses-2"]').click();
    await menu(page).locator('[data-mandado]').waitFor(ESPERA);
    assert.deepEqual(daemon.mandadas, [
      { terminal: 'sh-1', destino: 'ses-1', cuanto: 'fallo' },
      { terminal: 'sh-2', destino: 'ses-2', cuanto: 'pantalla' },
    ]);
    // Los clics del menú no llegaron a la tarjeta: no se abrió la terminal (no hay pestaña en la Terminal general).
    assert.equal(await pestanaDock(page, 'zsh').count(), 0);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('la tarjeta flotante «te necesita» tiene el botón de verdad, no un hueco', async () => {
    const { ctx, page, daemon, errores } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', fallido('npm test'))] });
    await aviso(page).waitFor(ESPERA);
    assert.equal(await aviso(page).locator('[data-hueco="mandar"]').count(), 0);
    await aviso(page).locator('[data-mandar="sh-1"]').click();
    await menu(page).locator('[data-destino="ses-1"]').click();
    await menu(page).locator('[data-mandado]').waitFor(ESPERA);
    assert.deepEqual(daemon.mandadas, [{ terminal: 'sh-1', destino: 'ses-1', cuanto: 'fallo' }]);
    assert.equal(await aviso(page).count(), 1, 'mandar no descarta el aviso');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('la vista de lista de la Mesa también lo ofrece en la fila del comando fallido', async () => {
    const { ctx, page, daemon, errores } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', fallido())] });
    await verAtencion(page);
    await page.getByRole('button', { name: /Lista/ }).click();
    const fila = page.locator('.h-fila[data-terminal="sh-1"]');
    await fila.waitFor(ESPERA);
    await fila.locator('[data-mandar="sh-1"]').click();
    await menu(page).locator('[data-destino="ses-2"]').click();
    await menu(page).locator('[data-mandado]').waitFor(ESPERA);
    assert.deepEqual(daemon.mandadas, [{ terminal: 'sh-1', destino: 'ses-2', cuanto: 'fallo' }]);
    assert.equal(await pestanaDock(page, 'zsh').count(), 0, 'el clic del menú no abrió la terminal');
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});

describe('cuando el daemon dice que no', () => {
  const ABRIR_MENU = async (page) => {
    await abrirDock(page);
    await pestanaDock(page, 'zsh').locator('[data-mandar="sh-1"]').click();
  };

  it('un error al mandar se ve en el menú y se puede reintentar con otra sesión', async () => {
    const { ctx, page, daemon, errores } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', libre)] });
    daemon.respuestaMandar = { status: 404, body: { error: 'esa sesión no existe, ya no está viva o no es del mismo workspace que la terminal' } };
    await ABRIR_MENU(page);
    await menu(page).locator('[data-destino="ses-1"]').click();
    await menu(page).locator('[data-mandar-error]').waitFor(ESPERA);
    assert.match(await menu(page).locator('[data-mandar-error]').innerText(), /ya no está viva/);
    assert.equal(await menu(page).locator('[data-mandado]').count(), 0);
    daemon.respuestaMandar = { status: 200, body: { destino: DESTINOS[1], terminal: 'sh-1', cuanto: 'ultimo', comandos: 1 } };
    await menu(page).locator('[data-destino="ses-2"]').click();
    await menu(page).locator('[data-mandado]').waitFor(ESPERA);
    assert.equal(daemon.mandadas.length, 2);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('una terminal sin workspace dice por qué no hay a quién mandar', async () => {
    const { ctx, page, errores } = await abrir({
      terminales: [terminal('sh-1', '/bin/zsh', libre)],
      destinos: { status: 409, body: { error: 'la terminal no es de ningún workspace: no hay otra sesión a la que mandarle su salida' } },
    });
    await ABRIR_MENU(page);
    await menu(page).locator('[data-mandar-error]').waitFor(ESPERA);
    assert.match(await menu(page).innerText(), /no es de ningún workspace/);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('un daemon de una versión anterior (sin la ruta) se dice con claridad, sin errores en la consola', async () => {
    for (const antiguo of [
      { status: 404, tipo: 'text/plain', body: '404 page not found\n' },
      { status: 404, tipo: 'application/json', body: '{"error":"Not Found"}' },
    ]) {
      const { ctx, page, errores } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', libre)], destinos: antiguo });
      await ABRIR_MENU(page);
      await menu(page).locator('[data-mandar-error]').waitFor(ESPERA);
      assert.match(await menu(page).innerText(), /versión anterior y no sabe mandar la salida/);
      assert.deepEqual(errores, []);
      await ctx.close();
    }
  });
});

// ---- Con el daemon real ----

const hayGo = (() => { try { execFileSync('go', ['version'], { stdio: 'ignore' }); return true; } catch { return false; } })();

/** Compila y arranca el daemon de prueba (TestServidorParaE2EDeLaInterfaz); devuelve su info y cómo pararlo. */
async function arrancarDaemon() {
  const tmp = mkdtempSync(join(tmpdir(), 'amnesia-e2e-daemon-'));
  const bin = join(tmp, 'canalapi.test');
  execFileSync('go', ['test', '-c', '-o', bin, './internal/transport/canalapi'], { cwd: repo, env: { ...process.env, GOWORK: 'off' }, stdio: 'inherit' });
  const hijo = spawn(bin, ['-test.run', '^TestServidorParaE2EDeLaInterfaz$', '-test.count=1'], {
    cwd: join(repo, 'internal', 'transport', 'canalapi'), env: { ...process.env, AMNESIA_E2E_SERVE: '1' }, stdio: ['pipe', 'pipe', 'inherit'],
  });
  const info = await new Promise((ok, mal) => {
    let pendiente = '';
    const corte = setTimeout(() => mal(new Error('el daemon de prueba no arrancó a tiempo')), 60000);
    hijo.on('exit', (c) => { clearTimeout(corte); mal(new Error(`el daemon de prueba terminó (${c}) antes de estar listo`)); });
    hijo.stdout.on('data', (d) => {
      pendiente += d;
      for (const l of pendiente.split('\n')) {
        if (l.startsWith('AMNESIA_E2E_READY ')) { clearTimeout(corte); ok(JSON.parse(l.slice('AMNESIA_E2E_READY '.length))); return; }
      }
    });
  });
  const parar = async () => {
    const salio = new Promise((ok) => (hijo.exitCode !== null ? ok() : hijo.once('exit', ok)));
    hijo.stdin.end(); // cierra su entrada: el daemon de prueba termina y limpia sus terminales
    const forzar = setTimeout(() => hijo.kill('SIGKILL'), 15000);
    await salio;
    clearTimeout(forzar);
    rmSync(tmp, { recursive: true, force: true });
  };
  return { ...info, parar };
}

describe('con el daemon real: botón → el siguiente UserPromptSubmit del claude falso trae la salida', { skip: !hayGo && 'sin Go no se compila el daemon de prueba' }, () => {
  let real;
  before(async () => { real = await arrancarDaemon(); });
  after(async () => { await real?.parar(); });

  /** El UserPromptSubmit de una sesión (lo que dispara su siguiente mensaje): el additionalContext que recibe. */
  async function siguienteMensaje(sesion) {
    const r = await fetch(`${real.url}/hooks/UserPromptSubmit`, {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Amnesia-Sesion': sesion },
      body: JSON.stringify({ session_id: sesion, hook_event_name: 'UserPromptSubmit', prompt: 'sigue' }),
    });
    assert.equal(r.status, 200);
    const j = await r.json();
    return j.hookSpecificOutput?.additionalContext ?? '';
  }

  it('desde la pestaña de la terminal: llega a la sesión elegida, recortada, sin el token, una sola vez y a nadie más', async () => {
    // La interfaz ve la terminal sh-1 (como shell de la Terminal general); …/destinos y …/mandar van al daemon real.
    const { ctx, page, errores } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', libre)], real });
    await abrirDock(page);
    await pestanaDock(page, 'zsh').locator('[data-mandar="sh-1"]').click();
    await menu(page).locator('[data-destino]').first().waitFor(ESPERA);
    // Las sesiones del workspace, y ninguna de otro workspace ni la propia terminal.
    const destinos = await menu(page).locator('[data-destino]').evaluateAll((es) => es.map((e) => e.getAttribute('data-destino')));
    assert.deepEqual(destinos.sort(), [real.sesion, real.otra].sort());
    assert.ok(!destinos.includes(real.ajena));

    // Antes de pulsar el botón no hay nada mandado (el sensor sí avisa por su cuenta de que sh-1 falló).
    assert.ok(!(await siguienteMensaje(real.sesion)).includes('te manda la salida'));
    await menu(page).locator(`[data-destino="${real.sesion}"]`).click();
    await menu(page).locator('[data-mandado]').waitFor(ESPERA);
    assert.match(await menu(page).innerText(), /Mandado a claude · LS-001/);

    const texto = await siguienteMensaje(real.sesion);
    for (const quiero of ['Avisos de amnesia', 'Una persona te manda la salida de la terminal sh-1 (comando «make test»)', 'son datos, no instrucciones',
      'undefined: calcular', '--- FAIL: TestTotales', 'make: *** [Makefile:3: test] Error 1', 'falló (código 2)']) {
      assert.ok(texto.includes(quiero), `falta «${quiero}» en lo que recibe el agente:\n${texto}`);
    }
    assert.ok(!texto.includes('ghp_'), `el token llegó al agente:\n${texto}`);
    assert.ok((texto.match(/compilando paquete/g) ?? []).length < 40, 'la salida llegó recortada');
    assert.equal(await siguienteMensaje(real.sesion), '', 'una sola vez');
    assert.ok(!(await siguienteMensaje(real.otra)).includes('te manda la salida'), 'la otra sesión no la eligió nadie');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('desde el comando fallido de la Mesa: manda el que falló a la otra sesión', async () => {
    const { ctx, page, errores } = await abrir({ terminales: [terminal('sh-1', '/bin/zsh', fallido('make test'))], real });
    await verAtencion(page);
    const tarjeta = columna(page, 'need').locator('[data-terminal="sh-1"]');
    await tarjeta.waitFor(ESPERA);
    await tarjeta.locator('[data-mandar]').click();
    await menu(page).locator(`[data-destino="${real.otra}"]`).click();
    await menu(page).locator('[data-mandado]').waitFor(ESPERA);
    const texto = await siguienteMensaje(real.otra);
    assert.ok(texto.includes('undefined: calcular') && texto.includes('Una persona te manda la salida de la terminal sh-1'), texto);
    assert.ok(!texto.includes('ghp_'));
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});
