// Hoja Nuevo · Hilo (H21 · H28/R14): la misma anatomía que Nueva tarjeta (Hoja + Campo, SelectorRepo,
// Chip, verbo «Crear hilo»). Repo, agente, rama (la actual del repo o una propia con la plantilla, que se
// ve sugerida), nombre (lo pone la IA con la primera sesión) y primer mensaje, opcionales. Sin spec ni
// columna: lo que pase queda en la bitácora del hilo. Abre la sesión en un tab nuevo.
import { For, Show, createMemo, createResource, createSignal } from 'solid-js';
import Hoja, { Campo } from '../componentes/base/Hoja';
import { Chip } from '../componentes/base';
import SelectorRepo from './SelectorRepo';
import { PLANTILLA_RAMA_POR_DEFECTO, expandirRama } from '../lib/ajustes';
import { comprobarRama } from '../lib/ramas';
import { estado, claveTarjeta } from '../lib/ui';
import { datos } from '../lib/datos';
import { api, type AbrirHilo } from '../lib/api';
import { claveHilo, hilos } from '../lib/hilos';
import { textoError } from '../vistas/partes/acciones';
import { pegadoDeImagenes } from '../lib/adjuntos';
import AdjuntosPegados from '../componentes/AdjuntosPegados';

const base = (r: string) => r.split('/').filter(Boolean).pop() ?? r;
const AGENTES: { id: AbrirHilo['agente']; texto: string }[] = [
  { id: 'claude', texto: '◐ claude' }, { id: 'opencode', texto: '◐ opencode' }, { id: 'shell', texto: '> shell' },
];
const TIPOS: { id: 'tarjeta' | 'hilo'; texto: string }[] = [{ id: 'tarjeta', texto: 'Tarjeta' }, { id: 'hilo', texto: 'Hilo' }];

/** Conmutador Tarjeta | Hilo junto al título de la hoja Nuevo; cambia de hoja conservando el repo. */
export function ConmutadorNuevo(p: { tipo: 'tarjeta' | 'hilo'; repo: string | null }) {
  const { setUi } = estado;
  const ir = (t: 'tarjeta' | 'hilo') => {
    if (t === p.tipo) return;
    if (t === 'hilo') setUi({ nuevaTarjeta: null, nuevoHilo: { repo: p.repo } });
    else setUi({ nuevoHilo: null, nuevaTarjeta: { repo: p.repo } });
  };
  return (
    <div class="b-segmentado h-conmutador" role="tablist" aria-label="Tipo" data-conmutador-nuevo>
      <For each={TIPOS}>{(t) => (
        <button type="button" role="tab" class="b-segmentado__item" aria-selected={p.tipo === t.id ? 'true' : 'false'} data-tipo-nuevo={t.id} onClick={() => ir(t.id)}>{t.texto}</button>
      )}</For>
    </div>
  );
}

export default function NuevoHilo() {
  const { ui, setUi } = estado;
  const ws = createMemo(() => datos.workspaces().find((w) => w.clave === ui.ws) ?? datos.workspaces()[0]);
  const repos = () => ws()?.repos ?? [];
  const [repo, setRepo] = createSignal<string | null>(ui.nuevoHilo?.repo ?? ws()?.repos[0] ?? null);
  const [agente, setAgente] = createSignal<AbrirHilo['agente']>('claude');
  const [rama, setRama] = createSignal<AbrirHilo['rama']>('');
  const [nombre, setNombre] = createSignal('');
  const [mensaje, setMensaje] = createSignal('');
  const imagenes = pegadoDeImagenes({ host: () => ws()?.host, ws: () => ws()?.nombre, valor: mensaje, poner: setMensaje });
  const [ocupado, setOcupado] = createSignal(false);
  const [err, setErr] = createSignal('');

  // La rama actual del repo se conoce por los hilos que ya trabajan en él; si no, «actual».
  const ramaActual = () => hilos.deRepo(base(repo() ?? '')).find((h) => h.rama)?.rama ?? '';
  const vivosEnRama = () => (rama() === 'propia' ? [] : hilos.deRepo(base(repo() ?? '')).filter((h) => h.vivas > 0 && (!ramaActual() || h.rama === ramaActual())));
  const siguiente = () => {
    const ns = hilos.lista().map((h) => h.numero ?? 0);
    const n = (ns.length ? Math.max(...ns) : 0) + 1;
    return `${ws()?.clave ?? ''}-H${String(n).padStart(2, '0')}`;
  };
  // Rama propia: la plantilla del workspace con la clave del hilo, como la resuelve el daemon.
  const [plantilla] = createResource(() => (rama() === 'propia' && ws() ? [ws()!.host, ws()!.nombre] as const : undefined),
    ([h, n]) => api.ajustesWorkspace(h, n).then((v) => v.valores['worktrees.branch']).catch(() => undefined));
  const ramaSugerida = () => {
    if (rama() !== 'propia' || !repo()) return '';
    const pl = typeof plantilla() === 'string' && plantilla() ? String(plantilla()) : PLANTILLA_RAMA_POR_DEFECTO;
    return expandirRama(pl, { id: siguiente(), titulo: nombre().trim(), repo: base(repo()!) });
  };
  const estadoSugerida = () => comprobarRama(ramaSugerida(), base(repo() ?? ''), datos.porWs(ws()?.clave ?? '')).tipo;
  const efecto = () => {
    if (!repo()) return 'Elige el repo donde se trabaja.';
    const sobre = rama() === 'propia' ? 'en una rama propia (plantilla de ramas)' : `sobre ${ramaActual() || 'la rama actual'}`;
    return `Abre ${agente()} en ▦ ${base(repo()!)} ${sobre}, en un tab nuevo`;
  };

  async function abrir() {
    const w = ws();
    if (!w || !repo() || ocupado()) return;
    setOcupado(true); setErr('');
    try {
      const r = await api.abrirHilo(w.host, w.nombre, {
        repo: base(repo()!), agente: agente(), rama: rama(),
        ...(nombre().trim() ? { nombre: nombre().trim() } : {}),
        ...(agente() !== 'shell' && mensaje().trim() ? { mensaje: mensaje().trim() } : {}),
      });
      const ref = { host: w.host, tablero: w.nombre, id: r.hilo.id };
      if (r.terminal) setUi('termActiva', claveTarjeta(ref), r.terminal);
      hilos.refrescar();
      estado.abrirHilo(ref, w.clave);
    } catch (e) { setErr(textoError(e)); } finally { setOcupado(false); }
  }

  return (
    <Hoja data-hoja="nuevo-hilo" ancho="ancha" titulo="Nuevo" junto={<ConmutadorNuevo tipo="hilo" repo={repo()} />}
      sub={ws() ? `${ws()!.nombre} · será ${siguiente()}` : undefined}
      onCerrar={() => setUi('nuevoHilo', null)} efecto={err() ? <span class="h-error">{err()}</span> : efecto()}
      primaria={{ texto: 'Crear hilo', onClick: () => void abrir(), cargando: ocupado() && 'Creando', deshabilitada: !repo() || imagenes.ocupado(), atajo: '⌘↵' }}>
      <Campo etiqueta="Repo" for="nh-repo">
        <SelectorRepo id="nh-repo" repos={repos()} valor={repo()} onElegir={(r) => r && setRepo(r)} nombreWs={ws()?.nombre}
          onAnadir={() => setUi('anadirRepo', { papel: 'trabajo', desdeTarjeta: false })} />
      </Campo>
      <div class="h-rejilla2">
        <Campo etiqueta="Agente">
          <div class="h-chips" role="group" aria-label="Agente">
            <For each={AGENTES}>{(a) => <Chip activo={agente() === a.id} data-nh-agente={a.id} onClick={() => setAgente(a.id)}>{a.texto}</Chip>}</For>
          </div>
        </Campo>
        <Campo etiqueta="Rama" aviso={vivosEnRama().length ? `● ${vivosEnRama().map(claveHilo).join(' y ')} ${vivosEnRama().length === 1 ? 'está vivo' : 'están vivos'} en ${ramaActual() || 'la rama actual'}` : undefined}>
          <div class="h-chips" role="group" aria-label="Rama">
            <Chip activo={rama() === ''} data-nh-rama="actual" onClick={() => setRama('')}>actual{ramaActual() ? ` · ${ramaActual()}` : ''}</Chip>
            <Chip activo={rama() === 'propia'} data-nh-rama="propia" onClick={() => setRama('propia')}>rama propia</Chip>
          </div>
        </Campo>
      </div>
      <Show when={ramaSugerida()}>
        <div class="h-rama" data-nh-rama-sugerida>
          <div class="h-rama__fila">
            <span class="h-rama__nombre">{ramaSugerida()}</span>
            <span class={`h-rama__estado h-rama__estado--${estadoSugerida()}`} title="comprobada contra las tarjetas del workspace">
              {estadoSugerida() === 'libre' ? '✓ libre' : estadoSugerida() === 'existe' ? 'ya existe' : 'en otro worktree'}
            </span>
          </div>
          <span class="h-sugerencia">sugerida por la plantilla de ramas · se crea con su worktree al crear el hilo</span>
        </div>
      </Show>
      <Campo etiqueta="Nombre · opcional" for="nh-nombre" ayuda="La IA lo pone con la primera sesión.">
        <input id="nh-nombre" class="b-entrada" data-nh-nombre value={nombre()} placeholder="Qué vas a hacer, si ya lo sabes" onInput={(e) => setNombre(e.currentTarget.value)} />
      </Campo>
      <Campo etiqueta="Para empezar · opcional" for="nh-mensaje" ayuda="Sin spec ni columna. Lo que pase queda en la bitácora del hilo.">
        <Show when={agente() !== 'shell'} fallback={<span class="b-campo__ayuda">Una shell no recibe mensaje: se abre en la carpeta del repo.</span>}>
          <textarea id="nh-mensaje" class="b-entrada h-area" data-nh-mensaje rows={3} value={mensaje()} placeholder="Primer mensaje al agente"
            onInput={(e) => setMensaje(e.currentTarget.value)} onPaste={(e) => imagenes.alPegar(e)} />
          <AdjuntosPegados adjuntos={imagenes.adjuntos()} onReintentar={(n) => void imagenes.reintentar(n)} />
        </Show>
      </Campo>
    </Hoja>
  );
}
