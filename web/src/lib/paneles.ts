// Qué laterales se ven. La Lateral (izquierda, `ui.side`) y el Inspector (derecha, `ui.ctx`) guardan lo que la
// persona quiere; aquí se añade lo que el contenido permite:
//  - Sin ningún workspace no hay nada que listar: las dos se pliegan, salvo que la persona las abra con su botón.
//  - El Inspector solo se ve cuando muestra datos: en la tarjeta y el hilo siempre; en el tablero, con una tarjeta
//    (o un hilo, en Sesiones) seleccionada. Sin selección se pliega, salvo que se abra a mano.
// Abrir a mano «fuerza» el panel hasta que se cierra con el mismo botón.
import { createRoot, createSignal } from 'solid-js';
import { estado } from './ui';
import { datos } from './datos';

function crear() {
  const { ui, setUi } = estado;
  const [lateralForzada, setLateralForzada] = createSignal(false);
  const [inspectorForzado, setInspectorForzado] = createSignal(false);

  /** Hay workspaces que mostrar (mientras llega la primera foto cuenta como que no). */
  const hayWorkspaces = () => datos.workspaces().length > 0;
  const vistaConInspector = () => ui.vista === 'card' || ui.vista === 'board' || ui.vista === 'hilo';
  /** El Inspector tiene algo que enseñar en la vista actual. */
  const inspectorConDatos = () => {
    if (ui.vista === 'card') return true;
    if (ui.vista === 'hilo') return !!ui.hiloCur;
    // Misma selección que enseña el Inspector (lib/abierta: en el tablero, ui.sel). No se importa abierta:
    // cerraría un ciclo de módulos (atajos → paneles → abierta → …) y rompería el arranque.
    if (ui.vista === 'board') return ui.boardModo === 'sesiones' ? !!ui.selHilo : !!ui.sel;
    return false;
  };

  const lateral = () => ui.side && (hayWorkspaces() || lateralForzada());
  const inspector = () => ui.ctx && vistaConInspector() && ((hayWorkspaces() && inspectorConDatos()) || inspectorForzado());

  /** Botón de la barra, `\` y doble clic en un workspace del riel. */
  const alternarLateral = () => {
    if (lateral()) { setUi('side', false); setLateralForzada(false); return; }
    setUi('side', true);
    if (!hayWorkspaces()) setLateralForzada(true);
  };
  /** Botón de la barra. */
  const alternarInspector = () => {
    if (inspector()) { setUi('ctx', false); setInspectorForzado(false); return; }
    setUi('ctx', true);
    if (!(hayWorkspaces() && inspectorConDatos())) setInspectorForzado(true);
  };

  return { lateral, inspector, alternarLateral, alternarInspector };
}

export const paneles = createRoot(crear);
