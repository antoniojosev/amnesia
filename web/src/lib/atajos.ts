// Atajos globales: 1–9 tablero del workspace n · ⌘1–8 tab n · ⌘9 último tab ·
// ⌘K paleta · ⌘, Configuración · ⌃` Terminal general · b o ⌘⇧B Bandeja · n Nueva tarjeta (Nuevo workspace si no hay) · \ Lateral ·
// Esc cierra en cascada (paleta → Bandeja → menú → hoja → vista sin tab → selección).
// En el navegador, Ctrl+dígito lo captura el propio navegador: Alt+dígito hace lo mismo (ver DUDAS.md).
import { estado } from './ui';
import { paneles } from './paneles';
import { datos } from './datos';

export function atajos(e: KeyboardEvent) {
  const { ui, setUi, cerrarCapas } = estado;
  const mod = e.metaKey || e.ctrlKey;
  const objetivo = e.target as HTMLElement | null;
  const enTerminal = !!objetivo?.closest?.('.xterm');

  // Dentro de una terminal, Ctrl+K es del shell (borrar hasta el final de la línea).
  if (mod && e.key === 'k' && !enTerminal) {
    e.preventDefault();
    setUi({ cmd: !ui.cmd, cmdQ: '' });
    return;
  }
  if (e.ctrlKey && (e.key === '`' || e.code === 'Backquote')) {
    e.preventDefault();
    estado.alternarTerminal();
    return;
  }
  if (mod && e.key === ',') {
    e.preventDefault();
    estado.abrirConfig();
    return;
  }
  if (mod && e.shiftKey && (e.key === 'B' || e.key === 'b')) {
    e.preventDefault();
    setUi({ pop: !ui.pop, popDetalle: false });
    return;
  }
  // Tabs: ⌘1–8 el tab n, ⌘9 el último (Alt+dígito como alternativa cuando el navegador se queda el Ctrl).
  if ((mod || e.altKey) && !e.shiftKey && /^[1-9]$/.test(e.key) && !enTerminal) {
    const n = Number(e.key);
    const i = n === 9 ? ui.tabs.length - 1 : n - 1;
    if (ui.tabs[i]) { e.preventDefault(); estado.activarTab(i); }
    return;
  }

  const enCampo = objetivo?.closest?.('input, textarea, select, [contenteditable="true"], .xterm');
  if (e.key === 'Escape') {
    if (ui.cmd || ui.pop) { cerrarCapas(); return; }
    if (!enCampo && ui.vista === 'board' && ui.sel && !document.querySelector('[role="dialog"], [role="menu"]')) { setUi('sel', null); return; }
    if (ui.cmd || ui.pop || ui.nuevaTarjeta || ui.anadirRepo || ui.contextoWs || ui.menuWs || ui.moverAbierto || ui.nuevoWorkspace) { cerrarCapas(); return; }
    if (!enCampo && ui.vista === 'permisos') { estado.volver(); return; }
    return;
  }
  if (enCampo || mod || e.altKey || ui.cmd || ui.nuevaTarjeta || ui.anadirRepo || ui.contextoWs) return;
  // Tablero: ↵ abre la tarjeta seleccionada; t la abre en su terminal y lanza o retoma la sesión.
  if (ui.vista === 'board' && ui.sel && (e.key === 'Enter' || e.key === 't')) {
    const t = datos.tarjetas().find((x) => x.host === ui.sel!.host && x.tablero === ui.sel!.tablero && x.id === ui.sel!.id);
    if (t) {
      e.preventDefault();
      if (e.key === 'Enter') estado.abrirTarjeta(ui.sel, t.ws);
      else document.querySelector<HTMLButtonElement>('[data-trabajar-sel]')?.click();
    }
    return;
  }
  if (e.key === 'N' && e.shiftKey) { e.preventDefault(); setUi({ nuevoHilo: { repo: null }, menuWs: false }); return; }
  if (e.key === 'b') { e.preventDefault(); setUi({ pop: !ui.pop, popDetalle: false }); return; }
  if (e.key === 'n') {
    e.preventDefault();
    // Sin workspaces una tarjeta no tiene dónde ir: n abre Nuevo workspace (V3).
    if (datos.foto.generada !== '' && datos.workspaces().length === 0) setUi({ nuevoWorkspace: true, menuWs: false });
    else setUi({ nuevaTarjeta: { repo: null }, menuWs: false });
  }
  else if (e.key === 'v' && ui.vista === 'mesa') setUi('mesaModo', ui.mesaModo === 'home' ? 'kanban' : ui.mesaModo === 'kanban' ? 'list' : 'home');
  else if (/^[1-9]$/.test(e.key)) { const w = datos.workspaces()[Number(e.key) - 1]; if (w) estado.abrirTablero(w.clave); }
  else if (e.key === '\\') paneles.alternarLateral();
}
