// Barra superior de 44 px (R02 · H01 · H02 · H16 · H30): wordmark → Inicio y, a su lado, el contexto de la
// vista (sin rama ni «N tarjetas») · buscador centrado que abre la Paleta (⌘K) · Bandeja con insignia y
// los dos conmutadores de panel, que dibujan su panel y se rellenan cuando está abierto. Sin escudo de
// permisos: la Bandeja es la única lista de «te necesita» y la entrada a «Decidir» y a la vista Permisos.
import { For, Show } from 'solid-js';
import { estado } from '../lib/ui';
import { paneles } from '../lib/paneles';
import { alertas, type Alerta } from '../lib/alertas';
import { hace } from '../lib/datos';
import { Icono } from './comunes';
import { Boton } from './base';

/** Icono de panel (R02): marco con el panel del lado que controla, relleno si está abierto. */
function IconoPanel(p: { lado: 'izq' | 'der'; abierto: boolean }) {
  const x = () => (p.lado === 'izq' ? 3 : 15);
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
      <rect x="3" y="3" width="18" height="18" rx="2" />
      <path d={p.lado === 'izq' ? 'M9 3v18' : 'M15 3v18'} />
      <Show when={p.abierto}><rect x={x()} y="3" width="6" height="18" rx="1" fill="currentColor" stroke="none" opacity=".6" /></Show>
    </svg>
  );
}

function BotonPanel(p: { nombre: 'lateral' | 'inspector'; abierto: boolean; atajo?: string; onClick: () => void }) {
  const texto = () => `${p.abierto ? 'Ocultar' : 'Mostrar'} ${p.nombre}`;
  return (
    <button type="button" class="m-icono" data-panel={p.nombre} aria-pressed={p.abierto ? 'true' : 'false'} aria-label={texto()}
      title={p.atajo ? `${texto()} · ${p.atajo}` : texto()} onClick={p.onClick}>
      <IconoPanel lado={p.nombre === 'lateral' ? 'izq' : 'der'} abierto={p.abierto} />
    </button>
  );
}

export default function Barra() {
  const { ui, setUi } = estado;
  // Bandeja (P9): ámbar si algo te necesita (no se apaga hasta resolverse); si no, azul con las novedades.
  const necesitan = () => alertas.interrumpen().length;
  const novedades = () => alertas.novedades().length;

  return (
    <div data-barra class="m-barra">
      <div class="m-barra__izq">
        <button type="button" class="m-barra__marca" title="Ir a Inicio" onClick={() => estado.abrirMesa()}>amnesia</button>
      </div>
      <button type="button" class="m-barra__buscar" data-barra-buscar title="Buscar o ejecutar · ⌘K" aria-label="Buscar o ejecutar"
        onClick={() => setUi({ cmd: true, cmdQ: '' })}>
        <Icono nombre="search" tam={14} tinte=".7" />
        <span>Tarjeta, repo o acción…</span>
        <kbd>⌘K</kbd>
      </button>
      <div class="m-barra__der">
        <div style={{ position: 'relative' }}>
          <button type="button" class="m-icono" title="Bandeja · b o ⌘⇧B" aria-label="Bandeja" aria-expanded={ui.pop ? 'true' : 'false'}
            onClick={() => setUi({ pop: !ui.pop, popDetalle: false })}>
            <Icono nombre="inbox" tam={16} tinte=".85" />
            <Show when={necesitan() || novedades()}>
              <span class="m-insignia" data-insignia-bandeja={necesitan() ? 'atencion' : 'primario'}>{necesitan() || novedades()}</span>
            </Show>
          </button>
          <Show when={ui.pop}><PopoverBandeja /></Show>
        </div>
        <BotonPanel nombre="lateral" abierto={paneles.lateral()} atajo="\" onClick={paneles.alternarLateral} />
        <BotonPanel nombre="inspector" abierto={paneles.inspector()} onClick={paneles.alternarInspector} />
      </div>
    </div>
  );
}

// Popover de Bandeja (P9 · R16 opción 1): las secciones aparecen solo cuando tienen algo; sin nada, un
// solo «Todo al día». «Marcar visto» deshabilitado sin novedades. Solo lo tuyo; lo silencioso no llega.
function FilaAlerta(p: { a: Alerta }) {
  const ambar = () => p.a.nivel === 'interrumpe';
  return (
    <div class="b-fila" role="button" tabIndex={0} data-alerta={p.a.tipo} data-alerta-id={p.a.id} style={{ gap: 'var(--e-8)', height: 'auto', padding: 'var(--e-6)' }}
      onClick={() => p.a.accion.run()} onKeyDown={(e) => { if (e.key === 'Enter' && e.target === e.currentTarget) p.a.accion.run(); }}>
      <span style={{ color: ambar() ? 'var(--atencion)' : 'var(--primario)', font: 'var(--m-meta)', 'align-self': 'flex-start', 'padding-top': 'var(--e-2)' }} aria-hidden="true">●</span>
      <span style={{ flex: '1', 'min-width': '0', display: 'flex', 'flex-direction': 'column', gap: 'var(--e-2)' }}>
        <span class="b-fila__titulo" style={{ color: 'var(--texto)' }}>{p.a.titulo}</span>
        <span style={{ font: 'var(--t-2)', color: ambar() ? 'var(--atencion-texto)' : 'var(--texto-meta)' }}>{p.a.texto}{p.a.desde ? ` · ${hace(p.a.desde)}` : ''}</span>
      </span>
      <Boton pequeno variante={ambar() ? 'secundaria' : 'plana'} data-accion-alerta onClick={(e: MouseEvent) => { e.stopPropagation(); p.a.accion.run(); }}>{p.a.accion.texto}</Boton>
    </div>
  );
}

function PopoverBandeja() {
  const { setUi } = estado;
  const necesitan = () => alertas.interrumpen();
  const novedades = () => alertas.novedades();
  const vacia = () => !necesitan().length && !novedades().length;
  const irPermisos = () => { setUi('pop', false); estado.abrirPermisos(); };
  return (
    <div role="dialog" aria-label="Bandeja" data-bandeja class="m-bandeja">
      <div class="m-bandeja__cabecera">
        <span class="m-bandeja__titulo">Bandeja</span>
        <span style={{ flex: '1' }} />
        <Boton variante="plana" pequeno data-marcar-visto noDisponible={novedades().length ? '' : 'Sin novedades que marcar'} onClick={() => alertas.marcarTodoVisto()}>Marcar visto</Boton>
      </div>
      <Show when={!vacia()} fallback={
        <div class="m-bandeja__vacio" data-bandeja-vacia>
          <span class="m-bandeja__vacio-titulo"><span aria-hidden="true">✓</span>Todo al día</span>
          <span class="m-bandeja__vacio-texto">Nadie espera una decisión ni hay novedades.</span>
        </div>
      }>
        <div class="m-bandeja__cuerpo">
          <Show when={necesitan().length}>
            <section data-bandeja-seccion="necesitan">
              <div class="t-meta m-bandeja__seccion" style={{ color: 'var(--atencion-texto)' }}>Te necesitan · {necesitan().length}</div>
              <For each={necesitan()}>{(a) => <FilaAlerta a={a} />}</For>
            </section>
          </Show>
          <Show when={novedades().length}>
            <section data-bandeja-seccion="novedades">
              <div class="t-meta m-bandeja__seccion" style={{ color: 'var(--primario-texto)' }}>Novedades · {novedades().length}</div>
              <For each={novedades()}>{(a) => <FilaAlerta a={a} />}</For>
            </section>
          </Show>
        </div>
      </Show>
      <div class="m-bandeja__pie">
        <span>clic abrir</span><span>esc cerrar</span><span>b</span>
        <span style={{ flex: '1' }} />
        <Boton variante="plana" pequeno data-ir-permisos title="Permisos pendientes y reglas «siempre»" onClick={irPermisos}>Permisos y reglas</Boton>
      </div>
    </div>
  );
}
