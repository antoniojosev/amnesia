// Columna izquierda de la superficie Git, como el control de código de VS Code:
// cabecera de rama, caja de commit con su menú, secciones con acciones al pasar
// el ratón (preparar, quitar, descartar), stashes, historial desplegable y pie
// de sincronización.
import { For, Show, createResource, createSignal, onMount, type JSX, createEffect } from 'solid-js';
import type { AccionGit, CambioGit, CommitGit, DetalleCommitGit, EstadoGit, PreguntaGit } from '../../../lib/api';
import { textoDiff } from '../../../componentes/comunes';
import { Boton, Menu, type ItemMenu } from '../../../componentes/base';
import { Vacio } from '../comun';
import { partirRuta, relativa } from './diff';

const VERDE = 'var(--ok)', ROJO = 'var(--error)', AMBAR = 'var(--atencion)';
const colorTipo = (t: string) => (t === 'A' || t === 'U' ? VERDE : t === 'D' ? ROJO : AMBAR);

export interface Seleccion {
  ruta: string; sinSeguimiento: boolean; preparado: boolean;
  /** Archivo de un commit del historial: su hash y su cambio. */
  commit?: string; cambio?: CambioGit;
  /** Commit que no está en el historial de la rama (p. ej. ya fusionado), abierto desde la pestaña PR. */
  externo?: boolean;
}

/** Lo que la superficie pide a Git.tsx: la acción y, si es destructiva, la pregunta a confirmar. */
export type Hacer = (a: AccionGit, confirmar?: string) => Promise<boolean>;

const rutasDe = (c: CambioGit) => (c.origen ? [c.ruta, c.origen] : [c.ruta]);

function BotonIcono(p: { titulo: string; onClick: () => void; deshabilitado?: boolean; children: JSX.Element }) {
  return (
    <button class="g-btn" title={p.titulo} aria-label={p.titulo} disabled={p.deshabilitado}
      onClick={(ev) => { ev.stopPropagation(); p.onClick(); }} style={{
        width: '24px', height: '24px', display: 'flex', 'align-items': 'center', 'justify-content': 'center', padding: '0',
        border: 'none', 'border-radius': '4px', background: 'transparent', color: 'var(--texto-meta)', font: '13px var(--sans)',
        cursor: p.deshabilitado ? 'default' : 'pointer', opacity: p.deshabilitado ? '.4' : '1',
      }}>{p.children}</button>
  );
}

function Seccion(p: { titulo: string; cuenta: string; primera?: boolean; acciones?: JSX.Element; children: JSX.Element }) {
  const [abierta, setAbierta] = createSignal(true);
  return (
    <>
      <div class="g-sec" role="button" tabIndex={0} aria-expanded={abierta()} onClick={() => setAbierta(!abierta())}
        onKeyDown={(ev) => { if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); setAbierta(!abierta()); } }} style={{
        height: '28px', flex: 'none', display: 'flex', 'align-items': 'center', gap: '6px', padding: '0 4px 0 8px',
        'margin-top': p.primera ? '6px' : '10px', 'font-size': '11px', 'font-weight': '600', 'text-transform': 'uppercase',
        'letter-spacing': '.02em', color: 'var(--texto-meta)', cursor: 'pointer', 'user-select': 'none',
      }}>
        <span aria-hidden="true" style={{ 'font-size': '11px', color: 'var(--texto-meta)' }}>{abierta() ? '▾' : '▸'}</span>
        <span>{p.titulo}</span>
        <span style={{ 'font-weight': '400', color: 'var(--texto-meta)' }}>{p.cuenta}</span>
        <span style={{ flex: '1' }} />
        <Show when={p.acciones}><span class="g-acc" style={{ gap: '2px', 'text-transform': 'none' }}>{p.acciones}</span></Show>
      </div>
      <Show when={abierta()}>{p.children}</Show>
    </>
  );
}

/** Insignia de anotaciones de un archivo: azul con anotaciones sin ver, ámbar si alguna decisión pide
 *  confirmación, gris si el archivo ya está visto. */
export interface Insignia { n: number; decision: boolean; visto: boolean }

function Fila(p: { ruta: string; tipo: string; delta?: string; activa: boolean; sangria?: number; onClick: () => void; acciones?: JSX.Element; insignia?: Insignia }) {
  const r = () => partirRuta(p.ruta);
  return (
    <div class="h-fila" role="button" tabIndex={0} title={p.ruta} onClick={p.onClick} data-fila-git={p.ruta} data-visto={p.insignia?.visto ? '' : undefined}
      onKeyDown={(ev) => { if (ev.key === 'Enter' && ev.target === ev.currentTarget) { ev.preventDefault(); p.onClick(); } }} style={{
      opacity: p.insignia?.visto ? '.55' : '1',
      'min-height': '28px', flex: 'none', display: 'flex', 'align-items': 'center', gap: '8px', padding: `2px 8px 2px ${p.sangria ?? 20}px`, 'box-sizing': 'border-box',
      'border-radius': 'var(--r-fila)', font: 'var(--m-base)', background: p.activa ? 'var(--fondo-hover)' : 'transparent', cursor: 'pointer',
    }}>
      {/* H24: la carpeta va en la cabecera del grupo; el nombre nunca se trunca (parte si no cabe). */}
      <span style={{ flex: '1', 'min-width': '0', color: 'var(--texto)', 'overflow-wrap': 'anywhere' }}>{r().nombre}</span>
      <Show when={p.acciones}><span class="g-acc" style={{ gap: '2px' }}>{p.acciones}</span></Show>
      <Show when={p.delta}><span style={{ color: 'var(--texto-meta)', 'font-size': '11px', 'white-space': 'nowrap' }}>{p.delta}</span></Show>
      <Show when={p.insignia && p.insignia.n > 0}>
        <span data-insignia title={`${p.insignia!.n} anotación${p.insignia!.n === 1 ? '' : 'es'}${p.insignia!.decision ? ' · una pide confirmación' : ''}`} style={{
          'min-width': '16px', height: '16px', padding: '0 4px', 'box-sizing': 'border-box', 'border-radius': 'var(--r-pildora)', font: '600 11px/16px var(--sans)', 'text-align': 'center',
          background: p.insignia!.visto ? 'var(--fondo-hover)' : p.insignia!.decision ? 'var(--atencion)' : 'var(--trabajando)',
          color: p.insignia!.visto ? 'var(--texto-meta)' : 'var(--sobre-atencion)',
        }}>{p.insignia!.n}</span>
      </Show>
      <span style={{ width: '10px', 'text-align': 'center', color: colorTipo(p.tipo) }}>{p.tipo}</span>
    </div>
  );
}

/** Una entrada de la lista agrupable: su ruta y cómo pintarla con la sangría que le toca. */
interface Entrada { ruta: string; pintar: (sangria: number) => JSX.Element }

/** Agrupa por carpeta (la raíz primero, sin cabecera; luego las carpetas en orden alfabético). */
export function agrupar<T>(xs: T[], ruta: (x: T) => string): { dir: string; xs: T[] }[] {
  const m = new Map<string, T[]>();
  for (const x of xs) {
    const d = partirRuta(ruta(x)).dir.replace(/\/$/, '');
    if (!m.has(d)) m.set(d, []);
    m.get(d)!.push(x);
  }
  return [...m.entries()].sort(([a], [b]) => (a === '' ? -1 : b === '' ? 1 : a.localeCompare(b))).map(([dir, xs]) => ({ dir, xs }));
}

/** Cabecera plegable de una carpeta: «▾ .github/workflows 6». La carpeta sí puede recortarse por la izquierda. */
function Carpeta(p: { dir: string; n: number; sangria: number; children: JSX.Element }) {
  const [abierta, setAbierta] = createSignal(true);
  return (
    <>
      <div class="h-fila" role="button" tabIndex={0} aria-expanded={abierta()} title={p.dir} data-carpeta-git={p.dir}
        onClick={() => setAbierta(!abierta())}
        onKeyDown={(ev) => { if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); setAbierta(!abierta()); } }} style={{
        height: '24px', flex: 'none', display: 'flex', 'align-items': 'center', gap: '6px', padding: `0 8px 0 ${p.sangria}px`,
        'border-radius': 'var(--r-fila)', font: 'var(--m-meta)', color: 'var(--texto-meta)', cursor: 'pointer', 'user-select': 'none',
      }}>
        <span aria-hidden="true" style={{ width: '8px', 'font-size': '11px' }}>{abierta() ? '▾' : '▸'}</span>
        <span style={{ 'min-width': '0', overflow: 'hidden', 'text-overflow': 'ellipsis', 'white-space': 'nowrap', direction: 'rtl', color: 'var(--texto-2)' }}>{`\u200e${p.dir}`}</span>
        <span>{p.n}</span>
      </div>
      <Show when={abierta()}>{p.children}</Show>
    </>
  );
}

/** Lista de archivos agrupada por carpeta (H24). */
function Agrupada(p: { entradas: Entrada[]; sangria?: number }) {
  const base = () => p.sangria ?? 12;
  return (
    <For each={agrupar(p.entradas, (x) => x.ruta)}>
      {(g) => (
        <Show when={g.dir} fallback={<For each={g.xs}>{(x) => x.pintar(base() + 8)}</For>}>
          <Carpeta dir={g.dir} n={g.xs.length} sangria={base()}>
            <For each={g.xs}>{(x) => x.pintar(base() + 22)}</For>
          </Carpeta>
        </Show>
      )}
    </For>
  );
}


/** Separador de la lista de commits: «↑ 50 sin publicar» (ámbar) y «en origin/main». */
function Separador(p: { texto: string; ambar?: boolean }) {
  return (
    <div data-separador-commits style={{
      height: '24px', flex: 'none', display: 'flex', 'align-items': 'center', gap: '8px', padding: '0 8px', 'margin-top': '2px',
      font: 'var(--m-meta)', color: p.ambar ? 'var(--atencion-texto)' : 'var(--texto-meta)',
    }}>
      <span style={{ 'white-space': 'nowrap' }}>{p.texto}</span>
      <span style={{ flex: '1', height: '1px', background: p.ambar ? 'var(--atencion-borde)' : 'var(--borde)' }} />
    </div>
  );
}

/** Un commit del historial; al abrirlo carga su mensaje completo y sus archivos. */
function FilaCommit(p: {
  c: CommitGit; ultimo: boolean; escribible: boolean; ocupado: boolean; seleccion: Seleccion | null;
  cargar: (hash: string) => Promise<DetalleCommitGit>; onElegir: (s: Seleccion) => void; hacer: Hacer;
}) {
  const [abierto, setAbierto] = createSignal(false);
  // Abierto desde la pestaña PR: el commit elegido se despliega solo.
  createEffect(() => { if (p.seleccion?.commit === p.c.hash) setAbierto(true); });
  const [det] = createResource(() => (abierto() ? p.c.hash : undefined), (h) => p.cargar(h));
  return (
    <>
      <div class="h-fila" role="button" tabIndex={0} aria-expanded={abierto()} title={`${p.c.autor} · ${p.c.mensaje}`} data-commit-git={p.c.corto}
        onClick={() => setAbierto(!abierto())}
        onKeyDown={(ev) => { if (ev.key === 'Enter' && ev.target === ev.currentTarget) { ev.preventDefault(); setAbierto(!abierto()); } }} style={{
        display: 'flex', 'align-items': 'center', gap: '8px', height: '28px', flex: 'none', padding: '0 8px', 'border-radius': 'var(--r-fila)', cursor: 'pointer',
      }}>
        <span aria-hidden="true" style={{ 'font-size': '11px', color: 'var(--texto-meta)', width: '8px' }}>{abierto() ? '▾' : '▸'}</span>
        <span style={{ font: '11px var(--mono)', color: 'var(--otro)' }}>{p.c.corto}</span>
        <span style={{ flex: '1', color: 'var(--texto-2)', 'white-space': 'nowrap', overflow: 'hidden', 'text-overflow': 'ellipsis' }}>{p.c.mensaje}</span>
        <Show when={p.ultimo && p.escribible}>
          <span class="g-acc">
            <BotonIcono titulo="Deshacer último commit (los cambios vuelven a preparados)" deshabilitado={p.ocupado}
              onClick={() => void p.hacer({ accion: 'deshacer-commit' }, `¿Deshacer el commit «${p.c.mensaje}»? Sus cambios quedan preparados.${p.c.sin_push ? '' : '\n\nOjo: ese commit ya está en el remoto.'}`)}>↶</BotonIcono>
          </span>
        </Show>
        <span style={{ 'font-size': '11px', color: 'var(--texto-meta)', 'white-space': 'nowrap' }}>{relativa(p.c.fecha)}</span>
      </div>
      <Show when={abierto()}>
        <Show when={det()} fallback={<div style={{ padding: '4px 0 4px 32px', 'font-size': '12px', color: 'var(--texto-meta)' }}>{det.error ? String(det.error.message ?? det.error) : 'cargando…'}</div>}>
          <div style={{ padding: '2px 8px 4px 32px', 'font-size': '12px', color: 'var(--texto-meta)', 'line-height': '1.45' }}>
            <div>{det()!.autor} · {relativa(det()!.fecha)} · <span style={{ font: '11px var(--mono)' }}>{det()!.hash.slice(0, 12)}</span></div>
            <Show when={det()!.cuerpo}><div style={{ 'white-space': 'pre-wrap', color: 'var(--texto-meta)', 'margin-top': '4px' }}>{det()!.cuerpo}</div></Show>
          </div>
          <Show when={det()!.archivos.length} fallback={<div style={{ padding: '2px 0 6px 32px', 'font-size': '12px', color: 'var(--texto-meta)' }}>sin archivos</div>}>
            <Agrupada sangria={24} entradas={det()!.archivos.map((a) => ({
              ruta: a.ruta,
              pintar: (sangria: number) => (
                <Fila ruta={a.ruta} tipo={a.estado} delta={textoDiff(a)} sangria={sangria}
                  activa={p.seleccion?.commit === p.c.hash && p.seleccion.ruta === a.ruta}
                  onClick={() => p.onElegir({ ruta: a.ruta, sinSeguimiento: false, preparado: false, commit: p.c.hash, cambio: a })} />
              ),
            }))} />
          </Show>
        </Show>
      </Show>
    </>
  );
}

/** Lo que git o ssh preguntan durante push/pull/fetch. Lo escrito va directo a git y no se guarda. */
function FormPregunta(p: { q: PreguntaGit; responder: (respuesta: string, cancelar: boolean) => void }) {
  const [valor, setValor] = createSignal('');
  let input!: HTMLInputElement;
  onMount(() => input.focus());
  const enviar = (ev: Event) => { ev.preventDefault(); p.responder(valor(), false); };
  return (
    <form onSubmit={enviar} style={{
      flex: 'none', display: 'flex', 'flex-direction': 'column', gap: '8px', padding: '10px 12px 12px 14px', 'border-top': '1px solid var(--fondo-control)', background: 'var(--fondo-panel)',
    }}>
      <label for="git-pregunta" style={{ 'font-size': '12px', color: 'var(--texto-2)', 'line-height': '1.45', 'white-space': 'pre-wrap', 'word-break': 'break-word', 'max-height': '120px', overflow: 'auto' }}>
        {p.q.texto}
      </label>
      <input id="git-pregunta" ref={input} type={p.q.secreto ? 'password' : 'text'} value={valor()} onInput={(ev) => setValor(ev.currentTarget.value)}
        autocomplete={p.q.secreto ? 'off' : 'username'} spellcheck={false}
        onKeyDown={(ev) => { if (ev.key === 'Escape') { ev.preventDefault(); p.responder('', true); } }}
        style={{ height: '28px', padding: '0 8px', 'border-radius': 'var(--r-fila)', border: '1px solid var(--primario)', background: 'var(--fondo-hondo)', color: 'var(--texto)', font: 'var(--m-base)', outline: 'none' }} />
      <div style={{ display: 'flex', gap: '6px', 'align-items': 'center' }}>
        <span style={{ flex: '1', 'font-size': '11px', color: 'var(--texto-meta)' }}>{p.q.secreto ? 'No se guarda: va directo a git.' : ''}</span>
        <Boton onClick={() => p.responder('', true)}>Cancelar</Boton>
        <Boton type="submit" variante="primaria">Enviar</Boton>
      </div>
    </form>
  );
}

export default function Lista(p: {
  e: EstadoGit | undefined; error?: string; seleccion: Seleccion | null; onElegir: (s: Seleccion) => void;
  hacer: Hacer; ocupado: string; aviso?: { error: boolean; texto: string }; cerrarAviso: () => void;
  mensaje: string; setMensaje: (m: string) => void; cargarCommit: (hash: string) => Promise<DetalleCommitGit>;
  pregunta: PreguntaGit | null; responder: (respuesta: string, cancelar: boolean) => void;
  insignia?: (ruta: string) => Insignia | undefined;
}) {
  const e = () => p.e;
  const [menu, setMenu] = createSignal(false);
  let botonMas!: HTMLButtonElement;
  const resumen = () => {
    const x = e();
    if (!x) return '';
    return [x.sin_commits ? 'sin commits' : '', x.adelante ? `↑${x.adelante}` : '', x.atras ? `↓${x.atras}` : '', x.sin_commit ? `${x.sin_commit} sin commit` : ''].filter(Boolean).join(' · ');
  };
  const vacio = () => {
    const x = e();
    return !!x && !x.preparados.length && !x.cambios.length && !x.sin_seguimiento.length && !x.commits.length && !x.stashes.length;
  };
  const activa = (ruta: string, preparado: boolean, sinSeguimiento: boolean) =>
    !p.seleccion?.commit && p.seleccion?.ruta === ruta && p.seleccion.preparado === preparado && p.seleccion.sinSeguimiento === sinSeguimiento;
  // Como VS Code: los archivos sin seguimiento van dentro de «Cambios», marcados U.
  const nCambios = () => e()!.cambios.length + e()!.sin_seguimiento.length;
  const esc = () => !!e()?.escribible;
  /** Commits locales que la lista muestra arriba (los marcados por el daemon; si no, el contador). */
  const locales = () => e()!.commits.filter((c) => c.sin_push).length || e()!.sin_push;
  const libre = () => esc() && !p.ocupado;
  const hayCambios = () => !!e() && (e()!.cambios.length + e()!.sin_seguimiento.length > 0);

  // Commit como VS Code: lo preparado; sin nada preparado, ofrece preparar todo antes.
  const commit = async (enmendar = false, todo = false) => {
    const x = e();
    if (!x || !libre()) return;
    const mensaje = p.mensaje.trim();
    if (!mensaje && !enmendar) return;
    if (!enmendar && !todo && !x.preparados.length) {
      if (!hayCambios()) return;
      if (!window.confirm('No hay cambios preparados. ¿Preparar todos los cambios y hacer commit directamente?')) return;
      todo = true;
    }
    if (await p.hacer({ accion: 'commit', mensaje, enmendar, todo })) p.setMensaje('');
  };
  const puedeCommit = () => libre() && !!p.mensaje.trim() && !!e() && (e()!.preparados.length > 0 || hayCambios());
  const descartarTodo = () => {
    const n = nCambios();
    void p.hacer({ accion: 'descartar', todo: true },
      `¿Descartar los ${n} cambios sin preparar? Los archivos sin seguimiento se borran. No se puede deshacer.`);
  };
  const itemsMenu = (): ItemMenu[] => {
    const x = e()!;
    const it = (texto: string, accion: () => void, off: boolean, separadorAntes = false, destructivo = false): ItemMenu =>
      ({ texto, onClick: accion, deshabilitado: off, separadorAntes, destructivo });
    return [
      it('Commit', () => void commit(), !puedeCommit()),
      it('Commit todo (preparar y commit)', () => void commit(false, true), !libre() || !p.mensaje.trim() || (!hayCambios() && !x.preparados.length)),
      it('Commit (enmendar el último)', () => void commit(true), !libre() || x.sin_commits),
      it('Deshacer último commit', () => void p.hacer({ accion: 'deshacer-commit' }, `¿Deshacer el commit «${x.commits[0]?.mensaje ?? ''}»? Sus cambios quedan preparados.`), !libre() || x.sin_commits),
      it('Preparar todos los cambios', () => void p.hacer({ accion: 'preparar', todo: true }), !libre() || !hayCambios(), true),
      it('Quitar todo de preparados', () => void p.hacer({ accion: 'despreparar', todo: true }), !libre() || !x.preparados.length),
      it('Descartar todos los cambios', descartarTodo, !libre() || !hayCambios(), false, true),
      it('Stash', () => void p.hacer({ accion: 'stash', mensaje: p.mensaje.trim() }), !libre() || (!x.cambios.length && !x.preparados.length), true),
      it('Stash (incluir sin seguimiento)', () => void p.hacer({ accion: 'stash', mensaje: p.mensaje.trim(), sin_seguimiento: true }), !libre() || !x.sin_commit),
      it('Pop del último stash', () => void p.hacer({ accion: 'stash-pop', indice: 0 }), !libre() || !x.stashes.length),
      it('Fetch', () => void p.hacer({ accion: 'fetch' }), !libre(), true),
    ];
  };

  return (
    <div style={{ width: '340px', flex: 'none', display: 'flex', 'flex-direction': 'column', background: 'var(--fondo-lista)', 'border-right': '1px solid var(--fondo-control)', 'min-height': '0' }}>
      <div style={{
        height: '44px', flex: 'none', display: 'flex', 'align-items': 'center', gap: '8px', padding: '0 14px',
        'border-bottom': '1px solid var(--fondo-control)', font: '12px var(--mono)', color: 'var(--texto-2)',
      }}>
        <span style={{ color: 'var(--otro)' }}>⎇</span>
        <span title={e()?.rama} style={{ 'white-space': 'nowrap', overflow: 'hidden', 'text-overflow': 'ellipsis', flex: '0 1 auto', 'min-width': '60px' }}>{e()?.rama || 'sin rama'}</span>
        <Show when={e()?.base}><span title={e()!.base} style={{ color: 'var(--texto-meta)', 'white-space': 'nowrap', overflow: 'hidden', 'text-overflow': 'ellipsis', flex: '0 1000 auto', 'min-width': '0' }}>← {e()!.base}</span></Show>
        <span style={{ flex: '1' }} />
        <span title={e() ? `${e()!.adelante} commit${e()!.adelante === 1 ? '' : 's'} por delante y ${e()!.atras} por detrás de ${e()!.base || 'la base'}` : undefined}
          style={{ color: 'var(--texto-meta)', 'white-space': 'nowrap', flex: 'none' }}>{p.ocupado ? `${p.ocupado}…` : resumen()}</span>
      </div>
      <Show when={e()?.solo_lectura}>
        <div style={{ flex: 'none', padding: '8px 14px', 'border-bottom': '1px solid var(--fondo-control)', 'font-size': '11.5px', 'line-height': '1.45', color: 'var(--texto-meta)' }}>
          Solo lectura.{' '}
          <Show when={e()!.rama_checkout} fallback="Es el checkout del repo, sin worktree propio.">
            {`Los archivos son el checkout de ${e()!.rama_checkout}; aquí ves la rama contra su base.`}
          </Show>
        </div>
      </Show>
      <Show when={esc()}>
        <div class="g-redactor">
          <textarea class="g-mensaje" value={p.mensaje} rows={2} spellcheck={false} placeholder="Mensaje del commit" aria-label={`Mensaje del commit en ${e()!.rama}`}
            onInput={(ev) => { p.setMensaje(ev.currentTarget.value); const t = ev.currentTarget; t.style.height = 'auto'; t.style.height = `${Math.min(t.scrollHeight, 180)}px`; }}
            onKeyDown={(ev) => { if (ev.key === 'Enter' && (ev.ctrlKey || ev.metaKey)) { ev.preventDefault(); void commit(); } }} />
          <div class="g-redactor__acc">
            <button type="button" class="g-commit" disabled={!puedeCommit()} onClick={() => void commit()}
              title={puedeCommit() ? (e()!.preparados.length ? 'Commit de lo preparado · Ctrl+Enter' : 'Commit de todos los cambios · Ctrl+Enter') : !p.mensaje.trim() ? 'Escribe el mensaje' : 'No hay cambios para el commit'}>
              ✓ Commit{!e()!.preparados.length && hayCambios() ? ' todo' : ''}
            </button>
            <button ref={botonMas} type="button" class="g-mas" onClick={() => setMenu(!menu())} title="Más acciones" aria-label="Más acciones de git" aria-haspopup="menu" aria-expanded={menu()}>···</button>
            <Show when={menu()}><Menu ancla={botonMas} alinear="derecha" minAncho={230} items={itemsMenu()} onCerrar={() => setMenu(false)} /></Show>
          </div>
          <span class="g-redactor__pista">Ctrl+Enter · en <span class="g-redactor__rama" title={e()!.rama}>{e()!.rama}</span></span>
        </div>
      </Show>
      <div style={{ flex: '1', 'min-height': '0', overflow: 'auto', display: 'flex', 'flex-direction': 'column', padding: '0 6px 10px' }}>
        <Show when={p.error} fallback={
          <Show when={e()} fallback={<Vacio>cargando…</Vacio>}>
            <Show when={!vacio()} fallback={<Vacio sub={e()!.base ? `Al día con ${e()!.base}.` : undefined}>Sin cambios.</Vacio>}>
              <Show when={e()!.preparados.length}>
                <Seccion titulo="Cambios preparados" cuenta={String(e()!.preparados.length)} primera
                  acciones={esc() ? <BotonIcono titulo="Quitar todo de preparados" deshabilitado={!libre()} onClick={() => void p.hacer({ accion: 'despreparar', todo: true })}>−</BotonIcono> : undefined}>
                  <Agrupada entradas={e()!.preparados.map((c) => ({
                    ruta: c.ruta,
                    pintar: (sangria: number) => (
                      <Fila ruta={c.ruta} tipo={c.estado} delta={textoDiff(c)} sangria={sangria} activa={activa(c.ruta, true, false)} insignia={p.insignia?.(c.ruta)}
                        onClick={() => p.onElegir({ ruta: c.ruta, sinSeguimiento: false, preparado: true })}
                        acciones={esc() ? <BotonIcono titulo="Quitar de preparados" deshabilitado={!libre()} onClick={() => void p.hacer({ accion: 'despreparar', rutas: rutasDe(c) })}>−</BotonIcono> : undefined} />
                    ),
                  }))} />
                </Seccion>
              </Show>
              <Show when={nCambios()}>
                <Seccion titulo="Cambios" cuenta={String(nCambios())} primera={!e()!.preparados.length}
                  acciones={esc() ? <>
                    <BotonIcono titulo="Descartar todos los cambios" deshabilitado={!libre()} onClick={descartarTodo}>↺</BotonIcono>
                    <BotonIcono titulo="Preparar todos los cambios" deshabilitado={!libre()} onClick={() => void p.hacer({ accion: 'preparar', todo: true })}>+</BotonIcono>
                  </> : undefined}>
                  <Agrupada entradas={[
                    ...e()!.cambios.map((c) => ({
                      ruta: c.ruta,
                      pintar: (sangria: number) => (
                        <Fila ruta={c.ruta} tipo={c.estado} delta={textoDiff(c)} sangria={sangria} activa={activa(c.ruta, false, false)} insignia={p.insignia?.(c.ruta)}
                          onClick={() => p.onElegir({ ruta: c.ruta, sinSeguimiento: false, preparado: false })}
                          acciones={esc() ? <>
                            <BotonIcono titulo="Descartar cambios" deshabilitado={!libre()}
                              onClick={() => void p.hacer({ accion: 'descartar', rutas: [c.ruta] }, `¿Descartar los cambios de ${c.ruta}? No se puede deshacer.`)}>↺</BotonIcono>
                            <BotonIcono titulo="Preparar" deshabilitado={!libre()} onClick={() => void p.hacer({ accion: 'preparar', rutas: [c.ruta] })}>+</BotonIcono>
                          </> : undefined} />
                      ),
                    })),
                    ...e()!.sin_seguimiento.map((r) => ({
                      ruta: r,
                      pintar: (sangria: number) => (
                        <Fila ruta={r} tipo="U" sangria={sangria} activa={activa(r, false, true)} insignia={p.insignia?.(r)}
                          onClick={() => p.onElegir({ ruta: r, sinSeguimiento: true, preparado: false })}
                          acciones={esc() ? <>
                            <BotonIcono titulo="Borrar archivo sin seguimiento" deshabilitado={!libre()}
                              onClick={() => void p.hacer({ accion: 'descartar', rutas: [r] }, `¿Borrar ${r}? No tiene seguimiento: no se puede recuperar.`)}>↺</BotonIcono>
                            <BotonIcono titulo="Preparar" deshabilitado={!libre()} onClick={() => void p.hacer({ accion: 'preparar', rutas: [r] })}>+</BotonIcono>
                          </> : undefined} />
                      ),
                    })),
                  ]} />
                </Seccion>
              </Show>
              <Show when={e()!.stashes.length}>
                <Seccion titulo="Stashes" cuenta={String(e()!.stashes.length)} primera={!e()!.preparados.length && !nCambios()}>
                  <For each={e()!.stashes}>
                    {(s) => (
                      <div class="h-fila" title={s.mensaje} style={{ display: 'flex', 'align-items': 'center', gap: '8px', height: '28px', flex: 'none', padding: '0 8px 0 20px', 'border-radius': 'var(--r-fila)', 'font-size': '12px' }}>
                        <span style={{ font: '11px var(--mono)', color: 'var(--texto-meta)' }}>{`{${s.indice}}`}</span>
                        <span style={{ flex: '1', color: 'var(--texto-2)', 'white-space': 'nowrap', overflow: 'hidden', 'text-overflow': 'ellipsis' }}>{s.mensaje}</span>
                        <Show when={esc()}>
                          <span class="g-acc" style={{ gap: '1px' }}>
                            <BotonIcono titulo="Aplicar (lo deja en la lista)" deshabilitado={!libre()} onClick={() => void p.hacer({ accion: 'stash-aplicar', indice: s.indice })}>⤓</BotonIcono>
                            <BotonIcono titulo="Pop (aplicar y quitar)" deshabilitado={!libre()} onClick={() => void p.hacer({ accion: 'stash-pop', indice: s.indice })}>⇡</BotonIcono>
                            <BotonIcono titulo="Borrar stash" deshabilitado={!libre()}
                              onClick={() => void p.hacer({ accion: 'stash-borrar', indice: s.indice }, `¿Borrar el stash «${s.mensaje}»? No se puede deshacer.`)}>×</BotonIcono>
                          </span>
                        </Show>
                        <span style={{ 'font-size': '11px', color: 'var(--texto-meta)', 'white-space': 'nowrap' }}>{relativa(s.fecha)}</span>
                      </div>
                    )}
                  </For>
                </Seccion>
              </Show>
              <Show when={e()!.commits.length}>
                <Seccion titulo="Commits" cuenta={String(e()!.commits.length)}
                  primera={!e()!.preparados.length && !nCambios() && !e()!.stashes.length}>
                  {/* H23: un separador entre lo local y lo remoto en vez de «sin push» por fila. */}
                  <div style={{ display: 'flex', 'flex-direction': 'column', gap: '1px', padding: '0 0 0 12px', 'font-size': '12px' }}>
                    <For each={e()!.commits}>
                      {(c, i) => (
                        <>
                          <Show when={i() === 0 && c.sin_push}>
                            <Separador ambar texto={`↑ ${locales()} sin publicar`} />
                          </Show>
                          <Show when={i() > 0 && !c.sin_push && e()!.commits[i() - 1].sin_push}>
                            <Separador texto={e()!.upstream ? `en ${e()!.upstream}` : 'publicados'} />
                          </Show>
                          <FilaCommit c={c} ultimo={i() === 0} escribible={esc()} ocupado={!!p.ocupado} seleccion={p.seleccion}
                            cargar={p.cargarCommit} onElegir={p.onElegir} hacer={p.hacer} />
                        </>
                      )}
                    </For>
                  </div>
                </Seccion>
              </Show>
            </Show>
          </Show>
        }>
          <Vacio>{p.error}</Vacio>
        </Show>
      </div>
      <Show when={p.pregunta} keyed>{(q) => <FormPregunta q={q} responder={p.responder} />}</Show>
      <Show when={p.aviso}>
        <div style={{
          flex: 'none', display: 'flex', gap: '8px', 'align-items': 'flex-start', padding: '8px 10px 8px 14px', 'border-top': '1px solid var(--fondo-control)',
          background: p.aviso!.error ? 'var(--error-fondo)' : 'var(--fondo-panel)',
        }}>
          <pre style={{
            flex: '1', margin: '0', 'max-height': '120px', overflow: 'auto', 'white-space': 'pre-wrap', 'word-break': 'break-word',
            font: '11px/1.45 var(--mono)', color: p.aviso!.error ? 'var(--error-texto)' : 'var(--texto-meta)',
          }}>{p.aviso!.texto}</pre>
          <BotonIcono titulo="Cerrar" onClick={p.cerrarAviso}>×</BotonIcono>
        </div>
      </Show>
      {/* H25: Pull y Push iguales; «Publicar» solo sin remoto; crear el PR vive en la superficie PR. */}
      <div data-pie-git style={{ height: '52px', flex: 'none', display: 'flex', 'align-items': 'center', gap: '8px', padding: '0 12px', 'border-top': '1px solid var(--borde)' }}>
        <Boton class="g-pie__btn" data-git-pull disabled={!libre() || !e()?.upstream}
          title={e()?.upstream ? `Pull desde ${e()!.upstream} (solo avance rápido)` : 'La rama no tiene remoto'}
          onClick={() => void p.hacer({ accion: 'pull' })}>Pull</Boton>
        <Boton class="g-pie__btn" data-git-push disabled={!libre() || !!e()?.sin_commits}
          title={e()?.upstream ? `Push a ${e()!.upstream}` : 'Publicar la rama en origin'}
          onClick={() => void p.hacer({ accion: 'push' })}>
          {e()?.upstream || !esc() ? 'Push' : 'Publicar'}{e()?.upstream && e()?.sin_push ? ` ↑${e()!.sin_push}` : ''}
        </Boton>
      </div>
    </div>
  );
}
