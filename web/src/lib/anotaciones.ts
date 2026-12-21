// Anotaciones del agente sobre el código (P6 · Q-29): nota (azul: explica un cambio) y decisión (ámbar:
// pide tu «De acuerdo» o un comentario). El daemon guarda cada anotación tal cual (domain.RawAnot) hasta
// que defina su modelo; aquí se lee `datos` como {archivo, linea, texto, tipo} y se ignora lo demás
// (PENDIENTES-BACK § Zona 7). «Visto» (por archivo) y «resuelta» (por anotación) viven en este navegador.
import { createRoot, createSignal } from 'solid-js';
import { api } from './api';
import { abierta } from './abierta';
import type { Autor, Tarjeta } from './tipos';
import type { RefTarjeta } from './ui';

export type TipoAnotacion = 'nota' | 'decision';
export interface Anotacion { id: string; archivo: string; linea: number; texto: string; tipo: TipoAnotacion; ts: string; autor: Autor }

export function anotacionesDe(t?: Pick<Tarjeta, 'anotaciones'>): Anotacion[] {
  const out: Anotacion[] = [];
  for (const [i, a] of (t?.anotaciones ?? []).entries()) {
    const d = (a.datos ?? {}) as Record<string, unknown>;
    const archivo = typeof d.archivo === 'string' ? d.archivo.replace(/^\.?\//, '') : '';
    const linea = Number(d.linea);
    const texto = typeof d.texto === 'string' ? d.texto.trim() : '';
    if (!archivo || !texto || !Number.isFinite(linea) || linea < 1) continue;
    const tipo: TipoAnotacion = /^decisi[oó]n$/i.test(String(d.tipo ?? '')) ? 'decision' : 'nota';
    out.push({ id: `${a.ts}#${i}`, archivo, linea, texto, tipo, ts: a.ts, autor: a.autor });
  }
  return out;
}

function leer<T>(k: string, def: T): T {
  try { const v = localStorage.getItem(k); return v ? (JSON.parse(v) as T) : def; } catch { return def; }
}
function guardar(k: string, v: unknown) {
  try { localStorage.setItem(k, JSON.stringify(v)); } catch { /* sin almacenamiento: dura la sesión */ }
}
const clave = (r: RefTarjeta) => `${r.host}/${r.tablero}/${r.id}`;

const estadoLocal = createRoot(() => {
  const [vistos, setVistos] = createSignal<Record<string, string[]>>(leer('amnesia.vistos', {}));
  const [resueltas, setResueltas] = createSignal<Record<string, string[]>>(leer('amnesia.anotResueltas', {}));
  return { vistos, setVistos, resueltas, setResueltas };
});

export const esVisto = (r: RefTarjeta, archivo: string) => (estadoLocal.vistos()[clave(r)] ?? []).includes(archivo);
export function alternarVisto(r: RefTarjeta, archivo: string, valor = !esVisto(r, archivo)) {
  estadoLocal.setVistos((m) => {
    const k = clave(r), xs = new Set(m[k] ?? []);
    if (valor) xs.add(archivo); else xs.delete(archivo);
    const n = { ...m, [k]: [...xs] };
    guardar('amnesia.vistos', n);
    return n;
  });
}
export const estaResuelta = (r: RefTarjeta, a: Anotacion) => (estadoLocal.resueltas()[clave(r)] ?? []).includes(a.id);
function resolver(r: RefTarjeta, a: Anotacion) {
  estadoLocal.setResueltas((m) => {
    const k = clave(r);
    const n = { ...m, [k]: [...new Set([...(m[k] ?? []), a.id])] };
    guardar('amnesia.anotResueltas', n);
    return n;
  });
}

/** «De acuerdo» con una decisión: queda en la bitácora y le llega al agente por el canal. */
export async function deAcuerdo(r: RefTarjeta, a: Anotacion) {
  await api.accion(r.host, r.tablero, r.id, 'nota', { texto: `de acuerdo con la decisión en ${a.archivo}:${a.linea} · «${a.texto}»` });
  resolver(r, a);
  void abierta.refetch();
}

/** «Comentar → al agente»: una nota de la persona, que el daemon entrega al agente por el canal
 *  («Comentario en NUB-071…») sin tocar su terminal (D-20), y queda en la bitácora. */
export async function comentar(r: RefTarjeta, a: Anotacion, texto: string) {
  await api.accion(r.host, r.tablero, r.id, 'nota', { texto: `${a.archivo}:${a.linea} · ${texto.trim()}` });
  if (a.tipo === 'decision') resolver(r, a);
  void abierta.refetch();
}

/** Paradas del recorrido: decisiones primero, luego notas (por archivo y línea), luego los archivos
 *  cambiados sin anotar. */
export interface Parada { archivo: string; anotacion?: Anotacion }
export function recorrido(anots: Anotacion[], archivos: string[]): Parada[] {
  const orden = (x: Anotacion, y: Anotacion) => x.archivo.localeCompare(y.archivo) || x.linea - y.linea;
  const dec = anots.filter((a) => a.tipo === 'decision').sort(orden);
  const notas = anots.filter((a) => a.tipo === 'nota').sort(orden);
  const anotados = new Set(anots.map((a) => a.archivo));
  return [
    ...dec.map((a) => ({ archivo: a.archivo, anotacion: a })),
    ...notas.map((a) => ({ archivo: a.archivo, anotacion: a })),
    ...archivos.filter((f) => !anotados.has(f)).map((archivo) => ({ archivo })),
  ];
}
