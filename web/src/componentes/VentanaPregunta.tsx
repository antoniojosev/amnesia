// «Claude te pregunta»: la ventana de una pregunta con opciones (AskUserQuestion). No es un permiso:
// cada pregunta se contesta eligiendo una opción (o varias, si lo admite) o escribiendo otra respuesta.
// «Responder» manda las respuestas al daemon, que se las da al agente por el hook PreToolUse; la sesión
// sigue sin tocar la terminal. «Responder en la terminal» devuelve la pregunta a la consola del agente.
// Como en la ventana de permiso, ningún botón tiene el foco al abrir y ⌘↵ no contesta nada.
import { For, Show, createMemo, createSignal, onCleanup } from 'solid-js';
import { permisos, type PermisoVista } from '../lib/permisos';
import { datos, hace } from '../lib/datos';
import type { PreguntaAgente } from '../lib/tipos';
import Hoja from './base/Hoja';
import Boton from './base/Boton';
import Chip from './base/Chip';

const OTRA = '\u0000otra';

export default function VentanaPregunta(props: { p: PermisoVista }) {
  const p = () => props.p;
  const preguntas = createMemo<PreguntaAgente[]>(() => p().preguntas ?? []);
  const [ocupado, setOcupado] = createSignal(false);
  const [error, setError] = createSignal('');
  const [ahora, setAhora] = createSignal(Date.now());
  const reloj = window.setInterval(() => setAhora(Date.now()), 1000);
  onCleanup(() => window.clearInterval(reloj));
  // Por pregunta: las etiquetas elegidas (OTRA = «otra respuesta») y el texto libre.
  const [elegidas, setElegidas] = createSignal<Record<string, string[]>>({});
  const [otras, setOtras] = createSignal<Record<string, string>>({});

  const total = createMemo(() => permisos.pendientes().length);
  const posicion = createMemo(() => permisos.pendientes().findIndex((x) => x.id === p().id) + 1);
  const otroHost = () => datos.foto.hosts.find((h) => h.host === p().host && !h.propio)?.host;
  const donde = () => [p().agente, p().terminal, p().workspace, otroHost()].filter(Boolean).join(' · ');
  const restante = createMemo(() => {
    const espera = permisos.vista(p().host).espera_s;
    if (!espera) return null;
    return Math.max(0, Math.ceil((Date.parse(p().fecha) + espera * 1000 - ahora()) / 1000));
  });

  const marcadas = (q: PreguntaAgente) => elegidas()[q.texto] ?? [];
  const alternar = (q: PreguntaAgente, etiqueta: string) => {
    setElegidas((m) => {
      const hay = m[q.texto] ?? [];
      const sig = q.multiple
        ? (hay.includes(etiqueta) ? hay.filter((x) => x !== etiqueta) : [...hay, etiqueta])
        : (hay[0] === etiqueta ? [] : [etiqueta]);
      return { ...m, [q.texto]: sig };
    });
  };
  /** La respuesta de una pregunta, o '' si falta: las etiquetas elegidas (unidas por coma) y/o el texto libre. */
  const respuesta = (q: PreguntaAgente) => {
    const partes = marcadas(q).filter((x) => x !== OTRA);
    if (marcadas(q).includes(OTRA) && (otras()[q.texto] ?? '').trim()) partes.push(otras()[q.texto].trim());
    return partes.join(', ');
  };
  const completa = createMemo(() => preguntas().length > 0 && preguntas().every((q) => respuesta(q) !== ''));

  async function mandar(decision: 'responder' | 'terminal') {
    if (ocupado()) return;
    setOcupado(true); setError('');
    try {
      const r = decision === 'responder' ? Object.fromEntries(preguntas().map((q) => [q.texto, respuesta(q)])) : undefined;
      await permisos.decidir(p(), decision, r);
    } catch (e) { setError(e instanceof Error ? e.message : 'no se pudo enviar la respuesta'); } finally { setOcupado(false); }
  }

  return (
    <Hoja data-ventana-permiso={p().id} data-ventana-pregunta={p().id} capa="permiso" ancho="xl" sinPie cerrarConVelo={false} devolverFoco={false}
      onCerrar={() => permisos.aplazar(p().id)}
      titulo={<>
        <span id="permiso-titulo"><span data-herramienta>{p().agente}</span> te pregunta</span>
        <Show when={total() > 1}><span data-cola class="h-permiso__cola">{posicion()} de {total()}</span></Show>
      </>}
      sub={<span class="h-permiso__donde">{donde()} · {hace(p().fecha)}</span>}>
      <div class="h-preguntas">
        <For each={preguntas()}>{(q, i) => (
          <fieldset class="h-pregunta" data-pregunta={i()}>
            <legend class="h-pregunta__texto">
              <Show when={q.cabecera}><span class="h-pregunta__cab">{q.cabecera}</span></Show>
              {q.texto}
              <Show when={q.multiple}><span class="h-pregunta__multi">puedes elegir varias</span></Show>
            </legend>
            <div class="h-pregunta__opciones" role={q.multiple ? 'group' : 'radiogroup'}>
              <For each={q.opciones}>{(o) => (
                <Chip activo={marcadas(q).includes(o.etiqueta)} data-opcion={o.etiqueta} class="h-opcion" title={o.descripcion}
                  role={q.multiple ? undefined : 'radio'} aria-checked={q.multiple ? undefined : marcadas(q).includes(o.etiqueta)}
                  onClick={() => alternar(q, o.etiqueta)}>
                  <span class="h-opcion__etq">{o.etiqueta}</span>
                  <Show when={o.descripcion}><span class="h-opcion__desc">{o.descripcion}</span></Show>
                </Chip>
              )}</For>
              <Chip activo={marcadas(q).includes(OTRA)} data-opcion="otra" class="h-opcion h-opcion--otra" onClick={() => alternar(q, OTRA)}>
                <span class="h-opcion__etq">Otra respuesta…</span>
              </Chip>
            </div>
            <Show when={marcadas(q).includes(OTRA)}>
              <textarea class="b-entrada h-pregunta__otra" rows={2} data-otra={i()} placeholder="Escribe tu respuesta"
                value={otras()[q.texto] ?? ''} onInput={(e) => setOtras((m) => ({ ...m, [q.texto]: e.currentTarget.value }))}
                ref={(el) => queueMicrotask(() => el.focus())} />
            </Show>
          </fieldset>
        )}</For>
      </div>
      <Show when={error()}><div role="alert" class="h-aviso h-aviso--error">{error()}</div></Show>
      <Show when={restante() !== null}>
        <div data-restante class="h-nota">
          {restante()! > 0
            ? `Si no respondes en ${restante()} s, el agente te lo pregunta en su terminal.`
            : 'La espera venció: el agente ya te lo pregunta en su terminal.'}
        </div>
      </Show>
      <div class="h-permiso__pie">
        <Boton variante="primaria" data-decision="responder" disabled={ocupado() || !completa()} onClick={() => void mandar('responder')}
          title={completa() ? undefined : 'Elige una respuesta para cada pregunta'}>Responder</Boton>
        <Boton variante="secundaria" data-decision="terminal" disabled={ocupado()} onClick={() => void mandar('terminal')}
          title="Cierra la ventana y el agente te hace la pregunta en su terminal">Responder en la terminal</Boton>
        <Boton variante="plana" data-decision="despues" onClick={() => permisos.aplazar(p().id)}
          title="Cierra la ventana; sigue pendiente hasta que venza la espera, y luego el agente pregunta en su terminal">Más tarde</Boton>
      </div>
    </Hoja>
  );
}
