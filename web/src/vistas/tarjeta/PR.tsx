// Superficie PR: lo más completo posible y al día con GitHub (el daemon habla con `gh`). Lista de PRs a la
// izquierda (estado, checks, revisión); a la derecha el PR elegido: cabecera, panel de fusión con lo que
// bloquea y las acciones (fusionar, auto-merge, listo, actualizar rama), y cuatro vistas: Conversación
// (descripción, comentarios, revisiones e hilos de revisión con «→ al agente»), Checks (con su log), Archivos
// y Commits. Al costado: revisores, asignados, labels, milestone e issues que cierra. Sin PR: «Crear PR» con
// título y descripción armados desde la spec y la bitácora. Las escrituras con consecuencias piden confirmar.
import { For, Match, Show, Switch, createEffect, createMemo, createResource, createSignal, on, onCleanup, type JSX } from 'solid-js';
import { estado, claveTarjeta } from '../../lib/ui';
import { irGit } from '../../lib/irgit';
import { api } from '../../lib/api';
import { hace } from '../../lib/datos';
import { avisos } from '../../lib/avisos';
import { BLOQUEO, CHECKS, DECISION, ESTADO_PR, prs, type Check, type DetallePR, type HiloRevision, type ResumenPR, type Sujeto } from '../../lib/prs';
import { Boton, Menu, type ItemMenu } from '../../componentes/base';
import Hoja, { Campo } from '../../componentes/base/Hoja';
import Markdown from '../../componentes/Markdown';
import { textoError } from '../partes/acciones';
import { Vacio } from './comun';

const ICONO_CHECK = (c: Check): [string, string] =>
  c.estado !== 'terminado' ? (c.estado === 'corriendo' ? ['◐', 'var(--atencion)'] : ['○', 'var(--texto-meta)'])
    : c.conclusion === 'ok' ? ['✓', 'var(--ok)'] : c.conclusion === 'falla' ? ['✕', 'var(--error)'] : ['–', 'var(--texto-meta)'];
const duracion = (a?: string, b?: string) => {
  if (!a) return '';
  const s = Math.max(0, Math.round(((b ? new Date(b) : new Date()).getTime() - new Date(a).getTime()) / 1000));
  return s < 60 ? `${s} s` : s < 3600 ? `${Math.floor(s / 60)} min ${s % 60} s` : `${Math.floor(s / 3600)} h ${Math.floor((s % 3600) / 60)} min`;
};
const corto = (iso?: string) => (iso ? hace(iso) : '');

/** La superficie dentro de la tarjeta abierta. */
export default function PR() {
  const { ui } = estado;
  const sujeto = (): Sujeto | null => (ui.cur ? { tipo: 'tarjeta', host: ui.cur.host, tablero: ui.cur.tablero, id: ui.cur.id } : null);
  return <Show when={sujeto()} keyed>{(s) => <SuperficiePR sujeto={s} />}</Show>;
}

/** Para tarjeta o hilo. En una tarjeta, «→ al agente» manda el comentario a su sesión por el canal. */
export function SuperficiePR(p: { sujeto: Sujeto }) {
  const [lista, { refetch }] = createResource(() => p.sujeto, (s) => prs.lista(s).catch((e) => { throw e; }));
  const t = setInterval(() => void refetch(), 60000);
  onCleanup(() => clearInterval(t));
  const [sel, setSel] = createSignal<{ repo: string; numero: number } | null>(null);
  const [creando, setCreando] = createSignal(false);
  // El primero abierto (o el primero) queda elegido.
  createEffect(on(() => lista.latest, (l) => {
    if (!l?.prs.length) return;
    const s = sel();
    if (s && l.prs.some((x) => x.repo === s.repo && x.numero === s.numero)) return;
    const x = l.prs.find((y) => y.estado === 'abierto' || y.estado === 'borrador') ?? l.prs[0];
    setSel({ repo: x.repo, numero: x.numero });
  }));
  const items = () => lista.latest?.prs ?? [];
  const avisosLista = () => lista.latest?.avisos ?? [];
  // H10: sin PRs y con un aviso (sin rama propia, sin remoto de GitHub, sin gh…) no se puede crear:
  // la superficie muestra solo el vacío explicado con su acción.
  const bloqueo = () => (lista.state === 'ready' && items().length === 0 && avisosLista().length ? avisosLista() : null);
  const vacia = () => lista.state === 'ready' && items().length === 0 && !bloqueo();
  // H05: el repo solo como cabecera de grupo cuando hay más de uno.
  const grupos = () => {
    const m = new Map<string, ResumenPR[]>();
    for (const x of items()) { if (!m.has(x.repo)) m.set(x.repo, []); m.get(x.repo)!.push(x); }
    return [...m.entries()].map(([repo, xs]) => ({ repo, xs }));
  };
  const elegir = (x: ResumenPR) => { setCreando(false); setSel({ repo: x.repo, numero: x.numero }); };
  const esSel = (x: ResumenPR) => sel()?.repo === x.repo && sel()?.numero === x.numero && !creando();
  return (
    <Show when={!bloqueo()} fallback={<SinPR sujeto={p.sujeto} avisos={bloqueo()!} onReintentar={() => void refetch()} />}>
    <div class="pr" data-superficie="pr">
      <aside class="pr-lista">
        <div class="pr-lista__cab"><span class="i-etq">Pull requests</span></div>
        <Show when={!lista.error} fallback={<div class="pr-aviso pr-aviso--error">{textoError(lista.error)}</div>}>
          <Show when={avisosLista().length}><div class="pr-aviso" style={{ 'font-size': '12px' }}>{avisosLista().join(' · ')}</div></Show>
          <Show when={items().length} fallback={<div class="pr-lista__vacio">{lista.loading ? 'cargando…' : 'sin PRs'}</div>}>
            <For each={grupos()}>{(g) => (
              <>
                <Show when={grupos().length > 1}><div class="pr-lista__grupo" title={g.repo}>▦ {g.repo}</div></Show>
                <For each={g.xs}>{(x) => <FilaPR x={x} sel={esSel(x)} onClick={() => elegir(x)} />}</For>
              </>
            )}</For>
          </Show>
        </Show>
        <button type="button" class="pr-crear" data-crear-pr classList={{ 'pr-crear--on': creando() || vacia() }} onClick={() => setCreando(true)}>+ Crear PR</button>
      </aside>
      <section class="pr-main">
        <Show when={items().length > 0}>
          <div class="pr-chips" role="tablist" aria-label="Pull requests">
            <For each={items()}>{(x) => (
              <button type="button" role="tab" class="pr-chip" aria-selected={esSel(x)} onClick={() => elegir(x)}>
                <span style={{ color: CHECKS[x.checks?.estado ?? 'ninguno'][1] }}>{CHECKS[x.checks?.estado ?? 'ninguno'][0]}</span>#{x.numero}<span class="pr-meta">→ {x.base}</span>
              </button>
            )}</For>
            <button type="button" class="pr-chip" onClick={() => setCreando(true)}>+ Crear</button>
          </div>
        </Show>
        <Switch>
          <Match when={creando() || vacia()}>
            <CrearPR sujeto={p.sujeto} onCreado={(d) => { setCreando(false); void refetch(); if (d?.numero) setSel({ repo: sel()?.repo ?? '', numero: d.numero }); }}
              onCancelar={vacia() ? undefined : () => setCreando(false)} />
          </Match>
          <Match when={sel()} keyed>{(s) => <DetalleVista sujeto={p.sujeto} repo={s.repo} numero={s.numero} onCambio={() => void refetch()} />}</Match>
          <Match when={true}><Vacio>{lista.loading ? 'cargando…' : 'Elige un PR de la lista.'}</Vacio></Match>
        </Switch>
      </section>
    </div>
    </Show>
  );
}

/** H10: sin rama propia, sin remoto de GitHub o sin gh, no hay formulario: el porqué y la acción que lo arregla. */
function SinPR(p: { sujeto: Sujeto; avisos: string[]; onReintentar: () => void }) {
  const [ocupado, setOcupado] = createSignal(false);
  const sinRamaHilo = () => p.sujeto.tipo === 'hilo' && p.avisos.some((a) => /no se trabaja en una rama|trabaja en la rama base/.test(a));
  const sinRamaTarjeta = () => p.sujeto.tipo === 'tarjeta' && p.avisos.some((a) => /aún no tiene rama/.test(a));
  const sinRemoto = () => p.avisos.some((a) => /remoto de GitHub/.test(a));
  const ramaPropia = async () => {
    const s = p.sujeto;
    if (s.tipo !== 'hilo' || ocupado()) return;
    setOcupado(true);
    try { await api.ramaPropiaHilo(s.host, s.ws, s.id); avisos.avisar({ glifo: '✓', texto: 'Rama propia creada' }); p.onReintentar(); }
    catch (e) { avisos.avisar({ glifo: '✕', texto: textoError(e) }); } finally { setOcupado(false); }
  };
  return (
    <div class="pr-sin" data-pr-sin>
      <p class="pr-sin__texto">
        <Switch fallback={<>No se puede consultar GitHub: {p.avisos.join(' · ')}.</>}>
          <Match when={sinRamaHilo()}>Este hilo no trabaja en una rama de un repo del workspace. Para abrir un PR hace falta una rama propia.</Match>
          <Match when={sinRamaTarjeta()}>La tarjeta aún no tiene rama. El PR se abre desde la rama que crea Trabajar.</Match>
          <Match when={sinRemoto()}>El repo no tiene un remoto de GitHub. Añádelo (git remote add origin …) para abrir un PR.</Match>
        </Switch>
      </p>
      <Show when={sinRamaHilo()} fallback={<Boton onClick={p.onReintentar}>Volver a consultar</Boton>}>
        <Boton data-pr-rama-propia cargando={ocupado() && 'Creando'} onClick={() => void ramaPropia()}>Rama propia</Boton>
      </Show>
    </div>
  );
}

function FilaPR(p: { x: ResumenPR; sel: boolean; onClick: () => void }) {
  const e = () => ESTADO_PR[p.x.estado] ?? ESTADO_PR.abierto;
  const c = () => CHECKS[p.x.checks?.estado ?? 'ninguno'];
  return (
    <button type="button" class="pr-fila" classList={{ 'pr-fila--sel': p.sel }} data-pr-fila={p.x.numero} onClick={p.onClick}>
      <span class="pr-fila__l1">
        <span class="pr-pildora" style={{ color: e().color, background: e().fondo }}>{e().texto}</span>
        <span class="pr-mono">#{p.x.numero}</span>
        <span style={{ flex: '1' }} />
        <span title={c()[2]} style={{ color: c()[1], font: 'var(--m-meta)' }}>{c()[0]}</span>
      </span>
      <span class="pr-fila__titulo">{p.x.titulo || `${p.x.head} → ${p.x.base}`}</span>
      <span class="pr-fila__l3"><span class="pr-mono">→ {p.x.base}</span><span style={{ color: DECISION[p.x.decision ?? '']?.color }}>{DECISION[p.x.decision ?? '']?.texto}</span></span>
    </button>
  );
}

// ---------- Detalle ----------

function DetalleVista(p: { sujeto: Sujeto; repo: string; numero: number; onCambio: () => void }) {
  const [fresco, setFresco] = createSignal(0);
  const [d, { refetch, mutate }] = createResource(() => ({ k: `${p.repo}#${p.numero}`, f: fresco() }), ({ f }) => prs.detalle(p.sujeto, p.repo, p.numero, f > 0));
  // Al día: cada 20 s con checks corriendo, cada 60 s si no; al volver a la ventana, enseguida.
  const corriendo = () => (d.latest?.checks ?? []).some((c) => c.estado !== 'terminado');
  let t: number | undefined;
  createEffect(() => { const ms = corriendo() ? 20000 : 60000; window.clearInterval(t); t = window.setInterval(() => void refetch(), ms); });
  const foco = () => { if (!document.hidden) void refetch(); };
  document.addEventListener('visibilitychange', foco);
  onCleanup(() => { window.clearInterval(t); document.removeEventListener('visibilitychange', foco); });

  const [vista, setVista] = createSignal<'conversacion' | 'checks' | 'archivos' | 'commits'>('conversacion');
  const [ocupado, setOcupado] = createSignal('');
  const [confirmar, setConfirmar] = createSignal<null | 'fusionar' | 'cerrar'>(null);
  const correr = async (que: string, f: () => Promise<unknown>, ok: string) => {
    if (ocupado()) return;
    setOcupado(que);
    try { await f(); avisos.avisar({ glifo: '✓', texto: ok }); setFresco((n) => n + 1); p.onCambio(); } catch (e) { avisos.avisar({ glifo: '✕', texto: textoError(e) }); } finally { setOcupado(''); }
  };
  const alAgente = async (texto: string) => {
    const s = p.sujeto;
    if (s.tipo !== 'tarjeta') return;
    await api.accion(s.host, s.tablero, s.id, 'nota', { texto: `PR #${p.numero} · ${texto}` });
    avisos.avisar({ glifo: '→', texto: 'Mandado al agente por el canal' });
  };

  return (
    <Show when={d.latest} fallback={<Show when={d.error} fallback={<Vacio>cargando…</Vacio>}><div class="pr-aviso pr-aviso--error" style={{ margin: '20px' }}>{textoError(d.error)}</div></Show>}>
      {(x) => {
        const n = () => x();
        const checksFalla = () => n().checks.filter((c) => c.estado === 'terminado' && c.conclusion === 'falla').length;
        const checksOk = () => n().checks.filter((c) => c.estado === 'terminado' && c.conclusion === 'ok').length;
        const hilosAbiertos = () => n().hilos_revision.filter((h) => !h.resuelto).length;
        return (
          <div class="pr-detalle" data-pr-detalle={n().numero}>
            <div class="pr-scroll">
              <Cabecera d={n()} sujeto={p.sujeto} repo={p.repo} onRefrescar={() => { setFresco((k) => k + 1); p.onCambio(); }} cargando={d.loading}
                onEditado={(c) => mutate({ ...n(), ...c })} correr={correr} onCerrarPR={() => setConfirmar('cerrar')} />
              <Show when={n().avisos.length}><div class="pr-aviso">{n().avisos.join(' · ')}</div></Show>
              {/* Fusionado o cerrado ya lo dicen la píldora y la línea de datos: el panel solo está mientras se puede actuar. */}
              <Show when={n().estado === 'abierto' || n().estado === 'borrador'}>
                <PanelFusion d={n()} ocupado={ocupado()} onFusionar={() => setConfirmar('fusionar')}
                  correr={correr} sujeto={p.sujeto} repo={p.repo} />
              </Show>
              <span class="tj-segmentos pr-sub" role="tablist">
                <Seg on={vista() === 'conversacion'} onClick={() => setVista('conversacion')} n={n().comentarios.length + n().revisiones.length + n().hilos_revision.length}>Conversación</Seg>
                <Seg on={vista() === 'checks'} onClick={() => setVista('checks')} n={n().checks.length} color={checksFalla() ? 'var(--error-texto)' : undefined}>Checks</Seg>
                <Seg on={vista() === 'archivos'} onClick={() => setVista('archivos')} n={n().n_archivos || n().archivos.length}>Archivos</Seg>
                <Seg on={vista() === 'commits'} onClick={() => setVista('commits')} n={n().commits.length}>Commits</Seg>
              </span>
              <Switch>
                <Match when={vista() === 'conversacion'}>
                  <Costado d={n()} linea />
                  <Conversacion d={n()} sujeto={p.sujeto} repo={p.repo} correr={correr} alAgente={p.sujeto.tipo === 'tarjeta' ? alAgente : undefined} hilosAbiertos={hilosAbiertos()} />
                </Match>
                <Match when={vista() === 'checks'}>
                  <Checks d={n()} sujeto={p.sujeto} repo={p.repo} correr={correr} ok={checksOk()} falla={checksFalla()} />
                </Match>
                <Match when={vista() === 'archivos'}><Archivos d={n()} sujeto={p.sujeto} /></Match>
                <Match when={vista() === 'commits'}><Commits d={n()} sujeto={p.sujeto} /></Match>
              </Switch>
            </div>
            <Costado d={n()} />
            <Show when={confirmar() === 'fusionar'}>
              <HojaFusionar d={n()} onCerrar={() => setConfirmar(null)}
                onFusionar={(c) => { setConfirmar(null); void correr('fusionar', () => prs.fusionar(p.sujeto, p.repo, p.numero, c), `PR #${p.numero} fusionado`); }} />
            </Show>
            <Show when={confirmar() === 'cerrar'}>
              <Hoja data-hoja="cerrar-pr" titulo={`Cerrar el PR #${n().numero}`} onCerrar={() => setConfirmar(null)}
                efecto="Se cierra sin fusionar. La rama queda; se puede reabrir." primaria={{ texto: 'Cerrar PR', destructiva: true, onClick: () => { setConfirmar(null); void correr('cerrar', () => prs.accion(p.sujeto, p.repo, p.numero, 'cerrar'), `PR #${p.numero} cerrado`); } }}>
                <span style={{ color: 'var(--texto-2)' }}>{n().titulo}</span>
              </Hoja>
            </Show>
          </div>
        );
      }}
    </Show>
  );
}

function Seg(p: { on: boolean; onClick: () => void; n?: number; color?: string; children: JSX.Element }) {
  return (
    <span role="tab" aria-selected={p.on} class="tj-segmento" classList={{ 'tj-segmento--on': p.on }} onClick={p.onClick}>
      {p.children}<Show when={p.n}><span class="tj-segmento__n" style={{ color: p.color }}>{p.n}</span></Show>
    </span>
  );
}

type Correr = (que: string, f: () => Promise<unknown>, ok: string) => Promise<void>;

function Cabecera(p: { d: DetallePR; sujeto: Sujeto; repo: string; onRefrescar: () => void; cargando: boolean; onEditado: (c: Partial<DetallePR>) => void; correr: Correr; onCerrarPR: () => void }) {
  const e = () => ESTADO_PR[p.d.estado] ?? ESTADO_PR.abierto;
  const [editando, setEditando] = createSignal(false);
  const [titulo, setTitulo] = createSignal('');
  let bMas!: HTMLButtonElement;
  const [mas, setMas] = createSignal(false);
  const items = (): ItemMenu[] => [
    { texto: 'Abrir en GitHub', derecha: '↗', onClick: () => window.open(p.d.url, '_blank', 'noopener') },
    { texto: 'Copiar enlace', onClick: () => void navigator.clipboard.writeText(p.d.url).then(() => avisos.avisar({ glifo: '✓', texto: 'Enlace copiado' })) },
    { texto: 'Editar título', deshabilitado: !p.d.puede.editar, onClick: () => { setTitulo(p.d.titulo); setEditando(true); } },
    ...(p.d.estado === 'abierto' ? [{ texto: 'Volver a borrador', deshabilitado: !p.d.puede.editar, onClick: () => void p.correr('borrador', () => prs.accion(p.sujeto, p.repo, p.d.numero, 'borrador'), 'Vuelve a borrador') }] : []),
    p.d.estado === 'cerrado'
      ? { texto: 'Reabrir', separadorAntes: true, onClick: () => void p.correr('reabrir', () => prs.accion(p.sujeto, p.repo, p.d.numero, 'reabrir'), 'PR reabierto') }
      : { texto: 'Cerrar sin fusionar…', destructivo: true, separadorAntes: true, deshabilitado: p.d.estado === 'fusionado' || !p.d.puede.editar, onClick: p.onCerrarPR },
  ];
  const guardarTitulo = () => {
    const t = titulo().trim();
    setEditando(false);
    if (!t || t === p.d.titulo) return;
    p.onEditado({ titulo: t });
    void p.correr('titulo', () => prs.editar(p.sujeto, p.repo, p.d.numero, { titulo: t }), 'Título actualizado');
  };
  return (
    <header class="pr-cab">
      <div class="pr-cab__l1">
        <span class="pr-pildora pr-pildora--grande" style={{ color: e().color, background: e().fondo }}>{e().texto}</span>
        <span class="pr-mono pr-meta">#{p.d.numero}</span>
        <span style={{ flex: '1' }} />
        <span class="pr-meta pr-oculta-estrecho" title={p.d.consultado}>{p.cargando ? 'cargando…' : p.d.consultado ? `al día ${hace(p.d.consultado)}` : ''}</span>
        <button type="button" class="pr-icono" title="Consultar GitHub ahora" aria-label="Refrescar" onClick={p.onRefrescar}>↻</button>
        <a class="pr-icono" href={p.d.url} target="_blank" rel="noopener noreferrer" title="Abrir en GitHub" aria-label="Abrir en GitHub">↗</a>
        <button ref={bMas} type="button" class="pr-icono" aria-label="Más acciones del PR" data-mas-pr onClick={() => setMas(!mas())} style={{ 'letter-spacing': '.1em', 'font-weight': '600' }}>···</button>
        <Show when={mas()}><Menu ancla={bMas} items={items()} onCerrar={() => setMas(false)} alinear="derecha" minAncho={220} /></Show>
      </div>
      <Show when={editando()} fallback={
        <h2 class="pr-titulo" title={p.d.puede.editar ? 'Doble clic para editar' : undefined} onDblClick={() => { if (p.d.puede.editar) { setTitulo(p.d.titulo); setEditando(true); } }}>{p.d.titulo}</h2>
      }>
        <input class="b-entrada pr-titulo-ed" value={titulo()} ref={(el) => queueMicrotask(() => el.select())} onInput={(e) => setTitulo(e.currentTarget.value)}
          onKeyDown={(e) => { if (e.key === 'Enter') guardarTitulo(); if (e.key === 'Escape') { e.stopPropagation(); setEditando(false); } }} onBlur={guardarTitulo} />
      </Show>
      <div class="pr-cab__l2">
        <span class="pr-dato"><span class="pr-mono pr-rama" title={p.d.head}>{p.d.head}</span><span class="pr-meta">→</span><span class="pr-mono pr-rama">{p.d.base}</span></span>
        <span class="pr-dato pr-meta"><b>{p.d.autor.login}</b> abrió {corto(p.d.creado)}</span>
        <Show when={p.d.fusionado}><span class="pr-dato pr-meta">fusionado {corto(p.d.fusionado)}</span></Show>
        <Show when={!p.d.fusionado}><span class="pr-dato pr-meta">actualizado {corto(p.d.actualizado)}</span></Show>
        <span class="pr-dato pr-mono"><span style={{ color: 'var(--ok-texto)' }}>+{p.d.adiciones}</span><span style={{ color: 'var(--error-texto)' }}>−{p.d.borrados}</span><span class="pr-meta">{p.d.n_archivos} archivo{p.d.n_archivos === 1 ? '' : 's'}</span></span>
      </div>
    </header>
  );
}

function PanelFusion(p: { d: DetallePR; ocupado: string; onFusionar: () => void; correr: Correr; sujeto: Sujeto; repo: string }) {
  const b = () => BLOQUEO[p.d.bloqueo] ?? BLOQUEO.desconocido;
  const terminado = () => p.d.estado === 'fusionado' || p.d.estado === 'cerrado';
  const ok = () => p.d.checks.filter((c) => c.estado === 'terminado' && c.conclusion === 'ok').length;
  const falla = () => p.d.checks.filter((c) => c.estado === 'terminado' && c.conclusion === 'falla').length;
  const corriendo = () => p.d.checks.filter((c) => c.estado !== 'terminado').length;
  const dec = () => DECISION[p.d.decision ?? ''];
  const puedeFusionar = () => p.d.puede.fusionar && p.d.estado === 'abierto' && ['limpio', 'inestable'].includes(p.d.bloqueo);
  const color = () => (terminado() ? 'var(--borde)' : p.d.bloqueo === 'limpio' ? 'var(--ok-borde)' : p.d.bloqueo === 'conflictos' ? 'var(--error-borde)' : 'var(--atencion-borde)');
  return (
    <div class="pr-fusion" style={{ 'border-color': color() }} data-pr-fusion={p.d.bloqueo}>
      <Show when={!terminado()} fallback={
        <div class="pr-fusion__fila">
          <span style={{ color: p.d.estado === 'fusionado' ? 'var(--otro-texto)' : 'var(--error-texto)', 'font-weight': '600' }}>
            {p.d.estado === 'fusionado' ? `Fusionado en ${p.d.base}` : 'Cerrado sin fusionar'}
          </span>
          <span class="pr-meta">{corto(p.d.fusionado || p.d.cerrado)}</span>
        </div>
      }>
        <div class="pr-fusion__estados">
          <div class="pr-fusion__est"><span style={{ color: falla() ? 'var(--error)' : corriendo() ? 'var(--atencion)' : 'var(--ok)' }}>{falla() ? '✕' : corriendo() ? '◐' : p.d.checks.length ? '✓' : '·'}</span>
            <span>{p.d.checks.length ? `${ok()} de ${p.d.checks.length} checks en verde${falla() ? ` · ${falla()} fallan` : ''}${corriendo() ? ` · ${corriendo()} corriendo` : ''}` : 'sin checks'}</span></div>
          <div class="pr-fusion__est"><span style={{ color: dec().color }}>{p.d.decision === 'aprobado' ? '✓' : p.d.decision === 'cambios' ? '✕' : '○'}</span>
            <span>{p.d.decision === 'aprobado' ? `Aprobado por ${p.d.revisiones.filter((r) => r.estado === 'aprobado').map((r) => r.autor).filter((v, i, a) => a.indexOf(v) === i).join(', ')}`
              : p.d.decision === 'cambios' ? 'Pidieron cambios' : p.d.revisores_pedidos.length ? `Esperando a ${p.d.revisores_pedidos.map((r) => r.login || r.equipo).join(', ')}` : 'sin revisión'}</span></div>
          <div class="pr-fusion__est"><span style={{ color: b().color }}>{p.d.bloqueo === 'limpio' ? '✓' : p.d.bloqueo === 'conflictos' ? '✕' : '●'}</span><span style={{ color: b().color }}>{b().texto}</span></div>
          <Show when={p.d.auto_merge}><div class="pr-fusion__est"><span style={{ color: 'var(--enlace)' }}>⟳</span><span>Auto-merge activo ({p.d.auto_merge!.metodo}): se fusiona solo al pasar todo</span></div></Show>
        </div>
        <div class="pr-fusion__acciones">
          <Show when={p.d.estado === 'borrador'}>
            <Boton variante="primaria" data-pr-listo cargando={p.ocupado === 'listo' && 'Marcando'} disabled={!p.d.puede.editar}
              onClick={() => void p.correr('listo', () => prs.accion(p.sujeto, p.repo, p.d.numero, 'listo'), 'Listo para revisión')}>Marcar listo para revisión</Boton>
          </Show>
          <Show when={p.d.estado === 'abierto'}>
            <Boton variante="primaria" data-pr-fusionar disabled={!puedeFusionar()} onClick={p.onFusionar}
              title={puedeFusionar() ? undefined : p.d.puede.fusionar ? b().texto : 'Tu usuario de GitHub no puede fusionar en este repo'}>Fusionar…</Boton>
            <Show when={!p.d.auto_merge && p.d.puede.fusionar && !puedeFusionar() && p.d.bloqueo !== 'conflictos'}>
              <Boton cargando={p.ocupado === 'auto' && 'Activando'} onClick={() => void p.correr('auto', () => prs.fusionar(p.sujeto, p.repo, p.d.numero, { metodo: p.d.metodos[0] ?? 'squash', borrar_rama: true, auto: true }), 'Auto-merge activado')}>Auto-merge</Boton>
            </Show>
            <Show when={p.d.auto_merge}>
              <Boton variante="plana" onClick={() => void p.correr('auto', () => prs.fusionar(p.sujeto, p.repo, p.d.numero, { metodo: p.d.auto_merge!.metodo, borrar_rama: false, auto: false, cancelar_auto: true }), 'Auto-merge quitado')}>Quitar auto-merge</Boton>
            </Show>
          </Show>
          <Show when={p.d.bloqueo === 'detras' || p.d.bloqueo === 'conflictos'}>
            <Boton cargando={p.ocupado === 'actualizar' && 'Actualizando'} disabled={p.d.bloqueo === 'conflictos'}
              title={p.d.bloqueo === 'conflictos' ? 'Con conflictos hay que resolverlos en el worktree (pestaña Git › Traer de base)' : undefined}
              onClick={() => void p.correr('actualizar', () => prs.accion(p.sujeto, p.repo, p.d.numero, 'actualizar-rama'), 'Rama actualizada con la base')}>Actualizar rama</Boton>
          </Show>
          <Show when={p.d.checks.some((c) => c.conclusion === 'falla')}>
            <Boton variante="plana" cargando={p.ocupado === 'reejecutar' && 'Relanzando'} onClick={() => void p.correr('reejecutar', () => prs.reejecutar(p.sujeto, p.repo, p.d.numero, { solo_fallidos: true }), 'Checks fallidos relanzados')}>Re-ejecutar fallidos</Boton>
          </Show>
        </div>
      </Show>
    </div>
  );
}

function HojaFusionar(p: { d: DetallePR; onCerrar: () => void; onFusionar: (c: { metodo: string; borrar_rama: boolean }) => void }) {
  const [metodo, setMetodo] = createSignal<string>(p.d.metodos.includes('squash') ? 'squash' : p.d.metodos[0] ?? 'merge');
  const [borrar, setBorrar] = createSignal(true);
  const NOMBRE: Record<string, string> = { squash: 'Squash y fusionar', merge: 'Commit de merge', rebase: 'Rebase y fusionar' };
  const AYUDA: Record<string, string> = { squash: 'Un solo commit en la base', merge: 'Conserva los commits y añade uno de merge', rebase: 'Reaplica los commits sobre la base' };
  return (
    <Hoja data-hoja="fusionar-pr" titulo={`Fusionar #${p.d.numero} en ${p.d.base}`} onCerrar={p.onCerrar}
      efecto={`${p.d.commits.length} commit${p.d.commits.length === 1 ? '' : 's'} · +${p.d.adiciones} −${p.d.borrados}${borrar() ? ` · borra ${p.d.head}` : ''}`}
      primaria={{ texto: NOMBRE[metodo()] ?? 'Fusionar', onClick: () => p.onFusionar({ metodo: metodo(), borrar_rama: borrar() }) }}>
      <Show when={p.d.bloqueo === 'inestable'}><div class="i-aviso">● Hay checks que no pasan. GitHub deja fusionar igual.</div></Show>
      <Campo etiqueta="Cómo" for="fu-metodo">
        <div class="nh-opciones" id="fu-metodo" style={{ 'flex-direction': 'column', 'align-items': 'stretch' }}>
          <For each={p.d.metodos}>{(m) => (
            <button type="button" class="nh-op" classList={{ 'nh-op--on': metodo() === m }} style={{ height: 'auto', padding: '8px 12px', 'justify-content': 'space-between' }} onClick={() => setMetodo(m)}>
              <span>{NOMBRE[m] ?? m}</span><span style={{ 'font-size': '12px', color: 'var(--texto-meta)', 'font-weight': '400' }}>{AYUDA[m]}</span>
            </button>
          )}</For>
        </div>
      </Campo>
      <label style={{ display: 'flex', gap: '8px', 'align-items': 'center', 'font-size': '13px', color: 'var(--texto-2)', cursor: 'pointer' }}>
        <input type="checkbox" checked={borrar()} onChange={(e) => setBorrar(e.currentTarget.checked)} style={{ margin: '0', 'accent-color': 'var(--primario)' }} />
        Borrar la rama <code class="md-code">{p.d.head}</code> en GitHub al fusionar
      </label>
    </Hoja>
  );
}

// ---------- Conversación ----------

type Evento = { tipo: 'comentario' | 'revision'; fecha: string; autor: string; cuerpo: string; estado?: string; id?: string };

function Conversacion(p: { d: DetallePR; sujeto: Sujeto; repo: string; correr: Correr; alAgente?: (t: string) => Promise<void>; hilosAbiertos: number }) {
  const eventos = createMemo<Evento[]>(() => [
    ...p.d.comentarios.map((c) => ({ tipo: 'comentario' as const, fecha: c.fecha, autor: c.autor, cuerpo: c.cuerpo, id: c.id })),
    ...p.d.revisiones.filter((r) => r.estado !== 'comentario' || r.cuerpo).map((r) => ({ tipo: 'revision' as const, fecha: r.fecha, autor: r.autor, cuerpo: r.cuerpo, estado: r.estado })),
  ].sort((a, b) => new Date(a.fecha).getTime() - new Date(b.fecha).getTime()));
  const [verResueltos, setVerResueltos] = createSignal(false);
  return (
    <div class="pr-conv">
      <article class="pr-burbuja pr-burbuja--autor">
        <div class="pr-burbuja__cab"><Avatar login={p.d.autor.login} /><b>{p.d.autor.login}</b><span class="pr-meta">abrió el PR {corto(p.d.creado)}</span></div>
        <Markdown texto={p.d.cuerpo} />
      </article>

      <Show when={p.d.hilos_revision.length}>
        <div class="pr-seccion">
          <span class="i-etq">Comentarios en el código · {p.hilosAbiertos} sin resolver</span>
          <Show when={p.d.hilos_revision.length > p.hilosAbiertos}>
            <button type="button" class="pr-enlace" onClick={() => setVerResueltos(!verResueltos())}>{verResueltos() ? 'ocultar resueltos' : `ver ${p.d.hilos_revision.length - p.hilosAbiertos} resueltos`}</button>
          </Show>
        </div>
        <For each={p.d.hilos_revision.filter((h) => verResueltos() || !h.resuelto)}>{(h) => (
          <HiloCodigo h={h} sujeto={p.sujeto} repo={p.repo} numero={p.d.numero} correr={p.correr} alAgente={p.alAgente} />
        )}</For>
      </Show>

      <Show when={eventos().length}><div class="pr-seccion"><span class="i-etq">Actividad</span></div></Show>
      <For each={eventos()}>{(e) => (
        <article class="pr-burbuja" classList={{ 'pr-burbuja--aprobado': e.estado === 'aprobado', 'pr-burbuja--cambios': e.estado === 'cambios' }}>
          <div class="pr-burbuja__cab">
            <Avatar login={e.autor} /><b>{e.autor}</b>
            <Show when={e.tipo === 'revision'}>
              <span class="pr-pildora" style={{ color: e.estado === 'aprobado' ? 'var(--ok-texto)' : e.estado === 'cambios' ? 'var(--error-texto)' : 'var(--texto-2)', background: e.estado === 'aprobado' ? 'var(--ok-fondo)' : e.estado === 'cambios' ? 'var(--error-fondo)' : 'var(--fondo-control)' }}>
                {e.estado === 'aprobado' ? 'aprobó' : e.estado === 'cambios' ? 'pidió cambios' : e.estado === 'descartada' ? 'revisión descartada' : 'revisó'}
              </span>
            </Show>
            <span class="pr-meta">{corto(e.fecha)}</span>
            <span style={{ flex: '1' }} />
            <Show when={p.alAgente && e.cuerpo}>
              <button type="button" class="pr-enlace" title="Mandárselo a la sesión de la tarjeta" onClick={() => void p.alAgente!(`${e.autor}: ${e.cuerpo}`)}>→ al agente</button>
            </Show>
          </div>
          <Show when={e.cuerpo}><Markdown texto={e.cuerpo} /></Show>
        </article>
      )}</For>

      <Redactor d={p.d} sujeto={p.sujeto} repo={p.repo} correr={p.correr} />
    </div>
  );
}

function HiloCodigo(p: { h: HiloRevision; sujeto: Sujeto; repo: string; numero: number; correr: Correr; alAgente?: (t: string) => Promise<void> }) {
  const [resp, setResp] = createSignal('');
  const [abierto, setAbierto] = createSignal(false);
  const donde = () => `${p.h.ruta}${p.h.linea ? `:${p.h.linea}` : ''}`;
  return (
    <article class="pr-hilo" classList={{ 'pr-hilo--resuelto': p.h.resuelto }} data-pr-hilo={p.h.id}>
      <div class="pr-hilo__cab">
        <span class="pr-mono" style={{ color: 'var(--texto-2)' }}>{donde()}</span>
        <Show when={p.h.desactualizado}><span class="pr-pildora" style={{ color: 'var(--texto-meta)', background: 'var(--fondo-control)' }}>desactualizado</span></Show>
        <Show when={p.h.resuelto}><span class="pr-pildora" style={{ color: 'var(--ok-texto)', background: 'var(--ok-fondo)' }}>resuelto</span></Show>
        <span style={{ flex: '1' }} />
        <Show when={p.alAgente}>
          <button type="button" class="pr-enlace" onClick={() => void p.alAgente!(`${donde()} · ${p.h.comentarios.map((c) => `${c.autor}: ${c.cuerpo}`).join(' / ')}`)}>→ al agente</button>
        </Show>
        <button type="button" class="pr-enlace" onClick={() => void p.correr('resolver', () => prs.resolver(p.sujeto, p.repo, p.numero, p.h.id, !p.h.resuelto), p.h.resuelto ? 'Hilo reabierto' : 'Hilo resuelto')}>
          {p.h.resuelto ? 'Reabrir' : 'Resolver'}
        </button>
      </div>
      <For each={p.h.comentarios}>{(c) => (
        <div class="pr-hilo__com"><div class="pr-burbuja__cab"><Avatar login={c.autor} /><b>{c.autor}</b><span class="pr-meta">{corto(c.fecha)}</span></div><Markdown texto={c.cuerpo} /></div>
      )}</For>
      <Show when={abierto()} fallback={<button type="button" class="pr-responder" onClick={() => setAbierto(true)}>Responder…</button>}>
        <div class="pr-hilo__resp">
          <textarea class="b-entrada" rows={2} value={resp()} placeholder="Responder en el hilo" onInput={(e) => setResp(e.currentTarget.value)} ref={(el) => queueMicrotask(() => el.focus())} />
          <div style={{ display: 'flex', gap: '6px', 'justify-content': 'flex-end' }}>
            <Boton pequeno variante="plana" onClick={() => setAbierto(false)}>Cancelar</Boton>
            <Boton pequeno variante="primaria" disabled={!resp().trim()} onClick={() => { const t = resp().trim(); void p.correr('responder', () => prs.responder(p.sujeto, p.repo, p.numero, p.h.id, t), 'Respuesta enviada').then(() => { setResp(''); setAbierto(false); }); }}>Responder</Boton>
          </div>
        </div>
      </Show>
    </article>
  );
}

function Redactor(p: { d: DetallePR; sujeto: Sujeto; repo: string; correr: Correr }) {
  const [texto, setTexto] = createSignal('');
  const listo = () => !!texto().trim();
  const enviar = (que: 'comentar' | 'aprobar' | 'cambios') => {
    const t = texto().trim();
    const f = que === 'comentar' ? () => prs.comentar(p.sujeto, p.repo, p.d.numero, t) : () => prs.revisar(p.sujeto, p.repo, p.d.numero, que, t);
    void p.correr(que, f, que === 'comentar' ? 'Comentario publicado' : que === 'aprobar' ? 'Aprobaste el PR' : 'Pediste cambios').then(() => setTexto(''));
  };
  return (
    <div class="pr-redactor">
      <textarea class="b-entrada" rows={3} data-pr-comentario value={texto()} placeholder="Comentar en el PR (Markdown)…" onInput={(e) => setTexto(e.currentTarget.value)}
        onKeyDown={(e) => { if (e.key === 'Enter' && (e.metaKey || e.ctrlKey) && listo()) { e.preventDefault(); enviar('comentar'); } }} />
      <div class="pr-redactor__acc">
        <span class="pr-meta">⌘↵ comenta · se publica en GitHub con tu usuario</span>
        <span style={{ flex: '1' }} />
        <Show when={p.d.puede.revisar && p.d.estado !== 'fusionado' && p.d.estado !== 'cerrado'}>
          <Boton pequeno variante="plana" onClick={() => enviar('cambios')} disabled={!listo()} title="Pedir cambios necesita un comentario">Pedir cambios</Boton>
          <Boton pequeno onClick={() => enviar('aprobar')}>Aprobar</Boton>
        </Show>
        <Boton pequeno variante="primaria" disabled={!listo()} onClick={() => enviar('comentar')}>Comentar</Boton>
      </div>
    </div>
  );
}

// ---------- Checks, archivos, commits ----------

function Checks(p: { d: DetallePR; sujeto: Sujeto; repo: string; correr: Correr; ok: number; falla: number }) {
  const [abierto, setAbierto] = createSignal<string | null>(null);
  const orden = () => [...p.d.checks].sort((a, b) => peso(a) - peso(b) || a.nombre.localeCompare(b.nombre));
  const peso = (c: Check) => (c.conclusion === 'falla' ? 0 : c.estado !== 'terminado' ? 1 : c.conclusion === 'ok' ? 3 : 2);
  return (
    <div class="pr-bloque">
      <div class="pr-seccion">
        <span class="i-etq">{p.ok} de {p.d.checks.length} en verde{p.falla ? ` · ${p.falla} fallan` : ''}</span>
        <span style={{ flex: '1' }} />
        <Show when={p.d.checks.length}>
          <button type="button" class="pr-enlace" onClick={() => void p.correr('reejecutar', () => prs.reejecutar(p.sujeto, p.repo, p.d.numero, { solo_fallidos: false }), 'Checks relanzados')}>Re-ejecutar todos</button>
        </Show>
      </div>
      <For each={orden()} fallback={<div class="pr-vacio">sin checks</div>}>{(c) => {
        const ic = ICONO_CHECK(c);
        const k = () => String(c.job_id ?? c.id);
        return (
          <div class="pr-check" classList={{ 'pr-check--abierto': abierto() === k() }}>
            <button type="button" class="pr-check__fila" onClick={() => setAbierto(abierto() === k() ? null : k())} data-pr-check={c.nombre}>
              <span style={{ color: ic[1], font: 'var(--m-meta)', width: '14px' }}>{ic[0]}</span>
              <span class="pr-check__nombre">{c.nombre}</span>
              <span class="pr-meta">{c.flujo}</span>
              <span style={{ flex: '1' }} />
              <span class="pr-meta">{c.estado === 'en-cola' ? 'en cola' : duracion(c.inicio, c.fin)}</span>
              <Show when={c.url}><a class="pr-icono" href={c.url} target="_blank" rel="noopener noreferrer" onClick={(e) => e.stopPropagation()} title="Ver en GitHub">↗</a></Show>
            </button>
            <Show when={abierto() === k() && c.job_id}><LogCheck sujeto={p.sujeto} repo={p.repo} numero={p.d.numero} job={c.job_id!} /></Show>
          </div>
        );
      }}</For>
    </div>
  );
}

function LogCheck(p: { sujeto: Sujeto; repo: string; numero: number; job: string | number }) {
  const [log] = createResource(() => p.job, (j) => prs.log(p.sujeto, p.repo, p.numero, j));
  return (
    <pre class="pr-log">{log.loading ? 'cargando…' : log.error ? textoError(log.error) : (log()?.lineas ?? []).join('\n') || 'log vacío'}</pre>
  );
}

/** Abre Git con ese commit (o ese archivo en el commit más reciente del PR que lo toque). Solo en tarjetas. */
function abrirEnGit(s: Sujeto, commits: string[], ruta?: string) {
  if (s.tipo !== 'tarjeta') return;
  irGit.pedir({ tarjeta: claveTarjeta({ host: s.host, tablero: s.tablero, id: s.id }), commits, ruta });
  estado.setUi('superficie', 'git');
}

function Archivos(p: { d: DetallePR; sujeto: Sujeto }) {
  const { setUi } = estado;
  const recientes = () => [...p.d.commits].reverse().map((c) => c.oid);
  const max = () => Math.max(1, ...p.d.archivos.map((a) => a.adiciones + a.borrados));
  return (
    <div class="pr-bloque">
      <div class="pr-seccion"><span class="i-etq">{p.d.n_archivos || p.d.archivos.length} archivos · +{p.d.adiciones} −{p.d.borrados}</span><span style={{ flex: '1' }} />
        <button type="button" class="pr-enlace" onClick={() => setUi('superficie', 'git')}>Ver el diff en Git</button></div>
      <For each={p.d.archivos} fallback={<div class="pr-vacio">sin archivos</div>}>{(a) => (
        <div class="pr-archivo" classList={{ 'pr-clic': p.sujeto.tipo === 'tarjeta' }} title={p.sujeto.tipo === 'tarjeta' ? 'Abrir el diff en Git' : undefined}
          onClick={() => abrirEnGit(p.sujeto, recientes(), a.ruta)}>
          <span class="pr-mono pr-archivo__ruta" title={a.ruta}>{a.ruta}</span>
          <span class="pr-mono"><span style={{ color: 'var(--ok-texto)' }}>+{a.adiciones}</span> <span style={{ color: 'var(--error-texto)' }}>−{a.borrados}</span></span>
          <span class="pr-barra"><span style={{ width: `${(a.adiciones / max()) * 100}%`, background: 'var(--ok)' }} /><span style={{ width: `${(a.borrados / max()) * 100}%`, background: 'var(--error)' }} /></span>
        </div>
      )}</For>
    </div>
  );
}

function Commits(p: { d: DetallePR; sujeto: Sujeto }) {
  return (
    <div class="pr-bloque">
      <For each={[...p.d.commits].reverse()} fallback={<div class="pr-vacio">sin commits</div>}>{(c) => {
        const k = CHECKS[(c.checks || 'ninguno') as keyof typeof CHECKS];
        return (
          <div class="pr-commit" classList={{ 'pr-clic': p.sujeto.tipo === 'tarjeta' }} title={p.sujeto.tipo === 'tarjeta' ? 'Abrir este commit en Git' : undefined}
            onClick={() => abrirEnGit(p.sujeto, [c.oid])}>
            <span title={k[2]} style={{ color: k[1], font: 'var(--m-meta)', width: '14px' }}>{k[0]}</span>
            <span class="pr-commit__cuerpo">
              <span class="pr-commit__titulo" title={c.titulo}>{c.titulo}</span>
              <span class="pr-meta">{c.autor} · {corto(c.fecha)} · <span class="pr-mono">{c.oid.slice(0, 7)}</span></span>
            </span>
          </div>
        );
      }}</For>
    </div>
  );
}

// ---------- Costado ----------

function Costado(p: { d: DetallePR; linea?: boolean }) {
  const estadoDe = (login: string) => [...p.d.revisiones].reverse().find((r) => r.autor === login)?.estado;
  const revisores = () => {
    const vistos = new Set<string>();
    const out: { quien: string; estado?: string; pedido: boolean }[] = [];
    for (const r of p.d.revisores_pedidos) { const q = r.login || r.equipo || ''; if (q && !vistos.has(q)) { vistos.add(q); out.push({ quien: q, pedido: true }); } }
    for (const r of p.d.revisiones) if (!vistos.has(r.autor) && r.autor !== p.d.autor.login) { vistos.add(r.autor); out.push({ quien: r.autor, estado: estadoDe(r.autor), pedido: false }); }
    return out;
  };
  // H06: solo las secciones con contenido; las vacías, en una línea al final.
  const vacias = () => [
    revisores().length ? '' : 'revisores', p.d.asignados.length ? '' : 'asignados', p.d.labels.length ? '' : 'etiquetas', p.d.milestone ? '' : 'milestone',
  ].filter(Boolean);
  const lineaVacias = () => {
    const v = vacias();
    return v.length === 1 ? `Sin ${v[0]}` : `Sin ${v.slice(0, -1).join(', ')} ni ${v[v.length - 1]}`;
  };
  return (
    <aside class="pr-costado" classList={{ 'pr-costado--linea': !!p.linea }} data-pr-costado>
      <Show when={revisores().length}>
        <div class="i-prop"><span class="i-etq">Revisores</span>
          <For each={revisores()}>{(r) => (
            <span class="pr-persona">
              <Avatar login={r.quien} anillo={r.estado === 'aprobado' ? 'var(--ok)' : r.estado === 'cambios' ? 'var(--error)' : undefined} />
              <span style={{ overflow: 'hidden', 'text-overflow': 'ellipsis', 'white-space': 'nowrap', 'min-width': '0' }}>{r.quien}</span>
              <span class="pr-pildora" style={{
                color: r.estado === 'aprobado' ? 'var(--ok-texto)' : r.estado === 'cambios' ? 'var(--error-texto)' : 'var(--texto-meta)',
                background: r.estado === 'aprobado' ? 'var(--ok-fondo)' : r.estado === 'cambios' ? 'var(--error-fondo)' : 'var(--fondo-control)', flex: 'none',
              }}>{r.estado === 'aprobado' ? '✓ aprobó' : r.estado === 'cambios' ? '✕ cambios' : r.pedido ? 'pendiente' : 'comentó'}</span>
            </span>
          )}</For>
        </div>
      </Show>
      <Show when={p.d.asignados.length}>
        <div class="i-prop"><span class="i-etq">Asignados</span>
          <For each={p.d.asignados}>{(a) => <span class="pr-persona"><Avatar login={a} />{a}</span>}</For>
        </div>
      </Show>
      <Show when={p.d.labels.length}>
        <div class="i-prop"><span class="i-etq">Etiquetas</span>
          <div style={{ display: 'flex', gap: '4px', 'flex-wrap': 'wrap' }}>
            <For each={p.d.labels}>{(l) => (
              <span class="pr-label" style={{ color: `#${l.color}`, background: `#${l.color}22`, 'border-color': `#${l.color}55` }}>{l.nombre}</span>
            )}</For>
          </div>
        </div>
      </Show>
      <Show when={p.d.milestone}><div class="i-prop"><span class="i-etq">Milestone</span><span>{p.d.milestone}</span></div></Show>
      <Show when={p.d.cierra.length}>
        <div class="i-prop"><span class="i-etq">Cierra</span>
          <For each={p.d.cierra}>{(i) => (
            <a class="md-a" href={i.url} target="_blank" rel="noopener noreferrer">#{i.numero} {i.titulo}</a>
          )}</For>
        </div>
      </Show>
      <Show when={vacias().length}>
        <span class="pr-costado__vacias" data-pr-costado-vacias>
          {lineaVacias()} · <a class="md-a" href={p.d.url} target="_blank" rel="noopener noreferrer" title="Se añaden en GitHub">añadir</a>
        </span>
      </Show>
    </aside>
  );
}

function Avatar(p: { login: string; anillo?: string }) {
  let h = 0;
  for (const c of p.login) h = (h * 31 + c.charCodeAt(0)) >>> 0;
  const colores = ['#4fb8b0', '#a58df0', '#6ea2e6', '#d59a6a', '#9fbf6b', '#c27fb4'];
  return <span class="pr-avatar" style={{ background: colores[h % colores.length], 'box-shadow': p.anillo ? `0 0 0 2px var(--fondo-panel), 0 0 0 3.5px ${p.anillo}` : undefined }}>{(p.login || '?').slice(0, 1).toUpperCase()}</span>;
}

// ---------- Crear PR ----------

function CrearPR(p: { sujeto: Sujeto; onCreado: (d?: Partial<DetallePR>) => void; onCancelar?: () => void }) {
  const [sug] = createResource(() => p.sujeto, (s) => prs.borrador(s).catch(() => undefined));
  const [titulo, setTitulo] = createSignal('');
  const [cuerpo, setCuerpo] = createSignal('');
  const [baseR, setBase] = createSignal('');
  const [borrador, setBorrador] = createSignal(false);
  const [vista, setVista] = createSignal(false);
  const [ocupado, setOcupado] = createSignal(false);
  const [err, setErr] = createSignal('');
  createEffect(on(() => sug(), (s) => { if (s) { if (!titulo()) setTitulo(s.titulo); if (!cuerpo()) setCuerpo(s.cuerpo); if (!baseR()) setBase(s.base); } }));
  const crear = async () => {
    if (!titulo().trim() || ocupado()) return;
    setOcupado(true); setErr('');
    try {
      const d = await prs.crear(p.sujeto, { repo: sug()?.repo ?? '', titulo: titulo().trim(), cuerpo: cuerpo(), base: baseR() || 'main', borrador: borrador() });
      avisos.avisar({ glifo: '✓', texto: `PR${d.numero ? ` #${d.numero}` : ''} creado` });
      p.onCreado(d);
    } catch (e) { setErr(textoError(e)); } finally { setOcupado(false); }
  };
  return (
    <div class="pr-scroll pr-crear-form" data-crear-pr-form>
      <h2 class="pr-titulo">Crear pull request</h2>
      <span class="pr-meta">El título y la descripción salen de la tarjeta (spec y decisiones de la bitácora). Edítalos antes de crear.</span>
      <Campo etiqueta="Título" for="pr-titulo" error={titulo().trim() ? undefined : 'Ponle un título.'}>
        <input id="pr-titulo" class="b-entrada" value={titulo()} onInput={(e) => setTitulo(e.currentTarget.value)} />
      </Campo>
      <div style={{ display: 'grid', 'grid-template-columns': '1fr auto', gap: '16px', 'align-items': 'end' }}>
        <Campo etiqueta="Base" for="pr-base"><input id="pr-base" class="b-entrada" value={baseR()} placeholder="main" onInput={(e) => setBase(e.currentTarget.value)} style={{ 'font-family': 'var(--mono)' }} /></Campo>
        <label style={{ display: 'flex', gap: '8px', 'align-items': 'center', height: '32px', 'font-size': '13px', color: 'var(--texto-2)', cursor: 'pointer' }}>
          <input type="checkbox" checked={borrador()} onChange={(e) => setBorrador(e.currentTarget.checked)} style={{ margin: '0', 'accent-color': 'var(--primario)' }} /> Como borrador
        </label>
      </div>
      <div class="b-campo">
        <div style={{ display: 'flex', 'align-items': 'center' }}>
          <label class="b-campo__etiqueta" for="pr-cuerpo">Descripción</label><span style={{ flex: '1' }} />
          <span class="tj-segmentos"><Seg on={!vista()} onClick={() => setVista(false)}>Escribir</Seg><Seg on={vista()} onClick={() => setVista(true)}>Vista previa</Seg></span>
        </div>
        <Show when={vista()} fallback={<textarea id="pr-cuerpo" class="b-entrada" rows={12} value={cuerpo()} onInput={(e) => setCuerpo(e.currentTarget.value)} style={{ font: 'var(--m-base)', resize: 'vertical' }} />}>
          <div class="pr-burbuja"><Markdown texto={cuerpo()} /></div>
        </Show>
      </div>
      <Show when={err()}><div class="pr-aviso pr-aviso--error">{err()}</div></Show>
      <div style={{ display: 'flex', gap: '8px', 'justify-content': 'flex-end' }}>
        <Show when={p.onCancelar}><Boton variante="plana" onClick={p.onCancelar}>Cancelar</Boton></Show>
        <Boton variante="primaria" data-pr-crear cargando={ocupado() && 'Creando'} disabled={!titulo().trim()} onClick={() => void crear()}>{borrador() ? 'Crear borrador' : 'Crear PR'}</Boton>
      </div>
    </div>
  );
}
