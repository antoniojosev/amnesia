// Botón base v2: 28 px (24 pequeño), radio 7, 12.5/500. Una primaria por contenedor.
// Variantes: primaria · secundaria · plana · destructiva (plana, roja al hover) · destructiva-rellena
// (solo dentro de una confirmación) · mas («···») · icono (cuadrado 28/24, pide aria-label) · enlace
// (acción en línea dentro de un texto: azul, sin caja; S04). Estados: atajo en mono · deshabilitado 55 % ·
// cargando (gerundio, nunca spinner solo) · no disponible (gris con motivo) · foco (anillo azul 2 px).
import { Show, splitProps, type JSX } from 'solid-js';

export type VarianteBoton = 'primaria' | 'secundaria' | 'plana' | 'destructiva' | 'destructiva-rellena' | 'mas' | 'icono' | 'enlace';

export interface PropsBoton extends Omit<JSX.ButtonHTMLAttributes<HTMLButtonElement>, 'children'> {
  variante?: VarianteBoton;
  children?: JSX.Element;
  /** Atajo que se muestra en mono a la derecha («n», «⌘K»). */
  atajo?: string;
  /** Texto en gerundio mientras trabaja («Creando…»): sustituye al contenido y desactiva el botón. */
  cargando?: string | false | null;
  /** Motivo por el que no se puede usar: el botón queda gris y lo dice en el title. */
  noDisponible?: string | false | null;
  pequeno?: boolean;
}

export default function Boton(props: PropsBoton) {
  const [p, resto] = splitProps(props, ['variante', 'children', 'atajo', 'cargando', 'noDisponible', 'pequeno', 'class', 'title', 'onClick', 'disabled']);
  const clase = () => ['b-boton', `b-boton--${p.variante ?? 'secundaria'}`, p.pequeno ? 'b-boton--pequeno' : '', p.class ?? ''].join(' ').trim();
  return (
    <button
      type="button"
      {...resto}
      class={clase()}
      disabled={p.disabled || !!p.cargando}
      data-cargando={p.cargando ? '' : undefined}
      data-no-disponible={p.noDisponible ? '' : undefined}
      aria-disabled={p.noDisponible ? 'true' : undefined}
      title={p.noDisponible || p.title}
      onClick={(e) => { if (p.noDisponible) return; (p.onClick as ((e: MouseEvent) => void) | undefined)?.(e); }}
    >
      <Show when={p.cargando}><span class="b-boton__girando" aria-hidden="true" /></Show>
      <Show when={p.variante === 'mas'} fallback={<span>{p.cargando || p.children}</span>}>···</Show>
      <Show when={p.atajo && !p.cargando}><kbd class="b-boton__atajo">{p.atajo}</kbd></Show>
    </button>
  );
}
