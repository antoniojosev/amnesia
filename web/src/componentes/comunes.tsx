// Piezas compartidas: iconos Lucide con el tinte del prototipo y glifos de estado.
import type { JSX } from 'solid-js';
import {
  Archive, BookOpen, ChevronDown, ChevronLeft, ChevronRight, ChevronsUpDown, Ellipsis, FilePlus, Folder, FolderGit2, FolderPlus, Inbox, LayoutGrid,
  PanelLeft, PanelRight, Plus, Scale, Search, Settings, ShieldCheck, Sparkles, Terminal,
} from 'lucide-solid';
import { GLIFO, type Ag } from '../lib/datos';

const ICONOS = {
  archive: Archive, 'book-open': BookOpen, 'chevrons-up-down': ChevronsUpDown, 'folder-git-2': FolderGit2,
  'chevron-down': ChevronDown, 'chevron-left': ChevronLeft, 'chevron-right': ChevronRight, ellipsis: Ellipsis,
  'file-plus': FilePlus, folder: Folder, 'folder-plus': FolderPlus, inbox: Inbox, 'layout-grid': LayoutGrid,
  'panel-left': PanelLeft, 'panel-right': PanelRight, plus: Plus, scale: Scale, search: Search, settings: Settings, 'shield-check': ShieldCheck, sparkles: Sparkles, terminal: Terminal,
};
export type NombreIcono = keyof typeof ICONOS;

/** El prototipo tiñe los SVG negros con filter:invert(x); estos son los colores equivalentes. */
export const TINTE = { '.85': '#d9d9d9', '.8': '#cccccc', '.75': '#bfbfbf', '.7': '#b3b3b3', '.62': '#9e9e9e' } as const;

export function Icono(p: { nombre: NombreIcono; tam: number; tinte: keyof typeof TINTE; style?: JSX.CSSProperties }) {
  const C = ICONOS[p.nombre];
  return <C size={p.tam} color={TINTE[p.tinte]} stroke-width={2} style={{ flex: 'none', display: 'block', ...p.style }} />;
}

/** Glifo de estado del agente (mono 11 px coloreado). */
export function Glifo(p: { ag: Ag; tam?: number; style?: JSX.CSSProperties }) {
  return (
    <span style={{ font: `${p.tam ?? 11}px var(--mono)`, color: GLIFO[p.ag][1], width: '10px', flex: 'none', ...p.style }}>
      {GLIFO[p.ag][0]}
    </span>
  );
}

/** "+184 −32" con el signo menos tipográfico (U+2212). */
export function textoDiff(d?: { anadidas: number; quitadas: number } | null): string {
  return d && (d.anadidas || d.quitadas) ? `+${d.anadidas} −${d.quitadas}` : '';
}
