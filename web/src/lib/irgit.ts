// Ir de la pestaña PR a Git: «abre este commit» o «abre este archivo» (en el commit más reciente del PR que
// lo toque). Git.tsx atiende el pedido cuando la tarjeta coincide y lo borra.
import { createRoot, createSignal } from 'solid-js';

export interface PedidoGit {
  /** Clave de lo que se ve: claveTarjeta de la tarjeta, o «hilo:» + claveTarjeta de un hilo. */
  tarjeta: string;
  /** Commits candidatos, del más reciente al más viejo (los del PR, o el hash pinchado en una terminal). */
  commits: string[];
  /** Archivo a abrir; sin él, el primero del commit. */
  ruta?: string;
}

export const irGit = createRoot(() => {
  const [pedido, setPedido] = createSignal<PedidoGit | null>(null);
  return { pedido, pedir: setPedido, listo: () => setPedido(null) };
});
