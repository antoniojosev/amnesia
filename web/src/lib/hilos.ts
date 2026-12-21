// Hilos del workspace activo (tarjeta con tipo hilo): una sola lista de la semana que comparten la Lateral
// (mezclados en su repo), la lista Sesiones del tablero, el inspector y las alertas. Se refresca sola.
import { createEffect, createMemo, createRoot, createSignal, on, onCleanup } from 'solid-js';
import { api, type EstadoHilo, type HiloVista } from './api';
import { datos } from './datos';
import { claveTarjeta, estado } from './ui';
import { terminales, glifoTerminal, ponerResolverHilo } from './terminales';

const REFRESCO_MS = 10000;

/** Clave visible del hilo: la del daemon (NUB-H12) o, con un daemon viejo, una corta del id. */
export const claveHilo = (h: HiloVista) => h.clave || `H·${h.id.slice(0, 6)}`;

/** Nombre para mostrar (H33): el automático llega como «primer mensaje» (2); se quitan guillemets y contador. */
export const nombreHilo = (h: Pick<HiloVista, 'nombre'>) =>
  (h.nombre ?? '').trim().replace(/\s*\(\d+\)$/, '').replace(/^«/, '').replace(/»$/, '').trim(); // sueltos: el automático puede venir cortado y sin cerrar

/** Carpeta corta del hilo («central»): lo que lo sitúa cuando no tiene repo (H33). */
export const carpetaHilo = (h: Pick<HiloVista, 'carpeta'>) => (h.carpeta ?? '').split('/').filter(Boolean).pop() ?? '';

/** Terminal de la sesión viva vista por el sensor, si amnesia la conoce (H08: «viva» ≠ «abierta aquí»). */
export const terminalHilo = (h: Pick<HiloVista, 'terminal'>) => (h.terminal ? terminales.lista().find((t) => t.id === h.terminal) : undefined);

/** Estado del hilo de la UI v2 (el viejo «cerrado» es «confirmado»). */
export function estadoHilo(h: HiloVista): EstadoHilo {
  if (h.estado === 'cerrado' || h.estado === 'confirmado') return 'confirmado';
  if (h.estado === 'terminado') return 'terminado';
  if (h.estado === 'archivado') return 'archivado';
  return 'abierto';
}

/** Glifo del hilo, con el mismo alfabeto que las tarjetas. */
export function glifoHilo(h: HiloVista): [string, string] {
  switch (estadoHilo(h)) {
    case 'terminado': return ['◔', 'var(--otro)'];
    case 'confirmado': case 'archivado': return ['✓', 'var(--ok)'];
  }
  if (h.vivas <= 0) return ['○', 'var(--texto-meta)'];
  // ◐ solo cuando el agente trabaja de verdad (H08): lo dice el sensor de su terminal. Viva sin sensor:
  // corre fuera de amnesia y no se sabe qué hace.
  const t = terminalHilo(h);
  if (!t) return ['○', 'var(--texto-2)'];
  const g = glifoTerminal(t);
  return [g.g, g.color];
}

export const hilos = createRoot(() => {
  const ws = createMemo(() => datos.workspaces().find((w) => w.clave === estado.ui.ws));
  const [lista, setLista] = createSignal<HiloVista[]>([]);
  const [error, setError] = createSignal('');
  const [tick, setTick] = createSignal(0);
  const pedir = async () => {
    const w = ws();
    if (!w) { setLista([]); return; }
    try {
      // Un daemon sin ?semana=1 devuelve la lista entera o los abiertos: se acepta tal cual.
      const l = await api.hilosSemana(w.host, w.nombre).catch(() => api.hilosAbiertos(w.host, w.nombre));
      if (ws()?.clave === w.clave) { setLista(l); setError(''); }
    } catch (e) { setError(e instanceof Error ? e.message : String(e)); }
  };
  createEffect(on(() => [ws()?.clave, tick()], () => void pedir()));
  const t = setInterval(() => void pedir(), REFRESCO_MS);
  onCleanup(() => clearInterval(t));
  const deTerminal = (host: string, terminal: string) => (ws()?.host === host
    ? lista().find((h) => h.terminal === terminal || (h.sesiones_lista ?? []).some((s) => s.terminal === terminal))
    : undefined);
  // verTerminal lleva la sesión de un hilo a su tab (superficie Terminal), no a la Terminal general.
  ponerResolverHilo((host, terminal) => {
    const h = deTerminal(host, terminal), w = ws();
    if (!h || !w) return false;
    const ref = { host, tablero: w.nombre, id: h.id };
    estado.abrirHilo(ref, w.clave);
    estado.setUi('termActiva', claveTarjeta(ref), terminal);
    return true;
  });
  return {
    lista, error, ws, deTerminal,
    refrescar: () => setTick((n) => n + 1),
    /** Hilos de un repo (por nombre corto); '' = sin repo. */
    deRepo: (repo: string) => lista().filter((h) => estadoHilo(h) !== 'archivado' && (h.repo ?? '') === repo),
    porId: (id: string) => lista().find((h) => h.id === id || h.clave === id),
  };
});
