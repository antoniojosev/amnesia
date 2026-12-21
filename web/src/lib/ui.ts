// Estado de la interfaz (v2, P2 Armazón): vistas sin tab (Inicio, Tablero, Hilos, Permisos,
// Configuración) y tabs globales (tarjetas abiertas). Activar un tab de otro workspace cambia
// riel y Lateral a ese workspace. `cur` es la tarjeta del tab activo (los componentes lo leen así).
import { createEffect, createRoot, createSignal, on } from 'solid-js';
import { createStore } from 'solid-js/store';

export type Vista = 'card' | 'hilo' | 'board' | 'mesa' | 'permisos' | 'config';
/** Terminal general (T02): ventana flotante, maximizada (todo menos el Riel), acoplada abajo (el panel de
 *  antes) o cerrada (= minimizada al icono `>_` del Riel; nunca mata terminales). */
export type ModoTerminal = 'cerrada' | 'abierta' | 'maximizada' | 'acoplada';
export type DisposicionTerminal = Exclude<ModoTerminal, 'cerrada'>;
/** Posición y tamaño de la ventana flotante, en px de la ventana del navegador. */
export interface CajaVentana { x: number; y: number; w: number; h: number }
export type Superficie = 'terminal' | 'files' | 'git' | 'pr' | 'nav' | 'spec' | 'log';
export type PestanaConfig = 'host' | 'workspace' | 'entornos' | 'integraciones' | 'cuenta';

export interface RefTarjeta { host: string; tablero: string; id: string }
export interface PestanaDock { id: string; etiqueta: string; host: string; terminal?: string }

/** Un tab de la fila de 36 px: el tablero de un workspace, una tarjeta o un hilo. En un hilo, `ref.tablero` es el
 *  nombre del workspace; en el tablero, `ref.id` es «tablero». Como en VS Code, `fija: false` es la vista previa
 *  (título en cursiva): un clic en la Lateral la reemplaza; doble clic (en la fila o en el tab) o trabajar la fija. */
export interface Tab { tipo: 'tarjeta' | 'hilo' | 'tablero' | 'config'; ref: RefTarjeta; ws: string; fija: boolean }
export interface OpcionesAbrir { fija?: boolean }

export interface EstadoUI {
  vista: Vista;
  ws: string; // clave del workspace activo
  cur: RefTarjeta | null; // tarjeta abierta (la del tab activo)
  /** Hilo abierto (tab activo de tipo hilo): host, workspace (en `tablero`) e id. */
  hiloCur: RefTarjeta | null;
  /** Tablero: tarjetas o la lista Sesiones (hilos). */
  boardModo: 'tarjetas' | 'sesiones';
  /** Sesiones: sumar también las sesiones de las tarjetas. */
  sesionesDeTarjetas: boolean;
  /** Hoja Nuevo en modo Hilo (con el repo elegido). */
  nuevoHilo: null | { repo: string | null };
  /** Fila seleccionada en Sesiones (el inspector la muestra). */
  selHilo: string | null;
  tabs: Tab[];
  tabActivo: number | null;
  /** Primer tab visible en la fila cuando no caben todos. */
  tabScroll: number;
  superficie: Superficie;
  /** Spec · Bitácora · Arena abiertas «al lado» de la superficie activa (centro ≥ 1600 px, Q-21). */
  lado: 'spec' | 'log' | 'nav' | null;
  boardRepo: string | null;
  /** Filtro del tablero: todas, las del responsable que usa la app o las que piden atención. */
  boardFiltro: 'todas' | 'mias' | 'necesitan';
  /** Las subtareas salen como tarjetas propias en el tablero; apagado (por defecto), solo dentro de su madre. */
  boardHijas: boolean;
  /** Tarjeta seleccionada en el tablero (un clic): el inspector la muestra sin abrirla (Q-15). */
  sel: RefTarjeta | null;
  boardDensidad: 'compacta' | 'expandida';
  /** «más ▾» del tablero. */
  boardSoloPR: boolean;
  boardSinDormidos: boolean;
  /** Columnas plegadas a una tira de 36 px; se recuerdan por vista (lib/vistas). */
  boardPlegadas: string[];
  /** Vista activa del tablero (id de lib/vistas). */
  boardVista: string;
  mesaModo: 'home' | 'kanban' | 'list'; // Inicio es la pantalla por defecto al abrir la app
  configPestana: PestanaConfig;
  /** Sección de Configuración a la que saltar (la paleta: «Plantilla de rama»…). */
  configSeccion: string;
  side: boolean;
  /** Modo de la Terminal general. Se cambia con `estado.ponerTerminal`. */
  terminal: ModoTerminal;
  /** Disposición a la que vuelve al abrirse (la última que tuvo abierta). */
  terminalUltima: DisposicionTerminal;
  terminalCaja: CajaVentana;
  /** Compatibilidad: `terminal !== 'cerrada'`. Quien escriba `dock: true/false` abre o minimiza la
   *  ventana en su última disposición (lib/terminales, SeguirCon, Inicio lo hacen así). */
  dock: boolean;
  ctx: boolean;
  cmd: boolean;
  cmdQ: string;
  pop: boolean;
  popDetalle: boolean;
  nuevaTarjeta: null | { repo: string | null; col?: string };
  menuWs: boolean; // menú + junto al nombre del workspace
  anadirRepo: null | { papel: 'trabajo' | 'contexto'; desdeTarjeta: boolean };
  contextoWs: boolean; // hoja Carpeta de contexto del workspace actual
  repoNuevo: null | { ws: string; repo: string }; // recién añadido: Nueva tarjeta lo preselecciona
  moverAbierto: boolean;
  nuevoWorkspace: boolean;
  dockAlto: number; // alto de la Terminal general en px (arrastrable; 260 = el del prototipo)
  dockTabs: PestanaDock[];
  dockActiva: string;
  termActiva: Record<string, string>; // por tarjeta (host/tablero/id) → id de terminal
  termTick: number; // sube cuando nace una terminal de una tarjeta por fuera de su pestaña (p. ej. «Seguir con…»): su lista se vuelve a pedir
  split: boolean;
  avisoTerminal: string | null; // error que la Terminal de la tarjeta recién abierta debe mostrar
}

export const DOCK_ALTO = 260;
/** Ventana flotante: tamaño mínimo y el de la primera vez. */
export const VENTANA_MIN = { w: 420, h: 180 }, VENTANA_INICIAL = { w: 760, h: 380 };
/** Anchos de la regla H38: ≥ 1440 todo; 1280–1439 la Lateral se pliega; < 1280 el Inspector a 260. */
export const ANCHO_TODO = 1440, ANCHO_ESTRECHO = 1280, ANCHO_INSPECTOR_ESTRECHO = 260;
export const DOCK_MIN = 140;
/** Anchos del armazón: riel 56 · Lateral 260 · inspector 300. Centro mínimo útil 720. */
export const ANCHO_RIEL = 56, ANCHO_LATERAL = 260, ANCHO_INSPECTOR = 300, CENTRO_MINIMO = 720;

function altoGuardado(): number {
  try {
    const n = Number(localStorage.getItem('amnesia.dockAlto'));
    return n >= DOCK_MIN ? n : DOCK_ALTO;
  } catch { return DOCK_ALTO; }
}

const CLAVE_TERMINAL = 'amnesia.terminalGeneral';
interface TerminalGuardada { modo: ModoTerminal; ultima: DisposicionTerminal; caja: CajaVentana | null }
function terminalGuardada(): TerminalGuardada {
  const vacia: TerminalGuardada = { modo: 'cerrada', ultima: 'abierta', caja: null };
  try {
    const g = JSON.parse(localStorage.getItem(CLAVE_TERMINAL) || 'null');
    if (!g || typeof g !== 'object') return vacia;
    const modos: ModoTerminal[] = ['cerrada', 'abierta', 'maximizada', 'acoplada'];
    const caja = g.caja && ['x', 'y', 'w', 'h'].every((k) => Number.isFinite(g.caja[k])) ? g.caja as CajaVentana : null;
    return {
      modo: modos.includes(g.modo) ? g.modo : 'cerrada',
      ultima: modos.includes(g.ultima) && g.ultima !== 'cerrada' ? g.ultima : 'abierta',
      caja,
    };
  } catch { return vacia; }
}
/** Caja por defecto: abajo a la izquierda, junto al Riel (de donde sale y adonde se minimiza); a la derecha
 *  quedan los avisos de terminales, que no la tapan. */
function cajaInicial(): CajaVentana {
  const vw = window.innerWidth, vh = window.innerHeight;
  const w = Math.min(VENTANA_INICIAL.w, vw - ANCHO_RIEL - 32), h = Math.min(VENTANA_INICIAL.h, vh - 120);
  return { x: ANCHO_RIEL + 24, y: vh - h - 24, w, h };
}
/** La ventana nunca se sale de la del navegador (y nunca es menor que el mínimo, si cabe). */
export function limitarCaja(c: CajaVentana): CajaVentana {
  const vw = window.innerWidth, vh = window.innerHeight;
  const w = Math.round(Math.min(Math.max(c.w, VENTANA_MIN.w), vw));
  const h = Math.round(Math.min(Math.max(c.h, VENTANA_MIN.h), vh));
  return { w, h, x: Math.round(Math.min(Math.max(c.x, 0), vw - w)), y: Math.round(Math.min(Math.max(c.y, 0), vh - h)) };
}

function hijasGuardado(): boolean {
  try { return localStorage.getItem('amnesia.boardHijas') === '1'; } catch { return false; }
}

export const mismaRef = (a: RefTarjeta | null | undefined, b: RefTarjeta | null | undefined) =>
  !!a && !!b && a.host === b.host && a.tablero === b.tablero && a.id === b.id;

function crear() {
  const tg = terminalGuardada();
  const [ancho, setAncho] = createSignal(window.innerWidth);
  const [ui, setUi] = createStore<EstadoUI>({
    vista: 'mesa', ws: '', cur: null, hiloCur: null, boardModo: 'tarjetas', sesionesDeTarjetas: false, nuevoHilo: null, selHilo: null, tabs: [], tabActivo: null, tabScroll: 0, superficie: 'terminal', lado: null, boardRepo: null, boardFiltro: 'todas', boardHijas: hijasGuardado(), sel: null, boardDensidad: 'compacta', boardSoloPR: false, boardSinDormidos: false, boardPlegadas: [], boardVista: 'todas', mesaModo: 'home',
    configPestana: 'workspace', configSeccion: '',
    side: window.innerWidth >= ANCHO_TODO, dock: tg.modo !== 'cerrada', terminal: tg.modo, terminalUltima: tg.ultima,
    terminalCaja: limitarCaja(tg.caja ?? cajaInicial()), ctx: true, cmd: false, cmdQ: '', pop: false, popDetalle: false,
    nuevaTarjeta: null, menuWs: false, anadirRepo: null, contextoWs: false, repoNuevo: null, moverAbierto: false, nuevoWorkspace: false, dockAlto: altoGuardado(), dockTabs: [], dockActiva: '', termActiva: {}, termTick: 0, split: false, avisoTerminal: null,
  });

  /** Regla de anchos (H38): por debajo de 1440 la Lateral se pliega (la abre `\` a mano); al cruzar a ≥ 1440
   *  vuelve. Solo actúa al cruzar el umbral, así que lo que se haga a mano dura hasta el siguiente cruce. */
  const plegarSiNoCabe = () => { if (ui.side && window.innerWidth < ANCHO_TODO) setUi('side', false); };
  let anchoAntes = window.innerWidth;
  window.addEventListener('resize', () => {
    const w = window.innerWidth;
    setAncho(w);
    if ((anchoAntes >= ANCHO_TODO) !== (w >= ANCHO_TODO)) setUi('side', w >= ANCHO_TODO);
    anchoAntes = w;
    if (ui.terminal === 'abierta') setUi('terminalCaja', limitarCaja(ui.terminalCaja));
  });

  // ---- Terminal general (T02) ----
  const guardarTerminal = () => {
    try { localStorage.setItem(CLAVE_TERMINAL, JSON.stringify({ modo: ui.terminal, ultima: ui.terminalUltima, caja: ui.terminalCaja })); } catch { /* sin almacenamiento: vale para esta sesión */ }
  };
  /** Dónde estaba el foco al abrir la ventana: al minimizarla se le devuelve. */
  let focoPrevio: HTMLElement | null = null;
  const dentroDeLaVentana = (el: Element | null) => !!el?.closest?.('[data-terminal-general]');
  function ponerTerminal(m: ModoTerminal) {
    const antes = ui.terminal;
    if (antes === m) return;
    if (antes === 'cerrada') {
      const a = document.activeElement as HTMLElement | null;
      focoPrevio = a && a !== document.body && !dentroDeLaVentana(a) ? a : null;
    }
    setUi({ terminal: m, dock: m !== 'cerrada', ...(m !== 'cerrada' ? { terminalUltima: m } : {}) });
    guardarTerminal();
    if (m === 'cerrada' && antes !== 'cerrada') {
      const volver = focoPrevio;
      focoPrevio = null;
      // Solo si el foco estaba en la ventana (o se perdió con ella): no se le quita a quien lo tenga ahora.
      queueMicrotask(() => {
        const a = document.activeElement;
        if (a && a !== document.body && !dentroDeLaVentana(a)) return;
        if (volver?.isConnected) volver.focus({ preventScroll: true });
        else (a as HTMLElement | null)?.blur?.();
      });
    }
  }
  // Compatibilidad con quien escribe `dock` a pelo: se traduce a abrir (en la última disposición) o minimizar.
  createEffect(on(() => ui.dock, (d) => {
    if (d && ui.terminal === 'cerrada') ponerTerminal(ui.terminalUltima);
    else if (!d && ui.terminal !== 'cerrada') ponerTerminal('cerrada');
  }, { defer: true }));

  const acciones = {
    /** Abre (o activa) el tab de una tarjeta. Nuevo a la derecha; cambia al workspace de la tarjeta. */
    /** Abre (o activa) un tab. Sin `fija`, va a la vista previa: reemplaza la que hubiera (VS Code). */
    abrirTab(t: Omit<Tab, 'fija'>, fija: boolean): number {
      let i = ui.tabs.findIndex((x) => x.tipo === t.tipo && mismaRef(x.ref, t.ref));
      if (i >= 0) {
        if (fija && !ui.tabs[i].fija) setUi('tabs', i, 'fija', true);
        return i;
      }
      const previa = fija ? -1 : ui.tabs.findIndex((x) => !x.fija);
      if (previa >= 0) { setUi('tabs', previa, { ...t, fija: false }); return previa; }
      setUi('tabs', (ts) => [...ts, { ...t, fija }]);
      return ui.tabs.length - 1;
    },
    /** Abre (o activa) el tab de una tarjeta; cambia al workspace de la tarjeta. Por defecto queda fija. */
    abrirTarjeta(ref: RefTarjeta, ws: string, o: OpcionesAbrir = {}) {
      const i = acciones.abrirTab({ tipo: 'tarjeta', ref, ws }, o.fija ?? true);
      setUi({ cur: ref, vista: 'card', ws, tabActivo: i, pop: false, cmd: false, moverAbierto: false });
      plegarSiNoCabe();
    },
    /** Abre (o activa) el tab de un hilo. `ref.tablero` = nombre del workspace. */
    abrirHilo(ref: RefTarjeta, ws: string, o: OpcionesAbrir = {}) {
      const i = acciones.abrirTab({ tipo: 'hilo', ref, ws }, o.fija ?? true);
      setUi({ hiloCur: ref, vista: 'hilo', ws, tabActivo: i, pop: false, cmd: false, nuevoHilo: null, nuevaTarjeta: null });
      plegarSiNoCabe();
    },
    /** Deja fijo el tab (doble clic en él, o se empezó a trabajar en la tarjeta). */
    fijarTab(i: number) { if (ui.tabs[i] && !ui.tabs[i].fija) setUi('tabs', i, 'fija', true); },
    fijarActivo() { if (ui.tabActivo !== null) acciones.fijarTab(ui.tabActivo); },
    activarTab(i: number) {
      const t = ui.tabs[i];
      if (!t) return;
      if (t.tipo === 'tablero') setUi({ tabActivo: i, ws: t.ws, vista: 'board', pop: false, moverAbierto: false });
      else if (t.tipo === 'hilo') setUi({ tabActivo: i, hiloCur: t.ref, ws: t.ws, vista: 'hilo', pop: false, moverAbierto: false });
      // Configuración es una pestaña más; su workspace lo elige su propio selector, no la pestaña.
      else if (t.tipo === 'config') setUi({ tabActivo: i, vista: 'config', pop: false, moverAbierto: false });
      else setUi({ tabActivo: i, cur: t.ref, ws: t.ws, vista: 'card', pop: false, moverAbierto: false });
    },
    /** Cierra un tab; si era el activo, activa el de la derecha (o el de la izquierda). Sin tabs, vuelve a Inicio. */
    cerrarTab(i: number) {
      const eraActivo = ui.tabActivo === i;
      const tabs = ui.tabs.filter((_, j) => j !== i);
      let a = ui.tabActivo;
      if (a === i) a = tabs[i] ? i : tabs[i - 1] ? i - 1 : null;
      else if (a !== null && a > i) a--;
      setUi({ tabs, tabActivo: a, tabScroll: Math.min(ui.tabScroll, Math.max(0, tabs.length - 1)) });
      if (!eraActivo) return;
      if (a !== null) acciones.activarTab(a);
      else setUi({ cur: null, hiloCur: null, vista: 'mesa' });
    },
    /** El tablero de un workspace es un tab más (fijo); se reabre desde la Lateral o con ⌘0. */
    abrirTablero(ws: string, repo: string | null = null) {
      const w = ws;
      const i = acciones.abrirTab({ tipo: 'tablero', ref: { host: '', tablero: w, id: 'tablero' }, ws: w }, true);
      setUi({ ws, vista: 'board', boardRepo: repo, tabActivo: i, pop: false, ...(ws !== ui.ws ? { sel: null } : {}) });
    },
    verHijasEnTablero(ver: boolean) {
      setUi('boardHijas', ver);
      try { localStorage.setItem('amnesia.boardHijas', ver ? '1' : '0'); } catch { /* sin almacenamiento: vale para esta sesión */ }
    },
    abrirMesa() { setUi({ vista: 'mesa', tabActivo: null, pop: false }); },
    abrirPermisos() { setUi({ vista: 'permisos', tabActivo: null, pop: false }); },
    /** Configuración se abre como una pestaña (una sola): si ya está, se activa y salta a la sección pedida. */
    abrirConfig(pestana?: PestanaConfig, seccion = '', ws?: string) {
      const i = acciones.abrirTab({ tipo: 'config', ref: { host: '', tablero: '', id: 'config' }, ws: ws ?? ui.ws }, true);
      setUi({ vista: 'config', tabActivo: i, pop: false, configSeccion: seccion, ...(pestana ? { configPestana: pestana } : {}), ...(ws ? { ws } : {}) });
    },
    /** Esc en una vista sin tab vuelve a donde se estaba: al tab activo o al tablero. */
    volver() {
      const t = ui.tabActivo !== null ? ui.tabs[ui.tabActivo] : undefined;
      if (t) acciones.activarTab(ui.tabActivo!);
      else acciones.abrirTablero(ui.ws);
    },
    ponerTerminal,
    /** Clic en `>_` del Riel o ⌃`: abre en la última disposición o minimiza. */
    alternarTerminal() { ponerTerminal(ui.terminal === 'cerrada' ? ui.terminalUltima : 'cerrada'); },
    /** Abre la ventana (si estaba minimizada) en la pestaña `id`. */
    abrirTerminalEn(id: string) { setUi('dockActiva', id); if (ui.terminal === 'cerrada') ponerTerminal(ui.terminalUltima); },
    moverVentana(c: CajaVentana, guardar = false) { setUi('terminalCaja', limitarCaja(c)); if (guardar) guardarTerminal(); },
    /** Ancho de la ventana del navegador (reactivo): la regla H38 lo lee. */
    ancho,
    cerrarCapas() { setUi({ nuevoHilo: null, pop: false, popDetalle: false, cmd: false, nuevaTarjeta: null, menuWs: false, anadirRepo: null, contextoWs: false, moverAbierto: false, nuevoWorkspace: false }); },
  };
  return { ui, setUi, ...acciones };
}

export const estado = createRoot(crear);
export const claveTarjeta = (r: RefTarjeta) => `${r.host}/${r.tablero}/${r.id}`;
