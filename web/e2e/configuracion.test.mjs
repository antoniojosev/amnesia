// Prueba e2e de Configuración v2 (P8 · H29) con un Chromium real y la aplicación REAL compilada, sin daemon:
// un solo índice agrupado (Host · Workspace · Integraciones · Cuenta) en vez de pestañas; cada ajuste dice su defecto; lo que el daemon ya guarda
// (memoria, memoria compartida) se guarda al momento y las reglas «siempre» se enlazan a Permisos; la plantilla de rama tiene vista
// previa con la última tarjeta; «Ver en config.yaml» enseña la ruta y las claves; la paleta salta a una
// sección.
//   node --test e2e/configuracion.test.mjs   (o npm run test:e2e)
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
  dist = mkdtempSync(join(tmpdir(), 'amnesia-e2e-configuracion-'));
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
/** Va a un grupo del índice (Host, Workspace…) eligiendo su primera sección. */
const grupo = (page, g) => page.locator(`[data-config-de="${g}"]`).first().click();
const tarjeta = (id, titulo, s) => ({ id, titulo, estado: 'en-curso', bloqueada: false, tipo: 'trabajo', actualizada: hace(s), spec_version: 1, casillas_pendientes: 0, repo: 'web' });

async function abrir({ conApi = false } = {}) {
  const ctx = await navegador.newContext({ viewport: { width: 1500, height: 950 } });
  const page = await ctx.newPage();
  const errores = [];
  page.on('pageerror', (e) => errores.push(String(e)));
  const daemon = {
    memoria: { por_mensaje: 'conservador', paquete_chars: 10000, commits: 'invisible' }, puts: [], contexto: [], borradas: [],
    integ: [], logins: [],
    github: { instalado: true, version: '2.108.0', cuentas: [], config_dir: '/home/ana/.config/gh-acme', pierde: ['la pestaña PR de tarjetas e hilos', 'crear y fusionar el PR'] },
  };
  const foto = {
    generada: hace(0),
    hosts: [{
      host: 'local', url: origen, propio: true, estado: 'despierto', version: 'test',
      tableros: [{ id: 'acme', nombre: 'Acme', prefijo: 'ACME', cursor: 9, tarjetas: [tarjeta('ACME-3', 'Viejo asunto', 9000), tarjeta('ACME-9', 'Actualización de consultas en la app', 60)] }],
      sesiones: [],
      workspaces: [{
        nombre: 'acme', host: 'local', raiz: '/work/acme', repos: ['web', 'api'], contexto: ['docs'], tablero: 'acme', prefijo: 'ACME', identidad_propia: true,
        avisos: { api: 'sin-commits' }, carpeta_contexto: '/work/acme/contexto', memoria_compartida: false,
      }],
    }],
    resumen: [{ host: 'local', propio: true, estado: 'despierto' }],
  };
  const permisosWS = { tipo: 'estado', pendientes: [], reglas: [{ id: 'r1', sesion: 's1', terminal: 't3', workspace: 'acme', herramienta: 'Bash(pnpm test*)', desde: hace(600) }], espera_s: 60, destructivos: { acme: ['rm -rf', 'DROP'] } };
  await page.route(/\/api\//, (q) => q.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no existe"}' }));
  await page.route(/\/api\/tableros\/acme$/, (q) => q.fulfill({ json: { id: 'acme', prefijo: 'ACME', nombre: 'Acme', personas: [], cursor: 9, columnas: [{ id: 'en-curso', nombre: 'En curso', rol: 'en-curso' }] } }));
  await page.route(/\/api\/yo$/, (q) => q.fulfill({ json: { persona: 'ana', host: 'local' } }));
  await page.route(/\/api\/terminales(\?.*)?$/, (q) => {
    if (q.request().method() !== 'POST') return q.fulfill({ json: [] });
    daemon.logins.push(q.request().postDataJSON());
    return q.fulfill({ status: 201, json: { id: 'sh-9', cmd: ['/bin/zsh'], dir: '/home/ana', pid: 9, inicio: hace(0), clientes: 0, viva: true, codigo: 0 } });
  });
  await page.route(/\/api\/terminales\/perfiles$/, (q) => q.fulfill({ json: { asistente: true, shells: [{ nombre: 'zsh', ruta: '/bin/zsh', defecto: true }, { nombre: 'bash', ruta: '/bin/bash', defecto: false }] } }));
  await page.route(/\/api\/hosts$/, (q) => q.fulfill({ json: [{ host: 'local', propio: true, estado: 'despierto', version: 'v1' }, { host: 'empresa', propio: false, estado: 'dormido', version: 'v0' }] }));
  await page.route(/\/api\/integraciones(\?.*)?$/, (q) => {
    const u = new URL(q.request().url());
    daemon.integ.push(u.search);
    const conSesion = daemon.github.cuentas.some((c) => c.valida);
    return q.fulfill({ json: { plataforma: 'linux', detectado: hace(5), workspace: u.searchParams.get('workspace') ?? '',
      integraciones: { kip: { disponible: false, motivo: 'kip no está en el PATH' }, caddy: { disponible: true },
        github: conSesion ? { disponible: true } : { disponible: false, motivo: 'gh no tiene sesión: falta «gh auth login»' } },
      github: daemon.github } });
  });
  await page.route(/\/api\/workspaces\/acme\/hilos(\?.*)?$/, (q) => q.fulfill({ json: [] }));
  await page.route(/\/api\/workspaces\/acme\/memoria\/config$/, (q) => {
    if (q.request().method() === 'PUT') {
      const c = JSON.parse(q.request().postData());
      daemon.puts.push(c);
      daemon.memoria = { ...daemon.memoria, ...c };
    }
    return q.fulfill({ json: daemon.memoria });
  });
  await page.route(/\/api\/workspaces\/acme\/contexto$/, (q) => { daemon.contexto.push(JSON.parse(q.request().postData())); return q.fulfill({ json: {} }); });
  await page.route(/\/api\/permisos\/reglas\/[^/]+$/, (q) => { daemon.borradas.push(new URL(q.request().url()).pathname.split('/').at(-1)); return q.fulfill({ json: { ok: true } }); });
  if (conApi) {
    // GET/PATCH de ajustes: el daemon guarda en el archivo y dice qué espera a reiniciar.
    const DEF_HOST = [{ clave: 'person', tipo: 'texto', reinicio: true }, { clave: 'log.level', tipo: 'texto', opciones: ['debug', 'info', 'warn', 'error'], reinicio: true },
      { clave: 'allow_network', tipo: 'bool', solo_local: true, reinicio: true }, { clave: 'sensor.length_s', tipo: 'entero', min: 0, max: 86400, reinicio: true },
      { clave: 'permissions.wait_s', tipo: 'entero', min: -1, max: 600, reinicio: true }];
    const DEF_WS = [{ clave: 'worktrees.branch', tipo: 'texto' }, { clave: 'model', tipo: 'texto' }, { clave: 'closing.blocking', tipo: 'bool' }, { clave: 'permissions.destructive', tipo: 'lista' }, { clave: 'cleanup.destroy_days', tipo: 'entero', min: -1, max: 3650 }];
    daemon.host = { person: 'ana' }; daemon.ws = { 'worktrees.branch': '{tipo}/{slug}', 'permissions.destructive': ['rm -rf', 'DROP'] }; daemon.patches = [];
    const enUso = { person: 'ana', 'log.level': 'info', allow_network: false, 'sensor.length_s': 0, 'permissions.wait_s': 0 };
    const vistaHost = () => ({ archivo: '/h/.amnesia/config.yaml', ajustes: DEF_HOST, valores: daemon.host, en_uso: enUso, pendientes: Object.keys(daemon.host).filter((k) => daemon.host[k] !== enUso[k]) });
    const aplicar = (obj, cambios) => { for (const [k, v] of Object.entries(cambios)) { if (v === null) delete obj[k]; else obj[k] = v; } };
    await page.route(/\/api\/config$/, (q) => {
      if (q.request().method() === 'PATCH') {
        const { cambios } = q.request().postDataJSON();
        daemon.patches.push({ archivo: 'host', cambios });
        if ('allow_network' in cambios) return q.fulfill({ status: 403, json: { error: 'este ajuste solo se cambia desde este equipo: allow_network' } });
        aplicar(daemon.host, cambios);
      }
      return q.fulfill({ json: vistaHost() });
    });
    // Reinicio (V7): el daemon vuelve con otro `inicio` y lo guardado pasa a estar en uso.
    daemon.reinicios = 0; daemon.inicio = 'arranque-1';
    await page.route(/\/healthz$/, (q) => q.fulfill({ json: { ok: true, inicio: daemon.inicio } }));
    await page.route(/\/api\/daemon\/reiniciar$/, (q) => {
      daemon.reinicios++; daemon.inicio = `arranque-${daemon.reinicios + 1}`; Object.assign(enUso, daemon.host);
      return q.fulfill({ status: 202, json: { ok: true } });
    });
    await page.route(/\/api\/workspaces\/acme\/config$/, (q) => {
      if (q.request().method() === 'PATCH') { const { cambios } = q.request().postDataJSON(); daemon.patches.push({ archivo: 'ws', cambios }); aplicar(daemon.ws, cambios); }
      return q.fulfill({ json: { archivo: '/h/.amnesia/workspaces/acme.yaml', ajustes: DEF_WS, valores: daemon.ws } });
    });
  }
  await page.routeWebSocket(/\/api\/permisos\/ws$/, (ws) => ws.send(JSON.stringify(permisosWS)));
  await page.routeWebSocket(/\/api\/foto\/ws$/, (ws) => ws.send(JSON.stringify(foto)));
  await page.goto(`${origen}/`);
  await page.locator('[aria-label="Tablero de acme"]').first().click();
  await page.keyboard.press('Control+,');
  await page.locator('[data-vista-config]').waitFor(ESPERA);
  return { ctx, page, daemon, errores };
}

describe('Configuración v2', () => {
  it('con la API del daemon cada ajuste se guarda al momento; los del host esperan a reiniciar', async () => {
    const { ctx, page, daemon, errores } = await abrir({ conApi: true });
    await grupo(page, 'workspace');
    const esperar = async (f, msg) => { for (let i = 0; i < 60; i++) { if (await f()) return; await page.waitForTimeout(100); } assert.fail(msg); };
    // Plantilla de rama: Guardar ya no está en gris y escribe el yaml del workspace.
    await page.locator('[data-plantilla-rama]').fill('{tipo}/{id}');
    await page.locator('[data-guardar-plantilla]').click();
    await esperar(() => daemon.patches.length === 1, 'guarda la plantilla');
    assert.deepEqual(daemon.patches[0], { archivo: 'ws', cambios: { 'worktrees.branch': '{tipo}/{id}' } });
    // Una pieza que no existe no se manda.
    await page.locator('[data-plantilla-rama]').fill('{nada}');
    assert.equal(await page.locator('[data-guardar-plantilla]').getAttribute('aria-disabled'), 'true');
    // Modelo (texto) con ↵, cierre bloqueante (interruptor) y destructivos (lista).
    const modelo = page.locator('[data-editor-ajuste="model"] input');
    await modelo.fill('sonnet');
    await modelo.press('Enter');
    await esperar(() => daemon.ws.model === 'sonnet', 'guarda el modelo');
    await page.locator('[data-editor-ajuste="closing.blocking"] [role="switch"]').click();
    await esperar(() => daemon.ws['closing.blocking'] === true, 'guarda closing.blocking');
    const nuevo = page.locator('[data-editor-ajuste="permissions.destructive"] input');
    await nuevo.fill('git clean -fdx');
    await nuevo.press('Enter');
    await esperar(() => daemon.ws['permissions.destructive']?.length === 3, 'añade un patrón');
    await page.getByRole('button', { name: 'Quitar DROP' }).click();
    await esperar(() => daemon.ws['permissions.destructive']?.join() === 'rm -rf,git clean -fdx', 'quita un patrón');
    // Volver al defecto manda null.
    await page.locator('[data-editor-ajuste="model"] [data-volver-defecto]').click();
    await esperar(() => !('model' in daemon.ws), 'vuelve al defecto');
    // Plazo del hook: es del host, queda pendiente de reiniciar.
    await page.locator('[data-segmentado="plazo"]').getByRole('radio', { name: '2 min' }).click();
    await esperar(() => daemon.host['permissions.wait_s'] === 120, 'guarda el plazo en config.yaml');
    // Host: nivel de log y aviso de reinicio; lo de red, rechazado desde la red con su motivo.
    await grupo(page, 'host');
    await page.locator('[data-segmentado="log.level"]').getByRole('radio', { name: 'debug' }).click();
    await esperar(async () => /2 ajustes esperan a que reinicies el daemon/.test(await page.locator('[data-pendientes-reinicio]').innerText().catch(() => '')), 'aviso de reinicio con los dos');
    assert.equal(daemon.host['log.level'], 'debug');
    assert.match(await page.locator('[data-editor-ajuste="log.level"]').innerText(), /se aplica al reiniciar el daemon/);
    await page.locator('[data-editor-ajuste="allow_network"] [role="switch"]').click();
    await page.locator('[data-editor-ajuste="allow_network"] [role="alert"]').waitFor(ESPERA);
    assert.match(await page.locator('[data-editor-ajuste="allow_network"]').innerText(), /solo se cambia desde este equipo/);
    assert.equal(daemon.host.allow_network, undefined);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('«Reiniciar ahora» (V7): pregunta antes, reinicia el daemon, espera a que vuelva y recarga sin pendientes', async () => {
    const { ctx, page, daemon, errores } = await abrir({ conApi: true });
    const esperar = async (f, msg) => { for (let i = 0; i < 60; i++) { if (await f()) return; await page.waitForTimeout(100); } assert.fail(msg); };
    // En Workspace, el plazo (de config.yaml) lleva su propio botón.
    await grupo(page, 'workspace');
    await page.locator('[data-segmentado="plazo"]').getByRole('radio', { name: '2 min' }).click();
    await page.locator('[data-pendiente-reinicio] [data-reiniciar-ahora]').waitFor(ESPERA);
    // En Host, el botón va en el aviso de arriba, no repetido en cada fila.
    await grupo(page, 'host');
    await page.locator('[data-segmentado="log.level"]').getByRole('radio', { name: 'debug' }).click();
    const boton = page.locator('[data-pendientes-reinicio] [data-reiniciar-ahora]');
    await boton.waitFor(ESPERA);
    await esperar(async () => /2 ajustes esperan/.test(await page.locator('[data-pendientes-reinicio]').innerText()), 'aviso con los dos');
    assert.equal(await page.locator('[data-editor-ajuste="log.level"] [data-reiniciar-ahora]').count(), 0);
    // Cancelar no reinicia.
    const dialogos = [];
    page.once('dialog', (d) => { dialogos.push(d.message()); void d.dismiss(); });
    await boton.click();
    await esperar(() => dialogos.length === 1, 'pregunta antes');
    assert.match(dialogos[0], /Se reiniciará este daemon: las terminales y sesiones de agente vivas en ese host se cortan/);
    assert.equal(daemon.reinicios, 0);
    // Aceptar: reinicia, espera a /healthz con otro inicio y recarga la página.
    page.once('dialog', (d) => void d.accept());
    const recarga = page.waitForEvent('load', ESPERA);
    await boton.click();
    await recarga;
    assert.equal(daemon.reinicios, 1);
    await page.locator('[aria-label="Tablero de acme"]').first().click();
    await page.keyboard.press('Control+,');
    await page.locator('[data-vista-config]').waitFor(ESPERA);
    await grupo(page, 'host');
    await page.locator('[data-editor-ajuste="log.level"]').waitFor(ESPERA);
    assert.equal(await page.locator('[data-pendientes-reinicio]').count(), 0, 'sin ajustes pendientes tras reiniciar');
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('Workspace: índice de secciones, cada ajuste con su defecto y la plantilla de rama con vista previa', async () => {
    const { ctx, page, errores } = await abrir();
    assert.equal(await page.locator('[data-config-pestana="workspace"]').count(), 1, 'abre en Workspace');
    assert.equal(await page.locator('[data-config-de="workspace"]').count(), 10);
    // Un nivel: no hay pestañas; el índice agrupa los cuatro grupos y no hay leyenda del punto verde.
    assert.equal(await page.locator('[data-vista-config] [role="tablist"]').count(), 0);
    assert.deepEqual(await page.locator('[data-config-grupo]').evaluateAll((xs) => xs.map((x) => x.dataset.configGrupo)), ['host', 'workspace', 'entornos', 'integraciones', 'cuenta']);
    assert.doesNotMatch(await page.locator('[data-vista-config]').innerText(), /lo marcado con ● se guarda al momento ·/);
    // Repos con su papel y el aviso (los de Configuración; la Lateral también usa data-repo, con .l-repo).
    assert.match(await page.locator('[data-repo="api"]:not(.l-repo)').innerText(), /sin commits[\s\S]*trabajo/);
    assert.match(await page.locator('[data-repo="docs"]:not(.l-repo)').innerText(), /contexto/);
    // Cada ajuste de archivo dice su defecto y su clave.
    for (const fila of await page.locator('[data-ajuste]').all()) assert.match(await fila.locator('[data-defecto]').innerText(), /^por defecto: /);
    // Plantilla: la vista previa usa la última tarjeta y avisa de piezas que no existen; guardar no se puede aún.
    await page.locator('[data-config-indice="ramas"]').click();
    assert.match(await page.locator('[data-vista-previa]').innerText(), /ACME-9: feature\/acme-9-actualizacion-de-consultas-en-la-app/);
    await page.locator('[data-plantilla-rama]').fill('ana/{id}-{nada}');
    assert.match(await page.locator('[data-vista-previa]').innerText(), /\{nada\} no es una pieza/);
    await page.locator('[data-plantilla-rama]').fill('ana/{id}');
    assert.match(await page.locator('[data-vista-previa]').innerText(), /ana\/acme-9/);
    assert.equal(await page.locator('[data-ajuste="worktrees.branch"] [data-no-disponible]').count(), 1);
    // Terminales: shell y agente detectados.
    assert.match(await page.locator('[data-ajuste="shell"]').innerText(), /zsh · detectada/);
    assert.match(await page.locator('[data-agentes]').innerText(), /claude/);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('GitHub (V4): dice si gh tiene sesión con la configuración del workspace, abre «gh auth login» y qué se pierde sin él', async () => {
    const { ctx, page, daemon, errores } = await abrir();
    await grupo(page, 'integraciones');
    const gh = page.locator('[data-github]');
    await gh.waitFor(ESPERA);
    assert.equal(await gh.getAttribute('data-github'), 'sin sesión');
    assert.match(await gh.innerText(), /gh 2\.108\.0[\s\S]*\/home\/ana\/\.config\/gh-acme \(la del workspace\)/);
    assert.match(await page.locator('[data-github-paso]').innerText(), /GH_CONFIG_DIR=\/home\/ana\/\.config\/gh-acme gh auth login/);
    assert.match(await page.locator('[data-github-pierde]').innerText(), /la pestaña PR de tarjetas e hilos/);
    assert.ok(daemon.integ.some((q) => q.includes('workspace=acme')), `consultas: ${daemon.integ}`);
    assert.match(await page.locator('[data-integracion="github"]').first().innerText(), /GitHub/);

    await page.locator('button[data-github-login]').click();
    for (let i = 0; i < 40 && !daemon.logins.length; i++) await page.waitForTimeout(50);
    assert.deepEqual(daemon.logins, [{ gh_login: true, workspace: 'acme' }]);

    // Tras iniciar sesión, «Probar de nuevo» refresca y enseña la cuenta.
    daemon.github = { ...daemon.github, cuentas: [{ host: 'github.com', login: 'olgar', activa: true, valida: true, protocolo: 'ssh', scopes: ['repo', 'read:org'] }] };
    await gh.getByRole('button', { name: 'Probar de nuevo' }).click();
    await page.waitForFunction(() => document.querySelector('[data-github]')?.getAttribute('data-github') === 'conectada', null, ESPERA);
    assert.ok(daemon.integ.some((q) => q.includes('refrescar=1')));
    assert.match(await page.locator('[data-cuenta-github="olgar"]').innerText(), /olgar @ github\.com[\s\S]*git por ssh[\s\S]*repo · read:org/);
    assert.equal(await page.locator('[data-github-pierde]').count(), 0);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('se guarda al momento lo que el daemon sabe guardar (memoria, memoria compartida); las reglas, en Permisos', async () => {
    const { ctx, page, daemon, errores } = await abrir();
    await page.locator('[data-config-indice="memoria"]').click();
    await page.locator('[data-segmentado="por-mensaje"] [role="radio"]', { hasText: 'amplio' }).click();
    await page.locator('[data-guardado="guardado"]').first().waitFor(ESPERA);
    assert.deepEqual(daemon.puts, [{ por_mensaje: 'amplio' }]);
    assert.equal(await page.locator('[data-segmentado="por-mensaje"] [aria-checked="true"]').innerText(), 'amplio');
    // Paquete: fuera de rango no se guarda; con Enter, sí.
    await page.locator('[data-paquete]').fill('50');
    assert.match(await page.locator('[data-ajuste="memory.package_chars"]').innerText(), /entre 1\.000 y 200\.000/);
    await page.locator('[data-paquete]').press('Enter');
    assert.equal(daemon.puts.length, 1);
    await page.locator('[data-paquete]').fill('20000');
    await page.locator('[data-paquete]').press('Enter');
    await page.waitForFunction(() => document.querySelector('[data-paquete]')?.value === '20000');
    assert.deepEqual(daemon.puts.at(-1), { paquete_chars: 20000 });
    // Memoria compartida: interruptor que manda la carpeta actual.
    await page.locator('[data-memoria-compartida]').click();
    await page.waitForFunction(() => document.querySelector('[data-memoria-compartida]')?.getAttribute('aria-checked') === 'true');
    assert.deepEqual(daemon.contexto, [{ carpeta: '/work/acme/contexto', memoria_compartida: true }]);
    // Las reglas «siempre» no se listan aquí: se cuentan y se enlazan a Permisos. Destructivos y plazo, sí.
    await page.locator('[data-config-indice="permisos"]').click();
    assert.match(await page.locator('[data-config-indice="permisos"]').innerText(), /1 regla/);
    assert.equal(await page.locator('[data-vista-config] [data-regla]').count(), 0);
    assert.match(await page.locator('[data-reglas]').innerText(), /1 regla «siempre» viva[\s\S]*se ven y se quitan en Permisos/);
    assert.match(await page.locator('[data-destructivos]').innerText(), /rm -rf[\s\S]*DROP/);
    assert.equal(await page.locator('[data-segmentado="plazo"] [aria-checked="true"]').innerText(), '60 s');
    await page.locator('[data-ir-permisos]').click();
    await page.locator('[data-vista-permisos] [data-regla="r1"]').waitFor(ESPERA);
    assert.deepEqual(daemon.borradas, []);
    assert.deepEqual(errores, []);
    await ctx.close();
  });

  it('Host, Integraciones y Cuenta; «Ver en config.yaml» y la paleta salta a una sección', async () => {
    const { ctx, page, errores } = await abrir();
    await grupo(page, 'host');
    assert.match(await page.locator('[data-ajuste="host"] [data-valor]').innerText(), /local/);
    assert.match(await page.locator('[data-peer="empresa"]').innerText(), /dormido[\s\S]*otra versión/);
    await page.locator('[data-ver-yaml]').click();
    const yaml = await page.locator('[data-yaml]').innerText();
    assert.match(yaml, /~\/\.amnesia\/config\.yaml/);
    assert.match(yaml, /person: ana {2}# por defecto/);
    assert.match(yaml, /# permisos:|# sensor:/);
    assert.match(yaml, / {2}# length_s: 30 s/);

    await grupo(page, 'integraciones');
    assert.match(await page.locator('[data-integracion="kip"]').innerText(), /no disponible[\s\S]*kip no está en el PATH/);
    assert.match(await page.locator('[data-integracion="caddy"]').innerText(), /disponible/);

    await grupo(page, 'cuenta');
    assert.match(await page.locator('[data-cuenta]').innerText(), /actúa como ana[\s\S]*amnesia open/);

    // Paleta → «Plantilla de rama» abre Workspace en Ramas y git.
    await page.keyboard.press('Control+k');
    await page.keyboard.type('›plantilla');
    await page.keyboard.press('Enter');
    await page.locator('[data-plantilla-rama]').waitFor(ESPERA);
    assert.equal(await page.locator('[data-config-pestana="workspace"]').count(), 1);
    await page.waitForFunction(() => document.querySelector('[data-config-indice="ramas"]')?.getAttribute('aria-current') === 'true');
    // Configuración es una pestaña (feature/v1): se cierra con su ×.
    await page.getByRole('button', { name: 'Cerrar Configuración' }).click();
    await page.locator('[data-vista-config]').waitFor({ state: 'detached', ...ESPERA });
    assert.deepEqual(errores, []);
    await ctx.close();
  });
});
