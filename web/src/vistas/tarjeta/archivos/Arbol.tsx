// Árbol perezoso del explorador: cada carpeta pide su nivel al abrirse.
import { For, Show, createSignal, onMount } from 'solid-js';
import type { EntradaArchivo } from '../../../lib/api';
import type { Modelo } from '../../../lib/archivos';
import { estado } from '../../../lib/ui';
import { leerSoltados, setPedidoSubida, traeArchivos } from '../../../lib/subida';

// Soltar archivos (P6 · Q-28): el destino es la carpeta bajo el cursor (un archivo cuenta como su
// carpeta); se resalta su fila y, tras 600 ms encima, se expande. En solo lectura no se puede soltar:
// sin preventDefault el navegador pone el cursor «no permitido».
const [destino, setDestino] = createSignal<string | null>(null);
let temporizador: ReturnType<typeof setTimeout> | undefined;
const carpetaDe = (e: EntradaArchivo) => (e.dir ? e.ruta : e.ruta.slice(0, Math.max(0, e.ruta.lastIndexOf('/'))));

/** Manejadores de soltar sobre una zona cuyo destino es `dir`. */
export function zonaSoltar(m: Modelo, dir: () => string, alEntrar?: () => void) {
  const permitido = () => !m.s.meta?.soloLectura;
  return {
    onDragOver: (e: DragEvent) => {
      if (!traeArchivos(e)) return;
      e.stopPropagation();
      if (!permitido()) { if (e.dataTransfer) e.dataTransfer.dropEffect = 'none'; return; }
      e.preventDefault();
      if (e.dataTransfer) e.dataTransfer.dropEffect = 'copy';
      if (destino() !== dir()) {
        setDestino(dir());
        clearTimeout(temporizador);
        if (alEntrar) temporizador = setTimeout(alEntrar, 600);
      }
    },
    onDragLeave: (e: DragEvent) => {
      if ((e.currentTarget as HTMLElement).contains(e.relatedTarget as Node)) return;
      clearTimeout(temporizador);
      setDestino(null);
    },
    onDrop: async (e: DragEvent) => {
      if (!traeArchivos(e) || !permitido()) return;
      e.preventDefault(); e.stopPropagation();
      clearTimeout(temporizador);
      const d = dir();
      setDestino(null);
      const archivos = await leerSoltados(e.dataTransfer!);
      const ref = m.ref;
      if (archivos.length && ref) setPedidoSubida({ ref: { ...ref }, dir: d, archivos });
    },
  };
}
export { destino as destinoSoltar };

const ICONO_EXT: Record<string, string> = {
  php: '<?', ts: 'TS', tsx: 'TS', js: 'JS', jsx: 'JS', mjs: 'JS', md: 'M↓', yaml: 'Y', yml: 'Y', json: '{}', go: 'Go', css: '#',
  html: '<>', py: 'Py', sql: 'Q', sh: '$',
};

function icono(nombre: string): string {
  if (nombre === '.env' || nombre.startsWith('.env.')) return '$';
  const i = nombre.lastIndexOf('.');
  return (i > 0 && ICONO_EXT[nombre.slice(i + 1).toLowerCase()]) || '·';
}

const colorNombre = (e: EntradaArchivo) =>
  e.dir ? 'var(--texto-2)' : e.marca === 'M' ? 'var(--atencion-texto)' : e.marca === 'A' || e.marca === 'U' ? 'var(--ok-texto)' : 'var(--texto-2)';
const colorMarca = (marca: string) => (marca === 'M' ? 'var(--atencion)' : marca === 'D' ? 'var(--error)' : 'var(--ok)');

function FilaCrear(p: { m: Modelo; prof: number }) {
  let entrada!: HTMLInputElement;
  const c = () => p.m.s.creando!;
  onMount(() => entrada.focus());
  return (
    <div style={{ display: 'flex', 'flex-direction': 'column' }}>
      <div style={{
        display: 'flex', 'align-items': 'center', gap: '6px', height: '24px', padding: `0 6px 0 ${8 + p.prof * 14}px`,
        'border-radius': '5px', background: 'var(--fondo-hover)', font: '12.5px var(--mono)', color: 'var(--texto)',
      }}>
        <span style={{ width: '12px', flex: 'none' }} />
        <span style={{ width: '18px', flex: 'none', font: '10px var(--mono)', color: 'var(--texto-meta)' }}>{c().tipo === 'dir' ? '▸' : '·'}</span>
        <input ref={entrada} placeholder={c().tipo === 'dir' ? 'nueva-carpeta' : 'nuevo-archivo.ext'}
          onKeyDown={(e) => {
            if (e.key === 'Enter') { e.preventDefault(); void p.m.crear(entrada.value); }
            else if (e.key === 'Escape') { e.stopPropagation(); p.m.cancelarCrear(); }
          }}
          onBlur={() => { if (!c().error) p.m.cancelarCrear(); }}
          style={{
            flex: '1', 'min-width': '0', background: 'none', border: 'none', outline: 'none', color: 'var(--texto)', font: '12.5px var(--mono)',
          }} />
      </div>
      <Show when={c().error}>
        <span style={{ 'padding-left': `${8 + p.prof * 14 + 36}px`, font: '11px var(--mono)', color: 'var(--error)' }}>{c().error}</span>
      </Show>
    </div>
  );
}

function Nivel(p: { m: Modelo; dir: string; prof: number }) {
  const { s } = p.m;
  return (
    <>
      <Show when={s.creando && s.creando.dir === p.dir}><FilaCrear m={p.m} prof={p.prof} /></Show>
      <For each={s.arbol[p.dir] ?? []}>
        {(e) => (
          <>
            <div class="h-fila" title={e.ruta} data-ruta-arbol={e.ruta}
              {...zonaSoltar(p.m, () => carpetaDe(e), e.dir ? () => { if (!p.m.s.expandidas[e.ruta]) void p.m.alternarDir(e.ruta); } : undefined)}
              onClick={() => (e.dir ? void p.m.alternarDir(e.ruta) : void p.m.abrir(e.ruta))}
              style={{
                'box-shadow': e.dir && destino() === e.ruta ? 'inset 0 0 0 1px var(--primario)' : undefined,
                display: 'flex', 'align-items': 'center', gap: '6px', height: '24px', padding: `0 6px 0 ${8 + p.prof * 14}px`,
                'border-radius': '5px', background: s.seleccion === e.ruta ? 'var(--fondo-hover)' : 'transparent', cursor: 'pointer',
                font: e.dir ? '13px var(--sans)' : '12px var(--mono)', color: colorNombre(e), 'white-space': 'nowrap', overflow: 'hidden',
              }}>
              <span style={{ width: '12px', display: 'flex', 'justify-content': 'center', flex: 'none', 'font-size': '11px', color: 'var(--texto-meta)' }}>
                {e.dir ? (s.expandidas[e.ruta] ? '▾' : '▸') : ''}
              </span>
              <span style={{ width: '18px', flex: 'none', font: '10px var(--mono)', color: 'var(--texto-meta)' }}>{e.dir ? '' : icono(e.nombre)}</span>
              <span style={{ flex: '1', overflow: 'hidden', 'text-overflow': 'ellipsis' }}>{e.nombre}</span>
              <Show when={e.dir && destino() === e.ruta}><span class="t-meta" style={{ color: 'var(--enlace)' }}>soltar aquí</span></Show>
              <Show when={e.marca}>
                <span style={{ font: '11px var(--mono)', color: colorMarca(e.marca), flex: 'none' }}>{e.marca === 'U' ? 'U' : e.marca}</span>
              </Show>
            </div>
            <Show when={e.dir && s.expandidas[e.ruta]}><Nivel m={p.m} dir={e.ruta} prof={p.prof + 1} /></Show>
          </>
        )}
      </For>
    </>
  );
}

export default function Arbol(p: { m: Modelo }) {
  return (
    <div data-arbol {...zonaSoltar(p.m, () => '')} style={{
      flex: '1', 'min-height': '0', overflow: 'auto', padding: '6px 6px 10px',
      'box-shadow': destino() === '' ? 'inset 0 0 0 1px var(--primario)' : undefined,
    }}>
      <Nivel m={p.m} dir="" prof={0} />
      <Show when={p.m.s.arbol[''] && p.m.s.arbol[''].length === 0 && !p.m.s.creando}>
        <div style={{ padding: '20px 10px', color: 'var(--texto-meta)', 'font-size': '12px', 'text-align': 'center' }}>carpeta vacía</div>
      </Show>
    </div>
  );
}
