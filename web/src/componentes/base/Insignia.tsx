// Insignia numérica (S04 · S06): 16 px, píldora, cifra en sans. Siempre con aria-label que dice qué
// cuenta («3 te necesitan»): el lector no lee un número suelto.
export type TonoInsignia = 'neutra' | 'atencion' | 'primario' | 'error';

export default function Insignia(p: { n: number; etiqueta: string; tono?: TonoInsignia; 'data-insignia'?: string }) {
  return (
    <span class={`b-insignia${p.tono && p.tono !== 'neutra' ? ` b-insignia--${p.tono}` : ''}`} role="img"
      aria-label={p.etiqueta} title={p.etiqueta} data-insignia={p['data-insignia']}>{p.n > 99 ? '99+' : p.n}</span>
  );
}
