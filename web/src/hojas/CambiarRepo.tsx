// «Cambiar de repo…» (Inspector ···): muda la tarjeta a otro repo del workspace. El daemon prepara el worktree
// en el repo nuevo, cierra la sesión de la tarjeta y abre otra allí con un traspaso (hoja de relevo + resumen
// de la conversación). El worktree anterior no se borra. Si tiene cambios sin commit, se listan y se pide
// confirmar: se quedan en esa carpeta, no viajan.
import { For, Show, createMemo, createSignal } from 'solid-js';
import { api, ErrorAPI, type ResultadoMover, type SinCommit } from '../lib/api';
import { abierta } from '../lib/abierta';
import { datos } from '../lib/datos';
import { textoError } from '../vistas/partes/acciones';
import BaseHoja, { Campo } from '../componentes/base/Hoja';
import SelectorRepo from './SelectorRepo';

export interface DestinoCambiarRepo { host: string; tablero: string; id: string; nombre: string; repoActual?: string }

const MAX_ARCHIVOS = 8;

export function CambiarRepoHoja(p: { destino: DestinoCambiarRepo; onCerrar: () => void }) {
  const ws = createMemo(() => datos.workspaces().find((w) => w.host === p.destino.host && w.tablero === p.destino.tablero));
  const repos = createMemo(() => (ws()?.repos ?? []).filter((r) => r !== p.destino.repoActual));
  const [repo, setRepo] = createSignal<string | null>(repos().length === 1 ? repos()[0] : null);
  const [ocupado, setOcupado] = createSignal(false);
  const [err, setErr] = createSignal('');
  const [sinCommit, setSinCommit] = createSignal<SinCommit | null>(null);
  const [hecho, setHecho] = createSignal<ResultadoMover | null>(null);

  const elegir = (r: string | null) => { setRepo(r); setSinCommit(null); setErr(''); };
  const mover = async () => {
    const r = repo();
    if (!r || ocupado()) return;
    setErr(''); setOcupado(true);
    try {
      const res = await api.cambiarRepo(p.destino.host, p.destino.tablero, p.destino.id, { repo: r, confirmar: !!sinCommit() });
      abierta.refetch();
      setHecho(res);
    } catch (e) {
      const sc = e instanceof ErrorAPI && e.estado === 409 ? (e.datos?.sin_commit as SinCommit | undefined) : undefined;
      if (sc) setSinCommit(sc); else setErr(textoError(e));
    } finally { setOcupado(false); }
  };

  return (
    <BaseHoja data-hoja="cambiar-repo" ancho="normal" titulo="Cambiar de repo" sub={`tarjeta ${p.destino.nombre}`}
      onCerrar={p.onCerrar} bloqueada={ocupado()}
      efecto={err() ? <span data-error class="h-error" title={err()}>{err()}</span> : undefined}
      textoCancelar={hecho() ? 'Cerrar' : undefined}
      primaria={hecho() ? undefined : {
        texto: sinCommit() ? 'Mover igual' : 'Mover', onClick: () => void mover(), deshabilitada: !repo(),
        cargando: ocupado() && 'Resumiendo y moviendo',
      }}>
      <Show when={!hecho()} fallback={
        <div data-repo-movido class="h-pila">
          <span>Listo: la tarjeta trabaja en <b>{hecho()!.repo}</b>, rama <code class="t-mono">{hecho()!.rama}</code>.</span>
          <span class="h-nota">Worktree nuevo: <code class="t-mono">{hecho()!.worktree}</code></span>
          <Show when={hecho()!.sesion}><span class="h-nota">La terminal de la tarjeta ya tiene una sesión nueva con el traspaso.</span></Show>
          <Show when={hecho()!.worktree_anterior}><span class="h-nota">El anterior sigue en <code class="t-mono">{hecho()!.worktree_anterior}</code> (no se borró).</span></Show>
          <For each={hecho()!.avisos}>{(a) => <span data-aviso class="h-aviso h-aviso--atencion">{a}</span>}</For>
        </div>
      }>
        <Campo etiqueta="Repo destino" for="cr-repo" ayuda={p.destino.repoActual ? `ahora trabaja en ${p.destino.repoActual}` : 'la tarjeta aún no tiene repo'}>
          <SelectorRepo id="cr-repo" repos={repos()} valor={repo()} onElegir={elegir} nombreWs={ws()?.nombre} />
        </Campo>
        <div class="h-nota" data-explica-mover>
          La sesión de la tarjeta se cierra y arranca otra en un worktree de {repo() ?? 'ese repo'}, con un resumen de lo
          hablado y la hoja de relevo. El worktree actual se queda en disco.
        </div>
        <Show when={sinCommit()}>
          <div data-sin-commit class="h-aviso h-aviso--atencion h-pila">
            <span>El worktree actual tiene {sinCommit()!.archivos.length} {sinCommit()!.archivos.length === 1 ? 'cambio' : 'cambios'} sin commit. No viajan: se quedan en <code class="t-mono">{sinCommit()!.worktree}</code>.</span>
            <code class="t-mono">{sinCommit()!.archivos.slice(0, MAX_ARCHIVOS).join(' · ')}{sinCommit()!.archivos.length > MAX_ARCHIVOS ? ` · y ${sinCommit()!.archivos.length - MAX_ARCHIVOS} más` : ''}</code>
          </div>
        </Show>
      </Show>
    </BaseHoja>
  );
}
