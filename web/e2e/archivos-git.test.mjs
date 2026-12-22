// Prueba e2e de Archivos y Git v2 (P6) con un Chromium real y la aplicación REAL compilada, sin daemon:
// anotaciones del agente en el gutter del diff (nota azul · decisión ámbar) con popover, «De acuerdo» y
// «Comentar → al agente» (nota por el canal, no por la PTY), recorrido ⌥↑/⌥↓ y «v», y soltar archivos
// en el árbol con la hoja «Subir N archivos → ruta».
//   node --test e2e/archivos-git.test.mjs   (o npm run test:e2e)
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
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-archivos-git-'));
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
const agente = { tipo: 'agente', id: 'claude' };
const RESUMEN = {
  id: 'ACME-7', titulo: 'Migrar consultas', estado: 'en-curso', bloqueada: false, tipo: 'trabajo', actualizada: hace(30), spec_version: 1,
  casillas_pendientes: 0, repo: 'web', rama: 'feature/consultas', base: 'qa', diff: { anadidas: 70, quitadas: 12, archivos: 3 },
};
const anot = (archivo, linea, texto, tipo, s) => ({ ts: hace(s), autor: agente, datos: { archivo, linea, texto, tipo } });
const DETALLE = {
  ...RESUMEN, tablero: 'acme', origen: { tipo: 'manual' }, entorno: {}, despliegue: {}, spec: [], bitacora: [], decisiones: [], problemas: [], sesiones: [],
  repos: [{ repo: 'web', rama: 'feature/consultas', base: 'qa', worktree: 'local:/work/acme-7' }], creada: hace(9000), estado_desde: hace(3600),
  anotaciones: [
    anot('src/pagos.ts', 44, 'Uso el JOIN con pólizas para no traer el número legado.', 'nota', 300),
    anot('src/pagos.ts', 43, 'Mantengo poliza_num como respaldo 30 días.', 'decision', 200),
    anot('docs/esquema.md', 1, 'Documenté las tablas nuevas.', 'nota', 100),
    { ts: hace(50), autor: agente, datos: { texto: 'sin archivo: se ignora' } },
  ],
};
const GIT = {
  raiz_tipo: 'worktree', solo_lectura: false, repo: 'web', rama: 'feature/consultas', base: 'qa', rama_checkout: 'feature/consultas',
  adelante: 2, atras: 0, sin_push: 2, sin_commit: 3, sin_commits: false, escribible: true, upstream: 'origin/feature/consultas', stashes: [], commits: [],
  preparados: [{ ruta: 'docs/esquema.md', estado: 'A', anadidas: 52, quitadas: 0 }],
  cambios: [{ ruta: 'src/pagos.ts', estado: 'M', anadidas: 9, quitadas: 2 }, { ruta: 'src/base.ts', estado: 'M', anadidas: 9, quitadas: 2 }],
  sin_seguimiento: [],
};
const DIFF_PAGOS = ['diff --git a/src/pagos.ts b/src/pagos.ts', '--- a/src/pagos.ts', '+++ b/src/pagos.ts', '@@ -41,4 +41,5 @@ export async function pagos(',
  ' const q = db.select()', '-  .from(pagos).where(eq(pagos.poliza_num, num))', '+  .from(pagos).where(eq(pagos.poliza_id, id))', '+  .innerJoin(polizas, eq(polizas.id, pagos.poliza_id))',
  '+  if (num) q.where(eq(pagos.poliza_num, num));', ' return q;'].join('\n');
const DIFF_OTRO = (r) => [`diff --git a/${r} b/${r}`, `--- a/${r}`, `+++ b/${r}`, '@@ -1,1 +1,2 @@', ' uno', '+dos'].join('\n');

async function abrir({ soloLectura = false, git = GIT, salida } = {}) {
  const ctx = await navegador.newContext({ viewport: { width: 1500, height: 950 } });
  const page = await ctx.newPage();
  const errores = [];
  page.on('pageerror', (e) => errores.push(String(e)));
  const daemon = { notas: [], escritos: [], pedidos: [], tam: null };
  const foto = {
    generada: hace(0),
    hosts: [{
      host: 'local', url: origen, propio: true, estado: 'despierto', version: 'test',
      tableros: [{ id: 'acme', nombre: 'Acme', prefijo: 'ACME', cursor: 7, tarjetas: [RESUMEN] }], sesiones: [],
      workspaces: [{ nombre: 'acme', host: 'local', raiz: '/work/acme', repos: ['web'], contexto: [], tablero: 'acme', prefijo: 'ACME', identidad_propia: true }],
    }],
    resumen: [{ host: 'local', propio: true, estado: 'despierto' }],
  };
  const T = '/api/tableros/acme/tarjetas/ACME-7';
  await page.route(/\/api\//, (q) => q.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
  await page.route(/\/api\/tableros\/acme$/, (q) => q.fulfill({ json: { id: 'acme', prefijo: 'ACME', nombre: 'Acme', personas: [], cursor: 7, columnas: [{ id: 'en-curso', nombre: 'En curso', rol: 'en-curso' }] } }));
  await page.route(new RegExp(`${T}$`), (q) => q.fulfill({ json: DETALLE }));
  await page.route(new RegExp(`${T}/nota$`), (q) => { daemon.notas.push(JSON.parse(q.request().postData()).texto); return q.fulfill({ json: { ok: true, avisos: [] } }); });
  await page.route(new RegExp(`${T}/git$`), (q) => q.fulfill({ json: git }));
  await page.route(new RegExp(`${T}/git/diff\\?`), (q) => {
    const ruta = new URL(q.request().url()).searchParams.get('ruta');
    const commit = new URL(q.request().url()).searchParams.get('commit');
    if (commit) daemon.pedidos.push(`diff ${ruta} ${commit}`);
    return q.fulfill({ json: { ruta, diff: ruta === 'src/pagos.ts' ? DIFF_PAGOS : DIFF_OTRO(ruta), truncado: false } });
  });
  await page.route(new RegExp(`${T}/archivos\\?`), (q) => {
    const dir = new URL(q.request().url()).searchParams.get('dir') ?? '';
    const entradas = dir === '' ? [{ nombre: 'docs', ruta: 'docs', dir: true, marca: '' }, { nombre: 'src', ruta: 'src', dir: true, marca: 'M' }]
      : dir === 'docs' ? [{ nombre: 'README.md', ruta: 'docs/README.md', dir: false, marca: '' }] : [];
    return q.fulfill({ json: { raiz_tipo: soloLectura ? 'repo' : 'worktree', solo_lectura: soloLectura, rama: 'feature/consultas', entradas, carpeta: '/work/acme-7' } });
  });
  await page.route(new RegExp(`${T}/archivo\\?`), (q) => {
    if (q.request().method() === 'PUT') {
      const u = new URL(q.request().url());
      daemon.escritos.push({ ruta: u.searchParams.get('ruta'), crear: u.searchParams.get('crear'), contenido: JSON.parse(q.request().postData()).contenido });
      return q.fulfill({ json: { ok: true } });
    }
    const ruta = new URL(q.request().url()).searchParams.get('ruta');
    daemon.pedidos.push(`archivo ${ruta}`);
    if (ruta === 'src/pagos.ts') {
      const contenido = Array.from({ length: 60 }, (_, i) => `// línea ${i + 1} de pagos`).join('\n');
      return q.fulfill({ json: { ruta, contenido, tam: contenido.length, binario: false, lenguaje: 'typescript', lineas_cambiadas: [], nuevo: false } });
    }
    return q.fulfill({ status: 404, json: { error: 'no existe' } });
  });
  await page.route(new RegExp(`${T}/git/commit\\?`), (q) => {
    const hash = new URL(q.request().url()).searchParams.get('hash');
    daemon.pedidos.push(`commit ${hash}`);
    if (!'4e5f6a7b8c'.startsWith(hash)) return q.fulfill({ status: 404, json: { error: 'no existe' } });
    return q.fulfill({ json: { hash: '4e5f6a7b8c', corto: '4e5f6a7', asunto: 'Consultas por póliza', autor: 'ana', fecha: hace(600), cuerpo: '',
      archivos: [{ ruta: 'src/base.ts', estado: 'M', anadidas: 1, quitadas: 0 }] } });
  });
  await page.route(/\/api\/yo$/, (q) => q.fulfill({ json: { persona: 'ana', host: 'local' } }));
  await page.route(/\/api\/terminales(\?.*)?$/, (q) => q.fulfill({ json: salida
    ? [{ id: 'acme-7', tarjeta: 'ACME-7', cmd: ['claude'], dir: '/work/acme-7', pid: 1, inicio: hace(60), clientes: 0, viva: true, codigo: 0 }] : [] }));
  await page.route(/\/api\/workspaces\/acme\/hilos(\?.*)?$/, (q) => q.fulfill({ json: [] }));
  await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => ws.send(JSON.stringify(foto)));
  await page.routeWebSocket(/\/api\/terminales\/[^/]+\/ws$/, (ws) => {
    ws.onMessage((m) => { try { const c = JSON.parse(String(m)); if (c.tipo === 'tam') daemon.tam = c; } catch { /* teclas */ } });
    if (salida) setTimeout(() => ws.send(Buffer.from(salida)), 300);
  });
  await page.goto(`${origen}/`);
  await page.locator('[aria-label="Tablero de acme"]').first().click();
  await page.locator('[data-tarjeta="ACME-7"]').dblclick();
  await page.locator('[data-segmento="terminal"]').waitFor(ESPERA);
  return { ctx, page, daemon, errores };
}

describe('Archivos y Git v2', () => {
  it('las anotaciones salen en la lista y en el gutter; la decisión pide «De acuerdo» y comentar va al agente como nota', async () => {
    const { ctx, page, daemon, errores } = await abrir();
    await page.locator('[data-segmento="git"]').click();
    const fila = page.locator('[data-fila-git="src/pagos.ts"]');
    await fila.waitFor(ESPERA);
    assert.equal(await fila.locator('[data-insignia]').innerText(), '2');
    assert.match(await fila.locator('[data-insignia]').getAttribute('title'), /pide confirmación/);
    await fila.click();
    await page.locator('[data-marca-anotacion="decision"]').waitFor(ESPERA);
    assert.equal(await page.locator('[data-marca-anotacion]').count(), 2);
    assert.match(await page.locator('[data-recorrido]').innerText(), /4/, 'decisión, dos notas y el archivo sin anotar');

    await page.locator('[data-marca-anotacion="decision"]').click();
    const pop = page.locator('[data-popover-anotacion="decision"]');
    await pop.waitFor(ESPERA);
    assert.match(await pop.innerText(), /decisión · confirmar[\s\S]*Mantengo poliza_num/);
    await pop.locator('[data-de-acuerdo]').click();
    await pop.getByText('✓ resuelta').waitFor(ESPERA);

    await page.locator('[data-marca-anotacion="nota"]').click();
    const nota = page.locator('[data-popover-anotacion="nota"]');
    await nota.locator('[data-comentar]').click();
    await nota.locator('[data-comentario]').fill('Quita el respaldo, ya no hace falta.');
    await nota.locator('[data-enviar-comentario]').click();
    await page.waitForFunction(() => !document.querySelector('[data-comentario]'));
    assert.deepEqual(daemon.notas, [
      'de acuerdo con la decisión en src/pagos.ts:43 · «Mantengo poliza_num como respaldo 30 días.»',
      'src/pagos.ts:44 · Quita el respaldo, ya no hace falta.',
    ]);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('el recorrido va con ⌥↑/⌥↓ (decisiones primero, luego notas, luego sin anotar) y «v» marca visto y pasa al siguiente', async () => {
    const { ctx, page, errores } = await abrir();
    await page.locator('[data-segmento="git"]').click();
    await page.locator('[data-fila-git="src/base.ts"]').click();
    await page.locator('[data-recorrido-k]').waitFor(ESPERA);
    assert.equal(await page.locator('[data-recorrido-k]').innerText(), '4 de 4');
    await page.keyboard.press('Alt+ArrowDown');
    await page.locator('[data-popover-anotacion="decision"]').waitFor(ESPERA);
    assert.equal(await page.locator('[data-recorrido-k]').innerText(), '1 de 4');
    // Las notas van por archivo y línea: primero la de docs/esquema.md, luego la de src/pagos.ts.
    await page.keyboard.press('Alt+ArrowDown');
    await page.getByText('Documenté las tablas nuevas.').first().waitFor(ESPERA);
    assert.equal(await page.locator('[data-recorrido-k]').innerText(), '2 de 4');
    await page.keyboard.press('Alt+ArrowDown');
    await page.getByText('Uso el JOIN con pólizas para no traer el número legado.').first().waitFor(ESPERA);
    assert.equal(await page.locator('[data-recorrido-k]').innerText(), '3 de 4');
    await page.keyboard.press('Alt+ArrowUp');
    await page.getByText('Documenté las tablas nuevas.').first().waitFor(ESPERA);
    await page.keyboard.press('Alt+ArrowDown');
    assert.equal(await page.locator('[data-fila-git="src/pagos.ts"]').getAttribute('data-visto'), null);
    await page.locator('body').click({ position: { x: 5, y: 5 } });
    await page.keyboard.press('v');
    await page.locator('[data-fila-git="src/pagos.ts"][data-visto]').waitFor(ESPERA);
    assert.equal(await page.locator('[data-recorrido-k]').innerText(), '4 de 4', '«v» pasa al siguiente archivo');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('Git agrupa por carpeta sin truncar el nombre, separa lo no publicado y el pie es Pull · Push', async () => {
    const commit = (corto, mensaje, sinPush, s) => ({ hash: corto.repeat(5), corto, mensaje, autor: 'ana', fecha: hace(s), sin_push: sinPush });
    const git = { ...GIT, commits: [commit('aaaaaaa', 'fix: local dos', true, 100), commit('bbbbbbb', 'fix: local uno', true, 200), commit('ccccccc', 'merge: main', false, 900)] };
    const { ctx, page, errores } = await abrir({ git });
    await page.locator('[data-segmento="git"]').click();
    await page.locator('[data-carpeta-git="src"]').waitFor(ESPERA);
    assert.match(await page.locator('[data-carpeta-git="src"]').innerText(), /src\s*2/);
    assert.equal((await page.locator('[data-fila-git="src/pagos.ts"]').innerText()).split('\n')[0].trim(), 'pagos.ts', 'la carpeta va en la cabecera');
    const seps = page.locator('[data-separador-commits]');
    assert.equal(await seps.count(), 2);
    assert.match(await seps.nth(0).innerText(), /↑ 2 sin publicar/);
    assert.match(await seps.nth(1).innerText(), /en origin\/feature\/consultas/);
    assert.equal(await page.getByText('sin push').count(), 0, 'sin «sin push» por fila');
    const pie = page.locator('[data-pie-git]');
    assert.deepEqual((await pie.locator('button').allInnerTexts()).map((t) => t.trim()), ['Pull', 'Push ↑2']);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('Archivos no tiene pie: el atajo de buscar vive en la lupa y en el vacío del visor', async () => {
    const { ctx, page, errores } = await abrir();
    await page.locator('[data-segmento="files"]').click();
    await page.locator('[data-ruta-arbol="docs"]').waitFor(ESPERA);
    assert.equal(await page.getByText('⇧⌘F buscar', { exact: true }).count(), 0);
    assert.match(await page.locator('button[aria-label="Buscar en el repo"]').getAttribute('title'), /⇧⌘F/);
    assert.match(await page.locator('[data-zona-editor] [data-vacio]').innerText(), /Elige un archivo del árbol\.[\s\S]*⇧⌘F/);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('soltar archivos sobre una carpeta abre «Subir N archivos → ruta»: sobrescribe en ámbar, «-2» y lo binario no se sube', async () => {
    const { ctx, page, daemon, errores } = await abrir();
    await page.locator('[data-segmento="files"]').click();
    await page.locator('[data-ruta-arbol="docs"]').waitFor(ESPERA);
    const soltar = (sel) => page.evaluate((s) => {
      const dt = new DataTransfer();
      dt.items.add(new File(['# nuevo readme\n'], 'README.md', { type: 'text/markdown' }));
      dt.items.add(new File(['hola\n'], 'notas.txt', { type: 'text/plain' }));
      dt.items.add(new File([new Uint8Array([137, 80, 78, 71, 0, 0, 1])], 'logo.png', { type: 'image/png' }));
      const el = document.querySelector(s);
      for (const t of ['dragenter', 'dragover']) el.dispatchEvent(new DragEvent(t, { dataTransfer: dt, bubbles: true, cancelable: true }));
      return new Promise((ok) => setTimeout(() => { el.dispatchEvent(new DragEvent('drop', { dataTransfer: dt, bubbles: true, cancelable: true })); ok(); }, 50));
    }, sel);
    await soltar('[data-ruta-arbol="docs"]');
    const hoja = page.locator('[data-hoja="subir"]');
    await hoja.locator('[data-subida]').waitFor(ESPERA);
    assert.match(await hoja.locator('.b-hoja__titulo').innerText(), /Subir 3 archivos → docs\//);
    assert.match(await hoja.locator('[data-archivo-subida="README.md"]').innerText(), /sobrescribe/);
    assert.match(await hoja.locator('[data-archivo-subida="notas.txt"]').innerText(), /nuevo/);
    assert.match(await hoja.locator('[data-archivo-subida="logo.png"]').innerText(), /binario[\s\S]*no se sube/);
    assert.match(await hoja.locator('.b-boton--primaria').innerText(), /Subir 2 · sobrescribir 1/);
    await hoja.locator('[data-renombrar]').click();
    assert.match(await hoja.locator('.b-boton--primaria').innerText(), /^Subir 2$/);
    await hoja.locator('.b-boton--primaria').click();
    await hoja.waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(daemon.escritos.map((e) => [e.ruta, e.crear]), [['docs/README-2.md', '1'], ['docs/notas.txt', '1']]);
    assert.equal(daemon.escritos[0].contenido, '# nuevo readme\n');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('en solo lectura (sin worktree) no se puede soltar: no hay hoja ni se escribe nada', async () => {
    const { ctx, page, daemon, errores } = await abrir({ soloLectura: true });
    await page.locator('[data-segmento="files"]').click();
    await page.locator('[data-ruta-arbol="docs"]').waitFor(ESPERA);
    const aceptado = await page.evaluate(() => {
      const dt = new DataTransfer();
      dt.items.add(new File(['x'], 'a.txt', { type: 'text/plain' }));
      const ev = new DragEvent('dragover', { dataTransfer: dt, bubbles: true, cancelable: true });
      document.querySelector('[data-ruta-arbol="docs"]').dispatchEvent(ev);
      return ev.defaultPrevented;
    });
    assert.equal(aceptado, false, 'sin preventDefault el cursor es «no permitido»');
    await page.waitForTimeout(200);
    assert.equal(await page.locator('[data-hoja="subir"]').count(), 0);
    assert.deepEqual(daemon.escritos, []);
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});

describe('Rutas y commits de la terminal de una tarjeta (V5 · V6)', () => {
  /** Pasa el ratón por la celda (col, fila) de la terminal visible y hace clic. */
  async function pinchar(page, daemon, col, fila) {
    await page.waitForFunction(() => document.querySelector('.xterm-screen')?.getBoundingClientRect().width > 0, null, ESPERA);
    for (let i = 0; i < 50 && !daemon.tam; i++) await page.waitForTimeout(50);
    // La celda se recalcula en cada intento: en una máquina lenta la terminal se reajusta (otro `tam`, otro
    // tamaño de pantalla) después del primer cálculo y el ratón quedaría sobre otra celda.
    const celda = async () => {
      const r = await page.locator('.xterm-screen').boundingBox();
      const alto = r.height / daemon.tam.rows;
      // «fuera» es otra fila: xterm solo vuelve a pedir los enlaces cuando el ratón cambia de celda, y si la
      // primera pasada llegó antes que la salida, moverse dentro de la misma celda no lo despierta nunca.
      return { x: r.x + (col + 0.5) * (r.width / daemon.tam.cols), y: r.y + (fila + 0.5) * alto, fuera: r.y + (fila + 5.5) * alto };
    };
    // Hasta que xterm marque un enlace bajo el ratón (cursor de mano): en una máquina lenta la salida y el
    // proveedor de enlaces tardan más que un tiempo fijo.
    const enEnlace = () => page.evaluate(() => !!document.querySelector('.xterm.xterm-cursor-pointer, .xterm .xterm-cursor-pointer'));
    let { x, y } = await celda();
    for (let i = 0; i < 40 && !(await enEnlace()); i++) {
      let fuera;
      ({ x, y, fuera } = await celda());
      await page.mouse.move(x, fuera);
      await page.mouse.move(x, y);
      await page.waitForTimeout(200);
    }
    assert.ok(await enEnlace(), `no hay enlace en la celda (${col}, ${fila})`);
    await page.mouse.click(x, y);
  }
  const SALIDA = ['src/pagos.ts:44:3 - error TS2304', '/work/acme-7/src/pagos.ts:12', '/etc/hosts.txt:1', 'commit 4e5f6a7 y c0ffee9'].join('\r\n');

  it('una ruta abre Archivos en esa línea (también absoluta dentro del worktree); fuera del worktree lo dice', async () => {
    const { ctx, page, daemon, errores } = await abrir({ salida: SALIDA });
    await page.waitForTimeout(600);
    await pinchar(page, daemon, 4, 0);
    await page.locator('[data-segmento="files"].tj-segmento--on').waitFor(ESPERA);
    await page.locator('.cm-content', { hasText: 'línea 44 de pagos' }).waitFor(ESPERA);
    assert.ok(daemon.pedidos.includes('archivo src/pagos.ts'));

    await page.locator('[data-segmento="terminal"]').click();
    daemon.pedidos.length = 0;
    await pinchar(page, daemon, 15, 1); // /work/acme-7/src/pagos.ts:12 → src/pagos.ts
    await page.locator('[data-segmento="files"].tj-segmento--on').waitFor(ESPERA);
    await page.locator('.cm-content', { hasText: 'línea 12 de pagos' }).waitFor(ESPERA);

    await page.locator('[data-segmento="terminal"]').click();
    await pinchar(page, daemon, 4, 2); // /etc/hosts.txt
    await page.getByText('/etc/hosts.txt está fuera de la carpeta de esta tarjeta').waitFor(ESPERA);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('un hash abre ese commit en Git; si no está en el equipo, lo dice', async () => {
    const { ctx, page, daemon, errores } = await abrir({ salida: SALIDA });
    await page.waitForTimeout(600);
    await pinchar(page, daemon, 9, 3); // 4e5f6a7
    await page.locator('[data-segmento="git"].tj-segmento--on').waitFor(ESPERA);
    for (let i = 0; i < 80 && !daemon.pedidos.includes('diff src/base.ts 4e5f6a7b8c'); i++) await page.waitForTimeout(100);
    assert.ok(daemon.pedidos.includes('commit 4e5f6a7'));
    assert.ok(daemon.pedidos.includes('diff src/base.ts 4e5f6a7b8c'), `pedidos: ${daemon.pedidos}`);

    await page.locator('[data-segmento="terminal"]').click();
    await pinchar(page, daemon, 20, 3); // c0ffee9: no existe aquí
    await page.locator('[data-segmento="git"].tj-segmento--on').waitFor(ESPERA);
    await page.getByText('Ese commit no está en este equipo').waitFor(ESPERA);
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});
