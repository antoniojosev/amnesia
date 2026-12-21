// Anfitrión de toasts: pinta `avisos.lista` abajo a la derecha. Glifo · texto · acción · ×.
import { For, Show } from 'solid-js';
import { avisos } from '../../lib/avisos';
import Boton from './Boton';

export default function Toasts() {
  return (
    <div class="b-toasts" aria-live="polite">
      <For each={avisos.lista}>
        {(t) => (
          <div class={`b-toast${t.nivel === 'interrumpe' ? ' b-toast--atencion' : ''}`} role="status" data-toast={t.clave}>
            <Show when={t.glifo}><span class="b-toast__glifo" style={{ color: t.nivel === 'interrumpe' ? 'var(--atencion)' : 'var(--texto-meta)' }}>{t.glifo}</span></Show>
            <span class="b-toast__texto" title={t.texto}>{t.texto}</span>
            <Show when={t.accion}>
              <Boton variante={t.nivel === 'interrumpe' ? 'primaria' : 'secundaria'} pequeno onClick={() => { t.accion!.onClick(); avisos.cerrar(t.id); }}>{t.accion!.texto}</Boton>
            </Show>
            <button type="button" class="b-toast__x" aria-label="Cerrar aviso" onClick={() => avisos.cerrar(t.id)}>×</button>
          </div>
        )}
      </For>
    </div>
  );
}
