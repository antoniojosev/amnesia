// Estado (columna) de una tarjeta: un solo componente para tablero, inspector, paleta y Nueva tarjeta
// (Q-01). Píldora con punto del color del rol; menú con todas las columnas (la actual con ✓, rol en
// mono a la derecha), separador y «Archivar…». Cambiar estado = mover la tarjeta (queda en bitácora).
import { Show, createSignal } from 'solid-js';
import type { Columna } from '../../lib/tipos';
import Menu, { type ItemMenu } from './Menu';

/** Color del punto según el rol de la columna: in-progress azul · review violeta · done/qa/prod verde · sin rol gris.
 *  Acepta también los valores viejos en español (tableros sin migrar). */
export function colorRol(rol?: string): string {
  switch ((rol ?? '').toLowerCase()) {
    case 'in-progress': case 'en-curso': case 'en_curso': case 'trabajo': case 'curso': return 'var(--trabajando)';
    case 'review': case 'revision': case 'revisión': return 'var(--otro)';
    case 'done': case 'hecho': case 'qa': case 'prod': return 'var(--ok)';
    default: return 'var(--texto-apagado)';
  }
}

export interface PropsEstado {
  columnas: Columna[];
  actual: string;
  onCambiar?: (columna: Columna) => void;
  onArchivar?: () => void;
  /** Sin permiso de mover: se ve igual pero no abre menú. */
  soloLectura?: boolean;
  pequeno?: boolean;
  /** Abierto desde fuera (p. ej. «Mover…» de la paleta); sin él, el componente lleva su propio estado. */
  abierto?: boolean;
  onAbierto?: (v: boolean) => void;
}

export default function Estado(p: PropsEstado) {
  let boton!: HTMLButtonElement;
  const [propio, setPropio] = createSignal(false);
  const abierto = () => p.abierto ?? propio();
  const setAbierto = (v: boolean) => { setPropio(v); p.onAbierto?.(v); };
  const col = () => p.columnas.find((c) => c.id === p.actual);
  const conRoles = () => p.columnas.some((c) => c.rol);
  const items = (): ItemMenu[] => {
    const out: ItemMenu[] = p.columnas.map((c) => ({
      texto: c.nombre, activo: c.id === p.actual, derecha: c.rol || undefined,
      onClick: () => { if (c.id !== p.actual) p.onCambiar?.(c); },
    }));
    if (p.onArchivar) out.push({ texto: 'Archivar…', separadorAntes: true, onClick: p.onArchivar });
    return out;
  };
  return (
    <>
      <button
        ref={boton} type="button" class={`b-estado${p.soloLectura ? ' b-estado--solo-lectura' : ''}`}
        aria-haspopup={p.soloLectura ? undefined : 'menu'} aria-expanded={abierto() ? 'true' : 'false'}
        title={col() ? `Estado: ${col()!.nombre}${col()!.rol ? ` · rol ${col()!.rol}` : ''}` : 'Estado'}
        onClick={(e) => { e.stopPropagation(); if (!p.soloLectura) setAbierto(!abierto()); }}
        style={p.pequeno ? { height: '20px', 'font-size': '11.5px', padding: '0 6px' } : undefined}
      >
        <Show when={conRoles()}><span class="b-estado__punto" style={{ background: colorRol(col()?.rol) }} /></Show>
        <span>{col()?.nombre ?? p.actual}</span>
        <Show when={!p.soloLectura}><span class="b-estado__flecha">▾</span></Show>
      </button>
      <Show when={abierto()}>
        <Menu ancla={boton} items={items()} onCerrar={() => setAbierto(false)} minAncho={200} />
      </Show>
    </>
  );
}
