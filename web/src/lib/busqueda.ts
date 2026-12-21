// Buscador del tablero (T04): un campo para Tarjetas e Hilos. Un ID («106», «NUB-106», «YO-1», «NUB-H3»)
// salta a la tarjeta o al hilo; si no, filtra por lo que el cliente tiene a mano (título, ID, repo, rama,
// responsable, motivo de la sesión; en hilos, nombre, resumen y última línea). Spec, cierres y bitácora
// no llegan al cliente: hace falta un endpoint de búsqueda (PENDIENTES-BACK § Auditoría · tablero).
import type { TarjetaVista } from './datos';
import type { HiloVista } from './api';

/** Prefijos de tipo que trae la importación («Card:», «Fix:»…): se pintan como chip (H14). */
const PREFIJO = /^\s*(card|fix|feature|feat|bug|chore|refactor|docs|hotfix)\s*:\s*/i;

export function partirTitulo(titulo: string): { tipo?: string; texto: string } {
  const m = PREFIJO.exec(titulo);
  if (!m || m[0].length >= titulo.length) return { texto: titulo };
  const tipo = m[1].toLowerCase();
  return { tipo: tipo === 'feat' ? 'feature' : tipo, texto: titulo.slice(m[0].length) };
}

/** Lo que el texto pide como ID, o nada si no lo parece. */
export function comoId(q: string): { prefijo?: string; hilo: boolean; n: number } | undefined {
  const s = q.trim();
  let m = /^#?(\d{1,6})$/.exec(s);
  if (m) return { hilo: false, n: Number(m[1]) };
  m = /^([a-z][a-z0-9]*)-(h?)(\d{1,6})$/i.exec(s);
  if (m) return { prefijo: m[1].toUpperCase(), hilo: !!m[2], n: Number(m[3]) };
  return undefined;
}

const numDe = (id: string) => { const m = /-H?(\d+)$/i.exec(id); return m ? Number(m[1]) : NaN; };
const prefDe = (id: string) => id.split('-')[0].toUpperCase();

/** La tarjeta que nombra el ID. Prefiere la del workspace activo; sin prefijo, solo busca en él. */
export function tarjetaPorId(q: string, todas: TarjetaVista[], ws: string): TarjetaVista | undefined {
  const id = comoId(q);
  if (!id || id.hilo) return undefined;
  const candidatas = todas.filter((t) => numDe(t.id) === id.n && (id.prefijo ? prefDe(t.id) === id.prefijo : t.ws === ws));
  return candidatas.find((t) => t.ws === ws) ?? candidatas[0];
}

/** El hilo que nombra «NUB-H3» o «H3» (con o sin ceros). */
export function hiloPorId(q: string, lista: HiloVista[], clave: (h: HiloVista) => string): HiloVista | undefined {
  const s = q.trim().toUpperCase();
  const m = /^(?:([A-Z][A-Z0-9]*)-)?H(\d{1,6})$/.exec(s);
  if (!m) return undefined;
  const n = Number(m[2]);
  return lista.find((h) => { const k = clave(h).toUpperCase(); return numDe(k) === n && (!m[1] || prefDe(k) === m[1]); });
}

const normal = (s: string) => s.toLowerCase().normalize('NFD').replace(/[̀-ͯ]/g, '');

/** Todas las palabras del texto aparecen en alguno de los campos. */
export function coincide(q: string, campos: (string | undefined | null)[]): boolean {
  const palabras = normal(q).split(/\s+/).filter(Boolean);
  if (!palabras.length) return true;
  const heno = normal(campos.filter(Boolean).join(' \u0001 '));
  return palabras.every((p) => heno.includes(p));
}

export const camposTarjeta = (t: TarjetaVista) =>
  [t.id, t.titulo, t.repo, t.rama, t.responsable, t.sesion?.motivo, t.padre, ...(t.etiquetas ?? [])];
