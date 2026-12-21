// Insignia del workspace (R05 · H19): una sola en toda la app. 16 px de alto, radio 4, mono 600 11 px,
// color del workspace sobre su propio color al 18 %. Se usa en Lateral, Inicio, Paleta, Sesiones…
import type { JSX } from 'solid-js';

export default function BadgeWs(p: { clave: string; color: string; title?: string; style?: JSX.CSSProperties }) {
  return (
    <span class="b-badge-ws" data-badge-ws={p.clave} title={p.title} style={{
      color: p.color, background: `color-mix(in srgb, ${p.color} 18%, transparent)`, ...p.style,
    }}>{p.clave}</span>
  );
}
