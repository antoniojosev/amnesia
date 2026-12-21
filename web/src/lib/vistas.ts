// Vistas guardadas del tablero (T04): una vista = filtros del panel + densidad + «ver subtareas»; las
// columnas plegadas se recuerdan por vista. No hay vistas de serie: «★» lista solo las que guardó la
// persona. Viven en este navegador, por workspace. Sin vista elegida, `ui.boardVista` vale 'todas'.
// Cambiar algo con una vista activa la marca «· modificada»; «Guardar» la actualiza.
import { createRoot, createSignal } from 'solid-js';
import { estado } from './ui';
import { aplicarFiltros, igualesFiltros, instantanea, FILTROS_VACIOS, type Filtros } from './filtros';
import type { Columna } from './tipos';

/** Id de «ninguna vista»: lo que se ve sin elegir una guardada. */
export const SIN_VISTA = 'todas';

export interface Vista {
  id: string;
  nombre: string;
  filtros: Filtros;
  sinDormidos: boolean;
  hijas: boolean;
  densidad: 'compacta' | 'expandida';
}

/** Lo que se ve sin vista: se pliegan backlog y descartadas si la persona no dijo otra cosa. */
const plegarDeSerie = (c: Columna) => /backlog|descartad/i.test(`${c.id} ${c.rol ?? ''}`);

function leer<T>(k: string, def: T): T {
  try { const v = localStorage.getItem(k); return v ? (JSON.parse(v) as T) : def; } catch { return def; }
}
function guardar(k: string, v: unknown) {
  try { localStorage.setItem(k, JSON.stringify(v)); } catch { /* sin almacenamiento: dura la sesión */ }
}

/** Las vistas guardadas antes de T04 tenían `filtro` y `repo` sueltos: se migran al leer. */
type Antigua = Partial<Vista> & { filtro?: 'todas' | 'mias' | 'necesitan'; repo?: string | null; soloPR?: boolean };
function migrar(v: Antigua): Vista {
  if (v.filtros) return v as Vista;
  return {
    id: v.id ?? `v${Date.now().toString(36)}`, nombre: v.nombre ?? 'Vista', sinDormidos: !!v.sinDormidos, hijas: !!v.hijas,
    densidad: v.densidad ?? 'compacta',
    filtros: { ...FILTROS_VACIOS, persona: v.filtro === 'mias' ? 'mias' : 'todas', necesitan: v.filtro === 'necesitan', repos: v.repo ? [v.repo] : [] },
  };
}

const almacen = createRoot(() => {
  const crudas = leer<Record<string, Antigua[]>>('amnesia.vistas', {});
  const migradas: Record<string, Vista[]> = {};
  for (const [ws, l] of Object.entries(crudas)) migradas[ws] = (Array.isArray(l) ? l : []).filter((v) => v && (v as { propia?: boolean }).propia !== false).map(migrar);
  const [propias, setPropias] = createSignal<Record<string, Vista[]>>(migradas);
  const [plegadas, setPlegadas] = createSignal<Record<string, string[]>>(leer('amnesia.plegadas', {}));
  return { propias, setPropias, plegadas, setPlegadas };
});

export const vistasDe = (ws: string): Vista[] => almacen.propias()[ws] ?? [];
/** La vista guardada activa, o nada si se mira sin vista. */
export const vistaActiva = (): Vista | undefined => vistasDe(estado.ui.ws).find((v) => v.id === estado.ui.boardVista);

/** La vista activa con algo cambiado (filtros, densidad, subtareas). Las plegadas no cuentan: se recuerdan solas. */
export function modificada(): boolean {
  const v = vistaActiva(), ui = estado.ui;
  if (!v) return false;
  return !igualesFiltros(v.filtros, instantanea()) || v.sinDormidos !== ui.boardSinDormidos || v.hijas !== ui.boardHijas || v.densidad !== ui.boardDensidad;
}

export function aplicarVista(v: Vista, columnas: Columna[]) {
  const { ui, setUi } = estado;
  const guardadas = almacen.plegadas()[`${ui.ws}#${v.id}`];
  aplicarFiltros(v.filtros);
  setUi({
    boardVista: v.id, boardSinDormidos: v.sinDormidos, boardHijas: v.hijas, boardDensidad: v.densidad,
    boardPlegadas: guardadas ?? columnas.filter(plegarDeSerie).map((c) => c.id),
  });
}

/** Dejar de mirar con la vista guardada (los filtros se quedan como están). */
export function soltarVista() {
  estado.setUi('boardVista', SIN_VISTA);
}

/** Plegar o desplegar una columna: se recuerda para la vista activa de este workspace. */
export function alternarColumna(id: string) {
  const { ui, setUi } = estado;
  const sig = ui.boardPlegadas.includes(id) ? ui.boardPlegadas.filter((x) => x !== id) : [...ui.boardPlegadas, id];
  setUi('boardPlegadas', sig);
  almacen.setPlegadas((m) => { const n = { ...m, [`${ui.ws}#${ui.boardVista}`]: sig }; guardar('amnesia.plegadas', n); return n; });
}

/** Al abrir un tablero: las plegadas que recordaba la vista activa (o las de serie). */
export function restaurarPlegadas(columnas: Columna[]) {
  const g = almacen.plegadas()[`${estado.ui.ws}#${estado.ui.boardVista}`];
  estado.setUi('boardPlegadas', g ?? columnas.filter(plegarDeSerie).map((c) => c.id));
}

const actual = (id: string, nombre: string): Vista => {
  const ui = estado.ui;
  return { id, nombre, filtros: instantanea(), sinDormidos: ui.boardSinDormidos, hijas: ui.boardHijas, densidad: ui.boardDensidad };
};

/** Guarda lo que se ve como vista nueva (o actualiza la que ya tiene ese nombre). */
export function guardarVista(nombre: string): Vista {
  const ws = estado.ui.ws;
  const lista = almacen.propias()[ws] ?? [];
  const existente = lista.find((v) => v.nombre.toLowerCase() === nombre.trim().toLowerCase());
  const v = actual(existente?.id ?? `v${Date.now().toString(36)}`, nombre.trim());
  const sig = existente ? lista.map((x) => (x.id === v.id ? v : x)) : [...lista, v];
  almacen.setPropias((m) => { const n = { ...m, [ws]: sig }; guardar('amnesia.vistas', n); return n; });
  almacen.setPlegadas((m) => { const n = { ...m, [`${ws}#${v.id}`]: estado.ui.boardPlegadas }; guardar('amnesia.plegadas', n); return n; });
  estado.setUi('boardVista', v.id);
  return v;
}

/** «Guardar» sobre la vista activa modificada. */
export function actualizarVista() {
  const v = vistaActiva();
  if (v) guardarVista(v.nombre);
}

export function borrarVista(id: string) {
  const ws = estado.ui.ws;
  almacen.setPropias((m) => { const n = { ...m, [ws]: (m[ws] ?? []).filter((v) => v.id !== id) }; guardar('amnesia.vistas', n); return n; });
  if (estado.ui.boardVista === id) estado.setUi('boardVista', SIN_VISTA);
}
