// Paleta ⌘K (inventario §3.18): tarjetas, workspaces, repos y órdenes; ↑↓ ↵ implementados.
import { For, Show, createEffect, createMemo, createSignal } from 'solid-js';
import { api } from '../lib/api';
import { GLIFO, datos } from '../lib/datos';
import { estado } from '../lib/ui';
import { Icono } from '../componentes/comunes';
import { abrir, textoError, trabajar } from '../vistas/partes/acciones';

interface Item { grupo: string; icono: string; color: string; label: string; meta: string; tecla?: string; run: (mod: boolean) => void | Promise<void> }

export default function Paleta() {
  const { ui, setUi } = estado;
  const [sel, setSel] = createSignal(0);
  const [err, setErr] = createSignal('');
  const cerrar = () => setUi({ cmd: false, cmdQ: '' });

  const q = () => ui.cmdQ.trim();
  const esOrden = () => q().startsWith('›') || q().startsWith('>');
  const qq = () => (esOrden() ? q().slice(1).trim() : q()).toLowerCase();
  const coincide = (...c: (string | undefined)[]) => !qq() || c.some((x) => x?.toLowerCase().includes(qq()));

  const wsActivo = () => datos.workspaces().find((w) => w.clave === ui.ws) ?? datos.workspaces()[0];
  const actual = () => (ui.cur ? datos.tarjetas().find((t) => t.host === ui.cur!.host && t.tablero === ui.cur!.tablero && t.id === ui.cur!.id) : undefined);

  const items = createMemo<Item[]>(() => {
    const out: Item[] = [];
    const tarjetas = datos.tarjetas().filter((t) => coincide(t.id, t.titulo, t.repo));
    if (!esOrden()) {
      for (const t of tarjetas.slice(0, 6)) {
        out.push({
          grupo: 'Tarjetas', icono: GLIFO[t.ag][0], color: GLIFO[t.ag][1], label: t.titulo,
          meta: `${t.id} · ${datos.workspaces().find((w) => w.clave === t.ws)?.nombre ?? t.ws}${t.repo ? ` · ${t.repo}` : ''}`, tecla: '↵',
          run: (mod) => (mod ? estado.abrirTablero(t.ws) : abrir(t)),
        });
      }
      for (const w of datos.workspaces().filter((w) => coincide(w.nombre, w.clave))) {
        out.push({ grupo: 'Workspaces', icono: '▦', color: w.color, label: w.nombre, meta: 'workspace · tablero', run: () => { estado.abrirTablero(w.clave); cerrar(); } });
      }
      let n = 0;
      for (const w of datos.workspaces()) {
        for (const r of w.repos.filter((r) => coincide(r))) {
          if (n++ >= 4) break;
          out.push({ grupo: 'Repos', icono: '⎇', color: 'var(--texto-meta)', label: r, meta: `${w.nombre} · tablero del repo`, run: () => { estado.abrirTablero(w.clave, r); cerrar(); } });
        }
      }
    }
    // Órdenes: todas con › o consulta vacía; con consulta normal solo las 3 primeras si hay <3 tarjetas.
    const ordenes: Item[] = [];
    const w = wsActivo();
    if (datos.workspaces().length === 0) {
      // V3: sin workspaces la primera orden es crear uno; Nueva tarjeta no tendría dónde ir.
      ordenes.push({ grupo: 'Órdenes', icono: '›', color: 'var(--texto-meta)', label: 'Nuevo workspace', meta: 'en este host o uno vinculado', tecla: 'n',
        run: () => { setUi({ nuevoWorkspace: true, cmd: false, cmdQ: '' }); } });
    } else {
      ordenes.push({ grupo: 'Órdenes', icono: '›', color: 'var(--texto-meta)', label: 'Nueva tarjeta', meta: w ? `en ${w.nombre}` : '', tecla: 'n',
        run: () => { setUi({ nuevaTarjeta: { repo: null }, cmd: false, cmdQ: '' }); } });
    }
    if (w) {
      ordenes.push({ grupo: 'Órdenes', icono: '›', color: 'var(--texto-meta)', label: `Añadir repo a ${w.nombre}`, meta: 'URL o carpeta local',
        run: () => { setUi({ anadirRepo: { papel: 'trabajo', desdeTarjeta: false }, cmd: false, cmdQ: '' }); } });
    }
    // Configuración (P8): la vista y sus secciones más buscadas.
    const confs: Item[] = [];
    const conf = (label: string, meta: string, pestana: 'host' | 'workspace' | 'integraciones' | 'cuenta', seccion = '') =>
      confs.push({ grupo: 'Órdenes', icono: '⚙', color: 'var(--texto-meta)', label, meta, tecla: pestana === 'workspace' && !seccion ? '⌘,' : undefined,
        run: () => { estado.abrirConfig(pestana, seccion, w?.clave); cerrar(); } });
    if (w) {
      conf(`Configuración de ${w.nombre}`, 'workspace', 'workspace');
      conf('Plantilla de rama', `${w.nombre} · ramas y git`, 'workspace', 'ramas');
      conf('Carpeta de contexto', `${w.nombre} · configuración`, 'workspace', 'contexto');
      conf('Reglas de permiso', `${w.nombre} · lo que nunca se hace sin preguntar`, 'workspace', 'permisos');
    }
    conf('Configuración del host', 'daemon, red y peers', 'host');
    conf('Integraciones', 'pm, kip, GitHub…', 'integraciones');
    ordenes.push({ grupo: 'Órdenes', icono: '›', color: 'var(--texto-meta)', label: 'Ir a Inicio', meta: 'todos los workspaces',
      run: () => { estado.abrirMesa(); cerrar(); } });
    const c = actual();
    if (c) {
      ordenes.push({ grupo: 'Órdenes', icono: '›', color: 'var(--texto-meta)', label: `Trabajar en ${c.id}`, meta: 'abre worktree y agente', tecla: 't',
        run: async () => { await trabajar(c); cerrar(); } });
      ordenes.push({ grupo: 'Órdenes', icono: '›', color: 'var(--texto-meta)', label: `Mover ${c.id} a…`, meta: 'elige columna', tecla: 'm',
        run: () => { abrir(c); setUi('moverAbierto', true); cerrar(); } });
    }
    for (const h of datos.foto.resumen.filter((h) => h.estado !== 'despierto')) {
      ordenes.push({ grupo: 'Órdenes', icono: '›', color: 'var(--texto-meta)', label: `Despertar host ${h.host}`, meta: h.distro ?? '',
        run: async () => { await api.despertar(h.host); cerrar(); } });
    }
    ordenes.push(...confs);
    const filtradas = ordenes.filter((o) => coincide(o.label, o.meta));
    if (esOrden() || !q()) out.push(...filtradas);
    else if (tarjetas.length < 3) out.push(...filtradas.slice(0, 3));
    return out;
  });

  createEffect(() => { ui.cmdQ; setSel(0); setErr(''); });
  createEffect(() => { sel(); queueMicrotask(() => document.querySelector('[data-paleta-sel="1"]')?.scrollIntoView({ block: 'nearest' })); });

  const ejecutar = async (it: Item | undefined, mod = false) => {
    if (!it) return;
    try {
      await it.run(mod);
      if (it.grupo === 'Tarjetas') cerrar();
    } catch (e) { setErr(textoError(e)); }
  };
  const teclas = (e: KeyboardEvent) => {
    const n = items().length;
    if (e.key === 'ArrowDown') { e.preventDefault(); setSel((sel() + 1) % Math.max(n, 1)); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); setSel((sel() - 1 + n) % Math.max(n, 1)); }
    else if (e.key === 'Enter') { e.preventDefault(); ejecutar(items()[sel()], e.metaKey || e.ctrlKey); }
  };
  const grupos = createMemo(() => {
    const m = new Map<string, { it: Item; i: number }[]>();
    items().forEach((it, i) => { if (!m.has(it.grupo)) m.set(it.grupo, []); m.get(it.grupo)!.push({ it, i }); });
    return [...m.entries()];
  });

  return (
    <div onClick={cerrar} style={{ position: 'absolute', inset: '0', background: 'rgba(0,0,0,.35)', 'z-index': '30', display: 'flex', 'justify-content': 'center', 'padding-top': '140px' }}>
      <div onClick={(e) => e.stopPropagation()} style={{
        width: '640px', height: 'fit-content', 'max-height': '560px', background: 'var(--fondo-panel)', border: '1px solid var(--fondo-hover)', 'border-radius': '14px',
        'box-shadow': '0 24px 80px rgba(0,0,0,.6)', display: 'flex', 'flex-direction': 'column', overflow: 'hidden',
      }}>
        <div style={{ height: '52px', flex: 'none', padding: '0 18px', display: 'flex', 'align-items': 'center', gap: '12px', 'border-bottom': '1px solid var(--fondo-control)' }}>
          <Icono nombre="search" tam={16} tinte=".7" />
          <input ref={(el) => queueMicrotask(() => el.focus())} value={ui.cmdQ} onInput={(e) => setUi('cmdQ', e.currentTarget.value)} onKeyDown={teclas}
            placeholder="Tarjeta, workspace, repo o acción… (› para órdenes)"
            style={{ flex: '1', background: 'none', border: 'none', outline: 'none', color: 'var(--texto)', font: '15px var(--sans)' }} />
          <span style={{ font: '11px var(--mono)', color: 'var(--texto-meta)' }}>esc</span>
        </div>
        <div style={{ flex: '1', 'min-height': '0', overflow: 'auto', padding: '8px' }}>
          <For each={grupos()}>{([g, xs]) => (
            <>
              <div style={{ padding: '8px 10px 4px', 'font-size': '11px', 'font-weight': '600', 'text-transform': 'uppercase', 'letter-spacing': '.02em', color: 'var(--texto-meta)' }}>{g}</div>
              <For each={xs}>{({ it, i }) => (
                <div class={sel() === i ? '' : 'h-fila'} data-paleta-sel={sel() === i ? '1' : '0'} onClick={() => ejecutar(it)} onMouseMove={() => setSel(i)} style={{
                  display: 'flex', 'align-items': 'center', gap: '12px', height: '36px', padding: '0 10px', 'border-radius': '8px', cursor: 'pointer',
                  'font-size': '13px', background: sel() === i ? 'var(--fondo-hover)' : 'transparent',
                }}>
                  <span style={{ width: '18px', font: '12px var(--mono)', color: it.color }}>{it.icono}</span>
                  <span style={{ flex: '1', color: 'var(--texto)', overflow: 'hidden', 'text-overflow': 'ellipsis', 'white-space': 'nowrap' }}>{it.label}</span>
                  <span style={{ 'font-size': '12px', color: 'var(--texto-meta)' }}>{it.meta}</span>
                  <span style={{ font: '11px var(--mono)', color: 'var(--texto-meta)', 'min-width': '28px', 'text-align': 'right' }}>{it.tecla ?? ''}</span>
                </div>
              )}</For>
            </>
          )}</For>
          <Show when={items().length === 0}>
            <div style={{ padding: '24px 10px', 'text-align': 'center', color: 'var(--texto-meta)', 'font-size': '13px' }}>Nada coincide con "{q()}". Prueba › para ver las órdenes.</div>
          </Show>
        </div>
        <Show when={err()}><div style={{ padding: '6px 18px', 'font-size': '11px', color: 'var(--error)' }}>{err()}</div></Show>
        <div style={{ height: '32px', flex: 'none', padding: '0 18px', display: 'flex', 'align-items': 'center', gap: '14px', 'border-top': '1px solid var(--fondo-control)', font: '11px var(--mono)', color: 'var(--texto-meta)' }}>
          <span>↑↓ moverse</span><span>↵ abrir</span><span>⌘↵ abrir en tablero</span><span>› órdenes</span>
        </div>
      </div>
    </div>
  );
}
