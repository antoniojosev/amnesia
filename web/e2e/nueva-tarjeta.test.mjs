// Prueba e2e de la hoja Nueva tarjeta (P7) con un Chromium real y la aplicación REAL compilada, sin
// daemon: la rama se calcula con la plantilla y se comprueba en vivo (libre · ya existe · en otro
// worktree, nunca se reutiliza en silencio), «Pegar y separar» con Deshacer y validación del título.
//   node --test e2e/nueva-tarjeta.test.mjs   (o npm run test:e2e)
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
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-nueva-'));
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
  const daemon = { llamadas: [] };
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

describe('Nueva tarjeta', () => {
  it('la rama que ya es de otra tarjeta no se reutiliza en silencio: «Usar -2» la deja libre y es la que se guarda', async () => {
    const { ctx, hoja, daemon, errores } = await abrir();
    assert.match(await hoja.locator('.b-hoja__sub').innerText(), /acme · será ACME-003/);
    await hoja.locator('[data-nt-titulo]').fill('Login Google');
    await elegirRepo(hoja);
    await hoja.locator('[data-estado-rama="existe"]').waitFor(ESPERA);
    assert.match(await hoja.locator('[data-rama-aviso]').innerText(), /Es la rama de ACME-1 · Login con Google \(en-curso, tuya\)/);
    assert.ok(await primaria(hoja).isDisabled(), 'no se crea sin decidir');
    await hoja.locator('[data-usar-siguiente]').click();
    await hoja.locator('[data-estado-rama="libre"]').waitFor(ESPERA);
    assert.match(await hoja.locator('[data-nt-rama]').innerText(), /feature\/login-google-2/);
    assert.match(await hoja.locator('.b-hoja__efecto').innerText(), /La rama y el worktree se crean al primer «Trabajar»/);
    // La rama sugerida está a la vista (sin «Ajustes avanzados») y el tipo sugerido, marcado.
    assert.match(await hoja.locator('[data-campo="rama"]').innerText(), /RAMA · A MANO|Rama · a mano/i);
    assert.equal(await hoja.locator('[data-tipo="feature"]').getAttribute('aria-pressed'), 'true');
    assert.equal(await hoja.locator('text=Ajustes avanzados').count(), 0);
    assert.match(await primaria(hoja).innerText(), /^Crear tarjeta/);
    await primaria(hoja).click();
    await hoja.waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(daemon.llamadas.map((l) => l.ruta), ['/tarjetas', '/tarjetas/ACME-3/campo']);
    assert.deepEqual(daemon.llamadas[1].cuerpo, { campo: 'repos', valor: [{ repo: 'web', rama: 'feature/login-google-2', prs: {} }] });
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('«Reutilizarla a propósito» deja crear y lo anota en la bitácora; abierta en otro worktree no se puede', async () => {
    const { ctx, hoja, daemon, errores } = await abrir();
    await hoja.locator('[data-nt-titulo]').fill('Exportar Excel');
    await elegirRepo(hoja);
    await hoja.locator('[data-estado-rama="worktree"]').waitFor(ESPERA);
    assert.match(await hoja.locator('[data-rama-aviso]').innerText(), /abierta en el worktree de ACME-2/);
    assert.equal(await hoja.locator('[data-reutilizar]').count(), 0, 'en otro worktree no se ofrece reutilizar');
    assert.ok(await primaria(hoja).isDisabled());

    await hoja.locator('[data-nt-titulo]').fill('Login Google');
    await hoja.locator('[data-estado-rama="existe"]').waitFor(ESPERA);
    await hoja.locator('[data-reutilizar]').click();
    assert.match(await hoja.locator('[data-nt-rama]').innerText(), /reutilizada a propósito/);
    await primaria(hoja).click();
    await hoja.waitFor({ state: 'detached', ...ESPERA });
    const nota = daemon.llamadas.find((l) => l.ruta.endsWith('/nota'));
    assert.deepEqual(nota?.cuerpo, { texto: 'rama compartida con ACME-1 (feature/login-google), reutilizada a propósito' });
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('«Pegar y separar» reparte título, «Qué» y casillas, y «Deshacer» devuelve el texto pegado', async () => {
    const { ctx, page, hoja, daemon, errores } = await abrir();
    const pegado = 'Actualizar consultas de la app\n\nMigrar las consultas al esquema nuevo sin cambiar la API.\n\nHecho cuando\n- [ ] Listado de consultas\n- [ ] Esquema documentado\n- Tests en verde\n- README';
    await hoja.locator('[data-nt-spec]').focus();
    await page.evaluate((t) => {
      const dt = new DataTransfer(); dt.setData('text/plain', t);
      document.querySelector('[data-nt-spec]').dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }));
    }, pegado);
    await hoja.locator('[data-separado]').waitFor(ESPERA);
    assert.match(await hoja.locator('[data-separado]').innerText(), /título · qué · 4 casillas/);
    assert.equal(await hoja.locator('[data-nt-titulo]').inputValue(), 'Actualizar consultas de la app');
    assert.equal(await hoja.locator('[data-nt-spec]').inputValue(), 'Migrar las consultas al esquema nuevo sin cambiar la API.');
    assert.match(await hoja.locator('[data-casillas-separadas]').innerText(), /Listado de consultas[\s\S]*\+1 casillas/);

    await hoja.locator('[data-deshacer-separado]').click();
    assert.equal(await hoja.locator('[data-nt-titulo]').inputValue(), '');
    assert.equal(await hoja.locator('[data-nt-spec]').inputValue(), pegado);
    assert.equal(await hoja.locator('[data-casillas-separadas]').count(), 0);

    // Separado otra vez y creado: la spec lleva las casillas bajo «Hecho cuando».
    await page.evaluate((t) => {
      const el = document.querySelector('[data-nt-spec]'); el.value = ''; el.dispatchEvent(new Event('input', { bubbles: true }));
      const dt = new DataTransfer(); dt.setData('text/plain', t);
      el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }));
    }, pegado);
    await primaria(hoja).click();
    await hoja.waitFor({ state: 'detached', ...ESPERA });
    assert.equal(daemon.llamadas[0].cuerpo.titulo, 'Actualizar consultas de la app');
    assert.equal(daemon.llamadas[0].cuerpo.spec,
      'Migrar las consultas al esquema nuevo sin cambiar la API.\n\nHecho cuando\n- [ ] Listado de consultas\n- [ ] Esquema documentado\n- [ ] Tests en verde\n- [ ] README');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('sin título no crea y lo dice junto al campo; «Abrir claude al crear» crea el worktree con la rama calculada', async () => {
    const { ctx, page, hoja, daemon, errores } = await abrir();
    await primaria(hoja).click();
    assert.match(await hoja.innerText(), /Falta el título/);
    assert.equal(daemon.llamadas.length, 0);
    await hoja.locator('[data-nt-titulo]').fill('Webhooks de pagos');
    await elegirRepo(hoja, 'api');
    await hoja.locator('[data-estado-rama="libre"]').waitFor(ESPERA);
    await hoja.locator('[data-abrir-claude]').check();
    assert.match(await primaria(hoja).innerText(), /^Crear tarjeta\s*⌘↵$/);
    assert.match(await hoja.locator('.b-hoja__efecto').innerText(), /y abre claude/);
    await primaria(hoja).click();
    await hoja.waitFor({ state: 'detached', ...ESPERA });
    const trabajar = daemon.llamadas.find((l) => l.ruta.endsWith('/trabajar'));
    assert.equal(trabajar?.cuerpo.rama, 'feature/webhooks-de-pagos');
    assert.equal(trabajar?.cuerpo.repo, 'api');
    await page.locator('[data-segmento="terminal"]').waitFor(ESPERA);
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});
