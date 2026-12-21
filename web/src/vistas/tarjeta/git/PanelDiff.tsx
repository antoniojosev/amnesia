// Columna derecha de la superficie Git: cabecera del archivo y diff unificado.
import { For, Match, Show, Switch, createEffect, createMemo, createSignal } from 'solid-js';
import type { CambioGit, DiffGit } from '../../../lib/api';
import { comentar, deAcuerdo, estaResuelta, type Anotacion } from '../../../lib/anotaciones';
import type { RefTarjeta } from '../../../lib/ui';
import { Boton } from '../../../componentes/base';
import { hora } from '../comun';
import { textoDiff } from '../../../componentes/comunes';
import { Vacio } from '../comun';
import { parsearDiff, partirRuta, type LineaDiff } from './diff';

const MAX_LINEAS = 4000;
const FONDO = { add: 'var(--ok-fondo)', del: 'var(--error-fondo)' } as const;
const TEXTO = { add: 'var(--ok-texto)', del: 'var(--error-texto)' } as const;
const SIGNO = { add: '+', del: '−' } as const;
const COLOR_SIGNO = { add: 'var(--ok)', del: 'var(--error)' } as const;

/** Lo que PanelDiff necesita para las anotaciones del archivo abierto y el recorrido. */
export interface PropsAnotaciones {
  ref: RefTarjeta;
  anotaciones: Anotacion[];
  /** Anotación abierta (su popover). */
  activa: string | null;
  onActivar: (id: string | null) => void;
  /** Recorrido: «k de N», saltos y «Marcar visto». */
  k: number; n: number; anterior: () => void; siguiente: () => void;
  visto: boolean; marcarVisto: () => void; abrirArchivo: () => void;
}

function Popover(p: { a: Anotacion; x: PropsAnotaciones }) {
  const [escribiendo, setEscribiendo] = createSignal(false);
  const [texto, setTexto] = createSignal('');
  const [err, setErr] = createSignal('');
  const [env, setEnv] = createSignal(false);
  const decision = () => p.a.tipo === 'decision';
  const resuelta = () => estaResuelta(p.x.ref, p.a);
  const correr = async (f: () => Promise<void>) => {
    setEnv(true); setErr('');
    try { await f(); setEscribiendo(false); setTexto(''); } catch (e) { setErr(e instanceof Error ? e.message : String(e)); } finally { setEnv(false); }
  };
  const quien = () => (p.a.autor.tipo === 'agente' ? 'agente' : p.a.autor.persona || p.a.autor.id);
  return (
    <div data-popover-anotacion={p.a.tipo} role="dialog" aria-label={`Anotación en la línea ${p.a.linea}`} style={{
      margin: '4px 18px 8px 112px', 'max-width': '560px', background: 'var(--fondo-tarjeta)', border: `1px solid ${decision() ? 'var(--atencion)' : 'var(--borde-fuerte)'}`,
      'border-radius': 'var(--r-panel)', 'box-shadow': 'var(--sombra-menu)', padding: '12px 14px', display: 'flex', 'flex-direction': 'column', gap: '8px',
      font: 'var(--t-base)', 'white-space': 'normal', color: 'var(--texto-2)',
    }}>
      <div style={{ display: 'flex', gap: '8px', 'align-items': 'baseline', font: 'var(--t-2)' }}>
        <span style={{ color: decision() ? 'var(--atencion-texto)' : 'var(--trabajando-texto)', 'font-weight': '600' }}>{decision() ? 'decisión · confirmar' : 'nota'}</span>
        <span style={{ color: 'var(--texto-meta)' }}>{quien()} · {hora(p.a.ts)}</span>
        <span style={{ flex: '1' }} />
        <button type="button" aria-label="Cerrar la anotación" onClick={() => p.x.onActivar(null)} style={{ border: 'none', background: 'none', color: 'var(--texto-meta)', cursor: 'pointer' }}>×</button>
      </div>
      <p style={{ margin: '0', 'line-height': '1.5', color: 'var(--texto)', 'text-wrap': 'pretty' }}>{p.a.texto}</p>
      <Show when={escribiendo()}>
        <textarea data-comentario class="b-entrada" rows={2} value={texto()} placeholder="Qué quieres que haga o cambie" onInput={(e) => setTexto(e.currentTarget.value)}
          ref={(el) => queueMicrotask(() => el.focus())}
          onKeyDown={(e) => { if (e.key === 'Enter' && (e.metaKey || e.ctrlKey) && texto().trim()) { e.preventDefault(); void correr(() => comentar(p.x.ref, p.a, texto())); } if (e.key === 'Escape') { e.stopPropagation(); setEscribiendo(false); } }}
          style={{ height: 'auto', padding: '8px 10px', resize: 'vertical', 'line-height': '1.5' }} />
      </Show>
      <div style={{ display: 'flex', gap: '8px', 'align-items': 'center', 'flex-wrap': 'wrap' }}>
        <Show when={decision() && !resuelta() && !escribiendo()}>
          <Boton pequeno variante="primaria" data-de-acuerdo cargando={env() && 'Enviando'} onClick={() => void correr(() => deAcuerdo(p.x.ref, p.a))}>De acuerdo</Boton>
        </Show>
        <Show when={resuelta()}><span style={{ font: 'var(--t-2)', color: 'var(--ok-texto)' }}>✓ resuelta</span></Show>
        <Show when={!escribiendo()} fallback={
          <>
            <Boton pequeno variante="primaria" data-enviar-comentario disabled={!texto().trim()} cargando={env() && 'Enviando'} atajo="⌘↵"
              onClick={() => void correr(() => comentar(p.x.ref, p.a, texto()))}>Mandar al agente</Boton>
            <Boton pequeno variante="plana" onClick={() => setEscribiendo(false)}>Cancelar</Boton>
          </>
        }>
          <Boton pequeno data-comentar onClick={() => setEscribiendo(true)}>Comentar → al agente</Boton>
        </Show>
        <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>queda en la bitácora; le llega por el canal, no por la terminal</span>
      </div>
      <Show when={err()}><span style={{ font: 'var(--t-2)', color: 'var(--error)' }}>{err()}</span></Show>
    </div>
  );
}

function Marca(p: { a: Anotacion; x: PropsAnotaciones }) {
  const color = () => (estaResuelta(p.x.ref, p.a) ? 'var(--texto-meta)' : p.a.tipo === 'decision' ? 'var(--atencion)' : 'var(--trabajando)');
  return (
    <button type="button" data-marca-anotacion={p.a.tipo} aria-label={`${p.a.tipo === 'decision' ? 'Decisión' : 'Nota'} en la línea ${p.a.linea}`}
      onClick={() => p.x.onActivar(p.x.activa === p.a.id ? null : p.a.id)} style={{
        width: '10px', height: '10px', 'border-radius': '50%', border: 'none', padding: '0', background: color(), cursor: 'pointer', 'align-self': 'center',
      }} />
  );
}

function Linea(p: { l: LineaDiff; x?: PropsAnotaciones }) {
  const l = p.l;
  const aqui = () => (p.x && l.nuevo !== undefined && l.tipo !== 'del' ? p.x.anotaciones.filter((a) => a.linea === l.nuevo) : []);
  const abierta = () => aqui().find((a) => a.id === p.x?.activa);
  if (l.tipo === 'hunk') {
    return (
      <div style={{ display: 'flex', background: 'var(--fondo-panel)', color: 'var(--trabajando)', padding: '3px 18px 3px 0', 'margin-top': '8px', 'white-space': 'pre' }}>
        <span style={{ width: '96px', flex: 'none' }} />
        <span>{l.texto}</span>
      </div>
    );
  }
  if (l.tipo === 'meta') {
    return <div style={{ padding: '2px 18px 2px 112px', color: 'var(--texto-meta)', 'white-space': 'pre' }}>{l.texto}</div>;
  }
  const t = l.tipo;
  return (
    <>
    <div data-linea-nueva={l.nuevo} style={{ display: 'flex', 'padding-right': '18px', background: t === 'ctx' ? 'transparent' : FONDO[t], 'min-width': 'max-content' }}>
      <span style={{ width: '96px', flex: 'none', display: 'flex', gap: '8px', color: 'var(--texto-meta)', 'font-size': '11px', 'user-select': 'none', position: 'relative' }}>
        <Show when={aqui().length}><span style={{ position: 'absolute', left: '4px', top: '0', bottom: '0', display: 'flex' }}><Marca a={aqui()[0]} x={p.x!} /></span></Show>
        <span style={{ width: '44px', 'text-align': 'right' }}>{l.viejo ?? ''}</span>
        <span style={{ width: '44px', 'text-align': 'right' }}>{l.nuevo ?? ''}</span>
      </span>
      <span style={{ width: '16px', flex: 'none', 'text-align': 'center', color: t === 'ctx' ? 'transparent' : COLOR_SIGNO[t], 'user-select': 'none' }}>
        {t === 'ctx' ? ' ' : SIGNO[t]}
      </span>
      <span style={{ color: t === 'ctx' ? undefined : TEXTO[t], 'white-space': 'pre' }}>{l.texto}</span>
    </div>
    <Show when={abierta()}>{(a) => <Popover a={a()} x={p.x!} />}</Show>
    </>
  );
}

export default function PanelDiff(p: {
  ruta: string | null; cambio?: CambioGit; sinSeguimiento: boolean; commit?: string; diff: DiffGit | undefined; cargando: boolean; error?: string;
  anot?: PropsAnotaciones;
}) {
  const lineas = createMemo(() => (p.diff ? parsearDiff(p.diff.diff) : []));
  const lineasRef = lineas;
  // Las anotaciones que caen en líneas que el diff no muestra van en una lista arriba del diff.
  const fuera = createMemo(() => {
    const x = p.anot;
    if (!x) return [];
    const visibles = new Set(lineasRef().filter((l) => l.tipo !== 'del' && l.nuevo !== undefined).map((l) => l.nuevo));
    return x.anotaciones.filter((a) => !visibles.has(a.linea));
  });
  let caja: HTMLDivElement | undefined;
  // La anotación activa se trae a la vista.
  createEffect(() => {
    const id = p.anot?.activa;
    if (!id) return;
    queueMicrotask(() => caja?.querySelector('[data-popover-anotacion]')?.scrollIntoView({ block: 'nearest' }));
  });
  const r = () => partirRuta(p.ruta ?? '');
  const aviso = { font: '12px var(--sans)', color: 'var(--texto-meta)' } as const;
  return (
    <div style={{ flex: '1', 'min-width': '0', display: 'flex', 'flex-direction': 'column' }}>
      <div style={{
        height: '44px', flex: 'none', display: 'flex', 'align-items': 'center', gap: '10px', padding: '0 18px',
        'border-bottom': '1px solid var(--fondo-control)', font: '12.5px var(--mono)',
      }}>
        <Show when={p.ruta}>
          <span style={{ display: 'flex', 'min-width': '0', overflow: 'hidden', 'white-space': 'nowrap' }}>
            <Show when={r().dir}><span style={{ color: 'var(--texto-meta)', 'margin-right': '-10px' }}>{r().dir}</span></Show>
            <span style={{ color: 'var(--texto)', 'margin-left': r().dir ? '10px' : '0' }}>{r().nombre}</span>
          </span>
          <Show when={p.cambio && textoDiff(p.cambio)}><span style={{ color: 'var(--texto-meta)', 'font-size': '11px' }}>{textoDiff(p.cambio)}</span></Show>
          <Show when={p.sinSeguimiento}><span style={{ color: 'var(--ok)', 'font-size': '11px' }}>sin seguimiento</span></Show>
          <Show when={p.commit}><span title={p.commit} style={{ color: 'var(--otro)', 'font-size': '11px' }}>en {p.commit!.slice(0, 7)}</span></Show>
          <Show when={p.cambio?.origen}><span title={p.cambio!.origen} style={{ color: 'var(--texto-meta)', 'font-size': '11px' }}>← {p.cambio!.origen}</span></Show>
        </Show>
        <span style={{ flex: '1' }} />
        <Show when={p.ruta && p.anot}>
          <button type="button" class="g-enlace" onClick={() => p.anot!.abrirArchivo()} style={{ ...aviso, background: 'none', border: 'none', cursor: 'pointer', color: 'var(--enlace)' }}>Abrir en Archivos</button>
        </Show>
      </div>
      <Show when={p.ruta && p.anot && p.anot.n > 0}>
        <div data-recorrido style={{
          height: '34px', flex: 'none', display: 'flex', 'align-items': 'center', gap: '8px', padding: '0 12px 0 18px',
          'border-bottom': '1px solid var(--fondo-control)', font: 'var(--t-2)', color: 'var(--texto-meta)',
        }}>
          <span class="t-meta">Recorrido</span>
          <span data-recorrido-k style={{ font: 'var(--m-meta)', color: 'var(--texto-2)' }}>{p.anot!.k} de {p.anot!.n}</span>
          <button type="button" class="b-chip" data-anterior onClick={() => p.anot!.anterior()} title="Parada anterior · ⌥↑">‹ <kbd class="b-boton__atajo">⌥↑</kbd></button>
          <button type="button" class="b-chip" data-siguiente onClick={() => p.anot!.siguiente()} title="Parada siguiente · ⌥↓">› <kbd class="b-boton__atajo">⌥↓</kbd></button>
          <span style={{ flex: '1' }} />
          <button type="button" class="b-chip" data-marcar-visto aria-pressed={p.anot!.visto} onClick={() => p.anot!.marcarVisto()}>
            {p.anot!.visto ? '✓ Visto' : 'Marcar visto'} <kbd class="b-boton__atajo">v</kbd>
          </button>
        </div>
      </Show>
      <Switch>
        <Match when={!p.ruta}><Vacio>Nada seleccionado</Vacio></Match>
        <Match when={p.error}><Vacio>{p.error}</Vacio></Match>
        <Match when={!p.diff}><Vacio>{p.cargando ? 'cargando…' : ''}</Vacio></Match>
        <Match when={!lineas().length}><Vacio>sin diferencias</Vacio></Match>
        <Match when={true}>
          <div ref={caja} style={{ flex: '1', 'min-height': '0', overflow: 'auto', padding: '8px 0 20px' }}>
            <Show when={fuera().length}>
              <div data-anotaciones-fuera style={{ margin: '4px 18px 8px', display: 'flex', 'flex-direction': 'column', gap: '4px', font: 'var(--t-2)' }}>
                <For each={fuera()}>{(a) => (
                  <>
                    <button type="button" onClick={() => p.anot!.onActivar(p.anot!.activa === a.id ? null : a.id)} style={{
                      display: 'flex', gap: '8px', 'align-items': 'center', background: 'none', border: 'none', padding: '2px 0', cursor: 'pointer', color: 'var(--texto-2)', 'text-align': 'left',
                    }}>
                      <span style={{ width: '8px', height: '8px', 'border-radius': '50%', background: a.tipo === 'decision' ? 'var(--atencion)' : 'var(--trabajando)', flex: 'none' }} />
                      <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>línea {a.linea}</span>
                      <span style={{ overflow: 'hidden', 'text-overflow': 'ellipsis', 'white-space': 'nowrap' }}>{a.texto}</span>
                    </button>
                    <Show when={p.anot!.activa === a.id}><Popover a={a} x={p.anot!} /></Show>
                  </>
                )}</For>
              </div>
            </Show>
            <div style={{ font: '12.5px/1.65 var(--mono)', color: 'var(--texto-2)' }}>
              <For each={lineas().slice(0, MAX_LINEAS)}>{(l) => <Linea l={l} x={p.anot} />}</For>
              <Show when={lineas().length > MAX_LINEAS || p.diff!.truncado}>
                <div style={{ padding: '10px 18px 0 112px', color: 'var(--texto-meta)', 'font-size': '11px' }}>diff recortado: es demasiado grande para mostrarlo entero</div>
              </Show>
            </div>
          </div>
        </Match>
      </Switch>
    </div>
  );
}
