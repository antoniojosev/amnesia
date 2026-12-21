// Prueba e2e de las subtareas (tarjetas hijas) con un Chromium real y la aplicación REAL compilada,
// sin daemon: el «daemon de prueba» vive aquí. Playwright contesta la foto, el tablero, la tarjeta
// madre (con sus «hijas» en vivo) y el POST de «+ Subtarea».
//   node --test e2e/subtareas.test.mjs   (o npm run test:e2e)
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
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-subtareas-'));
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

const resumen = (id, titulo, extra = {}) => ({
  id, titulo, estado: 'en-curso', bloqueada: false, tipo: 'trabajo', actualizada: hace(30), spec_version: 1, casillas_pendientes: 0, ...extra,
});
const detalle = (r, extra = {}) => ({
  ...r, tablero: 'acme', origen: { tipo: 'manual' }, entorno: {}, despliegue: {}, spec: [], bitacora: [], decisiones: [], problemas: [],
  sesiones: [], creada: r.actualizada, estado_desde: r.actualizada, ...extra,
});

/** La madre ACME-1 con dos hijas: ACME-2 (su agente te necesita) y ACME-3; las dos van a tocar web/mapa.go. */
const MADRE = resumen('ACME-1', 'Mapa por estado', { hijas: 2, hijas_hechas: 0 });
const HIJA_A = resumen('ACME-2', 'Endpoint de estados', { padre: 'ACME-1', rama: 'feature/acme-2-endpoint' });
const HIJA_B = resumen('ACME-3', 'Capa del mapa', { padre: 'ACME-1', estado: 'backlog' });
const SUELTA = resumen('ACME-4', 'Sin hijas');

const HIJAS_EN_VIVO = [
  {
    id: 'ACME-2', titulo: HIJA_A.titulo, estado: 'en-curso', bloqueada: false, hecha: false, agente: 'te-necesita', rama: 'feature/acme-2-endpoint',
    sensor: { agente: 'blocked', motivo: 'permission', comando: '', desde: hace(5) }, archivos: ['web/mapa.go', 'api/estados.go'],
    comparte: [{ archivo: 'web/mapa.go', con: ['ACME-3'] }],
  },
  {
    id: 'ACME-3', titulo: HIJA_B.titulo, estado: 'backlog', bloqueada: false, hecha: false, agente: 'trabajando',
    sensor: { agente: '', comando: 'npm', fase: 'corriendo', desde: hace(5) }, archivos: ['web/mapa.go'],
    comparte: [{ archivo: 'web/mapa.go', con: ['ACME-2'] }],
  },
];

async function abrir({ hijasVivas = HIJAS_EN_VIVO, antiguo = false, integraciones = [] } = {}) {
  const ctx = await navegador.newContext({ viewport: { width: 1400, height: 900 } });
  const page = await ctx.newPage();
  const errores = [];
  page.on('pageerror', (e) => errores.push(String(e)));
  const daemon = { creadas: [], integradas: [], relevos: [], autor: [] };
  const tarjetas = antiguo ? [MADRE, HIJA_A, HIJA_B, SUELTA].map(({ padre, hijas, hijas_hechas, ...r }) => r) : [MADRE, HIJA_A, HIJA_B, SUELTA];
  const foto = {
    generada: hace(0),
    hosts: [{
      host: 'local', url: origen, propio: true, estado: 'despierto', version: 'test',
      tableros: [{ id: 'acme', nombre: 'Acme', prefijo: 'ACME', cursor: 1, tarjetas }],
      sesiones: [{ id: 's-2', agente: 'claude', tablero: 'acme', tarjeta: 'ACME-2', terminal: 'acme-2', worktree: '/work/acme-2', estado: 'te-necesita', desde: hace(5), motivo: 'pide permiso para Bash', necesita: 'permiso', spec_vista: 1, tocado: true }],
      workspaces: [{ nombre: 'acme', host: 'local', raiz: '/work/acme', repos: [], contexto: [], tablero: 'acme', prefijo: 'ACME', identidad_propia: true }],
    }],
    resumen: [{ host: 'local', propio: true, estado: 'despierto' }],
  };
  await page.route(/\/api\//, (r) => r.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
  await page.route(/\/api\/tableros\/acme$/, (r) => r.fulfill({ json: {
    id: 'acme', prefijo: 'ACME', nombre: 'Acme', personas: [], cursor: 1,
    columnas: [{ id: 'backlog', nombre: 'backlog' }, { id: 'en-curso', nombre: 'en curso' }],
  } }));
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-1$/, (r) => r.fulfill({ json: detalle(MADRE, antiguo ? {} : { hijas: hijasVivas }) }));
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-2$/, (r) => r.fulfill({ json: detalle(HIJA_A) }));
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-3$/, (r) => r.fulfill({ json: detalle(HIJA_B) }));
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-4$/, (r) => r.fulfill({ json: detalle(SUELTA) }));
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-\d\/subtareas$/, (r) => {
    const padre = new URL(r.request().url()).pathname.split('/').at(-2);
    const cuerpo = JSON.parse(r.request().postData() ?? '{}');
    daemon.creadas.push({ padre, ...cuerpo });
    return r.fulfill({ status: 201, json: detalle(resumen('ACME-5', cuerpo.titulo, { padre })) });
  });
  // Integrar ACME-2: cada POST consume la siguiente respuesta preparada (o un error del daemon).
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-2\/integrar$/, (r) => {
    daemon.integradas.push(r.request().method());
    const resp = integraciones.shift() ?? { status: 409, json: { error: 'no se puede integrar: la madre ACME-1 no tiene worktree' } };
    return r.fulfill(resp.status ? resp : { status: 200, json: resp });
  });
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-2\/integrar\/relevo$/, (r) => {
    daemon.relevos.push(r.request().method());
    return r.fulfill({ json: { sujeto: 'tarjeta', referencia: 'ACME-1', workspace: 'acme', titulo: 'tarjeta ACME-1', hoja: '# Relevo\n', lineas: 12 } });
  });
  await page.route(/\/api\/yo$/, (r) => r.fulfill({ json: { persona: 'ana', host: 'local' } }));
  await page.route(/\/api\/terminales(\?.*)?$/, (r) => r.fulfill({ json: [] }));
  await page.route(/\/api\/workspaces\/acme\/hilos(\?.*)?$/, (r) => r.fulfill({ json: [] }));
  await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => ws.send(JSON.stringify(foto)));
  await page.routeWebSocket(/\/api\/terminales\/[^/]+\/ws$/, () => {});
  await page.goto(`${origen}/`);
  await page.locator('[aria-label="Tablero de acme"]').first().click(); // el riel: abre el tablero del workspace
  await page.locator('[data-tablero]').waitFor(ESPERA);
  return { ctx, page, daemon, errores };
}

const tarjetaDe = (page, texto) => page.locator('.h-tarjeta', { hasText: texto });

describe('subtareas', () => {
  it('en el tablero las hijas van dentro de su madre y «Ver subtareas» las muestra como tarjetas', async () => {
    const { ctx, page, errores } = await abrir();
    await tarjetaDe(page, 'Mapa por estado').waitFor(ESPERA);
    assert.equal(await tarjetaDe(page, 'Endpoint de estados').count(), 0, 'la hija no sale como tarjeta');
    assert.equal(await tarjetaDe(page, 'Capa del mapa').count(), 0);
    assert.equal(await tarjetaDe(page, 'Sin hijas').count(), 1, 'una tarjeta sin madre sale como siempre');
    // La madre cuenta sus hijas y avisa de la que la necesita.
    // v2: la cuenta va como «⑂ 0/2» y el aviso de la hija que necesita va en el título (y en ámbar).
    const hijas = tarjetaDe(page, 'Mapa por estado').locator('[data-hijas]');
    assert.match(await hijas.innerText(), /⑂ 0\/2/);
    assert.match(await hijas.getAttribute('title'), /0 de 2 subtareas hechas · 1 te necesita/);

    // «Ver subtareas» vive en el ⚙ de la barra del tablero (T04).
    const verHijas = async () => { await page.locator('[data-ajustes-tablero]').click(); await page.getByRole('menuitem', { name: /Ver subtareas/ }).click(); };
    await verHijas();
    await tarjetaDe(page, 'Endpoint de estados').waitFor(ESPERA);
    // «Capa del mapa» está en backlog, que en la vista Todas viene plegada: se despliega para verla.
    await page.locator('[data-columna-plegada="backlog"]').click();
    await tarjetaDe(page, 'Capa del mapa').waitFor(ESPERA);
    assert.equal(await tarjetaDe(page, 'Endpoint de estados').locator('[data-padre="ACME-1"]').count(), 1, 'la hija dice de quién es');
    await page.locator('[data-ajustes-tablero]').click();
    assert.match(await page.getByRole('menuitem', { name: /Ver subtareas/ }).innerText(), /✓/);
    await page.keyboard.press('Escape');

    await verHijas();
    await tarjetaDe(page, 'Endpoint de estados').waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('dentro de la madre salen sus hijas con el estado del agente, el sensor y los archivos compartidos marcados', async () => {
    const { ctx, page, errores } = await abrir();
    await tarjetaDe(page, 'Mapa por estado').dblclick();
    const panel = page.locator('[data-subtareas]');
    await panel.waitFor(ESPERA);
    await page.locator('[data-hija="ACME-2"]').waitFor(ESPERA);
    assert.equal(await page.locator('[data-hija]').count(), 2);
    assert.match(await page.locator('[data-subtareas-cuenta]').innerText(), /0\/2 hechas/);
    const a = await page.locator('[data-hija="ACME-2"]').innerText();
    assert.match(a, /Endpoint de estados/);
    assert.match(a, /te necesita: permission/, 'el sensor bloqueado dice por qué');
    assert.match(a, /2 archivos/);
    assert.match(a, /web\/mapa\.go/, 'el archivo compartido sale marcado');
    const b = await page.locator('[data-hija="ACME-3"]').innerText();
    assert.match(b, /corriendo npm/, 'el comando en curso del sensor');
    assert.match(b, /1 archivo\b/);
    assert.equal(await page.locator('[data-hija-choque]').count(), 2, 'las dos hijas marcadas');
    assert.equal(await page.locator('[data-subtareas-choque]').count(), 1);
    assert.match(await page.locator('[data-hija="ACME-3"] [data-hija-choque]').getAttribute('title'), /web\/mapa\.go \(también ACME-2\)/);

    // Abrir una hija: su cabecera dice de quién es y el clic vuelve a la madre.
    await page.locator('[data-hija="ACME-3"]').click();
    const padre = page.locator('[data-padre="ACME-1"]');
    await padre.waitFor(ESPERA);
    assert.equal(await page.locator('[data-subtareas]').count(), 0, 'una hija sin hijas no lleva el panel');
    await padre.dblclick();
    await page.locator('[data-hija="ACME-2"]').waitFor(ESPERA);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('«Nueva subtarea…» crea una hija de la tarjeta abierta; un daemon antiguo no rompe nada', async () => {
    const { ctx, page, daemon, errores } = await abrir();
    await tarjetaDe(page, 'Sin hijas').dblclick();
    await page.locator('[data-mas-tarjeta]').click();
    await page.getByRole('menuitem', { name: 'Nueva subtarea…' }).click();
    const form = page.locator('[data-subtarea-nueva]');
    await form.waitFor(ESPERA);
    assert.equal(await page.locator('[data-subtareas]').count(), 1);
    await form.locator('input').fill('Pruebas del endpoint');
    await form.locator('button[type="submit"]').click();
    await form.waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(daemon.creadas, [{ padre: 'ACME-4', titulo: 'Pruebas del endpoint' }]);
    assert.deepEqual(errores, []);
    await ctx.close();

    const madre = await abrir();
    await tarjetaDe(madre.page, 'Mapa por estado').dblclick();
    await madre.page.locator('[data-hija="ACME-2"]').waitFor(ESPERA);
    await madre.page.getByRole('button', { name: '+ Subtarea' }).click();
    const f2 = madre.page.locator('[data-subtarea-nueva]');
    await f2.locator('input').fill('Pruebas del endpoint');
    await f2.locator('button[type="submit"]').click();
    await f2.waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(madre.daemon.creadas, [{ padre: 'ACME-1', titulo: 'Pruebas del endpoint' }]);
    assert.deepEqual(madre.errores, []);
    await madre.ctx.close();

    const viejo = await abrir({ antiguo: true });
    await tarjetaDe(viejo.page, 'Mapa por estado').waitFor(ESPERA);
    assert.equal(await tarjetaDe(viejo.page, 'Endpoint de estados').count(), 1, 'sin padre en la foto, nada se esconde');
    await viejo.page.locator('[data-ajustes-tablero]').click();
    assert.equal(await viejo.page.getByRole('menuitem', { name: /Ver subtareas/ }).isDisabled(), true, 'sin subtareas no hay nada que ver');
    await viejo.page.keyboard.press('Escape');
    await tarjetaDe(viejo.page, 'Mapa por estado').dblclick();
    await viejo.page.locator('[data-mas-tarjeta]').waitFor(ESPERA);
    assert.equal(await viejo.page.locator('[data-subtareas]').count(), 0);
    assert.deepEqual(viejo.errores, []);
    await viejo.ctx.close();
  });

  it('«Integrar» muestra el resultado; con conflicto lista los archivos, lleva a Git y pasa el conflicto a un agente', async () => {
    const conflicto = {
      estado: 'conflicto', hija: 'ACME-2', madre: 'ACME-1', rama_hija: 'feature/acme-2-endpoint', rama_madre: 'feature/acme-1', repo: 'web',
      worktree: '/work/acme-1', hecha: false, archivos: ['web/mapa.go', 'api/estados.go'], git: '/api/tableros/acme/tarjetas/ACME-1/git',
    };
    const limpia = { ...conflicto, estado: 'integrada', hecha: true, commit: 'abc1234', archivos: undefined, avisos: ['la subtarea tiene 1 archivos con cambios sin commitear en su carpeta: no entran en la integración'] };
    const { ctx, page, daemon, errores } = await abrir({ integraciones: [conflicto, limpia] });
    await tarjetaDe(page, 'Mapa por estado').dblclick();
    await page.locator('[data-hija="ACME-2"]').waitFor(ESPERA);
    assert.equal(await page.locator('[data-integrar]').count(), 1, 'solo la hija con rama se puede integrar');

    await page.locator('[data-integrar="ACME-2"]').click();
    const panel = page.locator('[data-integracion="ACME-2"]');
    await panel.waitFor(ESPERA);
    assert.equal(await panel.getAttribute('data-estado'), 'conflicto');
    assert.match(await panel.innerText(), /Conflicto al integrar ACME-2: 2 archivos/);
    assert.deepEqual(await panel.locator('[data-conflicto-archivos] li').allInnerTexts(), ['web/mapa.go', 'api/estados.go']);
    assert.equal(await page.locator('[data-subtareas-cuenta]').innerText().then((t) => /0\/2/.test(t)), true, 'con conflicto la hija no cuenta como hecha');

    await panel.locator('[data-pasar-agente]').click();
    await panel.locator('[data-relevo-armado]').waitFor(ESPERA);
    assert.match(await panel.locator('[data-relevo-armado]').innerText(), /Relevo armado \(12 líneas\)/);
    assert.deepEqual(daemon.relevos, ['POST']);

    // «Ver en Git» abre la superficie Git de la madre (la tarjeta abierta): pide su estado.
    const pideGit = page.waitForRequest(/\/api\/tableros\/acme\/tarjetas\/ACME-1\/git$/, ESPERA);
    await panel.locator('[data-ver-git]').click();
    await pideGit;
    await page.getByText('Terminal', { exact: true }).first().click(); // vuelve a la terminal: el panel de subtareas sigue ahí
    await panel.waitFor(ESPERA);

    await page.locator('[data-integracion="ACME-2"] [data-reintegrar]').click();
    await page.locator('[data-integracion-ok]').waitFor(ESPERA);
    assert.match(await page.locator('[data-integracion-ok]').innerText(), /ACME-2 integrada en ACME-1 \(commit abc1234\) y pasó a hecho/);
    assert.match(await page.locator('[data-integracion] [data-aviso]').innerText(), /sin commitear/);
    assert.deepEqual(daemon.integradas, ['POST', 'POST']);
    assert.deepEqual(errores, []);
    await ctx.close();

    // Un daemon que no deja integrar explica por qué.
    const sin = await abrir();
    await tarjetaDe(sin.page, 'Mapa por estado').dblclick();
    await sin.page.locator('[data-integrar="ACME-2"]').click();
    await sin.page.locator('[data-integracion-error]').waitFor(ESPERA);
    assert.match(await sin.page.locator('[data-integracion-error]').innerText(), /no tiene worktree/);
    assert.deepEqual(sin.errores, []);
    await sin.ctx.close();
  });
});
