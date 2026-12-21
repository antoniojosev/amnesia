// Fila de tabs de 36 px (P2): tarjetas abiertas, entre Lateral e inspector. Tab de 220 px:
// glifo · ID en el color del workspace · título · «×» fijo. Activo: fondo app + línea de 2 px del
// color del ws; inactivo: línea al 45 %. Desborde: «‹ N» / «N ›» con punto ámbar si un oculto te
// necesita. Clic activa (cambia de workspace si hace falta); clic central o «×» cierra.
// Como VS Code: el tab en vista previa (abierto con un clic en la Lateral) lleva el título en cursiva y lo
// reemplaza el siguiente clic; doble clic en el tab lo fija. El Tablero de cada workspace es un tab más:
// icono kanban (R17) · insignia del workspace a la izquierda · «Tablero» (R03 opción B), sin clave a la derecha.
// Las flechas de desborde van pegadas a los bordes.
import { For, Show, createEffect, createMemo, createSignal, on, onCleanup, onMount } from 'solid-js';
import { estado, type Tab } from '../lib/ui';
import { datos, type TarjetaVista } from '../lib/datos';
import { Glifo, Icono } from './comunes';
import { claveHilo, glifoHilo, hilos, nombreHilo } from '../lib/hilos';
import { Kanban } from 'lucide-solid';
import BadgeWs from './BadgeWs';

const ANCHO_TAB = 220, MIN_TAB = 150, ANCHO_FLECHA = 44;

export default function Tabs() {
  const { ui } = estado;
  let tira!: HTMLDivElement;
  // Como VS Code (tabSizing: shrink): los tabs se encogen de 220 a 150 px para llenar la fila; si aun así no
  // caben, la tira se desplaza (rueda, arrastre del panel táctil o las flechas) y nunca deja hueco a la derecha.
  const [ocultos, setOcultos] = createSignal<{ izq: number[]; der: number[] }>({ izq: [], der: [] });
  const medir = () => {
    if (!tira) return;
    const r = tira.getBoundingClientRect();
    const izq: number[] = [], der: number[] = [];
    tira.querySelectorAll<HTMLElement>('[data-i]').forEach((el) => {
      const b = el.getBoundingClientRect(), i = Number(el.dataset.i);
      if (b.left < r.left - 4) izq.push(i);
      else if (b.right > r.right + 4) der.push(i);
    });
    setOcultos({ izq, der });
  };
  onMount(() => {
    const ro = new ResizeObserver(medir);
    ro.observe(tira);
    tira.addEventListener('scroll', medir, { passive: true });
    // La rueda vertical desplaza la fila en horizontal.
    tira.addEventListener('wheel', (e) => { if (Math.abs(e.deltaY) > Math.abs(e.deltaX)) { tira.scrollLeft += e.deltaY; e.preventDefault(); } }, { passive: false });
    onCleanup(() => ro.disconnect());
  });
  createEffect(on(() => ui.tabs.length, () => queueMicrotask(medir)));
  // El tab activo siempre a la vista.
  createEffect(on(() => [ui.tabActivo, ui.tabs.length] as const, ([a]) => {
    if (a === null) return;
    queueMicrotask(() => { tira?.querySelector<HTMLElement>(`[data-i="${a}"]`)?.scrollIntoView({ block: 'nearest', inline: 'nearest' }); medir(); });
  }));
  const desplazar = (lado: 'izq' | 'der') => {
    const l = lado === 'izq' ? ocultos().izq : ocultos().der;
    if (!l.length) return;
    // Como una página: el oculto más cercano queda pegado al borde contrario.
    const i = lado === 'izq' ? l[l.length - 1] : l[0];
    tira.querySelector<HTMLElement>(`[data-i="${i}"]`)?.scrollIntoView({ block: 'nearest', inline: lado === 'izq' ? 'end' : 'start', behavior: 'smooth' });
  };

  const tarjetaDe = (t: Tab): TarjetaVista | undefined => datos.tarjetas().find((x) => x.host === t.ref.host && x.tablero === t.ref.tablero && x.id === t.ref.id);
  const colorWs = (clave: string) => datos.workspaces().find((w) => w.clave === clave)?.color ?? 'var(--ws-nuevo)';
  const necesitan = (is: number[]) => is.some((i) => tarjetaDe(ui.tabs[i])?.ag === 'need');

  return (
    <div role="tablist" aria-label="Tabs abiertos" data-tabs style={{
      height: 'var(--alto-tabs)', flex: 'none', display: 'flex', 'align-items': 'stretch', background: 'var(--fondo-riel)',
      'border-bottom': '1px solid var(--separador)', overflow: 'hidden', 'min-width': '0',
    }}>
      <Show when={ocultos().izq.length > 0}>
        <Flecha lado="izq" n={ocultos().izq.length} ambar={necesitan(ocultos().izq)} onClick={() => desplazar('izq')} />
      </Show>
      <div ref={tira} class="tabs-tira">
      <For each={ui.tabs}>
        {(t, k) => {
          const i = () => k();
          const activo = () => (ui.vista === 'card' || ui.vista === 'hilo' || ui.vista === 'board' || ui.vista === 'config') && ui.tabActivo === i();
          const tv = () => (t.tipo === 'tarjeta' ? tarjetaDe(t) : undefined);
          const esTablero = t.tipo === 'tablero';
          const esConfig = t.tipo === 'config';
          const hv = () => (t.tipo === 'hilo' ? hilos.porId(t.ref.id) : undefined);
          const titulo = () => (esConfig ? 'Configuración' : esTablero ? 'Tablero' : tv()?.titulo ?? (hv() ? nombreHilo(hv()!) : ''));
          const idVisible = () => (esTablero ? (datos.workspaces().find((w) => w.clave === t.ws)?.clave ?? t.ws) : hv() ? claveHilo(hv()!) : t.ref.id);
          const color = () => (esConfig ? 'var(--texto-meta)' : colorWs(t.ws));
          return (
            <div
              role="tab" aria-selected={activo() ? 'true' : 'false'} data-tab={t.ref.id} data-tab-tipo={t.tipo} title={esConfig ? 'Configuración' : `${idVisible()} · ${titulo()}`}
              onClick={() => estado.activarTab(i())}
              onDblClick={() => estado.fijarTab(i())} data-tab-fija={t.fija ? '' : undefined} data-tab-tablero={esTablero ? '' : undefined}
              onAuxClick={(e) => { if (e.button === 1) { e.preventDefault(); estado.cerrarTab(i()); } }}
              data-i={i()} style={{
                flex: `0 1 ${ANCHO_TAB}px`, 'min-width': `${MIN_TAB}px`, display: 'flex', 'align-items': 'center', gap: '8px', padding: '0 6px 0 12px', 'box-sizing': 'border-box',
                background: activo() ? 'var(--fondo-app)' : 'transparent', 'border-right': '1px solid var(--separador)', cursor: 'pointer', position: 'relative',
                color: activo() ? 'var(--texto)' : 'var(--texto-2)',
              }}
            >
              <span aria-hidden="true" style={{ position: 'absolute', left: '0', right: '0', top: '0', height: '2px', background: color(), opacity: activo() ? '1' : '.45' }} />
              <Show when={!esConfig} fallback={<Icono nombre="settings" tam={14} tinte=".62" />}>
              <Show when={!esTablero} fallback={<><Kanban size={14} aria-hidden="true" class="tabs-kanban" /><BadgeWs clave={idVisible()} color={color()} /></>}><Show when={hv()} fallback={<Glifo ag={tv()?.ag ?? 'none'} />}>{(h) => <span style={{ font: '11px var(--mono)', color: glifoHilo(h())[1], width: '10px', flex: 'none' }}>{glifoHilo(h())[0]}</span>}</Show></Show>
              <Show when={!esTablero}><span style={{ font: '600 11px var(--mono)', color: color(), flex: 'none' }}>{idVisible()}</span></Show>
              </Show>
              <span style={{ flex: '1', 'min-width': '0', overflow: 'hidden', 'text-overflow': 'ellipsis', 'white-space': 'nowrap', font: 'var(--t-2)', 'font-style': t.fija ? 'normal' : 'italic' }}>
                {titulo()}
              </span>
              <button
                type="button" class="h-x" aria-label={`Cerrar ${esConfig ? 'Configuración' : esTablero ? `Tablero ${idVisible()}` : idVisible()}`} onClick={(e) => { e.stopPropagation(); estado.cerrarTab(i()); }}
                style={{ flex: 'none', width: '24px', height: '24px', border: 'none', background: 'transparent', color: 'var(--texto-meta)', font: '13px/1 var(--sans)', cursor: 'pointer', 'border-radius': 'var(--r-fila)', padding: '0' }}
              >×</button>
            </div>
          );
        }}
      </For>
      </div>
      <Show when={ocultos().der.length > 0}>
        <Flecha lado="der" n={ocultos().der.length} ambar={necesitan(ocultos().der)} onClick={() => desplazar('der')} />
      </Show>
    </div>
  );
}

function Flecha(p: { lado: 'izq' | 'der'; n: number; ambar: boolean; onClick: () => void }) {
  return (
    <button
      type="button" onClick={p.onClick} disabled={p.n <= 0} title={p.n > 0 ? `${p.n} tab${p.n === 1 ? '' : 's'} oculto${p.n === 1 ? '' : 's'} a la ${p.lado === 'izq' ? 'izquierda' : 'derecha'}` : undefined}
      style={{
        width: `${ANCHO_FLECHA}px`, flex: 'none', border: 'none', background: 'transparent', color: p.n > 0 ? 'var(--texto-2)' : 'var(--texto-meta)',
        font: 'var(--m-meta)', cursor: p.n > 0 ? 'pointer' : 'default', display: 'flex', 'align-items': 'center', 'justify-content': 'center', gap: '4px',
        'border-right': p.lado === 'izq' ? '1px solid var(--separador)' : 'none', 'border-left': p.lado === 'der' ? '1px solid var(--separador)' : 'none',
      }}
    >
      <Show when={p.lado === 'izq'}>‹</Show>
      <span>{p.n > 0 ? p.n : ''}</span>
      <Show when={p.ambar && p.n > 0}><span aria-label="alguno te necesita" style={{ width: '6px', height: '6px', 'border-radius': '50%', background: 'var(--atencion)' }} /></Show>
      <Show when={p.lado === 'der'}>›</Show>
    </button>
  );
}
