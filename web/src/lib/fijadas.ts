// Tarjetas fijadas (★) de la Lateral y del tablero. Son por persona y viven en este navegador
// hasta que el daemon guarde la marca en la tarjeta (PENDIENTES-BACK § Ajustes al prototipo).
import { createRoot, createSignal } from 'solid-js';
import type { RefTarjeta } from './ui';

const CLAVE = 'amnesia.fijadas';
const k = (r: RefTarjeta) => `${r.host}/${r.tablero}/${r.id}`;

function leer(): string[] {
  try { const v = localStorage.getItem(CLAVE); return v ? (JSON.parse(v) as string[]) : []; } catch { return []; }
}

export const fijadas = createRoot(() => {
  const [lista, setLista] = createSignal<string[]>(leer());
  const guardar = (l: string[]) => {
    setLista(l);
    try { localStorage.setItem(CLAVE, JSON.stringify(l)); } catch { /* sin almacenamiento: dura la sesión */ }
  };
  return {
    es: (r: RefTarjeta) => lista().includes(k(r)),
    alternar: (r: RefTarjeta) => guardar(lista().includes(k(r)) ? lista().filter((x) => x !== k(r)) : [...lista(), k(r)]),
    claves: lista,
  };
});
