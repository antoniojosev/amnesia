// Ventana dentro de la app (T02): flotante (se arrastra por la barra de título y se redimensiona por la
// esquina, sin salirse de la ventana del navegador), maximizada (ocupa su contenedor: el centro sin el
// Riel) o acoplada abajo (el panel de antes, con el alto arrastrable desde el borde de arriba).
// La barra de título la pone quien la usa; aquí solo el marco, el arrastre y el redimensionado.
import { Show, createSignal, type JSX } from 'solid-js';
import type { CajaVentana, DisposicionTerminal } from '../lib/ui';

export interface PropsVentana {
  modo: DisposicionTerminal;
  caja: CajaVentana;
  /** Nueva caja mientras se arrastra (`fin` = soltó: se guarda). */
  onCaja: (c: CajaVentana, fin: boolean) => void;
  /** Alto en modo acoplada y su cambio (arrastrando el borde de arriba). */
  alto: number;
  onAlto: (n: number, fin: boolean) => void;
  /** Doble clic en el borde de arriba (acoplada): alto por defecto. */
  onAltoDefecto?: () => void;
  /** Doble clic en la barra de título: maximizar o restaurar. */
  onDobleClicBarra?: () => void;
  barra: JSX.Element;
  children: JSX.Element;
  etiqueta: string;
}

/** Lo que no arrastra la ventana aunque esté en la barra: botones, pestañas, menús. */
const NO_ARRASTRA = 'button, [role="button"], a, input, [data-no-arrastre]';

export default function Ventana(p: PropsVentana) {
  const [arrastre, setArrastre] = createSignal<'' | 'mover' | 'esquina' | 'alto'>('');

  function seguir(e: PointerEvent, tipo: 'mover' | 'esquina' | 'alto') {
    if (e.button !== 0) return;
    e.preventDefault();
    const x0 = e.clientX, y0 = e.clientY, c0 = { ...p.caja }, alto0 = p.alto;
    let ultima = c0, altoFin = alto0;
    setArrastre(tipo);
    const mover = (m: PointerEvent) => {
      const dx = m.clientX - x0, dy = m.clientY - y0;
      if (tipo === 'alto') { altoFin = alto0 - dy; p.onAlto(altoFin, false); return; }
      ultima = tipo === 'mover' ? { ...c0, x: c0.x + dx, y: c0.y + dy } : { ...c0, w: c0.w + dx, h: c0.h + dy };
      p.onCaja(ultima, false);
    };
    const soltar = () => {
      window.removeEventListener('pointermove', mover);
      window.removeEventListener('pointerup', soltar);
      setArrastre('');
      if (tipo === 'alto') p.onAlto(altoFin, true); else p.onCaja(ultima, true);
    };
    window.addEventListener('pointermove', mover);
    window.addEventListener('pointerup', soltar);
  }

  const estilo = (): JSX.CSSProperties => {
    if (p.modo === 'abierta') return { position: 'fixed', left: `${p.caja.x}px`, top: `${p.caja.y}px`, width: `${p.caja.w}px`, height: `${p.caja.h}px` };
    if (p.modo === 'maximizada') return { position: 'absolute', inset: '0' };
    return { position: 'absolute', left: '0', right: '0', bottom: '0', height: `${p.alto}px` };
  };
  const cursor = () => ({ mover: 'grabbing', esquina: 'nwse-resize', alto: 'ns-resize', '': 'auto' })[arrastre()];

  return (
    <section class="tg-ventana" classList={{ [`tg-ventana--${p.modo}`]: true }} style={estilo()} role="region" aria-label={p.etiqueta}
      data-terminal-general data-modo={p.modo}>
      <Show when={p.modo === 'acoplada'}>
        <div class="tg-borde-alto" classList={{ 'tg-borde-alto--activo': arrastre() === 'alto' }} onPointerDown={(e) => seguir(e, 'alto')}
          onDblClick={() => p.onAltoDefecto?.()} title="Arrastra para cambiar el alto · doble clic: alto por defecto" />
      </Show>
      <div class="tg-barra" classList={{ 'tg-barra--movible': p.modo === 'abierta' }}
        onPointerDown={(e) => { if (p.modo === 'abierta' && !(e.target as HTMLElement).closest(NO_ARRASTRA)) seguir(e, 'mover'); }}
        onDblClick={(e) => { if (!(e.target as HTMLElement).closest(NO_ARRASTRA)) p.onDobleClicBarra?.(); }}>
        {p.barra}
      </div>
      {p.children}
      <Show when={p.modo === 'abierta'}>
        <div class="tg-esquina" onPointerDown={(e) => seguir(e, 'esquina')} title="Arrastra para cambiar el tamaño" aria-hidden="true" />
      </Show>
      <Show when={arrastre()}>
        {/* Cubre la página mientras se arrastra: el xterm y los iframes no se tragan el puntero. */}
        <div class="tg-cubre" style={{ cursor: cursor() }} />
      </Show>
    </section>
  );
}
