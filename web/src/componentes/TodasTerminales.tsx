// «Todas ▾» del dock (P5, Q-22): toda terminal viva de la ventana, agrupada (tarjetas por workspace ·
// hilos · sueltas), con su glifo, lo que corre en primer plano y «×». Clic lleva a donde vive (el tab
// de su tarjeta o su pestaña del dock); «×» cierra sin ir a ella y pregunta si hay proceso vivo (D-05).
import { For, Show, createMemo, createSignal } from 'solid-js';
import Flotante from './base/Flotante';
import { datos } from '../lib/datos';
import { permisos } from '../lib/permisos';
import { cerrarTerminal } from '../lib/cierre';
import {
  alcance, glifoTerminal, grupoTerminal, nombre, nombreEnTarjeta, primerPlano, terminales, verTerminal, type TerminalVista,
} from '../lib/terminales';
import { estado } from '../lib/ui';

interface Grupo { titulo: string; filas: TerminalVista[] }

export default function TodasTerminales(p: { ancla: HTMLElement; onCerrar: () => void; onError: (m: string) => void }) {
  const [aviso, setAviso] = createSignal('');
  const tarjetaDe = (t: TerminalVista) => datos.tarjetas().find((x) => x.host === t.host && x.id === t.tarjeta);
  const wsNombre = (host: string, ws?: string) => datos.workspaces().find((w) => w.host === host && (w.clave === ws || w.nombre === ws))?.nombre ?? ws ?? '';

  const grupos = createMemo<Grupo[]>(() => {
    const porWs = new Map<string, TerminalVista[]>();
    const hilos: TerminalVista[] = [];
    const sueltas: TerminalVista[] = [];
    for (const t of terminales.lista()) {
      const g = grupoTerminal(t);
      if (g === 'tarjeta') {
        const ws = wsNombre(t.host, tarjetaDe(t)?.ws ?? t.workspace);
        porWs.set(ws, [...(porWs.get(ws) ?? []), t]);
      } else if (g === 'hilo') hilos.push(t);
      else sueltas.push(t);
    }
    const out: Grupo[] = [...porWs].map(([ws, filas]) => ({ titulo: ws ? `Tarjetas · ${ws}` : 'Tarjetas', filas }));
    if (hilos.length) out.push({ titulo: 'Hilos', filas: hilos });
    if (sueltas.length) out.push({ titulo: 'Sueltas', filas: sueltas });
    return out;
  });

  const etiqueta = (t: TerminalVista) => {
    if (grupoTerminal(t) === 'tarjeta') {
      const tj = tarjetaDe(t);
      return `${nombreEnTarjeta(t)}${tj?.grupo === 'done' ? ' · tarjeta en hecho' : ''}`;
    }
    if (grupoTerminal(t) === 'hilo') return `${t.estado?.titulo || 'hilo'} · ${nombre(t)}`;
    const dock = estado.ui.dockTabs.find((x) => x.id === t.clave);
    return `${alcance(t)} ${dock?.etiqueta ?? nombre(t)}`;
  };
  const cuando = (t: TerminalVista) => {
    if (permisos.deTerminal(t.host, t.id)) return { texto: 'permiso', color: 'var(--atencion-texto)' };
    if (!t.estado) return { texto: 'sin sensor', color: 'var(--texto-meta)' };
    const fg = primerPlano(t);
    return { texto: fg || '—', color: 'var(--texto-meta)' };
  };

  function cerrar(t: TerminalVista) {
    const tj = tarjetaDe(t);
    cerrarTerminal({ host: t.host, id: t.id, nombre: grupoTerminal(t) === 'tarjeta' ? nombreEnTarjeta(t) : etiqueta(t), donde: tj?.id })
      .catch((e) => p.onError(e instanceof Error ? e.message : String(e)));
  }

  // Al pie: las de tarjetas en hecho. Las que tengan proceso vivo no se tocan (D-05).
  const enHecho = () => terminales.lista().filter((t) => tarjetaDe(t)?.grupo === 'done');
  async function cerrarHecho() {
    const vivas = enHecho().filter((t) => primerPlano(t));
    const libres = enHecho().filter((t) => !primerPlano(t));
    for (const t of libres) {
      try { await cerrarTerminal({ host: t.host, id: t.id, nombre: nombreEnTarjeta(t), donde: t.tarjeta }); } catch { /* sigue con las demás */ }
    }
    setAviso(vivas.length ? `${vivas.length} con un proceso vivo se quedan abiertas.` : '');
  }

  return (
    <Flotante ancla={p.ancla} onCerrar={p.onCerrar} alinear="derecha" ancho={380} data-flotante="todas-terminales">
      <Show when={grupos().length} fallback={<div style={{ padding: '10px', font: 'var(--t-2)', color: 'var(--texto-meta)' }}>No hay terminales vivas.</div>}>
        <div style={{ 'max-height': '60vh', 'overflow-y': 'auto' }}>
          <For each={grupos()}>{(g, i) => (
            <>
              <Show when={i() > 0}><div class="b-menu__separador" role="separator" /></Show>
              <div class="b-menu__titulo t-meta" style={{ display: 'flex' }}>
                <span style={{ flex: '1' }}>{g.titulo}</span>
                <Show when={i() === 0}><span>primer plano</span></Show>
              </div>
              <For each={g.filas}>{(t) => {
                const gl = () => glifoTerminal(t);
                const tj = () => tarjetaDe(t);
                return (
                  <div class="b-menu__item" role="button" tabIndex={0} data-terminal={t.clave} title={gl().titulo}
                    onClick={() => { p.onCerrar(); verTerminal(t); }}
                    onKeyDown={(e) => { if (e.key === 'Enter') { p.onCerrar(); verTerminal(t); } }}>
                    <span class="b-menu__glifo" style={{ color: gl().color }}>{gl().g}</span>
                    <Show when={tj()}>
                      <span style={{ font: 'var(--m-meta)', color: datos.workspaces().find((w) => w.clave === tj()!.ws)?.color ?? 'var(--texto-meta)' }}>{tj()!.id}</span>
                    </Show>
                    <span class="b-menu__texto">{etiqueta(t)}</span>
                    <span style={{ font: 'var(--m-meta)', color: cuando(t).color, 'max-width': '120px', overflow: 'hidden', 'text-overflow': 'ellipsis' }}>{cuando(t).texto}</span>
                    <span class="h-x" role="button" aria-label={`Cerrar ${etiqueta(t)}`} title="Cerrar"
                      onClick={(e) => { e.stopPropagation(); cerrar(t); }}
                      style={{ 'font-size': '12px', color: 'var(--texto-meta)', padding: '0 2px', cursor: 'pointer' }}>×</span>
                  </div>
                );
              }}</For>
            </>
          )}</For>
        </div>
        <Show when={enHecho().length || aviso()}>
          <div class="b-menu__separador" role="separator" />
          <Show when={enHecho().length}>
            <button type="button" class="b-menu__item" data-cerrar-hecho onClick={() => void cerrarHecho()}>
              <span class="b-menu__texto">Cerrar las de tarjetas en hecho</span>
              <span class="b-menu__derecha">{enHecho().length}</span>
            </button>
          </Show>
          <Show when={aviso()}><div style={{ padding: '4px 10px 6px', font: 'var(--t-2)', color: 'var(--texto-meta)' }}>{aviso()}</div></Show>
        </Show>
      </Show>
    </Flotante>
  );
}
