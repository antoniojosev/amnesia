// Miniaturas de las imágenes pegadas en un texto (lib/adjuntos.ts): su estado mientras suben y se transcriben,
// y el motivo con «Reintentar» si la transcripción falló. La imagen ya está en el texto como ![captura N](…).
import { For, Show } from 'solid-js';
import type { AdjuntoPegado } from '../lib/adjuntos';
import { Boton } from './base';

const TEXTO: Record<AdjuntoPegado['estado'], string> = {
  subiendo: 'subiendo…', transcribiendo: 'transcribiendo…', listo: 'transcrita', error: 'error',
};

export default function AdjuntosPegados(p: { adjuntos: AdjuntoPegado[]; onReintentar: (n: number) => void }) {
  return (
    <Show when={p.adjuntos.length}>
      <div class="h-adjuntos" data-adjuntos-pegados>
        <For each={p.adjuntos}>{(a) => (
          <div class="h-adjunto" data-adjunto={a.n} data-estado={a.estado} title={a.error}>
            <Show when={a.url}><img class="h-adjunto__img" src={a.url} alt={`captura ${a.n}`} /></Show>
            <span class="h-adjunto__txt">
              <span>captura {a.n}</span>
              <span class="h-adjunto__estado" classList={{ 'h-adjunto__estado--error': a.estado === 'error' }}>{TEXTO[a.estado]}</span>
            </span>
            <Show when={a.estado === 'error' && a.adjunto}>
              <Boton variante="enlace" data-reintentar-transcripcion onClick={() => p.onReintentar(a.n)}>Reintentar</Boton>
            </Show>
          </div>
        )}</For>
      </div>
    </Show>
  );
}
