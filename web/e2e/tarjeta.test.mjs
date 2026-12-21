// Prueba e2e de la Tarjeta v2 (P4) con un Chromium real y la aplicación REAL compilada, sin daemon:
// inspector que respira, spec con casillas de tres estados, borrador y «Publicar versión», bitácora
// con /dec y /prob, hoja Archivar y Spec «al lado» con ≥ 1600 px de centro.
//   node --test e2e/tarjeta.test.mjs   (o npm run test:e2e)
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
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-tarjeta-'));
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
const ana = { tipo: 'persona', id: 'ana' };

const RESUMEN = {
  id: 'ACME-7', titulo: 'Migrar consultas', estado: 'en-curso', bloqueada: false, tipo: 'trabajo', actualizada: hace(30), spec_version: 2,
  casillas_pendientes: 3, casillas_total: 4, repo: 'web', rama: 'feature/acme-7-consultas', base: 'qa', responsable: 'ana', puerto: 4703,
};
// v1 → v2: «Tests en verde» pasa a «Tests en verde (e2e de pagos)» (cambiada) y nace «Sin regresión» (nueva).
const SPEC = [
  { version: 1, que: 'Migrar las consultas al esquema nuevo.', origen: { tipo: 'manual' }, ts: hace(7200), autor: ana,
    hecho_cuando: [{ texto: 'Listado de consultas', marcada: true }, { texto: 'Tests en verde', marcada: false }, { texto: 'Documentado', marcada: false }] },
  { version: 2, que: 'Migrar las consultas al esquema nuevo sin cambiar la API.', origen: { tipo: 'manual' }, motivo: 'faltaba la API', ts: hace(600), autor: ana,
    hecho_cuando: [{ texto: 'Listado de consultas', marcada: true }, { texto: 'Tests en verde (e2e de pagos)', marcada: false }, { texto: 'Documentado', marcada: false }, { texto: 'Sin regresión en el panel', marcada: false }] },
];
const DETALLE = {
  ...RESUMEN, tablero: 'acme', origen: { tipo: 'manual' }, entorno: {}, despliegue: {}, spec: SPEC,
  repos: [{ repo: 'web', rama: RESUMEN.rama, base: 'qa' }],
  bitacora: [{ ts: hace(500), autor: { tipo: 'agente', id: 'claude' }, texto: '✓ Listado de consultas' }, { ts: hace(400), autor: { tipo: 'sistema', id: 'amnesia' }, texto: 'avisó al agente: la spec pasó a v2' }],
  decisiones: [{ ts: hace(300), autor: { tipo: 'agente', id: 'claude' }, que: 'No indexar audit.user_id', por_que: 'el volumen no lo justifica', alternativas: ['índice parcial'] }],
  problemas: [{ ts: hace(200), autor: { tipo: 'agente', id: 'claude' }, texto: 'El seed no trae pólizas de flotilla' }],
  sesiones: [], creada: hace(9000), estado_desde: hace(3600),
};

async function abrir({ ancho = 1400 } = {}) {
  const ctx = await navegador.newContext({ viewport: { width: ancho, height: 900 } });
  const page = await ctx.newPage();
  const errores = [];
  page.on('pageerror', (e) => errores.push(String(e)));
  const daemon = { acciones: [] };
  const foto = {
    generada: hace(0),
    hosts: [{
      host: 'local', url: origen, propio: true, estado: 'despierto', version: 'test',
      tableros: [{ id: 'acme', nombre: 'Acme', prefijo: 'ACME', cursor: 7, tarjetas: [RESUMEN] }],
      // La sesión trabaja con v1: la spec cambió a v2 por debajo.
      sesiones: [{ id: 's-7', agente: 'claude', tablero: 'acme', tarjeta: 'ACME-7', terminal: 'acme-7', worktree: '/work/acme-7', estado: 'trabajando', desde: hace(60), spec_vista: 1, tocado: true }],
      workspaces: [{ nombre: 'acme', host: 'local', raiz: '/work/acme', repos: ['web'], contexto: [], tablero: 'acme', prefijo: 'ACME', identidad_propia: true }],
    }],
    resumen: [{ host: 'local', propio: true, estado: 'despierto' }],
  };
  await page.route(/\/api\//, (r) => r.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
  await page.route(/\/api\/tableros\/acme$/, (r) => r.fulfill({ json: {
    id: 'acme', prefijo: 'ACME', nombre: 'Acme', personas: [], cursor: 7,
    columnas: [{ id: 'backlog', nombre: 'Backlog' }, { id: 'en-curso', nombre: 'En curso', rol: 'en-curso' }, { id: 'revision', nombre: 'Revisión', rol: 'revision' }],
  } }));
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-7$/, (r) => r.fulfill({ json: DETALLE }));
  await page.route(/\/api\/tableros\/acme\/tarjetas\/ACME-7\/(casilla|spec|nota|problema|decision|mover)$/, (r) => {
    daemon.acciones.push({ accion: new URL(r.request().url()).pathname.split('/').at(-1), cuerpo: JSON.parse(r.request().postData() ?? '{}') });
    return r.fulfill({ json: { ok: true, avisos: [] } });
  });
  await page.route(/\/api\/yo$/, (r) => r.fulfill({ json: { persona: 'ana', host: 'local' } }));
  await page.route(/\/api\/terminales(\?.*)?$/, (r) => r.fulfill({ json: [] }));
  await page.route(/\/api\/workspaces\/acme\/hilos(\?.*)?$/, (r) => r.fulfill({ json: [] }));
  await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => ws.send(JSON.stringify(foto)));
  await page.routeWebSocket(/\/api\/terminales\/[^/]+\/ws$/, () => {});
  await page.goto(`${origen}/`);
  await page.locator('[aria-label="Tablero de acme"]').first().click();
  await page.locator('[data-tablero]').waitFor(ESPERA);
  await page.locator('.h-tarjeta', { hasText: 'Migrar consultas' }).dblclick();
  await page.locator('[data-spec-inspector]').waitFor(ESPERA);
  return { ctx, page, daemon, errores };
}

describe('Tarjeta v2', () => {
  it('el inspector respira: etiqueta sobre valor, una acción por bloque, spec con «?» y aviso de spec cambiada', async () => {
    const { ctx, page, daemon, errores } = await abrir();
    for (const p of ['sesion', 'rama', 'cierre']) {
      assert.equal(await page.locator(`[data-prop="${p}"] .i-etq`).count(), 1, `propiedad ${p} con etiqueta encima`);
    }
    // R10 opción 3: las cortas son filas icono · nombre · valor; las vacías «+ añadir» o «—» (H34).
    for (const p of ['responsable', 'subtareas', 'pr', 'arena', 'contexto', 'despliegue']) {
      assert.equal(await page.locator(`[data-prop="${p}"] .i-fila__nombre`).count(), 1, `propiedad ${p} como fila`);
    }
    assert.match(await page.locator('[data-prop="despliegue"]').innerText(), /—/);
    assert.match(await page.locator('[data-prop="subtareas"]').innerText(), /\+ añadir/);
    assert.equal(await page.locator('[data-prop="pr"]').getByText('↻').count(), 0, 'sin ↻ en el Inspector (H05)');
    assert.match(await page.locator('[data-prop="rama"]').innerText(), /feature\/acme-7-consultas[\s\S]*← qa/);
    assert.match(await page.locator('[data-prop="responsable"]').innerText(), /tú/);
    assert.match(await page.locator('[data-spec-cambio]').innerText(), /v2 mientras la sesión trabajaba con v1/);
    const spec = page.locator('[data-spec-inspector]');
    assert.match(await spec.innerText(), /1\/4/);
    assert.equal(await spec.locator('.b-casilla--cambiada').count(), 2, 'la cambiada y la nueva quedan «?»');
    assert.match(await spec.innerText(), /cambiada en v2/);
    assert.match(await spec.innerText(), /nueva en v2/);
    // Marcar es un hecho: va directo al daemon con el índice de la versión vigente.
    await spec.locator('.b-casilla', { hasText: 'Documentado' }).click();
    await page.waitForTimeout(200);
    assert.deepEqual(daemon.acciones, [{ accion: 'casilla', cuerpo: { indice: 2, valor: true } }]);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('la spec se edita en el lugar: borrador local, «Publicar versión…» con motivo y las marcas sobreviven', async () => {
    const { ctx, page, daemon, errores } = await abrir();
    await page.locator('[data-editar-spec]').click();
    await page.locator('[data-superficie="spec"]').waitFor(ESPERA);
    assert.equal(await page.locator('[data-barra-borrador]').count(), 0, 'sin cambios no hay borrador');
    // H26: en lectura el «Qué» es Markdown (sin textarea); H27: el diff se titula «v2 ← v1».
    await page.locator('[data-spec-que-leer] .md').waitFor(ESPERA);
    assert.equal(await page.locator('[data-spec-que]').count(), 0);
    assert.match(await page.locator('[data-diff-version] .i-etq').innerText(), /v2 ← v1/i);
    await page.locator('[data-anadir-casilla]').click();
    await page.keyboard.type('Revisión con Palacios');
    await page.locator('[data-barra-borrador]').waitFor(ESPERA);
    assert.match(await page.locator('[data-barra-borrador]').innerText(), /1 cambio sobre v2 · solo lo ves tú/);
    assert.equal(daemon.acciones.length, 0, 'el borrador no llega al daemon');
    // Las versiones muestran el diff de la vigente contra la anterior.
    assert.match(await page.locator('[data-diff-version]').innerText(), /− Tests en verde\n[\s\S]*\+ Tests en verde \(e2e de pagos\)/);

    await page.locator('[data-publicar]').click();
    const hoja = page.locator('[data-hoja="publicar-version"]');
    await hoja.waitFor(ESPERA);
    assert.match(await hoja.innerText(), /\+ Revisión con Palacios/);
    assert.match(await hoja.innerText(), /La sesión viva recibirá la spec nueva/);
    await hoja.locator('input').fill('faltaba la revisión');
    await hoja.getByRole('button', { name: 'Publicar v3' }).click();
    await hoja.waitFor({ state: 'detached', ...ESPERA });
    assert.equal(daemon.acciones.length, 1);
    const { accion, cuerpo } = daemon.acciones[0];
    assert.equal(accion, 'spec');
    assert.equal(cuerpo.motivo, 'faltaba la revisión');
    assert.match(cuerpo.texto, /^Migrar las consultas al esquema nuevo sin cambiar la API\.\n\nHecho cuando\n/);
    assert.match(cuerpo.texto, /- \[x\] Listado de consultas/, 'la marca sobrevive por texto idéntico');
    assert.match(cuerpo.texto, /- \[ \] Revisión con Palacios$/);
    assert.equal(await page.locator('[data-barra-borrador]').count(), 0, 'publicado, el borrador desaparece');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('la bitácora etiqueta decisiones y problemas y añade con ↵, /dec y /prob', async () => {
    const { ctx, page, daemon, errores } = await abrir();
    await page.locator('[data-abrir-bitacora]').click(); // «Bitácora · abrir» del inspector (H04)
    await page.locator('[data-superficie="log"]').waitFor(ESPERA);
    assert.match(await page.locator('[data-entrada="decision"]').innerText(), /decisión[\s\S]*No indexar audit\.user_id[\s\S]*Alternativa descartada: índice parcial/);
    assert.match(await page.locator('[data-entrada="problema"]').innerText(), /problema[\s\S]*flotilla/);
    // H42: fecha · autor · tipo · texto; lo que amnesia le dijo al agente es una nota con autor «amnesia».
    assert.match(await page.locator('[data-entrada="nota"]', { hasText: 'avisó al agente' }).innerText(), /amnesia[\s\S]*nota[\s\S]*avisó al agente/);
    await page.locator('[data-filtro-bitacora="decision"]').click();
    assert.equal(await page.locator('[data-entrada]').count(), 1);

    const campo = page.locator('[data-nota-bitacora]');
    await campo.fill('/dec Usar UNION ALL');
    await campo.press('Enter');
    assert.match(await page.locator('[data-superficie="log"]').innerText(), /necesita el porqué/);
    assert.equal(daemon.acciones.length, 0);
    await campo.fill('/dec Usar UNION ALL — evita dos consultas');
    await campo.press('Enter');
    await page.waitForFunction(() => !document.querySelector('[data-nota-bitacora]').value);
    await campo.fill('/prob El seed no trae flotilla');
    await campo.press('Enter');
    await page.waitForFunction(() => !document.querySelector('[data-nota-bitacora]').value);
    await campo.fill('Probado contra QA');
    await campo.press('Enter');
    await page.waitForFunction(() => !document.querySelector('[data-nota-bitacora]').value);
    assert.deepEqual(daemon.acciones, [
      { accion: 'decision', cuerpo: { que: 'Usar UNION ALL', por_que: 'evita dos consultas' } },
      { accion: 'problema', cuerpo: { texto: 'El seed no trae flotilla' } },
      { accion: 'nota', cuerpo: { texto: 'Probado contra QA' } },
    ]);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('«Archivar…» abre una hoja que dice lo que va a pasar y no archiva sin el daemon', async () => {
    const { ctx, page, errores } = await abrir();
    await page.locator('[data-mas-tarjeta]').click();
    await page.getByRole('menuitem', { name: 'Archivar…' }).click();
    const hoja = page.locator('[data-hoja="archivar"]');
    await hoja.waitFor(ESPERA);
    const texto = await hoja.innerText();
    assert.match(texto, /respaldo del worktree/);
    assert.match(texto, /La arena se apaga \(está en :4703\)/);
    assert.match(texto, /Spec, bitácora, decisiones y la rama en origin se conservan/);
    assert.ok(await hoja.getByRole('button', { name: 'Archivar' }).isDisabled());
    await page.keyboard.press('Escape');
    await hoja.waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('Spec «al lado»: con ≥ 1600 px de centro parte la vista con la terminal; por debajo la sustituye', async () => {
    const ancha = await abrir({ ancho: 2400 });
    await ancha.page.locator('[data-editar-spec]').click(); // Spec se abre desde el inspector
    await ancha.page.locator('[data-al-lado] [data-superficie="spec"]').waitFor(ESPERA);
    assert.equal(await ancha.page.locator('[data-segmento="terminal"]').count(), 1);
    assert.equal(await ancha.page.locator('[data-al-lado]').count(), 1);
    await ancha.page.getByRole('button', { name: 'Cerrar Spec' }).click();
    await ancha.page.locator('[data-al-lado]').waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(ancha.errores, []);
    await ancha.ctx.close();

    const estrecha = await abrir({ ancho: 1400 });
    await estrecha.page.locator('[data-editar-spec]').click();
    await estrecha.page.locator('[data-superficie="spec"]').waitFor(ESPERA);
    assert.equal(await estrecha.page.locator('[data-al-lado]').count(), 0);
    assert.deepEqual(estrecha.errores, []);
    await estrecha.ctx.close();
  });
});
