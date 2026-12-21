// Pestaña ▣ arena del panel de terminales (Q-44): los logs de la arena, de solo lectura. No es una PTY:
// no hay cursor ni se escribe nada. Se piden por tramos («desde» el último número de línea) mientras la
// pestaña está a la vista; se guardan las últimas 2000 líneas y se baja sola si estabas abajo.
import { For, Show, createEffect, createSignal, on, onCleanup } from 'solid-js';
import { api, type LineaLog } from '../../lib/api';
import { arena, ESTADO_ARENA } from '../../lib/arena';
import { estado, claveTarjeta } from '../../lib/ui';

const MAX = 2000;

export function LogsArena() {
  const [lineas, setLineas] = createSignal<LineaLog[]>([]);
  const [miembros, setMiembros] = createSignal<string[]>([]);
  const [avisos, setAvisos] = createSignal<string[]>([]);
  let caja!: HTMLDivElement;

  createEffect(on(() => (estado.ui.cur ? claveTarjeta(estado.ui.cur) : ''), (k) => {
    setLineas([]); setMiembros([]); setAvisos([]);
    const c = estado.ui.cur;
    if (!k || !c) return;
    let vivo = true, ultimo = 0;
    const pedir = async () => {
      if (document.visibilityState !== 'visible') return;
      const l = await api.logsEntorno(c.host, c.tablero, c.id, ultimo, 500).catch(() => undefined);
      if (!vivo || !l) return;
      setMiembros((l.miembros ?? []).map((m) => m.nombre));
      setAvisos(l.avisos ?? []);
      const nuevas = (l.lineas ?? []).filter((x) => x.seq > ultimo);
      ultimo = Math.max(ultimo, l.ultimo ?? 0);
      if (!nuevas.length) return;
      const abajo = caja.scrollHeight - caja.scrollTop - caja.clientHeight < 24;
      setLineas((prev) => [...prev, ...nuevas].slice(-MAX));
      if (abajo) queueMicrotask(() => { caja.scrollTop = caja.scrollHeight; });
    };
    void pedir();
    const t = setInterval(pedir, 1500);
    onCleanup(() => { vivo = false; clearInterval(t); });
  }));

  return (
    <div data-logs-arena style={{ flex: '1', 'min-height': '0', display: 'flex', 'flex-direction': 'column' }}>
      <div style={{ height: '28px', flex: 'none', display: 'flex', 'align-items': 'center', gap: '10px', padding: '0 18px', font: 'var(--m-meta)', color: 'var(--texto-meta)', 'border-bottom': '1px solid var(--fondo-panel)' }}>
        <span style={{ color: ESTADO_ARENA[arena.estado()].color }}>▣</span>
        <span>arena {ESTADO_ARENA[arena.estado()].texto}</span>
        <Show when={miembros().length}><span>· {miembros().join(' · ')}</span></Show>
        <span style={{ flex: '1' }} />
        <span>solo lectura</span>
      </div>
      <div ref={caja} style={{ flex: '1', 'min-height': '0', overflow: 'auto', padding: '10px 18px 16px', font: '12.5px/1.6 var(--mono)', color: 'var(--texto-2)', 'white-space': 'pre-wrap', 'word-break': 'break-all' }}>
        <For each={lineas()} fallback={<span style={{ color: 'var(--texto-meta)' }}>{avisos()[0] || 'La arena aún no ha escrito nada.'}</span>}>{(l) => (
          <div data-linea-log={l.seq} style={{ color: l.nivel === 'error' ? 'var(--error-texto)' : l.nivel === 'aviso' ? 'var(--atencion-texto)' : undefined }}>
            <Show when={miembros().length > 1}><span style={{ color: 'var(--texto-meta)' }}>[{l.miembro}] </span></Show>{l.texto}
          </div>
        )}</For>
      </div>
    </div>
  );
}
