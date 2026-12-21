// Hoja «Archivar» (P4 · N-12): dice lo que va a pasar antes de archivar. No es destructiva (botón azul):
// respaldo del worktree, arena apagada, terminales plegadas sin matar procesos vivos, spec y bitácora
// conservadas. Si la sesión te necesita, lo dice arriba en ámbar. El daemon todavía no archiva
// (PENDIENTES-BACK § Archivar): la hoja enumera y el botón explica por qué no sigue.
import { For, Show, createSignal } from 'solid-js';
import Hoja from './base/Hoja';
import { datos } from '../lib/datos';
import { terminales, primerPlano } from '../lib/terminales';
import type { RefTarjeta } from '../lib/ui';

const [pedido, setPedido] = createSignal<RefTarjeta | null>(null);
export const archivar = (r: RefTarjeta) => setPedido({ ...r });

export default function HojaArchivar() {
  return <Show when={pedido()} keyed>{(r) => <Contenido r={r} />}</Show>;
}

function Linea(p: { ok: boolean; children: any }) {
  return (
    <li style={{ display: 'flex', gap: '10px', 'align-items': 'baseline', 'line-height': '1.45' }}>
      <span aria-hidden="true" style={{ font: 'var(--m-meta)', color: p.ok ? 'var(--ok)' : 'var(--atencion)', width: '10px', flex: 'none' }}>{p.ok ? '✓' : '●'}</span>
      <span>{p.children}</span>
    </li>
  );
}

function Contenido(props: { r: RefTarjeta }) {
  const r = () => props.r;
  const t = () => datos.tarjetas().find((x) => x.host === r().host && x.tablero === r().tablero && x.id === r().id);
  const suyas = () => terminales.lista().filter((x) => x.host === r().host && x.tarjeta === r().id);
  const vivas = () => suyas().map((x) => primerPlano(x)).filter(Boolean);
  const [borrarWorktree, setBorrarWorktree] = createSignal(false);
  const code = (s: string) => <code style={{ font: 'var(--m-base)', color: 'var(--texto)' }}>{s}</code>;
  return (
    <Hoja
      data-hoja="archivar"
      titulo={`Archivar ${r().id}`}
      sub={t()?.titulo}
      onCerrar={() => setPedido(null)}
      efecto={<span>Deshacible desde Archivadas · «Restaurar». <span class="h-nota">El daemon aún no archiva: falta su parte.</span></span>}
      primaria={{ texto: 'Archivar', onClick: () => {}, deshabilitada: true }}
    >
      <Show when={t()?.sesion?.estado === 'te-necesita'}>
        <p data-archivar-necesita class="h-caja h-caja--atencion">
          La sesión te necesita{t()!.sesion!.motivo ? `: ${t()!.sesion!.motivo}` : ''}. Mejor responder antes de archivar.
        </p>
      </Show>
      <ul data-archivar-lista style={{ margin: '0', padding: '0', 'list-style': 'none', display: 'flex', 'flex-direction': 'column', gap: '10px' }}>
        <Show when={t()?.rama}>
          <Linea ok>Se guarda un respaldo del worktree (diff, archivos sin seguimiento, datos de la tarjeta) en {code(`~/.amnesia/respaldos/${r().id}/`)}.</Linea>
        </Show>
        <Linea ok>{(t()?.puerto ?? 0) > 0 ? <>La arena se apaga (está en {code(`:${t()!.puerto}`)}).</> : 'La arena se apaga (estaba apagada).'}</Linea>
        <Show when={suyas().length > 0} fallback={<Linea ok>No tiene terminales abiertas.</Linea>}>
          <Linea ok={vivas().length === 0}>
            {suyas().length === 1 ? 'Su terminal se pliega.' : `${suyas().length} terminales se pliegan.`}
            <Show when={vivas().length > 0}>
              {' '}{vivas().length === 1 ? 'Una tiene un proceso vivo' : `${vivas().length} tienen procesos vivos`} (
              <For each={vivas()}>{(v, i) => <>{i() > 0 ? ', ' : ''}{code(v)}</>}</For>
              ): no se cierra; la encontrarás en la tarjeta archivada.
            </Show>
          </Linea>
        </Show>
        <Linea ok>Spec, bitácora, decisiones y la rama en origin se conservan. La tarjeta sale del tablero a «Archivadas».</Linea>
      </ul>
      <Show when={t()?.rama}>
        <label class="h-casilla">
          <input type="checkbox" checked={borrarWorktree()} onChange={(e) => setBorrarWorktree(e.currentTarget.checked)} />
          Borrar también el worktree local (la rama se queda)
        </label>
      </Show>
    </Hoja>
  );
}
