// Hoja «Cerrar … con proceso vivo» (P5): dice qué proceso termina y desde cuándo; nada se cierra sin
// confirmar. Esc o Cancelar la cierran y el foco vuelve a la terminal (D-08, lo hace Hoja).
import { Show, createSignal } from 'solid-js';
import Hoja from './base/Hoja';
import { cancelarCierre, confirmarCierre, pedidoCierre } from '../lib/cierre';
import { hace } from '../lib/datos';

export default function HojaCerrarTerminal() {
  return <Show when={pedidoCierre()} keyed>{(p) => <Contenido p={p} />}</Show>;
}

function Contenido(props: { p: NonNullable<ReturnType<typeof pedidoCierre>> }) {
  const p = () => props.p;
  const [cargando, setCargando] = createSignal(false);
  const [error, setError] = createSignal('');
  async function cerrar() {
    setCargando(true); setError('');
    try { await confirmarCierre(); } catch (e) { setError(e instanceof Error ? e.message : String(e)); } finally { setCargando(false); }
  }
  return (
    <Hoja
      data-hoja="cerrar-terminal"
      titulo={`Cerrar «${p().nombre}»${p().donde ? ` de ${p().donde}` : ''}`}
      onCerrar={cancelarCierre}
      efecto={<Show when={error()} fallback="La terminal desaparece de todas las ventanas.">
        <span class="h-error">{error()}</span>
      </Show>}
      primaria={{ texto: 'Terminar y cerrar', onClick: () => void cerrar(), cargando: cargando() && 'Cerrando', destructiva: true }}
    >
      <p data-proceso style={{ margin: '0', font: 'var(--t-base)', color: 'var(--texto-2)', display: 'flex', gap: '8px', 'align-items': 'baseline' }}>
        <span style={{ color: 'var(--atencion)', font: 'var(--m-meta)' }}>●</span>
        <span>
          Hay un proceso en marcha:{' '}
          <code style={{ font: 'var(--m-base)', color: 'var(--texto)' }}>{p().proceso}</code>
          <Show when={p().desde && hace(p().desde!)}> ({hace(p().desde!)})</Show>. Cerrar la terminal lo termina.
        </span>
      </p>
    </Hoja>
  );
}
