// Riel de workspaces (inventario §3.2): Inicio, un icono por workspace, Terminal general, Configuración y
// «+». Cada ítem es un botón con nombre accesible (S06); las insignias dicen qué cuentan.
// Terminal general minimizada (T02 opción C): una línea al borde del icono `>_` (gris con pestañas vivas,
// ámbar si alguna pide algo o terminó, larga con la ventana abierta) y, al pasar el ratón, una vista previa
// con cada pestaña; clic en una abre la ventana en esa pestaña.
import { For, Show, createSignal, onCleanup } from 'solid-js';
import { Portal } from 'solid-js/web';
import { estado } from '../lib/ui';
import { paneles } from '../lib/paneles';
import { datos } from '../lib/datos';
import { alcance, claveTerminal, glifoTerminal, primerPlano, terminales } from '../lib/terminales';
import { Icono } from './comunes';
import NuevoWorkspace from '../hojas/NuevoWorkspace';

function Insignia(p: { n: number; que: string }) {
  return (
    <Show when={p.n > 0}>
      <span class="rl-insignia" role="img" aria-label={`${p.n} ${p.que}`}>{p.n}</span>
    </Show>
  );
}

export default function Riel() {
  const { ui } = estado;
  const necesitanTxt = (n: number) => (n === 1 ? 'te necesita' : 'te necesitan');

  // ---- Terminal general ----
  const vista = (host: string, terminal?: string) => (terminal ? terminales.lista().find((t) => t.clave === claveTerminal(host, terminal)) : undefined);
  const abierta = () => ui.terminal !== 'cerrada';
  const piden = () => ui.dockTabs.filter((t) => {
    if (!t.terminal) return false;
    const a = terminales.atencionDe(t.host, t.terminal);
    return a === 'necesita' || (!abierta() && a === 'listo');
  }).length;
  const tituloTerminal = () => {
    const n = ui.dockTabs.length;
    const base = `Terminal general · ⌃\``;
    if (!n) return base;
    return `${base} · ${n} ${n === 1 ? 'pestaña' : 'pestañas'}${piden() ? ` · ${piden()} ${piden() === 1 ? 'pide' : 'piden'} algo` : ''}`;
  };

  const [previa, setPrevia] = createSignal<{ left: number; bottom: number } | null>(null);
  let boton!: HTMLButtonElement;
  let temporizador: number | undefined;
  const mostrar = () => {
    window.clearTimeout(temporizador);
    if (abierta() || !ui.dockTabs.length) return;
    const r = boton.getBoundingClientRect();
    setPrevia({ left: r.right + 8, bottom: Math.max(8, window.innerHeight - r.bottom) });
  };
  const ocultar = () => { window.clearTimeout(temporizador); temporizador = window.setTimeout(() => setPrevia(null), 160); };
  onCleanup(() => window.clearTimeout(temporizador));
  const abrirEn = (id: string) => { setPrevia(null); estado.abrirTerminalEn(id); };
  const alternar = () => { setPrevia(null); estado.alternarTerminal(); };

  return (
    <nav aria-label="Riel" style={{
      width: 'var(--ancho-riel)', flex: 'none', display: 'flex', 'flex-direction': 'column', 'align-items': 'center', gap: 'var(--e-8)',
      padding: 'var(--e-12) 0', 'box-sizing': 'border-box', background: 'var(--fondo-riel)', 'border-right': '1px solid var(--separador)', 'overflow-y': 'auto',
    }}>
      <button type="button" class="rl-item" title="Inicio · todos los workspaces" aria-label="Inicio" aria-current={ui.vista === 'mesa' ? 'page' : undefined}
        onClick={() => estado.abrirMesa()}>
        <span class="rl-indicador" classList={{ 'rl-indicador--on': ui.vista === 'mesa' }} />
        <span class="rl-caja rl-caja--control" classList={{ 'rl-caja--on': ui.vista === 'mesa' }} style={{ 'border-radius': 'var(--r-riel-activo)' }}>
          <Icono nombre="layout-grid" tam={17} tinte=".8" />
        </span>
        <Insignia n={datos.necesitan()} que={necesitanTxt(datos.necesitan())} />
      </button>
      <div style={{ width: '24px', height: '1px', background: 'var(--fondo-control)', margin: 'var(--e-2) 0', flex: 'none' }} />
      <For each={datos.workspaces()}>
        {(w) => {
          const activo = () => ui.ws === w.clave && ui.vista !== 'mesa' && ui.vista !== 'permisos' && ui.vista !== 'config';
          return (
            <button type="button" class="rl-item" title={`${w.nombre} · doble clic: mostrar u ocultar la lateral`} aria-label={`Tablero de ${w.nombre}`} aria-current={activo() ? 'page' : undefined}
              onClick={() => estado.abrirTablero(w.clave)} onDblClick={() => paneles.alternarLateral()}>
              <span class="rl-indicador" classList={{ 'rl-indicador--on': activo() }} />
              <span class="rl-caja" style={{
                'border-radius': activo() ? 'var(--r-riel-activo)' : 'var(--r-riel)',
                background: activo() ? `${w.color}2e` : 'var(--fondo-control)', border: `1px solid ${activo() ? `${w.color}66` : 'transparent'}`,
                font: '600 12px var(--mono)', color: w.color, 'box-sizing': 'border-box',
              }}>{w.clave}</span>
              <Insignia n={datos.necesitan(w.clave)} que={necesitanTxt(datos.necesitan(w.clave))} />
            </button>
          );
        }}
      </For>
      <span style={{ flex: '1' }} />
      <button type="button" ref={boton} class="rl-item" data-riel-terminal title={previa() ? undefined : tituloTerminal()}
        aria-label={tituloTerminal()} aria-pressed={abierta()} aria-keyshortcuts="Control+`"
        onClick={alternar} onMouseEnter={mostrar} onMouseLeave={ocultar}>
        <Show when={abierta() || ui.dockTabs.length > 0}>
          <span class="rl-linea" data-riel-linea={piden() ? 'atencion' : abierta() ? 'abierta' : 'pestanas'}
            classList={{ 'rl-linea--abierta': abierta(), 'rl-linea--atencion': piden() > 0 }} />
        </Show>
        <span class="rl-caja" classList={{ 'rl-caja--on': abierta() }}>
          <Icono nombre="terminal" tam={17} tinte=".62" />
        </span>
      </button>
      <Show when={previa()}>
        <Portal>
          <div class="rl-previa" data-riel-previa role="group" aria-label="Pestañas de la Terminal general"
            style={{ left: `${previa()!.left}px`, bottom: `${previa()!.bottom}px` }}
            onMouseEnter={() => window.clearTimeout(temporizador)} onMouseLeave={ocultar}>
            <div class="rl-previa__cabecera">Terminal general · {ui.dockTabs.length}<kbd>⌃`</kbd></div>
            <For each={ui.dockTabs}>{(t) => {
              const v = () => vista(t.host, t.terminal);
              const gl = () => glifoTerminal(v() ?? { viva: true, estado: undefined });
              const a = () => (t.terminal ? terminales.atencionDe(t.host, t.terminal) : '');
              const donde = () => { const x = v(); const al = x ? alcance(x) : '~'; return al === '~' ? '~' : `${al} ›`; };
              const que = () => {
                const x = v();
                if (!x) return 'sin sensor';
                if (a() === 'necesita' || a() === 'listo') return x.motivo || gl().titulo;
                return primerPlano(x) || gl().titulo;
              };
              return (
                <button type="button" class="rl-previa__item" classList={{ 'rl-previa__item--atencion': a() === 'necesita' }}
                  data-previa-pestana={t.id} onClick={() => abrirEn(t.id)} aria-label={`Abrir ${t.etiqueta} en la Terminal general: ${que()}`}>
                  <span class="rl-previa__nombre">
                    <span style={{ color: gl().color }} aria-hidden="true">{gl().g}</span>
                    <span style={{ color: 'var(--texto-meta)' }}>{donde()}</span>
                    {t.etiqueta}
                  </span>
                  <span class="rl-previa__estado">{que()}</span>
                </button>
              );
            }}</For>
          </div>
        </Portal>
      </Show>
      <button type="button" class="rl-item" title="Configuración · ⌘," aria-label="Configuración" aria-current={ui.vista === 'config' ? 'page' : undefined}
        data-riel-config onClick={() => estado.abrirConfig()}>
        <span class="rl-indicador" classList={{ 'rl-indicador--on': ui.vista === 'config' }} />
        <span class="rl-caja" classList={{ 'rl-caja--on': ui.vista === 'config' }}>
          <Icono nombre="settings" tam={17} tinte=".62" />
        </span>
      </button>
      <button type="button" class="rl-nuevo" title="Nuevo workspace" aria-label="Nuevo workspace" onClick={() => estado.setUi('nuevoWorkspace', true)}>
        <Icono nombre="plus" tam={16} tinte=".62" />
      </button>
      <Show when={ui.nuevoWorkspace}>
        <Portal><NuevoWorkspace /></Portal>
      </Show>
    </nav>
  );
}
