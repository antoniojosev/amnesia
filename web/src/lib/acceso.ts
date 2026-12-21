// Acceso a la API del daemon: si una petición al propio daemon responde 401 (sin credencial), la interfaz
// muestra cómo entrar (`amnesia open`). Lo que va por el proxy de otro host (/h/<host>/…) no cuenta: un 401
// de ahí es de ese host (vínculo ausente o revocado), no de este navegador.
import { createSignal } from 'solid-js';

const [sinSesion, setSinSesion] = createSignal(false);
export { sinSesion };

/** La llama `pedir` con cada respuesta: marca la falta de sesión solo para el daemon propio. */
export function notarRespuesta(url: string, estado: number, codigo?: unknown) {
  if (estado !== 401 || codigo !== 'sin_credencial') return;
  let ruta = url;
  try { ruta = new URL(url, window.location.href).pathname; } catch { /* url relativa rara: se usa tal cual */ }
  if (ruta.startsWith('/h/')) return;
  setSinSesion(true);
}
