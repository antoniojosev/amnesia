// Tarjetas e hilos que la persona quitó de la Lateral (botón ×). Se recuerda en qué estado estaban al quitarlos:
// si la tarjeta cambia de columna (o el hilo de estado), vuelve a aparecer sola. Por persona, en este navegador.
import { createRoot, createSignal } from 'solid-js';

const CLAVE = 'amnesia.lateralOcultas';

function leer(): Record<string, string> {
  try { return JSON.parse(localStorage.getItem(CLAVE) ?? '{}') ?? {}; } catch { return {}; }
}

export const ocultas = createRoot(() => {
  const [m, setM] = createSignal<Record<string, string>>(leer());
  const guardar = (n: Record<string, string>) => {
    setM(n);
    try { localStorage.setItem(CLAVE, JSON.stringify(n)); } catch { /* dura la sesión */ }
  };
  return {
    /** Oculta mientras siga en `estado`. */
    quitar: (clave: string, estado: string) => guardar({ ...m(), [clave]: estado }),
    oculta: (clave: string, estado: string) => m()[clave] === estado,
    restaurarTodas: () => guardar({}),
    cuantas: () => Object.keys(m()).length,
  };
});

/** La Lateral solo muestra tarjetas en curso o en revisión (ni backlog, ni por hacer, ni hecho). */
export const enCursoORevision = (estado: string) => /curso|doing|progress|revisi[oó]n|review/i.test(estado);
