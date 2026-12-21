// Lo que el sensor sabe de las terminales de todos los hosts despiertos: la base de las
// pestañas con color, la lista de la Mesa, la tarjeta flotante y la notificación del
// navegador. Se alimenta de dos fuentes: un sondeo de GET /api/terminales (cubre las
// terminales que ninguna pestaña tiene abierta) y los mensajes "estado" del WebSocket de
// cada terminal abierta (llegan al instante). Un daemon antiguo no manda `estado`.
import { createEffect, createMemo, createRoot, createSignal, on, onCleanup } from 'solid-js';
import { api, ErrorAPI } from './api';
import { datos, type Grupo } from './datos';
import { atencion, motivo, type Atencion } from './sensor';
import type { EstadoTerminal, Terminal } from './tipos';
import { estado, claveTarjeta } from './ui';

export interface TerminalVista extends Terminal {
  host: string;
  clave: string; // host/id, el mismo que usa la pestaña de la Terminal general
  atencion: Atencion;
  motivo: string;
}

export const SONDEO_MS = 3000;
/** Un sondeo que tarda más se corta: un host que no contesta no puede acumular peticiones. */
export const SONDEO_TIEMPO_MS = 5000;
export const claveTerminal = (host: string, id: string) => `${host}/${id}`;

const PREF_NOTIF = 'amnesia.notificar';
const leerPref = () => { try { return localStorage.getItem(PREF_NOTIF) === '1'; } catch { return false; } };
const guardarPref = (v: boolean) => { try { localStorage.setItem(PREF_NOTIF, v ? '1' : '0'); } catch { /* sin almacenamiento */ } };

const hayNotificaciones = () => typeof Notification !== 'undefined';
/** La pestaña del navegador no está a la vista: ahí es donde una notificación sirve. */
const pestanaInactiva = () => document.visibilityState !== 'visible' || !document.hasFocus();

function crear() {
  const [crudas, setCrudas] = createSignal<Record<string, Terminal & { host: string }>>({});
  const [ahora, setAhora] = createSignal(Date.now());
  const [cargado, setCargado] = createSignal(false); // ya hubo un sondeo completo
  const [descartadas, setDescartadas] = createSignal<ReadonlySet<string>>(new Set());
  const [notifica, setNotifica] = createSignal(leerPref());
  const [permiso, setPermiso] = createSignal<NotificationPermission | 'no-soportado'>(hayNotificaciones() ? Notification.permission : 'no-soportado');
  // Cuándo llegó por WebSocket el último estado de cada terminal: un sondeo que empezó antes no lo pisa.
  const porWS = new Map<string, number>();
  // Un host se sondea de uno en uno: si el anterior sigue en curso (o colgado) no se lanza otro, así que un
  // sondeo viejo nunca termina después de uno nuevo y lo pisa.
  const enVuelo = new Set<string>();

  /** Un mensaje "estado" del WebSocket de una terminal abierta. */
  function publicarEstado(host: string, id: string, e: EstadoTerminal | undefined) {
    if (!e || typeof e !== 'object') return;
    const clave = claveTerminal(host, id);
    porWS.set(clave, Date.now());
    setCrudas((c) => (c[clave] ? { ...c, [clave]: { ...c[clave], estado: e } } : c));
  }

  const despiertos = () => datos.foto.hosts.filter((h) => h.estado === 'despierto').map((h) => h.host);

  async function sondearHost(host: string) {
    if (enVuelo.has(host)) return;
    enVuelo.add(host);
    const inicio = Date.now();
    const ctl = new AbortController();
    const corte = window.setTimeout(() => ctl.abort(), SONDEO_TIEMPO_MS);
    let lista: Terminal[] | null;
    try {
      lista = await api.terminales(host, undefined, ctl.signal);
    } catch (e) {
      // Un host sin la ruta (404) no tiene terminales que mostrar; otro fallo (o el corte) conserva lo último.
      lista = e instanceof ErrorAPI && e.estado === 404 ? [] : null;
    } finally {
      window.clearTimeout(corte);
      enVuelo.delete(host);
    }
    if (!lista) return;
    const nueva = lista;
    setCrudas((previo) => {
      const sig: Record<string, Terminal & { host: string }> = {};
      for (const [k, t] of Object.entries(previo)) if (t.host !== host) sig[k] = t;
      for (const t of nueva) {
        const clave = claveTerminal(host, t.id);
        const viejo = previo[clave];
        const ws = porWS.get(clave) ?? 0;
        // El mensaje del WebSocket más nuevo que este sondeo gana.
        sig[clave] = { ...t, host, ...(ws > inicio && viejo?.estado ? { estado: viejo.estado } : {}) };
      }
      return sig;
    });
    setCargado(true);
  }

  async function sondear() {
    const hosts = despiertos();
    const vivos = new Set(hosts);
    // Lo de un host que ya no está despierto deja de mostrarse.
    setCrudas((previo) => {
      const sobran = Object.values(previo).some((t) => !vivos.has(t.host));
      return sobran ? Object.fromEntries(Object.entries(previo).filter(([, t]) => vivos.has(t.host))) : previo;
    });
    await Promise.all(hosts.map(sondearHost));
    setAhora(Date.now());
  }

  createRoot(() => {
    // Se sondea en cuanto aparece un host despierto y luego cada SONDEO_MS.
    createEffect(on(() => despiertos().join(','), () => { void sondear(); }));
    const t = window.setInterval(() => { void sondear(); }, SONDEO_MS);
    onCleanup(() => window.clearInterval(t));
  });

  // Cada terminal conserva su objeto mientras no cambie nada de lo que muestra: así los <For> de la
  // interfaz no destruyen ni recrean su DOM (ni el foco) en cada sondeo.
  const cache = new Map<string, { firma: string; vista: TerminalVista }>();
  const lista = createMemo<TerminalVista[]>(() => {
    const a = ahora();
    const vistas: TerminalVista[] = [];
    const vistos = new Set<string>();
    for (const [clave, t] of Object.entries(crudas())) {
      if (t.viva === false) continue;
      const vista: TerminalVista = { ...t, clave, atencion: atencion(t.estado, a), motivo: motivo(t.estado) };
      const firma = JSON.stringify(vista);
      const previo = cache.get(clave);
      if (previo?.firma === firma) { vistas.push(previo.vista); } else { cache.set(clave, { firma, vista }); vistas.push(vista); }
      vistos.add(clave);
    }
    for (const k of cache.keys()) if (!vistos.has(k)) cache.delete(k);
    return vistas;
  });
  const necesitan = createMemo(() => lista().filter((t) => t.atencion === 'necesita'));
  const trabajan = createMemo(() => lista().filter((t) => t.atencion === 'trabaja'));
  const atencionDe = (host: string, id: string): Atencion => lista().find((t) => t.clave === claveTerminal(host, id))?.atencion ?? '';

  // La notificación del sistema la manda lib/alertas (P9): una sola lista, sin comando ni pregunta.

  /** Pide el permiso del navegador (solo desde un clic) y deja la preferencia guardada. */
  async function activarNotificaciones() {
    if (!hayNotificaciones()) return;
    try {
      const p = Notification.permission === 'default' ? await Notification.requestPermission() : Notification.permission;
      setPermiso(p);
      setNotifica(p === 'granted');
      guardarPref(p === 'granted');
    } catch { setPermiso(Notification.permission); }
  }

  const descartar = (t: TerminalVista) => setDescartadas((s) => new Set(s).add(`${t.clave}|${t.estado?.desde ?? ''}`));
  const estaDescartada = (t: TerminalVista) => descartadas().has(`${t.clave}|${t.estado?.desde ?? ''}`);

  return {
    lista, necesitan, trabajan, atencionDe, publicarEstado, sondear, descartar, estaDescartada,
    notifica, permiso, activarNotificaciones, cargado,
  };
}

export const terminales = createRoot(crear);

const base = (ruta: string) => ruta.split('/').pop() || ruta;
/** Nombre corto para mostrar: lo que corre (claude, zsh…) o el id. */
export function nombre(t: Pick<Terminal, 'estado' | 'cmd' | 'id'>): string {
  return t.estado?.comando || (t.cmd?.[0] ? base(t.cmd[0]) : t.id);
}

/** Etiqueta de su pestaña en la Terminal general: la misma que le da al recuperarla tras recargar. */
function etiquetaPestana(t: Pick<Terminal, 'id' | 'cmd'>): string {
  if (t.id.startsWith('as-') || t.id.startsWith('ses-')) return 'Claude';
  return t.cmd?.[0] ? base(t.cmd[0]) : t.id;
}

/** ¿Es la terminal que la persona tiene a la vista ahora mismo? */
export function esVisible(t: TerminalVista): boolean {
  const { ui } = estado;
  if (ui.dock && ui.dockActiva === t.clave) return true;
  if (ui.vista === 'card' && ui.superficie === 'terminal' && ui.cur && ui.cur.host === t.host && t.tarjeta === ui.cur.id) {
    // Igual que la superficie Terminal de la tarjeta: la pestaña guardada si sigue existiendo (el agente
    // o una shell suya viva) y, si no, la del agente.
    const agente = ui.cur.id.toLowerCase();
    const guardada = ui.termActiva[claveTarjeta(ui.cur)];
    const existe = !!guardada && guardada !== agente && guardada.startsWith(`${agente}-sh`)
      && terminales.lista().some((x) => x.clave === claveTerminal(t.host, guardada));
    return (existe ? guardada : agente) === t.id;
  }
  return false;
}

/** Terminales que van en un grupo de la Mesa (solo «need» y «work» tienen). Una terminal de una tarjeta
 * que ya aparece en ese mismo grupo no se repite. */
export function terminalesDe(g: Grupo): TerminalVista[] {
  if (g !== 'need' && g !== 'work') return [];
  const lista = g === 'need' ? terminales.necesitan() : terminales.trabajan();
  return lista.filter((t) => !t.tarjeta || !datos.tarjetas().some((x) => x.host === t.host && x.id === t.tarjeta && x.grupo === g));
}

/** Hilo dueño de una terminal sin tarjeta (lo registra lib/hilos: importarlo aquí sería circular). */
type ResolverHilo = (host: string, terminal: string) => boolean;
let abrirEnHilo: ResolverHilo = () => false;
export const ponerResolverHilo = (f: ResolverHilo) => { abrirEnHilo = f; };

/** Abre la pestaña de la terminal: la de su tarjeta, la de su hilo o, si es suelta, la Terminal general.
 * La Terminal general es aparte: la sesión de un hilo nunca se abre ahí si se sabe de qué hilo es. */
export function verTerminal(t: Pick<TerminalVista, 'host' | 'id' | 'tarjeta' | 'clave' | 'cmd' | 'estado'>) {
  const { ui, setUi } = estado;
  const tarjeta = t.tarjeta ? datos.tarjetas().find((x) => x.host === t.host && x.id === t.tarjeta) : undefined;
  if (tarjeta) {
    const ref = { host: tarjeta.host, tablero: tarjeta.tablero, id: tarjeta.id };
    estado.abrirTarjeta(ref, tarjeta.ws);
    setUi({ superficie: 'terminal' });
    setUi('termActiva', claveTarjeta(ref), t.id);
    return;
  }
  if (!t.tarjeta && t.id.startsWith('ses-') && abrirEnHilo(t.host, t.id)) return;
  if (!ui.dockTabs.some((x) => x.id === t.clave)) {
    setUi('dockTabs', (ts) => [...ts, { id: t.clave, etiqueta: etiquetaPestana(t), host: t.host, terminal: t.id }]);
  }
  setUi({ dock: true, dockActiva: t.clave });
}

// ---- Zona 3 (P5): lo que la pestaña, la franja y «Todas ▾» leen de cada terminal ----

const SHELLS = new Set(['zsh', 'bash', 'sh', 'fish', 'dash', 'ksh', 'pwsh', 'powershell', 'cmd', 'nu']);

/**
 * Lo que corre en primer plano y moriría al cerrar: el comando en marcha o el agente vivo. Vacío si la
 * shell está en su prompt o no hay sensor (entonces solo el daemon sabe si hay un agente, y lo dice con 409).
 */
export function primerPlano(t: Pick<Terminal, 'estado'> | undefined): string {
  const e = t?.estado;
  if (!e) return '';
  if (e.fase === 'corriendo' && e.comando && !SHELLS.has(base(e.comando))) return e.comando;
  if (e.agente === 'working' || e.agente === 'blocked' || e.agente === 'idle') return e.app === 'opencode' ? 'opencode' : 'claude';
  return '';
}

export interface Glifo { g: string; color: string; titulo: string }

/** Glifo de la pestaña: ● te necesita · ◐ trabaja · ✓ terminó · ○ quieta · > shell · · sin sensor · ✕ muerta. */
export function glifoTerminal(t: (Pick<Terminal, 'estado' | 'viva'> & { atencion?: Atencion }) | undefined): Glifo {
  if (!t) return { g: '○', color: 'var(--texto-meta)', titulo: 'sin sesión' };
  if (t.viva === false) return { g: '✕', color: 'var(--texto-meta)', titulo: 'la terminal ya no existe' };
  const e = t.estado;
  if (!e) return { g: '·', color: 'var(--texto-meta)', titulo: 'sin sensor: el daemon no dice qué pasa en esta terminal' };
  const a = t.atencion ?? atencion(e);
  if (a === 'necesita') return { g: '●', color: 'var(--atencion)', titulo: motivo(e, false) || 'te necesita' };
  if (a === 'trabaja') return { g: '◐', color: 'var(--trabajando)', titulo: motivo(e, false) || 'trabajando' };
  if (a === 'listo') return { g: '✓', color: 'var(--ok)', titulo: motivo(e, false) || 'terminó' };
  if (e.agente === 'idle' || (e.agente && e.app)) return { g: '○', color: 'var(--texto-meta)', titulo: 'quieta' };
  return { g: '>', color: 'var(--texto-meta)', titulo: 'shell' };
}

/** Prefijo de alcance de una terminal suelta: «~», el workspace o el repo donde se abrió; otra distro lo dice. */
export function alcance(t: Pick<Terminal, 'dir'> & { host: string }): string {
  const dir = (t.dir || '').replace(/\/+$/, '');
  for (const w of datos.workspaces().filter((x) => x.host === t.host && x.raiz)) {
    const raiz = w.raiz.replace(/\/+$/, '');
    if (dir === raiz) return w.nombre;
    for (const r of w.repos) {
      const ruta = r.startsWith('/') ? r.replace(/\/+$/, '') : `${raiz}/${r}`;
      if (dir === ruta || dir.startsWith(`${ruta}/`)) return base(ruta);
    }
    if (dir.startsWith(`${raiz}/`)) return w.nombre;
  }
  const h = datos.foto.hosts.find((x) => x.host === t.host);
  return h && !h.propio ? (h.distro ?? h.host) : '~';
}

export type GrupoTerminal = 'tarjeta' | 'hilo' | 'suelta';
export const grupoTerminal = (t: Pick<Terminal, 'id' | 'tarjeta'>): GrupoTerminal =>
  t.tarjeta ? 'tarjeta' : t.id.startsWith('ses-') ? 'hilo' : 'suelta';

/** Nombre de una terminal de tarjeta como lo dice su pestaña: claude, shell N o relevo. */
export function nombreEnTarjeta(t: Pick<Terminal, 'id' | 'cmd' | 'tarjeta'>): string {
  const ag = (t.tarjeta ?? '').toLowerCase();
  if (t.id === ag) return 'claude';
  if (t.id.startsWith('ses-')) return t.cmd?.some((c) => c.includes("'opencode'")) ? 'opencode' : 'relevo';
  if (ag && t.id.startsWith(`${ag}-sh`)) {
    const n = parseInt(t.id.slice(ag.length + 3), 10) || 1;
    return n === 1 ? 'shell' : `shell ${n}`;
  }
  return nombre(t);
}
