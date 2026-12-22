// Versión nueva de amnesia (internal/actualizacion): el daemon consulta GitHub como mucho una vez al día
// y guarda lo que vio; aquí solo se le pregunta al cargar y cada hora (es local y barato). Un daemon sin la
// ruta (anterior a v0.2) responde 404: no hay aviso y no es un error.
import { createRoot, createSignal } from 'solid-js';
import { api, type EstadoActualizacion } from './api';

const CADA_MS = 60 * 60 * 1000;

function crear() {
  const [estado, setEstado] = createSignal<EstadoActualizacion | undefined>();
  const leer = () => api.actualizacion().then(setEstado, () => undefined);
  void leer();
  setInterval(leer, CADA_MS);
  /** Hay una versión más nueva que la instalada (con su enlace a las notas). */
  const nueva = () => { const e = estado(); return e?.activa && e.hay && e.ultima ? e : undefined; };
  return { estado, nueva, leer };
}

export const versionNueva = createRoot(crear);
