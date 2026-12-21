// Hoja modal (P7 anatomía común · S04): 560 normal · 640 ancha · 720 xl, radio 12. Título 15/600 + sub
// mono; campos con etiqueta encima y efecto debajo; pie con «lo que va a pasar» a la izquierda y
// Cancelar + primaria a la derecha (o `sinPie` y el pie lo pone quien la usa). role="dialog" con
// aria-labelledby al título; foco inicial en el primer campo (o en la hoja); Esc cierra; el foco vuelve a
// donde estaba (D-08). Los atributos data-* que se le pasen van al diálogo.
import { Show, createUniqueId, onCleanup, onMount, splitProps, type JSX } from 'solid-js';
import { Portal } from 'solid-js/web';
import Boton from './Boton';

export type AnchoHoja = 'normal' | 'ancha' | 'xl';

export interface PropsHoja {
  titulo: JSX.Element;
  sub?: JSX.Element;
  /** Algo junto al título (p. ej. el conmutador Tarjeta | Hilo de la hoja Nuevo). */
  junto?: JSX.Element;
  children: JSX.Element;
  onCerrar: () => void;
  /** Texto del pie: lo que va a pasar al confirmar. */
  efecto?: JSX.Element;
  /** Botón primario; sin él, la hoja es solo informativa. */
  primaria?: { texto: string; onClick: () => void; cargando?: string | false | null; deshabilitada?: boolean; destructiva?: boolean; atajo?: string };
  /** Otros botones a la izquierda de la primaria. */
  extra?: JSX.Element;
  ancho?: AnchoHoja;
  /** Atajo de `ancho="ancha"` (API anterior). */
  ancha?: boolean;
  /** Sin pie: quien la usa pone sus botones (p. ej. la ventana de permiso, que no se confirma con ⌘↵). */
  sinPie?: boolean;
  textoCancelar?: string;
  /** No cerrar al hacer clic en el velo ni con Esc (p. ej. mientras crea). */
  bloqueada?: boolean;
  /** Clic en el velo cierra (por defecto sí). */
  cerrarConVelo?: boolean;
  /** Al cerrarse, devolver el foco a donde estaba (por defecto sí). */
  devolverFoco?: boolean;
  /** Capa: «permiso» va por encima de todo (z-permiso). */
  capa?: 'hoja' | 'permiso';
  class?: string;
  /** Algo que se pinta fuera de la hoja pero dentro del velo (p. ej. un selector que se abre encima). */
  encima?: JSX.Element;
  'data-hoja'?: string;
}

export default function Hoja(props: PropsHoja) {
  const [p, resto] = splitProps(props, ['titulo', 'sub', 'junto', 'children', 'onCerrar', 'efecto', 'primaria', 'extra', 'ancho', 'ancha',
    'sinPie', 'textoCancelar', 'bloqueada', 'cerrarConVelo', 'devolverFoco', 'capa', 'class', 'encima']);
  let hoja!: HTMLDivElement;
  let velo!: HTMLDivElement;
  const idTitulo = createUniqueId();
  const previo = document.activeElement as HTMLElement | null;
  const ancho = () => p.ancho ?? (p.ancha ? 'ancha' : 'normal');
  onMount(() => {
    const teclas = (e: KeyboardEvent) => {
      // Solo la hoja de más arriba atiende el teclado; un menú o popover abierto encima atiende su Esc.
      const velos = document.querySelectorAll('.b-velo');
      if (velos[velos.length - 1] !== velo || document.querySelector('.b-menu')) return;
      if (e.key === 'Escape' && !p.bloqueada) { e.stopPropagation(); p.onCerrar(); }
      if (e.key === 'Enter' && (e.metaKey || e.ctrlKey) && p.primaria && !p.primaria.deshabilitada && !p.primaria.cargando) { e.preventDefault(); p.primaria.onClick(); }
    };
    window.addEventListener('keydown', teclas, true);
    const primero = hoja.querySelector<HTMLElement>('[autofocus], input:not([type="checkbox"]):not([type="radio"]):not([disabled]), textarea:not([disabled]), select:not([disabled])');
    (primero ?? hoja).focus({ preventScroll: true });
    onCleanup(() => {
      window.removeEventListener('keydown', teclas, true);
      if (p.devolverFoco !== false && previo && previo.isConnected) previo.focus({ preventScroll: true });
    });
  });
  return (
    <Portal>
      <div ref={velo} class={`b-velo${p.capa === 'permiso' ? ' b-velo--permiso' : ''}`} data-velo-hoja
        onMouseDown={(e) => { if (e.target === e.currentTarget && !p.bloqueada && p.cerrarConVelo !== false) p.onCerrar(); }}>
        <div {...resto} ref={hoja} class={`b-hoja${ancho() !== 'normal' ? ` b-hoja--${ancho()}` : ''}${p.class ? ` ${p.class}` : ''}`}
          role="dialog" aria-modal="true" aria-labelledby={idTitulo} tabIndex={-1}>
          <div class="b-hoja__cabecera" classList={{ 'b-hoja__cabecera--fila': !!p.junto }}>
            <h2 class="b-hoja__titulo" id={idTitulo}>{p.titulo}</h2>
            {p.junto}
            <Show when={p.sub}><span class="b-hoja__sub">{p.sub}</span></Show>
          </div>
          <div class="b-hoja__cuerpo">{p.children}</div>
          <Show when={!p.sinPie}>
            <div class="b-hoja__pie">
              <div class="b-hoja__efecto">{p.efecto}</div>
              {p.extra}
              <Boton variante="plana" onClick={p.onCerrar} disabled={p.bloqueada}>{p.textoCancelar ?? (p.primaria ? 'Cancelar' : 'Cerrar')}</Boton>
              <Show when={p.primaria}>
                <Boton
                  variante={p.primaria!.destructiva ? 'destructiva-rellena' : 'primaria'} onClick={p.primaria!.onClick}
                  cargando={p.primaria!.cargando} disabled={p.primaria!.deshabilitada} atajo={p.primaria!.atajo}
                >{p.primaria!.texto}</Boton>
              </Show>
            </div>
          </Show>
        </div>
        {p.encima}
      </div>
    </Portal>
  );
}

/** Campo de hoja: etiqueta encima, control, ayuda / error / aviso debajo. `extra` va a la derecha de la etiqueta. */
export function Campo(p: { etiqueta: JSX.Element; children: JSX.Element; ayuda?: JSX.Element; error?: string; aviso?: JSX.Element; for?: string; extra?: JSX.Element; 'data-campo'?: string }) {
  return (
    <div class="b-campo" data-campo={p['data-campo']}>
      <Show when={p.extra} fallback={<label class="b-campo__etiqueta" for={p.for}>{p.etiqueta}</label>}>
        <div class="b-campo__cabeza"><label class="b-campo__etiqueta" for={p.for}>{p.etiqueta}</label>{p.extra}</div>
      </Show>
      {p.children}
      <Show when={p.error}><span class="b-campo__error" role="alert">{p.error}</span></Show>
      <Show when={!p.error && p.aviso}><span class="b-campo__aviso">{p.aviso}</span></Show>
      <Show when={!p.error && !p.aviso && p.ayuda}><span class="b-campo__ayuda">{p.ayuda}</span></Show>
    </div>
  );
}
