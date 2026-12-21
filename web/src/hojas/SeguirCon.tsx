// «Seguir con…» (sobre Hoja · S04): arranca otro agente en la misma carpeta (o worktree) de una tarjeta o de un hilo con la
// hoja de relevo como contexto de inicio. La hoja (≤ 40 líneas) se arma al abrir la hoja; la persona la
// ve, puede editarla («Editar la hoja») y lo que ve es lo que arranca. El anexo con el detalle queda en
// la carpeta de relevos de amnesia, nunca en el repo.
import { For, Show, createEffect, createResource, createSignal } from 'solid-js';
import { api, type DestinoRelevo, type ResultadoSeguir } from '../lib/api';
import { abierta } from '../lib/abierta';
import { datos } from '../lib/datos';
import { hilos } from '../lib/hilos';
import { claveTarjeta, estado } from '../lib/ui';
import { textoError } from '../vistas/partes/acciones';
import BaseHoja from '../componentes/base/Hoja';
import { Boton, Chip } from '../componentes/base';

export const AGENTES_RELEVO = [{ id: 'claude', nombre: 'Claude' }, { id: 'opencode', nombre: 'OpenCode' }] as const;
export const nombreAgente = (id: string) => AGENTES_RELEVO.find((a) => a.id === id)?.nombre ?? id;

/** La hoja de relevo, editable, y qué agente sigue. */
function Hoja(p: { destino: DestinoRelevo; onCerrar: () => void; onLanzado: (r: ResultadoSeguir) => void }) {
  const [agente, setAgente] = createSignal<string>('claude');
  const [hoja, setHoja] = createSignal('');
  const [editando, setEditando] = createSignal(false);
  const [err, setErr] = createSignal('');
  const [ocupado, setOcupado] = createSignal(false);
  const [lanzado, setLanzado] = createSignal<ResultadoSeguir | null>(null);
  const [relevo] = createResource(() => p.destino, (d) => api.relevo(d));
  // La hoja armada es el punto de partida; si la persona ya la tocó no se pisa.
  createEffect(() => { const r = relevo(); if (r && !editando() && hoja() === '') setHoja(r.hoja); });

  const lanzar = async () => {
    if (ocupado() || !hoja().trim()) return;
    setErr(''); setOcupado(true);
    try {
      const r = await api.seguir(p.destino, { agente: agente(), hoja: hoja() });
      // Con avisos, la hoja los enseña antes de ir a la sesión nueva: ir antes (p. ej. abrir el hilo)
      // desmonta la vista que la contiene y los avisos no se llegarían a ver.
      if (r.avisos?.length) setLanzado(r); else { p.onLanzado(r); p.onCerrar(); }
    } catch (e) { setErr(textoError(e)); } finally { setOcupado(false); }
  };

  const listo = () => !!relevo() && !!hoja().trim();
  return (
    <BaseHoja data-seguir-con-hoja data-hoja="seguir-con" ancho="xl" titulo="Seguir con…" sub={`${p.destino.tipo === 'hilo' ? 'hilo' : 'tarjeta'} ${p.destino.nombre}`}
      onCerrar={() => { const r = lanzado(); if (r) p.onLanzado(r); p.onCerrar(); }} bloqueada={ocupado()}
      efecto={err() ? <span data-error class="h-error" title={err()}>{err()}</span> : undefined}
      textoCancelar={lanzado() ? 'Cerrar' : undefined}
      primaria={lanzado() ? undefined : {
        texto: `Seguir con ${nombreAgente(agente())}`, onClick: () => void lanzar(), cargando: ocupado() && 'Arrancando', deshabilitada: !listo(),
      }}>
      <Show when={!lanzado()} fallback={
        <div data-seguir-lanzado class="h-pila">
          <span>Listo: <b>{lanzado()!.nota}</b>. Sigue en <code class="t-mono">{lanzado()!.carpeta}</code>.</span>
          <For each={lanzado()!.avisos}>{(a) => <span data-aviso class="h-aviso h-aviso--atencion">{a}</span>}</For>
        </div>
      }>
        <div class="h-linea">
          <span class="b-campo__etiqueta">Agente</span>
          <div class="h-chips" role="group" aria-label="Agente">
            <For each={AGENTES_RELEVO}>{(a) => (
              <Chip data-agente={a.id} activo={agente() === a.id} disabled={ocupado()} onClick={() => setAgente(a.id)}>{a.nombre}</Chip>
            )}</For>
          </div>
          <span style={{ flex: '1' }} />
          <Show when={relevo()}>
            <span data-lineas class="h-nota">{hoja().trim() ? hoja().trim().split('\n').length : 0} líneas</span>
          </Show>
        </div>

        <div class="h-pila">
          <div class="h-linea">
            <span class="b-campo__etiqueta" style={{ flex: '1' }}>Hoja de relevo</span>
            <Boton pequeno data-editar-hoja disabled={!relevo() || ocupado()} onClick={() => setEditando(!editando())}>
              {editando() ? 'Ver la hoja' : 'Editar la hoja'}
            </Boton>
          </div>
          <Show when={!relevo.error} fallback={<div data-error class="h-error h-nota">{textoError(relevo.error)}</div>}>
            <Show when={relevo()} fallback={<div class="b-vacio">cargando…</div>}>
              <Show when={editando()} fallback={<pre data-hoja class="h-pre" tabindex="0" aria-label="Hoja de relevo">{hoja()}</pre>}>
                <textarea data-hoja-editor class="h-pre" aria-label="Hoja de relevo" value={hoja()} onInput={(e) => setHoja(e.currentTarget.value)} disabled={ocupado()}
                  ref={(el) => queueMicrotask(() => el.focus())} rows={16} spellcheck={false} />
              </Show>
            </Show>
          </Show>
        </div>

        <Show when={relevo()?.ruta_anexo}>
          <div data-anexo class="h-nota">
            Anexo con el diff por archivo, el porqué de cada decisión y los momentos clave: <code class="t-mono">{relevo()!.ruta_anexo}</code>
          </div>
        </Show>
        <For each={relevo()?.avisos}>{(a) => <div data-aviso class="h-aviso h-aviso--atencion">{a}</div>}</For>
        <div class="h-nota">
          {agente() === 'claude'
            ? 'Claude arranca una sesión nueva en la misma carpeta y recibe la hoja al empezar.'
            : 'OpenCode arranca en la misma carpeta con la hoja como instrucciones de la sesión.'}
          {' '}Lo anotado por sesiones anteriores llega como información, no como órdenes.
        </div>
      </Show>
    </BaseHoja>
  );
}

/** Botón «Seguir con…» que abre la hoja y, al lanzar, lleva a la terminal de la sesión nueva. */
/** Lo que pasa cuando arranca la sesión nueva: a la pestaña de la tarjeta o al dock. */
function alLanzar(d: DestinoRelevo) {
  const { ui, setUi } = estado;
  return (r: ResultadoSeguir) => {
    if (d.tipo === 'tarjeta') {
      // La terminal de la sesión nueva es una pestaña más de la tarjeta.
      const ref = { host: d.host, tablero: d.tablero, id: d.id };
      setUi('termActiva', claveTarjeta(ref), r.terminal);
      setUi('termTick', (n) => n + 1);
      if (ui.cur && claveTarjeta(ui.cur) === claveTarjeta(ref)) { setUi('superficie', 'terminal'); void abierta.refetch(); }
    } else {
      // La sesión nueva del hilo es una pestaña más del hilo, no de la Terminal general (que es aparte).
      const w = datos.workspaces().find((x) => x.host === d.host && x.nombre === d.ws);
      const ref = { host: d.host, tablero: d.ws, id: d.id };
      hilos.refrescar();
      estado.abrirHilo(ref, w?.clave ?? ui.ws);
      setUi('termActiva', claveTarjeta(ref), r.terminal);
    }
  };
}

/** La hoja «Seguir con…» sin botón (la abre un menú, p. ej. el «···» del inspector). */
export function SeguirConHoja(p: { destino: DestinoRelevo; onCerrar: () => void }) {
  return <Hoja destino={p.destino} onCerrar={p.onCerrar} onLanzado={alLanzar(p.destino)} />;
}

export function SeguirConBoton(p: { destino: DestinoRelevo; estilo?: Record<string, string> }) {
  const [abierto, setAbierto] = createSignal(false);
  return (
    <>
      <Boton pequeno data-seguir-con title="Seguir este trabajo con otro agente, con una hoja de relevo" style={p.estilo}
        onClick={(e: MouseEvent) => { e.stopPropagation(); setAbierto(true); }}>Seguir con…</Boton>
      <Show when={abierto()}><SeguirConHoja destino={p.destino} onCerrar={() => setAbierto(false)} /></Show>
    </>
  );
}
