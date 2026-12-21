// PRs de una tarjeta o de un hilo, por el daemon (que habla con GitHub con `gh`). Las rutas son las mismas
// bajo la tarjeta (/api/tableros/{t}/tarjetas/{id}) o el hilo (/api/workspaces/{ws}/hilos/{id}).
import { ErrorAPI, base, pedir } from './api';

export type EstadoPR = 'abierto' | 'borrador' | 'fusionado' | 'cerrado';
export type EstadoChecks = 'ok' | 'falla' | 'corriendo' | 'ninguno';
export type Decision = 'aprobado' | 'cambios' | 'pendiente' | '';

export interface ResumenPR {
  repo: string; numero: number; url: string; titulo: string; estado: EstadoPR; head: string; base: string; actualizado: string;
  checks: { estado: EstadoChecks; ok: number; falla: number; corriendo: number; total: number };
  decision: Decision;
}
export interface Check {
  id: string; nombre: string; flujo: string; estado: 'en-cola' | 'corriendo' | 'terminado';
  conclusion: 'ok' | 'falla' | 'cancelado' | 'omitido' | 'neutral' | ''; inicio?: string; fin?: string; url?: string; run_id?: number | string; job_id?: number | string;
}
export interface Comentario { id: string; autor: string; fecha: string; cuerpo: string }
export interface HiloRevision { id: string; ruta: string; linea?: number; resuelto: boolean; desactualizado: boolean; comentarios: Comentario[] }
export interface Revision { autor: string; estado: 'aprobado' | 'cambios' | 'comentario' | 'descartada'; fecha: string; cuerpo: string }
export interface DetallePR {
  numero: number; url: string; titulo: string; cuerpo: string; estado: EstadoPR; autor: { login: string }; head: string; base: string;
  creado: string; actualizado: string; fusionado?: string; cerrado?: string;
  fusionable: 'si' | 'conflictos' | 'desconocido';
  bloqueo: 'limpio' | 'bloqueado' | 'detras' | 'conflictos' | 'inestable' | 'borrador' | 'desconocido';
  decision: Decision; adiciones: number; borrados: number; n_archivos: number;
  archivos: { ruta: string; adiciones: number; borrados: number }[];
  commits: { oid: string; titulo: string; autor: string; fecha: string; checks?: EstadoChecks | '' }[];
  checks: Check[]; revisiones: Revision[]; revisores_pedidos: { login?: string; equipo?: string }[];
  comentarios: Comentario[]; hilos_revision: HiloRevision[];
  labels: { nombre: string; color: string }[]; asignados: string[]; milestone: string; cierra: { numero: number; titulo: string; url: string }[];
  auto_merge: null | { metodo: string }; puede: { fusionar: boolean; revisar: boolean; editar: boolean };
  metodos: ('squash' | 'merge' | 'rebase')[]; consultado: string; avisos: string[];
}

/** De qué cuelgan los PRs: una tarjeta o un hilo. */
export type Sujeto = { tipo: 'tarjeta'; host: string; tablero: string; id: string } | { tipo: 'hilo'; host: string; ws: string; id: string };

const raiz = (s: Sujeto) => s.tipo === 'tarjeta'
  ? `${base(s.host)}/api/tableros/${encodeURIComponent(s.tablero)}/tarjetas/${encodeURIComponent(s.id)}`
  : `${base(s.host)}/api/workspaces/${encodeURIComponent(s.ws)}/hilos/${encodeURIComponent(s.id)}`;
const pr = (s: Sujeto, repo: string, n: number) => `${raiz(s)}/prs/${encodeURIComponent(repo)}/${n}`;

/** Un daemon viejo no trae listas: se rellenan para que ninguna vista reviente. */
function normalizar(d: Partial<DetallePR>): DetallePR {
  return {
    numero: 0, url: '', titulo: '', cuerpo: '', estado: 'abierto', autor: { login: '' }, head: '', base: '', creado: '', actualizado: '',
    fusionable: 'desconocido', bloqueo: 'desconocido', decision: '', adiciones: 0, borrados: 0, n_archivos: 0,
    labels: [], asignados: [], milestone: '', cierra: [], auto_merge: null, puede: { fusionar: false, revisar: false, editar: false },
    metodos: ['squash', 'merge', 'rebase'], consultado: '', ...d,
    archivos: d.archivos ?? [], commits: d.commits ?? [], checks: d.checks ?? [], revisiones: d.revisiones ?? [], revisores_pedidos: d.revisores_pedidos ?? [],
    comentarios: d.comentarios ?? [], hilos_revision: (d.hilos_revision ?? []).map((h) => ({ ...h, comentarios: h.comentarios ?? [] })), avisos: d.avisos ?? [],
  } as DetallePR;
}

export const prs = {
  /** Lista + avisos (sin gh, sin sesión, sin remoto de GitHub…). Un daemon viejo devuelve la lista sola. */
  lista: (s: Sujeto) => pedir<ResumenPR[] | { prs: ResumenPR[] | null; avisos?: string[] } | null>('GET', `${raiz(s)}/prs?avisos=1`)
    .then((r) => (Array.isArray(r) || !r ? { prs: r ?? [], avisos: [] as string[] } : { prs: r.prs ?? [], avisos: r.avisos ?? [] }))
      .catch((e) => {
        if (e instanceof ErrorAPI && e.sinRuta) return { prs: [] as ResumenPR[], avisos: ['El daemon de este host todavía no tiene la API de PRs: reinícialo con la versión nueva.'] };
        throw e;
      }),
  detalle: (s: Sujeto, repo: string, n: number, fresco = false) => pedir<Partial<DetallePR>>('GET', `${pr(s, repo, n)}${fresco ? '?fresco=1' : ''}`).then(normalizar),
  log: (s: Sujeto, repo: string, n: number, job: string | number) => pedir<{ lineas: string[]; url?: string }>('GET', `${pr(s, repo, n)}/checks/${encodeURIComponent(String(job))}/log`),
  borrador: (s: Sujeto) => pedir<{ titulo: string; cuerpo: string; base: string; repo?: string }>('GET', `${raiz(s)}/prs/borrador`),
  crear: (s: Sujeto, c: { repo: string; titulo: string; cuerpo: string; base: string; borrador: boolean }) => pedir<Partial<DetallePR>>('POST', `${raiz(s)}/prs`, c),
  fusionar: (s: Sujeto, repo: string, n: number, c: { metodo: string; borrar_rama: boolean; auto?: boolean; cancelar_auto?: boolean }) => pedir<unknown>('POST', `${pr(s, repo, n)}/fusionar`, c),
  accion: (s: Sujeto, repo: string, n: number, que: 'listo' | 'borrador' | 'actualizar-rama' | 'cerrar' | 'reabrir') => pedir<unknown>('POST', `${pr(s, repo, n)}/${que}`, {}),
  reejecutar: (s: Sujeto, repo: string, n: number, c: { solo_fallidos: boolean; run_id?: string | number }) => pedir<unknown>('POST', `${pr(s, repo, n)}/reejecutar`, c),
  revisar: (s: Sujeto, repo: string, n: number, evento: 'aprobar' | 'cambios' | 'comentario', cuerpo: string) => pedir<unknown>('POST', `${pr(s, repo, n)}/revision`, { evento, cuerpo }),
  comentar: (s: Sujeto, repo: string, n: number, cuerpo: string) => pedir<unknown>('POST', `${pr(s, repo, n)}/comentar`, { cuerpo }),
  responder: (s: Sujeto, repo: string, n: number, hilo: string, cuerpo: string) => pedir<unknown>('POST', `${pr(s, repo, n)}/hilos/${encodeURIComponent(hilo)}/responder`, { cuerpo }),
  resolver: (s: Sujeto, repo: string, n: number, hilo: string, resuelto: boolean) => pedir<unknown>('POST', `${pr(s, repo, n)}/hilos/${encodeURIComponent(hilo)}/resolver`, { resuelto }),
  editar: (s: Sujeto, repo: string, n: number, c: { titulo?: string; cuerpo?: string; labels_poner?: string[]; labels_quitar?: string[]; revisores_poner?: string[]; asignados_poner?: string[] }) =>
    pedir<unknown>('PATCH', pr(s, repo, n), c),
};

export const ESTADO_PR: Record<EstadoPR, { texto: string; color: string; fondo: string }> = {
  abierto: { texto: 'abierto', color: 'var(--ok-texto)', fondo: 'var(--ok-fondo)' },
  borrador: { texto: 'borrador', color: 'var(--texto-2)', fondo: 'var(--fondo-control)' },
  fusionado: { texto: 'fusionado', color: 'var(--otro-texto)', fondo: 'var(--otro-fondo)' },
  cerrado: { texto: 'cerrado', color: 'var(--error-texto)', fondo: 'var(--error-fondo)' },
};
export const CHECKS: Record<EstadoChecks, [string, string, string]> = {
  ok: ['✓', 'var(--ok)', 'checks en verde'], falla: ['✕', 'var(--error)', 'checks en rojo'],
  corriendo: ['◐', 'var(--atencion)', 'checks corriendo'], ninguno: ['·', 'var(--texto-meta)', 'sin checks'],
};
export const BLOQUEO: Record<DetallePR['bloqueo'], { texto: string; color: string }> = {
  limpio: { texto: 'Se puede fusionar', color: 'var(--ok-texto)' },
  bloqueado: { texto: 'Bloqueado: faltan aprobaciones o checks obligatorios', color: 'var(--atencion-texto)' },
  detras: { texto: 'La rama está detrás de la base', color: 'var(--atencion-texto)' },
  conflictos: { texto: 'Tiene conflictos con la base', color: 'var(--error-texto)' },
  inestable: { texto: 'Se puede fusionar, pero hay checks que no pasan', color: 'var(--atencion-texto)' },
  borrador: { texto: 'Es borrador: márcalo listo para fusionar', color: 'var(--texto-2)' },
  desconocido: { texto: 'GitHub todavía calcula si se puede fusionar', color: 'var(--texto-meta)' },
};
export const DECISION: Record<string, { texto: string; color: string }> = {
  aprobado: { texto: 'aprobado', color: 'var(--ok-texto)' }, cambios: { texto: 'cambios pedidos', color: 'var(--error-texto)' },
  pendiente: { texto: 'revisión pendiente', color: 'var(--atencion-texto)' }, '': { texto: 'sin revisión', color: 'var(--texto-meta)' },
};
