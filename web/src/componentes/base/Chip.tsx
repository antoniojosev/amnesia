// Chip de selección (S04 · H28): 24 px, radio 6, aria-pressed. El mismo en todas las hojas para elegir
// columna, tipo, responsable, agente, rama, distro o repo. `mono` para lo que viene de la máquina.
import { Show, splitProps, type JSX } from 'solid-js';

export interface PropsChip extends Omit<JSX.ButtonHTMLAttributes<HTMLButtonElement>, 'children'> {
  activo?: boolean;
  mono?: boolean;
  /** Texto apagado a la derecha («sugerido», «3 tarjetas»). */
  meta?: JSX.Element;
  children: JSX.Element;
}

export default function Chip(props: PropsChip) {
  const [p, resto] = splitProps(props, ['activo', 'mono', 'meta', 'children', 'class']);
  return (
    <button type="button" {...resto} class={`b-chip${p.mono ? ' b-chip--mono' : ''}${p.class ? ` ${p.class}` : ''}`} aria-pressed={p.activo ? 'true' : 'false'}>
      {p.children}
      <Show when={p.meta}><span class="b-chip__meta">{p.meta}</span></Show>
    </button>
  );
}
