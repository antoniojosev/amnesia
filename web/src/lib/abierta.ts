// La tarjeta abierta: su resumen (de la foto en vivo), su detalle completo (se
// vuelve a pedir cuando el resumen cambia) y la definición de su tablero.
import { createMemo, createResource, createRoot } from 'solid-js';
import { api } from './api';
import { datos } from './datos';
import { estado } from './ui';

function crear() {
  const { ui } = estado;
  /** La tarjeta del tab activo o, en el tablero, la seleccionada con un clic (Q-15). */
  const ref = createMemo(() => (ui.vista === 'card' ? ui.cur : ui.vista === 'board' ? ui.sel : null),
    undefined, { equals: (a, b) => a?.host === b?.host && a?.tablero === b?.tablero && a?.id === b?.id });
  const resumen = createMemo(() => {
    const c = ref();
    if (!c) return undefined;
    return datos.tarjetas().find((t) => t.host === c.host && t.tablero === c.tablero && t.id === c.id);
  });
  const clave = createMemo(() => {
    const c = ref();
    if (!c) return undefined;
    // `actualizada` cambia con cada evento de la tarjeta: fuerza a volver a pedirla.
    return { ...c, v: resumen()?.actualizada ?? '' };
  }, undefined, { equals: (a, b) => a?.host === b?.host && a?.tablero === b?.tablero && a?.id === b?.id && a?.v === b?.v });
  // Si el daemon no la da (recién creada y aún sin foto, host caído), queda sin detalle en vez de lanzar:
  // leer un recurso con error lanza, y lo leen el inspector y todas las superficies.
  const [detalle, { refetch }] = createResource(clave, (k) => api.tarjeta(k.host, k.tablero, k.id).catch(() => undefined));
  const claveTablero = createMemo(() => (ref() ? `${ref()!.host}\0${ref()!.tablero}` : undefined));
  const [tablero] = createResource(claveTablero, (k) => {
    const [host, t] = k.split('\0');
    return api.tablero(host, t);
  });
  /** La definición del tablero, o nada si el daemon no la da (404, host caído): leer un recurso con
   *  error lanza, y el inspector la lee siempre. */
  const columnas = () => (tablero.error ? [] : tablero()?.columnas ?? []);
  return { ref, resumen, detalle, refetch, tablero, columnas };
}

export const abierta = createRoot(crear);
