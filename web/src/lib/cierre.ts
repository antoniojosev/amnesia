// Cerrar una terminal (P5, D-05): «×» siempre visible; si hay un proceso vivo se pide confirmar con
// una hoja que dice cuál, y nunca se cierra sola. Sirve igual a la tarjeta, al dock y a «Todas ▾».
// El proceso se lee del sensor (comando en primer plano o agente vivo); sin sensor, el daemon
// avisa de un agente vivo con 409 y entonces también se pregunta.
import { createRoot, createSignal } from 'solid-js';
import { api, ErrorAPI } from './api';
import { estado } from './ui';
import { claveTerminal, primerPlano, terminales } from './terminales';
import { descartarXterm } from '../componentes/Xterm';

export interface PedidoCierre {
  host: string;
  id: string;
  /** Cómo la llama su pestaña: «shell», «claude #3», «~ zsh 2». */
  nombre: string;
  /** Dónde vive («NUB-071»), para el título de la hoja. */
  donde?: string;
  /** Lo que se terminaría: «vitest --watch», «claude». */
  proceso: string;
  desde?: string;
}

const { pedido, setPedido } = createRoot(() => {
  const [pedido, setPedido] = createSignal<PedidoCierre | null>(null);
  return { pedido, setPedido };
});
export { pedido as pedidoCierre };
export const cancelarCierre = () => setPedido(null);

/** Lo que queda de la terminal en la interfaz: su xterm, su pestaña del dock y la lista de su tarjeta. */
function olvidar(host: string, id: string) {
  const { ui, setUi } = estado;
  descartarXterm(host, id);
  const clave = claveTerminal(host, id);
  if (ui.dockTabs.some((t) => t.id === clave)) {
    const resto = ui.dockTabs.filter((t) => t.id !== clave);
    setUi('dockTabs', resto);
    if (ui.dockActiva === clave) setUi('dockActiva', resto[0]?.id ?? '');
  }
  setUi('termTick', (n) => n + 1);
  void terminales.sondear();
}

/** «×» de una terminal: cierra sin preguntar si nada vive en ella; si no, abre la hoja de confirmación. */
export async function cerrarTerminal(o: Omit<PedidoCierre, 'proceso' | 'desde'>): Promise<void> {
  const vista = terminales.lista().find((t) => t.clave === claveTerminal(o.host, o.id));
  const proceso = primerPlano(vista);
  if (proceso) {
    setPedido({ ...o, proceso, desde: vista?.estado?.desde });
    return;
  }
  try {
    await api.cerrarTerminal(o.host, o.id);
  } catch (e) {
    if (e instanceof ErrorAPI && e.estado === 409) { setPedido({ ...o, proceso: 'el agente' }); return; }
    if (!(e instanceof ErrorAPI && e.estado === 404)) throw e; // ya no existía: se olvida igual
  }
  olvidar(o.host, o.id);
}

/** Confirmación de la hoja: termina el proceso y cierra. */
export async function confirmarCierre(): Promise<void> {
  const p = pedido();
  if (!p) return;
  try {
    await api.cerrarTerminal(p.host, p.id, true);
  } catch (e) {
    if (!(e instanceof ErrorAPI && e.estado === 404)) throw e;
  }
  setPedido(null);
  olvidar(p.host, p.id);
}
