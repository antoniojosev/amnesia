// Ventana de permiso: un agente va a hacer algo y espera tu decisión. (La misma ventana confirma «dar contexto
// a <host>» cuando un programa de una terminal que sale por ssh o un contenedor pregunta por el contexto de amnesia:
// ahí «Siempre» es por host y no hay plazo, quien preguntó ya siguió sin contexto.) Muestra el comando o el diff
// completo y tres botones: Aprobar (esta vez), Rechazar y Siempre (esa herramienta, solo en esa sesión;
// no se ofrece en lo destructivo, que siempre pregunta). Mientras la ventana está a la vista el hook del
// agente espera; si no decides a tiempo, o la aplazas, el agente pregunta en su terminal como siempre.
// Ningún botón tiene el foco al abrir: una tecla de más en la terminal no aprueba nada. Va sobre Hoja
// (S04: role="dialog", Esc = «Más tarde», foco en la ventana) sin pie propio de Hoja, para que ⌘↵ no
// apruebe nada; clic fuera no la cierra.
import { For, Show, createEffect, createMemo, createSignal, on, onCleanup } from 'solid-js';
import { permisos, type PermisoVista } from '../lib/permisos';
import { datos, hace } from '../lib/datos';
import type { DecisionPermiso } from '../lib/tipos';
import Hoja from './base/Hoja';
import Boton from './base/Boton';
import VentanaPregunta from './VentanaPregunta';

const EDICIONES = new Set(['write', 'edit', 'multiedit', 'notebookedit', 'patch', 'apply_patch']);
/** Un diff se colorea; un comando se muestra tal cual (un «-x» al inicio de línea no es un cambio). */
export const esEdicion = (herramienta: string) => EDICIONES.has(herramienta.toLowerCase());

function claseLinea(l: string): string | undefined {
  if (l.startsWith('+')) return 'h-diff--mas';
  if (l.startsWith('-')) return 'h-diff--menos';
  if (l.startsWith('@@')) return 'h-diff--meta';
  return undefined;
}

export default function VentanaPermiso() {
  // La ventana sigue al id, no al objeto: cada estado que manda el daemon trae objetos nuevos y no
  // debe recrear la ventana (perdería el foco y el botón ocupado).
  const id = createMemo(() => permisos.actual()?.id);
  // D-08: al cerrarse la ventana (toda la cola), el foco vuelve a donde estaba: la PTY que pidió
  // si estabas en su tab, o la tuya. Al encadenar «2 de 3» no se toca.
  let previo: HTMLElement | null = null;
  createEffect(on(() => !!id(), (abierta) => {
    if (abierta) previo = document.activeElement as HTMLElement | null;
    else if (previo?.isConnected) { previo.focus({ preventScroll: true }); previo = null; }
  }, { defer: true }));
  return <Show when={id()} keyed>{(i) => <Ventana id={i} />}</Show>;
}

function Ventana(props: { id: string }) {
  const encontrado = createMemo(() => permisos.pendientes().find((x) => x.id === props.id));
  // Si lo decidió otra pestaña o venció, el permiso desaparece y la ventana con él.
  // Una pregunta con opciones tiene su propia ventana: se contesta, no se aprueba.
  return <Show when={encontrado()}>{(pp) => (pp().tipo === 'pregunta' && pp().preguntas?.length ? <VentanaPregunta p={pp()} /> : <Contenido p={pp()} />)}</Show>;
}

function Contenido(props: { p: PermisoVista }) {
  const p = () => props.p;
  const [ocupado, setOcupado] = createSignal(false);
  const [error, setError] = createSignal('');
  const [ahora, setAhora] = createSignal(Date.now());
  const reloj = window.setInterval(() => setAhora(Date.now()), 1000);
  onCleanup(() => window.clearInterval(reloj));

  const total = createMemo(() => permisos.pendientes().length);
  const posicion = createMemo(() => permisos.pendientes().findIndex((x) => x.id === p().id) + 1);
  const otroHost = () => datos.foto.hosts.find((h) => h.host === p().host && !h.propio)?.host;
  const lineas = createMemo(() => p().detalle.replace(/\n$/, '').split('\n').map((l) => ({ l, c: esEdicion(p().herramienta) ? claseLinea(l) : undefined })));
  const restante = createMemo(() => {
    const espera = permisos.vista(p().host).espera_s;
    if (!espera) return null;
    return Math.max(0, Math.ceil((Date.parse(p().fecha) + espera * 1000 - ahora()) / 1000));
  });
  const esContexto = () => p().tipo === 'contexto';
  const donde = () => [p().agente, p().terminal, p().workspace, otroHost()].filter(Boolean).join(' · ');

  async function decidir(d: DecisionPermiso) {
    if (ocupado()) return;
    setOcupado(true); setError('');
    try { await permisos.decidir(p(), d); } catch (e) { setError(e instanceof Error ? e.message : 'no se pudo enviar la decisión'); } finally { setOcupado(false); }
  }

  return (
    <Hoja data-ventana-permiso={p().id} capa="permiso" ancho="xl" sinPie cerrarConVelo={false} devolverFoco={false}
      class={p().destructivo ? 'b-hoja--destructiva' : undefined} onCerrar={() => permisos.aplazar(p().id)}
      titulo={<>
        <span id="permiso-titulo">
          <Show when={esContexto()} fallback={<>«<span data-herramienta>{p().herramienta}</span>» pide permiso</>}>
            Dar contexto a «<span data-herramienta>{p().destino}</span>»
          </Show>
        </span>
        <Show when={total() > 1}><span data-cola class="h-permiso__cola">{posicion()} de {total()}</span></Show>
      </>}
      sub={<span class="h-permiso__donde">{donde()} · {hace(p().fecha)}</span>}>
      <Show when={p().destructivo}>
        <div data-destructivo role="alert" class="h-caja h-caja--error">
          Coincide con «{p().destructivo}»: es destructivo y siempre te lo pregunta, aunque hayas dicho «siempre» antes.
        </div>
      </Show>
      <pre data-detalle tabindex="0" aria-label="Lo que va a hacer" class="h-pre h-pre--alto">
        <For each={lineas()}>{(x) => <div class={x.c}>{x.l || ' '}</div>}</For>
      </pre>
      <Show when={p().truncado}>
        <div data-truncado class="h-aviso h-aviso--atencion">
          Es más largo de lo que cabe aquí: se muestra solo el principio. Si dudas, rechaza y revísalo en la terminal.
        </div>
      </Show>
      <Show when={error()}><div role="alert" class="h-aviso h-aviso--error">{error()}</div></Show>
      <Show when={esContexto()}>
        <div data-nota-contexto class="h-nota">
          El programa que preguntó ya siguió sin el contexto de amnesia; lo recibirá la próxima vez que pregunte.
        </div>
      </Show>
      <Show when={!esContexto() && restante() !== null}>
        <div data-restante class="h-nota">
          {restante()! > 0
            ? `Si no decides en ${restante()} s, el agente te lo pregunta en su terminal.`
            : 'La espera venció: el agente ya te lo pregunta en su terminal.'}
        </div>
      </Show>
      <div class="h-permiso__pie">
        <Boton variante="secundaria" data-decision="rechazar" disabled={ocupado()} onClick={() => void decidir('rechazar')}>Rechazar</Boton>
        <Boton variante="primaria" data-decision="aprobar" disabled={ocupado()} onClick={() => void decidir('aprobar')}>
          {esContexto() ? 'Dar contexto esta vez' : 'Aprobar'}
        </Boton>
        {/* Lo destructivo no ofrece «siempre»: el botón queda deshabilitado y dice por qué. */}
        <Boton variante="secundaria" data-decision="siempre" disabled={ocupado() || !!p().destructivo} onClick={() => void decidir('siempre')}
          title={p().destructivo
            ? `No se ofrece: coincide con «${p().destructivo}», que siempre pregunta.`
            : esContexto()
              ? 'No vuelve a preguntar por este host, en ninguna terminal. Se guarda; puedes quitarlo en la vista de permisos.'
              : 'No vuelve a preguntar por esta herramienta mientras dure esta sesión. Lo destructivo sigue preguntando.'}>
          {esContexto() ? <>Siempre para «{p().destino}»</> : <>Siempre «{p().herramienta}» en esta sesión</>}
        </Boton>
        <Boton variante="plana" data-decision="despues" onClick={() => permisos.aplazar(p().id)}
          title="Cierra la ventana; sigue pendiente hasta que venza la espera, y luego el agente pregunta en su terminal">Más tarde</Boton>
      </div>
    </Hoja>
  );
}
