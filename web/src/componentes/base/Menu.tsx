// Menú / popover anclado a un elemento: fondo tarjeta, borde fuerte, radio 10, filas 28, sombra.
// Cierra con Esc, clic fuera o al elegir. Navegable con ↑↓ y ↵. Se monta en un Portal con posición fija.
import { For, Show, createEffect, createSignal, onCleanup, onMount, type JSX } from 'solid-js';
import { Portal } from 'solid-js/web';

export interface ItemMenu {
  texto: string;
  onClick?: () => void;
  /** Texto en mono a la derecha (atajo, rol de la columna…). */
  derecha?: string;
  /** ✓ a la izquierda. */
  activo?: boolean;
  destructivo?: boolean;
  deshabilitado?: boolean;
  /** Pinta una línea antes de este item. */
  separadorAntes?: boolean;
  icono?: JSX.Element;
}

export interface PropsMenu {
  ancla: HTMLElement;
  items: ItemMenu[];
  onCerrar: () => void;
  titulo?: string;
  alinear?: 'izquierda' | 'derecha';
  minAncho?: number;
}

export default function Menu(p: PropsMenu) {
  let el!: HTMLDivElement;
  const [pos, setPos] = createSignal<{ top: number; left: number }>({ top: 0, left: 0 });
  const [foco, setFoco] = createSignal(-1);
  const habilitados = () => p.items.map((it, i) => (it.deshabilitado ? -1 : i)).filter((i) => i >= 0);

  const colocar = () => {
    const r = p.ancla.getBoundingClientRect();
    const ancho = el?.offsetWidth ?? p.minAncho ?? 180;
    const alto = el?.offsetHeight ?? 0;
    let left = p.alinear === 'derecha' ? r.right - ancho : r.left;
    left = Math.max(8, Math.min(left, window.innerWidth - ancho - 8));
    let top = r.bottom + 4;
    if (top + alto > window.innerHeight - 8) top = Math.max(8, r.top - alto - 4);
    setPos({ top, left });
  };

  onMount(() => {
    colocar();
    requestAnimationFrame(colocar);
    const fuera = (e: MouseEvent) => { if (!el.contains(e.target as Node) && !p.ancla.contains(e.target as Node)) p.onCerrar(); };
    const teclas = (e: KeyboardEvent) => {
      if (e.key === 'Escape') { e.stopPropagation(); p.onCerrar(); return; }
      const h = habilitados();
      if (!h.length) return;
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault();
        const i = h.indexOf(foco());
        const sig = e.key === 'ArrowDown' ? h[(i + 1) % h.length] : h[(i - 1 + h.length) % h.length];
        setFoco(sig);
      } else if (e.key === 'Enter' && foco() >= 0) {
        e.preventDefault();
        elegir(p.items[foco()]);
      }
    };
    document.addEventListener('mousedown', fuera, true);
    window.addEventListener('keydown', teclas, true);
    window.addEventListener('resize', colocar);
    onCleanup(() => {
      document.removeEventListener('mousedown', fuera, true);
      window.removeEventListener('keydown', teclas, true);
      window.removeEventListener('resize', colocar);
    });
  });
  createEffect(() => { p.items.length; colocar(); });

  const elegir = (it: ItemMenu) => { if (it.deshabilitado) return; it.onClick?.(); p.onCerrar(); };

  return (
    <Portal>
      <div ref={el} class="b-menu" role="menu" style={{ top: `${pos().top}px`, left: `${pos().left}px`, 'min-width': p.minAncho ? `${p.minAncho}px` : undefined }}>
        <Show when={p.titulo}><div class="b-menu__titulo t-meta">{p.titulo}</div></Show>
        <For each={p.items}>
          {(it, i) => (
            <>
              <Show when={it.separadorAntes}><div class="b-menu__separador" role="separator" /></Show>
              <button
                type="button" role="menuitem" class={`b-menu__item${it.destructivo ? ' b-menu__item--destructivo' : ''}`}
                disabled={it.deshabilitado} data-activo={foco() === i() ? 'true' : undefined}
                onMouseEnter={() => setFoco(i())} onClick={() => elegir(it)}
              >
                <Show when={p.items.some((x) => x.activo)}><span class="b-menu__check">{it.activo ? '✓' : ''}</span></Show>
                <Show when={it.icono}>{it.icono}</Show>
                <span class="b-menu__texto">{it.texto}</span>
                <Show when={it.derecha}><span class="b-menu__derecha">{it.derecha}</span></Show>
              </button>
            </>
          )}
        </For>
      </div>
    </Portal>
  );
}
