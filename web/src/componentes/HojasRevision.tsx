// Hojas de revisión del tablero (P3 · P7): «Pasar con N casillas sin marcar» y «Devolver a …» con
// motivo, destino y casillas que se desmarcan. El motivo queda en la bitácora como «devuelta por ti».
import { For, Show, createResource, createSignal } from 'solid-js';
import Hoja, { Campo } from './base/Hoja';
import Chip from './base/Chip';
import { api } from '../lib/api';
import { destinosDevolver, pideDevolver, pidePasar, setPideDevolver, setPidePasar, type PedidoRevision } from '../lib/revision';
import type { Columna } from '../lib/tipos';

export default function HojasRevision() {
  return (
    <>
      <Show when={pidePasar()} keyed>{(p) => <Pasar p={p} />}</Show>
      <Show when={pideDevolver()} keyed>{(p) => <Devolver p={p} />}</Show>
    </>
  );
}

const mensaje = (e: unknown) => (e instanceof Error ? e.message : String(e));

function Pasar(props: { p: PedidoRevision & { destino: Columna } }) {
  const p = () => props.p;
  const [cargando, setCargando] = createSignal(false);
  const [err, setErr] = createSignal('');
  const [det] = createResource(() => api.tarjeta(p().t.host, p().t.tablero, p().t.id).catch(() => undefined));
  const pendientes = () => (det()?.spec.at(-1)?.hecho_cuando ?? []).filter((c) => !c.marcada);
  async function confirmar() {
    setCargando(true); setErr('');
    try { await api.mover(p().t.host, p().t.tablero, p().t.id, p().destino.id); setPidePasar(null); } catch (e) { setErr(mensaje(e)); } finally { setCargando(false); }
  }
  const n = () => p().t.casillas_pendientes;
  return (
    <Hoja data-hoja="pasar" titulo={`Pasar a ${p().destino.nombre} con ${n()} casilla${n() === 1 ? '' : 's'} sin marcar`} sub={`${p().t.id} · ${p().t.titulo}`}
      onCerrar={() => setPidePasar(null)}
      efecto={<Show when={err()} fallback="Las casillas siguen sin marcar; queda en la bitácora.">{<span class="h-error">{err()}</span>}</Show>}
      primaria={{ texto: `Pasar a ${p().destino.nombre}`, onClick: () => void confirmar(), cargando: cargando() && 'Pasando' }}>
      <Show when={pendientes().length} fallback={<span class="b-vacio">{det.loading ? 'cargando…' : 'sin casillas pendientes'}</span>}>
        <ul data-pendientes style={{ margin: '0', padding: '0', 'list-style': 'none', display: 'flex', 'flex-direction': 'column', gap: '8px' }}>
          <For each={pendientes()}>{(c) => (
            <li style={{ display: 'flex', gap: '10px', 'align-items': 'baseline', 'line-height': '1.45' }}>
              <span style={{ font: 'var(--m-meta)', color: 'var(--atencion)' }}>○</span><span>{c.texto}</span>
            </li>
          )}</For>
        </ul>
      </Show>
    </Hoja>
  );
}

function Devolver(props: { p: PedidoRevision }) {
  const p = () => props.p;
  const destinos = () => destinosDevolver(p().columnas, p().t.estado);
  const [destino, setDestino] = createSignal(destinos().porDefecto?.id ?? '');
  const [motivo, setMotivo] = createSignal('');
  const [desmarcar, setDesmarcar] = createSignal<number[]>([]);
  const [cargando, setCargando] = createSignal(false);
  const [err, setErr] = createSignal('');
  const [tocado, setTocado] = createSignal(false);
  const [det] = createResource(() => api.tarjeta(p().t.host, p().t.tablero, p().t.id).catch(() => undefined));
  const marcadas = () => (det()?.spec.at(-1)?.hecho_cuando ?? []).map((c, i) => ({ ...c, i })).filter((c) => c.marcada);
  const nombreDestino = () => p().columnas.find((c) => c.id === destino())?.nombre ?? destino();
  const errMotivo = () => (tocado() && !motivo().trim() ? 'Di qué falta: es lo que lee el agente.' : '');
  async function devolver() {
    setTocado(true);
    if (!motivo().trim() || !destino()) return;
    const { host, tablero, id } = p().t;
    setCargando(true); setErr('');
    try {
      for (const i of desmarcar()) await api.accion(host, tablero, id, 'casilla', { indice: i, valor: false });
      await api.mover(host, tablero, id, destino());
      await api.accion(host, tablero, id, 'nota', { texto: `devuelta a ${nombreDestino()}: ${motivo().trim()}` });
      setPideDevolver(null);
    } catch (e) { setErr(mensaje(e)); } finally { setCargando(false); }
  }
  return (
    <Hoja data-hoja="devolver" titulo={`Devolver a ${nombreDestino()}`} sub={`${p().t.id} · ${p().t.titulo}`} onCerrar={() => setPideDevolver(null)}
      efecto={<Show when={err()} fallback="Queda en la bitácora como «devuelta por ti».">{<span class="h-error">{err()}</span>}</Show>}
      primaria={{ texto: 'Devolver', onClick: () => void devolver(), cargando: cargando() && 'Devolviendo', deshabilitada: !destino(), atajo: '⌘↵' }}>
      <Campo etiqueta="Motivo · el agente lo lee en su siguiente mensaje" for="motivo-devolver" error={errMotivo()}>
        <textarea id="motivo-devolver" class="b-entrada" rows={3} value={motivo()} placeholder="Qué falta o qué hay que cambiar"
          onInput={(e) => { setMotivo(e.currentTarget.value); setTocado(true); }} />
      </Campo>
      <Show when={marcadas().length}>
        <Campo etiqueta="Casillas que se desmarcan">
          <div style={{ display: 'flex', 'flex-direction': 'column', gap: '8px' }}>
            <For each={marcadas()}>{(c) => (
              <label style={{ display: 'flex', gap: '10px', 'align-items': 'baseline', cursor: 'pointer', 'line-height': '1.45' }}>
                <input type="checkbox" checked={desmarcar().includes(c.i)}
                  onChange={(e) => setDesmarcar((xs) => (e.currentTarget.checked ? [...xs, c.i] : xs.filter((x) => x !== c.i)))} />
                <span>{c.texto}</span>
              </label>
            )}</For>
          </div>
        </Campo>
      </Show>
      <Campo etiqueta="Destino">
        <div class="h-chips" role="group" aria-label="Destino">
          <For each={destinos().lista} fallback={<span class="b-vacio">sin columna anterior</span>}>{(c) => (
            <Chip activo={destino() === c.id} data-destino={c.id} onClick={() => setDestino(c.id)}>{c.nombre}</Chip>
          )}</For>
        </div>
      </Campo>
    </Hoja>
  );
}
