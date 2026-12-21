// Casilla de spec: 16 px. hecha (verde ✓, texto tachado + autor·hora) · pendiente (borde apagado) ·
// cambiada («?» ámbar: cambió en vN y nadie la miró).
import { Show, type JSX } from 'solid-js';

export type EstadoCasilla = 'pendiente' | 'hecha' | 'cambiada';

export default function Casilla(p: {
  texto: string | JSX.Element; estado?: EstadoCasilla;
  /** «agente · lun 11:20» o «cambiada en v3». */
  meta?: string;
  onClick?: () => void; soloLectura?: boolean; title?: string;
}) {
  const estado = () => p.estado ?? 'pendiente';
  const glifo = () => (estado() === 'hecha' ? '✓' : estado() === 'cambiada' ? '?' : '');
  return (
    <div
      class={`b-casilla b-casilla--${estado()}${p.soloLectura ? ' b-casilla--solo-lectura' : ''}`}
      role="checkbox" aria-checked={estado() === 'hecha' ? 'true' : 'false'} tabIndex={p.soloLectura ? -1 : 0}
      title={p.title}
      onClick={() => { if (!p.soloLectura) p.onClick?.(); }}
      onKeyDown={(e) => { if (!p.soloLectura && (e.key === ' ' || e.key === 'Enter')) { e.preventDefault(); p.onClick?.(); } }}
    >
      <span class="b-casilla__caja" aria-hidden="true">{glifo()}</span>
      <span class="b-casilla__cuerpo">
        <span class="b-casilla__texto">{p.texto}</span>
        <Show when={p.meta}><span class="b-casilla__meta">{p.meta}</span></Show>
      </span>
    </div>
  );
}
