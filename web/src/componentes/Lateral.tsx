// Barra lateral (P2 · prototipo v2): cabecera de 36 px (workspace · clave · host · +), Tablero,
// Esperan tu decisión, ★ Fijadas, Hilos y Repos plegables con sus tarjetas. En cada repo, en reposo solo
// el contador; el «+» (Nueva tarjeta o hilo con el repo puesto) se ve fijo en el desplegado y al pasar el
// ratón (H15 · T03 opción 1); «sin commits» es un punto ámbar con title. En Inicio: por workspace.
import { For, Show, createEffect, createMemo, createResource, createRoot, createSignal, on, onCleanup, type JSX } from 'solid-js';
import { estado } from '../lib/ui';
import { datos, porAtencion, type TarjetaVista, type Workspace } from '../lib/datos';
import { Glifo, Icono } from './comunes';
import BadgeWs from './BadgeWs';
import { Kanban } from 'lucide-solid';
import { textoAvisoRepo } from '../lib/tipos';
import { permisos } from '../lib/permisos';
import { fijadas } from '../lib/fijadas';
import { enCursoORevision, ocultas } from '../lib/ocultas';
import type { HiloVista } from '../lib/api';
import { claveHilo, glifoHilo, hilos, nombreHilo } from '../lib/hilos';

const base = (r: string) => r.split('/').filter(Boolean).pop() ?? r;
const esRepo = (t: TarjetaVista, r: string) => !!t.repo && (t.repo === r || base(t.repo) === base(r));

const Badge = (p: { w: Workspace }) => <BadgeWs clave={p.w.clave} color={p.w.color} />;

function Fila(p: { t: TarjetaVista; sel?: boolean; sangria?: boolean; quitable?: boolean }) {
  return (
    <div class="h-fila l-fila" data-fila-tarjeta={p.t.id}
      onClick={() => estado.abrirTarjeta({ host: p.t.host, tablero: p.t.tablero, id: p.t.id }, p.t.ws, { fija: false })}
      onDblClick={() => estado.abrirTarjeta({ host: p.t.host, tablero: p.t.tablero, id: p.t.id }, p.t.ws, { fija: true })} style={{
      'padding-left': p.sangria ? '22px' : '8px', background: p.sel ? 'var(--fondo-hover)' : 'transparent', opacity: p.t.gris ? '.45' : '1',
    }}>
      <Glifo ag={p.t.ag} />
      <span class="l-fila__texto">{p.t.titulo}</span>
      <span class="l-fila__meta">{p.t.id}</span>
      <Show when={p.quitable}>
        <button type="button" class="l-quitar" data-quitar-lateral={p.t.id} title="Quitar de la barra (vuelve si cambia de columna)" aria-label={`Quitar ${p.t.id} de la barra`}
          onClick={(e) => { e.stopPropagation(); ocultas.quitar(`${p.t.host}/${p.t.tablero}/${p.t.id}`, p.t.estado); }} onDblClick={(e) => e.stopPropagation()}>×</button>
      </Show>
    </div>
  );
}

function Seccion(p: { titulo: string; n?: number; primera?: boolean }) {
  return (
    <div class="l-seccion" style={{ 'padding-top': p.primera ? '10px' : '12px' }}>
      <span>{p.titulo}</span><Show when={p.n !== undefined}><span class="l-fila__meta">{p.n}</span></Show>
    </div>
  );
}

/** Repos desplegados en la Lateral, por workspace; el de la tarjeta abierta se despliega solo. */
const reposAbiertos = createRoot(() => {
  const leer = (): Record<string, string[]> => { try { return JSON.parse(localStorage.getItem('amnesia.reposAbiertos') ?? '{}'); } catch { return {}; } };
  const [m, setM] = createSignal<Record<string, string[]>>(leer());
  const poner = (ws: string, l: string[]) => {
    const n = { ...m(), [ws]: l };
    setM(n);
    try { localStorage.setItem('amnesia.reposAbiertos', JSON.stringify(n)); } catch { /* dura la sesión */ }
  };
  return {
    abierto: (ws: string, r: string) => (m()[ws] ?? []).includes(r),
    alternar: (ws: string, r: string) => { const l = m()[ws] ?? []; poner(ws, l.includes(r) ? l.filter((x) => x !== r) : [...l, r]); },
    abrir: (ws: string, r: string) => { const l = m()[ws] ?? []; if (!l.includes(r)) poner(ws, [...l, r]); },
  };
});

/** Un hilo en su repo, mezclado con las tarjetas (ID NUB-H12). */
function FilaHilo(p: { h: HiloVista; w: Workspace; sangria?: boolean }) {
  const { ui } = estado;
  const sel = () => ui.vista === 'hilo' && ui.hiloCur?.id === p.h.id;
  const g = () => glifoHilo(p.h);
  return (
    <div class="h-fila l-fila" data-fila-hilo={p.h.id} title={p.h.resumen || p.h.nombre}
      onClick={() => estado.abrirHilo({ host: p.w.host, tablero: p.w.nombre, id: p.h.id }, p.w.clave, { fija: false })}
      onDblClick={() => estado.abrirHilo({ host: p.w.host, tablero: p.w.nombre, id: p.h.id }, p.w.clave, { fija: true })}
      style={{ 'padding-left': p.sangria ? '22px' : '8px', background: sel() ? 'var(--fondo-hover)' : 'transparent' }}>
      <span style={{ font: 'var(--m-meta)', color: g()[1], 'text-align': 'center' }}>{g()[0]}</span>
      <span class="l-fila__texto">{nombreHilo(p.h) || 'sin nombre todavía'}</span>
      <span class="l-fila__meta">{claveHilo(p.h)}</span>
      <button type="button" class="l-quitar" title="Quitar de la barra (vuelve si cambia de estado)" aria-label={`Quitar ${claveHilo(p.h)} de la barra`}
        onClick={(e) => { e.stopPropagation(); ocultas.quitar(`hilo:${p.w.host}/${p.h.id}`, p.h.estado); }} onDblClick={(e) => e.stopPropagation()}>×</button>
    </div>
  );
}

/** `+` junto al nombre del workspace (v2): Añadir repo… / Nueva tarjeta / Añadir repo de contexto… */
function MenuAnadir() {
  const { ui, setUi } = estado;
  // Cualquier clic fuera lo cierra (el botón y el menú paran la propagación).
  createEffect(() => {
    if (!ui.menuWs) return;
    const cerrar = () => setUi('menuWs', false);
    document.addEventListener('click', cerrar);
    onCleanup(() => document.removeEventListener('click', cerrar));
  });
  const item: JSX.CSSProperties = {
    height: '28px', display: 'flex', 'align-items': 'center', gap: 'var(--e-8)', padding: '0 var(--e-8)', 'border-radius': 'var(--r-fila)', cursor: 'pointer',
  };
  const abrirRepo = (papel: 'trabajo' | 'contexto') => setUi({ anadirRepo: { papel, desdeTarjeta: false }, menuWs: false });
  return (
    <span style={{ position: 'relative', display: 'flex' }}>
      <button type="button" title="Añadir al workspace" aria-label="Añadir al workspace" aria-haspopup="menu" aria-expanded={ui.menuWs ? 'true' : 'false'}
        onClick={(e) => { e.stopPropagation(); setUi('menuWs', !ui.menuWs); }} style={{
        display: 'flex', 'align-items': 'center', 'justify-content': 'center', width: '24px', height: '24px', 'border-radius': 'var(--r-fila)', border: 'none', padding: '0',
        background: ui.menuWs ? 'var(--fondo-activo)' : 'transparent', cursor: 'pointer',
      }}>
        <Icono nombre="plus" tam={15} tinte=".8" />
      </button>
      <Show when={ui.menuWs}>
        <div onClick={(e) => e.stopPropagation()} style={{
          position: 'absolute', top: '28px', right: '0', width: '210px', padding: '5px', background: 'var(--fondo-control)', border: '1px solid var(--fondo-hover)',
          'border-radius': 'var(--r-panel)', 'box-shadow': 'var(--sombra-menu)', 'z-index': 'var(--z-flotante)', display: 'flex', 'flex-direction': 'column',
          font: 'var(--t-base)', color: 'var(--texto)',
        }}>
          <div class="h-menu" onClick={() => abrirRepo('trabajo')} style={item}>
            <Icono nombre="folder-git-2" tam={13} tinte=".8" />
            <span style={{ flex: '1' }}>Añadir repo…</span>
          </div>
          <div class="h-menu" onClick={() => setUi({ nuevaTarjeta: { repo: null }, menuWs: false })} style={item}>
            <Icono nombre="file-plus" tam={13} tinte=".8" />
            <span style={{ flex: '1' }}>Nueva tarjeta</span>
            <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>n</span>
          </div>
          <div style={{ height: '1px', background: 'var(--fondo-hover)', margin: '4px 6px' }} />
          <div class="h-menu" onClick={() => abrirRepo('contexto')} style={{ ...item, color: 'var(--texto-2)' }}>
            <Icono nombre="book-open" tam={13} tinte=".7" />
            <span style={{ flex: '1' }}>Añadir repo de contexto…</span>
          </div>
          <div class="h-menu" onClick={() => setUi({ contextoWs: true, menuWs: false })} style={{ ...item, color: 'var(--texto-2)' }}>
            <Icono nombre="folder" tam={13} tinte=".7" />
            <span style={{ flex: '1' }}>Carpeta de contexto…</span>
          </div>
        </div>
      </Show>
    </span>
  );
}

export default function Lateral() {
  const { ui, setUi } = estado;
  const esMesa = () => ui.vista === 'mesa';
  const ws = createMemo(() => datos.workspaces().find((w) => w.clave === ui.ws) ?? datos.workspaces()[0]);
  const delWs = createMemo(() => (ws() ? porAtencion(datos.porWs(ws()!.clave)) : []));
  const abierta = (t: TarjetaVista) => ui.vista === 'card' && ui.cur?.id === t.id && ui.cur.tablero === t.tablero && ui.cur.host === t.host;
  // Antes que sinRepo: createMemo se evalúa al crearse y una const declarada después aún no existe.
  const enBarra = (t: TarjetaVista) => enCursoORevision(t.estado) && !ocultas.oculta(`${t.host}/${t.tablero}/${t.id}`, t.estado);
  const sinRepo = createMemo(() => delWs().filter((t) => (!t.repo || !ws()!.repos.some((r) => esRepo(t, r))) && enBarra(t)));
  const esperan = createMemo(() => (ws() ? permisos.pendientes().filter((p) => p.host === ws()!.host).length + delWs().filter((t) => t.grupo === 'need').length : 0));

  // El repo de la tarjeta que se abre se despliega solo.
  createEffect(on(() => (ui.cur && ui.vista === 'card' ? `${ui.ws}|${datos.tarjetas().find((t) => t.host === ui.cur!.host && t.id === ui.cur!.id)?.repo ?? ''}` : ''), (k) => {
    if (!k) return;
    const [wsK, repo] = k.split('|');
    const w = datos.workspaces().find((x) => x.clave === wsK);
    const r = repo ? w?.repos.find((x) => x === repo || base(x) === base(repo)) : undefined;
    if (r) reposAbiertos.abrir(wsK, r);
  }));
  // Solo lo que está en marcha: tarjetas en curso o en revisión que la persona no quitó; hilos abiertos o terminados.
  const hilosBarra = (repo: string) => hilos.deRepo(repo).filter((h) => h.estado !== 'confirmado' && h.estado !== 'cerrado' && !ocultas.oculta(`hilo:${ws()?.host}/${h.id}`, h.estado));
  const fijadasWs = createMemo(() => delWs().filter((t) => fijadas.es({ host: t.host, tablero: t.tablero, id: t.id })));

  return (
    <div style={{
      width: '260px', flex: 'none', display: 'flex', 'flex-direction': 'column', background: 'var(--fondo-panel)', 'border-right': '1px solid var(--separador)', 'min-height': '0',
    }}>
      <div class="l-cabecera">
        <span class="l-cabecera__nombre">{esMesa() ? 'Inicio' : ws()?.nombre}</span>
        <Show when={!esMesa() && ws()}>{(w) => (
          <>
            <Badge w={w()} />
            <span class="l-cabecera__punto" title={w().hostEstado === 'despierto' ? 'host despierto' : 'host dormido'} style={{
              background: w().hostEstado === 'despierto' ? 'var(--ok)' : 'var(--texto-meta)',
            }} />
            <span class="l-cabecera__host"
              title={w().hostEstado === 'despierto' ? w().host : `dormido · visto ${w().vistoHace ?? ''}`}>
              {w().hostEstado === 'despierto' ? w().host : `${w().host} · dormido`}
            </span>
            <span style={{ 'margin-left': 'auto', display: 'flex' }}><MenuAnadir /></span>
          </>
        )}</Show>
      </div>
      <Show when={!esMesa() && ws()?.problemaShell}>
        <div role="status" title={`${ws()!.problemaShell}. Las terminales y los agentes de este workspace arrancan sin lo que exporta tu shell (PATH de nvm/fnm, variables de tus herramientas). Se reintenta solo en unos minutos o al cambiar tu archivo de inicio.`} style={{
          flex: 'none', padding: '0 16px 6px', 'font-size': '11px', color: 'var(--atencion-texto)', 'white-space': 'nowrap', overflow: 'hidden', 'text-overflow': 'ellipsis',
        }}>
          sin el entorno de tu shell
        </div>
      </Show>

      <div style={{ flex: '1', 'min-height': '0', overflow: 'auto', 'overflow-x': 'hidden', display: 'flex', 'flex-direction': 'column' }}>
        <Show when={esMesa()}>
          <div style={{ padding: '4px 8px 10px' }}>
            <For each={datos.workspaces()}>
              {(w) => {
                const vivas = () => porAtencion(datos.porWs(w.clave).filter((t) => t.grupo !== null));
                return (
                  <>
                    <div class="l-ws" role="button" tabIndex={0} title={`Abrir el tablero de ${w.nombre}`} onClick={() => estado.abrirTablero(w.clave)}
                      onKeyDown={(e) => { if (e.key === 'Enter') estado.abrirTablero(w.clave); }}>
                      <Badge w={w} />
                      <span class="l-ws__nombre">{w.nombre}</span>
                      <span class="l-fila__meta">{vivas().length}</span>
                      <span style={{ flex: '1' }} />
                      <Icono nombre="chevron-right" tam={12} tinte=".62" />
                    </div>
                    <For each={vivas()}>{(t) => <Fila t={t} />}</For>
                  </>
                );
              }}
            </For>
          </div>
        </Show>

        <Show when={!esMesa() && ws()}>
          {(w) => (
            <>
              <div class="l-grupo" style={{ padding: '6px 8px' }}>
                <div class="h-fila l-fila" data-fila-tablero role="button" tabIndex={0} aria-current={ui.vista === 'board' ? 'page' : undefined}
                  onClick={() => estado.abrirTablero(w().clave)} onKeyDown={(e) => { if (e.key === 'Enter') estado.abrirTablero(w().clave); }} style={{
                  background: ui.vista === 'board' ? 'var(--fondo-hover)' : 'transparent',
                }}>
                  <span class="l-fila__icono"><Kanban size={14} stroke-width={2} aria-hidden="true" /></span>
                  <span class="l-fila__texto">Tablero</span>
                  <span class="l-fila__meta">{delWs().filter((t) => !t.padre).length}</span>
                </div>
                <Show when={esperan()}>
                  <div class="l-fila l-fila--esperan" data-fila-esperan role="button" tabIndex={0} aria-current={ui.vista === 'permisos' ? 'page' : undefined}
                    onClick={() => estado.abrirPermisos()} onKeyDown={(e) => { if (e.key === 'Enter') estado.abrirPermisos(); }} title="Permisos y preguntas que los agentes esperan de ti">
                    <span style={{ font: 'var(--m-meta)' }}>●</span>
                    <span class="l-fila__texto">Esperan tu decisión</span>
                    <span class="l-fila__meta" style={{ color: 'var(--atencion-texto)' }}>{esperan()}</span>
                  </div>
                </Show>
              </div>

              <Show when={fijadasWs().length}>
                <Seccion titulo="★ Fijadas" n={fijadasWs().length} primera />
                <div class="l-grupo" data-fijadas><For each={fijadasWs()}>{(t) => <Fila t={t} sel={abierta(t)} />}</For></div>
              </Show>

              <Seccion titulo="Repos" n={w().repos.length} />
              <div class="l-grupo" style={{ 'padding-bottom': '8px' }}>
                <For each={w().repos}>
                  {(r) => {
                    const filas = () => delWs().filter((t) => esRepo(t, r) && !t.padre && enBarra(t));
                    const hilosR = () => hilosBarra(base(r));
                    const abiertoR = () => reposAbiertos.abierto(w().clave, r);
                    return (
                      <>
                        <div class="l-repo" data-repo={r} data-abierto={abiertoR() ? '' : undefined} role="button" tabIndex={0} aria-expanded={abiertoR() ? 'true' : 'false'}
                          onClick={() => reposAbiertos.alternar(w().clave, r)} onKeyDown={(e) => { if (e.key === 'Enter' && e.target === e.currentTarget) reposAbiertos.alternar(w().clave, r); }}
                          title={abiertoR() ? 'Plegar' : 'Desplegar'}>
                          <span class="l-repo__chev" aria-hidden="true">{abiertoR() ? '▾' : '▸'}</span>
                          <span class="l-repo__nombre">{r}</span>
                          <Show when={w().avisos[r]}>{(a) => (
                            <span class="l-repo__aviso" data-aviso-repo={r} role="img" aria-label={textoAvisoRepo(a()).corto} title={textoAvisoRepo(a()).largo} />
                          )}</Show>
                          <span class="l-repo__n">{filas().length + hilosR().length}</span>
                          <button type="button" class="l-repo__accion" data-nuevo-repo={r} title="Nueva tarjeta o hilo en este repo" aria-label={`Nueva tarjeta o hilo en ${r}`}
                            onClick={(e) => { e.stopPropagation(); setUi('nuevaTarjeta', { repo: r }); }}>
                            <Icono nombre="plus" tam={12} tinte=".75" />
                          </button>
                        </div>
                        <Show when={abiertoR()}>
                          <Show when={filas().length + hilosR().length} fallback={<div class="l-mas" style={{ 'padding-left': '22px', cursor: 'default' }}>nada en curso ni en revisión</div>}>
                            <For each={hilosR()}>{(h) => <FilaHilo h={h} w={w()} sangria />}</For>
                            <For each={filas()}>{(t) => <Fila t={t} sel={abierta(t)} sangria quitable />}</For>
                          </Show>
                        </Show>
                      </>
                    );
                  }}
                </For>
                <Show when={sinRepo().length + hilosBarra('').length}>
                  <div class="l-repo" data-repo="" role="button" tabIndex={0} aria-expanded={reposAbiertos.abierto(w().clave, '') ? 'true' : 'false'}
                    onClick={() => reposAbiertos.alternar(w().clave, '')} onKeyDown={(e) => { if (e.key === 'Enter') reposAbiertos.alternar(w().clave, ''); }}
                    title={reposAbiertos.abierto(w().clave, '') ? 'Plegar' : 'Desplegar'}>
                    <span class="l-repo__chev">{reposAbiertos.abierto(w().clave, '') ? '▾' : '▸'}</span>
                    <span class="l-repo__nombre" style={{ 'font-family': 'var(--sans)' }}>sin repo</span>
                    <span class="l-repo__n">{sinRepo().length + hilosBarra('').length}</span>
                  </div>
                  <Show when={reposAbiertos.abierto(w().clave, '')}>
                    <For each={hilosBarra('')}>{(h) => <FilaHilo h={h} w={w()} sangria />}</For>
                    <For each={sinRepo()}>{(t) => <Fila t={t} sel={abierta(t)} sangria quitable />}</For>
                  </Show>
                </Show>
                <Show when={ocultas.cuantas() > 0}>
                  <div class="l-mas" data-restaurar-ocultas onClick={() => ocultas.restaurarTodas()} title="Vuelven a la barra las que quitaste">↺ mostrar {ocultas.cuantas()} quitada{ocultas.cuantas() === 1 ? '' : 's'}</div>
                </Show>
                <Show when={w().contexto.length > 0}>
                  <div class="l-mas" style={{ cursor: 'default' }} title={w().contexto.join('\n')}>▸ contexto · {w().contexto.length} repos de contexto</div>
                </Show>
              </div>
            </>
          )}
        </Show>
      </div>
    </div>
  );
}
