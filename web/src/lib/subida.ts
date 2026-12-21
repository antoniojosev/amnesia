// Soltar archivos en Archivos (P6 · Q-28 · D-10): el destino es la carpeta bajo el cursor (árbol) o la del
// archivo abierto (editor). Antes de subir, la hoja «Subir N archivos → ruta» dice qué sobrescribe (ámbar,
// con «guardar como -2») y qué no se sube y por qué. El daemon guarda texto de hasta 2 MiB por archivo
// (archivos.MaxTam) y valida cada ruta dentro del worktree (Raiz.RutaSegura).
import { createSignal } from 'solid-js';
import type { RefTarjeta } from './ui';

export const MAX_SUBIDA = 2 << 20;
export interface ArchivoSuelto { ruta: string; archivo: File }
export interface PedidoSubida { ref: RefTarjeta; dir: string; archivos: ArchivoSuelto[] }

export const [pedidoSubida, setPedidoSubida] = createSignal<PedidoSubida | null>(null);

/** ¿El arrastre trae archivos del sistema (no texto ni una fila de la propia app)? */
export const traeArchivos = (e: DragEvent) => !!e.dataTransfer && [...e.dataTransfer.types].includes('Files');

/** Archivos soltados, recorriendo carpetas con su estructura (rutas relativas a la carpeta destino). */
export async function leerSoltados(dt: DataTransfer): Promise<ArchivoSuelto[]> {
  const entradas = [...dt.items].map((i) => (i.kind === 'file' ? i.webkitGetAsEntry?.() : null));
  if (!entradas.some(Boolean)) return [...dt.files].map((archivo) => ({ ruta: archivo.name, archivo }));
  const out: ArchivoSuelto[] = [];
  const recorrer = async (e: FileSystemEntry, prefijo: string): Promise<void> => {
    if (e.isFile) {
      const archivo = await new Promise<File>((ok, mal) => (e as FileSystemFileEntry).file(ok, mal));
      out.push({ ruta: `${prefijo}${e.name}`, archivo });
    } else if (e.isDirectory) {
      const lector = (e as FileSystemDirectoryEntry).createReader();
      let lote: FileSystemEntry[];
      do {
        lote = await new Promise<FileSystemEntry[]>((ok, mal) => lector.readEntries(ok, mal));
        for (const h of lote) await recorrer(h, `${prefijo}${e.name}/`);
      } while (lote.length);
    }
  };
  for (const e of entradas) if (e) await recorrer(e, '');
  return out;
}

/** Por qué un archivo no se sube, o nada si se puede. */
export async function motivoNoSube(f: File): Promise<string> {
  if (f.size > MAX_SUBIDA) return `supera ${MAX_SUBIDA >> 20} MB`;
  const muestra = new Uint8Array(await f.slice(0, 8192).arrayBuffer());
  if (muestra.includes(0)) return 'binario · el daemon solo guarda texto';
  return '';
}

export function tamano(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1 << 20) return `${Math.round(n / 1024)} KB`;
  return `${(n / (1 << 20)).toFixed(1).replace('.', ',')} MB`;
}

/** «README.md» → «README-2.md»; «Makefile» → «Makefile-2». */
export function conSufijo(ruta: string, n = 2): string {
  const barra = ruta.lastIndexOf('/');
  const nombre = ruta.slice(barra + 1), dir = ruta.slice(0, barra + 1);
  const punto = nombre.lastIndexOf('.');
  return punto > 0 ? `${dir}${nombre.slice(0, punto)}-${n}${nombre.slice(punto)}` : `${dir}${nombre}-${n}`;
}
