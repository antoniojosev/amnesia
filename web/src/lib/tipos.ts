// Tipos de la API del daemon (espejo de los DTO de Go). Nombres JSON tal cual.

export type EstadoHost = 'despierto' | 'dormido' | 'inaccesible';
export type EstadoAgente = 'preparando' | 'trabajando' | 'te-necesita' | 'idle' | 'falló' | 'terminada';
export type Necesita = 'pregunta' | 'permiso' | 'aprobacion' | 'cierre-fallo';

export interface Diff { anadidas: number; quitadas: number; archivos: number }

export interface TarjetaResumen {
  /** Estado del PR de la rama al día (refresco de fondo del daemon): checks y revisión. */
  pr_estado?: { numero: number; estado: string; checks: 'ok' | 'falla' | 'corriendo' | 'ninguno'; decision: string };
  id: string;
  titulo: string;
  estado: string; // columna
  responsable?: string;
  bloqueada: boolean;
  tipo: string;
  actualizada: string;
  spec_version: number;
  casillas_pendientes: number;
  casillas_total?: number;
  repo?: string;
  rama?: string;
  base?: string;
  prioridad?: string;
  etiquetas?: string[];
  diff?: Diff | null;
  puerto?: number;
  /** Tarjeta madre si esta es una subtarea; ausente en un daemon antiguo. */
  padre?: string;
  /** Cuántas subtareas tiene y cuántas están en una columna de rol hecho. */
  hijas?: number;
  hijas_hechas?: number;
}

export interface Sesion {
  id: string;
  agente: string;
  tablero: string;
  tarjeta: string;
  terminal: string;
  worktree: string;
  estado: EstadoAgente;
  desde: string;
  motivo?: string;
  necesita?: Necesita;
  spec_vista: number;
  tocado: boolean;
}

export interface WorkspaceDTO {
  /** Rango de puertos reservable [desde, hasta] (ausente = sin rango propio). */
  puertos?: [number, number];
  /** general_access efectivo: lo que el asistente de la Terminal general puede hacer en él. */
  general_access?: 'full' | 'delegate' | 'view' | 'none';
  nombre: string;
  host: string;
  raiz: string;
  repos: string[];
  contexto: string[];
  tablero: string;
  prefijo: string;
  identidad_propia: boolean;
  avisos?: Record<string, AvisoRepo>; // repos en los que no se pueden crear worktrees
  carpeta_contexto?: string; // la heredan todas sus sesiones
  memoria_compartida?: boolean;
  contexto_perdido?: boolean; // la carpeta configurada ya no existe
  entorno_shell?: 'heredar' | 'lista' | 'nada'; // qué reciben sus terminales del entorno de la shell
  problema_shell?: string; // por qué no lo están recibiendo (vacío = bien)
}

export type AvisoRepo = 'sin-git' | 'sin-commits';

// Texto corto (etiqueta) y largo (title) de un repo sin worktrees posibles.
export const textoAvisoRepo = (a: AvisoRepo) => a === 'sin-git'
  ? { corto: 'sin git', largo: 'La carpeta no es un repo git: las tarjetas se trabajan directamente en ella, sin worktree ni rama.' }
  : { corto: 'sin commits', largo: 'El repo aún no tiene commits: las tarjetas se trabajan en su carpeta, sin worktree ni rama. Haz el primer commit para usar worktrees.' };

export interface TableroCache {
  id: string;
  nombre: string;
  prefijo: string;
  cursor: number;
  tarjetas: TarjetaResumen[];
}

export interface Host {
  host: string;
  url: string;
  distro?: string;
  version?: string;
  propio: boolean;
  estado: EstadoHost;
  visto?: string;
  error?: string;
  tableros: TableroCache[];
  sesiones: Sesion[];
  workspaces?: WorkspaceDTO[];
  /** Nombre para mostrar (vacío = host). */
  etiqueta?: string;
  /** Tipo de entorno: wsl, linux, darwin, windows. */
  tipo?: string;
  /** Se le habla por un vínculo (otro usuario, otra distro…) y con qué alcance. */
  vinculado?: boolean;
  alcance?: 'control' | 'view';
}

export interface HostResumen {
  host: string;
  distro?: string;
  propio: boolean;
  estado: EstadoHost;
  visto?: string;
  visto_hace?: string;
  version?: string;
  error?: string;
}

export interface Mesa {
  generada: string;
  hosts: HostResumen[];
  contadores: Record<string, number>;
}

// ---- Tarjeta completa (domain.Tarjeta) ----

export interface Autor { tipo: 'persona' | 'agente' | 'commit' | 'sistema'; id: string; persona?: string }
export interface Casilla { texto: string; marcada: boolean }
export interface SpecVersion {
  version: number; que: string; hecho_cuando: Casilla[];
  origen: { tipo: string; url?: string }; motivo?: string; ts: string; autor: Autor;
}
export interface Entrada { ts: string; autor: Autor; texto: string }
export interface Decision { ts: string; autor: Autor; que: string; por_que: string; alternativas?: string[] }
export interface SesionTarjeta { agente: string; id: string; host?: string; terminal?: string; inicio: string; fin?: string; resultado?: string }
/** Un PR detectado de la rama (lo escribe el daemon al consultar gh). */
export interface PRDetectado { numero: number; base: string; estado: 'abierto' | 'fusionado' | 'cerrado'; fusionado?: string }
export interface RepoTrabajo { repo: string; rama?: string; base?: string; worktree?: string; prs?: { qa?: number; main?: number[]; detalle?: PRDetectado[] } }

export interface Tarjeta {
  id: string;
  tablero: string;
  titulo: string;
  estado: string;
  responsable?: string;
  prioridad?: string;
  etiquetas?: string[];
  origen: { tipo: string; url?: string };
  tipo: string;
  repos?: RepoTrabajo[];
  entorno: { tipo?: string; slug?: string; url?: string; estado?: string };
  despliegue: { qa?: string; prod?: string };
  bloqueada: boolean;
  espera_a?: string[];
  spec: SpecVersion[];
  bitacora: Entrada[];
  decisiones: Decision[];
  problemas: Entrada[];
  sesiones: SesionTarjeta[];
  cierre?: '' | 'pendiente' | 'hecho' | 'falló';
  sin_contexto?: boolean; // la tarjeta no hereda la carpeta de contexto del workspace
  /** Anotaciones del agente tal cual las guarda el daemon (domain.RawAnot); el modelo de `datos` es de lib/anotaciones. */
  anotaciones?: { ts: string; autor: Autor; datos: unknown }[];
  padre?: string; // es una subtarea de esa tarjeta
  estado_desde: string;
  creada: string;
  actualizada: string;
}

/** Una subtarea tal como la ve su madre (GET de la tarjeta madre, «hijas»). */
export interface HijaVista {
  id: string;
  titulo: string;
  estado: string; // columna
  responsable?: string;
  bloqueada: boolean;
  rama?: string;
  hecha: boolean;
  /** Estado del agente de la hija en el daemon (trabajando, te-necesita, idle, falló…); ausente = sin sesión. */
  agente?: string;
  /** Lo que el sensor sabe de la terminal de la hija; ausente = sin terminal viva. */
  sensor?: EstadoTerminal;
  /** Archivos que su agente fue a escribir, relativos a su worktree. */
  archivos: string[];
  /** Archivos que otra subtarea de la misma madre también toca. */
  comparte?: { archivo: string; con: string[] }[];
}

export interface Columna { id: string; nombre: string; rol?: string }

/** Roles de columna vigentes (inglés). Los tableros viejos traen los de la derecha. */
export const ROL = { enCurso: 'in-progress', revision: 'review', hecho: 'done', descartada: 'discarded' } as const;
const ROLES_VIEJOS: Record<string, string> = { 'en-curso': ROL.enCurso, revision: ROL.revision, hecho: ROL.hecho, descartada: ROL.descartada };
/** Normaliza un rol: traduce los valores viejos y deja los demás. */
export const rolDe = (c?: { rol?: string }) => { const r = (c?.rol ?? '').toLowerCase(); return ROLES_VIEJOS[r] ?? r; };
export interface TableroDetalle { id: string; prefijo: string; nombre: string; columnas: Columna[]; personas: string[]; cursor: number }

export interface Terminal {
  id: string; tarjeta?: string; workspace?: string; cmd: string[]; dir: string; pid: number;
  inicio: string; clientes: number; viva: boolean; codigo: number;
  /** Lo que el sensor sabe de la terminal; ausente en un daemon antiguo. */
  estado?: EstadoTerminal;
}

/** Señales de una terminal: agente (OSC 7501), proceso en primer plano y título. */
export interface EstadoTerminal {
  agente: '' | 'idle' | 'working' | 'blocked' | 'done';
  app?: string; motivo?: string; detalle?: string;
  comando: string; fase?: 'corriendo' | 'termino'; codigo?: number; largo?: boolean;
  titulo?: string; campana?: string; desde: string;
}

// ---- «Mandar a…»: la salida de una terminal a otra sesión viva de su workspace ----

/** Una sesión viva a la que se le puede mandar la salida (GET /api/terminales/{id}/destinos). */
export interface DestinoMandar {
  /** Lo que se pasa a mandar: la sesión o, en un agente abierto a mano, su terminal. */
  id: string;
  agente: string;
  terminal?: string;
  tarjeta?: string;
  /** Qué hace ahora (trabajando, te-necesita, idle…); vacío en un agente abierto a mano. */
  estado?: string;
  manual?: boolean;
}

/** Lo que responde POST /api/terminales/{id}/mandar. */
export interface MandadoRes { destino: DestinoMandar; terminal: string; cuanto: string; comandos: number }

// ---- Permisos de los agentes decididos desde la interfaz ----

/** Lo que un agente pide hacer y espera que decidas. `detalle` es el comando o el diff completo. */
export interface PermisoAgente {
  id: string;
  sesion: string;
  terminal?: string;
  workspace?: string;
  tarjeta?: string;
  agente: string;
  herramienta: string;
  detalle: string;
  truncado?: boolean;
  /** Patrón de «permisos.destructivos» con el que coincide: ese pedido pregunta siempre. */
  destructivo?: string;
  /** `contexto` en la confirmación de dar contexto a un host remoto (pregunta de la terminal); `pregunta` cuando el agente pregunta con opciones; vacío en un permiso de herramienta. */
  tipo?: string;
  /** Las preguntas, solo con `tipo: 'pregunta'`. */
  preguntas?: PreguntaAgente[];
  /** El host, contenedor o pod al que sale la terminal (solo con `tipo: 'contexto'`). */
  destino?: string;
  /** El programa que lleva a `destino` (ssh, docker…): el «siempre» vale para el par programa+destino. */
  programa?: string;
  fecha: string;
}

/** Un «siempre»: esa herramienta, en esa sesión, sin preguntar (menos lo destructivo). */
export interface ReglaPermiso {
  id: string;
  sesion: string;
  terminal?: string;
  workspace?: string;
  herramienta: string;
  /** `contexto`: «siempre dar contexto a ese host» (no depende de una sesión ni de una terminal). */
  tipo?: string;
  destino?: string;
  programa?: string;
  desde: string;
}

/** Lo que manda `/api/permisos/ws` de un host (también GET /api/permisos). */
export interface VistaPermisos {
  pendientes: PermisoAgente[];
  reglas: ReglaPermiso[];
  espera_s: number;
  /** Patrones que siempre preguntan, por workspace; la clave «» es la lista general. */
  destructivos: Record<string, string[]>;
}

export type DecisionPermiso = 'aprobar' | 'rechazar' | 'siempre' | 'responder' | 'terminal';

/** Una pregunta con opciones del agente (AskUserQuestion): se contesta, no se aprueba. */
export interface PreguntaAgente { texto: string; cabecera?: string; opciones: { etiqueta: string; descripcion?: string }[]; multiple?: boolean }
