// Lectura de las señales del sensor para la interfaz.
// Todo es tolerante: un daemon antiguo no manda `estado` y la terminal queda sin atención.
import type { EstadoTerminal } from './tipos';

/** Cómo se ve una terminal en la interfaz: trabajando, te necesita (o falló) o terminó. */
export type Atencion = 'trabaja' | 'necesita' | 'listo' | '';

/** Cuánto sigue marcada como «terminado» una terminal antes de volver a la normalidad. */
export const LISTO_MS = 10 * 60 * 1000;

export const COLOR_ATENCION: Record<Exclude<Atencion, ''>, string> = {
  trabaja: 'var(--trabajando)',
  necesita: 'var(--atencion)',
  listo: 'var(--ok)',
};

export const ETIQUETA_ATENCION: Record<Exclude<Atencion, ''>, string> = {
  trabaja: 'trabajando',
  necesita: 'te necesita',
  listo: 'terminado',
};

/** El comando largo que terminó lo hizo con error: solo se sabe si la shell marcó el código (OSC 133 D). */
export const fallo = (e: EstadoTerminal): boolean =>
  e.fase === 'termino' && !!e.largo && typeof e.codigo === 'number' && e.codigo !== 0;

/**
 * Clasifica una terminal por lo que dice su sensor.
 * - te necesita: un agente bloqueado, o un comando largo que terminó con error;
 * - trabajando: un agente trabajando, o un comando largo que sigue corriendo;
 * - terminado: un agente que terminó o un comando largo que salió bien (unos minutos).
 */
export function atencion(e: EstadoTerminal | undefined | null, ahora = Date.now()): Atencion {
  if (!e || typeof e !== 'object') return '';
  if (e.agente === 'blocked' || fallo(e)) return 'necesita';
  if (e.agente === 'working' || (e.fase === 'corriendo' && !!e.largo)) return 'trabaja';
  const reciente = () => {
    const t = Date.parse(e.desde);
    return Number.isNaN(t) || ahora - t < LISTO_MS;
  };
  if (e.agente === 'done' && reciente()) return 'listo';
  if (e.fase === 'termino' && e.largo && e.codigo === 0 && reciente()) return 'listo';
  return '';
}

const MOTIVOS: Record<string, string> = { permission: 'pide permiso', permiso: 'pide permiso', question: 'te hace una pregunta', pregunta: 'te hace una pregunta' };

/**
 * Frase corta de por qué la terminal está en ese estado. Con `conDetalle` falso omite lo que el agente
 * pide aprobar (puede llevar argumentos sensibles): es lo que sale fuera de la interfaz, como en una
 * notificación del sistema, que el SO guarda en su historial y muestra en la pantalla de bloqueo.
 */
export function motivo(e: EstadoTerminal | undefined | null, conDetalle = true): string {
  if (!e) return '';
  if (e.agente === 'blocked') {
    const por = e.motivo ? (MOTIVOS[e.motivo] ?? e.motivo) : 'espera una respuesta';
    return conDetalle && e.detalle ? `${por}: ${e.detalle}` : por;
  }
  if (fallo(e)) return `«${e.comando || 'comando'}» terminó con error (código ${e.codigo})`;
  if (e.agente === 'working') return 'trabajando';
  if (e.fase === 'corriendo' && e.largo) return `«${e.comando || 'comando'}» sigue en marcha`;
  if (e.agente === 'done') return 'terminó';
  if (e.fase === 'termino' && e.largo && e.codigo === 0) return `«${e.comando || 'comando'}» terminó bien`;
  return '';
}
