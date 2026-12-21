// Lenguajes de CodeMirror, cargados bajo demanda (un chunk por lenguaje).
import type { Extension } from '@codemirror/state';

const CARGADORES: Record<string, () => Promise<Extension>> = {
  javascript: () => import('@codemirror/lang-javascript').then((m) => m.javascript()),
  jsx: () => import('@codemirror/lang-javascript').then((m) => m.javascript({ jsx: true })),
  typescript: () => import('@codemirror/lang-javascript').then((m) => m.javascript({ typescript: true })),
  tsx: () => import('@codemirror/lang-javascript').then((m) => m.javascript({ jsx: true, typescript: true })),
  json: () => import('@codemirror/lang-json').then((m) => m.json()),
  css: () => import('@codemirror/lang-css').then((m) => m.css()),
  html: () => import('@codemirror/lang-html').then((m) => m.html()),
  markdown: () => import('@codemirror/lang-markdown').then((m) => m.markdown()),
  python: () => import('@codemirror/lang-python').then((m) => m.python()),
  php: () => import('@codemirror/lang-php').then((m) => m.php()),
  go: () => import('@codemirror/lang-go').then((m) => m.go()),
  yaml: () => import('@codemirror/lang-yaml').then((m) => m.yaml()),
  sql: () => import('@codemirror/lang-sql').then((m) => m.sql()),
};

const cache = new Map<string, Extension>();

/** Extensión del lenguaje ya cargado (sin resaltado si no hay soporte). */
export const lenguajeCargado = (id: string): Extension => cache.get(id) ?? [];

/** Carga el lenguaje; un fallo de carga deja el archivo sin resaltado. */
export async function cargarLenguaje(id: string): Promise<void> {
  const c = CARGADORES[id];
  if (!c || cache.has(id)) return;
  try { cache.set(id, await c()); } catch { /* sin resaltado */ }
}

const ETIQUETAS: Record<string, string> = {
  go: 'Go', typescript: 'TypeScript', tsx: 'TSX', javascript: 'JavaScript', jsx: 'JSX', json: 'JSON', css: 'CSS', html: 'HTML',
  markdown: 'Markdown', python: 'Python', php: 'PHP', yaml: 'YAML', sql: 'SQL', shell: 'Shell', toml: 'TOML', rust: 'Rust',
  java: 'Java', xml: 'XML', makefile: 'Makefile', dockerfile: 'Dockerfile', texto: 'Texto plano',
};
export const etiquetaLenguaje = (id: string) => ETIQUETAS[id] ?? id;
