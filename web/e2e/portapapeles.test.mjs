// Prueba e2e del portapapeles de las terminales en un Chromium real:
//   node --test e2e/portapapeles.test.mjs   (o npm run test:e2e)
// Compila e2e/pagina.tsx (que monta el Xterm.tsx real con un WebSocket falso) con Vite,
// la sirve en 127.0.0.1 (contexto seguro) y en inseguro.test (contexto NO seguro, como al
// entrar por la IP de la red) y la maneja con playwright-core.
// El Chromium se busca en AMNESIA_CHROMIUM, en PLAYWRIGHT_BROWSERS_PATH o en
// ~/.cache/ms-playwright (el más nuevo); si no hay ninguno, se usa el de playwright-core.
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

const aqui = dirname(fileURLToPath(import.meta.url));
let dist, servidor, navegador, origen, origenInseguro;

before(async () => {
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-'));
  await build({ root: aqui, logLevel: 'warn', configFile: false, plugins: [solid()], build: { outDir: dist, emptyOutDir: true, target: 'es2022' } });
  const srv = await servirDirectorio(dist);
  servidor = srv.servidor;
  origen = srv.origen;
  const puerto = servidor.address().port;
  origenInseguro = `http://inseguro.test:${puerto}`;
  navegador = await chromium.launch({
    executablePath: buscarChromium(),
    headless: true,
    args: ['--no-sandbox', '--host-resolver-rules=MAP inseguro.test 127.0.0.1'],
  });
});

after(async () => {
  await navegador?.close();
  await new Promise((ok) => (servidor ? servidor.close(ok) : ok()));
  if (dist) rmSync(dist, { recursive: true, force: true });
});

/**
 * Abre la página. `permisos` concede el portapapeles al contexto; `inseguro` entra por un
 * origen que no es contexto seguro; `init` es un script que corre antes que la página.
 */
async function abrir(query = '', { permisos = true, inseguro = false, init } = {}) {
  const base = inseguro ? origenInseguro : origen;
  const ctx = await navegador.newContext({ viewport: { width: 800, height: 400 } });
  if (permisos && !inseguro) await ctx.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: base });
  if (init) await ctx.addInitScript(init);
  const page = await ctx.newPage();
  await page.goto(`${base}/${query}`);
  await page.waitForFunction(() => window.__t);
  assert.equal(await page.evaluate(() => isSecureContext), !inseguro, 'el contexto no es el que la prueba pide');
  return { ctx, page };
}
const imprimir = (page, d) => page.evaluate((x) => window.__t.imprimir(x), d);
const salida = (page) => page.evaluate(() => window.__t.registro.salida);
const leerPortapapeles = (page) => page.evaluate(() => navigator.clipboard.readText());
const centinela = (page, t = 'centinela') => page.evaluate((x) => navigator.clipboard.writeText(x), t);
const aviso = (page) => page.locator('[role=status]');
const osc52 = (pc, pd) => `\x1b]52;${pc};${pd}\x07`;
const b64 = (t) => Buffer.from(t, 'utf8').toString('base64');
const pausa = (ms) => new Promise((ok) => setTimeout(ok, ms));
const enfocada = (page) => page.evaluate(() => document.activeElement?.className ?? document.activeElement?.tagName);

describe('OSC 52', () => {
  it('control: un xterm sin el manejador NO deja el texto en el portapapeles (la causa del bug)', async () => {
    const { ctx, page } = await abrir('?sin=1');
    await centinela(page);
    await imprimir(page, osc52('c', b64('copiado por Claude')));
    await pausa(300);
    assert.equal(await leerPortapapeles(page), 'centinela');
    await ctx.close();
  });

  it('escritura: llega al portapapeles decodificada como UTF-8', async () => {
    const { ctx, page } = await abrir();
    const texto = 'línea uno\n\tcon ñ, acentos y emoji 🚀 日本語';
    await imprimir(page, osc52('c', b64(texto)));
    await page.waitForFunction((t) => navigator.clipboard.readText().then((x) => x === t), texto);
    assert.equal(await leerPortapapeles(page), texto);
    assert.equal(await aviso(page).count(), 0);
    await ctx.close();
  });

  it('escritura con selección vacía (Pc vacío) y con terminador ST también copia', async () => {
    const { ctx, page } = await abrir();
    await imprimir(page, `\x1b]52;;${b64('sin selección')}\x1b\\`);
    await page.waitForFunction(() => navigator.clipboard.readText().then((x) => x === 'sin selección'));
    await ctx.close();
  });

  it('lectura («?»): no devuelve nada a la aplicación ni toca el portapapeles', async () => {
    const { ctx, page } = await abrir();
    await centinela(page, 'secreto del usuario');
    await imprimir(page, osc52('c', '?') + osc52('', '?') + osc52('p', '?'));
    await pausa(300);
    assert.deepEqual(await salida(page), [], 'la terminal no debe contestar nada');
    assert.equal(await leerPortapapeles(page), 'secreto del usuario');
    await ctx.close();
  });

  it('carga inválida o vacía se ignora sin error ni cambios', async () => {
    const { ctx, page } = await abrir();
    await centinela(page);
    await imprimir(page,
      osc52('c', '***no-es-base64***') + osc52('c', '') + osc52('z', b64('destino raro')) + '\x1b]52;sinpuntoycoma\x07');
    await pausa(300);
    assert.equal(await leerPortapapeles(page), 'centinela');
    assert.deepEqual(await salida(page), []);
    await ctx.close();
  });

  it('tope de 1 MB decodificado: lo que pasa se copia y lo que excede se rechaza con aviso', async () => {
    const { ctx, page } = await abrir();
    const justo = 'a'.repeat(1024 * 1024);
    await imprimir(page, osc52('c', b64(justo)));
    await page.waitForFunction(() => navigator.clipboard.readText().then((x) => x.length === 1024 * 1024));
    await centinela(page);
    await imprimir(page, osc52('c', b64(justo + 'b')));
    await pausa(300);
    assert.equal(await leerPortapapeles(page), 'centinela');
    assert.equal(await aviso(page).count(), 1);
    const texto = await aviso(page).innerText();
    assert.match(texto, /tope/);
    assert.match(texto, /1048577 bytes/, 'el aviso da los bytes exactos para no contradecirse cerca del tope');
    await ctx.close();
  });
});

describe('el navegador no deja escribir', () => {
  const sinPermiso = () => {
    // Permiso denegado en contexto seguro: writeText rechaza y el camino viejo también falla.
    navigator.clipboard.writeText = () => Promise.reject(new DOMException('denegado', 'NotAllowedError'));
    document.execCommand = () => false;
  };

  it('permiso denegado: la UI avisa, se puede cerrar con el teclado y la terminal conserva el foco', async () => {
    const { ctx, page } = await abrir('', { init: sinPermiso });
    await imprimir(page, osc52('c', b64('hola')));
    await aviso(page).waitFor();
    assert.match(await aviso(page).innerText(), /portapapeles/);
    assert.equal(await enfocada(page), 'xterm-helper-textarea');
    // El botón es alcanzable con Tab y se cierra con Enter.
    const cerrar = page.locator('[data-cerrar-aviso]');
    await cerrar.focus();
    await page.keyboard.press('Enter');
    assert.equal(await aviso(page).count(), 0);
    await ctx.close();
  });

  it('contexto no seguro (entrando por la IP de la red): sigue la terminal con el foco y se avisa si execCommand falla', async () => {
    const { ctx, page } = await abrir('', {
      inseguro: true,
      init: () => { document.execCommand = () => false; },
    });
    assert.equal(await page.evaluate(() => navigator.clipboard), undefined, 'en contexto no seguro no hay navigator.clipboard');
    await page.evaluate(() => document.querySelector('.xterm-helper-textarea')); // la terminal ya está montada
    await imprimir(page, osc52('c', b64('hola')));
    await aviso(page).waitFor();
    assert.match(await aviso(page).innerText(), /portapapeles/);
    assert.equal(await enfocada(page), 'xterm-helper-textarea', 'copiar con la textarea temporal no debe quitarle el foco a la terminal');
    await page.keyboard.type('x');
    assert.deepEqual(await salida(page), ['x'], 'el teclado tiene que seguir llegando a la aplicación');
    await ctx.close();
  });

  it('contexto no seguro con execCommand que funciona: copia por el camino viejo y la terminal no pierde el teclado', async () => {
    const { ctx, page } = await abrir('', {
      inseguro: true,
      init: () => {
        window.__copiado = [];
        document.execCommand = (c) => {
          if (c !== 'copy') return false;
          window.__copiado.push(document.activeElement.value);
          return true;
        };
      },
    });
    await imprimir(page, osc52('c', b64('por la IP de la red')));
    await page.waitForFunction(() => window.__copiado.length === 1);
    assert.deepEqual(await page.evaluate(() => window.__copiado), ['por la IP de la red']);
    assert.equal(await aviso(page).count(), 0);
    assert.equal(await enfocada(page), 'xterm-helper-textarea');
    await page.keyboard.type('x');
    assert.deepEqual(await salida(page), ['x']);
    await ctx.close();
  });
});

describe('selección manual con el ratón capturado por la aplicación', () => {
  /** Activa el seguimiento de ratón (como Claude Code o vim), pinta una línea y devuelve la geometría de las celdas. */
  async function prepararRaton(page) {
    await imprimir(page, '\x1b[?1000h\x1b[?1002h\x1b[?1006hhola mundo desde la terminal');
    await page.locator('.xterm-helper-textarea').focus();
    const { cols, rows } = JSON.parse((await page.evaluate(() => window.__t.registro.control)).at(-1));
    const caja = await page.locator('.xterm-screen').boundingBox();
    const w = caja.width / cols, h = caja.height / rows;
    return { x: (c) => caja.x + w * c + w / 2, y: caja.y + h / 2 };
  }
  const arrastrar = async (page, { x, y }, desde, hasta) => {
    await page.mouse.move(x(desde), y);
    await page.mouse.down();
    await page.mouse.move(x((desde + hasta) / 2), y, { steps: 3 });
    await page.mouse.move(x(hasta), y, { steps: 3 });
    await page.mouse.up();
  };

  it('control: arrastrar sin Shift lo recibe la aplicación y no copia nada', async () => {
    const { ctx, page } = await abrir();
    const g = await prepararRaton(page);
    await centinela(page);
    await arrastrar(page, g, 0, 9);
    await page.keyboard.press('Control+c');
    await pausa(200);
    assert.ok((await salida(page)).some((d) => d.startsWith('\x1b[<')), 'la aplicación debe recibir el ratón');
    assert.equal(await leerPortapapeles(page), 'centinela', 'sin selección, Ctrl+C manda la interrupción y no copia');
    assert.ok((await salida(page)).includes('\x03'));
    await ctx.close();
  });

  for (const [nombre, combo] of [['Ctrl+C', 'Control+c'], ['Ctrl+Shift+C', 'Control+Shift+c']]) {
    it(`Shift+arrastrar selecciona con xterm y ${nombre} copia esa selección`, async () => {
      const { ctx, page } = await abrir();
      const g = await prepararRaton(page);
      await page.evaluate(() => window.__t.registro.salida.splice(0));
      await centinela(page);
      await page.keyboard.down('Shift');
      await arrastrar(page, g, 0, 3.6); // hasta justo pasado el límite de la celda 3: xterm incluye la celda
      await page.keyboard.up('Shift');
      assert.deepEqual(await salida(page), [], 'la aplicación no debe recibir ese arrastre');
      await page.keyboard.press(combo);
      await page.waitForFunction(() => navigator.clipboard.readText().then((x) => x === 'hola'));
      assert.deepEqual(await salida(page), [], 'Ctrl+C con selección no manda la interrupción');
      await ctx.close();
    });
  }

  it('el title de la terminal explica Shift+arrastrar y Ctrl+C / Ctrl+Shift+C', async () => {
    const { ctx, page } = await abrir();
    const t = await page.locator('[title*="Shift"]').first().getAttribute('title');
    assert.match(t, /Shift/);
    assert.match(t, /Ctrl\+Shift\+C/);
    await ctx.close();
  });
});

describe('pegar', () => {
  // PNG de 1×1 px: lo que deja en el portapapeles un recorte de pantalla, en pequeño.
  const PNG = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';
  const RUTA = '/home/ana/.amnesia/run/pegados/imagen-20261104-101010-abcd.png';

  /** Deja una imagen sola (sin texto) en el portapapeles del navegador. */
  const imagenAlPortapapeles = (page) => page.evaluate(async (b64) => {
    const bin = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
    await navigator.clipboard.write([new ClipboardItem({ 'image/png': new Blob([bin], { type: 'image/png' }) })]);
  }, PNG);
  const textoAlPortapapeles = (page, t) => page.evaluate((x) => navigator.clipboard.writeText(x), t);

  /** Simula el endpoint del daemon y anota qué recibió. */
  async function daemonFalso(page) {
    const subidas = [];
    await page.route('**/api/terminales/*/imagen', async (route) => {
      const req = route.request();
      subidas.push({ url: req.url(), tipo: req.headers()['content-type'], bytes: (await req.postDataBuffer())?.length ?? 0 });
      await route.fulfill({ status: 201, contentType: 'application/json', body: JSON.stringify({ ruta: RUTA }) });
    });
    return subidas;
  }
  const textoEnviado = async (page) => (await salida(page)).join('');
  const enfocar = (page) => page.locator('.xterm-helper-textarea').focus();

  it('control: un xterm sin el arreglo convierte Ctrl+V en ^V y no pega (la causa del bug)', async () => {
    const { ctx, page } = await abrir('?sin=1');
    await textoAlPortapapeles(page, 'texto pegado');
    await page.locator('.xterm-helper-textarea').focus();
    await page.keyboard.press('Control+v');
    await pausa(200);
    const s = await textoEnviado(page);
    assert.ok(s.includes('\x16'), 'xterm manda ^V');
    assert.ok(!s.includes('texto pegado'), 'y el texto no llega');
    await ctx.close();
  });

  it('Ctrl+V pega el texto del portapapeles', async () => {
    const { ctx, page } = await abrir();
    await imprimir(page, '$ ');
    await enfocar(page);
    await textoAlPortapapeles(page, 'texto pegado');
    await page.keyboard.press('Control+v');
    await page.waitForFunction(() => window.__t.registro.salida.join('').includes('texto pegado'));
    assert.ok(!(await textoEnviado(page)).includes('\x16'), 'no debe mandar ^V');
    await ctx.close();
  });

  it('Ctrl+V con una imagen: la sube al daemon y pega su ruta', async () => {
    const { ctx, page } = await abrir();
    const subidas = await daemonFalso(page);
    await imprimir(page, '$ ');
    await enfocar(page);
    await imagenAlPortapapeles(page);
    await page.keyboard.press('Control+v');
    await page.waitForFunction((r) => window.__t.registro.salida.join('').includes(r), RUTA);
    assert.equal(subidas.length, 1);
    assert.match(subidas[0].url, /\/api\/terminales\/e2e\/imagen$/);
    assert.equal(subidas[0].tipo, 'image/png');
    assert.ok(subidas[0].bytes > 0);
    await ctx.close();
  });

  it('clic derecho sin selección pega una imagen (y también texto)', async () => {
    const { ctx, page } = await abrir();
    const subidas = await daemonFalso(page);
    await imprimir(page, '$ ');
    await enfocar(page);
    await imagenAlPortapapeles(page);
    await page.locator('.xterm-screen').click({ button: 'right' });
    await page.waitForFunction((r) => window.__t.registro.salida.join('').includes(r), RUTA);
    assert.equal(subidas.length, 1);
    await textoAlPortapapeles(page, 'otro texto');
    await page.locator('.xterm-screen').click({ button: 'right' });
    await page.waitForFunction(() => window.__t.registro.salida.join('').includes('otro texto'));
    await ctx.close();
  });

  it('si el daemon rechaza la imagen, avisa y no pega nada', async () => {
    const { ctx, page } = await abrir();
    await page.route('**/api/terminales/*/imagen', (route) =>
      route.fulfill({ status: 413, contentType: 'application/json', body: JSON.stringify({ error: 'la imagen pasa de 20 MB' }) }));
    await imprimir(page, '$ ');
    await enfocar(page);
    await imagenAlPortapapeles(page);
    await page.keyboard.press('Control+v');
    await page.getByText('No se pudo pegar la imagen: la imagen pasa de 20 MB').waitFor();
    assert.ok(!(await textoEnviado(page)).includes('/pegados/'));
    await ctx.close();
  });
});
