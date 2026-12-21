// Terminal general (P5 · T02): ventana dentro de la app con las shells y agentes sueltos como pestañas, con
// prefijo de alcance («~ zsh 1», «acme › claude») y, en «Todas ▾ N» (si hay más de una terminal viva), el
// gestor de toda terminal viva de la ventana. Es aparte del tablero y de los hilos: solo muestra lo que se
// abrió desde ella. «+» abre la shell predeterminada en el workspace activo (como Windows Terminal); «▾»
// elige qué (shell, claude u opencode sueltos, con su propia config) y dónde. Botones: minimizar, maximizar, acoplar abajo y cerrar (= minimizar: nunca mata
// terminales; matar es la «×» de la pestaña). Minimizada vive en el icono `>_` del Riel.
import { For, Show, createEffect, createSignal, on } from 'solid-js';
import { AppWindow, Maximize2, Minimize2, Minus, PanelBottom, X } from 'lucide-solid';
import { api } from '../lib/api';
import { datos } from '../lib/datos';
import { alcance, claveTerminal, glifoTerminal, primerPlano, terminales } from '../lib/terminales';
import { cerrarTerminal } from '../lib/cierre';
import { DOCK_ALTO, DOCK_MIN, estado, type DisposicionTerminal } from '../lib/ui';
import Ventana from './Ventana';
import Boton from './base/Boton';
import Xterm from './Xterm';
import MandarA from './MandarA';
import MenuNuevaTerminal, { type TerminalAbierta } from './MenuNuevaTerminal';
import TodasTerminales from './TodasTerminales';
import { Icono } from './comunes';

/** Iconos de los botones de la ventana (Lucide, el mismo trazo que el resto). */
const ICONO = { size: 14, color: 'currentColor', 'stroke-width': 2 } as const;
import { Pestana } from '../vistas/tarjeta/comun';

const base = (ruta: string) => ruta.split('/').pop() || ruta;

export default function TerminalGeneral() {
  const { ui, setUi } = estado;
  const [err, setErr] = createSignal('');
  const host = () => datos.hostPropio();
  const despiertos = () => datos.foto.hosts.filter((h) => h.estado === 'despierto')
    .sort((a, b) => Number(b.propio) - Number(a.propio) || a.host.localeCompare(b.host));
  const activaId = () => (ui.dockTabs.some((t) => t.id === ui.dockActiva) ? ui.dockActiva : (ui.dockTabs[0]?.id ?? ''));
  const activa = () => ui.dockTabs.find((t) => t.id === activaId());
  const clave = (h: string, terminal: string) => `${h}/${terminal}`;

  const numero = (pre: string) => Math.max(0, ...ui.dockTabs.filter((t) => t.etiqueta.split(' ')[0] === pre)
    .map((t) => parseInt(t.etiqueta.split(' ')[1] ?? '', 10) || 0)) + 1;
  const agregar = (h: string, terminal: string, nombre: string) => {
    const id = clave(h, terminal);
    if (!ui.dockTabs.some((t) => t.id === id)) setUi('dockTabs', (ts) => [...ts, { id, etiqueta: `${nombre} ${numero(nombre)}`, host: h, terminal }]);
    return id;
  };

  // Tras recargar la página, las sesiones aisladas siguen vivas en los daemons: se recuperan como pestañas.
  createEffect(on(() => despiertos().map((h) => h.host).join(','), async (lista) => {
    for (const h of lista ? lista.split(',') : []) {
      try {
        // Solo las suyas: shells (sh-) y el asistente (as-). Las sesiones de hilos (ses-) viven en su hilo.
        const vivas = (await api.terminales(h)).filter((t) => !t.tarjeta && (t.id.startsWith('sh-') || t.id.startsWith('as-')));
        for (const t of vivas) {
          if (ui.dockTabs.some((x) => x.id === clave(h, t.id))) continue;
          agregar(h, t.id, t.id.startsWith('sh-') ? base(t.cmd?.[0] ?? 'shell') : 'claude');
        }
      } catch { /* host sin respuesta: sin pestañas */ }
    }
    if (!ui.dockActiva && ui.dockTabs.length) setUi('dockActiva', ui.dockTabs[0].id);
  }));

  const msg = (e: unknown) => (e instanceof Error ? e.message : String(e));
  const abierta = (t: TerminalAbierta) => setUi('dockActiva', agregar(t.host, t.terminal, t.nombre));

  // «+»: la shell predeterminada donde «+ ▾» pone el ✓ por defecto: el workspace activo (en su host) o «~».
  async function nueva() {
    setErr('');
    const w = datos.workspaces().find((x) => x.clave === ui.ws && x.raiz && despiertos().some((h) => h.host === x.host));
    const h = w?.host ?? host();
    try {
      const t = await api.abrirShell(h, w?.raiz);
      abierta({ host: h, terminal: t.id, nombre: base(t.cmd?.[0] ?? 'shell') });
    } catch (e) { setErr(msg(e)); }
  }
  function cerrar(id: string) {
    setErr('');
    const tab = ui.dockTabs.find((t) => t.id === id);
    if (!tab) return;
    if (!tab.terminal) { setUi('dockTabs', ui.dockTabs.filter((t) => t.id !== id)); return; }
    cerrarTerminal({ host: tab.host, id: tab.terminal, nombre: `${prefijo(tab.host, tab.terminal)} ${tab.etiqueta}` }).catch((e) => setErr(msg(e)));
  }
  const vistaDe = (h: string, terminal?: string) => (terminal ? terminales.lista().find((t) => t.clave === claveTerminal(h, terminal)) : undefined);
  const prefijo = (h: string, terminal?: string) => { const v = vistaDe(h, terminal); return v ? alcance(v) : '~'; };
  const [anclaMenu, setAnclaMenu] = createSignal<HTMLElement>();
  const [anclaTodas, setAnclaTodas] = createSignal<HTMLElement>();

  // Acoplada: alto arrastrable desde el borde de arriba; doble clic vuelve al por defecto.
  const maximo = () => Math.max(DOCK_MIN, window.innerHeight - 120);
  const limitar = (n: number) => Math.round(Math.min(maximo(), Math.max(DOCK_MIN, n)));
  const guardarAlto = (n: number) => { try { localStorage.setItem('amnesia.dockAlto', String(n)); } catch { /* sin almacenamiento */ } };
  const ponerAlto = (n: number, fin: boolean) => { setUi('dockAlto', limitar(n)); if (fin) guardarAlto(ui.dockAlto); };
  const restablecer = () => { setUi('dockAlto', DOCK_ALTO); guardarAlto(DOCK_ALTO); };

  const modo = (): DisposicionTerminal => (ui.terminal === 'cerrada' ? ui.terminalUltima : ui.terminal);
  const minimizar = () => estado.ponerTerminal('cerrada');
  const alternarMax = () => estado.ponerTerminal(modo() === 'maximizada' ? 'abierta' : 'maximizada');
  const alternarAcople = () => estado.ponerTerminal(modo() === 'acoplada' ? 'abierta' : 'acoplada');
  const hayTodas = () => terminales.lista().length > 1;

  const barra = (
    <>
      <span class="tg-titulo"><span class="tg-titulo__glifo" aria-hidden="true">&gt;_</span>Terminal general</span>
      <span class="tg-pestanas" data-no-arrastre>
        <For each={ui.dockTabs}>{(t) => {
          const v = () => vistaDe(t.host, t.terminal);
          const gl = () => glifoTerminal(v() ?? { viva: true, estado: undefined });
          const fg = () => primerPlano(v());
          return (
            <Pestana activa={t.id === activaId()} onClick={() => setUi('dockActiva', t.id)} cerrar={() => cerrar(t.id)}
              atencion={t.terminal ? terminales.atencionDe(t.host, t.terminal) : ''} titulo={gl().titulo} nombre={t.etiqueta}
              acciones={t.terminal ? <MandarA host={t.host} terminal={t.terminal} variante="icono" /> : undefined}>
              <span data-alcance style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>{prefijo(t.host, t.terminal) === '~' ? '~' : `${prefijo(t.host, t.terminal)} ›`}</span>
              <span data-glifo style={{ font: 'var(--m-meta)', color: gl().color, width: '10px', 'text-align': 'center' }}>{gl().g}</span>
              <span>{t.etiqueta}</span>
              <Show when={fg() && !t.etiqueta.startsWith(fg())}>
                <span data-primer-plano style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)', 'max-width': '140px', overflow: 'hidden', 'text-overflow': 'ellipsis' }}>{fg()}</span>
              </Show>
            </Pestana>
          );
        }}</For>
      </span>
      <span class="tg-nueva">
        <button type="button" class="tg-boton-texto" onMouseDown={(e) => e.preventDefault()} onClick={() => void nueva()}
          title="Nueva terminal en el workspace activo" aria-label="Nueva terminal en el workspace activo">+</button>
        <button type="button" class="tg-boton-icono" classList={{ 'tg-boton-icono--on': !!anclaMenu() }} data-mas-menu
          onClick={(e) => setAnclaMenu(anclaMenu() ? undefined : e.currentTarget)}
          title="Nueva terminal · qué y dónde" aria-label="Nueva terminal: qué y dónde" aria-haspopup="menu">
          <Icono nombre="chevron-down" tam={13} tinte=".75" />
        </button>
      </span>
      <Show when={anclaMenu()}>
        <MenuNuevaTerminal ancla={anclaMenu()!} onCerrar={() => setAnclaMenu(undefined)} onAbierta={abierta} onError={setErr} />
      </Show>
      <Show when={err()}><span class="tg-error" role="alert">{err()}</span></Show>
      <span class="tg-hueco" />
      <Show when={hayTodas()}>
        <button type="button" class="tg-todas" classList={{ 'tg-todas--on': !!anclaTodas() }} data-todas
          onClick={(e) => setAnclaTodas(anclaTodas() ? undefined : e.currentTarget)}
          title="Todas las terminales vivas de la ventana" aria-haspopup="menu"
          aria-label={`Todas las terminales vivas: ${terminales.lista().length}`}>
          Todas <span class="tg-todas__n" classList={{ 'tg-todas__n--atencion': terminales.necesitan().length > 0 }}>{terminales.lista().length}</span>
          <Icono nombre="chevron-down" tam={12} tinte=".62" />
        </button>
      </Show>
      <Show when={anclaTodas() && hayTodas()}>
        <TodasTerminales ancla={anclaTodas()!} onCerrar={() => setAnclaTodas(undefined)} onError={setErr} />
      </Show>
      <span class="tg-controles">
        <Boton variante="icono" pequeno data-terminal-minimizar onClick={minimizar} title="Minimizar al Riel · ⌃`" aria-label="Minimizar la Terminal general">
          <Minus {...ICONO} />
        </Boton>
        <Show when={modo() !== 'acoplada'}>
          <Boton variante="icono" pequeno data-terminal-maximizar onClick={alternarMax}
            title={modo() === 'maximizada' ? 'Restaurar' : 'Maximizar'} aria-label={modo() === 'maximizada' ? 'Restaurar la Terminal general' : 'Maximizar la Terminal general'}>
            <Show when={modo() === 'maximizada'} fallback={<Maximize2 {...ICONO} />}><Minimize2 {...ICONO} /></Show>
          </Boton>
        </Show>
        <Boton variante="icono" pequeno data-terminal-acoplar onClick={alternarAcople}
          title={modo() === 'acoplada' ? 'Hacer flotante' : 'Acoplar abajo'} aria-label={modo() === 'acoplada' ? 'Hacer flotante la Terminal general' : 'Acoplar abajo la Terminal general'}>
          <Show when={modo() === 'acoplada'} fallback={<PanelBottom {...ICONO} />}><AppWindow {...ICONO} /></Show>
        </Boton>
        <Boton variante="icono" pequeno data-terminal-cerrar onClick={minimizar}
          title="Cerrar (las terminales siguen vivas; se cierran con la × de su pestaña)" aria-label="Cerrar la Terminal general sin matar sus terminales">
          <X {...ICONO} />
        </Boton>
      </span>
    </>
  );

  return (
    <Ventana modo={modo()} caja={ui.terminalCaja} onCaja={(c, fin) => estado.moverVentana(c, fin)}
      alto={limitar(ui.dockAlto)} onAlto={ponerAlto} onAltoDefecto={restablecer}
      onDobleClicBarra={() => { if (modo() !== 'acoplada') alternarMax(); }}
      etiqueta="Terminal general" barra={barra}>
      <Show when={activa()?.terminal} fallback={
        <div class="tg-vacio">Abre una terminal con +</div>
      }>
        <Xterm host={activa()!.host} id={activa()!.terminal!} fondo="var(--fondo-dock)" pad="10px 18px 14px" />
      </Show>
    </Ventana>
  );
}
