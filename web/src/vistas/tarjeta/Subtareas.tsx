// Las subtareas (tarjetas hijas) de la tarjeta abierta, dentro de la madre: qué hace el agente
// de cada una (estado del agente y sensor de su terminal), cuántos archivos toca y, marcados,
// los que otra subtarea de la misma madre también toca. Lo que muestra es informativo; integrar una
// hija en la madre («Integrar») lo hace una persona: con conflicto, el panel lista los archivos y
// lleva a la vista Git de la madre o los pasa a un agente. Un daemon antiguo no trae `hijas` y el
// panel no aparece.
import { For, Show, createEffect, createResource, createSignal, on, onCleanup } from 'solid-js';
import { api, ErrorAPI, type ResultadoIntegrar } from '../../lib/api';
import { estado, claveTarjeta } from '../../lib/ui';
import { abierta } from '../../lib/abierta';
import type { Ag } from '../../lib/datos';
import { atencion, ETIQUETA_ATENCION } from '../../lib/sensor';
import type { HijaVista } from '../../lib/tipos';
import { Glifo } from '../../componentes/comunes';

/** El formulario «+ Subtarea» abierto (el chip de la cabecera lo alterna). */
export const [anadiendoSubtarea, setAnadiendoSubtarea] = createSignal(false);

/** Cada cuánto se vuelven a pedir los datos en vivo de las hijas (sensor y archivos no viajan por la foto). */
const REFRESCO_MS = 5000;

/** Cómo se ve una hija: lo que dice su sensor manda sobre el estado del agente. */
export function agDeHija(h: HijaVista): Ag {
  const a = atencion(h.sensor);
  if (a === 'necesita') return 'need';
  switch (h.agente) {
    case 'te-necesita': return 'need';
    case 'falló': return 'fail';
    case 'trabajando': case 'preparando': return 'work';
    case 'idle': return 'idle';
  }
  if (a === 'trabaja') return 'work';
  if (h.hecha) return 'done';
  if (h.bloqueada) return 'blocked';
  return 'none';
}

/** Qué está haciendo la hija, en pocas palabras. */
export function textoHija(h: HijaVista): string {
  const a = atencion(h.sensor);
  if (a === 'necesita') return h.sensor?.motivo ? `te necesita: ${h.sensor.motivo}` : ETIQUETA_ATENCION.necesita;
  if (h.sensor?.fase === 'corriendo' && h.sensor.comando) return `corriendo ${h.sensor.comando}`;
  if (h.agente) return h.agente.replace('-', ' ');
  return h.hecha ? 'hecha' : h.estado;
}

export default function Subtareas() {
  const { ui, setUi } = estado;
  const resumen = abierta.resumen;
  const n = () => resumen()?.hijas ?? 0;
  const [tick, setTick] = createSignal(0);
  const reloj = setInterval(() => { if (n() > 0) setTick((x) => x + 1); }, REFRESCO_MS);
  onCleanup(() => clearInterval(reloj));
  // Otra tarjeta: el formulario se cierra.
  createEffect(on(() => (ui.cur ? claveTarjeta(ui.cur) : ''), () => setAnadiendoSubtarea(false), { defer: true }));

  const [hijas, { refetch }] = createResource(
    () => (ui.cur && n() > 0 ? { ...ui.cur, n: n(), hechas: resumen()?.hijas_hechas ?? 0, t: tick() } : undefined),
    (k) => api.hijas(k.host, k.tablero, k.id).catch(() => [] as HijaVista[]),
  );
  const lista = () => hijas.latest ?? [];
  const choques = () => lista().filter((h) => (h.comparte ?? []).length > 0);

  const [titulo, setTitulo] = createSignal('');
  const [err, setErr] = createSignal('');
  const [ocupado, setOcupado] = createSignal(false);
  async function crear(e: Event) {
    e.preventDefault();
    const c = ui.cur;
    const t = titulo().trim();
    if (!c || !t || ocupado()) return;
    setErr(''); setOcupado(true);
    try {
      await api.crearSubtarea(c.host, c.tablero, c.id, { titulo: t });
      setTitulo(''); setAnadiendoSubtarea(false);
      void abierta.refetch();
      void refetch();
    } catch (x) {
      setErr(x instanceof ErrorAPI || x instanceof Error ? x.message : String(x));
    } finally { setOcupado(false); }
  }

  // Lo último que dejó integrar una hija: el resultado, o por qué no se pudo.
  const [integrando, setIntegrando] = createSignal('');
  const [integracion, setIntegracion] = createSignal<{ hija: string; res?: ResultadoIntegrar; error?: string } | null>(null);
  const [relevoArmado, setRelevoArmado] = createSignal('');
  // Otra tarjeta: lo de la anterior no se arrastra.
  createEffect(on(() => (ui.cur ? claveTarjeta(ui.cur) : ''), () => { setIntegracion(null); setRelevoArmado(''); }, { defer: true }));
  async function integrar(hija: string) {
    const c = ui.cur;
    if (!c || integrando()) return;
    setIntegrando(hija); setRelevoArmado('');
    try {
      setIntegracion({ hija, res: await api.integrar(c.host, c.tablero, hija) });
    } catch (x) {
      setIntegracion({ hija, error: x instanceof Error ? x.message : String(x) });
    } finally {
      setIntegrando('');
      void abierta.refetch();
      void refetch();
    }
  }
  async function pasarAUnAgente(hija: string) {
    const c = ui.cur;
    if (!c) return;
    try {
      const r = await api.integrarRelevo(c.host, c.tablero, hija);
      setRelevoArmado(`Relevo armado (${r.lineas} líneas) con los archivos en conflicto: lánzalo con «Seguir con…» de esta tarjeta.`);
    } catch (x) {
      setRelevoArmado(x instanceof Error ? x.message : String(x));
    }
  }
  const verGit = () => setUi('superficie', 'git');
  const abrir = (id: string) => {
    const c = ui.cur, r = resumen();
    if (c && r) estado.abrirTarjeta({ host: c.host, tablero: c.tablero, id }, r.ws);
  };

  return (
    <Show when={n() > 0 || anadiendoSubtarea()}>
      <div data-subtareas style={{
        flex: 'none', margin: '0 12px 12px', background: 'var(--fondo-panel)', 'border-radius': '10px', border: '1px solid var(--fondo-control)',
        display: 'flex', 'flex-direction': 'column', 'max-height': '220px', overflow: 'auto',
      }}>
        <div style={{ display: 'flex', 'align-items': 'center', gap: '10px', padding: '8px 14px', 'font-size': '12px', color: 'var(--texto-meta)' }}>
          <span style={{ color: 'var(--texto-2)', 'font-weight': '600' }}>Subtareas</span>
          <Show when={n() > 0}>
            <span data-subtareas-cuenta style={{ 'font-family': 'var(--mono)' }}>{resumen()?.hijas_hechas ?? 0}/{n()} hechas</span>
          </Show>
          <Show when={choques().length > 0}>
            <span data-subtareas-choque title="Dos subtareas van a tocar el mismo archivo: conviene mirarlo antes de integrarlas."
              style={{ color: 'var(--atencion-texto)' }}>⚠ tocan los mismos archivos</span>
          </Show>
          <span style={{ flex: '1' }} />
          <Show when={n() > 0}>
            <button type="button" class="h-chip" onClick={() => setAnadiendoSubtarea(!anadiendoSubtarea())} style={{
              height: '22px', padding: '0 8px', 'border-radius': '6px', border: 'none', background: 'var(--fondo-control)', color: 'var(--texto-2)',
              font: '12px var(--sans)', cursor: 'pointer',
            }}>+ Subtarea</button>
          </Show>
        </div>
        <For each={lista()}>
          {(h) => (
            <div style={{ display: 'flex', 'align-items': 'center', 'min-width': '0' }}>
              <button type="button" data-hija={h.id} onClick={() => abrir(h.id)} class="h-claro" style={{
                display: 'flex', 'align-items': 'center', gap: '10px', padding: '6px 14px', border: 'none', background: 'transparent', flex: '1',
                color: 'var(--texto)', 'text-align': 'left', cursor: 'pointer', font: '12.5px var(--sans)', 'min-width': '0',
              }}>
                <Glifo ag={agDeHija(h)} />
                <span style={{ 'font-family': 'var(--mono)', color: 'var(--texto-meta)', 'font-size': '11px', flex: 'none' }}>{h.id}</span>
                <span style={{ flex: '1', 'min-width': '0', overflow: 'hidden', 'text-overflow': 'ellipsis', 'white-space': 'nowrap' }}>{h.titulo}</span>
                <span data-hija-estado style={{ color: 'var(--texto-meta)', 'font-size': '11.5px', 'white-space': 'nowrap' }}>{textoHija(h)}</span>
                <Show when={h.archivos.length > 0}>
                  <span data-hija-archivos title={h.archivos.join('\n')} style={{ 'font-family': 'var(--mono)', 'font-size': '11px', color: 'var(--texto-meta)', 'white-space': 'nowrap' }}>
                    {h.archivos.length} archivo{h.archivos.length === 1 ? '' : 's'}
                  </span>
                </Show>
                <Show when={(h.comparte ?? []).length > 0}>
                  <span data-hija-choque title={(h.comparte ?? []).map((c) => `${c.archivo} (también ${c.con.join(', ')})`).join('\n')}
                    style={{ color: 'var(--atencion-texto)', 'font-size': '11px', 'white-space': 'nowrap' }}>
                    ⚠ {(h.comparte ?? []).length === 1 ? h.comparte![0].archivo : `${h.comparte!.length} archivos compartidos`}
                  </span>
                </Show>
              </button>
              <Show when={h.rama && !h.hecha}>
                <button type="button" data-integrar={h.id} disabled={!!integrando()} onClick={() => void integrar(h.id)}
                  title="Mezclar la rama de esta subtarea en la de la madre (git merge --no-ff)" style={{
                    flex: 'none', height: '22px', margin: '0 14px 0 4px', padding: '0 9px', 'border-radius': '6px', border: 'none', background: 'var(--fondo-control)',
                    color: 'var(--texto-2)', font: '500 11.5px var(--sans)', cursor: 'pointer', opacity: integrando() ? '.6' : '1',
                  }}>{integrando() === h.id ? 'Integrando…' : 'Integrar'}</button>
              </Show>
            </div>
          )}
        </For>
        <Show when={integracion()}>
          {(i) => (
            <div data-integracion={i().hija} data-estado={i().res?.estado ?? 'error'} style={{
              margin: '4px 14px 8px', padding: '8px 10px', 'border-radius': '8px', background: 'var(--fondo-app)', border: '1px solid var(--fondo-control)',
              display: 'flex', 'flex-direction': 'column', gap: '6px', 'font-size': '12px', color: 'var(--texto-2)',
            }}>
              <Show when={i().error}><span data-integracion-error style={{ color: 'var(--error)' }}>{i().error}</span></Show>
              <Show when={i().res}>
                {(r) => (
                  <>
                    <Show when={r().estado !== 'conflicto'}>
                      <span data-integracion-ok style={{ color: 'var(--ok)' }}>
                        {r().hija} {r().estado === 'ya-integrada' ? 'ya estaba integrada' : 'integrada'} en {r().madre}
                        {r().commit ? ` (commit ${r().commit})` : ''}{r().hecha ? ' y pasó a hecho' : ''}.
                      </span>
                    </Show>
                    <Show when={r().estado === 'conflicto'}>
                      <span data-integracion-conflicto style={{ color: 'var(--atencion-texto)' }}>
                        Conflicto al integrar {r().hija}: {(r().archivos ?? []).length} archivo{(r().archivos ?? []).length === 1 ? '' : 's'} sin resolver en la carpeta de esta tarjeta.
                      </span>
                      <ul data-conflicto-archivos style={{ margin: '0', 'padding-left': '18px', font: '11.5px var(--mono)', color: 'var(--texto-2)' }}>
                        <For each={r().archivos ?? []}>{(a) => <li>{a}</li>}</For>
                      </ul>
                      <span style={{ display: 'flex', gap: '8px', 'align-items': 'center' }}>
                        <button type="button" data-ver-git onClick={verGit} style={{ height: '24px', padding: '0 10px', 'border-radius': '6px', border: 'none', background: 'var(--fondo-control)', color: 'var(--texto)', font: '500 11.5px var(--sans)', cursor: 'pointer' }}>Ver en Git</button>
                        <button type="button" data-pasar-agente onClick={() => void pasarAUnAgente(r().hija)} style={{ height: '24px', padding: '0 10px', 'border-radius': '6px', border: 'none', background: 'var(--fondo-control)', color: 'var(--texto)', font: '500 11.5px var(--sans)', cursor: 'pointer' }}>Pasar a un agente</button>
                        <button type="button" data-reintegrar onClick={() => void integrar(r().hija)} disabled={!!integrando()} style={{ height: '24px', padding: '0 10px', 'border-radius': '6px', border: 'none', background: 'var(--fondo-control)', color: 'var(--texto)', font: '500 11.5px var(--sans)', cursor: 'pointer' }}>Ya lo resolví: integrar de nuevo</button>
                      </span>
                      <Show when={relevoArmado()}><span data-relevo-armado style={{ color: 'var(--texto-meta)' }}>{relevoArmado()}</span></Show>
                    </Show>
                    <For each={r().avisos ?? []}>{(a) => <span data-aviso style={{ color: 'var(--atencion)' }}>{a}</span>}</For>
                  </>
                )}
              </Show>
            </div>
          )}
        </Show>
        <Show when={anadiendoSubtarea()}>
          <form data-subtarea-nueva onSubmit={(e) => void crear(e)} style={{ display: 'flex', 'align-items': 'center', gap: '8px', padding: '8px 14px' }}>
            <input aria-label="Título de la subtarea" placeholder="Título de la subtarea" value={titulo()} onInput={(e) => setTitulo(e.currentTarget.value)}
              ref={(el) => queueMicrotask(() => el.focus())}
              style={{ flex: '1', height: '26px', padding: '0 10px', 'border-radius': '7px', border: '1px solid var(--fondo-hover)', background: 'var(--fondo-hondo)', color: 'var(--texto)', font: '12.5px var(--sans)' }} />
            <button type="submit" disabled={ocupado() || !titulo().trim()} style={{
              height: '26px', padding: '0 12px', 'border-radius': '7px', border: 'none', background: 'var(--fondo-activo)', color: 'var(--texto)',
              font: '500 12.5px var(--sans)', cursor: 'pointer', opacity: ocupado() || !titulo().trim() ? '.6' : '1',
            }}>Crear</button>
            <Show when={err()}><span style={{ color: 'var(--error)', 'font-size': '11px' }}>{err()}</span></Show>
          </form>
        </Show>
      </div>
    </Show>
  );
}
