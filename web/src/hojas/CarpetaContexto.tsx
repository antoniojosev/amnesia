// Hoja Carpeta de contexto (sobre Hoja/Campo · S04): la carpeta (no un repo) con instrucciones, agentes y documentos que
// heredan todas las sesiones del workspace. Sugiere candidatas según desde dónde se abre claude.
import { For, Show, createMemo, createResource, createSignal } from 'solid-js';
import { api } from '../lib/api';
import { datos } from '../lib/datos';
import { estado } from '../lib/ui';
import { textoError } from '../vistas/partes/acciones';
import SelectorCarpeta from './SelectorCarpeta';
import Hoja, { Campo } from '../componentes/base/Hoja';
import { Boton } from '../componentes/base';

/** «12 sesiones · 8 tocan este workspace · tiene instrucciones». */
function detalle(c: { sesiones: number; menciones: number; instrucciones: boolean; contiene: boolean }): string {
  const p = [`${c.sesiones} ${c.sesiones === 1 ? 'sesión' : 'sesiones'} de Claude`];
  if (c.menciones > 0) p.push(`${c.menciones} ${c.menciones === 1 ? 'toca' : 'tocan'} repos de este workspace`);
  if (c.contiene) p.push('contiene los repos');
  if (c.instrucciones) p.push('tiene instrucciones');
  return p.join(' · ');
}

export default function CarpetaContexto() {
  const { ui, setUi } = estado;
  const ws = createMemo(() => datos.workspaces().find((w) => w.clave === ui.ws) ?? datos.workspaces()[0]);
  const [carpeta, setCarpeta] = createSignal(ws()?.carpetaContexto ?? '');
  const [memoria, setMemoria] = createSignal(ws()?.memoriaCompartida ?? false);
  const [selector, setSelector] = createSignal(false);
  const [err, setErr] = createSignal('');
  const [ocupado, setOcupado] = createSignal(false);
  const [sugerencias] = createResource(() => (ws() ? { h: ws()!.host, n: ws()!.nombre } : undefined), async (k) => {
    try { return await api.sugerirContexto(k.h, k.n); } catch { return []; }
  });

  const cerrar = () => setUi('contextoWs', false);
  const guardar = async (c: string, m: boolean) => {
    const w = ws();
    if (!w || ocupado()) return;
    setErr(''); setOcupado(true);
    try {
      await api.fijarContexto(w.host, w.nombre, { carpeta: c.trim(), memoria_compartida: c.trim() !== '' && m });
      datos.contextoFijado(w.host, w.nombre, c.trim(), c.trim() !== '' && m);
      cerrar();
    } catch (e) { setErr(textoError(e)); } finally { setOcupado(false); }
  };

  const cambio = () => carpeta().trim() !== (ws()?.carpetaContexto ?? '') || memoria() !== (ws()?.memoriaCompartida ?? false);

  return (
    <>
      <Hoja data-hoja="carpeta-contexto" ancho="ancha" titulo="Carpeta de contexto" sub={ws() ? `de ${ws()!.nombre}` : undefined}
        onCerrar={cerrar} bloqueada={ocupado()}
        efecto={err() ? <span class="h-error" title={err()}>{err()}</span> : 'Vale para las sesiones que se abran o retomen desde ahora.'}
        extra={<Show when={ws()?.carpetaContexto}><Boton variante="destructiva" disabled={ocupado()} onClick={() => void guardar('', false)}>Quitar</Boton></Show>}
        primaria={{ texto: 'Guardar', onClick: () => void guardar(carpeta(), memoria()), cargando: ocupado() && 'Guardando', deshabilitada: !cambio() || !carpeta().trim() }}>
        <p class="h-intro">
          La carpeta desde donde trabajabas con Claude por encima de los repos: instrucciones, agentes, comandos y documentos.
          Cada sesión de este workspace la hereda — tarjetas, repos y la terminal del workspace, que abre ahí.
          Una tarjeta puede apagarla desde su cabecera.
        </p>
        <Show when={ws()?.contextoPerdido}>
          <p class="h-caja h-caja--atencion">La carpeta configurada ({ws()!.carpetaContexto}) ya no existe: no se está heredando.</p>
        </Show>

        <Campo etiqueta="Carpeta" for="cc-carpeta">
          <div class="h-pila">
            <div class="h-linea">
              <input id="cc-carpeta" class="b-entrada b-entrada--mono" value={carpeta()} onInput={(e) => setCarpeta(e.currentTarget.value)}
                onKeyDown={(e) => { if (e.key === 'Enter' && cambio()) void guardar(carpeta(), memoria()); }}
                placeholder="/home/tu-usuario/mi-carpeta" />
              <Boton disabled={ocupado()} onClick={() => setSelector(true)}>Elegir…</Boton>
            </div>
            <Show when={!sugerencias.loading} fallback={<span class="b-vacio">cargando…</span>}>
              <Show when={(sugerencias() ?? []).length > 0} fallback={
                <span class="h-nota">No encontré carpetas (que no sean repos) desde donde abras Claude y que toquen este workspace. Elige una a mano o déjalo vacío: es opcional.</span>
              }>
                <span class="h-nota">Sugeridas por desde dónde abres Claude:</span>
                <div class="h-opciones" role="group" aria-label="Carpetas sugeridas">
                  <For each={sugerencias()}>{(c) => (
                    <button type="button" class="h-opcion" aria-pressed={carpeta() === c.ruta ? 'true' : 'false'} disabled={ocupado()} onClick={() => setCarpeta(c.ruta)}>
                      <span class="h-opcion__mono">{c.ruta}</span>
                      <span class="h-opcion__meta">{detalle(c)}</span>
                    </button>
                  )}</For>
                </div>
              </Show>
            </Show>
          </div>
        </Campo>

        <Campo etiqueta="Memoria">
          <label class="h-casilla h-casilla--bloque" classList={{ 'h-casilla--apagada': !carpeta().trim() }}>
            <input type="checkbox" checked={memoria()} disabled={!carpeta().trim() || ocupado()} onChange={(e) => setMemoria(e.currentTarget.checked)} />
            <span class="h-pila" style={{ gap: 'var(--e-2)' }}>
              <span class="h-casilla__titulo">Una sola memoria para todo el workspace</span>
              <span class="h-nota">Las sesiones usan la memoria automática de Claude de esta carpeta en vez de la de cada repo. Apagado, cada repo conserva la suya.</span>
            </span>
          </label>
        </Campo>
      </Hoja>
      <Show when={selector() && ws()}>
        <SelectorCarpeta host={ws()!.host} inicio={carpeta().trim() || ws()!.raiz} onElegir={(r) => { setCarpeta(r); setSelector(false); }} onCerrar={() => setSelector(false)} />
      </Show>
    </>
  );
}
