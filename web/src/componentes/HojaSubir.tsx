// Hoja «Subir N archivos → ruta» (P6): cada archivo con su tamaño y qué pasará: nuevo, sobrescribe
// (ámbar, con «guardar como -2») o no se sube (con el motivo). Al subir, progreso por archivo y
// «Cancelar»: lo ya subido se queda y lo pendiente no se toca. Quedan sin commit: se ven en Git.
import { For, Show, createResource, createSignal } from 'solid-js';
import Hoja from './base/Hoja';
import Boton from './base/Boton';
import { api } from '../lib/api';
import { modeloDe } from '../lib/archivos';
import { conSufijo, motivoNoSube, pedidoSubida, setPedidoSubida, tamano, type PedidoSubida } from '../lib/subida';

export default function HojaSubir() {
  return <Show when={pedidoSubida()} keyed>{(p) => <Contenido p={p} />}</Show>;
}

interface Fila { origen: string; destino: string; archivo: File; motivo: string; existe: boolean }
const unir = (dir: string, ruta: string) => (dir ? `${dir.replace(/\/$/, '')}/${ruta}` : ruta);
const dirDe = (ruta: string) => ruta.slice(0, Math.max(0, ruta.lastIndexOf('/')));

function Contenido(props: { p: PedidoSubida }) {
  const p = () => props.p;
  // Lo que ya existe en cada carpeta de destino: así nada se sobrescribe sin decirlo.
  const [filas] = createResource(async (): Promise<Fila[]> => {
    const { host, tablero, id } = p().ref;
    const destinos = p().archivos.map((a) => unir(p().dir, a.ruta));
    const dirs = [...new Set(destinos.map(dirDe))];
    const existentes = new Set<string>();
    await Promise.all(dirs.map(async (d) => {
      try { for (const e of (await api.archivos(p().ref, d)).entradas) if (!e.dir) existentes.add(e.ruta); } catch { /* carpeta nueva */ }
    }));
    return Promise.all(p().archivos.map(async (a, i) => ({
      origen: a.ruta, destino: destinos[i], archivo: a.archivo, motivo: await motivoNoSube(a.archivo), existe: existentes.has(destinos[i]),
    })));
  });
  const [renombrar, setRenombrar] = createSignal<Set<string>>(new Set());
  const [progreso, setProgreso] = createSignal<{ i: number; n: number; nombre: string } | null>(null);
  const [errores, setErrores] = createSignal<string[]>([]);
  const [hechos, setHechos] = createSignal(0);
  let cancelado = false;
  const subibles = () => (filas() ?? []).filter((f) => !f.motivo);
  const sobrescriben = () => subibles().filter((f) => f.existe && !renombrar().has(f.destino)).length;
  const destinoFinal = (f: Fila) => (f.existe && renombrar().has(f.destino) ? conSufijo(f.destino) : f.destino);
  const titulo = () => `Subir ${p().archivos.length} archivo${p().archivos.length === 1 ? '' : 's'} → ${p().dir ? `${p().dir.replace(/\/$/, '')}/` : 'la raíz'}`;
  async function subir() {
    const { host, tablero, id } = p().ref;
    const xs = subibles();
    cancelado = false; setErrores([]); setHechos(0);
    for (const [i, f] of xs.entries()) {
      if (cancelado) break;
      setProgreso({ i: i + 1, n: xs.length, nombre: f.origen });
      try {
        await api.guardarArchivo(p().ref, destinoFinal(f), await f.archivo.text(), true);
        setHechos((n) => n + 1);
      } catch (e) {
        setErrores((es) => [...es, `${destinoFinal(f)}: ${e instanceof Error ? e.message : String(e)}`]);
      }
    }
    setProgreso(null);
    void modeloDe(p().ref).refrescar();
    if (!errores().length && !cancelado) setPedidoSubida(null);
  }
  const textoPrimaria = () => {
    const n = subibles().length, s = sobrescriben();
    return `Subir ${n}${s ? ` · sobrescribir ${s}` : ''}`;
  };
  return (
    <Hoja data-hoja="subir" titulo={titulo()} sub={`${p().ref.id} · quedan sin commit; los ves en Git`}
      onCerrar={() => { cancelado = true; setPedidoSubida(null); }}
      textoCancelar={progreso() ? 'Cancelar la subida' : undefined}
      efecto={
        <Show when={progreso()} fallback={
          <Show when={errores().length} fallback={cancelado ? `Cancelado: lo ya subido se queda (${hechos()}).` : 'Quedan sin commit; los ves en Git.'}>
            <span class="h-error">{errores().length} no se pudo{errores().length === 1 ? '' : 'ieron'} escribir.</span>
          </Show>
        }>{(x) => <span data-progreso>Subiendo {x().nombre} · {x().i} de {x().n}</span>}</Show>
      }
      primaria={{ texto: textoPrimaria(), onClick: () => void subir(), cargando: progreso() && 'Subiendo', deshabilitada: !subibles().length }}>
      <Show when={filas()} fallback={<span class="b-vacio">cargando…</span>}>
        <ul data-subida style={{ margin: '0', padding: '0', 'list-style': 'none', display: 'flex', 'flex-direction': 'column', gap: '8px' }}>
          <For each={filas()}>{(f) => (
            <li data-archivo-subida={f.origen} style={{ display: 'grid', 'grid-template-columns': 'minmax(0,1fr) auto', gap: '2px 12px', 'align-items': 'baseline' }}>
              <span style={{ font: 'var(--m-base)', color: f.motivo ? 'var(--texto-meta)' : 'var(--texto)', overflow: 'hidden', 'text-overflow': 'ellipsis', 'white-space': 'nowrap' }}>{f.origen}</span>
              <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>{tamano(f.archivo.size)}</span>
              <span data-que-pasa style={{ font: 'var(--t-2)', color: f.motivo ? 'var(--error-texto)' : f.existe && !renombrar().has(f.destino) ? 'var(--atencion-texto)' : 'var(--ok-texto)' }}>
                {f.motivo ? `${f.motivo} · no se sube` : f.existe ? (renombrar().has(f.destino) ? `nuevo · como ${conSufijo(f.destino).split('/').pop()}` : 'sobrescribe') : 'nuevo'}
                <Show when={f.existe && !f.motivo}>
                  {' · '}
                  <Boton variante="enlace" data-renombrar onClick={() => setRenombrar((s) => {
                    const n = new Set(s); if (n.has(f.destino)) n.delete(f.destino); else n.add(f.destino); return n;
                  })}>{renombrar().has(f.destino) ? 'sobrescribir' : `guardar como ${conSufijo(f.destino).split('/').pop()}`}</Boton>
                </Show>
              </span>
            </li>
          )}</For>
        </ul>
        <Show when={errores().length}>
          <ul style={{ margin: '0', padding: '0', 'list-style': 'none', font: 'var(--t-2)', color: 'var(--error-texto)' }}>
            <For each={errores()}>{(e) => <li>✕ {e}</li>}</For>
          </ul>
        </Show>
      </Show>
    </Hoja>
  );
}
