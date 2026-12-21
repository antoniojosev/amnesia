// Store de datos: la foto completa del orquestador (/api/foto/ws) y lo que se
// deriva de ella. Solo lectura: las escrituras van por api.ts y vuelven por aquí.
import { createMemo, createRoot, createSignal } from 'solid-js';
import { createStore, reconcile } from 'solid-js/store';
import { fijarHostPropio, wsURL } from './api';
import type { AvisoRepo, Host, HostResumen, Sesion, TarjetaResumen, WorkspaceDTO } from './tipos';

export interface Foto { generada: string; hosts: Host[]; resumen: HostResumen[] }

/** Estado visual del agente tal como lo usa el diseño. */
export type Ag = 'need' | 'work' | 'review' | 'idle' | 'done' | 'fail' | 'blocked' | 'none';
/** Grupo de la Mesa. */
export type Grupo = 'need' | 'work' | 'review' | 'idle' | 'done' | null;

export interface Workspace {
  clave: string; // prefijo del tablero: PER, NUB, LS…
  nombre: string;
  color: string;
  host: string;
  hostEstado: HostResumen['estado'];
  vistoHace?: string;
  distro?: string;
  tablero: string;
  raiz: string;
  repos: string[];
  contexto: string[];
  identidadPropia: boolean;
  avisos: Record<string, AvisoRepo>;
  carpetaContexto: string; // '' = sin carpeta de contexto
  memoriaCompartida: boolean;
  contextoPerdido: boolean;
  problemaShell: string; // '' = sus terminales reciben el entorno de la shell (o no lo piden)
  columnas?: string[]; // se rellena al abrir el tablero
}

export interface TarjetaVista extends TarjetaResumen {
  host: string;
  tablero: string;
  ws: string; // clave del workspace
  sesion?: Sesion;
  ag: Ag;
  grupo: Grupo;
  gris: boolean; // host no despierto: dato de la última foto
  /** Cambio entre workspaces al que pertenece (en la API, «grupo» de la tarjeta; aquí «grupo» es el de atención). */
  cambio?: { id: string; titulo?: string };
}

// «personal» tiene color propio; el resto sale de una paleta estable según el nombre.
const COLORES: Record<string, string> = { personal: '#8d929b' };
const PALETA = ['#d59a6a', '#6fb0d8', '#c27fb4', '#9fbf6b', '#d4c06a'];
export function colorWorkspace(nombre: string): string {
  if (COLORES[nombre]) return COLORES[nombre];
  let h = 0;
  for (const c of nombre) h = (h * 31 + c.charCodeAt(0)) >>> 0;
  return PALETA[h % PALETA.length];
}

export const GLIFO: Record<Ag, [string, string]> = {
  need: ['●', 'var(--atencion)'], work: ['◐', 'var(--trabajando)'], review: ['◔', 'var(--otro)'], idle: ['○', 'var(--texto-meta)'],
  done: ['✓', 'var(--ok)'], fail: ['✕', 'var(--error)'], blocked: ['■', 'var(--texto-2)'], none: ['·', 'var(--texto-apagado)'],
};
export const ORDEN_ATENCION: Grupo[] = ['need', 'work', 'review', 'idle', 'done'];

const esRevision = (col: string) => col === 'revision' || col === 'revisión';
const esHecho = (col: string) => col === 'hecho';
function esHoy(iso: string) {
  const d = new Date(iso), h = new Date();
  return d.getFullYear() === h.getFullYear() && d.getMonth() === h.getMonth() && d.getDate() === h.getDate();
}

export function clasificar(t: TarjetaResumen, s?: Sesion): { ag: Ag; grupo: Grupo } {
  switch (s?.estado) {
    case 'te-necesita': return { ag: 'need', grupo: 'need' };
    case 'falló': return { ag: 'fail', grupo: 'need' };
    case 'trabajando': case 'preparando': return { ag: 'work', grupo: 'work' };
    case 'idle': return { ag: 'idle', grupo: 'idle' };
  }
  if (t.bloqueada) return { ag: 'blocked', grupo: null };
  if (esRevision(t.estado)) return { ag: 'review', grupo: 'review' };
  if (esHecho(t.estado)) return { ag: 'done', grupo: esHoy(t.actualizada) ? 'done' : null };
  return { ag: 'none', grupo: null };
}

function crear() {
  const [foto, setFoto] = createStore<Foto>({ generada: '', hosts: [], resumen: [] });
  const [conectado, setConectado] = createSignal(false);

  let intento = 0;
  const conectar = () => {
    const ws = new WebSocket(wsURL('/api/foto/ws'));
    ws.onopen = () => { intento = 0; setConectado(true); };
    ws.onmessage = (e) => {
      const f = JSON.parse(e.data) as Foto;
      const propio = f.hosts.find((h) => h.propio);
      if (propio) fijarHostPropio(propio.host);
      setFoto(reconcile(f, { key: 'host', merge: true }));
    };
    ws.onclose = () => {
      setConectado(false);
      setTimeout(conectar, Math.min(5000, 300 * 2 ** intento++));
    };
  };
  conectar();

  // Repos recién añadidos desde la UI: se ven al instante, sin esperar a la siguiente foto.
  const [anadidos, setAnadidos] = createStore<Record<string, { trabajo?: string[]; contexto?: string[] }>>({});
  const unir = (a: string[] | undefined, b: string[] | undefined) => [...(a ?? []), ...(b ?? []).filter((x) => !(a ?? []).includes(x))];
  const repoAnadido = (host: string, nombre: string, repo: string, papel: 'trabajo' | 'contexto') => {
    const k = `${host}\0${nombre}`;
    setAnadidos(k, papel, unir(anadidos[k]?.[papel], [repo]));
  };

  // Carpeta de contexto recién cambiada desde la UI: se ve al instante.
  const [contextos, setContextos] = createStore<Record<string, { carpeta: string; memoria: boolean }>>({});
  const contextoFijado = (host: string, nombre: string, carpeta: string, memoria: boolean) =>
    setContextos(`${host}\0${nombre}`, { carpeta, memoria });

  const hostPropio = createMemo(() => foto.hosts.find((h) => h.propio)?.host ?? '');

  const workspaces = createMemo<Workspace[]>(() => {
    const out: Workspace[] = [];
    for (const h of foto.hosts) {
      const res = foto.resumen.find((r) => r.host === h.host);
      const conWs = new Set<string>();
      for (const w of h.workspaces ?? ([] as WorkspaceDTO[])) {
        conWs.add(w.tablero);
        out.push({
          clave: w.prefijo || w.tablero.toUpperCase(), nombre: w.nombre, color: colorWorkspace(w.nombre),
          host: h.host, hostEstado: h.estado, vistoHace: res?.visto_hace, distro: h.distro,
          tablero: w.tablero, raiz: w.raiz, identidadPropia: w.identidad_propia, avisos: w.avisos ?? {}, problemaShell: w.problema_shell ?? '',
          repos: unir(w.repos, anadidos[`${h.host}\0${w.nombre}`]?.trabajo), contexto: unir(w.contexto, anadidos[`${h.host}\0${w.nombre}`]?.contexto),
          ...(() => {
            const c = contextos[`${h.host}\0${w.nombre}`];
            return c
              ? { carpetaContexto: c.carpeta, memoriaCompartida: c.memoria, contextoPerdido: false }
              : { carpetaContexto: w.carpeta_contexto ?? '', memoriaCompartida: !!w.memoria_compartida, contextoPerdido: !!w.contexto_perdido };
          })(),
        });
      }
      // Tableros sin workspace en ese host (p. ej. importados): se ven igual, sin repos.
      for (const t of h.tableros ?? []) {
        if (conWs.has(t.id)) continue;
        out.push({
          clave: t.prefijo, nombre: t.nombre || t.id, color: colorWorkspace(t.nombre || t.id),
          host: h.host, hostEstado: h.estado, vistoHace: res?.visto_hace, distro: h.distro,
          tablero: t.id, raiz: '', repos: [], contexto: [], identidadPropia: true, avisos: {}, problemaShell: '',
          carpetaContexto: '', memoriaCompartida: false, contextoPerdido: false,
        });
      }
    }
    return out;
  });

  const tarjetas = createMemo<TarjetaVista[]>(() => {
    const out: TarjetaVista[] = [];
    const wsPor = new Map(workspaces().map((w) => [`${w.host}\0${w.tablero}`, w.clave]));
    for (const h of foto.hosts) {
      const ultima = new Map<string, Sesion>();
      for (const s of h.sesiones ?? []) {
        const k = `${s.tablero}\0${s.tarjeta}`;
        const prev = ultima.get(k);
        if (!prev || s.desde > prev.desde) ultima.set(k, s);
      }
      for (const tb of h.tableros ?? []) {
        for (const t of tb.tarjetas ?? []) {
          const s = ultima.get(`${tb.id}\0${t.id}`);
          const cambio = (t as { grupo?: { id: string; titulo?: string } }).grupo;
          out.push({
            ...t, host: h.host, tablero: tb.id, ws: wsPor.get(`${h.host}\0${tb.id}`) ?? tb.prefijo,
            sesion: s, ...clasificar(t, s), gris: h.estado !== 'despierto',
            cambio: cambio && typeof cambio === 'object' && cambio.id ? cambio : undefined,
          });
        }
      }
    }
    return out;
  });

  const porWs = (clave: string) => tarjetas().filter((t) => t.ws === clave);
  const necesitan = (clave?: string) =>
    tarjetas().filter((t) => t.grupo === 'need' && (!clave || t.ws === clave)).length;

  return { foto, conectado, hostPropio, repoAnadido, contextoFijado, workspaces, tarjetas, porWs, necesitan };
}

export const datos = createRoot(crear);

/** Ordena por atención (estable): need, work, review, idle, done, resto. */
export function porAtencion<T extends { grupo: Grupo }>(xs: T[]): T[] {
  const r = (g: Grupo) => (g === null ? 9 : ORDEN_ATENCION.indexOf(g));
  return xs.map((x, i) => [x, i] as const).sort((a, b) => r(a[0].grupo) - r(b[0].grupo) || a[1] - b[1]).map((x) => x[0]);
}

/** "hace 2 min" a partir de una fecha ISO. */
export function hace(iso?: string): string {
  if (!iso) return '';
  const s = (Date.now() - new Date(iso).getTime()) / 1000;
  if (s < 60) return 'hace segundos';
  if (s < 3600) return `hace ${Math.floor(s / 60)} min`;
  if (s < 172800) return `hace ${Math.floor(s / 3600)} h`;
  return `hace ${Math.floor(s / 86400)} d`;
}

/** Nombre para mostrar de un host: su etiqueta, si no su distro, si no su id. */
export function nombreHost(host: string): string {
  const h = datos.foto.hosts.find((x) => x.host === host);
  return h?.etiqueta || h?.distro || host;
}

/** Texto del tipo de entorno de un host, visto desde este (el propio es «este entorno»). */
export function tipoEntorno(h: { propio: boolean; tipo?: string; distro?: string; vinculado?: boolean }): string {
  if (h.propio) return 'este entorno';
  if (h.distro || h.tipo === 'wsl') return 'distro WSL';
  if (h.vinculado) return 'otro usuario o entorno';
  return 'entorno';
}
