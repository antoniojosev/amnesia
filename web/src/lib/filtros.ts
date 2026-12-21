// Filtros y búsqueda del tablero (T04 opción 1): un solo estado para la barra «Tarjetas | Hilos ·
// buscador · Filtros · N ▾ · ★ · ⚙». Persona, atención, columnas ocultas y repos (varios). El repo
// único sigue viviendo también en `ui.boardRepo` porque la Lateral abre el tablero por repo y la hoja
// Nueva tarjeta lo toma como valor por defecto: se sincronizan en los dos sentidos.
import { createEffect, createRoot, on } from 'solid-js';
import { createStore } from 'solid-js/store';
import { estado } from './ui';
import { yo } from './yo';
import type { TarjetaVista } from './datos';

/** 'todas' · 'mias' · el nombre de otra persona. */
export type Persona = string;

export interface Filtros {
  persona: Persona;
  necesitan: boolean;
  conPR: boolean;
  /** Columnas desmarcadas en el panel: no se pintan. */
  columnasOcultas: string[];
  repos: string[];
  /** Vista Hilos: sumar las sesiones de las tarjetas y ocultar los confirmados. */
  sesionesDeTarjetas: boolean;
  sinConfirmados: boolean;
}

export const FILTROS_VACIOS: Filtros = {
  persona: 'todas', necesitan: false, conPR: false, columnasOcultas: [], repos: [], sesionesDeTarjetas: false, sinConfirmados: false,
};

export const filtros = createRoot(() => {
  const [f, setF] = createStore<Filtros & { busqueda: string }>({ ...FILTROS_VACIOS, busqueda: '' });
  // ui.boardRepo ⇄ repos: el repo que llega de la Lateral filtra; elegir uno solo en el panel lo deja como repo del tablero.
  createEffect(on(() => estado.ui.boardRepo, (r) => {
    const coherente = r ? f.repos.length === 1 && f.repos[0] === r : f.repos.length !== 1;
    if (!coherente) setF('repos', r ? [r] : []);
  }));
  createEffect(on(() => [...f.repos], (rs) => {
    const r = rs.length === 1 ? rs[0] : null;
    if (estado.ui.boardRepo !== r) estado.setUi('boardRepo', r);
  }, { defer: true }));
  return { f, setF };
});

/** Lo que se guarda en una vista (sin la búsqueda, que es de un momento). */
export function instantanea(): Filtros {
  const { f } = filtros;
  return {
    persona: f.persona, necesitan: f.necesitan, conPR: f.conPR, columnasOcultas: [...f.columnasOcultas], repos: [...f.repos],
    sesionesDeTarjetas: f.sesionesDeTarjetas, sinConfirmados: f.sinConfirmados,
  };
}

export function aplicarFiltros(v: Filtros) {
  filtros.setF({ ...v, columnasOcultas: [...v.columnasOcultas], repos: [...v.repos] });
}

export const igualesFiltros = (a: Filtros, b: Filtros) =>
  a.persona === b.persona && a.necesitan === b.necesitan && a.conPR === b.conPR && a.sesionesDeTarjetas === b.sesionesDeTarjetas
  && a.sinConfirmados === b.sinConfirmados && [...a.columnasOcultas].sort().join('\0') === [...b.columnasOcultas].sort().join('\0')
  && [...a.repos].sort().join('\0') === [...b.repos].sort().join('\0');

/** Cuántos filtros hay activos en Tarjetas (cada grupo cuenta uno; los de hilos no cuentan). */
export function cuentaTarjetas(): number {
  const { f } = filtros, ui = estado.ui;
  return [f.persona !== 'todas', f.necesitan, f.conPR, ui.boardSinDormidos, f.columnasOcultas.length > 0].filter(Boolean).length; // los repos se ven como fichas en el buscador
}
export function cuentaHilos(): number {
  const { f } = filtros;
  return [f.sesionesDeTarjetas, f.sinConfirmados].filter(Boolean).length; // los repos se ven como fichas en el buscador
}

/** «Limpiar»: todo a cero salvo la búsqueda. */
export function limpiarFiltros() {
  filtros.setF({ ...FILTROS_VACIOS });
  estado.setUi('boardSinDormidos', false);
}

export const alternar = <T>(xs: T[], x: T) => (xs.includes(x) ? xs.filter((y) => y !== x) : [...xs, x]);

/** El último tramo de una ruta de repo («org/web» → «web»). */
export const baseRepo = (r: string) => r.split('/').filter(Boolean).pop() ?? r;

/** ¿Pasa la tarjeta los filtros del panel? (la búsqueda va aparte). */
export function pasaFiltros(t: TarjetaVista): boolean {
  const { f } = filtros, ui = estado.ui;
  if (f.persona === 'mias' && !(yo() && t.responsable === yo())) return false;
  if (f.persona !== 'todas' && f.persona !== 'mias' && t.responsable !== f.persona) return false;
  if (f.necesitan && t.grupo !== 'need') return false;
  if (f.conPR && !t.pr_estado) return false;
  if (ui.boardSinDormidos && t.gris) return false;
  if (f.repos.length && !f.repos.some((r) => r === t.repo || baseRepo(r) === baseRepo(t.repo ?? ''))) return false;
  return true;
}
