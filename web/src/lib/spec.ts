// Spec viva (P4): estado de cada casilla entre versiones, borrador local por persona y diff de versiones.
// Las marcas sobreviven por texto idéntico (lo hace el daemon al publicar); una casilla con el texto
// cambiado o nueva queda «?» ámbar hasta que alguien la mira. «Mirada» se guarda en este navegador.
import { createRoot, createSignal } from 'solid-js';
import type { Casilla, SpecVersion } from './tipos';
import { api } from './api';
import { abierta } from './abierta';
import type { RefTarjeta } from './ui';
import type { EstadoCasilla } from '../componentes/base';

/** Misma normalización que el daemon (domain.normalizar): minúsculas y espacios colapsados. */
export const normalizar = (s: string) => s.toLowerCase().split(/\s+/).filter(Boolean).join(' ');

const clave = (r: RefTarjeta) => `${r.host}/${r.tablero}/${r.id}`;

function leer<T>(k: string, def: T): T {
  try { const v = localStorage.getItem(k); return v ? (JSON.parse(v) as T) : def; } catch { return def; }
}
function guardar(k: string, v: unknown) {
  try { if (v === undefined) localStorage.removeItem(k); else localStorage.setItem(k, JSON.stringify(v)); } catch { /* sin almacenamiento: dura lo que la pestaña */ }
}

export type Novedad = 'cambiada' | 'nueva';
export interface CasillaVista extends Casilla { novedad?: Novedad; vista: boolean; estado: EstadoCasilla }

// ---- «mirada»: casillas cambiadas o nuevas que alguien ya vio ----
const mirada = createRoot(() => {
  const [vistas, setVistas] = createSignal<Record<string, string[]>>(leer('amnesia.specVistas', {}));
  const k = (r: RefTarjeta, v: number) => `${clave(r)}#${v}`;
  return {
    es: (r: RefTarjeta, v: number, texto: string) => (vistas()[k(r, v)] ?? []).includes(normalizar(texto)),
    marcar(r: RefTarjeta, v: number, texto: string) {
      const n = normalizar(texto), kk = k(r, v);
      setVistas((m) => {
        const sig = { ...m, [kk]: [...new Set([...(m[kk] ?? []), n])] };
        guardar('amnesia.specVistas', sig);
        return sig;
      });
    },
  };
});
export const marcarVista = mirada.marcar;

/** Casillas de la versión `i` con su novedad respecto de la anterior: cambiada (sustituye a una
 *  quitada, en orden) o nueva (no sustituye a ninguna). Sin anterior, ninguna es novedad. */
export function casillasVista(r: RefTarjeta, specs: SpecVersion[], i = specs.length - 1): CasillaVista[] {
  const v = specs[i];
  if (!v) return [];
  const prev = specs[i - 1];
  const antes = new Set((prev?.hecho_cuando ?? []).map((c) => normalizar(c.texto)));
  const ahora = new Set((v.hecho_cuando ?? []).map((c) => normalizar(c.texto)));
  let quitadas = (prev?.hecho_cuando ?? []).filter((c) => !ahora.has(normalizar(c.texto))).length;
  return (v.hecho_cuando ?? []).map((c) => {
    let novedad: Novedad | undefined;
    if (prev && !antes.has(normalizar(c.texto))) {
      novedad = quitadas > 0 ? 'cambiada' : 'nueva';
      if (quitadas > 0) quitadas--;
    }
    const vista = !novedad || mirada.es(r, v.version, c.texto);
    const estado: EstadoCasilla = c.marcada ? 'hecha' : novedad && !vista ? 'cambiada' : 'pendiente';
    return { ...c, novedad, vista, estado };
  });
}

// ---- diff entre versiones ----
export interface DiffSpec {
  que?: { antes: string; despues: string };
  mas: string[];
  menos: string[];
  /** Pares quitada → puesta en su lugar (la «~» de las versiones). */
  cambiadas: number;
}
export function diffSpec(v: Pick<SpecVersion, 'que' | 'hecho_cuando'>, prev?: Pick<SpecVersion, 'que' | 'hecho_cuando'>): DiffSpec {
  const antes = new Set((prev?.hecho_cuando ?? []).map((c) => normalizar(c.texto)));
  const ahora = new Set((v.hecho_cuando ?? []).map((c) => normalizar(c.texto)));
  const mas = (v.hecho_cuando ?? []).filter((c) => !antes.has(normalizar(c.texto))).map((c) => c.texto);
  const menos = (prev?.hecho_cuando ?? []).filter((c) => !ahora.has(normalizar(c.texto))).map((c) => c.texto);
  const que = prev && prev.que.trim() !== v.que.trim() ? { antes: prev.que, despues: v.que } : undefined;
  return { que, mas, menos, cambiadas: Math.min(mas.length, menos.length) };
}

/** Lo que cambió en medio de dos textos (prefijo y sufijo comunes fuera), por palabras. */
export function tramoCambiado(antes: string, despues: string): { pre: string; quitado: string; puesto: string; post: string } {
  const a = antes.split(/(\s+)/), b = despues.split(/(\s+)/);
  let i = 0;
  while (i < a.length && i < b.length && a[i] === b[i]) i++;
  let j = 0;
  while (j < a.length - i && j < b.length - i && a[a.length - 1 - j] === b[b.length - 1 - j]) j++;
  return {
    pre: a.slice(0, i).join(''), quitado: a.slice(i, a.length - j).join(''),
    puesto: b.slice(i, b.length - j).join(''), post: a.slice(a.length - j).join(''),
  };
}

// ---- borrador local (por persona y tarjeta): el agente sigue con la versión publicada ----
export interface Borrador { base: number; que: string; casillas: string[] }

const borradores = createRoot(() => {
  const [todos, setTodos] = createSignal<Record<string, Borrador>>(leer('amnesia.specBorradores', {}));
  return {
    de: (r: RefTarjeta) => todos()[clave(r)],
    poner(r: RefTarjeta, b: Borrador | undefined) {
      setTodos((m) => {
        const sig = { ...m };
        if (b) sig[clave(r)] = b; else delete sig[clave(r)];
        guardar('amnesia.specBorradores', sig);
        return sig;
      });
    },
  };
});
export const borrador = borradores.de;
export const ponerBorrador = borradores.poner;

export function borradorDesde(v?: SpecVersion): Borrador {
  return { base: v?.version ?? 0, que: v?.que ?? '', casillas: (v?.hecho_cuando ?? []).map((c) => c.texto) };
}

/** Cuántos cambios lleva el borrador sobre su base: el «Qué» cuenta uno; cada casilla puesta o quitada, uno. */
export function cambiosBorrador(b: Borrador, base?: SpecVersion): number {
  const d = diffSpec({ que: b.que, hecho_cuando: limpias(b).map((texto) => ({ texto, marcada: false })) }, base ?? { que: '', hecho_cuando: [] });
  const orden = !d.mas.length && !d.menos.length && limpias(b).join('\n') !== (base?.hecho_cuando ?? []).map((c) => c.texto).join('\n');
  return (d.que || (!base && b.que.trim()) ? 1 : 0) + Math.max(d.mas.length, d.menos.length) + (orden ? 1 : 0);
}

export const limpias = (b: Borrador) => b.casillas.map((c) => c.trim()).filter(Boolean);

/** Texto que entiende el daemon (domain.SepararSpec): el «Qué» y luego «Hecho cuando» con casillas.
 *  Las casillas de texto idéntico a una marcada de la base salen marcadas: la marca sobrevive. */
export function textoBorrador(b: Borrador, base?: SpecVersion): string {
  const marcadas = new Set((base?.hecho_cuando ?? []).filter((c) => c.marcada).map((c) => normalizar(c.texto)));
  const cas = limpias(b).map((t) => `- [${marcadas.has(normalizar(t)) ? 'x' : ' '}] ${t}`).join('\n');
  return `${b.que.trim()}\n\nHecho cuando\n${cas}`;
}

/** Marcar es un hecho, no un cambio de texto: va directo al daemon (no al borrador). */
export async function marcarCasilla(r: RefTarjeta, indice: number, valor: boolean): Promise<void> {
  try {
    await api.accion(r.host, r.tablero, r.id, 'casilla', { indice, valor });
  } finally { void abierta.refetch(); }
}

/** «Pegar y separar» (P7 · Q-34): primera línea → título (si es corta y no es casilla), párrafos → «Qué»,
 *  listas con «- [ ]» o viñetas bajo un encabezado tipo «Hecho cuando / Criterios» → casillas. */
export function separarPegado(texto: string): { titulo?: string; que: string; casillas: string[] } | null {
  const lineas = texto.replace(/\r\n/g, '\n').split('\n');
  if (lineas.filter((l) => l.trim()).length < 2) return null;
  const encabezado = /^\s*(#{1,6}\s*)?(\*\*)?\s*(hecho cuando|criterios( de aceptaci[oó]n)?|acceptance criteria|definition of done|definici[oó]n de hecho|dod)\s*:?\s*(\*\*)?\s*:?\s*$/i;
  const casilla = /^\s*[-*]\s+\[[ xX]\]\s+(.*\S)\s*$/;
  const vineta = /^\s*(?:[-*•]|\d+[.)])\s+(.*\S)\s*$/;
  let i = 0;
  while (i < lineas.length && !lineas[i].trim()) i++;
  let titulo: string | undefined;
  const primera = lineas[i]?.trim() ?? '';
  if (primera && !casilla.test(primera) && !encabezado.test(primera) && primera.length <= 120) {
    titulo = primera.replace(/^#{1,6}\s*/, '').replace(/^\*\*(.*)\*\*$/, '$1').trim();
    i++;
  }
  const que: string[] = [];
  const casillas: string[] = [];
  let enHecho = false;
  for (; i < lineas.length; i++) {
    const l = lineas[i];
    if (encabezado.test(l)) { enHecho = true; continue; }
    const c = casilla.exec(l);
    if (c) { casillas.push(c[1]); continue; }
    const v = enHecho ? vineta.exec(l) : null;
    if (v) { casillas.push(v[1]); continue; }
    if (/^\s*#{1,6}\s*(qu[eé]|descripci[oó]n|contexto)\s*:?\s*$/i.test(l)) continue;
    if (enHecho && l.trim() && !v) enHecho = false;
    que.push(l);
  }
  return { titulo, que: que.join('\n').replace(/\n{3,}/g, '\n\n').trim(), casillas };
}
