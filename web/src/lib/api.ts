// Cliente de la API. Todo pasa por el daemon local; lo de otro host va por el
// proxy del orquestador (/h/<host>/…). `hostPropio` lo fija datos.ts.
import { notarRespuesta } from './acceso';
import type { DestinoMandar, HijaVista, MandadoRes, Tarjeta, TableroDetalle, Terminal, TarjetaResumen } from './tipos';

let propio = '';
/** GET /api/actualizacion: la última release de GitHub que vio el daemon (como mucho una vez al día). */
export interface EstadoActualizacion {
  activa: boolean; // la comprobación está encendida y la versión instalada es comparable
  actual: string;
  ultima?: string;
  hay: boolean;
  seguridad: boolean;
  url?: string;
  publicada?: string;
  comprobada?: string;
}

export function fijarHostPropio(h: string) { propio = h; }

/** Prefijo de URL para hablar con un host. */
export function base(host: string): string {
  return !host || host === propio ? '' : `/h/${encodeURIComponent(host)}`;
}

export function wsURL(ruta: string): string {
  const p = location.protocol === 'https:' ? 'wss:' : 'ws:';
  return `${p}//${location.host}${ruta}`;
}

export const TIPOS_RAMA = ['feature', 'fix', 'chore', 'refactor', 'docs', 'test'] as const;
export type TipoRama = (typeof TIPOS_RAMA)[number];
export interface SugerenciaRama { tipo: TipoRama; slug: string; rama: string; origen: 'ia' | 'heuristica' }

export interface PerfilShell { nombre: string; ruta: string; defecto: boolean }
/** Carpeta que podría ser la de contexto de un workspace (GET …/contexto/sugerencias). */
export interface CandidataContexto {
  ruta: string;
  sesiones: number; // sesiones de claude abiertas ahí
  menciones: number; // de las recientes, cuántas tocan repos del workspace
  instrucciones: boolean; // tiene CLAUDE.md, AGENTS.md o .claude/
  contiene: boolean; // los repos del workspace viven dentro
}

export interface CarpetaFs { nombre: string; ruta: string; repo: boolean; oculta: boolean }
export interface ListadoCarpetas { ruta: string; padre: string; home: string; carpetas: CarpetaFs[]; truncado?: boolean }

/** Una página que el navegador de la tarjeta puede mostrar (GET …/interfaces). */
export interface InterfazWeb { url: string; puerto?: number; titulo?: string; proceso?: string; origen: 'entorno' | 'terminal' | 'carpeta' | 'puerto' }

/** Un hilo de trabajo abierto (GET /api/workspaces/{ws}/hilos?abiertos=1). */
export interface HiloVista {
  id: string; workspace: string; nombre: string; estado: string; creado: string;
  repos: string[];
  /** Carpeta donde se trabaja (vacía en un hilo creado a mano). */
  carpeta: string;
  resumen: string;
  /** Herramienta de la sesión más reciente: claude | codex | opencode | otra. */
  ultimo_agente: string;
  sesiones: number;
  /** Sesiones que siguen vivas. */
  vivas: number;
  /** El hilo se creó solo para una sesión suelta. */
  auto: boolean;
  /** En un hilo creado solo con una única sesión: el id de esa sesión (para unirla a otro hilo). */
  sesion?: string;
  /** En un hilo creado solo con una sesión: el hilo al que se propone unirla. */
  propuesta?: { sesion: string; hilo: { id: string; nombre: string }; misma_carpeta: boolean };
  // ---- Hilo como entidad (2026-11-02): un daemon viejo no los trae ----
  /** Número correlativo y clave con el prefijo del tablero: NUB-H12. */
  numero?: number; clave?: string;
  /** Repo del workspace donde se trabaja (vacío: raíz u otra carpeta). */
  repo?: string; rama?: string;
  diff?: { anadidas: number; quitadas: number } | null;
  pr?: number;
  /** Lo último que pasó: resumen de la última sesión o lo que hace la viva. */
  ultima?: { texto: string; agente: string; cuando: string };
  /** Terminal viva de la sesión más reciente. */
  terminal?: string;
  actualizado?: string;
  /** Solo en el detalle. */
  sesiones_lista?: SesionHilo[];
}

export interface SesionHilo { id: string; agente: string; inicio: string; fin?: string; resumen?: string; viva: boolean; terminal?: string }
export type EstadoHilo = 'abierto' | 'terminado' | 'confirmado' | 'archivado';
export interface AbrirHilo { repo: string; agente: 'claude' | 'opencode' | 'shell'; rama: '' | 'propia'; nombre?: string; mensaje?: string }

/** Un daemon más viejo no trae los campos nuevos: se rellenan con vacíos. */
function normalizarHilo(h: Partial<HiloVista> & { id: string; nombre: string }): HiloVista {
  return {
    workspace: '', estado: 'abierto', creado: '', repos: [], carpeta: '', resumen: '', ultimo_agente: '', sesiones: 0, vivas: 0, auto: false,
    ...h, propuesta: h.propuesta ? { ...h.propuesta, misma_carpeta: !!h.propuesta.misma_carpeta } : undefined,
  };
}

/** De qué se arma un relevo y con qué se sigue: un hilo (de un workspace) o una tarjeta (de un tablero). */
export type DestinoRelevo =
  | { tipo: 'hilo'; host: string; ws: string; id: string; nombre: string }
  | { tipo: 'tarjeta'; host: string; tablero: string; id: string; nombre: string };

/** La hoja de relevo de un hilo o una tarjeta (POST …/relevo). */
export interface RelevoVista {
  sujeto: 'hilo' | 'tarjeta'; referencia: string; workspace: string; titulo: string;
  /** El texto de la hoja: hasta 40 líneas, con siete secciones fijas. */
  hoja: string; lineas: number;
  /** Dónde quedó el anexo (vacío si no se pudo escribir). */
  ruta_anexo?: string; carpeta?: string; rama?: string;
  /** Herramienta de la sesión más reciente (claude, codex, opencode, otra). */
  agente_anterior?: string; avisos?: string[];
}

/** Lo que dejó «Seguir con…» (POST …/seguir). */
export interface ResultadoSeguir {
  sesion: { id: string; herramienta: string; dir?: string; hilo?: string; tarjeta?: string };
  terminal: string; agente: string; carpeta: string; rama?: string; hoja: string; ruta_hoja?: string;
  /** Lo que quedó anotado en la bitácora («relevo de Claude a OpenCode»). */
  nota: string; avisos?: string[];
}

/** Lo que dejó integrar una subtarea en su madre (POST …/integrar). */
export interface ResultadoIntegrar {
  /** integrada (merge hecho ahora), ya-integrada (su rama ya estaba en la de la madre) o conflicto (merge a medias en la madre). */
  estado: 'integrada' | 'ya-integrada' | 'conflicto';
  hija: string; madre: string; rama_hija: string; rama_madre: string; repo: string;
  /** El worktree de la madre, donde está el merge. */
  worktree: string;
  commit?: string;
  /** La hija quedó en la columna de rol hecho. */
  hecha: boolean;
  /** Los archivos en conflicto. */
  archivos?: string[];
  /** Ruta de la API de la vista Git de la madre. */
  git?: string;
  avisos?: string[];
}

export interface HostConocido { host: string; distro?: string; propio: boolean; estado: string; visto?: string; version?: string }
export interface Integracion { disponible: boolean; motivo?: string; url?: string; detalle?: Record<string, unknown> }
/** Una cuenta de gh (nunca lleva el token). */
export interface CuentaGitHub { host: string; login?: string; activa: boolean; valida: boolean; error?: string; scopes?: string[]; protocolo?: string }
/** GitHub para un workspace o el daemon: gh, su configuración y sus cuentas. Daemons viejos no lo mandan. */
export interface EstadoGitHub {
  instalado: boolean; version?: string; cuentas: CuentaGitHub[]; sin_detalle?: boolean;
  config_dir?: string; error?: string; pierde: string[]; consultado?: string;
}
export interface VistaIntegraciones {
  plataforma?: string; detectado?: string; workspace?: string; integraciones: Record<string, Integracion | undefined>; github?: EstadoGitHub;
}
export interface ConfigMemoria { por_mensaje: 'apagado' | 'conservador' | 'amplio'; paquete_chars: number; commits: 'invisible' | 'visible' }

// ---- Arena (P10): el entorno de la tarjeta tal como lo da el daemon (domain.Entorno) y la receta del repo ----
export type EstadoEntorno = 'vacio' | 'observado' | 'arrancando' | 'listo' | 'caido' | 'apagado' | 'no_disponible' | 'creando';
export interface LanzadoEntorno { nombre: string; tipo: string; puertos?: number[]; log?: string }
export interface Entorno {
  estado?: EstadoEntorno; motivo?: string; slug?: string; url?: string; workspace?: string; repo?: string;
  app?: { puerto?: number; url: string };
  manifiesto?: { origen: string; nivel: number };
  lanzados?: LanzadoEntorno[];
  observados?: { nombre?: string; puertos?: number[]; html: boolean; origen: string }[];
  puertos?: { asignados?: number[] };
  creado?: string; ultima_actividad?: string; apagado_en?: string;
  avisos?: string[];
}
export interface Receta {
  origen: string; nivel: number; stack?: string; dir?: string; comando?: string; compose?: string[]; devcontainer?: string; receta?: string;
  preparar?: string[]; puertos?: number[];
  app?: { servicio?: string; puerto?: number; puerto_interno?: number; listo?: string; listo_log?: string; falla?: string };
  datos?: { tipo?: string; servicio?: string; cargar?: string } | null;
  acciones?: Record<string, string>; tests?: string; limites?: { cpus?: number; memoria?: string };
}
export interface RespuestaReceta { workspace: string; repo: string; origen: string; efectivo: Receta; propio: Receta | null; borrador: Receta; stacks?: string[]; avisos?: string[] }
export interface LineaLog { seq: number; miembro: string; hora?: string; nivel?: string; texto: string }
export interface LogsEntorno { miembros: { nombre: string; tipo: string }[]; lineas: LineaLog[]; ultimo: number; avisos?: string[] }
export interface PeticionVista { id: number; hora: string; metodo: string; ruta: string; estado: number; duracion_ms: number; error?: string }

// ---- Ajustes (P8): config.yaml del host y yaml del workspace, por API del daemon ----
export interface DefAjuste { clave: string; tipo: 'texto' | 'entero' | 'bool' | 'lista'; opciones?: string[]; min?: number; max?: number; solo_local?: boolean; reinicio?: boolean }
export type ValorAjuste = string | number | boolean | string[];
export interface VistaAjustes { archivo: string; ajustes: DefAjuste[]; valores: Record<string, ValorAjuste>; en_uso?: Record<string, ValorAjuste>; pendientes?: string[] }

export class ErrorAPI extends Error {
  /** sinRuta: 404 sin el JSON de un handler del daemon, es decir, la ruta no existe (daemon de otra versión). */
  /** datos: el cuerpo JSON de la respuesta de error, si lo había (p. ej. `sin_commit` al mover de repo). */
  constructor(public estado: number, mensaje: string, public sinRuta = false, public datos?: Record<string, unknown>) { super(mensaje); }
}

export async function pedir<T>(metodo: string, url: string, cuerpo?: unknown, signal?: AbortSignal): Promise<T> {
  const r = await fetch(url, {
    method: metodo,
    signal,
    headers: cuerpo === undefined ? undefined : { 'Content-Type': 'application/json' },
    body: cuerpo === undefined ? undefined : JSON.stringify(cuerpo),
  });
  const texto = await r.text();
  // Un daemon que no conoce la ruta responde «404 page not found» en texto plano: no es JSON.
  let json: { error?: string } | undefined;
  try { json = texto ? JSON.parse(texto) : undefined; } catch {
    if (!r.ok) throw new ErrorAPI(r.status, texto.trim().slice(0, 200) || r.statusText, r.status === 404);
    throw new ErrorAPI(r.status, 'el daemon respondió algo que no es JSON');
  }
  if (!r.ok) {
    notarRespuesta(url, r.status, (json as { codigo?: unknown } | undefined)?.codigo);
    throw new ErrorAPI(r.status, json?.error ?? r.statusText, r.status === 404 && (!json?.error || json.error === 'Not Found'), json as Record<string, unknown> | undefined);
  }
  return json as T;
}

const t = (host: string, tablero: string) => `${base(host)}/api/tableros/${encodeURIComponent(tablero)}`;
const tj = (host: string, tablero: string, id: string) => `${t(host, tablero)}/tarjetas/${encodeURIComponent(id)}`;
/** Lo que enseñan las superficies Archivos y Git: una tarjeta o, con `hilo`, la carpeta de trabajo de un hilo (`tablero` es su workspace). */
export type RefSup = { host: string; tablero: string; id: string; hilo?: boolean };
const sup = (r: RefSup) => (r.hilo ? `${base(r.host)}/api/workspaces/${encodeURIComponent(r.tablero)}/hilos/${encodeURIComponent(r.id)}` : tj(r.host, r.tablero, r.id));

export interface ResultadoMover {
  repo: string; repo_anterior: string; worktree: string; worktree_anterior?: string; rama: string; puerto?: number;
  terminal?: string; sesion?: string; traspaso?: string; avisos?: string[];
}
/** Detalle del 409 de cambiarRepo. */
export interface SinCommit { worktree: string; archivos: string[] }

/** Imagen guardada como adjunto del workspace (app/adjuntos.go): `ref` es lo que va en el texto. */
export interface Adjunto { nombre: string; ref: string; tipo: string; bytes: number }

export interface Distro { nombre: string; estado: string; version: number; amnesia: boolean; host?: string; puerto?: number; /** Solo en la hoja: el propio equipo, no una distro (no viene de la API). */ local?: boolean;
  /** Solo en la hoja: un entorno vinculado que no es una distro WSL (otro usuario, otra máquina por túnel). */ vinculado?: boolean }
export interface NuevoWorkspace {
  nombre: string; prefijo: string; raiz: string; repos: string[]; contexto?: string[]; base_por_defecto?: string;
}

export interface EntradaArchivo { nombre: string; ruta: string; dir: boolean; marca: '' | 'M' | 'A' | 'U' | 'D' }
export interface ListadoArchivos { raiz_tipo: 'worktree' | 'repo'; solo_lectura: boolean; rama: string; entradas: EntradaArchivo[]; carpeta?: string }
export interface ContenidoArchivo {
  ruta: string; contenido: string; tam: number; binario: boolean; lenguaje: string; lineas_cambiadas: number[]; nuevo: boolean;
}
export interface Coincidencia { ruta: string; linea: number; texto: string }

export interface CambioGit {
  ruta: string; estado: 'M' | 'A' | 'D' | 'R' | 'U'; anadidas: number; quitadas: number;
  /** Ruta previa de un renombrado. */
  origen?: string;
}
export interface CommitGit { hash: string; corto: string; mensaje: string; autor: string; fecha: string; sin_push: boolean }
export interface EstadoGit {
  raiz_tipo: 'worktree' | 'repo'; solo_lectura: boolean; repo: string; rama: string; base: string;
  /** Rama real del checkout cuando los archivos no son los de `rama` (solo lectura). */
  rama_checkout: string;
  adelante: number; atras: number; sin_push: number; sin_commit: number;
  /** La rama en checkout aún no tiene ningún commit. */
  sin_commits: boolean;
  /** Acepta acciones: la rama está en checkout y la raíz no es de solo lectura. */
  escribible: boolean;
  /** Upstream de la rama ("" si nunca se subió). */
  upstream: string;
  stashes: StashGit[];
  /** HEAD↔índice; solo con la rama en checkout. */
  preparados: CambioGit[];
  /** Con checkout, índice↔árbol (como VS Code); sin él, la rama contra su base. */
  cambios: CambioGit[]; sin_seguimiento: string[]; commits: CommitGit[];
}
export interface DiffGit { ruta: string; diff: string; truncado: boolean }
/** Lo que git/ssh preguntan durante push/pull/fetch (usuario, contraseña, passphrase, clave del host). */
export interface PreguntaGit { id: string; texto: string; secreto: boolean }
export interface StashGit { indice: number; mensaje: string; fecha: string }
export interface DetalleCommitGit extends CommitGit { cuerpo: string; archivos: CambioGit[] }
export type AccionGit =
  | { accion: 'preparar' | 'despreparar' | 'descartar'; rutas?: string[]; todo?: boolean }
  | { accion: 'commit'; mensaje: string; enmendar?: boolean; todo?: boolean }
  | { accion: 'stash'; mensaje?: string; sin_seguimiento?: boolean }
  | { accion: 'stash-aplicar' | 'stash-pop' | 'stash-borrar'; indice: number }
  | { accion: 'deshacer-commit' | 'push' | 'pull' | 'fetch' };

const q = encodeURIComponent;

/** Un daemon de otro host con una versión anterior no trae todos los campos:
 *  las listas faltantes van vacías y, sin `escribible`, la vista queda en solo lectura. */
function normalizarGit(e: Partial<EstadoGit>): EstadoGit {
  return {
    raiz_tipo: 'worktree', solo_lectura: false, repo: '', rama: '', base: '', rama_checkout: '', adelante: 0, atras: 0, sin_push: 0,
    sin_commit: 0, sin_commits: false, upstream: '', ...e, escribible: e.escribible ?? false,
    preparados: e.preparados ?? [], cambios: e.cambios ?? [], sin_seguimiento: e.sin_seguimiento ?? [], commits: e.commits ?? [], stashes: e.stashes ?? [],
  };
}

const rutaRelevo = (d: DestinoRelevo) =>
  d.tipo === 'hilo' ? `${hilosWs(d.host, d.ws)}/${encodeURIComponent(d.id)}` : tj(d.host, d.tablero, d.id);
const hilosWs = (host: string, workspace: string) => `${base(host)}/api/workspaces/${encodeURIComponent(workspace)}/hilos`;

// ---- Acceso: vínculos entre daemons (internal/acceso, orqapi/vinculos.go) ----
export interface VinculoDTO { host: string; url: string; alcance: 'control' | 'view'; etiqueta?: string; tipo?: string; agregado: string }
export interface ConcedidoDTO { id: string; nombre: string; alcance: 'control' | 'view'; creado: string; ultimo_uso?: string }
export interface SugerenciaVinculo { url: string; host: string; version?: string }
export interface HallazgoAislamiento { clave: string; nivel: 'riesgo' | 'aviso'; texto: string; arreglo?: string }
export interface YoAcceso { clase: string; origen?: string; modo: 'enforce' | 'permissive'; host: string }

export const api = {
  /** Hilos abiertos a la vista del workspace; un daemon sin hilos (404) los da por vacíos. */
  hilosAbiertos: async (host: string, workspace: string): Promise<HiloVista[]> => {
    try {
      const l = await pedir<Partial<HiloVista>[] | null>('GET', `${hilosWs(host, workspace)}?abiertos=1`);
      return (l ?? []).map((h) => normalizarHilo(h as Partial<HiloVista> & { id: string; nombre: string }));
    } catch (e) {
      if (e instanceof ErrorAPI && e.estado === 404) return [];
      throw e;
    }
  },
  /** Hilos de la semana (abiertos, terminados y confirmados con actividad en 7 días) para la lista Sesiones. */
  hilosSemana: async (host: string, workspace: string): Promise<HiloVista[]> => {
    try {
      const l = await pedir<Partial<HiloVista>[] | null>('GET', `${hilosWs(host, workspace)}?semana=1`);
      return (l ?? []).map((h) => normalizarHilo(h as Partial<HiloVista> & { id: string; nombre: string }));
    } catch (e) {
      if (e instanceof ErrorAPI && e.estado === 404) return [];
      throw e;
    }
  },
  hilo: (host: string, workspace: string, id: string) =>
    pedir<Partial<HiloVista> & { id: string; nombre: string }>('GET', `${hilosWs(host, workspace)}/${encodeURIComponent(id)}`).then(normalizarHilo),
  /** Hoja «Nuevo · Hilo» y «+ ▾ › claude» con alcance de repo: crea el hilo y abre su sesión. */
  abrirHilo: (host: string, workspace: string, c: AbrirHilo) =>
    pedir<{ hilo: HiloVista; terminal: string }>('POST', `${hilosWs(host, workspace)}/abrir`, c).then((r) => ({ ...r, hilo: normalizarHilo(r.hilo) })),
  /** Archivar (el «cerrar» de siempre). */
  cerrarHilo: (host: string, workspace: string, id: string) => pedir<unknown>('POST', `${hilosWs(host, workspace)}/${encodeURIComponent(id)}/cerrar`, {}),
  confirmarHilo: (host: string, workspace: string, id: string) => pedir<unknown>('POST', `${hilosWs(host, workspace)}/${encodeURIComponent(id)}/confirmar`, {}),
  reabrirHilo: (host: string, workspace: string, id: string) => pedir<unknown>('POST', `${hilosWs(host, workspace)}/${encodeURIComponent(id)}/reabrir`, {}),
  ramaPropiaHilo: (host: string, workspace: string, id: string) => pedir<unknown>('POST', `${hilosWs(host, workspace)}/${encodeURIComponent(id)}/rama`, {}),
  convertirHilo: (host: string, workspace: string, id: string, c: { titulo?: string; columna?: string; rama?: 'seguir' | 'propia'; spec?: string }) =>
    pedir<{ tarjeta?: { id?: string; tablero?: string }; avisos?: string[] }>('POST', `${hilosWs(host, workspace)}/${encodeURIComponent(id)}/tarjeta`, c)
      .then((r) => ({ id: r.tarjeta?.id, tablero: r.tarjeta?.tablero, avisos: r.avisos ?? [] })),
  /** «Unir a…»: pone la sesión en el hilo (id); el hilo que se creó solo para ella se retira. */
  unirSesionAHilo: (host: string, workspace: string, sesion: string, hilo: string) =>
    pedir<unknown>('PUT', `${base(host)}/api/workspaces/${encodeURIComponent(workspace)}/sesiones/${encodeURIComponent(sesion)}/hilo`, { hilo }),
  /** Arma (y guarda) la hoja de relevo de un hilo o una tarjeta. */
  relevo: (d: DestinoRelevo) => pedir<RelevoVista>('POST', `${rutaRelevo(d)}/relevo`, {}),
  /** «Seguir con…»: lanza el agente en la misma carpeta con la hoja (la editada) como contexto de inicio. */
  seguir: (d: DestinoRelevo, cuerpo: { agente: string; hoja?: string }) =>
    pedir<ResultadoSeguir>('POST', `${rutaRelevo(d)}/seguir`, cuerpo),
  distros: () => pedir<Distro[]>('GET', '/api/distros'),
  yoAcceso: () => pedir<YoAcceso>('GET', '/api/acceso/yo'),
  aislamiento: (host: string) => pedir<HallazgoAislamiento[]>('GET', `${base(host)}/api/aislamiento`).then((l) => l ?? []),
  salirAcceso: () => pedir<{ ok: boolean }>('POST', '/api/acceso/salir'),
  vinculos: () => pedir<VinculoDTO[]>('GET', '/api/acceso/vinculos').then((l) => l ?? []),
  agregarVinculo: (codigo: string, etiqueta = '') => pedir<{ host: string; alcance: string; version: string }>('POST', '/api/acceso/vinculos', { codigo, etiqueta }),
  etiquetarVinculo: (host: string, etiqueta: string) => pedir<VinculoDTO>('PATCH', `/api/acceso/vinculos/${encodeURIComponent(host)}`, { etiqueta }),
  quitarVinculo: (host: string) => pedir<{ host: string }>('DELETE', `/api/acceso/vinculos/${encodeURIComponent(host)}`),
  sugerenciasVinculos: () => pedir<SugerenciaVinculo[]>('GET', '/api/acceso/vinculos/sugerencias').then((l) => l ?? []),
  concedidos: () => pedir<ConcedidoDTO[]>('GET', '/api/acceso/concedidos').then((l) => l ?? []),
  crearConcedido: (nombre: string, alcance: 'control' | 'view') => pedir<{ codigo: string; concedido: ConcedidoDTO }>('POST', '/api/acceso/concedidos', { nombre, alcance }),
  revocarConcedido: (id: string) => pedir<ConcedidoDTO>('DELETE', `/api/acceso/concedidos/${encodeURIComponent(id)}`),
  /** Instala amnesia en la distro o, si ya lo tiene, lo actualiza (copia el binario y reinicia su daemon: corta sus sesiones vivas). */
  instalarDistro: (nombre: string) =>
    pedir<{ host: string; puerto: number; actualizada?: boolean; vinculo?: string }>('POST', `/api/distros/${encodeURIComponent(nombre)}/instalar`, {}),
  /** Como sugerirRepos, pero en una distro que aún no tiene amnesia (lo resuelve el orquestador con wsl.exe). */
  sugerirReposDistro: (distro: string, raiz: string, nombre = '') =>
    pedir<{ raiz: string; gestionada: boolean; existe: boolean; repos: string[] }>('GET',
      `/api/distros/${encodeURIComponent(distro)}/sugerir?raiz=${encodeURIComponent(raiz)}&nombre=${encodeURIComponent(nombre)}`),
  /** Selector nativo de Windows dentro de una distro sin amnesia; devuelve la ruta de Linux. 501 = sin diálogo nativo. */
  elegirCarpetaDistro: (distro: string, inicial = '') =>
    pedir<{ ruta?: string; cancelado?: boolean }>('POST', `/api/distros/${encodeURIComponent(distro)}/elegir-carpeta`, { inicial }),
  /** Raíz propuesta (~/amnesia/<nombre> si raiz va vacía) y los repos que ya hay en ella. */
  sugerirRepos: (host: string, raiz: string, nombre = '') =>
    pedir<{ raiz: string; gestionada: boolean; existe: boolean; repos: string[] }>('GET',
      `${base(host)}/api/workspaces/sugerir?raiz=${encodeURIComponent(raiz)}&nombre=${encodeURIComponent(nombre)}`),
  /** Subdirectorios de `ruta` (el home si va vacía), siempre dentro del home del daemon. */
  carpetas: (host: string, ruta = '') =>
    pedir<ListadoCarpetas>('GET', `${base(host)}/api/fs/carpetas?ruta=${encodeURIComponent(ruta)}`),
  /** Abre el selector nativo de Windows en el daemon (puede tardar minutos). 501 = sin diálogo nativo. */
  elegirCarpeta: (host: string, inicial = '') =>
    pedir<{ ruta?: string; cancelado?: boolean }>('POST', `${base(host)}/api/fs/elegir-carpeta`, { inicial }),
  crearCarpeta: (host: string, ruta: string) =>
    pedir<{ ruta: string }>('POST', `${base(host)}/api/fs/carpetas`, { ruta }),
  crearWorkspace: (host: string, cuerpo: NuevoWorkspace) =>
    pedir<{ nombre: string; host: string; tablero: string; prefijo: string; repos: string[] }>('POST', `${base(host)}/api/workspaces`, cuerpo),
  /** Clona una url o registra un checkout que ya está bajo la raíz; el daemon recarga el workspace en caliente. */
  anadirRepo: (host: string, workspace: string, cuerpo: { url?: string; carpeta?: string; nombre?: string; papel?: 'trabajo' | 'contexto' }) =>
    pedir<{ nombre: string; repos: string[]; contexto: string[] }>('POST', `${base(host)}/api/workspaces/${encodeURIComponent(workspace)}/repos`, cuerpo),
  /** Cambia la carpeta de contexto del workspace (vacía la quita); la heredan las sesiones nuevas o retomadas. */
  fijarContexto: (host: string, workspace: string, cuerpo: { carpeta: string; memoria_compartida: boolean }) =>
    pedir<{ carpeta_contexto?: string; memoria_compartida?: boolean }>('PUT', `${base(host)}/api/workspaces/${encodeURIComponent(workspace)}/contexto`, cuerpo),
  /** Carpetas candidatas según desde dónde se abre claude (no aplica nada). */
  sugerirContexto: (host: string, workspace: string) =>
    pedir<{ sugerencias: CandidataContexto[] }>('GET', `${base(host)}/api/workspaces/${encodeURIComponent(workspace)}/contexto/sugerencias`)
      .then((r) => r.sugerencias ?? []),
  tablero: (host: string, tablero: string) => pedir<TableroDetalle>('GET', t(host, tablero)),
  tarjetas: (host: string, tablero: string) => pedir<TarjetaResumen[]>('GET', `${t(host, tablero)}/tarjetas`),
  // Go serializa las listas vacías como null: se normalizan aquí para que ninguna vista reviente.
  tarjeta: (host: string, tablero: string, id: string) => pedir<Tarjeta>('GET', tj(host, tablero, id)).then((t) => ({
    ...t, spec: t.spec ?? [], bitacora: t.bitacora ?? [], decisiones: t.decisiones ?? [], problemas: t.problemas ?? [],
    sesiones: t.sesiones ?? [], repos: t.repos ?? [], etiquetas: t.etiquetas ?? [],
  })),
  /** Subtareas de una tarjeta, con lo que su daemon sabe en vivo de ellas; un daemon antiguo no las trae (vacío). */
  hijas: (host: string, tablero: string, id: string): Promise<HijaVista[]> =>
    pedir<{ hijas?: Partial<HijaVista>[] | null }>('GET', tj(host, tablero, id)).then((d) => (d.hijas ?? []).map((h) => ({
      titulo: '', estado: '', bloqueada: false, hecha: false, ...h, archivos: h.archivos ?? [], comparte: h.comparte ?? [],
    }) as HijaVista)),
  /** Consulta ya los PRs de la rama (gh) y actualiza PRs y despliegue; un daemon antiguo da 404. */
  refrescarPRs: (host: string, tablero: string, id: string) =>
    pedir<{ consultado: boolean; cambio: boolean; avisos?: string[] }>('POST', `${tj(host, tablero, id)}/prs`, {}),
  /** Integra la subtarea en su madre (git merge --no-ff en el worktree de la madre); solo una persona. */
  integrar: (host: string, tablero: string, id: string) => pedir<ResultadoIntegrar>('POST', `${tj(host, tablero, id)}/integrar`, {}),
  /** «Pasar el conflicto a un agente»: arma el relevo de la madre con los archivos en conflicto. */
  integrarRelevo: (host: string, tablero: string, id: string) => pedir<RelevoVista>('POST', `${tj(host, tablero, id)}/integrar/relevo`, {}),
  /** Crea una subtarea (tarjeta hija) de `padre`; la madre lo anota en su bitácora. */
  crearSubtarea: (host: string, tablero: string, padre: string, cuerpo: { titulo: string; spec?: string }) =>
    pedir<Tarjeta>('POST', `${tj(host, tablero, padre)}/subtareas`, cuerpo),
  crearTarjeta: (host: string, tablero: string, cuerpo: {
    titulo: string; estado?: string; responsable?: string; spec?: string; motivo?: string;
    origen?: { tipo: string; url?: string }; etiquetas?: string[];
  }) => pedir<Tarjeta>('POST', `${t(host, tablero)}/tarjetas`, { origen: { tipo: 'manual' }, ...cuerpo }),
  accion: (host: string, tablero: string, id: string, accion: string, cuerpo: unknown) =>
    pedir<{ ok: boolean; avisos: string[] }>('POST', `${tj(host, tablero, id)}/${accion}`, cuerpo),
  mover: (host: string, tablero: string, id: string, a: string) => api.accion(host, tablero, id, 'mover', { a }),
  campo: (host: string, tablero: string, id: string, campo: string, valor: unknown) =>
    api.accion(host, tablero, id, 'campo', { campo, valor }),
  subirAdjunto: async (host: string, ws: string, imagen: Blob): Promise<Adjunto> => {
    const r = await fetch(`${base(host)}/api/workspaces/${encodeURIComponent(ws)}/adjuntos`, { method: 'POST', headers: { 'Content-Type': imagen.type || 'application/octet-stream' }, body: imagen });
    const j = await r.json().catch(() => ({})) as Adjunto & { error?: string };
    if (!r.ok) throw new ErrorAPI(r.status, j.error ?? r.statusText);
    return j;
  },
  urlAdjunto: (host: string, ws: string, nombre: string) => `${base(host)}/api/workspaces/${encodeURIComponent(ws)}/adjuntos/${encodeURIComponent(nombre)}`,
  transcribirAdjunto: (host: string, ws: string, nombre: string) =>
    pedir<{ texto: string }>('POST', `${base(host)}/api/workspaces/${encodeURIComponent(ws)}/adjuntos/${encodeURIComponent(nombre)}/transcribir`, {}),
  /** Muda la tarjeta a otro repo: worktree nuevo y sesión nueva con traspaso. 409 + `sin_commit` si el worktree que deja tiene cambios. */
  cambiarRepo: (host: string, tablero: string, id: string, cuerpo: { repo: string; rama?: string; base?: string; confirmar?: boolean }) =>
    pedir<ResultadoMover>('POST', `${tj(host, tablero, id)}/repo`, cuerpo),
  trabajar: (host: string, tablero: string, id: string, cuerpo: { repo?: string; base?: string; rama?: string; tipo?: string; slug?: string; modelo?: string } = {}) =>
    pedir<{ terminal: string; worktree: string; rama: string; puerto: number; retomada: boolean; existia: boolean }>(
      'POST', `${tj(host, tablero, id)}/trabajar`, cuerpo),
  /** Tipo y rama sugeridos para un título/spec (IA con respaldo heurístico). `tipo` fuerza el tipo; `id` (el de la tarjeta) hace que `rama` sea exactamente la que se creará. */
  sugerirRama: (host: string, tablero: string, cuerpo: { titulo: string; spec?: string; repo?: string; tipo?: string; id?: string }) =>
    pedir<SugerenciaRama>('POST', `${t(host, tablero)}/sugerir-rama`, cuerpo),
  archivos: (r: RefSup, dir: string) =>
    pedir<ListadoArchivos>('GET', `${sup(r)}/archivos?dir=${q(dir)}`),
  archivo: (r: RefSup, ruta: string) =>
    pedir<ContenidoArchivo>('GET', `${sup(r)}/archivo?ruta=${q(ruta)}`),
  /** `crear` crea las carpetas que falten (soltar archivos con su estructura). */
  guardarArchivo: (r: RefSup, ruta: string, contenido: string, crear = false) =>
    pedir<{ ok: boolean }>('PUT', `${sup(r)}/archivo?ruta=${q(ruta)}${crear ? '&crear=1' : ''}`, { contenido }),
  crearArchivo: (r: RefSup, ruta: string, tipo: 'dir' | 'archivo') =>
    pedir<{ ok: boolean }>('POST', `${sup(r)}/archivo?ruta=${q(ruta)}&tipo=${tipo}`),
  buscarArchivos: (r: RefSup, texto: string, max = 200) =>
    pedir<{ resultados: Coincidencia[] }>('GET', `${sup(r)}/buscar?q=${q(texto)}&max=${max}`),
  /** Persona y host del daemon local. */
  yo: () => pedir<{ persona: string; host: string; persona_por_defecto?: boolean }>('GET', '/api/yo'),
  /** Para el daemon y lo vuelve a arrancar (aplica lo que config.yaml solo lee al arrancar). */
  reiniciarDaemon: (host = '') => pedir<{ ok: boolean }>('POST', `${base(host)}/api/daemon/reiniciar`, {}),
  /** Versión instalada y la última publicada (internal/actualizacion); un daemon antiguo da 404. */
  actualizacion: () => pedir<EstadoActualizacion>('GET', '/api/actualizacion'),
  /** El daemon responde (tras un reinicio); `inicio` cambia en cada arranque. */
  salud: (host = '') => pedir<{ ok: boolean; inicio?: string }>('GET', `${base(host)}/healthz`),
  git: (r: RefSup) =>
    pedir<Partial<EstadoGit>>('GET', `${sup(r)}/git`).then(normalizarGit)
    .then((e) => ({ ...e, preparados: e.preparados ?? [], cambios: e.cambios ?? [], sin_seguimiento: e.sin_seguimiento ?? [], commits: e.commits ?? [] })),
  diffGit: (r: RefSup, ruta: string, commit = '', preparado = false) =>
    pedir<DiffGit>('GET', `${sup(r)}/git/diff?ruta=${q(ruta)}${commit ? `&commit=${q(commit)}` : ''}${preparado ? '&preparado=1' : ''}`),
  terminales: (host: string, tarjeta?: string, signal?: AbortSignal) =>
    pedir<Terminal[]>('GET', `${base(host)}/api/terminales${tarjeta ? `?tarjeta=${encodeURIComponent(tarjeta)}` : ''}`, undefined, signal),
  interfaces: (host: string, tablero: string, id: string) =>
    pedir<{ interfaces: InterfazWeb[] | null }>('GET', `${tj(host, tablero, id)}/interfaces`).then((r) => r.interfaces ?? []),
  // ---- Arena (P10) ----
  entorno: (host: string, tablero: string, id: string) => pedir<Entorno>('GET', `${tj(host, tablero, id)}/entorno`),
  /** levantar = up · parar = down (conserva los datos) · destruir = destroy (borra datos y nombre). */
  cicloEntorno: (host: string, tablero: string, id: string, accion: 'up' | 'down' | 'destroy', repo?: string) =>
    pedir<Entorno>('POST', `${tj(host, tablero, id)}/entorno/${accion}`, accion === 'up' && repo ? { repo } : {}),
  logsEntorno: (host: string, tablero: string, id: string, desde = 0, limite = 500) =>
    pedir<LogsEntorno>('GET', `${tj(host, tablero, id)}/entorno/logs?limite=${limite}${desde ? `&desde=${desde}` : ''}`),
  ultimaPeticion: (host: string, tablero: string, id: string) =>
    pedir<{ peticiones: PeticionVista[] | null }>('GET', `${tj(host, tablero, id)}/entorno/inspector/peticiones?limite=1`).then((r) => r.peticiones?.[0]),
  receta: (host: string, ws: string, repo: string) =>
    pedir<RespuestaReceta>('GET', `${base(host)}/api/workspaces/${encodeURIComponent(ws)}/entornos/${encodeURIComponent(repo)}/manifiesto`),
  /** Guarda la receta propia del workspace para ese repo (nunca escribe en el repo). */
  guardarReceta: (host: string, ws: string, repo: string, r: Receta) =>
    pedir<RespuestaReceta>('PUT', `${base(host)}/api/workspaces/${encodeURIComponent(ws)}/entornos/${encodeURIComponent(repo)}/manifiesto`, r),
  commitGit: (r: RefSup, hash: string) =>
    pedir<DetalleCommitGit>('GET', `${sup(r)}/git/commit?hash=${q(hash)}`),
  accionGit: (r: RefSup, a: AccionGit) =>
    pedir<{ salida: string }>('POST', `${sup(r)}/git/accion`, a),
  preguntaGit: (r: RefSup) =>
    pedir<{ pregunta: PreguntaGit | null }>('GET', `${sup(r)}/git/pregunta`),
  responderGit: (r: RefSup, cuerpo: { id: string; respuesta?: string; cancelar?: boolean }) =>
    pedir<{ ok: boolean }>('POST', `${sup(r)}/git/pregunta`, cuerpo),
  abrirShellTarjeta: (host: string, tablero: string, id: string) => pedir<Terminal>('POST', `${tj(host, tablero, id)}/shells`, {}),
  abrirShell: (host: string, dir?: string, shell?: string) =>
    pedir<Terminal>('POST', `${base(host)}/api/terminales`, { ...(dir ? { dir } : {}), ...(shell ? { shell } : {}) }),
  /** claude u opencode sueltos en la shell (sin sesión ni hilo de amnesia): lo que abre la Terminal general. */
  abrirAgenteSuelto: (host: string, agente: 'claude' | 'opencode', dir?: string) =>
    pedir<Terminal>('POST', `${base(host)}/api/terminales`, { agente, ...(dir ? { dir } : {}) }),
  /** Shells disponibles en el host y si sirve el asistente (solo el orquestador). */
  /** Hosts conocidos por el orquestador (peers) con su estado y versión. */
  hosts: () => pedir<HostConocido[]>('GET', '/api/hosts').then((l) => l ?? []),
  /** Herramientas externas detectadas en un host (pm, docker, kip…) y la config que rige. */
  /** Con workspace, la configuración efectiva de ese workspace (y su GitHub); con refrescar, sondea de nuevo. */
  integraciones: (host: string, workspace?: string, refrescar = false) => {
    const q = new URLSearchParams();
    if (workspace) q.set('workspace', workspace);
    if (refrescar) q.set('refrescar', '1');
    const qs = q.toString();
    return pedir<VistaIntegraciones>('GET', `${base(host)}/api/integraciones${qs ? `?${qs}` : ''}`);
  },
  /** Shell de la Terminal general con «gh auth login» escrito, en el entorno del workspace (su GH_CONFIG_DIR). */
  loginGitHub: (host: string, workspace?: string) =>
    pedir<Terminal>('POST', `${base(host)}/api/terminales`, { gh_login: true, ...(workspace ? { workspace } : {}) }),
  /** Memoria del workspace: se guarda al momento (campo a campo sobre lo del yaml del workspace). */
  configMemoria: (host: string, ws: string) => pedir<ConfigMemoria>('GET', `${base(host)}/api/workspaces/${encodeURIComponent(ws)}/memoria/config`),
  guardarConfigMemoria: (host: string, ws: string, c: Partial<ConfigMemoria>) =>
    pedir<ConfigMemoria>('PUT', `${base(host)}/api/workspaces/${encodeURIComponent(ws)}/memoria/config`, c),
  /** Ajustes de config.yaml (se aplican al reiniciar el daemon) y del yaml del workspace (al momento). null = volver al defecto. */
  ajustesHost: (host: string) => pedir<VistaAjustes>('GET', `${base(host)}/api/config`),
  cambiarAjustesHost: (host: string, cambios: Record<string, ValorAjuste | null>) => pedir<VistaAjustes>('PATCH', `${base(host)}/api/config`, { cambios }),
  ajustesWorkspace: (host: string, ws: string) => pedir<VistaAjustes>('GET', `${base(host)}/api/workspaces/${encodeURIComponent(ws)}/config`),
  cambiarAjustesWorkspace: (host: string, ws: string, cambios: Record<string, ValorAjuste | null>) =>
    pedir<VistaAjustes>('PATCH', `${base(host)}/api/workspaces/${encodeURIComponent(ws)}/config`, { cambios }),
  perfiles: (host: string) => pedir<{ shells: PerfilShell[]; asistente: boolean }>('GET', `${base(host)}/api/terminales/perfiles`),
  /** Claude con el MCP del asistente (ve el foco de la interfaz). Solo en el orquestador. */
  abrirAsistente: () => pedir<Terminal>('POST', '/api/terminales', { asistente: true }),
  /** Claude del workspace (sin repo ni tarjeta): abre en su carpeta de contexto, o en la raíz si no tiene. */
  sesionWorkspace: (host: string, workspace: string) =>
    pedir<{ terminal: string; sesion: { dir: string } }>('POST', `${base(host)}/api/sesiones`, { workspace }),
  /** Sesiones vivas de su mismo workspace a las que se puede mandar la salida de la terminal. */
  destinosMandar: (host: string, terminal: string) =>
    pedir<{ destinos: DestinoMandar[] | null }>('GET', `${base(host)}/api/terminales/${q(terminal)}/destinos`).then((r) => r.destinos ?? []),
  /** Manda la salida recortada de la terminal a la sesión `destino`; le llega con su siguiente mensaje. */
  mandarTerminal: (host: string, terminal: string, cuerpo: { destino: string; cuanto?: string }) =>
    pedir<MandadoRes>('POST', `${base(host)}/api/terminales/${q(terminal)}/mandar`, cuerpo),
  cerrarTerminal: (host: string, id: string, forzar = false) =>
    pedir<unknown>('DELETE', `${base(host)}/api/terminales/${encodeURIComponent(id)}${forzar ? '?forzar=1' : ''}`),
  despertar: (host: string) => pedir<unknown>('POST', `/api/hosts/${encodeURIComponent(host)}/despertar`),
  /** Sube una imagen pegada en la terminal; devuelve la ruta donde quedó en su host. */
  subirImagen: async (host: string, id: string, imagen: Blob): Promise<string> => {
    const r = await fetch(`${base(host)}/api/terminales/${encodeURIComponent(id)}/imagen`, {
      method: 'POST', headers: { 'Content-Type': imagen.type || 'application/octet-stream' }, body: imagen,
    });
    const json = await r.json().catch(() => undefined);
    if (!r.ok) throw new ErrorAPI(r.status, json?.error ?? r.statusText);
    return (json as { ruta: string }).ruta;
  },
  terminalWS: (host: string, id: string) => wsURL(`${base(host)}/api/terminales/${encodeURIComponent(id)}/ws`),
};
