// Revisión en el tablero (P3 · Q-12): «Pasar a <destino>» nombra el efecto (la siguiente columna con
// rol: hecho, qa…) y pide confirmar si quedan casillas sin marcar; «Devolver…» abre una hoja con motivo
// y destino. El motivo queda en la bitácora de la tarjeta.
import { createSignal } from 'solid-js';
import { api } from './api';
import type { Columna } from './tipos';
import type { TarjetaVista } from './datos';

export const esRevision = (c?: Pick<Columna, 'id' | 'rol'>) => !!c && /revisi[oó]n|review/i.test(c.rol || c.id);

/** Columna a la que «Pasar a…» lleva: la primera con rol después de la actual (o la siguiente). */
export function destinoPasar(cols: Columna[], actual: string): Columna | undefined {
  const i = cols.findIndex((c) => c.id === actual);
  const resto = cols.slice(i + 1);
  return resto.find((c) => c.rol) ?? resto[0];
}

/** Columnas a las que se puede devolver: las anteriores a la actual; por defecto, la de rol en curso. */
export function destinosDevolver(cols: Columna[], actual: string): { lista: Columna[]; porDefecto?: Columna } {
  const i = cols.findIndex((c) => c.id === actual);
  const lista = cols.slice(0, Math.max(0, i)).filter((c) => !/descartad/i.test(c.id));
  const porDefecto = lista.find((c) => /en-?curso|curso/i.test(c.rol ?? '')) ?? lista.at(-1);
  return { lista, porDefecto };
}

export interface PedidoRevision { t: TarjetaVista; columnas: Columna[] }
export const [pidePasar, setPidePasar] = createSignal<(PedidoRevision & { destino: Columna }) | null>(null);
export const [pideDevolver, setPideDevolver] = createSignal<PedidoRevision | null>(null);

/** «Pasar a…»: directo si no quedan casillas; si quedan, abre la confirmación. */
export async function pasar(t: TarjetaVista, columnas: Columna[]): Promise<void> {
  const destino = destinoPasar(columnas, t.estado);
  if (!destino) throw new Error('No hay columna siguiente');
  if (t.casillas_pendientes > 0) { setPidePasar({ t, columnas, destino }); return; }
  await api.mover(t.host, t.tablero, t.id, destino.id);
}
