// Fila de Lateral: 30 px, glifo · título · ID meta. Seleccionada con --fondo-hover.
import { Show, type JSX } from 'solid-js';

export default function Fila(p: {
  titulo: string; meta?: string; glifo?: JSX.Element; seleccionada?: boolean; densa?: boolean;
  onClick?: (e: MouseEvent) => void; onDblClick?: (e: MouseEvent) => void; title?: string; derecha?: JSX.Element; style?: JSX.CSSProperties;
}) {
  return (
    <div
      class={`b-fila${p.densa ? ' b-fila--densa' : ''}`} role="option" aria-selected={p.seleccionada ? 'true' : 'false'}
      title={p.title ?? p.titulo} onClick={p.onClick} onDblClick={p.onDblClick} style={p.style}
    >
      <Show when={p.glifo}>{p.glifo}</Show>
      <span class="b-fila__titulo">{p.titulo}</span>
      <Show when={p.derecha}>{p.derecha}</Show>
      <Show when={p.meta}><span class="b-fila__meta">{p.meta}</span></Show>
    </div>
  );
}
