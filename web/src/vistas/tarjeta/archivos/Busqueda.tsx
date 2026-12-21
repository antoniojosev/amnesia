// Panel de búsqueda en el repo (⇧⌘F): resultados agrupados por archivo.
import { For, Show, createMemo, onMount } from 'solid-js';
import { Icono } from '../../../componentes/comunes';
import type { Coincidencia } from '../../../lib/api';
import type { Modelo } from '../../../lib/archivos';

const MAX_POR_ARCHIVO = 6;

interface Grupo { ruta: string; dir: string; nombre: string; n: number; hits: Coincidencia[] }

function agrupar(rs: Coincidencia[]): Grupo[] {
  const por = new Map<string, Coincidencia[]>();
  for (const r of rs) por.set(r.ruta, [...(por.get(r.ruta) ?? []), r]);
  return [...por].map(([ruta, hits]) => {
    const i = ruta.lastIndexOf('/');
    return { ruta, dir: i >= 0 ? ruta.slice(0, i + 1) : '', nombre: ruta.slice(i + 1), n: hits.length, hits: hits.slice(0, MAX_POR_ARCHIVO) };
  });
}

export default function Busqueda(p: { m: Modelo; repo: string; tarjeta: string }) {
  let entrada!: HTMLInputElement;
  const b = () => p.m.s.buscar;
  const grupos = createMemo(() => agrupar(b().resultados));
  onMount(() => { entrada.focus(); entrada.select(); });
  const resumen = () => {
    if (b().error) return b().error!;
    if (!b().q.trim()) return `en ${p.repo || 'el repo'} · worktree de ${p.tarjeta}`;
    if (b().cargando) return 'buscando…';
    return `${b().resultados.length} resultados en ${grupos().length} archivos`;
  };
  return (
    <>
      <div style={{ flex: 'none', padding: '10px 10px 6px', 'border-bottom': '1px solid var(--fondo-control)', display: 'flex', 'flex-direction': 'column', gap: '6px' }}>
        <div style={{
          height: '30px', display: 'flex', 'align-items': 'center', gap: '8px', padding: '0 10px', background: 'var(--fondo-hondo)',
          border: '1px solid var(--fondo-hover)', 'border-radius': '7px',
        }}>
          <Icono nombre="search" tam={13} tinte=".62" />
          <input ref={entrada} value={b().q} placeholder="Buscar en el repo…"
            onInput={(e) => p.m.buscar(e.currentTarget.value)}
            onKeyDown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); p.m.cerrarBuscar(); } }}
            style={{ flex: '1', 'min-width': '0', background: 'none', border: 'none', outline: 'none', color: 'var(--texto)', font: '13px var(--sans)' }} />
        </div>
        <div style={{
          display: 'flex', gap: '10px', 'font-size': '11px', padding: '0 2px', color: b().error ? 'var(--error)' : 'var(--texto-meta)',
        }}><span>{resumen()}</span></div>
      </div>
      <div style={{ flex: '1', 'min-height': '0', overflow: 'auto', padding: '6px' }}>
        <For each={grupos()}>
          {(g) => (
            <div style={{ display: 'flex', 'flex-direction': 'column', gap: '1px', 'margin-bottom': '6px' }}>
              <div style={{
                display: 'flex', 'align-items': 'center', gap: '6px', height: '24px', padding: '0 6px', font: '12px var(--mono)', color: 'var(--texto-2)',
              }}>
                <Icono nombre="chevron-down" tam={11} tinte=".62" />
                <span style={{ color: 'var(--texto-meta)', 'white-space': 'nowrap', overflow: 'hidden', 'text-overflow': 'ellipsis', flex: 'none', 'max-width': '120px' }}>{g.dir}</span>
                <span style={{ flex: '1', 'white-space': 'nowrap', overflow: 'hidden', 'text-overflow': 'ellipsis' }}>{g.nombre}</span>
                <span style={{ color: 'var(--texto-meta)', 'font-size': '11px' }}>{g.n}</span>
              </div>
              <For each={g.hits}>
                {(h) => (
                  <div class="h-fila" onClick={() => void p.m.abrir(h.ruta, h.linea, b().q.trim())} style={{
                    display: 'flex', gap: '8px', 'align-items': 'baseline', height: '24px', padding: '0 6px 0 24px', 'border-radius': '5px',
                    cursor: 'pointer', font: '12px var(--mono)', color: 'var(--texto-meta)', 'white-space': 'nowrap', overflow: 'hidden',
                  }}>
                    <span style={{ color: 'var(--texto-meta)', width: '28px', 'text-align': 'right', flex: 'none' }}>{h.linea}</span>
                    <span style={{ overflow: 'hidden', 'text-overflow': 'ellipsis', color: 'var(--texto-2)' }}>{h.texto.trim()}</span>
                  </div>
                )}
              </For>
            </div>
          )}
        </For>
        <Show when={!b().q.trim()}>
          <div style={{ padding: '20px 10px', color: 'var(--texto-meta)', 'font-size': '12px', 'text-align': 'center' }}>
            Escribe para buscar en todo el repo.
          </div>
        </Show>
        <Show when={b().q.trim() && !b().cargando && !b().error && b().resultados.length === 0}>
          <div style={{ padding: '20px 10px', color: 'var(--texto-meta)', 'font-size': '12px', 'text-align': 'center' }}>sin resultados</div>
        </Show>
      </div>
    </>
  );
}
