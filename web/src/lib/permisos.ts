// Los permisos que los agentes piden y decide la persona. Cada host despierto
// manda su estado por un WebSocket (/api/permisos/ws): mientras haya alguna pestaña conectada, el
// hook del agente espera la decisión en vez de caer a la pregunta de su terminal. Un daemon antiguo
// no tiene la ruta: la conexión falla, se reintenta con calma y no hay permisos que mostrar.
import { createEffect, createMemo, createRoot, createSignal, onCleanup } from 'solid-js';
import { ErrorAPI, base, wsURL } from './api';
import { datos } from './datos';
import type { DecisionPermiso, PermisoAgente, ReglaPermiso, VistaPermisos } from './tipos';

export interface PermisoVista extends PermisoAgente { host: string }
export interface ReglaVista extends ReglaPermiso { host: string }

const VACIO: VistaPermisos = { pendientes: [], reglas: [], espera_s: 0, destructivos: {} };
/** Entre reintentos de la conexión: un host que no la tiene (daemon antiguo) no se asedia. */
const ESPERA_MAX_MS = 30_000;

/** Lo que manda el daemon, con las listas nulas de Go como vacías. */
export function normalizar(v: Partial<VistaPermisos> | undefined | null): VistaPermisos {
  return {
    pendientes: v?.pendientes ?? [],
    reglas: v?.reglas ?? [],
    espera_s: v?.espera_s ?? 0,
    destructivos: v?.destructivos ?? {},
  };
}

async function enviar(metodo: string, url: string, cuerpo?: unknown): Promise<void> {
  const r = await fetch(url, {
    method: metodo,
    headers: cuerpo === undefined ? undefined : { 'Content-Type': 'application/json' },
    body: cuerpo === undefined ? undefined : JSON.stringify(cuerpo),
  });
  if (!r.ok) {
    let msg = r.statusText;
    try { msg = (await r.json())?.error ?? msg; } catch { /* sin cuerpo */ }
    throw new ErrorAPI(r.status, msg);
  }
}

function crear() {
  const [porHost, setPorHost] = createSignal<Record<string, VistaPermisos>>({});
  // Los que la persona dejó para más tarde: siguen pendientes (el hook espera) pero sin la ventana encima.
  const [aplazados, setAplazados] = createSignal<ReadonlySet<string>>(new Set());
  const conexiones = new Map<string, { ws?: WebSocket; intento: number; timer?: number; cerrada: boolean }>();

  const publicar = (host: string, v: VistaPermisos | null) =>
    setPorHost((p) => {
      const sig = { ...p };
      if (v) sig[host] = v; else delete sig[host];
      return sig;
    });

  function conectar(host: string) {
    const c = conexiones.get(host) ?? { intento: 0, cerrada: false };
    conexiones.set(host, c);
    let ws: WebSocket;
    try { ws = new WebSocket(wsURL(`${base(host)}/api/permisos/ws`)); } catch { return; }
    c.ws = ws;
    ws.onopen = () => { c.intento = 0; };
    ws.onmessage = (e) => {
      try {
        const m = JSON.parse(e.data);
        if (m?.tipo === 'estado') publicar(host, normalizar(m));
      } catch { /* mensaje que no es JSON: se ignora */ }
    };
    ws.onclose = () => {
      c.ws = undefined;
      publicar(host, null); // sin conexión no hay nada que decidir: el hook ya no espera
      if (c.cerrada) return;
      c.timer = window.setTimeout(() => conectar(host), Math.min(ESPERA_MAX_MS, 500 * 2 ** c.intento++));
    };
  }

  function soltar(host: string) {
    const c = conexiones.get(host);
    if (!c) return;
    c.cerrada = true;
    window.clearTimeout(c.timer);
    c.ws?.close();
    conexiones.delete(host);
    publicar(host, null);
  }

  createRoot(() => {
    createEffect(() => {
      const hosts = new Set(datos.foto.hosts.filter((h) => h.estado === 'despierto').map((h) => h.host));
      for (const h of hosts) if (!conexiones.has(h)) conectar(h);
      for (const h of [...conexiones.keys()]) if (!hosts.has(h)) soltar(h);
    });
    onCleanup(() => { for (const h of [...conexiones.keys()]) soltar(h); });
  });

  const pendientes = createMemo<PermisoVista[]>(() =>
    Object.entries(porHost())
      .flatMap(([host, v]) => v.pendientes.map((p) => ({ ...p, host })))
      .sort((a, b) => a.fecha.localeCompare(b.fecha)));
  const reglas = createMemo<ReglaVista[]>(() =>
    Object.entries(porHost())
      .flatMap(([host, v]) => v.reglas.map((r) => ({ ...r, host })))
      .sort((a, b) => a.desde.localeCompare(b.desde)));
  // «Decidir» en la franja de una terminal pone su permiso delante de la cola.
  const [preferido, setPreferido] = createSignal('');
  /** El permiso que se muestra en la ventana: el que pidió «Decidir» o, si no, el más antiguo que no se aplazó. */
  const actual = createMemo(() => {
    const libres = pendientes().filter((p) => !aplazados().has(p.id));
    return libres.find((p) => p.id === preferido()) ?? libres[0];
  });
  const deTerminal = (host: string, terminal: string) => pendientes().find((p) => p.host === host && p.terminal === terminal);
  const vista = (host: string): VistaPermisos => porHost()[host] ?? VACIO;
  const destructivos = (host: string, workspace: string): string[] => {
    const d = vista(host).destructivos;
    return d[workspace] ?? d[''] ?? [];
  };

  const aplazar = (id: string) => setAplazados((s) => new Set(s).add(id));
  const mostrar = (id: string) => {
    setAplazados((s) => { const n = new Set(s); n.delete(id); return n; });
    setPreferido(id);
  };

  /** Decide un permiso. Si ya no estaba pendiente (lo decidió otra pestaña, venció) no es un error: el próximo estado lo quita. */
  async function decidir(p: Pick<PermisoVista, 'host' | 'id'>, decision: DecisionPermiso, respuestas?: Record<string, string>): Promise<void> {
    try {
      await enviar('POST', `${base(p.host)}/api/permisos/${encodeURIComponent(p.id)}/decision`, respuestas ? { decision, respuestas } : { decision });
    } catch (e) {
      if (e instanceof ErrorAPI && e.estado === 404) {
        setPorHost((m) => ({ ...m, [p.host]: { ...vista(p.host), pendientes: vista(p.host).pendientes.filter((x) => x.id !== p.id) } }));
        return;
      }
      throw e;
    }
  }
  const quitarRegla = (r: Pick<ReglaVista, 'host' | 'id'>) => enviar('DELETE', `${base(r.host)}/api/permisos/reglas/${encodeURIComponent(r.id)}`);

  return { pendientes, reglas, actual, deTerminal, vista, destructivos, aplazar, mostrar, decidir, quitarRegla, porHost };
}

export const permisos = createRoot(crear);
