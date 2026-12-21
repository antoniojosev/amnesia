// Acciones compartidas entre Tablero y Mesa (mover por revisión, retomar).
import { api } from '../../lib/api';
import type { TarjetaVista } from '../../lib/datos';
import { ROL, rolDe } from '../../lib/tipos';
import { estado } from '../../lib/ui';

export const textoError = (e: unknown) => (e instanceof Error ? e.message : String(e));

export const TIPO_NECESITA: Record<string, string> = {
  pregunta: 'PREGUNTA', permiso: 'PERMISO', aprobacion: 'APROBACIÓN', 'cierre-fallo': 'CIERRE FALLÓ',
};

const ref = (t: TarjetaVista) => ({ host: t.host, tablero: t.tablero, id: t.id });

/** Acepta: a la columna con rol done si existe tras revisión; si no, la siguiente. */
export async function aceptar(t: TarjetaVista) {
  const cols = (await api.tablero(t.host, t.tablero)).columnas;
  const i = cols.findIndex((c) => c.id === t.estado);
  const resto = cols.slice(i + 1);
  const destino = resto.find((c) => rolDe(c) === ROL.hecho) ?? resto[0];
  if (!destino) throw new Error('No hay columna siguiente');
  await api.mover(t.host, t.tablero, t.id, destino.id);
}

/** Devuelve a la columna de trabajo (rol in-progress) o a la anterior. */
export async function devolver(t: TarjetaVista) {
  const cols = (await api.tablero(t.host, t.tablero)).columnas;
  const i = cols.findIndex((c) => c.id === t.estado);
  const destino = cols.find((c) => rolDe(c) === ROL.enCurso) ?? cols[i - 1];
  if (!destino) throw new Error('No hay columna anterior');
  await api.mover(t.host, t.tablero, t.id, destino.id);
}

export function abrir(t: TarjetaVista, superficie?: 'terminal') {
  estado.abrirTarjeta(ref(t), t.ws);
  if (superficie) estado.setUi('superficie', superficie);
}

/** Lanza/retoma la sesión de trabajo y abre la tarjeta en su terminal. */
export async function trabajar(t: TarjetaVista) {
  await api.trabajar(t.host, t.tablero, t.id, t.repo ? { repo: t.repo } : {});
  abrir(t, 'terminal');
}
