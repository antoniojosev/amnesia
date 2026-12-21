// Enlaces clicables en las terminales.
// - URL http(s): se abren en el navegador. Las abre esta ventana, nunca el daemon: un daemon de otro entorno (otro
//   usuario, otra distro) no toca la pantalla. Un servidor de desarrollo en localhost de otro entorno también se
//   abre: el loopback es compartido.
// - Rutas de archivo (`web/src/x.ts:12:3`, `./a.go`, `/abs/…/b.py(7)`): abren el archivo en la pestaña Archivos de la
//   tarjeta o del hilo de esa terminal, en esa línea. Solo donde la terminal tiene tarjeta o hilo (la Terminal
//   general no tiene carpeta propia).
// - Hashes de commit (7 a 40 hex, con letras y cifras): abren ese commit en la pestaña Git.
import type { IBufferLine, ILink, ILinkProvider, Terminal } from '@xterm/xterm';

const URL_RE = /\bhttps?:\/\/[^\s"'<>`]+[^\s"'<>`.,;:!?)\]}]/g;

/** Las URL de un texto con su posición (columna de inicio, 0-based) — exportado para las pruebas. */
export function urlsDe(texto: string): { url: string; desde: number }[] {
  const out: { url: string; desde: number }[] = [];
  for (const m of texto.matchAll(URL_RE)) out.push({ url: m[0], desde: m.index ?? 0 });
  return out;
}

export function abrirURL(url: string) {
  try {
    const u = new URL(url);
    if (u.protocol !== 'http:' && u.protocol !== 'https:') return;
    window.open(u.toString(), '_blank', 'noopener,noreferrer');
  } catch { /* no es una URL */ }
}

// Extensiones que bastan para reconocer un nombre suelto (`README.md`) como archivo. Con una barra (`src/x`) o con
// `:línea` no hace falta: así `ejemplo.com` o `v1.2` en un texto no se subrayan.
const EXT_SUELTAS = new Set([
  'md', 'mdx', 'txt', 'go', 'mod', 'sum', 'ts', 'tsx', 'js', 'jsx', 'mjs', 'cjs', 'json', 'jsonc', 'yaml', 'yml', 'toml', 'ini',
  'css', 'scss', 'html', 'vue', 'svelte', 'astro', 'py', 'rb', 'rs', 'java', 'kt', 'swift', 'c', 'h', 'cc', 'cpp', 'hpp', 'cs',
  'php', 'sql', 'sh', 'bash', 'zsh', 'fish', 'ps1', 'lua', 'dart', 'ex', 'exs', 'erl', 'zig', 'proto', 'graphql', 'tf', 'lock', 'env', 'xml', 'csv',
]);
// Una ruta: opcional `./`, `../` o `/`; segmentos de nombre separados por `/`; el último con extensión o sin ella.
// Detrás, opcional `:línea[:columna]` o `(línea[,columna])` (el formato de tsc y de algunos compiladores).
const RUTA_RE = /(?<![\w./@~-])((?:\.{1,2}\/|\/)?(?:[\w@+-][\w.@+-]*\/)*[\w@+-][\w.@+-]*?(?:\.([A-Za-z0-9]{1,10}))?)(?::(\d+)(?::(\d+))?|\((\d+)(?:,(\d+))?\))?(?![\w/@-])/g;

export interface RutaEnTexto { texto: string; ruta: string; linea?: number; desde: number }

/** Las rutas de archivo de un texto: la ruta sin `:línea`, la línea si la trae y su posición (0-based). */
export function rutasDe(texto: string): RutaEnTexto[] {
  const tapadas = urlsDe(texto).map(({ url, desde }) => [desde, desde + url.length] as const);
  const out: RutaEnTexto[] = [];
  for (const m of texto.matchAll(RUTA_RE)) {
    const desde = m.index ?? 0;
    if (tapadas.some(([a, b]) => desde < b && desde + m[0].length > a)) continue;
    let ruta = m[1];
    // Un punto final es de la frase, no del nombre («mira src/a.ts.»).
    while (ruta.endsWith('.') && !/\/\.+$/.test(ruta)) ruta = ruta.slice(0, -1);
    const ext = /\.([A-Za-z0-9]{1,10})$/.exec(ruta.slice(ruta.lastIndexOf('/') + 1))?.[1];
    const lineaTxt = m[3] ?? m[5];
    const conBarra = ruta.includes('/');
    if (!ext && !lineaTxt) continue; // sin extensión ni línea: una carpeta o una palabra
    if (!conBarra && !lineaTxt && !EXT_SUELTAS.has(ext!.toLowerCase())) continue;
    if (!conBarra && lineaTxt && !ext) continue; // «nota:12» no es un archivo
    if (/^\d+(\.\d+)*$/.test(ruta)) continue; // versiones y números (1.2.3)
    if (ruta === '/' || ruta.endsWith('/')) continue;
    const linea = lineaTxt ? Number(lineaTxt) : undefined;
    const largo = lineaTxt ? m[0].length : ruta.length;
    out.push({ texto: texto.slice(desde, desde + largo), ruta, linea: linea && linea > 0 ? linea : undefined, desde });
  }
  return out;
}

// 7 a 40 caracteres hex que no estén pegados a otra palabra, ruta, UUID o color (#…).
const COMMIT_RE = /(?<![\w\-/.#:])[0-9a-f]{7,40}(?![\w\-/.])/g;

/** Los hashes de commit de un texto con su posición (0-based). Exige letras y cifras: «1234567» o «deadbeef» no. */
export function commitsDe(texto: string): { hash: string; desde: number }[] {
  const tapadas = [
    ...urlsDe(texto).map(({ url, desde }) => [desde, desde + url.length] as const),
    ...rutasDe(texto).map(({ texto: t, desde }) => [desde, desde + t.length] as const),
  ];
  const out: { hash: string; desde: number }[] = [];
  for (const m of texto.matchAll(COMMIT_RE)) {
    const desde = m.index ?? 0;
    if (!/\d/.test(m[0]) || !/[a-f]/.test(m[0])) continue;
    if (tapadas.some(([a, b]) => desde < b && desde + m[0].length > a)) continue;
    out.push({ hash: m[0], desde });
  }
  return out;
}

/** Qué hacer con una ruta o un commit de esta terminal: lo da la vista que la muestra (tarjeta o hilo). */
export interface DestinoEnlaces {
  abrirArchivo(ruta: string, linea?: number): void;
  abrirCommit(hash: string): void;
}

/**
 * Proveedor de enlaces para xterm: subraya URL, rutas y commits de la línea y los abre con clic (Ctrl/⌘ no hace
 * falta). destino() se lee al pintar y al hacer clic: sin él (Terminal general) solo las URL son enlaces.
 */
export function proveedorEnlaces(term: Terminal, destino: () => DestinoEnlaces | undefined = () => undefined): ILinkProvider {
  return {
    provideLinks(y: number, callback: (links: ILink[] | undefined) => void) {
      const linea: IBufferLine | undefined = term.buffer.active.getLine(y - 1);
      if (!linea) { callback(undefined); return; }
      const texto = linea.translateToString(true);
      const rango = (desde: number, largo: number) => ({ start: { x: desde + 1, y }, end: { x: desde + largo, y } });
      const links: ILink[] = urlsDe(texto).map(({ url, desde }) => ({
        text: url, range: rango(desde, url.length), activate: (_e: MouseEvent, t: string) => abrirURL(t),
      }));
      if (destino()) {
        for (const r of rutasDe(texto)) {
          links.push({ text: r.texto, range: rango(r.desde, r.texto.length), activate: () => destino()?.abrirArchivo(r.ruta, r.linea) });
        }
        for (const c of commitsDe(texto)) {
          links.push({ text: c.hash, range: rango(c.desde, c.hash.length), activate: () => destino()?.abrirCommit(c.hash) });
        }
      }
      callback(links.length ? links : undefined);
    },
  };
}
