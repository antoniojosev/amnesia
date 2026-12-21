// Puente con el asistente de la Terminal general: la UI publica qué está viendo
// (PUT /api/ui/foco) y obedece sus órdenes de navegación (SSE /api/ui/eventos).
// Ambas rutas viven en el orquestador, que es quien sirve la interfaz.
import { createEffect, createRoot, on, onCleanup } from 'solid-js';
import { datos } from './datos';
import { estado } from './ui';

interface Navegacion { vista: 'card' | 'board' | 'mesa'; host?: string; tablero?: string; tarjeta?: string }

export function iniciarFoco() {
  createRoot(() => {
    const { ui } = estado;
    const ws = () => datos.workspaces().find((w) => w.clave === ui.ws);
    const foco = () => {
      const w = ws();
      if (ui.vista === 'card' && ui.cur) {
        const wc = datos.workspaces().find((x) => x.host === ui.cur!.host && x.tablero === ui.cur!.tablero);
        return { vista: 'card', host: ui.cur.host, tablero: ui.cur.tablero, tarjeta: ui.cur.id, superficie: ui.superficie, workspace: wc?.nombre ?? '' };
      }
      if (ui.vista === 'board' && w) return { vista: 'board', host: w.host, tablero: w.tablero, workspace: w.nombre, repo: ui.boardRepo ?? '' };
      return { vista: ui.vista, host: w?.host ?? '', tablero: w?.tablero ?? '', workspace: w?.nombre ?? '' };
    };
    let timer: number | undefined;
    createEffect(on(() => JSON.stringify(foco()), (cuerpo) => {
      window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        void fetch('/api/ui/foco', { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: cuerpo }).catch(() => {});
      }, 250);
    }));

    // EventSource reconecta solo; si el daemon no es orquestador (404) se cierra. Solo la pestaña visible lo
    // mantiene abierto: el navegador da 6 conexiones HTTP/1.1 por sitio y cada pestaña oculta con su
    // EventSource dejaba sin hueco a la que se recarga (se quedaba «cargando»).
    let es: EventSource | undefined;
    const abrir = () => {
      if (es) return;
      es = new EventSource('/api/ui/eventos');
      es.addEventListener('navegar', (e) => {
        let n: Navegacion;
        try { n = JSON.parse((e as MessageEvent).data); } catch { return; }
        if (n.vista === 'mesa') { estado.abrirMesa(); return; }
        const w = datos.workspaces().find((x) => x.host === n.host && x.tablero === n.tablero);
        if (!w) return;
        if (n.vista === 'board') estado.abrirTablero(w.clave);
        else if (n.vista === 'card' && n.tarjeta) estado.abrirTarjeta({ host: w.host, tablero: w.tablero, id: n.tarjeta }, w.clave);
      });
    };
    const cerrar = () => { es?.close(); es = undefined; };
    const alCambiar = () => (document.hidden ? cerrar() : abrir());
    alCambiar();
    document.addEventListener('visibilitychange', alCambiar);
    onCleanup(() => { document.removeEventListener('visibilitychange', alCambiar); cerrar(); });
  });
}
