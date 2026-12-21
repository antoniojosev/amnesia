// Vista Configuración (P8 · Q-36 · H29): del centro, sin tab; Esc vuelve. Un nivel de navegación: el índice
// de la izquierda agrupa las secciones por Host · Workspace (con su selector) · Integraciones · Cuenta y
// sustituye a las pestañas; el contenido, de 680 px como mucho, muestra el grupo elegido. Las reglas
// «siempre» viven solo en la vista Permisos (aquí se enlaza).
// Cada ajuste dice su valor por defecto. Lo que el daemon ya guarda por API se guarda al momento (carpeta
// de contexto, memoria, reglas «siempre»); el resto se lee aquí y se edita en su archivo, que «Ver en
// config.yaml» enseña con la clave y el defecto (PENDIENTES-BACK § Zona 8).
import { For, Show, createEffect, createMemo, createResource, createSignal, on, onCleanup, type JSX } from 'solid-js';
import { api, ErrorAPI, type EstadoGitHub, type Integracion, type ConcedidoDTO, type ConfigMemoria, type HallazgoAislamiento, type DefAjuste, type Receta, type ValorAjuste, type VistaAjustes } from '../lib/api';
import { arena, arranque, modoDatos, recetaVacia, variablesGeneradas, type ModoRecarga } from '../lib/arena';
import {
  DESTRUCTIVOS_POR_DEFECTO, PIEZAS_RAMA, PLANTILLA_RAMA_POR_DEFECTO, PLAZOS_PERMISO, SECCIONES_HOST, SECCIONES_WORKSPACE,
  expandirRama, problemaPlantilla, rutaArchivo, yamlDe, type Ajuste, type Seccion,
} from '../lib/ajustes';
import { datos, hace, nombreHost, tipoEntorno } from '../lib/datos';
import { avisos } from '../lib/avisos';
import { permisos } from '../lib/permisos';
import { estado, type PestanaConfig } from '../lib/ui';
import { yo } from '../lib/yo';
import { Avatar, Boton, Pildora } from '../componentes/base';
import type { TonoPildora } from '../componentes/base/Pildora';
import { claveTerminal, verTerminal } from '../lib/terminales';
import { textoError } from './partes/acciones';
import { reiniciarYEsperar } from '../lib/reinicio';

const SECCIONES_INTEGRACIONES: Seccion[] = [{ id: 'herramientas', nombre: 'Herramientas', archivo: 'config', ajustes: [] }, { id: 'github', nombre: 'GitHub', archivo: 'config', ajustes: [] }];
const SECCIONES_ENTORNOS: Seccion[] = [{ id: 'entornos', nombre: 'Entornos', archivo: 'config', ajustes: [] }, { id: 'vincular', nombre: 'Vincular', archivo: 'config', ajustes: [] }, { id: 'acceso', nombre: 'Acceso', archivo: 'config', ajustes: [] }];
const SECCIONES_CUENTA: Seccion[] = [{ id: 'persona', nombre: 'Persona', archivo: 'config', ajustes: [] }, { id: 'preferencias', nombre: 'Preferencias', archivo: 'config', ajustes: [] }, { id: 'sesiones', nombre: 'Sesiones', archivo: 'config', ajustes: [] }];
const GRUPOS: { id: PestanaConfig; nombre: string; secciones: Seccion[] }[] = [
  { id: 'host', nombre: 'Host', secciones: SECCIONES_HOST }, { id: 'workspace', nombre: 'Workspace', secciones: SECCIONES_WORKSPACE },
  { id: 'entornos', nombre: 'Entornos', secciones: SECCIONES_ENTORNOS },
  { id: 'integraciones', nombre: 'Integraciones', secciones: SECCIONES_INTEGRACIONES }, { id: 'cuenta', nombre: 'Cuenta', secciones: SECCIONES_CUENTA },
];

const NOMBRE_INTEGRACION: Record<string, string> = { pm: 'pm · procesos y puertos', docker: 'Docker', trapline: 'trapline · errores', kip: 'kip · secrets', caddy: 'Caddy · nombres .localhost', systemd: 'systemd · límites de procesos', github: 'GitHub · gh' };
const sinGuardar = (ruta: string) => `El daemon aún no guarda este ajuste desde la interfaz: se edita en ${ruta}`;

export default function Configuracion() {
  const { ui, setUi } = estado;
  const ws = createMemo(() => datos.workspaces().find((w) => w.clave === ui.ws) ?? datos.workspaces()[0]);
  const hostActivo = () => ws()?.host ?? '';
  // Integraciones del workspace elegido (su GitHub usa su GH_CONFIG_DIR). «Probar de nuevo» sube `sondeo` y
  // pide refrescar; un daemon que no conoce el workspace (o es viejo) responde por el host.
  const [sondeo, setSondeo] = createSignal(0);
  const claveInteg = createMemo(() => (hostActivo() ? { h: hostActivo(), w: ws()?.nombre ?? '', n: sondeo() } : undefined),
    undefined, { equals: (a, b) => a?.h === b?.h && a?.w === b?.w && a?.n === b?.n });
  const [integ] = createResource(claveInteg, (k) => api.integraciones(k.h, k.w, k.n > 0)
    .catch(() => api.integraciones(k.h, '', k.n > 0)).catch(() => undefined));
  const probar = () => setSondeo((n) => n + 1);
  const plataforma = () => integ()?.plataforma ?? 'linux';
  const secciones = createMemo<Seccion[]>(() => GRUPOS.find((g) => g.id === ui.configPestana)?.secciones ?? SECCIONES_WORKSPACE);
  const archivo = () => (ui.configPestana === 'workspace' ? 'workspace' : 'config') as 'workspace' | 'config';
  const ruta = () => rutaArchivo(archivo(), ws()?.nombre ?? '', plataforma());
  // Ajustes que el daemon ya escribe por API (GET/PATCH config): se editan y guardan al momento.
  const vivosHost = usarVivos(() => hostActivo() || undefined, (h) => api.ajustesHost(h), (h, c) => api.cambiarAjustesHost(h, c));
  const vivosWs = usarVivos(() => (ws() ? `${ws()!.host}\0${ws()!.nombre}` : undefined),
    (k) => { const [h, n] = k.split('\0'); return api.ajustesWorkspace(h, n); },
    (k, c) => { const [h, n] = k.split('\0'); return api.cambiarAjustesWorkspace(h, n, c); }, (k) => k.split('\0')[0]);
  const [verYaml, setVerYaml] = createSignal(false);
  const [activa, setActiva] = createSignal('');
  let contenido!: HTMLDivElement;

  // Una sección de otro grupo cambia de grupo y salta a ella (el efecto de abajo hace el scroll).
  const elegir = (grupo: PestanaConfig, id: string) => {
    if (grupo !== ui.configPestana) { setVerYaml(false); setUi({ configPestana: grupo, configSeccion: id }); } else irA(id);
  };
  const irA = (id: string) => {
    setActiva(id);
    contenido?.querySelector(`[data-config-seccion="${id}"]`)?.scrollIntoView({ block: 'start', behavior: 'smooth' });
  };
  // La paleta puede pedir una sección («Plantilla de rama»): se salta a ella al abrir.
  createEffect(on(() => [ui.configSeccion, ui.configPestana] as const, ([s]) => {
    if (!s) { setActiva(secciones()[0]?.id ?? ''); return; }
    queueMicrotask(() => irA(s));
    setUi('configSeccion', '');
  }));
  // La sección activa del índice sigue al scroll.
  const alDesplazar = () => {
    const tope = contenido.getBoundingClientRect().top + 40;
    let actual = secciones()[0]?.id ?? '';
    for (const el of contenido.querySelectorAll<HTMLElement>('[data-config-seccion]')) if (el.getBoundingClientRect().top <= tope) actual = el.dataset.configSeccion!;
    setActiva(actual);
  };

  const reglasWs = createMemo(() => permisos.reglas().filter((r) => r.host === hostActivo() && (r.workspace ?? '') === (ws()?.nombre ?? '')));
  const cuenta = (id: string) => (id === 'permisos' && reglasWs().length ? `${reglasWs().length} ${reglasWs().length === 1 ? 'regla' : 'reglas'}` : '');

  const grupo = () => GRUPOS.find((g) => g.id === ui.configPestana) ?? GRUPOS[1];
  const subGrupo = () => (ui.configPestana === 'host' ? hostActivo() || 'este host'
    : ui.configPestana === 'workspace' ? (ws() ? `${ws()!.nombre} · ${ws()!.host}` : '')
      : ui.configPestana === 'integraciones' ? `en ${hostActivo() || 'este host'}` : '');

  return (
    <div data-vista-config class="cfg">
      <nav aria-label="Secciones de configuración" class="cfg-indice">
        <h1 class="cfg-indice__titulo">Configuración</h1>
        <For each={GRUPOS}>{(g) => (
          <>
            <div class="cfg-grupo" data-config-grupo={g.id}>
              <span class="t-meta">{g.nombre}</span>
              <Show when={g.id === 'workspace' && datos.workspaces().length > 0}>
                <select class="b-entrada" data-config-ws aria-label="Workspace" value={ws()?.clave ?? ''} onChange={(e) => setUi('ws', e.currentTarget.value)}>
                  <For each={datos.workspaces()}>{(w) => <option value={w.clave}>{w.clave} · {w.nombre}{w.hostEstado === 'despierto' ? '' : ' (dormido)'}</option>}</For>
                </select>
              </Show>
            </div>
            <For each={g.secciones}>{(s) => (
              <button type="button" class="cfg-item" data-config-indice={s.id} data-config-de={g.id}
                aria-current={ui.configPestana === g.id && activa() === s.id ? 'true' : undefined} onClick={() => elegir(g.id, s.id)}>
                <span class="cfg-item__nombre">{s.nombre}</span>
                <Show when={g.id === 'workspace' && cuenta(s.id)}><span class="cfg-item__cuenta">{cuenta(s.id)}</span></Show>
              </button>
            )}</For>
          </>
        )}</For>
      </nav>

      <div ref={contenido} onScroll={alDesplazar} class="cfg-contenido">
        <div class="cfg-contenido__ancho">
          <div class="cfg-cabeza">
            <h2 class="cfg-cabeza__titulo" data-config-pestana={grupo().id}>{grupo().nombre}<Show when={subGrupo()}> <span class="cfg-cabeza__sub">{subGrupo()}</span></Show></h2>
            <Show when={ui.configPestana === 'host' || ui.configPestana === 'workspace'}>
              <Boton variante="enlace" data-ver-yaml aria-expanded={verYaml() ? 'true' : 'false'} onClick={() => setVerYaml(!verYaml())}>
                Ver en {archivo() === 'config' ? 'config.yaml' : `${ws()?.nombre ?? ''}.yaml`}
              </Boton>
            </Show>
          </div>
          <Show when={verYaml()}>
            <div data-yaml class="cfg-yaml">
              <div class="h-linea">
                <code style={{ font: 'var(--m-meta)', color: 'var(--texto-2)', flex: '1' }}>{ruta()}</code>
                <Boton pequeno variante="plana" onClick={() => navigator.clipboard?.writeText(ruta())}>Copiar ruta</Boton>
              </div>
              <pre style={{ margin: '0', font: 'var(--m-meta)', color: 'var(--texto-2)', 'white-space': 'pre-wrap', 'line-height': '1.6' }}>{yamlDe(secciones(), valoresConocidos())}</pre>
              <span class="h-nota">Lo que no esté en el archivo vale su defecto. {archivo() === 'config' ? 'El daemon lee config.yaml al arrancar: lo que cambies aquí se aplica al reiniciarlo.' : 'Lo marcado con ● se guarda aquí y se aplica al momento.'}</span>
            </div>
          </Show>
          <Show when={ui.configPestana === 'host'}><PestanaHost secciones={SECCIONES_HOST} ruta={ruta()} vivos={vivosHost} /></Show>
          <Show when={ui.configPestana === 'workspace'}>
            <Show when={ws()} fallback={<span class="b-vacio">sin workspaces en este host</span>}>
              <PestanaWorkspace ruta={ruta()} vivos={vivosWs} vivosHost={vivosHost} />
            </Show>
          </Show>
          <Show when={ui.configPestana === 'integraciones'}>
            <PestanaIntegraciones datos={integ.latest} cargando={integ.loading} probar={probar} host={hostActivo()} ws={ws()?.nombre ?? ''} />
          </Show>
          <Show when={ui.configPestana === 'entornos'}><PestanaEntornos /></Show>
          <Show when={ui.configPestana === 'cuenta'}><PestanaCuenta /></Show>
        </div>
      </div>
    </div>
  );

  function valoresConocidos(): Record<string, string | undefined> {
    const v = ui.configPestana === 'host' ? vivosHost.vista()?.valores : ui.configPestana === 'workspace' ? vivosWs.vista()?.valores : undefined;
    const out: Record<string, string | undefined> = ui.configPestana === 'host' ? { host: yo.host() || undefined, person: yo() || undefined } : {};
    for (const [k, x] of Object.entries(v ?? {})) out[k] = Array.isArray(x) ? `[${x.join(', ')}]` : String(x);
    return out;
  }
}

// ---------- piezas comunes ----------

/** Punto verde: el ajuste se guarda al momento (lo dice su title; sin leyenda aparte). */
const Vivo = () => <span class="cfg-vivo" title="Se guarda al momento" aria-label="se guarda al momento" role="img">●</span>;

function SeccionConfig(p: { id: string; titulo: string; sub?: string; children: JSX.Element }) {
  return (
    <section data-config-seccion={p.id} class="cfg-seccion">
      <div class="cfg-seccion__cabeza">
        <h3 class="cfg-seccion__titulo" style={{ margin: '0' }}>{p.titulo}</h3>
        <Show when={p.sub}><span class="cfg-seccion__sub">{p.sub}</span></Show>
      </div>
      {p.children}
    </section>
  );
}

/** Un ajuste: etiqueta encima, valor, y debajo su defecto y su clave. `vivo` = se guarda al momento (●);
 *  `detectado` = lo averigua el daemon, no se configura. Sin valor conocido, la fila dice solo el defecto. */
function FilaAjuste(p: { ajuste: Ajuste; valor?: JSX.Element; vivo?: boolean; detectado?: boolean; ruta: string; children?: JSX.Element }) {
  const sinValor = () => p.valor === undefined && !p.children;
  return (
    <div data-ajuste={p.ajuste.clave} style={{ display: 'flex', 'flex-direction': 'column', gap: '5px' }}>
      <span class="b-campo__etiqueta" style={{ display: 'flex', 'align-items': 'center', gap: '6px' }}>
        {p.ajuste.nombre}
        <Show when={p.vivo} fallback={
          <span title={p.detectado ? 'Lo detecta el daemon en el host' : sinGuardar(p.ruta)} data-solo-archivo={p.detectado ? undefined : ''}
            style={{ color: 'var(--texto-meta)', 'text-transform': 'none', 'letter-spacing': '0' }}>· {p.detectado ? 'detectado' : 'en el archivo'}</span>
        }>
          <Vivo />
        </Show>
      </span>
      <Show when={p.children} fallback={
        <Show when={!sinValor()}><span data-valor style={{ font: 'var(--m-base)', color: 'var(--texto)' }}>{p.valor}</span></Show>
      }>{p.children}</Show>
      <span data-defecto style={{ font: sinValor() ? 'var(--t-base)' : 'var(--t-2)', color: sinValor() ? 'var(--texto-2)' : 'var(--texto-meta)', 'line-height': '1.45' }}>
        por defecto: {p.ajuste.defecto}<span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>{p.detectado ? '' : ` · ${p.ajuste.clave}`}</span>
      </span>
      <Show when={p.ajuste.ayuda}><span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)', 'line-height': '1.45' }}>{p.ajuste.ayuda}</span></Show>
    </div>
  );
}

/** «Guardado» que se apaga solo, y el error si lo hubo. */
function useGuardado() {
  const [estadoG, setEstadoG] = createSignal<'' | 'guardando' | 'guardado'>('');
  const [error, setError] = createSignal('');
  let t: ReturnType<typeof setTimeout> | undefined;
  onCleanup(() => clearTimeout(t));
  const guardar = async (f: () => Promise<unknown>) => {
    clearTimeout(t); setError(''); setEstadoG('guardando');
    try { await f(); setEstadoG('guardado'); t = setTimeout(() => setEstadoG(''), 1800); } catch (e) { setEstadoG(''); setError(textoError(e)); }
  };
  const Aviso = () => (
    <>
      <Show when={estadoG()}><span data-guardado={estadoG()} style={{ font: 'var(--t-2)', color: estadoG() === 'guardado' ? 'var(--ok)' : 'var(--texto-meta)' }}>{estadoG() === 'guardado' ? 'guardado' : 'guardando…'}</span></Show>
      <Show when={error()}><span role="alert" style={{ font: 'var(--t-2)', color: 'var(--error-texto)' }}>{error()}</span></Show>
    </>
  );
  return { guardar, Aviso };
}

function Segmentado<T extends string | number>(p: { opciones: { v: T; nombre: string }[]; valor: T | undefined; onCambio?: (v: T) => void; noDisponible?: string; etiqueta: string; data?: string }) {
  return (
    <div class="b-segmentado" role="radiogroup" aria-label={p.etiqueta} data-segmentado={p.data} title={p.noDisponible} style={{ 'align-self': 'flex-start', opacity: p.noDisponible ? '.75' : '1' }}>
      <For each={p.opciones}>{(o) => (
        <button type="button" role="radio" class="b-segmentado__item" aria-checked={p.valor === o.v ? 'true' : 'false'} aria-selected={p.valor === o.v ? 'true' : 'false'}
          aria-disabled={p.noDisponible ? 'true' : undefined} style={{ cursor: p.noDisponible ? 'default' : 'pointer' }}
          onClick={() => { if (!p.noDisponible && p.valor !== o.v) p.onCambio?.(o.v); }}>{o.nombre}</button>
      )}</For>
    </div>
  );
}

const fichas = { display: 'flex', 'flex-wrap': 'wrap', gap: '6px', 'align-items': 'center' } as const;
const ficha = { font: 'var(--m-meta)', background: 'var(--fondo-control)', color: 'var(--texto-2)', padding: '2px 6px', 'border-radius': 'var(--r-insignia)' } as const;

// ---------- ajustes por API (GET/PATCH config del daemon) ----------

interface Vivos {
  vista: () => VistaAjustes | undefined;
  def: (clave: string) => DefAjuste | undefined;
  valor: (clave: string) => ValorAjuste | undefined;
  pendiente: (clave: string) => boolean;
  estado: (clave: string) => { s: '' | 'guardando' | 'guardado'; error?: string };
  guardar: (clave: string, v: ValorAjuste | null) => Promise<void>;
  /** Host del daemon cuyo archivo se edita (para reiniciarlo). */
  host: () => string | undefined;
  recargar: () => void;
}

/** Lee los ajustes de un archivo por API y los guarda clave a clave al momento. Un daemon sin la API
 *  (404) deja las filas como antes: «en el archivo». */
function usarVivos(clave: () => string | undefined, leer: (k: string) => Promise<VistaAjustes>, cambiar: (k: string, c: Record<string, ValorAjuste | null>) => Promise<VistaAjustes>,
  hostDe: (k: string) => string = (k) => k): Vivos {
  const [vista, { mutate, refetch }] = createResource(clave, (k) => leer(k).catch(() => undefined));
  const [estados, setEstados] = createSignal<Record<string, { s: '' | 'guardando' | 'guardado'; error?: string }>>({});
  const fijar = (c: string, e: { s: '' | 'guardando' | 'guardado'; error?: string }) => setEstados({ ...estados(), [c]: e });
  return {
    vista: () => (vista.error ? undefined : vista()),
    def: (c) => (vista.error ? undefined : vista()?.ajustes.find((d) => d.clave === c)),
    valor: (c) => (vista.error ? undefined : vista()?.valores[c]),
    pendiente: (c) => !!vista()?.pendientes?.includes(c),
    estado: (c) => estados()[c] ?? { s: '' },
    host: () => { const k = clave(); return k === undefined ? undefined : hostDe(k); },
    recargar: () => void refetch(),
    guardar: async (c, v) => {
      const k = clave();
      if (!k) return;
      fijar(c, { s: 'guardando' });
      try {
        mutate(await cambiar(k, { [c]: v }));
        fijar(c, { s: 'guardado' });
        setTimeout(() => { if (estados()[c]?.s === 'guardado') fijar(c, { s: '' }); }, 1800);
      } catch (e) { fijar(c, { s: '', error: textoError(e) }); }
    },
  };
}

function EstadoGuardado(p: { vivos: Vivos; clave: string }) {
  const e = () => p.vivos.estado(p.clave);
  return (
    <>
      <Show when={e().s}><span data-guardado={e().s} style={{ font: 'var(--t-2)', color: e().s === 'guardado' ? 'var(--ok)' : 'var(--texto-meta)' }}>{e().s === 'guardado' ? 'guardado' : 'guardando…'}</span></Show>
      <Show when={e().error}><span role="alert" style={{ font: 'var(--t-2)', color: 'var(--error-texto)' }}>{e().error}</span></Show>
    </>
  );
}

/** Fila de un ajuste: si el daemon lo deja cambiar, editor al momento; si no, como antes. */
function FilaViva(p: { ajuste: Ajuste; ruta: string; vivos: Vivos; valor?: JSX.Element; lista?: string[]; sinReiniciar?: boolean }) {
  const d = () => p.vivos.def(p.ajuste.clave);
  return (
    <Show when={d()} fallback={<FilaAjuste ajuste={p.ajuste} ruta={p.ruta} valor={p.valor} />}>
      <FilaAjuste vivo ajuste={p.ajuste} ruta={p.ruta}>
        <EditorAjuste def={d()!} vivos={p.vivos} lista={p.lista} sinReiniciar={p.sinReiniciar} />
      </FilaAjuste>
    </Show>
  );
}

function EditorAjuste(p: { def: DefAjuste; vivos: Vivos; lista?: string[]; sinReiniciar?: boolean }) {
  const c = () => p.def.clave;
  const escrito = () => p.vivos.valor(c());
  const actual = () => escrito() ?? p.vivos.vista()?.en_uso?.[c()];
  const [texto, setTexto] = createSignal('');
  createEffect(on(actual, (v) => setTexto(v === undefined || Array.isArray(v) || typeof v === 'boolean' ? '' : String(v))));
  const problema = () => {
    if (p.def.tipo !== 'entero' || texto().trim() === '') return '';
    const n = Number(texto());
    if (!Number.isInteger(n)) return 'un número entero';
    if ((p.def.min || p.def.max) && (n < (p.def.min ?? 0) || n > (p.def.max ?? 0))) return `entre ${p.def.min} y ${p.def.max}`;
    return '';
  };
  const valorTexto = () => (texto().trim() === '' ? null : p.def.tipo === 'entero' ? Number(texto()) : texto().trim());
  const sinCambios = () => String(valorTexto() ?? '') === String(escrito() ?? '');
  const guardarTexto = () => { if (!problema() && !sinCambios()) void p.vivos.guardar(c(), valorTexto()); };
  const lista = () => (Array.isArray(escrito()) ? (escrito() as string[]) : p.lista ?? []);
  const [nuevo, setNuevo] = createSignal('');
  const guardarLista = (l: string[]) => void p.vivos.guardar(c(), l.length ? l : null);
  return (
    <div data-editor-ajuste={c()} style={{ display: 'flex', 'flex-direction': 'column', gap: '6px' }}>
      <div style={{ display: 'flex', gap: '8px', 'align-items': 'center', 'flex-wrap': 'wrap' }}>
        <Show when={p.def.tipo === 'bool'}>
          <button type="button" role="switch" class="b-interruptor" aria-label={c()} aria-checked={actual() === true ? 'true' : 'false'}
            onClick={() => void p.vivos.guardar(c(), actual() !== true)} />
          <span style={{ font: 'var(--t-base)', color: 'var(--texto-2)' }}>{actual() === true ? 'sí' : 'no'}</span>
        </Show>
        <Show when={p.def.tipo === 'texto' && p.def.opciones?.length}>
          <Segmentado etiqueta={c()} data={c()} valor={actual() as string | undefined} onCambio={(v) => void p.vivos.guardar(c(), v)}
            opciones={p.def.opciones!.map((o) => ({ v: o, nombre: o }))} />
        </Show>
        <Show when={(p.def.tipo === 'texto' && !p.def.opciones?.length) || p.def.tipo === 'entero'}>
          <input class="b-entrada b-entrada--mono" aria-label={c()} value={texto()} inputmode={p.def.tipo === 'entero' ? 'numeric' : undefined}
            style={{ 'max-width': p.def.tipo === 'entero' ? '120px' : '320px' }}
            onInput={(e) => setTexto(e.currentTarget.value)} onKeyDown={(e) => { if (e.key === 'Enter') guardarTexto(); }} />
          <Boton pequeno atajo="↵" noDisponible={problema() || (sinCambios() ? 'Sin cambios' : '')} onClick={guardarTexto}>Guardar</Boton>
        </Show>
        <Show when={p.def.tipo === 'lista'}>
          <div style={fichas}>
            <For each={lista()}>{(x, i) => (
              <span style={{ ...ficha, display: 'inline-flex', gap: '6px', 'align-items': 'center', color: 'var(--texto)' }}>
                <code>{x}</code>
                <button type="button" aria-label={`Quitar ${x}`} onClick={() => guardarLista(lista().filter((_, j) => j !== i()))}
                  style={{ border: 'none', background: 'none', padding: '0', color: 'var(--texto-meta)', cursor: 'pointer' }}>×</button>
              </span>
            )}</For>
            <input class="b-entrada b-entrada--mono" aria-label={`Añadir a ${c()}`} placeholder="+ añadir ↵" value={nuevo()} style={{ width: '160px', height: '24px' }}
              onInput={(e) => setNuevo(e.currentTarget.value)}
              onKeyDown={(e) => { if (e.key === 'Enter' && nuevo().trim()) { guardarLista([...lista(), nuevo().trim()]); setNuevo(''); } }} />
          </div>
        </Show>
        <Show when={escrito() !== undefined}>
          <button type="button" class="b-enlace" data-volver-defecto onClick={() => void p.vivos.guardar(c(), null)}
            style={{ border: 'none', background: 'none', padding: '0', color: 'var(--texto-meta)', font: 'var(--t-2)', cursor: 'pointer', 'text-decoration': 'underline' }}>volver al defecto</button>
        </Show>
        <EstadoGuardado vivos={p.vivos} clave={c()} />
      </div>
      <Show when={p.vivos.pendiente(c())}>
        <span data-pendiente-reinicio style={{ display: 'flex', gap: '8px', 'align-items': 'center', 'flex-wrap': 'wrap', font: 'var(--t-2)', color: 'var(--atencion-texto)' }}>
          guardado · se aplica al reiniciar el daemon <Show when={!p.sinReiniciar}><ReiniciarAhora vivos={p.vivos} /></Show>
        </span>
      </Show>
      <Show when={p.def.solo_local}><span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>Solo se cambia desde este equipo, nunca a través de la red.</span></Show>
      <Show when={problema()}><span style={{ font: 'var(--t-2)', color: 'var(--atencion-texto)' }}>{problema()}</span></Show>
    </div>
  );
}

/** «Reiniciar ahora» (V7): reinicia el daemon del archivo que se edita y espera a que vuelva. El propio recarga
 *  la página (la interfaz la sirve él); uno vinculado vuelve a leer sus ajustes. Avisa antes: las terminales y
 *  sesiones vivas de ese daemon se cortan. */
function ReiniciarAhora(p: { vivos: Vivos }) {
  const [ocupado, setOcupado] = createSignal(false);
  const [err, setErr] = createSignal('');
  const reiniciar = async () => {
    const h = p.vivos.host();
    if (h === undefined || ocupado()) return;
    const propio = !h || h === datos.hostPropio();
    const quien = propio ? 'este daemon' : `el daemon de ${nombreHost(h)}`;
    if (!window.confirm(`Se reiniciará ${quien}: las terminales y sesiones de agente vivas en ese host se cortan. ¿Seguir?`)) return;
    setErr(''); setOcupado(true);
    try {
      await reiniciarYEsperar(propio ? '' : h);
      if (propio) { window.location.reload(); return; }
      p.vivos.recargar();
    } catch (e) { setErr(textoError(e)); }
    setOcupado(false);
  };
  return (
    <>
      <Boton pequeno data-reiniciar-ahora cargando={ocupado() && 'Reiniciando'} onClick={() => void reiniciar()}>Reiniciar ahora</Boton>
      <Show when={err()}><span data-error-reinicio style={{ color: 'var(--error-texto)' }}>{err()}</span></Show>
    </>
  );
}

// ---------- Host ----------

function PestanaHost(p: { secciones: Seccion[]; ruta: string; vivos: Vivos }) {
  const [hosts] = createResource(() => api.hosts().catch(() => []));
  const propio = createMemo(() => hosts()?.find((h) => h.propio));
  const conocido: Record<string, () => string | undefined> = { host: () => yo.host() || undefined, persona: () => yo() || undefined };
  const pendientes = () => p.vivos.vista()?.pendientes ?? [];
  return (
    <>
    <Show when={pendientes().length}>
      <div data-pendientes-reinicio role="status" style={{ display: 'flex', gap: '8px', 'align-items': 'baseline', padding: '8px 12px', 'border-radius': 'var(--r-control)', background: 'var(--atencion-fondo)', color: 'var(--atencion-texto)', font: 'var(--t-base)' }}>
        <span style={{ color: 'var(--atencion)' }}>●</span>
        <span style={{ flex: '1' }}>{pendientes().length === 1 ? 'Un ajuste espera' : `${pendientes().length} ajustes esperan`} a que reinicies el daemon: {pendientes().join(' · ')}</span>
        <ReiniciarAhora vivos={p.vivos} />
      </div>
    </Show>
    <For each={p.secciones}>{(s) => (
      <SeccionConfig id={s.id} titulo={s.nombre} sub={s.id === 'daemon' ? `versión ${propio()?.version ?? '—'}` : undefined}>
        <For each={s.ajustes}>{(a) => <FilaViva ajuste={a} ruta={p.ruta} vivos={p.vivos} valor={conocido[a.clave]?.()} sinReiniciar />}</For>
        <Show when={s.id === 'peers'}>
          <div data-peers style={{ display: 'flex', 'flex-direction': 'column', gap: '6px' }}>
            <span class="b-campo__etiqueta">Hosts conocidos</span>
            <For each={hosts() ?? []} fallback={<span class="b-vacio">sin otros hosts</span>}>{(h) => (
              <div data-peer={h.host} style={{ display: 'flex', 'align-items': 'center', gap: '10px', font: 'var(--t-base)' }}>
                <span style={{ color: h.estado === 'despierto' ? 'var(--ok)' : 'var(--texto-meta)' }}>{h.estado === 'despierto' ? '●' : '○'}</span>
                <span style={{ color: 'var(--texto)', 'min-width': '140px' }}>{h.host}{h.propio ? ' · este' : ''}</span>
                <span style={{ color: 'var(--texto-meta)' }}>{h.estado}</span>
                <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>{h.version ?? ''}</span>
                <Show when={!h.propio && propio()?.version && h.version && h.version !== propio()!.version}>
                  <Pildora tono="atencion" sans title="Su versión no es la de este daemon">otra versión</Pildora>
                </Show>
              </div>
            )}</For>
          </div>
        </Show>
      </SeccionConfig>
    )}</For>
    </>
  );
}

// ---------- Workspace ----------

function PestanaWorkspace(p: { ruta: string; vivos: Vivos; vivosHost: Vivos }) {
  const { ui, setUi } = estado;
  const ws = createMemo(() => datos.workspaces().find((w) => w.clave === ui.ws) ?? datos.workspaces()[0]);
  const aj = (sec: string, clave: string) => SECCIONES_WORKSPACE.find((s) => s.id === sec)!.ajustes.find((a) => a.clave === clave)!;
  const resto = (sec: string, menos: string[] = []) => SECCIONES_WORKSPACE.find((s) => s.id === sec)!.ajustes.filter((a) => !menos.includes(a.clave));

  // Ramas: probar una plantilla con la última tarjeta del workspace.
  const ultima = createMemo(() => [...datos.tarjetas().filter((t) => t.ws === ws()?.clave)].sort((a, b) => b.actualizada.localeCompare(a.actualizada))[0]);
  const [plantilla, setPlantilla] = createSignal(PLANTILLA_RAMA_POR_DEFECTO);
  createEffect(on(() => p.vivos.valor('worktrees.branch'), (v) => { if (typeof v === 'string' && v) setPlantilla(v); }));
  const guardarPlantilla = () => { if (!problema()) void p.vivos.guardar('worktrees.branch', plantilla().trim() || PLANTILLA_RAMA_POR_DEFECTO); };
  const problema = () => problemaPlantilla(plantilla());
  const ejemplo = () => (ultima() ? expandirRama(plantilla().trim() || PLANTILLA_RAMA_POR_DEFECTO, ultima()!) : '');

  // Terminales: shells y asistente detectados en el host.
  const [perfiles] = createResource(() => ws()?.host, (h) => api.perfiles(h).catch(() => undefined));

  // Permisos.
  const vistaP = () => permisos.vista(ws()?.host ?? '');
  const destructivos = () => permisos.destructivos(ws()?.host ?? '', ws()?.nombre ?? '');
  const sonDefecto = () => destructivos().join('\n') === DESTRUCTIVOS_POR_DEFECTO.join('\n');
  // Plazo del hook: lo escrito en config.yaml manda; si no, el que usa el daemon.
  const plazoHost = () => {
    const v = p.vivosHost.valor('permissions.wait_s') ?? p.vivosHost.vista()?.en_uso?.['permissions.wait_s'];
    return typeof v === 'number' ? (v === 0 ? 60 : v) : vistaP().espera_s === 0 ? -1 : vistaP().espera_s;
  };
  const reglas = () => permisos.reglas().filter((r) => r.host === ws()?.host && (r.workspace ?? '') === (ws()?.nombre ?? '')).length;

  // Contexto: memoria compartida se guarda al momento.
  const ctx = useGuardado();
  const fijarMemoriaCompartida = (m: boolean) => ctx.guardar(async () => {
    const w = ws()!;
    await api.fijarContexto(w.host, w.nombre, { carpeta: w.carpetaContexto, memoria_compartida: m });
    datos.contextoFijado(w.host, w.nombre, w.carpetaContexto, m);
  });

  // Memoria: se guarda campo a campo al momento.
  const [memoria, { mutate: fijarMemoria }] = createResource(() => (ws() ? [ws()!.host, ws()!.nombre] as const : undefined), ([h, n]) => api.configMemoria(h, n).catch(() => undefined));
  const mem = useGuardado();
  const guardarMemoria = (c: Partial<ConfigMemoria>) => mem.guardar(async () => {
    const out = await api.guardarConfigMemoria(ws()!.host, ws()!.nombre, c);
    fijarMemoria(out);
  });
  const [paquete, setPaquete] = createSignal('');
  createEffect(() => setPaquete(String(memoria()?.paquete_chars ?? '')));
  const paqueteMal = () => { const n = Number(paquete()); return !Number.isInteger(n) || n < 1000 || n > 200000 ? 'entre 1.000 y 200.000 caracteres' : ''; };

  return (
    <Show when={ws()}>{(w) => (
      <>
        <SeccionConfig id="identidad" titulo="Identidad y repos" sub={`${w().host} · ${w().raiz}`}>
          <div style={{ display: 'grid', 'grid-template-columns': '1fr 1fr', gap: '16px 20px' }}>
            <FilaAjuste ajuste={{ clave: 'name', nombre: 'Nombre', defecto: 'el que se dio al crearlo' }} ruta={p.ruta} valor={w().nombre} />
            <FilaAjuste ajuste={{ clave: 'board.prefix', nombre: 'Clave del workspace', defecto: 'la que se dio al crearlo', ayuda: 'Bloqueada: los IDs de las tarjetas la llevan.' }} ruta={p.ruta}
              valor={<span style={{ color: w().color }}>{w().clave}</span>} />
            <FilaAjuste ajuste={{ clave: 'root', nombre: 'Raíz', defecto: '~/amnesia/<nombre>' }} ruta={p.ruta} valor={w().raiz} />
            {/* identidadPropia = usa las credenciales del sistema (claude_config_dir y gh_config_dir vacíos). */}
            <FilaAjuste ajuste={{ clave: 'identity', nombre: 'Credenciales aisladas', defecto: 'no · las del sistema' }} ruta={p.ruta} valor={w().identidadPropia ? 'no · las del sistema' : 'sí · claude y gh propios del workspace'} />
          </div>
          <div data-repos style={{ display: 'flex', 'flex-direction': 'column', gap: '4px' }}>
            <span class="b-campo__etiqueta">Repos · {w().repos.length + w().contexto.length}</span>
            <For each={[...w().repos.map((r) => [r, 'trabajo'] as const), ...w().contexto.map((r) => [r, 'contexto'] as const)]}>{([r, papel]) => (
              <div data-repo={r} style={{ display: 'flex', 'align-items': 'center', gap: '10px', height: '26px', font: 'var(--t-base)' }}>
                <span style={{ font: 'var(--m-base)', color: 'var(--texto)', flex: '1', overflow: 'hidden', 'text-overflow': 'ellipsis' }}>{r}</span>
                <Show when={w().avisos[r]}><Pildora tono="atencion" sans>{w().avisos[r] === 'sin-git' ? 'sin git' : 'sin commits'}</Pildora></Show>
                <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)', width: '64px', 'text-align': 'right' }}>{papel}</span>
              </div>
            )}</For>
            <div style={{ display: 'flex', gap: '8px', 'padding-top': '4px' }}>
              <Boton pequeno onClick={() => setUi({ anadirRepo: { papel: 'trabajo', desdeTarjeta: false } })}>Añadir repo…</Boton>
              <Boton pequeno variante="plana" noDisponible="El daemon aún no quita repos de un workspace (no borraría nada)">Quitar del workspace…</Boton>
            </div>
          </div>
        </SeccionConfig>

        <SeccionConfig id="ramas" titulo="Ramas y git">
          <FilaAjuste vivo={!!p.vivos.def('worktrees.branch')} ajuste={aj('ramas', 'worktrees.branch')} ruta={p.ruta}>
            <div style={{ display: 'flex', gap: '8px', 'align-items': 'center' }}>
              <input class="b-entrada b-entrada--mono" data-plantilla-rama aria-label="Plantilla de rama" value={plantilla()} onInput={(e) => setPlantilla(e.currentTarget.value)}
                onKeyDown={(e) => { if (e.key === 'Enter') guardarPlantilla(); }} style={{ 'max-width': '320px' }} />
              <Boton pequeno variante="primaria" data-guardar-plantilla atajo="↵" onClick={guardarPlantilla}
                noDisponible={!p.vivos.def('worktrees.branch') ? sinGuardar(p.ruta) : problema() || (plantilla().trim() === (p.vivos.valor('worktrees.branch') ?? PLANTILLA_RAMA_POR_DEFECTO) ? 'Sin cambios' : '')}>Guardar</Boton>
              <EstadoGuardado vivos={p.vivos} clave="worktrees.branch" />
            </div>
            <span data-vista-previa style={{ font: 'var(--t-2)', color: 'var(--texto-meta)', 'min-height': '16px' }}>
              <Show when={problema()} fallback={<Show when={ultima()} fallback="Sin tarjetas para la vista previa.">Con {ultima()!.id}: <code style={{ font: 'var(--m-meta)', color: 'var(--texto)' }}>{ejemplo()}</code></Show>}>
                <span style={{ color: 'var(--atencion-texto)' }}>{problema()}</span>
              </Show>
            </span>
            <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>Piezas: <For each={PIEZAS_RAMA}>{(x) => <code style={{ ...ficha, 'margin-right': '4px' }}>{x}</code>}</For> · se pueden escribir trozos fijos («olga/{'{slug}'}»).</span>
          </FilaAjuste>
          <For each={resto('ramas', ['worktrees.branch'])}>{(a) => <FilaViva ajuste={a} ruta={p.ruta} vivos={p.vivos} />}</For>
        </SeccionConfig>

        <SeccionConfig id="terminales" titulo="Terminales">
          <FilaAjuste detectado ajuste={{ clave: 'shell', nombre: 'Shell por defecto', defecto: 'el $SHELL del host' }} ruta={p.ruta}
            valor={perfiles()?.shells.find((s) => s.defecto)?.nombre ? `${perfiles()!.shells.find((s) => s.defecto)!.nombre} · detectada` : undefined} />
          <div data-agentes style={{ display: 'flex', 'flex-direction': 'column', gap: '5px' }}>
            <span class="b-campo__etiqueta">Agentes en «+ ▾»</span>
            <div style={fichas}>
              <Show when={perfiles()?.asistente} fallback={<span class="b-vacio">ningún agente detectado en el PATH del host</span>}><span style={ficha}>claude</span></Show>
              <For each={perfiles()?.shells ?? []}>{(s) => <span style={{ ...ficha, color: 'var(--texto-meta)' }}>{s.nombre}</span>}</For>
            </div>
            <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>Se detectan en el PATH del host; lo que no está, no aparece.</span>
          </div>
          <For each={resto('terminales')}>{(a) => <FilaViva ajuste={a} ruta={p.ruta} vivos={p.vivos} />}</For>
        </SeccionConfig>

        <SeccionConfig id="general" titulo="Terminal general" sub="lo que su asistente (y todo agente por el MCP de la interfaz) puede hacer en este workspace">
          <For each={resto('general')}>{(a) => <FilaViva ajuste={a} ruta={p.ruta} vivos={p.vivos} />}</For>
          <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>Lo aplica el daemon de este workspace. Es una barrera para agentes que cooperan: un proceso de tu mismo usuario puede saltársela.</span>
        </SeccionConfig>

        <SeccionConfig id="permisos" titulo={`Permisos · ${w().nombre}`} sub="lo que amnesia hace sin preguntar y lo que nunca">
          <p data-reglas class="h-nota" style={{ margin: '0' }}>
            {reglas() ? `${reglas()} ${reglas() === 1 ? 'regla «siempre» viva' : 'reglas «siempre» vivas'} en este workspace. ` : ''}
            Las reglas «siempre» se ven y se quitan en <Boton variante="enlace" data-ir-permisos onClick={() => estado.abrirPermisos()}>Permisos</Boton>.
          </p>
          <Show when={p.vivos.def('permissions.destructive')} fallback={
            <FilaAjuste ajuste={{ clave: 'permissions.destructive', nombre: 'Siempre preguntan · no admiten «siempre»', defecto: DESTRUCTIVOS_POR_DEFECTO.join(' · '), ayuda: 'Lo que coincide sale en rojo en la ventana de permiso (P5).' }} ruta={p.ruta}>
              <div data-destructivos style={fichas}>
                <For each={destructivos()}>{(d) => <code style={{ ...ficha, color: 'var(--atencion-texto)' }}>{d}</code>}</For>
                <Boton pequeno variante="plana" noDisponible={sinGuardar(p.ruta)}>+ patrón</Boton>
                <Show when={sonDefecto()}><span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>· la de por defecto</span></Show>
              </div>
            </FilaAjuste>
          }>
            <FilaViva ajuste={{ clave: 'permissions.destructive', nombre: 'Siempre preguntan · no admiten «siempre»', defecto: DESTRUCTIVOS_POR_DEFECTO.join(' · '), ayuda: 'Lo que coincide sale en rojo en la ventana de permiso (P5). Vacía = la de por defecto.' }}
              ruta={p.ruta} vivos={p.vivos} lista={destructivos()} />
          </Show>
          <FilaAjuste vivo={!!p.vivosHost.def('permissions.wait_s')} ajuste={{ clave: 'permissions.wait_s', nombre: 'Plazo antes de que el agente pregunte en su terminal', defecto: '60 s', ayuda: 'Es del daemon (config.yaml): vale para todos los workspaces de este host y se aplica al reiniciarlo.' }} ruta={rutaArchivo('config', '')}>
            <Segmentado etiqueta="Plazo" data="plazo" opciones={PLAZOS_PERMISO.map((x) => ({ v: x.s, nombre: x.nombre }))}
              valor={plazoHost()} onCambio={(v) => void p.vivosHost.guardar('permissions.wait_s', v)}
              noDisponible={p.vivosHost.def('permissions.wait_s') ? '' : sinGuardar(rutaArchivo('config', ''))} />
            <EstadoGuardado vivos={p.vivosHost} clave="permissions.wait_s" />
            <Show when={p.vivosHost.pendiente('permissions.wait_s')}>
              <span data-pendiente-reinicio style={{ display: 'flex', gap: '8px', 'align-items': 'center', font: 'var(--t-2)', color: 'var(--atencion-texto)' }}>
                se aplica al reiniciar el daemon <ReiniciarAhora vivos={p.vivosHost} />
              </span>
            </Show>
          </FilaAjuste>
        </SeccionConfig>

        <SeccionConfig id="contexto" titulo="Carpeta de contexto" sub="la heredan todas las sesiones del workspace">
          <div data-contexto style={{ display: 'flex', 'flex-direction': 'column', gap: '5px' }}>
            <span class="b-campo__etiqueta" style={{ display: 'flex', gap: '6px' }}>Ruta<Vivo /></span>
            <div style={{ display: 'flex', 'align-items': 'center', gap: '10px' }}>
              <Show when={w().carpetaContexto} fallback={<span class="b-vacio">sin carpeta de contexto</span>}>
                <code style={{ font: 'var(--m-base)', color: 'var(--texto)' }}>{w().carpetaContexto}</code>
                <Pildora tono={w().contextoPerdido ? 'atencion' : 'ok'} sans>{w().contextoPerdido ? 'no existe' : 'existe'}</Pildora>
              </Show>
              <span style={{ flex: '1' }} />
              <Boton pequeno onClick={() => setUi('contextoWs', true)}>{w().carpetaContexto ? 'Cambiar carpeta…' : 'Elegir carpeta…'}</Boton>
            </div>
            <Show when={w().contextoPerdido}><span style={{ font: 'var(--t-2)', color: 'var(--atencion-texto)' }}>La carpeta ya no está: las sesiones nuevas arrancan sin contexto y lo dicen en su pestaña.</span></Show>
            <span data-defecto style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>por defecto: ninguna<span style={{ color: 'var(--texto-meta)' }}> · contexto.carpeta</span></span>
          </div>
          <div style={{ display: 'flex', 'flex-direction': 'column', gap: '5px' }}>
            <span class="b-campo__etiqueta" style={{ display: 'flex', gap: '6px' }}>Memoria compartida<Vivo /></span>
            <div style={{ display: 'flex', 'align-items': 'center', gap: '10px' }}>
              <button type="button" role="switch" class="b-interruptor" data-memoria-compartida aria-label="Memoria compartida" aria-checked={w().memoriaCompartida ? 'true' : 'false'}
                disabled={!w().carpetaContexto} onClick={() => fijarMemoriaCompartida(!w().memoriaCompartida)} />
              <span style={{ font: 'var(--t-base)', color: 'var(--texto-2)' }}>{w().memoriaCompartida ? 'las sesiones leen y escriben memoria/ de la carpeta' : 'apagada'}</span>
              <ctx.Aviso />
            </div>
            <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>por defecto: apagada · necesita carpeta de contexto<span style={{ color: 'var(--texto-meta)' }}> · contexto.memoria_compartida</span></span>
          </div>
        </SeccionConfig>

        <SeccionConfig id="memoria" titulo="Memoria" sub="lo que amnesia le da a cada sesión al empezar y con cada mensaje">
          <Show when={memoria()} fallback={<span class="b-vacio">{memoria.loading ? 'cargando…' : 'Este host no da la memoria del workspace.'}</span>}>
            {(m) => (
              <>
                <FilaAjuste vivo ajuste={{ clave: 'memory.per_message', nombre: 'Recuerdos con cada mensaje', defecto: 'conservador' }} ruta={p.ruta}>
                  <Segmentado etiqueta="Recuerdos con cada mensaje" data="por-mensaje" valor={m().por_mensaje} onCambio={(v) => guardarMemoria({ por_mensaje: v })}
                    opciones={[{ v: 'apagado', nombre: 'apagado' }, { v: 'conservador', nombre: 'conservador' }, { v: 'amplio', nombre: 'amplio' }]} />
                </FilaAjuste>
                <FilaAjuste vivo ajuste={{ clave: 'memory.package_chars', nombre: 'Paquete de inicio', defecto: '10.000 caracteres' }} ruta={p.ruta}>
                  <div style={{ display: 'flex', 'align-items': 'center', gap: '8px' }}>
                    <input class="b-entrada b-entrada--mono" data-paquete inputmode="numeric" aria-label="Paquete de inicio en caracteres" value={paquete()} style={{ width: '120px' }}
                      onInput={(e) => setPaquete(e.currentTarget.value.replace(/[^\d]/g, ''))}
                      onKeyDown={(e) => { if (e.key === 'Enter' && !paqueteMal() && Number(paquete()) !== m().paquete_chars) guardarMemoria({ paquete_chars: Number(paquete()) }); }} />
                    <Boton pequeno noDisponible={paqueteMal() || (Number(paquete()) === m().paquete_chars ? 'Sin cambios' : '')} onClick={() => guardarMemoria({ paquete_chars: Number(paquete()) })} atajo="↵">Guardar</Boton>
                  </div>
                  <span style={{ font: 'var(--t-2)', color: paqueteMal() ? 'var(--atencion-texto)' : 'var(--texto-meta)', 'min-height': '16px' }}>{paqueteMal() || 'caracteres'}</span>
                </FilaAjuste>
                <FilaAjuste vivo ajuste={{ clave: 'memory.commits', nombre: 'Commits y tarjetas', defecto: 'invisible', ayuda: 'Visible: el commit lleva el ID de la tarjeta.' }} ruta={p.ruta}>
                  <Segmentado etiqueta="Commits y tarjetas" data="commits" valor={m().commits} onCambio={(v) => guardarMemoria({ commits: v })}
                    opciones={[{ v: 'invisible', nombre: 'invisible' }, { v: 'visible', nombre: 'visible' }]} />
                </FilaAjuste>
                <div style={{ display: 'flex', gap: '8px' }}><mem.Aviso /></div>
              </>
            )}
          </Show>
        </SeccionConfig>

        <SeccionConfig id="tablero" titulo="Tablero y cierre">
          <For each={resto('tablero')}>{(a) => <FilaViva ajuste={a} ruta={p.ruta} vivos={p.vivos} />}</For>
          <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>Las columnas y su rol se cambian desde el propio tablero (P3).</span>
        </SeccionConfig>

        <SeccionConfig id="secrets" titulo="Secrets" sub="tabla ambiente × variable · solo nombres, nunca valores">
          <span class="b-vacio" data-secrets-vacio>El daemon aún no lista los nombres de las variables por ambiente: la tabla (local · arena · qa · prod) llega con esa API.</span>
          <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>Mientras tanto, las variables de la identidad del workspace se fijan en {p.ruta} (identidad.env, rutas a archivos, nunca valores).</span>
        </SeccionConfig>

        <SeccionConfig id="arena" titulo="Arena" sub="una receta por repo · vale para todas sus tarjetas">
          <RecetaArena host={ws()!.host} ws={ws()!.nombre} clave={ws()!.clave} repos={ws()!.repos} ruta={p.ruta} />
          <For each={resto('arena')}>{(a) => <FilaViva ajuste={a} ruta={p.ruta} vivos={p.vivos} />}</For>
        </SeccionConfig>
      </>
    )}</Show>
  );
}

// ---------- Arena · receta por repo (P10 · Q-43) ----------

/** Receta de la arena de un repo: se lee del daemon (propia del workspace o propuesta leyendo el repo) y se
 *  guarda al momento como receta propia (PUT …/entornos/{repo}/manifiesto; nunca escribe en el repo). Lo
 *  que el daemon aún no guarda (levantar al pasar a revisión, recarga) se recuerda en este navegador. */
function RecetaArena(p: { host: string; ws: string; clave: string; repos: string[]; ruta: string }) {
  const [repo, setRepo] = createSignal(p.repos[0] ?? '');
  createEffect(on(() => p.repos.join('\0'), () => { if (!p.repos.includes(repo())) setRepo(p.repos[0] ?? ''); }));
  const [res, { mutate }] = createResource(() => (repo() ? { h: p.host, w: p.ws, r: repo() } : undefined), (k) => api.receta(k.h, k.w, k.r).catch(() => null));
  const g = useGuardado();
  const ef = () => res()?.efectivo;
  const propia = () => !!res()?.propio;
  const guardar = (cambio: Partial<Receta>) => g.guardar(async () => {
    const base = res()!.propio ?? res()!.efectivo;
    mutate(await api.guardarReceta(p.host, p.ws, repo(), { ...base, ...cambio }));
  });
  const aj = () => arena.ajustes(p.host, p.clave, repo());
  const fijar = (a: { alRevisar?: boolean; recarga?: ModoRecarga }) => arena.fijarAjustes(p.host, p.clave, repo(), a);
  const origen = () => {
    const r = res();
    if (!r) return '';
    if (r.propio) return 'receta propia del workspace';
    if (recetaVacia(r.efectivo)) return 'el repo no dice cómo arrancar: nada que proponer';
    return `propuesta leída de ${r.origen === 'ninguno' ? (r.efectivo.stack ?? 'el repo') : r.origen}`;
  };
  const [comando, setComando] = createSignal('');
  const [salud, setSalud] = createSignal('');
  const [puerto, setPuerto] = createSignal('');
  const [seed, setSeed] = createSignal('');
  createEffect(on(ef, (r) => { setComando(r?.comando ?? ''); setSalud(r?.app?.listo ?? ''); setPuerto(r?.app?.puerto ? String(r.app.puerto) : ''); setSeed(r?.datos?.cargar ?? ''); }));
  const puertoMal = () => (puerto() && !(Number(puerto()) > 0 && Number(puerto()) < 65536) ? 'puerto entre 1 y 65535' : '');
  const conApp = (cambio: Partial<NonNullable<Receta['app']>>) => ({ app: { ...(ef()?.app ?? {}), ...cambio } });
  const ENTER = (f: () => void) => (e: KeyboardEvent) => { if (e.key === 'Enter') f(); };

  return (
    <div data-receta-arena style={{ display: 'flex', 'flex-direction': 'column', gap: '16px' }}>
      <div style={{ display: 'flex', 'align-items': 'center', gap: '10px', 'flex-wrap': 'wrap' }}>
        <span class="b-campo__etiqueta" style={{ margin: '0' }}>Receta de</span>
        <Show when={p.repos.length} fallback={<span class="b-vacio">sin repos</span>}>
          <select class="b-entrada" data-receta-repo aria-label="Repo" style={{ width: 'auto', height: '28px' }} value={repo()} onChange={(e) => setRepo(e.currentTarget.value)}>
            <For each={p.repos}>{(r) => <option value={r}>{r}</option>}</For>
          </select>
          <span data-receta-origen style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>{res.loading ? 'leyendo…' : res() === null ? 'el daemon no da la receta de este repo' : origen()}</span>
          <g.Aviso />
        </Show>
      </div>
      <Show when={res()}>
        <FilaAjuste vivo={!!ef()?.comando || !arranque(ef())} detectado={!propia() && !!arranque(ef())} ajuste={{ clave: 'command', nombre: 'Arranque', defecto: 'lo que diga el repo (package.json, Procfile, compose)', ayuda: 'Se ejecuta en el worktree de la tarjeta, con sus variables.' }} ruta={p.ruta}>
          <Show when={!ef()?.compose?.length && !ef()?.devcontainer && !ef()?.receta} fallback={<span data-valor style={{ font: 'var(--m-base)', color: 'var(--texto)' }}>{arranque(ef())}</span>}>
            <div style={{ display: 'flex', gap: '8px', 'align-items': 'center' }}>
              <input class="b-entrada b-entrada--mono" data-receta-comando aria-label="Comando de arranque" value={comando()} placeholder="pnpm dev" style={{ 'max-width': '360px' }}
                onInput={(e) => setComando(e.currentTarget.value)} onKeyDown={ENTER(() => comando().trim() !== (ef()?.comando ?? '') && guardar({ comando: comando().trim(), nivel: Math.max(1, ef()?.nivel ?? 1) }))} />
              <Boton pequeno noDisponible={comando().trim() === (ef()?.comando ?? '') ? 'Sin cambios' : ''} atajo="↵" onClick={() => guardar({ comando: comando().trim(), nivel: Math.max(1, ef()?.nivel ?? 1) })}>Guardar</Boton>
            </div>
          </Show>
        </FilaAjuste>
        <FilaAjuste vivo ajuste={{ clave: 'app.port', nombre: 'Puerto', defecto: 'lo pone amnesia · $PORT (rango 4700–4799)', ayuda: 'La app debe leer PORT; si no, puerto fijo y una arena a la vez.' }} ruta={p.ruta}>
          <div style={{ display: 'flex', gap: '8px', 'align-items': 'center' }}>
            <input class="b-entrada b-entrada--mono" data-receta-puerto inputmode="numeric" aria-label="Puerto fijo" placeholder="$PORT" value={puerto()} style={{ width: '110px' }}
              onInput={(e) => setPuerto(e.currentTarget.value.replace(/[^\d]/g, ''))}
              onKeyDown={ENTER(() => !puertoMal() && guardar(conApp({ puerto: Number(puerto()) || undefined })))} />
            <Boton pequeno noDisponible={puertoMal() || (Number(puerto() || 0) === (ef()?.app?.puerto ?? 0) ? 'Sin cambios' : '')} atajo="↵" onClick={() => guardar(conApp({ puerto: Number(puerto()) || undefined }))}>Guardar</Boton>
          </div>
          <span style={{ font: 'var(--t-2)', color: puertoMal() ? 'var(--atencion-texto)' : 'var(--texto-meta)' }}>{puertoMal() || (puerto() ? 'fijo' : 'vacío = lo pone amnesia')}</span>
        </FilaAjuste>
        <FilaAjuste vivo ajuste={{ clave: 'app.ready', nombre: 'Salud', defecto: '«cuando el puerto responda» · tiempo máximo de arranque 90 s' }} ruta={p.ruta}>
          <div style={{ display: 'flex', gap: '8px', 'align-items': 'center' }}>
            <span style={{ font: 'var(--m-base)', color: 'var(--texto-meta)' }}>GET</span>
            <input class="b-entrada b-entrada--mono" data-receta-salud aria-label="Ruta de salud" placeholder="/health" value={salud()} style={{ 'max-width': '220px' }}
              onInput={(e) => setSalud(e.currentTarget.value)} onKeyDown={ENTER(() => guardar(conApp({ listo: salud().trim() || undefined })))} />
            <Boton pequeno noDisponible={salud().trim() === (ef()?.app?.listo ?? '') ? 'Sin cambios' : ''} atajo="↵" onClick={() => guardar(conApp({ listo: salud().trim() || undefined }))}>Guardar</Boton>
          </div>
        </FilaAjuste>
        <FilaAjuste vivo ajuste={{ clave: 'data', nombre: 'Datos', defecto: 'lo que diga el repo', ayuda: 'Propia: una base por arena, aislada, se destruye con ella · compartir: arranca al instante, las ramas se pisan · nunca datos de qa ni prod.' }} ruta={p.ruta}>
          <Segmentado etiqueta="Datos de la arena" data="receta-datos" valor={modoDatos(ef())}
            onCambio={(v) => { if (v === 'ninguno') void guardar({ datos: null }); else if (v === 'propia' && res()!.borrador.datos) void guardar({ datos: res()!.borrador.datos }); }}
            opciones={[{ v: 'ninguno', nombre: 'Ninguno' }, { v: 'propia', nombre: 'Base propia + seed' }, { v: 'compartir', nombre: 'Compartir la local' }]} />
          <Show when={!res()!.borrador.datos && modoDatos(ef()) === 'ninguno'}>
            <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>El repo no declara un servicio de datos: «Base propia» necesita uno en su compose.</span>
          </Show>
          <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>«Compartir la local» aún no lo sabe hacer el daemon.</span>
          <Show when={modoDatos(ef()) === 'propia'}>
            <div style={{ display: 'flex', gap: '8px', 'align-items': 'center' }}>
              <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>seed</span>
              <input class="b-entrada b-entrada--mono" data-receta-seed aria-label="Comando de seed" placeholder="pnpm db:seed" value={seed()} style={{ 'max-width': '280px' }}
                onInput={(e) => setSeed(e.currentTarget.value)} onKeyDown={ENTER(() => guardar({ datos: { ...ef()!.datos, cargar: seed().trim() || undefined } }))} />
              <Boton pequeno noDisponible={seed().trim() === (ef()?.datos?.cargar ?? '') ? 'Sin cambios' : ''} atajo="↵" onClick={() => guardar({ datos: { ...ef()!.datos, cargar: seed().trim() || undefined } })}>Guardar</Boton>
            </div>
          </Show>
        </FilaAjuste>
        <div data-receta-variables style={{ display: 'flex', 'flex-direction': 'column', gap: '6px' }}>
          <span class="b-campo__etiqueta">Variables que recibe</span>
          <div style={fichas}>
            <For each={variablesGeneradas(ef())}>{(v) => <span style={{ ...ficha, color: 'var(--primario-texto)' }}>{v}</span>}</For>
            <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>+ las de Secrets › arena</span>
          </div>
          <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>Azul: las genera amnesia por arena. Lo que falte se dice en ámbar y la arena arranca igual. Nunca datos de qa ni prod.</span>
        </div>
        <div style={{ display: 'flex', 'flex-direction': 'column', gap: '16px', 'padding-top': '4px' }}>
          <span class="b-campo__etiqueta">Cuándo</span>
          <FilaAjuste vivo ajuste={{ clave: 'arena.levantar_al_pasar_a_revision', nombre: 'Levantar sola al pasar a revisión', defecto: 'apagado: solo a mano o cuando el agente la pide', ayuda: 'Por ahora se recuerda en este navegador y solo actúa con amnesia abierta.' }} ruta={p.ruta}>
            <Segmentado etiqueta="Levantar sola al pasar a revisión" data="receta-al-revisar" valor={aj().alRevisar ? 'si' : 'no'} onCambio={(v) => fijar({ alRevisar: v === 'si' })}
              opciones={[{ v: 'no', nombre: 'apagado' }, { v: 'si', nombre: 'encendido' }]} />
          </FilaAjuste>
          <FilaAjuste ajuste={{ clave: 'arena.apagar_sin_visitas', nombre: 'Apagar sin visitas ni peticiones tras', defecto: '4 h' }} ruta={p.ruta}>
            <Segmentado etiqueta="Apagar sin visitas" valor="4h" noDisponible="El daemon aún no apaga arenas por inactividad desde un ajuste"
              opciones={[{ v: '1h', nombre: '1 h' }, { v: '4h', nombre: '4 h' }, { v: '12h', nombre: '12 h' }, { v: 'nunca', nombre: 'nunca' }]} />
          </FilaAjuste>
          <FilaAjuste vivo ajuste={{ clave: 'arena.recarga', nombre: 'Recargar la vista', defecto: 'al terminar el turno del agente', ayuda: 'Por ahora se recuerda en este navegador.' }} ruta={p.ruta}>
            <Segmentado etiqueta="Recargar la vista" data="receta-recarga" valor={aj().recarga} onCambio={(v) => fijar({ recarga: v })}
              opciones={[{ v: 'turno', nombre: 'al terminar el turno del agente' }, { v: 'mano', nombre: 'a mano' }]} />
          </FilaAjuste>
          <div style={{ display: 'flex', 'align-items': 'center', gap: '10px' }}>
            <Boton pequeno variante="secundaria" noDisponible="El daemon aún no levanta una arena de prueba con la rama base">Probar receta</Boton>
            <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>levanta una arena de prueba con la rama base y la destruye al terminar</span>
          </div>
        </div>
      </Show>
    </div>
  );
}

// ---------- Integraciones ----------

function PestanaIntegraciones(p: { datos?: Awaited<ReturnType<typeof api.integraciones>>; cargando: boolean; probar: () => void; host: string; ws: string }) {
  const lista = createMemo(() => Object.entries(p.datos?.integraciones ?? {})
    .filter((x): x is [string, Integracion] => !!x[1])
    .sort(([, a], [, b]) => Number(b.disponible) - Number(a.disponible)));
  return (
    <>
      <SeccionConfig id="herramientas" titulo="Integraciones" sub={`en ${p.host || 'este host'} · el daemon actúa con tus credenciales`}>
        <div style={{ display: 'flex', 'align-items': 'center', gap: '10px' }}>
          <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)', flex: '1' }}>{p.datos?.detectado ? `detectado ${hace(p.datos.detectado)}` : ''}</span>
          <Boton pequeno cargando={p.cargando && 'Probando…'} onClick={() => p.probar()}>Probar de nuevo</Boton>
        </div>
        <For each={lista()} fallback={<span class="b-vacio">{p.cargando ? 'cargando…' : 'sin integraciones detectadas en este host'}</span>}>{([id, i]) => (
          <div data-integracion={id} class="cfg-tarjeta">
            <div style={{ display: 'flex', 'align-items': 'center', gap: '10px' }}>
              <span class="cfg-tarjeta__titulo">{NOMBRE_INTEGRACION[id] ?? id}</span>
              <Pildora tono={i.disponible ? 'ok' : 'neutra'} sans>{i.disponible ? 'disponible' : 'no disponible'}</Pildora>
            </div>
            <Show when={i.url}><span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>{i.url}</span></Show>
            <Show when={!i.disponible && i.motivo}><span style={{ font: 'var(--t-2)', color: 'var(--texto-2)', 'line-height': '1.45' }}>{i.motivo}</span></Show>
          </div>
        )}</For>
        <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>Lo que no está se degrada con su camino: sin kip, los secrets se leen de .env; sin pm, amnesia arranca los procesos por su cuenta.</span>
      </SeccionConfig>
      <SeccionConfig id="github" titulo="GitHub" sub={p.datos?.workspace ? `para el workspace ${p.datos.workspace}` : `en ${p.host || 'este host'}`}>
        <Show when={p.datos} fallback={<span class="b-vacio">{p.cargando ? 'preguntando a gh…' : 'sin respuesta del daemon'}</span>}>
          <Show when={p.datos?.github} fallback={<span class="b-vacio">Este daemon no informa de GitHub: es de una versión anterior.</span>}>
            {(g) => <GitHubIntegracion g={g()} host={p.host} ws={p.datos?.workspace ?? ''} cargando={p.cargando} probar={p.probar} />}
          </Show>
        </Show>
      </SeccionConfig>
    </>
  );
}

/** Estado de GitHub de un workspace: gh, la configuración que usa, sus cuentas y qué hacer si falta algo. */
function GitHubIntegracion(p: { g: EstadoGitHub; host: string; ws: string; cargando: boolean; probar: () => void }) {
  const [abriendo, setAbriendo] = createSignal(false);
  const [error, setError] = createSignal('');
  const conSesion = () => p.g.cuentas.some((c) => c.valida);
  const estadoGH = (): { texto: string; tono: TonoPildora } => {
    if (!p.g.instalado) return { texto: 'gh no instalado', tono: 'neutra' };
    if (conSesion()) return { texto: 'conectada', tono: 'ok' };
    if (p.g.error) return { texto: 'sin respuesta', tono: 'atencion' };
    if (p.g.cuentas.length) return { texto: 'token caducado', tono: 'error' };
    return { texto: 'sin sesión', tono: 'atencion' };
  };
  const configuracion = () => (p.g.config_dir ? `${p.g.config_dir} (la del workspace)` : 'la de siempre de gh (~/.config/gh)');
  const comando = () => `${p.g.config_dir ? `GH_CONFIG_DIR=${p.g.config_dir} ` : ''}gh auth login`;
  const iniciar = async () => {
    setError(''); setAbriendo(true);
    try {
      const t = await api.loginGitHub(p.host, p.ws || undefined);
      verTerminal({ host: p.host, id: t.id, clave: claveTerminal(p.host, t.id), cmd: t.cmd, estado: t.estado });
    } catch (e) { setError(textoError(e)); } finally { setAbriendo(false); }
  };
  return (
    <div data-github={estadoGH().texto} style={{ display: 'flex', 'flex-direction': 'column', gap: '10px' }}>
      <div data-integracion="github" class="cfg-tarjeta">
        <div style={{ display: 'flex', 'align-items': 'center', gap: '10px' }}>
          <span class="cfg-tarjeta__titulo">GitHub{p.g.version ? <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)', 'margin-left': '8px' }}>gh {p.g.version}</span> : null}</span>
          <Pildora tono={estadoGH().tono} sans>{estadoGH().texto}</Pildora>
          <Boton pequeno cargando={p.cargando && 'Probando…'} onClick={() => p.probar()}>Probar de nuevo</Boton>
        </div>
        <Show when={p.g.instalado}>
          <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>configuración: <code style={{ font: 'var(--m-meta)' }}>{configuracion()}</code></span>
        </Show>
        <For each={p.g.cuentas}>{(c) => (
          <div data-cuenta-github={c.login || c.host} style={{ display: 'flex', 'flex-wrap': 'wrap', 'align-items': 'baseline', gap: '4px 10px' }}>
            <span style={{ font: 'var(--t-base)', color: c.valida ? 'var(--texto)' : 'var(--error-texto)' }}>{c.login || 'cuenta'} <span style={{ color: 'var(--texto-meta)' }}>@ {c.host}</span></span>
            <Show when={c.activa && p.g.cuentas.length > 1}><Pildora sans>activa</Pildora></Show>
            <Show when={c.protocolo}><span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>git por {c.protocolo}</span></Show>
            <Show when={c.scopes?.length}><span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }} title="Permisos del token">{c.scopes!.join(' · ')}</span></Show>
            <Show when={!c.valida && c.error}><span style={{ font: 'var(--t-2)', color: 'var(--error-texto)', 'flex-basis': '100%' }}>{c.error}</span></Show>
          </div>
        )}</For>
        <Show when={p.g.sin_detalle && conSesion()}>
          <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>Este gh es antiguo y no dice con qué cuenta: actualízalo para verla aquí.</span>
        </Show>
        <Show when={p.g.error}><span style={{ font: 'var(--t-2)', color: 'var(--atencion-texto)', 'line-height': '1.45' }}>No se pudo preguntar a gh: {p.g.error}</span></Show>
      </div>
      <Show when={!p.g.instalado}>
        <span data-github-paso style={{ font: 'var(--t-base)', color: 'var(--texto-2)', 'line-height': '1.5' }}>
          Instala la CLI de GitHub en este host (<a href="https://cli.github.com" target="_blank" rel="noopener noreferrer">cli.github.com</a>) y pulsa «Probar de nuevo». Después podrás iniciar sesión desde aquí.
        </span>
      </Show>
      <Show when={p.g.instalado && !conSesion()}>
        <div data-github-paso style={{ display: 'flex', 'flex-direction': 'column', gap: '6px' }}>
          <div style={{ display: 'flex', 'align-items': 'center', gap: '10px' }}>
            <Boton variante="primaria" pequeno cargando={abriendo() && 'Abriendo…'} onClick={() => void iniciar()} data-github-login>Iniciar sesión en GitHub…</Boton>
            <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>o en tu terminal: <code style={{ font: 'var(--m-meta)' }}>{comando()}</code></span>
          </div>
          <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)', 'line-height': '1.45' }}>
            Se abre una terminal con «gh auth login»: elige GitHub.com, el protocolo con que clonas (HTTPS o SSH) y entra con el navegador. Al terminar, pulsa «Probar de nuevo».
          </span>
        </div>
      </Show>
      <Show when={p.g.instalado && conSesion()}>
        <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>
          ¿Otra cuenta? <button type="button" class="pr-enlace" data-github-login onClick={() => void iniciar()}>Iniciar sesión con otra</button>{p.g.config_dir ? '' : ' · para separar la del trabajo, fija gh_config_dir en la identidad del workspace'}
        </span>
      </Show>
      <Show when={error()}><span style={{ font: 'var(--t-2)', color: 'var(--error-texto)' }}>{error()}</span></Show>
      <Show when={!conSesion()}>
        <div data-github-pierde style={{ display: 'flex', 'flex-direction': 'column', gap: '4px' }}>
          <span class="b-campo__etiqueta">Sin gh con sesión no funciona</span>
          <For each={p.g.pierde}>{(x) => <span style={{ font: 'var(--t-2)', color: 'var(--texto-2)' }}>· {x}</span>}</For>
          <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)', 'line-height': '1.45' }}>git (commit, push, pull) no depende de esto: usa tu llave SSH o las credenciales de git (que pueden ser las de gh si lo configuraste por HTTPS).</span>
        </div>
      </Show>
    </div>
  );
}

// ---------- Cuenta ----------

function PestanaCuenta() {
  const [permiso, setPermiso] = createSignal(typeof Notification === 'undefined' ? 'no disponible' : Notification.permission);
  const textoPermiso = () => ({ granted: 'Permitidas · sin detalle sensible', denied: 'Bloqueadas en el navegador', default: 'Sin decidir' } as Record<string, string>)[permiso()] ?? 'No disponibles en este navegador';
  const red = () => !['localhost', '127.0.0.1', '::1', '[::1]'].includes(location.hostname) && !location.hostname.endsWith('.localhost');
  return (
    <>
      <SeccionConfig id="persona" titulo="Persona">
        <div data-cuenta style={{ display: 'flex', 'align-items': 'center', gap: '12px' }}>
          <Avatar persona={yo() || '?'} grande />
          <div style={{ display: 'flex', 'flex-direction': 'column', gap: '4px' }}>
            <span class="cfg-persona">{yo() || '—'}</span>
            <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>
              esta sesión actúa como <code style={{ font: 'var(--m-meta)' }}>{yo() || '—'}</code>, usuario del sistema · {red() ? 'abierta desde la red' : 'entraste con «amnesia open»'}
            </span>
          </div>
        </div>
        <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>Al activar allow_network (Host › Red) se crea la primera persona con contraseña; las demás entran con un enlace de invitación de un solo uso.</span>
      </SeccionConfig>
      <SeccionConfig id="preferencias" titulo="Preferencias">
        <div style={{ display: 'grid', 'grid-template-columns': '1fr 1fr', gap: '16px 20px' }}>
          <FilaPref nombre="Idioma" valor="Español" />
          <FilaPref nombre="Tema" valor="Oscuro" nota="claro: pronto" />
        </div>
        <div data-notificaciones style={{ display: 'flex', 'flex-direction': 'column', gap: '5px' }}>
          <span class="b-campo__etiqueta">Notificaciones del sistema</span>
          <div style={{ display: 'flex', 'align-items': 'center', gap: '10px' }}>
            <span style={{ font: 'var(--t-base)', color: 'var(--texto)' }}>{textoPermiso()}</span>
            <Show when={permiso() === 'default'}>
              <Boton pequeno onClick={async () => setPermiso(await Notification.requestPermission())}>Permitir…</Boton>
            </Show>
          </div>
          <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>Nunca llevan el comando ni el texto de la pregunta. Se cambian en el navegador.</span>
        </div>
      </SeccionConfig>
      <SeccionConfig id="sesiones" titulo="Sesiones abiertas">
        <div style={{ display: 'flex', 'align-items': 'center', gap: '10px', font: 'var(--t-base)' }}>
          <span style={{ color: 'var(--ok)' }}>●</span>
          <span style={{ color: 'var(--texto)', flex: '1' }}>Esta ventana</span>
          <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>{location.host}</span>
        </div>
        <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>Este navegador tiene sesión durante 30 días desde «amnesia open». Cerrarla obliga a volver a entrar con ese comando.</span>
        <div><Boton pequeno variante="plana" onClick={async () => { await api.salirAcceso().catch(() => undefined); window.location.reload(); }}>Cerrar la sesión de este navegador</Boton></div>
      </SeccionConfig>
    </>
  );
}

function FilaPref(p: { nombre: string; valor: string; nota?: string }) {
  return (
    <div style={{ display: 'flex', 'flex-direction': 'column', gap: '5px' }}>
      <span class="b-campo__etiqueta">{p.nombre}</span>
      <span style={{ font: 'var(--t-base)', color: 'var(--texto)' }}>{p.valor}<Show when={p.nota}><span style={{ color: 'var(--texto-meta)' }}> · {p.nota}</span></Show></span>
    </div>
  );
}

// ---------- Entornos: dónde corre amnesia, vínculos y acceso ----------

/** Qué puede hacer el asistente de la Terminal general en un workspace (general_access). */
export const NIVELES_GENERAL: { valor: string; nombre: string; nota: string }[] = [
  { valor: 'full', nombre: 'Todo', nota: 'Lee código y memoria, ejecuta en los worktrees de sus tarjetas y le pide trabajo a sus hilos.' },
  { valor: 'delegate', nombre: 'Solo delegar', nota: 'Le pide trabajo a los hilos del workspace (con su cuenta) y recibe el resultado; no lee el código.' },
  { valor: 'view', nombre: 'Solo ver', nota: 'Ve tableros, tarjetas y su estado. Nada más.' },
  { valor: 'none', nombre: 'Nada', nota: 'Para el asistente, este workspace no existe.' },
];

function copiarTexto(t: string, aviso: string) {
  void navigator.clipboard?.writeText(t).then(() => avisos.avisar({ glifo: '✓', texto: aviso }), () => { /* sin portapapeles */ });
}

function PestanaEntornos() {
  const hosts = createMemo(() => [...datos.foto.hosts].sort((a, b) => Number(b.propio) - Number(a.propio) || a.host.localeCompare(b.host)));
  const [vinculos, { refetch: releerVinculos }] = createResource(() => api.vinculos().catch((e) => (e instanceof ErrorAPI && e.sinRuta ? null : Promise.reject(e))));
  const esOrquestador = () => vinculos() !== null && !vinculos.error;
  const [sugerencias, { refetch: releerSugerencias }] = createResource(esOrquestador, (si) => (si ? api.sugerenciasVinculos().catch(() => []) : Promise.resolve([])));
  const [concedidos, { refetch: releerConcedidos }] = createResource(() => api.concedidos().catch(() => []));
  const [acceso] = createResource(() => api.yoAcceso().catch(() => undefined));

  const [codigo, setCodigo] = createSignal('');
  const [etiqueta, setEtiqueta] = createSignal('');
  const [vinculando, setVinculando] = createSignal(false);
  const [errVincular, setErrVincular] = createSignal('');
  // Recién vinculado: se pregunta qué puede hacer allí el asistente (general_access del host).
  const [recien, setRecien] = createSignal<string | null>(null);
  const [nivel, setNivel] = createSignal('full');
  const [guardandoNivel, setGuardandoNivel] = createSignal(false);

  const [nombreDado, setNombreDado] = createSignal('orquestador');
  const [alcanceDado, setAlcanceDado] = createSignal<'control' | 'view'>('control');
  const [codigoDado, setCodigoDado] = createSignal('');

  const vincular = async () => {
    if (!codigo().trim() || vinculando()) return;
    setErrVincular(''); setVinculando(true);
    try {
      const r = await api.agregarVinculo(codigo().trim(), etiqueta().trim());
      setCodigo(''); setEtiqueta(''); setRecien(r.host); setNivel('full');
      avisos.avisar({ glifo: '✓', texto: `Vinculado con ${r.host} (alcance ${r.alcance === 'view' ? 'solo ver' : 'control'})` });
      void releerVinculos(); void releerSugerencias();
    } catch (e) { setErrVincular(textoError(e)); } finally { setVinculando(false); }
  };
  const guardarNivel = async () => {
    const h = recien();
    if (!h) return;
    setGuardandoNivel(true);
    try {
      await api.cambiarAjustesHost(h, { general_access: nivel() === 'full' ? null : nivel() });
      avisos.avisar({ glifo: '✓', texto: `En ${nombreHost(h)}, el asistente puede: ${NIVELES_GENERAL.find((n) => n.valor === nivel())?.nombre.toLowerCase()}` });
      setRecien(null);
    } catch (e) { avisos.avisar({ glifo: '✕', texto: `No se guardó en ${h}: ${textoError(e)}. Cámbialo en sus workspaces (Workspace › Terminal general).` }); } finally { setGuardandoNivel(false); }
  };
  const olvidar = async (host: string) => {
    if (!window.confirm(`¿Olvidar el vínculo con ${nombreHost(host)}? Dejará de verse aquí. Para invalidarlo también allí: «amnesia link revoke» en ese entorno.`)) return;
    try { await api.quitarVinculo(host); void releerVinculos(); void releerSugerencias(); } catch (e) { avisos.avisar({ glifo: '✕', texto: textoError(e) }); }
  };
  const renombrar = async (host: string, actual: string) => {
    const n = window.prompt(`Nombre para mostrar de ${host} (vacío = ${host})`, actual);
    if (n === null) return;
    try { await api.etiquetarVinculo(host, n); void releerVinculos(); } catch (e) { avisos.avisar({ glifo: '✕', texto: textoError(e) }); }
  };
  const darAcceso = async () => {
    try {
      const r = await api.crearConcedido(nombreDado().trim().toLowerCase(), alcanceDado());
      setCodigoDado(r.codigo); void releerConcedidos();
    } catch (e) { avisos.avisar({ glifo: '✕', texto: textoError(e) }); }
  };
  const revocar = async (c: ConcedidoDTO) => {
    if (!window.confirm(`¿Revocar el vínculo «${c.nombre}»? Ese orquestador deja de poder ver y manejar este entorno.`)) return;
    try { await api.revocarConcedido(c.id); void releerConcedidos(); } catch (e) { avisos.avisar({ glifo: '✕', texto: textoError(e) }); }
  };
  const vinculoDe = (host: string) => vinculos()?.find((v) => v.host === host);
  // Revisión de aislamiento de cada entorno despierto (un vínculo de solo ver no la deja: se omite).
  const [aislamiento] = createResource(() => hosts().filter((h) => h.estado === 'despierto' && h.alcance !== 'view').map((h) => h.host).join(','),
    async (lista) => {
      const out: Record<string, HallazgoAislamiento[]> = {};
      await Promise.all(lista.split(',').filter(Boolean).map(async (h) => { out[h] = await api.aislamiento(h).catch(() => []); }));
      return out;
    });
  // Rangos de puertos que se pisan: los entornos de una misma máquina comparten el loopback.
  const choques = createMemo(() => {
    const rs = datos.foto.hosts.flatMap((h) => (h.workspaces ?? []).filter((w) => w.puertos).map((w) => ({ quien: `${h.etiqueta || h.host}/${w.nombre}`, r: w.puertos! })));
    const out: string[] = [];
    for (let i = 0; i < rs.length; i++) for (let j = i + 1; j < rs.length; j++) {
      if (rs[i].r[0] <= rs[j].r[1] && rs[j].r[0] <= rs[i].r[1]) out.push(`${rs[i].quien} (${rs[i].r[0]}–${rs[i].r[1]}) y ${rs[j].quien} (${rs[j].r[0]}–${rs[j].r[1]})`);
    }
    return out;
  });

  return (
    <>
      <SeccionConfig id="entornos" titulo="Entornos" sub="dónde corre amnesia: este usuario, otros usuarios del equipo, distros WSL">
        <div data-entornos style={{ display: 'flex', 'flex-direction': 'column', gap: '8px' }}>
          <For each={hosts()}>{(h) => (
            <div class="cfg-tarjeta" data-entorno={h.host}>
              <div style={{ display: 'flex', 'align-items': 'center', gap: '10px' }}>
                <span style={{ color: h.estado === 'despierto' ? 'var(--ok)' : 'var(--texto-meta)' }} aria-label={h.estado} role="img">●</span>
                <span class="cfg-tarjeta__titulo" style={{ flex: '1' }}>{h.etiqueta || h.host}<Show when={h.etiqueta}> <code style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>{h.host}</code></Show></span>
                <Pildora>{tipoEntorno(h)}</Pildora>
                <Show when={h.vinculado}><Pildora>{h.alcance === 'view' ? 'solo ver' : 'control'}</Pildora></Show>
                <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>{h.version ?? ''}</span>
              </div>
              <Show when={h.error}><span class="h-error" style={{ font: 'var(--t-2)' }}>{h.error}</span></Show>
              <For each={aislamiento()?.[h.host] ?? []}>{(x) => (
                <div data-hallazgo={x.clave} style={{ display: 'flex', 'flex-direction': 'column', gap: '2px', font: 'var(--t-2)' }}>
                  <span style={{ color: x.nivel === 'riesgo' ? 'var(--atencion-texto)' : 'var(--texto-2)' }}>{x.nivel === 'riesgo' ? '▲ ' : '· '}{x.texto}</span>
                  <Show when={x.arreglo}><span style={{ color: 'var(--texto-meta)' }}>{x.arreglo}</span></Show>
                </div>
              )}</For>
              <Show when={!h.propio && vinculoDe(h.host)}>
                <div style={{ display: 'flex', gap: '8px' }}>
                  <Boton pequeno variante="plana" onClick={() => void renombrar(h.host, h.etiqueta ?? '')}>Renombrar</Boton>
                  <Boton pequeno variante="plana" onClick={() => void olvidar(h.host)}>Olvidar</Boton>
                </div>
              </Show>
            </div>
          )}</For>
        </div>
        <Show when={choques().length}>
          <div data-choques-puertos style={{ display: 'flex', 'flex-direction': 'column', gap: '2px', font: 'var(--t-2)' }}>
            <span style={{ color: 'var(--atencion-texto)' }}>Rangos de puertos que se pisan (los entornos de una máquina comparten el loopback):</span>
            <For each={choques()}>{(c) => <span style={{ color: 'var(--texto-2)' }}>{c}</span>}</For>
          </div>
        </Show>
      </SeccionConfig>

      <SeccionConfig id="vincular" titulo="Vincular un entorno" sub="otro usuario de este equipo, una distro, un contenedor…">
        <Show when={esOrquestador()} fallback={
          <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>Este daemon no es el orquestador: los vínculos se añaden en el que reúne todo (<code>peers.orchestrator: true</code> en su config.yaml).</span>
        }>
          <ol class="cfg-pasos" style={{ margin: '0', 'padding-left': '18px', display: 'flex', 'flex-direction': 'column', gap: '10px', font: 'var(--t-base)', color: 'var(--texto-2)' }}>
            <li>En el otro entorno, con amnesia en marcha, ejecuta <code>amnesia link create</code> <Boton pequeno variante="enlace" onClick={() => copiarTexto('amnesia link create', 'Orden copiada')}>copiar</Boton>. Con <code>--scope view</code> este orquestador solo verá tableros y estado.</li>
            <li>Pega aquí el código que imprime:
              <div class="h-linea" style={{ 'margin-top': '6px' }}>
                <input data-codigo-vinculo class="b-entrada b-entrada--mono" value={codigo()} onInput={(e) => { setCodigo(e.currentTarget.value); setErrVincular(''); }} placeholder="amnesia-link-v1.…" />
                <input class="b-entrada" style={{ 'max-width': '180px' }} value={etiqueta()} onInput={(e) => setEtiqueta(e.currentTarget.value)} placeholder="nombre (opcional)" />
                <Boton variante="primaria" disabled={!codigo().trim()} cargando={vinculando() && 'Vinculando'} onClick={() => void vincular()}>Vincular</Boton>
              </div>
              <Show when={errVincular()}><span class="h-error" data-error-vinculo style={{ font: 'var(--t-2)' }}>{errVincular()}</span></Show>
            </li>
          </ol>
          <Show when={(sugerencias() ?? []).length > 0}>
            <div data-sugerencias style={{ display: 'flex', 'flex-direction': 'column', gap: '4px', font: 'var(--t-2)', color: 'var(--texto-meta)' }}>
              <span>En este equipo responden daemons sin vincular:</span>
              <For each={sugerencias()}>{(s) => <span><code>{s.host}</code> · {s.url.replace('http://', '')}{s.version ? ` · ${s.version}` : ''}</span>}</For>
            </div>
          </Show>
          <Show when={recien()}>
            <div data-nivel-general class="cfg-tarjeta" style={{ display: 'flex', 'flex-direction': 'column', gap: '8px' }}>
              <span class="cfg-tarjeta__titulo">¿Qué puede hacer el asistente de la Terminal general en {nombreHost(recien()!)}?</span>
              <For each={NIVELES_GENERAL}>{(n) => (
                <label style={{ display: 'flex', gap: '8px', 'align-items': 'baseline', font: 'var(--t-base)', color: 'var(--texto)' }}>
                  <input type="radio" name="nivel-general" value={n.valor} checked={nivel() === n.valor} onChange={() => setNivel(n.valor)} />
                  <span><b>{n.nombre}</b> <span style={{ color: 'var(--texto-meta)', font: 'var(--t-2)' }}>— {n.nota}</span></span>
                </label>
              )}</For>
              <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>Vale para sus workspaces que no digan otra cosa; cada uno se cambia después en Workspace › Terminal general.</span>
              <div style={{ display: 'flex', gap: '8px' }}>
                <Boton variante="primaria" cargando={guardandoNivel() && 'Guardando'} onClick={() => void guardarNivel()}>Guardar</Boton>
                <Boton variante="plana" onClick={() => setRecien(null)}>Dejar «Todo»</Boton>
              </div>
            </div>
          </Show>
        </Show>
      </SeccionConfig>

      <SeccionConfig id="acceso" titulo="Acceso a este entorno" sub={acceso()?.modo === 'permissive' ? 'modo permisivo: la API acepta peticiones sin credencial' : 'la API pide credencial'}>
        <Show when={acceso()?.modo === 'permissive'}>
          <span class="h-error" style={{ font: 'var(--t-2)' }}>auth: permissive en config.yaml. Úsalo solo mientras actualizas clientes y vuelve a enforce.</span>
        </Show>
        <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>Orquestadores a los que este entorno dejó entrar. Revocar corta su acceso al momento.</span>
        <div data-concedidos style={{ display: 'flex', 'flex-direction': 'column', gap: '6px' }}>
          <For each={concedidos() ?? []} fallback={<span class="b-vacio">ninguno</span>}>{(c) => (
            <div style={{ display: 'flex', 'align-items': 'center', gap: '10px', font: 'var(--t-base)' }}>
              <span style={{ flex: '1', color: 'var(--texto)' }}>{c.nombre} <code style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>{c.id}</code></span>
              <Pildora>{c.alcance === 'view' ? 'solo ver' : 'control'}</Pildora>
              <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>{c.ultimo_uso ? `usado ${hace(c.ultimo_uso)}` : 'sin usar'}</span>
              <Boton pequeno variante="plana" onClick={() => void revocar(c)}>Revocar</Boton>
            </div>
          )}</For>
        </div>
        <div class="h-linea">
          <input class="b-entrada" style={{ 'max-width': '200px' }} value={nombreDado()} onInput={(e) => setNombreDado(e.currentTarget.value)} placeholder="a quién (p. ej. personal)" />
          <select class="b-entrada" style={{ 'max-width': '140px' }} value={alcanceDado()} onChange={(e) => setAlcanceDado(e.currentTarget.value as 'control' | 'view')}>
            <option value="control">control</option>
            <option value="view">solo ver</option>
          </select>
          <Boton onClick={() => void darAcceso()}>Dar acceso…</Boton>
        </div>
        <Show when={codigoDado()}>
          <div data-codigo-dado style={{ display: 'flex', 'flex-direction': 'column', gap: '6px' }}>
            <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>Pégalo en el orquestador (Configuración › Entornos, o <code>amnesia link add</code>). Lleva un token: no lo compartas.</span>
            <pre class="h-orden">{codigoDado()}</pre>
            <div style={{ display: 'flex', gap: '8px' }}>
              <Boton pequeno onClick={() => copiarTexto(codigoDado(), 'Código copiado')}>Copiar</Boton>
              <Boton pequeno variante="plana" onClick={() => setCodigoDado('')}>Ocultar</Boton>
            </div>
          </div>
        </Show>
      </SeccionConfig>
    </>
  );
}
