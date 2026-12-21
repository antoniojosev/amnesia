// Piezas compartidas de las superficies de la tarjeta y del dock.
import type { JSX } from 'solid-js';
import { Show } from 'solid-js';
import { Boton } from '../../componentes/base';
import { COLOR_ATENCION, ETIQUETA_ATENCION, type Atencion } from '../../lib/sensor';

export const MESES = ['ene', 'feb', 'mar', 'abr', 'may', 'jun', 'jul', 'ago', 'sep', 'oct', 'nov', 'dic'];
const dos = (n: number) => String(n).padStart(2, '0');

/** "9 oct 09:58" (o "09 oct 09:40" con ceros). */
export function fechaCorta(iso?: string, ceros = false): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (isNaN(d.getTime()) || d.getFullYear() < 1971) return ''; // fecha cero de Go (0001-01-01)
  return `${ceros ? dos(d.getDate()) : d.getDate()} ${MESES[d.getMonth()]} ${dos(d.getHours())}:${dos(d.getMinutes())}`;
}
export const hora = (iso: string) => {
  const d = new Date(iso);
  return `${dos(d.getHours())}:${dos(d.getMinutes())}`;
};

/** Marco de panel de las superficies (margen 0 20 20, fondo var(--fondo-hondo), radio 10). */
export const PANEL: JSX.CSSProperties = {
  flex: '1', 'min-height': '0', margin: '0 12px 12px', background: 'var(--fondo-hondo)', 'border-radius': '10px',
  border: '1px solid var(--fondo-control)', overflow: 'hidden',
};

/**
 * Vacío de superficie, una sola variante (anexo E): --texto-meta a 13 px. Vacío de bloque = frase con
 * mayúscula y punto (`children`), una línea más si hace falta (`sub`, mismo estilo) y como mucho una acción.
 */
export function Vacio(p: { children: JSX.Element; sub?: JSX.Element; accion?: JSX.Element }) {
  return (
    <div class="vacio-sup" data-vacio>
      <span>{p.children}</span>
      <Show when={p.sub}><span>{p.sub}</span></Show>
      <Show when={p.accion}><span class="vacio-sup__accion">{p.accion}</span></Show>
    </div>
  );
}

/**
 * Pestaña de barra de pestañas (7px 7px 0 0), con × siempre visible si se puede cerrar. En las de
 * terminal (P5) el estado lo lee el glifo que trae `children`; el tinte ámbar entero solo aparece
 * con «te necesita» (ámbar es el único color de atención). `titulo` explica el glifo.
 */
export function Pestana(p: {
  activa: boolean; onClick: () => void; children: JSX.Element; cerrar?: () => void; mono?: boolean; atencion?: Atencion;
  /** Acciones de la pestaña (p. ej. «Mandar a…»), antes de la ×; deben frenar su propio clic. */
  acciones?: JSX.Element;
  titulo?: string;
  /** Nombre para el «×» (lector de pantalla y tooltip). */
  nombre?: string;
  /** Píldora de 26 px (terminal de la tarjeta, prototipo v2) en vez de la pestaña con esquinas de arriba. */
  pildora?: boolean;
}) {
  const necesita = () => p.atencion === 'necesita';
  if (p.pildora) return (
    <div onClick={p.onClick} data-atencion={p.atencion || undefined} data-pestana-activa={p.activa ? '' : undefined}
      title={p.titulo ?? (p.atencion ? ETIQUETA_ATENCION[p.atencion] : undefined)} class="tj-pestana"
      classList={{ 'tj-pestana--on': p.activa && !necesita(), 'tj-pestana--atencion': necesita() }}
      style={{ padding: p.cerrar ? '0 3px 0 10px' : '0 10px' }}>
      {p.children}
      {p.acciones}
      <Show when={p.cerrar}>
        <span class="tj-pestana__x" role="button" aria-label={`Cerrar ${p.nombre ?? ''}`.trim()} title={`Cerrar${p.nombre ? ` «${p.nombre}»` : ''}`}
          onMouseDown={(e) => e.preventDefault()} onClick={(e) => { e.stopPropagation(); p.cerrar!(); }}>×</span>
      </Show>
    </div>
  );
  return (
    <div onClick={p.onClick} data-atencion={p.atencion || undefined} data-pestana-activa={p.activa ? '' : undefined}
      title={p.titulo ?? (p.atencion ? ETIQUETA_ATENCION[p.atencion] : undefined)} style={{
      display: 'flex', 'align-items': 'center', gap: '8px', padding: '0 12px', 'border-radius': '7px 7px 0 0',
      background: necesita() ? 'var(--atencion-fondo)' : p.activa ? 'var(--fondo-hondo)' : 'transparent',
      color: necesita() ? 'var(--atencion-texto)' : p.activa ? 'var(--texto)' : 'var(--texto-meta)',
      'box-shadow': necesita() ? `inset 0 2px 0 ${COLOR_ATENCION.necesita}` : undefined,
      font: 'var(--t-2)', cursor: 'pointer', 'white-space': 'nowrap',
    }}>
      {p.children}
      {p.acciones}
      <Show when={p.cerrar}>
        {/* mousedown sin foco: pulsar «×» no se lo quita a la terminal (D-08). */}
        <span class="h-x" role="button" aria-label={`Cerrar ${p.nombre ?? ''}`.trim()} title={`Cerrar${p.nombre ? ` «${p.nombre}»` : ''}`}
          onMouseDown={(e) => e.preventDefault()} onClick={(e) => { e.stopPropagation(); p.cerrar!(); }}
          style={{ 'font-size': '12px', color: 'var(--texto-meta)', 'margin-left': '2px', cursor: 'pointer' }}>×</span>
      </Show>
    </div>
  );
}

/** Tarjetita "Sesión terminada…" / "Esta tarjeta no tiene una sesión viva…". */
export function TarjetaAviso(p: { texto: string; boton?: string; onBoton?: () => void; ocupado?: boolean; error?: string }) {
  return (
    <div style={{
      'margin-top': '12px', display: 'flex', 'align-items': 'center', gap: '12px', padding: '10px 14px',
      background: 'var(--fondo-panel)', 'border-radius': 'var(--r-control)', color: 'var(--texto-2)', 'font-family': 'var(--sans)',
      'font-size': '13px', 'white-space': 'normal',
    }}>
      <span style={{ flex: '1' }}>{p.texto}<Show when={p.error}><span style={{ color: 'var(--error)', 'margin-left': '8px', 'font-size': '11px' }}>{p.error}</span></Show></span>
      <Show when={p.boton}>
        <Boton onClick={p.onBoton} disabled={p.ocupado}>{p.boton}</Boton>
      </Show>
    </div>
  );
}

export const FONDO_RAYAS = 'repeating-linear-gradient(135deg,#141416 0 10px,#19191b 10px 20px)';
