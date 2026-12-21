// Arena (P10 · Q-43..Q-46): el despliegue de prueba de la tarjeta. El daemon la llama «entorno» y sabe
// levantarla (up), pararla (down, conserva datos) y destruirla; la receta es el manifiesto del repo.
// Aquí se sigue la de la tarjeta abierta (sondeo; más rápido mientras arranca), se traduce su estado al
// vocabulario de v2 (N-11), se decide cuándo recargar la vista (al terminar el turno del agente, no en
// cada guardado) y se detecta «la receta cambió». Lo que el daemon aún no guarda (levantar al pasar a
// revisión, modo de recarga) se recuerda por navegador (PENDIENTES-BACK § Zona 10).
import { createEffect, createMemo, createRoot, createSignal, on, onCleanup } from 'solid-js';
import { api, type Entorno, type PeticionVista, type Receta, type RespuestaReceta } from './api';
import { abierta } from './abierta';
import { datos, type TarjetaVista } from './datos';
import { estado, claveTarjeta, type RefTarjeta } from './ui';
import { yo } from './yo';

export type EstadoArena = 'sin-arena' | 'sin-receta' | 'creando' | 'arrancando' | 'lista' | 'caida' | 'apagada' | 'no-disponible';

/** Texto y color de cada estado: el mismo en la barra, el inspector y la pestaña ▣. */
export const ESTADO_ARENA: Record<EstadoArena, { texto: string; glifo: string; color: string }> = {
  'sin-arena': { texto: 'sin arena', glifo: '○', color: 'var(--texto-meta)' },
  'sin-receta': { texto: 'sin receta', glifo: '○', color: 'var(--texto-meta)' },
  creando: { texto: 'creando', glifo: '◐', color: 'var(--trabajando)' },
  arrancando: { texto: 'arrancando', glifo: '◐', color: 'var(--trabajando)' },
  lista: { texto: 'lista', glifo: '●', color: 'var(--ok)' },
  caida: { texto: 'caída', glifo: '✕', color: 'var(--error)' },
  apagada: { texto: 'apagada', glifo: '■', color: 'var(--texto-2)' },
  'no-disponible': { texto: 'no disponible', glifo: '○', color: 'var(--atencion)' },
};

/** Una receta sin nada que arrancar: el repo no dice cómo (Q-43: no se inventa). */
export const recetaVacia = (r: Receta | undefined) => !!r && !r.comando && !r.compose?.length && !r.devcontainer && !r.receta;

/** Estado de v2 a partir de lo que dice el daemon. `pedida` = se pulsó Levantar y el daemon aún no contesta. */
export function estadoArena(e: Entorno | undefined, receta: Receta | undefined, pedida = false): EstadoArena {
  if (pedida) return 'creando';
  switch (e?.estado) {
    case 'creando': return 'creando';
    case 'arrancando': return 'arrancando';
    case 'listo': return 'lista';
    case 'caido': return 'caida';
    case 'apagado': return 'apagada';
    case 'no_disponible': return 'no-disponible';
  }
  return recetaVacia(receta) ? 'sin-receta' : 'sin-arena';
}

/** Datos de la arena (Q-46): ninguno · base propia + seed · compartir la local. */
export type ModoDatos = 'ninguno' | 'propia' | 'compartir';
export const modoDatos = (r: Receta | undefined): ModoDatos => (r?.datos?.tipo || r?.datos?.servicio ? 'propia' : 'ninguno');

/** Lo que dice cómo arranca, en una línea («pnpm dev», «compose · docker-compose.yml»). */
export function arranque(r: Receta | undefined): string {
  if (!r) return '';
  if (r.comando) return r.comando;
  if (r.compose?.length) return `compose · ${r.compose.join(' + ')}`;
  if (r.devcontainer) return `devcontainer · ${r.devcontainer}`;
  if (r.receta) return `receta · ${r.receta}`;
  return '';
}

/** Variables que amnesia genera por arena (el resto sale de Secrets › arena). */
export const variablesGeneradas = (r: Receta | undefined) => ['PORT', ...(modoDatos(r) === 'propia' ? ['DATABASE_URL'] : []), 'ARENA_URL'];

// ---- Ajustes por repo que el daemon aún no guarda ----
export type ModoRecarga = 'turno' | 'mano';
export interface AjustesArena { alRevisar: boolean; recarga: ModoRecarga }
const CLAVE_AJUSTES = 'amnesia.arena.ajustes';
const AJUSTES_DEFECTO: AjustesArena = { alRevisar: false, recarga: 'turno' };
const claveRepo = (host: string, ws: string, repo: string) => `${host}/${ws}/${repo}`;

function crear() {
  const { ui } = estado;
  const leer = (): Record<string, Partial<AjustesArena>> => { try { return JSON.parse(localStorage.getItem(CLAVE_AJUSTES) ?? '{}') ?? {}; } catch { return {}; } };
  const [ajustesTodos, setAjustesTodos] = createSignal(leer());
  const ajustes = (host: string, ws: string, repo: string): AjustesArena => ({ ...AJUSTES_DEFECTO, ...ajustesTodos()[claveRepo(host, ws, repo)] });
  const fijarAjustes = (host: string, ws: string, repo: string, a: Partial<AjustesArena>) => {
    const v = { ...ajustesTodos(), [claveRepo(host, ws, repo)]: { ...ajustesTodos()[claveRepo(host, ws, repo)], ...a } };
    setAjustesTodos(v);
    try { localStorage.setItem(CLAVE_AJUSTES, JSON.stringify(v)); } catch { /* sin almacenamiento */ }
  };

  // Último estado conocido de cada arena seguida en esta sesión (la Bandeja avisa si se cae).
  const [conocidos, setConocidos] = createSignal<Record<string, { estado: EstadoArena; motivo?: string; desde: string }>>({});
  const anotar = (ref: RefTarjeta, est: EstadoArena, motivo?: string) => {
    const k = claveTarjeta(ref), prev = conocidos()[k];
    if (prev?.estado === est && prev.motivo === motivo) return;
    setConocidos({ ...conocidos(), [k]: { estado: est, motivo, desde: prev?.estado === est ? prev.desde : new Date().toISOString() } });
  };

  // ---- La tarjeta abierta ----
  const ref = () => (ui.vista === 'card' ? ui.cur : null);
  const resumen = (): TarjetaVista | undefined => abierta.resumen();
  const repo = createMemo(() => resumen()?.repo || abierta.detalle()?.repos?.[0]?.repo.split('/').filter(Boolean).pop() || '');
  const [entorno, setEntorno] = createSignal<{ k: string; e: Entorno } | null>(null);
  const [receta, setReceta] = createSignal<{ k: string; r: RespuestaReceta } | null>(null);
  const [peticion, setPeticion] = createSignal<PeticionVista | undefined>();
  const [pedida, setPedida] = createSignal('');
  const [error, setError] = createSignal('');
  const [recargas, setRecargas] = createSignal(0);
  const [recargada, setRecargada] = createSignal('');
  const [pendiente, setPendiente] = createSignal(false); // terminó el turno y la recarga es «a mano»
  const [recetaCambio, setRecetaCambio] = createSignal(false);
  const [ruta, setRuta] = createSignal<Record<string, string>>({}); // ruta del iframe por tarjeta
  let recetaAlLevantar = ''; // JSON de la receta efectiva con la que arrancó

  const k = () => (ref() ? claveTarjeta(ref()!) : '');
  const actual = () => (entorno()?.k === k() ? entorno()!.e : undefined);
  const recetaActual = () => (receta()?.k === `${k()}|${repo()}` ? receta()!.r : undefined);
  const estadoActual = createMemo<EstadoArena>(() => estadoArena(actual(), recetaActual()?.efectivo, pedida() === k() && !['arrancando', 'listo', 'caido'].includes(actual()?.estado ?? '')));

  async function pedirReceta() {
    const c = ref(), r = repo(), t = resumen();
    if (!c || !r || !t) return;
    const clave = `${claveTarjeta(c)}|${r}`;
    const res = await api.receta(c.host, datos.workspaces().find((w) => w.clave === t.ws)?.nombre ?? t.ws, r).catch(() => undefined);
    if (res && clave === `${k()}|${repo()}`) setReceta({ k: clave, r: res });
    return res;
  }

  // Sondeo del entorno de la tarjeta abierta: 1 s mientras arranca, 4 s el resto.
  createEffect(on(k, (clave) => {
    setPeticion(undefined); setError(''); setPendiente(false); setRecetaCambio(false); setRecargada(''); recetaAlLevantar = '';
    const c = ref();
    if (!clave || !c) return;
    let vivo = true, t: ReturnType<typeof setTimeout> | undefined;
    const ciclo = async () => {
      if (!vivo) return;
      if (document.visibilityState === 'visible') {
        const e = await api.entorno(c.host, c.tablero, c.id).catch(() => undefined);
        if (!vivo) return;
        if (e) {
          setEntorno({ k: clave, e });
          if (e.estado === 'listo') {
            if (!recetaAlLevantar && recetaActual()) recetaAlLevantar = JSON.stringify(recetaActual()?.efectivo ?? '');
            void api.ultimaPeticion(c.host, c.tablero, c.id).then((p) => { if (vivo) setPeticion(p); }).catch(() => undefined);
          }
        }
      }
      const rapido = ['arrancando', 'creando'].includes(actual()?.estado ?? '') || pedida() === clave;
      t = setTimeout(ciclo, rapido ? 1000 : 4000);
    };
    void pedirReceta();
    void ciclo();
    onCleanup(() => { vivo = false; clearTimeout(t); });
  }));
  createEffect(on(repo, () => { if (k()) void pedirReceta(); }, { defer: true }));
  createEffect(() => { const c = ref(); if (c) anotar(c, estadoActual(), actual()?.motivo); });

  // Recarga al terminar el turno del agente (Q-45): el agente deja de trabajar con la arena lista.
  createEffect(on(() => [k(), resumen()?.ag] as const, async ([clave, ag], prev) => {
    // Un resumen que falta un instante (la foto se rehace) no es un turno terminado.
    if (!prev || prev[0] !== clave || prev[1] !== 'work' || !ag || ag === 'work') return;
    if (estadoActual() !== 'lista') return;
    const r = await pedirReceta();
    if (clave !== k()) return;
    if (r && recetaAlLevantar && JSON.stringify(r.efectivo) !== recetaAlLevantar) { setRecetaCambio(true); return; }
    const t = resumen();
    const modo = t ? ajustes(t.host, t.ws, repo()).recarga : 'turno';
    if (modo === 'mano') { setPendiente(true); return; }
    recargar('recargada al terminar el turno');
  }));

  function recargar(motivo = '') {
    setRecargas((n) => n + 1); setPendiente(false);
    setRecargada(motivo ? `${motivo} · ${new Date().toLocaleTimeString('es', { hour: '2-digit', minute: '2-digit' })}` : '');
  }

  async function ciclo(accion: 'up' | 'down' | 'destroy', destino?: RefTarjeta & { repo?: string }) {
    const c = destino ?? ref();
    if (!c) return;
    const clave = claveTarjeta(c);
    setError('');
    if (accion === 'up') { setPedida(clave); recetaAlLevantar = ''; setRecetaCambio(false); }
    try {
      const e = await api.cicloEntorno(c.host, c.tablero, c.id, accion, destino?.repo ?? (repo() || undefined));
      if (clave === k()) setEntorno({ k: clave, e });
    } catch (e) {
      if (clave === k()) setError(e instanceof Error ? e.message : String(e));
    } finally {
      if (pedida() === clave) setPedida('');
    }
  }
  const levantar = () => ciclo('up');
  const parar = () => ciclo('down');
  const destruir = () => ciclo('destroy');
  async function reiniciar() { await ciclo('down'); await ciclo('up'); }

  // Levantar al pasar a revisión (Q-45): ajuste por repo, apagado por defecto. Solo tarjetas tuyas, y solo
  // el paso que se ve ocurrir mientras amnesia está abierta (lo que estaba al cargar no cuenta).
  const enRevision = new Map<string, boolean>();
  createEffect(on(() => datos.tarjetas(), (ts) => {
    if (!datos.conectado()) return;
    for (const t of ts) {
      const clave = claveTarjeta(t), antes = enRevision.get(clave), ahora = /revisi[oó]n|review/i.test(t.estado);
      enRevision.set(clave, ahora);
      if (antes === undefined || antes || !ahora || t.gris || !t.repo) continue;
      if (t.responsable && t.responsable !== yo()) continue;
      if (!ajustes(t.host, t.ws, t.repo).alRevisar) continue;
      void ciclo('up', { host: t.host, tablero: t.tablero, id: t.id, repo: t.repo });
    }
  }));

  const rutaDe = () => ruta()[k()] ?? '';
  const fijarRuta = (r: string) => setRuta({ ...ruta(), [k()]: r });

  return {
    entorno: actual, receta: recetaActual, estado: estadoActual, repo, peticion, error, pedirReceta,
    recargas, recargada, pendiente, recetaCambio, recargar, rutaDe, fijarRuta,
    levantar, parar, reiniciar, destruir, ajustes, fijarAjustes, conocidos,
  };
}

export const arena = createRoot(crear);
