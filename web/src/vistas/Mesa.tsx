// Vista Inicio (inventario §3.15): portada, Atención (5 columnas) y Lista (filas densas).
import { For, Show, createMemo, createSignal } from 'solid-js';
import { GLIFO, ORDEN_ATENCION, datos, hace, type Grupo, type TarjetaVista } from '../lib/datos';
import { estado } from '../lib/ui';
import { Glifo, Icono, textoDiff, type NombreIcono } from '../componentes/comunes';
import { Boton } from '../componentes/base';
import Badge from '../componentes/BadgeWs';
import { TIPO_NECESITA, aceptar, abrir, textoError, trabajar } from './partes/acciones';
import { FilaTerminal, TarjetaTerminal } from './partes/TerminalesMesa';
import { terminalesDe } from '../lib/terminales';
import { alertas } from '../lib/alertas';

const ETIQUETA: Record<string, string> = { need: 'Te necesitan', work: 'Trabajando', review: 'En revisión', idle: 'Quietas', done: 'Hecho hoy' };
const colorWs = (clave: string) => datos.workspaces().find((w) => w.clave === clave)?.color ?? '#8d929b';
const wsDe = (t: TarjetaVista) => datos.workspaces().find((w) => w.clave === t.ws);
const dormido = (t: TarjetaVista) => {
  const v = wsDe(t)?.vistoHace;
  return `dormido${v ? ` · visto ${v.startsWith('hace') ? v : `hace ${v}`}` : ''}`;
};
const kind = (t: TarjetaVista) => (t.sesion?.necesita ? TIPO_NECESITA[t.sesion.necesita] : t.ag === 'fail' ? 'FALLÓ' : 'TE NECESITA');

/** Acción primaria por estado (etiqueta + función). */
function primaria(t: TarjetaVista): { label: string; run: () => Promise<void> } | null {
  switch (t.ag) {
    case 'need': return { label: 'Responder', run: async () => abrir(t, 'terminal') };
    case 'idle': return { label: 'Retomar', run: () => trabajar(t) };
    case 'review': return { label: 'Aceptar', run: () => aceptar(t) };
    case 'fail': return { label: 'Reintentar', run: () => trabajar(t) };
    default: return null;
  }
}

function TarjetaMesa(p: { t: TarjetaVista }) {
  const t = () => p.t;
  const [err, setErr] = createSignal('');
  const [ocupada, setOcupada] = createSignal(false);
  const acc = () => primaria(t());
  const meta = () => [
    t().rama ? `⎇ ${t().rama}${t().base ? ` ← ${t().base}` : ''}` : '',
    (t().puerto ?? 0) > 0 ? `● :${t().puerto}` : '',
    textoDiff(t().diff) ? `${textoDiff(t().diff)}${t().diff?.archivos ? ` · ${t().diff!.archivos} arch.` : ''}` : '',
  ].filter(Boolean);
  const click = (e: MouseEvent) => {
    e.stopPropagation();
    const a = acc();
    if (!a) return;
    setErr(''); setOcupada(true);
    a.run().catch((x) => setErr(textoError(x))).finally(() => setOcupada(false));
  };
  return (
    <div class="h-tarjeta" onClick={() => abrir(t())} style={{
      background: 'var(--fondo-panel)', border: '1px solid var(--fondo-control)', 'border-radius': 'var(--r-panel)', padding: 'var(--e-8) var(--e-12)', display: 'flex',
      'flex-direction': 'column', gap: 'var(--e-8)', cursor: 'pointer', opacity: t().gris ? '.45' : '1',
    }}>
      <div style={{ display: 'flex', gap: '8px', 'align-items': 'flex-start' }}>
        <Glifo ag={t().ag} style={{ 'padding-top': '3px' }} />
        <span style={{ flex: '1', font: 'var(--t-base)', color: 'var(--texto)', 'text-wrap': 'pretty' }}>{t().titulo}</span>
        <Badge clave={t().ws} color={colorWs(t().ws)} />
      </div>
      <div style={{ display: 'flex', 'flex-wrap': 'wrap', 'padding-left': '18px', font: 'var(--m-meta)', color: 'var(--texto-meta)', gap: 'var(--e-8)' }}>
        <span>{t().id}</span>
        <For each={meta()}>{(m) => <span>{m}</span>}</For>
      </div>
      <Show when={t().grupo === 'need'}>
        <div style={{ 'margin-left': '18px', display: 'flex', gap: 'var(--e-8)', font: 'var(--t-2)', color: t().ag === 'fail' ? GLIFO.fail[1] : 'var(--atencion-texto)' }}>
          <span style={{ font: 'var(--t-meta)', 'text-transform': 'uppercase', color: t().ag === 'fail' ? GLIFO.fail[1] : 'var(--atencion)', 'padding-top': '2px' }}>{kind(t())}</span>
          <span>{t().sesion?.motivo}</span>
        </div>
      </Show>
      <Show when={t().gris}>
        <div style={{ 'margin-left': '18px', font: 'var(--t-2)', color: 'var(--texto-meta)' }}>{dormido(t())}</div>
      </Show>
      <Show when={err()}><div style={{ 'margin-left': '18px', font: 'var(--t-2)', color: 'var(--error-texto)' }}>{err()}</div></Show>
      <div style={{ 'margin-left': '18px', display: 'flex', 'align-items': 'center', gap: '6px' }}>
        <Show when={acc()}>
          <Boton pequeno disabled={ocupada() || t().gris} onClick={click}>{acc()!.label}</Boton>
        </Show>
        <span style={{ flex: '1' }} />
        <span style={{ font: 'var(--t-meta)', color: 'var(--texto-meta)' }}>{hace(t().actualizada)}</span>
      </div>
    </div>
  );
}

const COLS_LISTA = '26px 72px minmax(0,1fr) 48px 300px 220px 90px 130px';

function FilaLista(p: { t: TarjetaVista }) {
  const t = () => p.t;
  const elip = { overflow: 'hidden', 'text-overflow': 'ellipsis', 'white-space': 'nowrap' } as const;
  return (
    <div class="h-fila" onClick={() => abrir(t())} style={{
      display: 'grid', 'grid-template-columns': COLS_LISTA, 'align-items': 'center', height: '32px', 'border-radius': '6px',
      font: 'var(--t-base)', cursor: 'pointer', opacity: t().gris ? '.45' : '1',
    }}>
      <Glifo ag={t().ag} tam={12} style={{ 'padding-left': '4px' }} />
      <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>{t().id}</span>
      <span style={{ color: 'var(--texto)', 'padding-right': '12px', ...elip }}>{t().titulo}</span>
      <span><Badge clave={t().ws} color={colorWs(t().ws)} /></span>
      <span style={{ display: 'flex', gap: '8px', 'align-items': 'baseline', ...elip }}>
        <Show when={t().gris}><span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>{dormido(t())}</span></Show>
        <Show when={t().grupo === 'need'}>
          <span style={{ font: 'var(--t-2)', color: t().ag === 'fail' ? GLIFO.fail[1] : 'var(--atencion-texto)', ...elip }}>{t().sesion?.motivo || kind(t()).toLowerCase()}</span>
        </Show>
      </span>
      <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)', ...elip }}>{t().rama || 'sin rama'}</span>
      <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>{textoDiff(t().diff) || '—'}</span>
      <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>{hace(t().actualizada)}</span>
    </div>
  );
}

const ETIQUETA_SESION: Record<string, string> = {
  preparando: 'preparando', trabajando: 'trabajando', 'te-necesita': 'te necesita', idle: 'quieta', 'falló': 'falló', terminada: 'terminada',
};

/** Inicio (v2): portada de descanso, sin métricas. Todo sale de la foto real; lo que no existe no se pinta. */
function Inicio() {
  const { setUi } = estado;
  const hora = new Date().getHours();
  const saludo = hora < 12 ? 'Buenos días' : hora < 20 ? 'Buenas tardes' : 'Buenas noches';
  const n = (g: Grupo) => datos.tarjetas().filter((t) => t.grupo === g).length + terminalesDe(g).length;
  const recientes = createMemo(() => [...datos.tarjetas()].sort((a, b) => b.actualizada.localeCompare(a.actualizada)).slice(0, 5));
  const meta = (t: TarjetaVista) => {
    const st = t.sesion ? ETIQUETA_SESION[t.sesion.estado] ?? '' : '';
    const h = hace(t.actualizada).replace(/^hace /, '');
    return st ? `${st} · ${h}` : h;
  };
  const nw = () => Math.min(datos.workspaces().length, 9);
  // V3: sin ningún workspace (ya llegó la primera foto) no hay tarjetas ni repos: lo único que sirve es crear uno.
  const sinWorkspaces = () => datos.foto.generada !== '' && datos.workspaces().length === 0;
  // Cambios en varios workspaces: tarjetas unidas por grupo (el asistente las crea con card_create(grupo)).
  const cambios = createMemo(() => {
    const m = new Map<string, { id: string; titulo: string; tarjetas: TarjetaVista[] }>();
    for (const t of datos.tarjetas()) {
      if (!t.cambio) continue;
      const g = m.get(t.cambio.id) ?? { id: t.cambio.id, titulo: t.cambio.titulo || t.cambio.id, tarjetas: [] };
      g.tarjetas.push(t);
      m.set(t.cambio.id, g);
    }
    return [...m.values()].sort((a, b) => a.id.localeCompare(b.id));
  });
  // H20: solo los contadores distintos de cero, y cada uno lleva a donde se ven.
  const contadores = createMemo(() => {
    const abrirBandeja = () => setUi({ pop: true, popDetalle: false });
    const c: { clave: string; texto: string; color: string; title: string; run: () => void }[] = [];
    if (n('need')) c.push({ clave: 'need', texto: `● ${n('need')} te necesita${n('need') === 1 ? '' : 'n'}`, color: 'var(--atencion-texto)', title: 'Ver en Atención', run: () => setUi('mesaModo', 'kanban') });
    if (n('work')) c.push({ clave: 'work', texto: `◐ ${n('work')} trabajando`, color: 'var(--trabajando)', title: 'Ver en Atención', run: () => setUi('mesaModo', 'kanban') });
    if (n('idle')) c.push({ clave: 'idle', texto: `○ ${n('idle')} quieta${n('idle') === 1 ? '' : 's'}`, color: 'var(--texto-meta)', title: 'Ver en la lista', run: () => setUi('mesaModo', 'list') });
    const bandeja = alertas.interrumpen().length || alertas.novedades().length;
    if (bandeja) c.push({ clave: 'bandeja', texto: `bandeja · ${alertas.interrumpen().length ? `${bandeja} esperan` : `${bandeja} novedad${bandeja === 1 ? '' : 'es'}`}`, color: 'var(--texto-2)', title: 'Abrir Bandeja · b', run: abrirBandeja });
    return c;
  });
  const acciones = createMemo<{ icono: NombreIcono; label: string; tecla: string; run: () => void }[]>(() => [
    { icono: 'file-plus', label: 'Nueva tarjeta', tecla: 'n', run: () => setUi('nuevaTarjeta', { repo: null }) },
    { icono: 'folder-git-2', label: 'Añadir repo', tecla: '', run: () => setUi('anadirRepo', { papel: 'trabajo', desdeTarjeta: false }) },
    { icono: 'terminal', label: 'Terminal general', tecla: '⌃`', run: () => setUi('dock', true) },
    { icono: 'inbox', label: 'Abrir Bandeja', tecla: 'b', run: () => setUi({ pop: true, popDetalle: false }) },
    ...(nw() ? [{ icono: 'layout-grid' as const, label: 'Ir a un tablero', tecla: nw() > 1 ? `1–${nw()}` : '1', run: () => estado.abrirTablero(datos.workspaces()[0].clave) }] : []),
  ]);
  const cabecera = { font: 'var(--t-meta)', 'letter-spacing': '.04em', 'text-transform': 'uppercase' as const, color: 'var(--texto-meta)' };
  return (
    <div style={{ flex: '1', 'min-height': '0', overflow: 'auto', display: 'flex', 'flex-direction': 'column', 'align-items': 'center', padding: '24px 40px 40px' }}>
      <div style={{ margin: 'auto 0', width: '100%', display: 'flex', 'flex-direction': 'column', 'align-items': 'center', gap: '34px' }}>
        <div style={{ display: 'flex', 'flex-direction': 'column', 'align-items': 'center', gap: '10px' }}>
          <span style={{ font: 'var(--t-hero)', 'letter-spacing': '-.01em' }}>{saludo}.</span>
          <Show when={contadores().length}>
            <span data-contadores-inicio style={{ display: 'flex', gap: 'var(--e-8)', 'flex-wrap': 'wrap', 'justify-content': 'center' }}>
              <For each={contadores()}>{(c) => (
                <button type="button" class="m-contador" data-contador={c.clave} title={c.title} style={{ color: c.color }} onClick={c.run}>{c.texto}</button>
              )}</For>
            </span>
          </Show>
        </div>
        <button type="button" aria-label="Buscar o ejecutar" onClick={() => setUi({ cmd: true, cmdQ: '' })} style={{
          width: '100%', 'max-width': '760px', height: '52px', display: 'flex', 'align-items': 'center', gap: 'var(--e-12)', padding: '0 var(--e-16)', 'text-align': 'left',
          background: 'var(--fondo-panel)', border: '1px solid var(--fondo-hover)', 'border-radius': 'var(--r-hoja)', 'box-shadow': 'var(--sombra-hoja)', cursor: 'text',
        }}>
          <Icono nombre="search" tam={16} tinte=".7" />
          <span style={{ flex: '1', font: 'var(--t-titulo)', 'font-weight': '400', color: 'var(--texto-meta)', 'white-space': 'nowrap', overflow: 'hidden', 'text-overflow': 'ellipsis' }}>
            Tarjeta, repo, workspace o acción… <span style={{ color: 'var(--texto-meta)' }}>› para órdenes</span>
          </span>
          <span style={{ font: 'var(--m-base)', color: 'var(--texto-meta)' }}>⌘K</span>
        </button>
        <Show when={!sinWorkspaces()} fallback={<PrimerWorkspace />}>
        <div style={{ width: '100%', 'max-width': '760px', display: 'grid', 'grid-template-columns': 'minmax(0,1fr) 260px', gap: '40px' }}>
          <div style={{ display: 'flex', 'flex-direction': 'column', gap: '6px' }}>
            <div style={cabecera}>Recientes</div>
            <div style={{ display: 'flex', 'flex-direction': 'column', gap: '2px', margin: '0 -14px' }}>
              <For each={recientes()}>{(t) => (
                <div class="h-ver" role="button" tabIndex={0} onClick={() => abrir(t)} onKeyDown={(e) => { if (e.key === 'Enter') abrir(t); }} style={{ display: 'flex', 'align-items': 'center', gap: 'var(--e-12)', height: '40px', padding: '0 14px', 'border-radius': 'var(--r-panel)', cursor: 'pointer', opacity: t.gris ? '.45' : '1' }}>
                  <Glifo ag={t.ag} tam={13} style={{ width: '12px' }} />
                  <span style={{ font: 'var(--m-base)', color: 'var(--texto-meta)', width: '64px' }}>{t.id}</span>
                  <span style={{ flex: '1', font: 'var(--t-base)', color: 'var(--texto)', 'white-space': 'nowrap', overflow: 'hidden', 'text-overflow': 'ellipsis' }}>{t.titulo}</span>
                  <Badge clave={t.ws} color={colorWs(t.ws)} />
                  <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)', width: '140px', 'text-align': 'right', 'white-space': 'nowrap', overflow: 'hidden', 'text-overflow': 'ellipsis' }}>{meta(t)}</span>
                </div>
              )}</For>
              <Show when={recientes().length === 0}>
                <div style={{ padding: '0 14px', font: 'var(--t-base)', color: 'var(--texto-meta)' }}>Aún no hay tarjetas.</div>
              </Show>
            </div>
            <Show when={cambios().length}>
              <div data-cambios style={{ display: 'flex', 'flex-direction': 'column', gap: '6px', 'margin-top': 'var(--e-12)' }}>
                <div style={cabecera}>Cambios en varios workspaces</div>
                <For each={cambios()}>{(g) => (
                  <div data-cambio={g.id} style={{ display: 'flex', 'flex-direction': 'column', gap: '2px' }}>
                    <span style={{ font: 'var(--t-base)', color: 'var(--texto)' }}>{g.titulo} <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>{g.tarjetas.filter((t) => t.casillas_pendientes === 0 && (t.casillas_total ?? 0) > 0).length}/{g.tarjetas.length} con casillas hechas</span></span>
                    <For each={g.tarjetas}>{(t) => (
                      <div class="h-ver" role="button" tabIndex={0} onClick={() => abrir(t)} onKeyDown={(e) => { if (e.key === 'Enter') abrir(t); }}
                        style={{ display: 'flex', 'align-items': 'center', gap: 'var(--e-12)', height: '30px', padding: '0 14px', margin: '0 -14px', 'border-radius': 'var(--r-panel)', cursor: 'pointer', opacity: t.gris ? '.45' : '1' }}>
                        <span style={{ font: 'var(--m-base)', color: 'var(--texto-meta)', width: '64px' }}>{t.id}</span>
                        <span style={{ flex: '1', font: 'var(--t-2)', color: 'var(--texto)', 'white-space': 'nowrap', overflow: 'hidden', 'text-overflow': 'ellipsis' }}>{t.titulo}</span>
                        <Badge clave={t.ws} color={colorWs(t.ws)} />
                        <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)', width: '110px', 'text-align': 'right' }}>{t.estado}{t.pr_estado ? ` · PR #${t.pr_estado.numero}` : ''}</span>
                      </div>
                    )}</For>
                  </div>
                )}</For>
              </div>
            </Show>
            <a href="#atencion" onClick={(e) => { e.preventDefault(); setUi('mesaModo', 'kanban'); }} style={{ font: 'var(--t-2)', color: 'var(--enlace)', 'margin-top': 'var(--e-6)', 'align-self': 'flex-start', 'text-decoration': 'none' }}>Ver Atención →</a>
          </div>
          <div style={{ display: 'flex', 'flex-direction': 'column', gap: '6px' }}>
            <div style={cabecera}>Empezar</div>
            <div style={{ display: 'flex', 'flex-direction': 'column', gap: 'var(--e-2)', margin: '0 -12px', font: 'var(--t-base)' }}>
              <For each={acciones()}>{(a) => (
                <button type="button" class="h-ver" onClick={a.run} style={{ display: 'flex', 'align-items': 'center', gap: 'var(--e-12)', height: '32px', padding: '0 var(--e-12)', 'border-radius': 'var(--r-control)', cursor: 'pointer', border: 'none', background: 'transparent', color: 'inherit', font: 'inherit', 'text-align': 'left' }}>
                  <span style={{ display: 'flex', width: '15px' }}><Icono nombre={a.icono} tam={15} tinte=".75" /></span>
                  <span style={{ flex: '1', color: 'var(--texto)' }}>{a.label}</span>
                  <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>{a.tecla}</span>
                </button>
              )}</For>
            </div>
          </div>
        </div>
        </Show>
      </div>
    </div>
  );
}

/** Inicio sin workspaces (V3): qué es un workspace y el botón para crear el primero. */
function PrimerWorkspace() {
  const { setUi } = estado;
  return (
    <div data-primer-workspace style={{ width: '100%', 'max-width': '520px', display: 'flex', 'flex-direction': 'column', 'align-items': 'center', gap: 'var(--e-16)', 'text-align': 'center' }}>
      <div style={{ display: 'flex', 'flex-direction': 'column', gap: 'var(--e-8)' }}>
        <span style={{ font: 'var(--t-titulo)', color: 'var(--texto)' }}>Empieza creando un workspace</span>
        <span style={{ font: 'var(--t-base)', color: 'var(--texto-2)', 'text-wrap': 'pretty' }}>
          Un workspace es una carpeta con tus repos, su tablero de tarjetas y cómo trabajan sus agentes (credenciales, permisos, contexto).
          Puede vivir en esta máquina o en otra vinculada.
        </span>
      </div>
      <div style={{ display: 'flex', gap: 'var(--e-8)', 'flex-wrap': 'wrap', 'justify-content': 'center' }}>
        <Boton variante="primaria" atajo="n" data-nuevo-workspace-inicio onClick={() => setUi('nuevoWorkspace', true)}>Nuevo workspace</Boton>
        <Boton onClick={() => setUi('dock', true)} atajo="⌃`">Terminal general</Boton>
      </div>
    </div>
  );
}

export default function Mesa() {
  const { ui, setUi } = estado;
  const vivas = createMemo(() => datos.tarjetas().filter((t) => t.grupo !== null));
  const grupo = (g: Grupo) => vivas().filter((t) => t.grupo === g);
  const total = (g: Grupo) => grupo(g).length + terminalesDe(g).length;
  const backlog = createMemo(() => datos.tarjetas().filter((t) => ['backlog', 'por-hacer'].includes(t.estado)).length);
  const seg = (activo: boolean) => ({
    height: '24px', padding: '0 var(--e-12)', 'border-radius': 'var(--r-fila)', border: 'none', cursor: 'pointer', font: 'var(--t-control)',
    background: activo ? 'var(--fondo-activo)' : 'transparent', color: activo ? 'var(--texto)' : 'var(--texto-2)',
  });
  const vacio = { font: 'var(--t-2)', color: 'var(--texto-meta)', 'text-align': 'center' as const, padding: '20px 0' };
  return (
    <div style={{ flex: '1', 'min-height': '0', display: 'flex', 'flex-direction': 'column' }}>
      <div style={{ height: '48px', flex: 'none', display: 'flex', 'align-items': 'center', 'justify-content': 'center', gap: '16px', padding: '0 20px', position: 'relative' }}>
        <Show when={ui.mesaModo !== 'home'}>
          <span style={{ position: 'absolute', left: '20px', font: 'var(--t-2)', color: 'var(--texto-meta)' }}>
            {vivas().length} tarjetas vivas · {backlog()} en backlog / por hacer
          </span>
        </Show>
        <div role="group" aria-label="Modo de Inicio" style={{ display: 'flex', background: 'var(--fondo-control)', 'border-radius': 'var(--r-control)', padding: 'var(--e-2)' }}>
          <button type="button" aria-pressed={ui.mesaModo === 'home'} onClick={() => setUi('mesaModo', 'home')} style={seg(ui.mesaModo === 'home')}>Inicio</button>
          <button type="button" aria-pressed={ui.mesaModo === 'kanban'} onClick={() => setUi('mesaModo', 'kanban')} style={seg(ui.mesaModo === 'kanban')}>Atención</button>
          <button type="button" aria-pressed={ui.mesaModo === 'list'} onClick={() => setUi('mesaModo', 'list')} style={seg(ui.mesaModo === 'list')}>Lista</button>
        </div>
      </div>
      <Show when={ui.mesaModo !== 'home'} fallback={<Inicio />}>
      <Show when={ui.mesaModo === 'kanban'} fallback={
        <div style={{ flex: '1', overflow: 'auto', padding: '0 20px 20px' }}>
          <For each={ORDEN_ATENCION}>{(g) => (
            <Show when={total(g) > 0}>
              <div style={{ display: 'flex', 'align-items': 'center', gap: 'var(--e-8)', height: '28px', 'margin-top': 'var(--e-6)', font: '600 12px/1 var(--sans)', color: GLIFO[g!][1] }}>
                <span style={{ font: 'var(--m-base)' }}>{GLIFO[g!][0]}</span>
                {ETIQUETA[g!]}
                <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>{total(g)}</span>
                <span style={{ flex: '1', height: '1px', background: 'var(--fondo-control)' }} />
              </div>
              <For each={terminalesDe(g)}>{(t) => <FilaTerminal t={t} columnas={COLS_LISTA} />}</For>
              <For each={grupo(g)}>{(t) => <FilaLista t={t} />}</For>
            </Show>
          )}</For>
          <Show when={vivas().length === 0 && !terminalesDe('need').length && !terminalesDe('work').length}><div style={{ ...vacio, padding: '40px 0' }}>Nada vivo ahora mismo.</div></Show>
        </div>
      }>
        <div style={{ flex: '1', 'min-height': '0', overflow: 'auto', display: 'grid', 'grid-template-columns': 'repeat(5,minmax(0,1fr))', gap: '12px', padding: '0 20px 20px', 'align-items': 'start' }}>
          <For each={ORDEN_ATENCION}>{(g) => (
            <div data-grupo={g} style={{ display: 'flex', 'flex-direction': 'column', gap: '8px', 'min-width': '0' }}>
              <div style={{ display: 'flex', 'align-items': 'center', gap: 'var(--e-8)', height: '24px', padding: '0 var(--e-4)', font: '600 12px/1 var(--sans)', color: GLIFO[g!][1] }}>
                <span style={{ font: 'var(--m-meta)' }}>{GLIFO[g!][0]}</span>
                {ETIQUETA[g!]}
                <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>{total(g)}</span>
              </div>
              <For each={terminalesDe(g)}>{(t) => <TarjetaTerminal t={t} />}</For>
              <For each={grupo(g)}>{(t) => <TarjetaMesa t={t} />}</For>
              <Show when={total(g) === 0}><div style={vacio}>sin tarjetas</div></Show>
            </div>
          )}</For>
        </div>
      </Show>
      </Show>
    </div>
  );
}
