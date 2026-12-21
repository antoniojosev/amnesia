// Toasts (P9): una línea, 8 s, abajo a la derecha del centro. Ámbar solo para «interrumpe».
// Una sola lista; nada avisa dos veces: `clave` repetida reemplaza al toast anterior.
import { createRoot } from 'solid-js';
import { createStore } from 'solid-js/store';

export type NivelToast = 'interrumpe' | 'info';

export interface Toast {
  id: number;
  clave?: string;
  nivel: NivelToast;
  glifo?: string;
  texto: string;
  accion?: { texto: string; onClick: () => void };
  /** ms; 0 = hasta que se cierre o se resuelva. */
  duracion: number;
}

function crear() {
  const [lista, setLista] = createStore<Toast[]>([]);
  let n = 0;
  const temporizadores = new Map<number, ReturnType<typeof setTimeout>>();

  const cerrar = (id: number) => {
    const t = temporizadores.get(id);
    if (t) clearTimeout(t);
    temporizadores.delete(id);
    setLista((l) => l.filter((x) => x.id !== id));
  };

  const avisar = (t: Omit<Toast, 'id' | 'duracion' | 'nivel'> & { nivel?: NivelToast; duracion?: number }): number => {
    if (t.clave) for (const x of lista.filter((x) => x.clave === t.clave)) cerrar(x.id);
    const id = ++n;
    const toast: Toast = { nivel: 'info', duracion: 8000, ...t, id };
    setLista((l) => [...l, toast]);
    if (toast.duracion > 0) temporizadores.set(id, setTimeout(() => cerrar(id), toast.duracion));
    return id;
  };

  /** Cierra el toast de una clave (p. ej. cuando el permiso se resolvió por otro lado). */
  const resolver = (clave: string) => { for (const x of lista.filter((x) => x.clave === clave)) cerrar(x.id); };

  return { lista, avisar, cerrar, resolver };
}

export const avisos = createRoot(crear);
