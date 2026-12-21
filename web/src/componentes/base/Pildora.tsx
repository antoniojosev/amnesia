// Píldora: insignia de texto corta (checks 2/3, «sin PR», v3…). Radio 4, fondo semántico al 14 %.
import type { JSX } from 'solid-js';

export type TonoPildora = 'neutra' | 'atencion' | 'trabajando' | 'ok' | 'error' | 'primario' | 'otro';

export default function Pildora(p: { tono?: TonoPildora; sans?: boolean; title?: string; children: JSX.Element; style?: JSX.CSSProperties }) {
  const clase = () => ['b-pildora', p.tono && p.tono !== 'neutra' ? `b-pildora--${p.tono}` : '', p.sans ? 'b-pildora--sans' : ''].join(' ').trim();
  return <span class={clase()} title={p.title} style={p.style}>{p.children}</span>;
}
