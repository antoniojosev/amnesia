// Popover anclado con contenido libre (secciones, filas con acciones): el mismo marco que Menú
// (fondo tarjeta, borde fuerte, radio 10, sombra) para lo que no es una lista plana.
// Cierra con Esc o clic fuera; al cerrarse devuelve el foco a donde estaba (D-08).
import { createSignal, onCleanup, onMount, type JSX } from 'solid-js';
import { Portal } from 'solid-js/web';

export interface PropsFlotante {
  ancla: HTMLElement;
  onCerrar: () => void;
  children: JSX.Element;
  alinear?: 'izquierda' | 'derecha';
  ancho?: number;
  'data-flotante'?: string;
}

export default function Flotante(p: PropsFlotante) {
  let el!: HTMLDivElement;
  const previo = document.activeElement as HTMLElement | null;
  // El ancla se lee una vez: quien la pasa suele ponerla a undefined al cerrar, antes del cleanup.
  const ancla = p.ancla;
  const [pos, setPos] = createSignal({ top: 0, left: 0 });
  const colocar = () => {
    const r = ancla.getBoundingClientRect();
    const ancho = el?.offsetWidth ?? p.ancho ?? 240;
    const alto = el?.offsetHeight ?? 0;
    let left = p.alinear === 'derecha' ? r.right - ancho : r.left;
    left = Math.max(8, Math.min(left, window.innerWidth - ancho - 8));
    let top = r.bottom + 4;
    if (top + alto > window.innerHeight - 8) top = Math.max(8, r.top - alto - 4);
    setPos({ top, left });
  };
  onMount(() => {
    colocar();
    const cuadro = requestAnimationFrame(colocar);
    const fuera = (e: MouseEvent) => { if (!el.contains(e.target as Node) && !ancla.contains(e.target as Node)) p.onCerrar(); };
    const teclas = (e: KeyboardEvent) => { if (e.key === 'Escape') { e.stopPropagation(); p.onCerrar(); } };
    document.addEventListener('mousedown', fuera, true);
    window.addEventListener('keydown', teclas, true);
    window.addEventListener('resize', colocar);
    el.focus({ preventScroll: true });
    onCleanup(() => {
      cancelAnimationFrame(cuadro);
      document.removeEventListener('mousedown', fuera, true);
      window.removeEventListener('keydown', teclas, true);
      window.removeEventListener('resize', colocar);
      if (previo && previo.isConnected) previo.focus({ preventScroll: true });
    });
  });
  return (
    <Portal>
      <div ref={el} class="b-menu" tabIndex={-1} data-flotante={p['data-flotante']} style={{
        top: `${pos().top}px`, left: `${pos().left}px`, width: p.ancho ? `${p.ancho}px` : undefined, outline: 'none',
      }}>{p.children}</div>
    </Portal>
  );
}
