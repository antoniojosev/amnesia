// «Mandar a…»: lleva la salida recortada y sin secretos de una terminal a otra sesión viva de su mismo
// workspace. El daemon es quien dice a quiénes se puede mandar (GET …/destinos) y quien la deja en el canal
// de esa sesión (POST …/mandar): le llega con su siguiente mensaje, no se escribe en su terminal. Un solo
// componente para todos los sitios: la pestaña de cada terminal (icono) y el comando fallido de la Mesa y de
// la tarjeta flotante (texto).
import { For, Show, createEffect, createSignal, onCleanup } from 'solid-js';
import { Portal } from 'solid-js/web';
import { api, ErrorAPI } from '../lib/api';
import type { DestinoMandar } from '../lib/tipos';

const ESTADOS: Record<string, string> = {
  trabajando: 'trabajando', preparando: 'preparando', 'te-necesita': 'te necesita', idle: 'quieta',
};

/** «claude · ACME-142» (o la terminal, si no cuelga de una tarjeta). */
export const etiquetaDestino = (d: DestinoMandar) => `${d.agente} · ${d.tarjeta || d.terminal || d.id}`;
const detalleDestino = (d: DestinoMandar) => (d.manual ? 'abierto a mano' : (d.estado && ESTADOS[d.estado]) || d.estado || '');

const ANCHO = 300;
const ALTO_ESTIMADO = 230;

export default function MandarA(p: {
  host: string;
  terminal: string;
  /** Cuánta salida: lo que entiende GET …/salida (por omisión el último comando; la Mesa pide el que falló). */
  cuanto?: string;
  variante: 'icono' | 'texto';
}) {
  const [abierto, setAbierto] = createSignal(false);
  const [cargando, setCargando] = createSignal(false);
  const [destinos, setDestinos] = createSignal<DestinoMandar[]>([]);
  const [error, setError] = createSignal('');
  const [enviando, setEnviando] = createSignal('');
  const [hecho, setHecho] = createSignal<DestinoMandar | null>(null);
  const [pos, setPos] = createSignal<{ left: number; top?: number; bottom?: number }>({ left: 0, top: 0 });
  let boton: HTMLButtonElement | undefined;
  let caja: HTMLDivElement | undefined;

  // Un daemon anterior no tiene la ruta: su 404 no trae el JSON del handler (o ni es JSON). Se dice claro en
  // vez de enseñar un «Not Found» o un error de sintaxis.
  const msg = (e: unknown) => {
    if (e instanceof SyntaxError || (e instanceof ErrorAPI && e.sinRuta)) {
      return 'Este daemon es de una versión anterior y no sabe mandar la salida.';
    }
    return e instanceof Error ? e.message : String(e);
  };

  async function cargar() {
    setCargando(true);
    setError('');
    setDestinos([]);
    try {
      setDestinos(await api.destinosMandar(p.host, p.terminal));
    } catch (e) {
      setError(msg(e));
    } finally {
      setCargando(false);
    }
  }

  function colocar() {
    if (!boton) return;
    const r = boton.getBoundingClientRect();
    const left = Math.max(8, Math.min(r.left, window.innerWidth - ANCHO - 8));
    // Si abajo no cabe, se abre hacia arriba (la Terminal general está pegada al borde inferior).
    if (r.bottom + 6 + ALTO_ESTIMADO > window.innerHeight && r.top > ALTO_ESTIMADO) setPos({ left, bottom: window.innerHeight - r.top + 6 });
    else setPos({ left, top: r.bottom + 6 });
  }

  function alternar(e: MouseEvent) {
    e.stopPropagation();
    if (abierto()) { setAbierto(false); return; }
    setHecho(null);
    setEnviando('');
    colocar();
    setAbierto(true);
    void cargar();
  }

  async function mandar(d: DestinoMandar) {
    if (enviando()) return;
    setEnviando(d.id);
    setError('');
    try {
      await api.mandarTerminal(p.host, p.terminal, { destino: d.id, ...(p.cuanto ? { cuanto: p.cuanto } : {}) });
      setHecho(d);
    } catch (e) {
      setError(msg(e));
    } finally {
      setEnviando('');
    }
  }

  // Se cierra con un clic fuera o con Escape; el foco vuelve al botón. En fase de captura, como Menu: la
  // terminal puede tomar el foco después del clic (cuando cargan sus fuentes) y xterm frena la propagación
  // de las teclas que manda a la shell, así que en burbuja Escape no llegaría. Tampoco debe llegar a la shell.
  createEffect(() => {
    if (!abierto()) return;
    const fuera = (e: MouseEvent) => {
      const t = e.target as Node;
      if (!caja?.contains(t) && !boton?.contains(t)) setAbierto(false);
    };
    const tecla = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      e.stopPropagation();
      e.preventDefault();
      setAbierto(false);
      boton?.focus();
    };
    const mover = () => colocar();
    document.addEventListener('mousedown', fuera, true);
    window.addEventListener('keydown', tecla, true);
    window.addEventListener('resize', mover);
    onCleanup(() => {
      document.removeEventListener('mousedown', fuera, true);
      window.removeEventListener('keydown', tecla, true);
      window.removeEventListener('resize', mover);
    });
  });

  const titulo = 'Mandar la salida de esta terminal a otra sesión de tu workspace';
  return (
    <>
      <button type="button" ref={boton} data-mandar={p.terminal} data-variante={p.variante} aria-haspopup="menu" aria-expanded={abierto()}
        title={titulo} aria-label={p.variante === 'icono' ? titulo : undefined} onClick={alternar}
        class={`b-boton b-boton--pequeno ${p.variante === 'icono' ? 'b-boton--icono ma-icono' : 'b-boton--secundaria'}`}>
        {p.variante === 'icono' ? '↗' : 'Mandar a…'}
      </button>
      <Show when={abierto()}>
        <Portal>
          {/* El Portal reenvía los eventos al padre lógico (la pestaña, la fila): se frenan aquí para que un
              clic en el menú no abra la terminal ni cambie de pestaña. */}
          <div ref={caja} role="menu" aria-label="Mandar la salida a…" data-mandar-menu={p.terminal} onClick={(e) => e.stopPropagation()} class="b-menu ma-menu"
            style={{
              left: `${pos().left}px`, top: pos().top !== undefined ? `${pos().top}px` : undefined,
              bottom: pos().bottom !== undefined ? `${pos().bottom}px` : undefined, width: `${ANCHO}px`,
            }}>
            <Show when={hecho()} fallback={
              <>
                <div class="b-menu__titulo t-meta">Mandar la salida a…</div>
                <Show when={cargando()}>
                  <div class="ma-nota">cargando…</div>
                </Show>
                <Show when={error()}>
                  <div role="alert" data-mandar-error class="ma-nota ma-nota--error">{error()}</div>
                </Show>
                <Show when={!cargando() && !error() && destinos().length === 0}>
                  <div data-mandar-vacio class="ma-nota">
                    No hay otra sesión viva en este workspace. Abre una con «Trabajar» o lanza un agente en otra terminal.
                  </div>
                </Show>
                <For each={destinos()}>{(d) => (
                  <button type="button" role="menuitem" class="b-menu__item" data-destino={d.id} disabled={!!enviando()} onClick={() => void mandar(d)}
                    classList={{ 'ma-apagado': !!enviando() && enviando() !== d.id }}>
                    <span class="b-menu__texto">{etiquetaDestino(d)}</span>
                    <span class="b-menu__derecha ma-detalle">{enviando() === d.id ? 'mandando…' : detalleDestino(d)}</span>
                  </button>
                )}</For>
              </>
            }>{(d) => (
              <div data-mandado class="ma-hecho">
                <span role="status">Mandado a <b>{etiquetaDestino(d())}</b>. Le llegará con su siguiente mensaje.</span>
                <button type="button" data-mandar-cerrar class="b-boton b-boton--pequeno b-boton--secundaria ma-listo" onClick={() => { setAbierto(false); boton?.focus(); }}>Listo</button>
              </div>
            )}</Show>
          </div>
        </Portal>
      </Show>
    </>
  );
}
