// Propiedades del Inspector como filas estilo Linear (R10 opción 3): icono + nombre + valor clicable.
// Las comparten el Inspector de la tarjeta y el del hilo. Vacías: «+ añadir» si hay acción, «—» si no (H34).
import { Show, splitProps, type JSX } from 'solid-js';

/** Fila de propiedad (R10 · 3): icono, nombre y valor (un chip clicable o un vacío). */
export function FilaProp(p: { icono: string; nombre: string; dato?: string; children: JSX.Element; accion?: JSX.Element; title?: string }) {
  return (
    <div class="i-fila" data-prop={p.dato} title={p.title}>
      <span class="i-fila__icono" aria-hidden="true">{p.icono}</span>
      <span class="i-fila__nombre">{p.nombre}</span>
      <span class="i-fila__valor">{p.children}<Show when={p.accion}>{p.accion}</Show></span>
    </div>
  );
}

/** Valor clicable de una fila: abre lo que describe. Sin onClick es texto. */
export function ChipProp(props: { children: JSX.Element; onClick?: () => void; vacio?: boolean; on?: boolean; title?: string; etiqueta?: string } & { [k: `data-${string}`]: unknown }) {
  const [p, resto] = splitProps(props, ['children', 'onClick', 'vacio', 'on', 'title', 'etiqueta']);
  return (
    <Show when={p.onClick} fallback={<span class="i-chip i-chip--texto" classList={{ 'i-chip--vacio': !!p.vacio }} title={p.title} {...resto}>{p.children}</span>}>
      <button type="button" class="i-chip" classList={{ 'i-chip--vacio': !!p.vacio, 'i-chip--on': !!p.on }} title={p.title} aria-label={p.etiqueta}
        onClick={() => p.onClick!()} {...resto}>{p.children}</button>
    </Show>
  );
}

