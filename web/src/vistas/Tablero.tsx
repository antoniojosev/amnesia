// Vista Tablero (P3 · T04): barra con el conmutador «Tarjetas | Hilos» a la izquierda, el buscador grande
// al centro (`/` lo enfoca; un ID salta a la tarjeta o al hilo) y, a la derecha, «Filtros · N ▾» (panel con
// persona, atención, columnas y repos), «★» con las vistas guardadas y ⚙ (densidad, subtareas, Editar
// tablero). Columnas plegables a una tira corta pegada arriba (R07 A), recordadas por vista. Tarjeta igual
// en todas las columnas (H13): título, meta y barra fina; «Pasar a…» y «Devolver…» solo en la seleccionada.
// Clic selecciona (el inspector la muestra); doble clic, ↵ o t la abren.
import { For, Show, createEffect, createMemo, createResource, createSignal, on, onCleanup, onMount } from 'solid-js';
import { ListFilter, Search, Settings2 } from 'lucide-solid';
import { api } from '../lib/api';
import { GLIFO, datos, hace, type TarjetaVista } from '../lib/datos';
import { estado, mismaRef } from '../lib/ui';
import { Glifo, textoDiff } from '../componentes/comunes';
import { Boton, Flotante, Menu, type ItemMenu } from '../componentes/base';
import { TIPO_NECESITA, abrir, textoError } from './partes/acciones';
import { yo } from '../lib/yo';
import { fijadas } from '../lib/fijadas';
import { colorWorkspace } from '../lib/datos';
import type { Columna } from '../lib/tipos';
import { actualizarVista, alternarColumna, aplicarVista, borrarVista, guardarVista, modificada, restaurarPlegadas, soltarVista, vistaActiva, vistasDe } from '../lib/vistas';
import { destinoPasar, esRevision, pasar, setPideDevolver } from '../lib/revision';
import Hoja, { Campo } from '../componentes/base/Hoja';
import Sesiones from './Sesiones';
import { CHECKS, DECISION } from '../lib/prs';
import { claveHilo, estadoHilo, hilos } from '../lib/hilos';
import { alternar, baseRepo, cuentaHilos, cuentaTarjetas, filtros, limpiarFiltros, pasaFiltros } from '../lib/filtros';
import { camposTarjeta, coincide, comoId, hiloPorId, partirTitulo, tarjetaPorId } from '../lib/busqueda';

const hiloPorIdEn = (q: string) => hiloPorId(q, hilos.lista(), claveHilo);

/** Tarjetas N | Hilos N, a la izquierda de la barra del tablero (H21). */
function ConmutadorTablero(p: { tarjetas: number }) {
  const { ui, setUi } = estado;
  const nHilos = () => hilos.lista().filter((h) => estadoHilo(h) !== 'archivado' && estadoHilo(h) !== 'confirmado').length;
  return (
    <span class="tj-segmentos" role="tablist" aria-label="Qué se lista" data-conmutador-tablero>
      <button type="button" role="tab" aria-selected={ui.boardModo === 'tarjetas'} class="tj-segmento" classList={{ 'tj-segmento--on': ui.boardModo === 'tarjetas' }} data-modo="tarjetas"
        onClick={() => setUi('boardModo', 'tarjetas')}>Tarjetas <span class="tj-segmento__n">{p.tarjetas}</span></button>
      <button type="button" role="tab" aria-selected={ui.boardModo === 'sesiones'} class="tj-segmento" classList={{ 'tj-segmento--on': ui.boardModo === 'sesiones' }} data-modo="sesiones"
        onClick={() => setUi('boardModo', 'sesiones')}>Hilos <span class="tj-segmento__n">{nHilos()}</span></button>
    </span>
  );
}

const ref = (t: TarjetaVista) => ({ host: t.host, tablero: t.tablero, id: t.id });

/** Punto de color de la columna (prototipo): en curso azul, revisión violeta, hecho/qa/prod verde. */
export function colorColumna(c: Columna): string | undefined {
  const k = `${c.rol ?? ''} ${c.id}`.toLowerCase();
  if (/revisi[oó]n|review/.test(k)) return 'var(--otro)';
  if (/hecho|done|\bqa\b|prod/.test(k)) return 'var(--ok)';
  if (/en-curso|curso|doing/.test(k)) return 'var(--trabajando)';
  return undefined;
}

/** Color del círculo de una persona: tú en el color de tu workspace; el resto, de una paleta estable. */
import { colorPersona } from '../componentes/base/Avatar';
export { colorPersona };

/** «hoy», «ayer», «hace 3 d»: la fecha de la última actividad en las tarjetas hechas. */
function cuando(iso: string): string {
  const d = new Date(iso), h = new Date();
  const dias = Math.round((new Date(h.getFullYear(), h.getMonth(), h.getDate()).getTime() - new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()) / 86400000);
  return dias <= 0 ? 'hoy' : dias === 1 ? 'ayer' : `hace ${dias} d`;
}

function Tarjeta(p: { t: TarjetaVista; col: Columna; columnas: Columna[] }) {
  const { ui, setUi } = estado;
  const [err, setErr] = createSignal('');
  const [ocupada, setOcupada] = createSignal(false);
  const t = () => p.t;
  const sel = () => mismaRef(ui.sel, ref(t()));
  const revision = () => esRevision(p.col);
  const expandida = () => ui.boardDensidad === 'expandida';
  const hijasNecesitan = () => (t().hijas ?? 0) === 0 ? 0
    : datos.tarjetas().filter((h) => h.padre === t().id && h.host === t().host && h.tablero === t().tablero && h.grupo === 'need').length;
  const total = () => t().casillas_total ?? 0;
  const progreso = () => (total() > 0 ? `${total() - t().casillas_pendientes}/${total()}` : '');
  const colorId = () => datos.workspaces().find((w) => w.clave === t().ws)?.color ?? 'var(--texto-meta)';
  const titulo = createMemo(() => partirTitulo(t().titulo));
  // Lo más urgente a la derecha de la meta: motivo, quieta desde, host dormido, bloqueada.
  const urgente = (): { texto: string; color: string } | undefined => {
    const s = t().sesion;
    if (t().gris) return { texto: `host dormido · ${hace(t().actualizada).replace('hace ', '')}`, color: 'var(--texto-meta)' };
    if (t().ag === 'fail') return { texto: s?.motivo || 'falló', color: GLIFO.fail[1] };
    if (t().bloqueada) return { texto: 'bloqueada', color: 'var(--texto-meta)' };
    if (s?.estado === 'idle') return { texto: `quieta · ${hace(s.desde).replace('hace ', '')}`, color: 'var(--texto-meta)' };
    if (t().ag === 'done' || /hecho/.test(p.col.rol ?? p.col.id)) return { texto: cuando(t().actualizada), color: 'var(--texto-meta)' };
    return undefined;
  };
  const necesita = () => {
    const s = t().sesion;
    if (t().ag !== 'need') return '';
    const m = s?.motivo || (s?.necesita ? TIPO_NECESITA[s.necesita].toLowerCase() : 'te necesita');
    return `${m}${s?.desde ? ` · ${hace(s.desde).replace('hace ', '')}` : ''}`;
  };
  const destino = () => destinoPasar(p.columnas, t().estado);
  const correr = (e: MouseEvent, f: () => Promise<void>) => {
    e.stopPropagation();
    setErr(''); setOcupada(true);
    f().catch((x) => setErr(textoError(x))).finally(() => setOcupada(false));
  };
  const inicial = () => (t().responsable ?? '').slice(0, 1).toUpperCase();
  const pct = () => (total() > 0 ? Math.round(((total() - t().casillas_pendientes) / total()) * 100) : 0);
  const fija = () => fijadas.es(ref(t()));
  const hecho = () => /hecho/.test(p.col.rol ?? p.col.id);
  const textoPR = (pe: NonNullable<TarjetaVista['pr_estado']>) =>
    `PR #${pe.numero} · ${CHECKS[pe.checks][2]}${pe.decision ? ` · ${DECISION[pe.decision]?.texto ?? ''}` : ''}`;
  return (
    <div class="h-tarjeta tb-tarjeta" classList={{ 'tb-tarjeta--sel': sel(), 'tb-tarjeta--gris': t().gris }} data-tarjeta={t().id}
      role="option" aria-selected={sel()} tabIndex={0}
      onClick={() => setUi('sel', ref(t()))} onDblClick={() => abrir(t())}
      onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); abrir(t()); } }}>
      <div class="tb-titulo">
        {/* Sin sesión no hay glifo (H14): el «·» suelto parecía un separador roto. */}
        <Show when={t().ag !== 'none'}><Glifo ag={t().ag} style={{ 'line-height': '1.5' }} /></Show>
        <span class="tb-titulo__texto" classList={{ 'tb-titulo__texto--hecho': hecho() }} title={t().titulo}>
          <Show when={titulo().tipo}><span class="tb-tipo" data-tipo={titulo().tipo}>{titulo().tipo}</span></Show>
          {titulo().texto}
        </span>
        <button type="button" class="tb-estrella" classList={{ 'tb-estrella--on': fija() }} data-fijar={t().id}
          aria-label={fija() ? 'Quitar de fijadas' : 'Fijar'} title={fija() ? 'Quitar de fijadas' : 'Fijar'}
          onClick={(e) => { e.stopPropagation(); fijadas.alternar(ref(t())); }}
          onDblClick={(e) => e.stopPropagation()}>{fija() ? '★' : '☆'}</button>
      </div>
      <div class="tb-meta">
        <span class="tb-id" style={{ color: colorId() }}>{t().id}</span>
        <Show when={t().padre}><span data-padre={t().padre} title={`Subtarea de ${t().padre}`}>↳ {t().padre}</span></Show>
        <Show when={progreso()}>
          <span style={{ color: t().casillas_pendientes === 0 ? 'var(--ok-texto)' : undefined }} title={`${progreso()} casillas marcadas`}>{progreso()}</span>
        </Show>
        <Show when={(t().hijas ?? 0) > 0}>
          <span data-hijas style={{ color: hijasNecesitan() > 0 ? 'var(--atencion-texto)' : undefined }}
            title={`${t().hijas_hechas ?? 0} de ${t().hijas} subtareas hechas${hijasNecesitan() ? ` · ${hijasNecesitan()} te ${hijasNecesitan() === 1 ? 'necesita' : 'necesitan'}` : ''}`}>
            ⑂ {t().hijas_hechas ?? 0}/{t().hijas}
          </span>
        </Show>
        <Show when={t().pr_estado}>{(pe) => (
          <span data-pr-tarjeta title={textoPR(pe())} style={{ color: pe().decision === 'cambios' ? 'var(--error-texto)' : undefined }}>
            #{pe().numero}
            <Show when={pe().checks !== 'ninguno'}><span style={{ color: CHECKS[pe().checks][1], 'margin-left': 'var(--e-4)' }}>{CHECKS[pe().checks][0]}</span></Show>
          </span>
        )}</Show>
        <span class="tb-meta__der">
          <Show when={!necesita() && urgente()}>{(u) => <span class="tb-urgente" style={{ color: u().color }}>{u().texto}</span>}</Show>
          <Show when={t().responsable && !(!necesita() && urgente())}>
            <span class="tb-avatar" title={`responsable: ${t().responsable === yo() ? 'tú' : t().responsable}`} style={{ background: colorPersona(t().responsable!) }}>{inicial()}</span>
          </Show>
        </span>
      </div>
      <Show when={expandida() && (t().rama || textoDiff(t().diff))}>
        <div class="tb-meta">
          <Show when={t().repo}><span>▦ {t().repo}</span></Show>
          <Show when={t().rama}><span class="tb-rama" title={t().rama}>{t().rama}</span></Show>
          <Show when={textoDiff(t().diff)}><span style={{ 'margin-left': 'auto' }}>{textoDiff(t().diff)}</span></Show>
        </div>
      </Show>
      <Show when={expandida() && t().sesion}>
        <div class="tb-linea"><span>{t().sesion!.agente} {t().sesion!.estado === 'idle' ? 'quieta' : t().sesion!.estado.replace('-', ' ')} · {hace(t().actualizada)}</span></div>
      </Show>
      <Show when={necesita()}><div class="tb-linea tb-linea--atencion"><span class="tb-mono">●</span> {necesita()}</div></Show>
      <Show when={total() > 0}>
        <span class="tb-barra" aria-hidden="true"><span style={{ width: `${pct()}%`, background: t().casillas_pendientes === 0 ? 'var(--ok)' : 'var(--atencion)' }} /></span>
      </Show>
      {/* Botones de revisión solo en la seleccionada (H13): cinco tarjetas no son diez botones azules. */}
      <Show when={revision() && sel()}>
        <div class="tb-acciones">
          <Show when={destino()}>
            <Boton pequeno variante="primaria" data-pasar disabled={ocupada()} onClick={(e) => correr(e, () => pasar(t(), p.columnas))}>Pasar a {destino()!.nombre.toLowerCase()}</Boton>
          </Show>
          <Boton pequeno data-devolver disabled={ocupada()} onClick={(e) => { e.stopPropagation(); setPideDevolver({ t: t(), columnas: p.columnas }); }}>Devolver…</Boton>
        </div>
      </Show>
      <Show when={err()}><div class="tb-linea" style={{ color: 'var(--error-texto)' }}>{err()}</div></Show>
    </div>
  );
}

/** Fila con casilla del panel de filtros (persona, atención, columnas, repos). */
function FilaCasilla(p: { texto: string; marcada: boolean; n?: number; onCambio: () => void; data?: string }) {
  return (
    <label class="tb-casilla" data-filtro={p.data}>
      <input type="checkbox" checked={p.marcada} onChange={() => p.onCambio()} />
      <span class="tb-casilla__texto">{p.texto}</span>
      <Show when={p.n !== undefined}><span class="tb-casilla__n">{p.n}</span></Show>
    </label>
  );
}

function PanelFiltrosTarjetas(p: { columnas: Columna[]; delWs: TarjetaVista[]; onGuardar: () => void }) {
  const { ui, setUi } = estado;
  const { f, setF } = filtros;
  const ws = () => datos.workspaces().find((w) => w.clave === ui.ws);
  const [otras, setOtras] = createSignal(false);
  const base = () => p.delWs.filter((t) => ui.boardHijas || !t.padre);
  const personas = () => [...new Set(base().map((t) => t.responsable).filter((x): x is string => !!x && x !== yo()))].sort();
  const otra = () => (f.persona !== 'todas' && f.persona !== 'mias' ? f.persona : '');
  return (
    <div class="tb-panel" data-panel-filtros>
      <div class="tb-panel__etq">Persona</div>
      <div class="tb-panel__fila" role="radiogroup" aria-label="Persona">
        <button type="button" role="radio" class="tb-opcion" aria-checked={f.persona === 'todas'} data-persona="todas" onClick={() => setF('persona', 'todas')}>todas</button>
        <button type="button" role="radio" class="tb-opcion" aria-checked={f.persona === 'mias'} data-persona="mias" disabled={!yo()}
          title={yo() ? `responsable: ${yo()}` : 'el daemon no tiene persona configurada'} onClick={() => setF('persona', 'mias')}>mías</button>
        <button type="button" role="radio" class="tb-opcion" aria-checked={!!otra()} aria-expanded={otras()} disabled={!personas().length}
          onClick={() => setOtras(!otras())}>{otra() || 'otra persona'} <span class="tb-caret">▾</span></button>
      </div>
      <Show when={otras()}>
        <div class="tb-panel__lista">
          <For each={personas()}>{(n) => (
            <button type="button" class="tb-panel__persona" aria-pressed={f.persona === n} onClick={() => { setF('persona', n); setOtras(false); }}>
              <span class="tb-avatar" style={{ background: colorPersona(n) }}>{n.slice(0, 1).toUpperCase()}</span>{n}
            </button>
          )}</For>
        </div>
      </Show>
      <div class="tb-panel__etq">Atención</div>
      <FilaCasilla texto="Te necesitan" data="necesitan" marcada={f.necesitan} n={base().filter((t) => t.grupo === 'need').length} onCambio={() => setF('necesitan', !f.necesitan)} />
      <FilaCasilla texto="Con PR" data="con-pr" marcada={f.conPR} n={base().filter((t) => !!t.pr_estado).length} onCambio={() => setF('conPR', !f.conPR)} />
      <FilaCasilla texto="Ocultar host dormido" data="sin-dormidos" marcada={ui.boardSinDormidos} onCambio={() => setUi('boardSinDormidos', !ui.boardSinDormidos)} />
      <div class="tb-panel__etq">Columnas</div>
      <For each={p.columnas}>{(c) => (
        <FilaCasilla texto={c.nombre} data={`col:${c.id}`} marcada={!f.columnasOcultas.includes(c.id)} n={base().filter((t) => t.estado === c.id).length}
          onCambio={() => setF('columnasOcultas', alternar(f.columnasOcultas, c.id))} />
      )}</For>
      <div class="tb-panel__pie">
        <button type="button" class="tb-enlace" data-limpiar onClick={limpiarFiltros}>Limpiar</button>
        <Boton pequeno data-guardar-vista onClick={p.onGuardar}>★ Guardar como vista…</Boton>
      </div>
    </div>
  );
}

function PanelFiltrosHilos(p: { conSesion: number }) {
  const { ui } = estado;
  const { f, setF } = filtros;
  const ws = () => datos.workspaces().find((w) => w.clave === ui.ws);
  return (
    <div class="tb-panel" data-panel-filtros>
      <div class="tb-panel__etq">Mostrar</div>
      <FilaCasilla texto="Sesiones de tarjetas" data="sesiones-tarjetas" marcada={f.sesionesDeTarjetas} n={p.conSesion} onCambio={() => setF('sesionesDeTarjetas', !f.sesionesDeTarjetas)} />
      <FilaCasilla texto="Ocultar confirmados" data="sin-confirmados" marcada={f.sinConfirmados} onCambio={() => setF('sinConfirmados', !f.sinConfirmados)} />
      <div class="tb-panel__pie">
        <button type="button" class="tb-enlace" data-limpiar onClick={limpiarFiltros}>Limpiar</button>
      </div>
    </div>
  );
}

/** El buscador grande del centro: `/` lo enfoca; ↵ con un ID salta a la tarjeta o al hilo. Los repos se eligen aquí
 *  (R6C): al escribir, si el texto coincide con un repo, se ofrece «filtrar» y queda como ficha dentro del campo. */
function Buscador(p: { onIr: (q: string) => boolean; pista: () => string; repos: () => { nombre: string; n: number }[] }) {
  const { f, setF } = filtros;
  let entrada!: HTMLInputElement;
  const [foco, setFoco] = createSignal(false);
  const [sel, setSel] = createSignal(0);
  const q = () => f.busqueda.trim();
  // Sugerencias: repos que coinciden con lo escrito (y no están ya elegidos), con tarjetas primero.
  const sugeridos = createMemo(() => {
    if (!q() || comoId(q())) return [];
    return p.repos().filter((r) => !f.repos.includes(r.nombre) && coincide(q(), [r.nombre])).sort((a, b) => b.n - a.n).slice(0, 6);
  });
  const abierto = () => foco() && sugeridos().length > 0;
  createEffect(() => { sugeridos(); setSel(0); });
  const elegir = (nombre: string) => { setF('repos', [...f.repos, nombre]); setF('busqueda', ''); entrada.focus(); };
  const quitar = (nombre: string) => { setF('repos', f.repos.filter((r) => r !== nombre)); };
  onMount(() => {
    const tecla = (e: KeyboardEvent) => {
      if (e.key !== '/' || e.metaKey || e.ctrlKey || e.altKey) return;
      const o = e.target as HTMLElement | null;
      if (o?.closest?.('input, textarea, select, [contenteditable="true"], .xterm')) return;
      if (document.querySelector('[role="dialog"], [role="menu"]')) return;
      e.preventDefault();
      entrada.focus();
      entrada.select();
    };
    window.addEventListener('keydown', tecla);
    onCleanup(() => window.removeEventListener('keydown', tecla));
  });
  return (
    <div class="tb-buscador-caja">
      <label class="tb-buscador" data-buscador classList={{ 'tb-buscador--fichas': f.repos.length > 0 }}>
        <Search size={14} aria-hidden="true" />
        <For each={f.repos}>{(r) => (
          <span class="tb-ficha" data-ficha-repo={r}>
            <span class="tb-ficha__texto">repo: {r}</span>
            <button type="button" class="tb-ficha__x" aria-label={`Quitar el repo ${r}`} onMouseDown={(e) => e.preventDefault()} onClick={() => quitar(r)}>×</button>
          </span>
        )}</For>
        <input ref={entrada} type="search" data-buscar aria-label="Buscar por ID, título, repo o rama" placeholder={f.repos.length ? 'Buscar…' : 'Buscar por ID, título, repo o rama…'}
          role="combobox" aria-expanded={abierto()} aria-controls="tb-sugerencias" aria-autocomplete="list"
          value={f.busqueda} onInput={(e) => setF('busqueda', e.currentTarget.value)} onFocus={() => setFoco(true)} onBlur={() => setFoco(false)}
          onKeyDown={(e) => {
            if (e.key === 'Escape') { e.stopPropagation(); if (f.busqueda) setF('busqueda', ''); else entrada.blur(); }
            else if (e.key === 'Backspace' && !f.busqueda && f.repos.length) { quitar(f.repos[f.repos.length - 1]); }
            else if (abierto() && e.key === 'ArrowDown') { e.preventDefault(); setSel((sel() + 1) % sugeridos().length); }
            else if (abierto() && e.key === 'ArrowUp') { e.preventDefault(); setSel((sel() - 1 + sugeridos().length) % sugeridos().length); }
            else if (e.key === 'Enter' && !e.isComposing && q()) {
              if (abierto()) { e.preventDefault(); elegir(sugeridos()[sel()].nombre); }
              else if (p.onIr(f.busqueda)) { e.preventDefault(); setF('busqueda', ''); entrada.blur(); }
            }
          }} />
        <Show when={p.pista()} fallback={<kbd class="tb-buscador__atajo" aria-hidden="true">/</kbd>}>
          <span class="tb-buscador__pista" data-pista-id>{p.pista()}</span>
        </Show>
      </label>
      <Show when={abierto()}>
        <div id="tb-sugerencias" class="tb-sugerencias" role="listbox" aria-label="Repos que coinciden" data-sugerencias>
          <div class="tb-sugerencias__etq">Repos que coinciden</div>
          <For each={sugeridos()}>{(r, i) => (
            <div role="option" aria-selected={i() === sel()} class="tb-sugerencia" classList={{ 'tb-sugerencia--sel': i() === sel(), 'tb-sugerencia--vacio': r.n === 0 }}
              data-sugerencia-repo={r.nombre} onMouseDown={(e) => e.preventDefault()} onMouseEnter={() => setSel(i())} onClick={() => elegir(r.nombre)}>
              <span class="tb-sugerencia__nombre">▦ {r.nombre}</span>
              <span class="tb-sugerencia__meta">{r.n} · filtrar</span>
            </div>
          )}</For>
        </div>
      </Show>
    </div>
  );
}

function BarraTablero(p: { columnas: Columna[]; delWs: TarjetaVista[]; hayHijas: boolean }) {
  const { ui, setUi } = estado;
  let bFiltros!: HTMLButtonElement, bVistas!: HTMLButtonElement, bAjustes!: HTMLButtonElement;
  const [menu, setMenu] = createSignal<'' | 'filtros' | 'vistas' | 'ajustes'>('');
  const [guardando, setGuardando] = createSignal(false);
  const hilosModo = () => ui.boardModo === 'sesiones';
  const n = () => (hilosModo() ? cuentaHilos() : cuentaTarjetas());
  const conSesion = () => p.delWs.filter((t) => !!t.sesion).length;

  // ↵ en el buscador: un ID salta. Tarjeta visible → se selecciona y se ve; oculta por filtros u otro workspace → se abre.
  const ir = (q: string): boolean => {
    const id = comoId(q);
    if (!id) return false;
    if (hilosModo() || id.hilo) {
      const h = hiloPorIdEn(q);
      if (h) {
        setUi({ boardModo: 'sesiones', selHilo: h.id });
        queueMicrotask(() => document.querySelector(`[data-sesion-fila="${CSS.escape(claveHilo(h))}"]`)?.scrollIntoView({ block: 'nearest' }));
        return true;
      }
      if (id.hilo) return false;
    }
    const t = tarjetaPorId(q, datos.tarjetas(), ui.ws);
    if (!t) return false;
    const el = !hilosModo() && t.ws === ui.ws ? document.querySelector<HTMLElement>(`[data-tarjeta="${CSS.escape(t.id)}"]`) : null;
    if (el) {
      setUi('sel', ref(t));
      el.scrollIntoView({ block: 'nearest', inline: 'nearest' });
      el.focus({ preventScroll: true });
    } else abrir(t);
    return true;
  };
  const pista = () => {
    const q = filtros.f.busqueda;
    const id = comoId(q);
    if (!id) return '';
    const h = (hilosModo() || id.hilo) ? hiloPorIdEn(q) : undefined;
    if (h) return `↵ ir a ${claveHilo(h)}`;
    const t = id.hilo ? undefined : tarjetaPorId(q, datos.tarjetas(), ui.ws);
    return t ? `↵ ir a ${t.id}` : '';
  };

  // Repos del workspace con cuántas tarjetas (o hilos) tienen: para las sugerencias del buscador (R6C).
  const reposConCuenta = () => {
    const w = datos.workspaces().find((x) => x.clave === ui.ws);
    const base = p.delWs.filter((t) => ui.boardHijas || !t.padre);
    return (w?.repos ?? []).map((r) => ({
      nombre: r,
      n: hilosModo()
        ? hilos.lista().filter((h) => (h.repo ?? '') === baseRepo(r) && estadoHilo(h) !== 'archivado').length
        : base.filter((t) => t.repo === r || baseRepo(t.repo ?? '') === baseRepo(r)).length,
    }));
  };

  const itemsVistas = (): ItemMenu[] => {
    const vs = vistasDe(ui.ws), activa = vistaActiva();
    const out: ItemMenu[] = vs.length
      ? vs.map((v) => ({ texto: v.nombre, activo: v.id === activa?.id, onClick: () => aplicarVista(v, p.columnas) }))
      : [{ texto: 'sin vistas guardadas', deshabilitado: true }];
    if (activa && modificada()) out.push({ texto: `Guardar «${activa.nombre}»`, separadorAntes: true, onClick: actualizarVista });
    out.push({ texto: 'Guardar como vista…', separadorAntes: !(activa && modificada()), onClick: () => setGuardando(true) });
    if (activa) {
      out.push({ texto: 'Mirar sin vista', onClick: soltarVista });
      out.push({ texto: `Borrar «${activa.nombre}»`, destructivo: true, onClick: () => borrarVista(activa.id) });
    }
    return out;
  };
  const itemsAjustes = (): ItemMenu[] => [
    { texto: 'Compacta', activo: ui.boardDensidad === 'compacta', onClick: () => setUi('boardDensidad', 'compacta') },
    { texto: 'Expandida', activo: ui.boardDensidad === 'expandida', derecha: '+ rama, diff', onClick: () => setUi('boardDensidad', 'expandida') },
    // Sin subtareas en el tablero (un daemon sin `padre` no las conoce) no hay nada que mostrar.
    { texto: 'Ver subtareas', activo: ui.boardHijas, deshabilitado: !p.hayHijas, derecha: p.hayHijas ? undefined : 'sin subtareas', separadorAntes: true, onClick: () => estado.verHijasEnTablero(!ui.boardHijas) },
    { texto: 'Editar tablero…', separadorAntes: true, deshabilitado: true, derecha: 'pronto' },
  ];

  return (
    <div class="tb-barra-t04" data-filtros>
      <div class="tb-barra-t04__izq">
        <ConmutadorTablero tarjetas={p.delWs.filter((t) => !t.padre).length} />
      </div>
      <Buscador onIr={ir} pista={pista} repos={reposConCuenta} />
      <div class="tb-barra-t04__der">
        <button ref={bFiltros} type="button" class="tb-boton-filtros" classList={{ 'tb-boton-filtros--on': n() > 0 }} data-boton-filtros
          aria-expanded={menu() === 'filtros'} aria-haspopup="dialog" onClick={() => setMenu(menu() === 'filtros' ? '' : 'filtros')}>
          <ListFilter size={14} aria-hidden="true" />
          Filtros<Show when={n() > 0}> · {n()}</Show> <span class="tb-caret">▾</span>
        </button>
        <Show when={!hilosModo()}>
          <button ref={bVistas} type="button" class="tb-icono" classList={{ 'tb-icono--texto': !!vistaActiva() }} data-vista
            aria-label="Vistas guardadas" title="Vistas guardadas" onClick={() => setMenu(menu() === 'vistas' ? '' : 'vistas')}>
            ★<Show when={vistaActiva()}>{(v) => <span class="tb-vista-nombre">{v().nombre}<Show when={modificada()}><span class="tb-vista-mod"> · modificada</span></Show></span>}</Show>
          </button>
          <button ref={bAjustes} type="button" class="tb-icono" data-ajustes-tablero aria-label="Ajustes del tablero" title="Densidad, subtareas y editar tablero"
            onClick={() => setMenu(menu() === 'ajustes' ? '' : 'ajustes')}><Settings2 size={15} aria-hidden="true" /></button>
        </Show>
        <Show when={hilosModo()}>
          <Boton pequeno atajo="⇧N" data-nuevo-hilo onClick={() => setUi('nuevoHilo', { repo: ui.boardRepo })}>Nuevo hilo</Boton>
        </Show>
      </div>
      <Show when={menu() === 'filtros'}>
        <Flotante ancla={bFiltros} alinear="derecha" ancho={300} data-flotante="filtros" onCerrar={() => setMenu('')}>
          <Show when={hilosModo()} fallback={<PanelFiltrosTarjetas columnas={p.columnas} delWs={p.delWs} onGuardar={() => { setMenu(''); setGuardando(true); }} />}>
            <PanelFiltrosHilos conSesion={conSesion()} />
          </Show>
        </Flotante>
      </Show>
      <Show when={menu() === 'vistas'}><Menu ancla={bVistas} items={itemsVistas()} onCerrar={() => setMenu('')} alinear="derecha" minAncho={240} /></Show>
      <Show when={menu() === 'ajustes'}><Menu ancla={bAjustes} items={itemsAjustes()} onCerrar={() => setMenu('')} alinear="derecha" titulo="Tablero" minAncho={220} /></Show>
      <Show when={guardando()}><HojaGuardarVista onCerrar={() => setGuardando(false)} /></Show>
    </div>
  );
}

function HojaGuardarVista(p: { onCerrar: () => void }) {
  const [nombre, setNombre] = createSignal('');
  const [tocado, setTocado] = createSignal(false);
  const error = () => (tocado() && !nombre().trim() ? 'Ponle un nombre.' : '');
  const guardar = () => { setTocado(true); if (!nombre().trim()) return; guardarVista(nombre()); p.onCerrar(); };
  return (
    <Hoja data-hoja="guardar-vista" titulo="Guardar como vista" onCerrar={p.onCerrar}
      efecto="Filtros, densidad, subtareas y columnas plegadas. Solo para ti, en este navegador."
      primaria={{ texto: 'Guardar', onClick: guardar }}>
      <Campo etiqueta="Nombre" for="nombre-vista" error={error()}>
        <input id="nombre-vista" class="b-entrada" value={nombre()} placeholder="Mi semana, Solo revisión…" onInput={(e) => setNombre(e.currentTarget.value)}
          onKeyDown={(e) => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); guardar(); } }} />
      </Campo>
    </Hoja>
  );
}

export default function Tablero() {
  const { ui, setUi } = estado;
  const ws = createMemo(() => datos.workspaces().find((w) => w.clave === ui.ws));
  const clave = createMemo(() => (ws() ? { host: ws()!.host, tablero: ws()!.tablero } : undefined),
    undefined, { equals: (a, b) => a?.host === b?.host && a?.tablero === b?.tablero });
  const [def, { refetch }] = createResource(clave, (k) => api.tablero(k.host, k.tablero));
  const columnas = () => (def.error ? [] : def()?.columnas ?? []);
  const visibles = () => columnas().filter((c) => !filtros.f.columnasOcultas.includes(c.id));
  // Al cambiar de tablero, las plegadas que recordaba la vista activa.
  createEffect(on(() => def()?.id, () => { if (def() && !def.error) restaurarPlegadas(columnas()); }));
  const delWs = () => datos.porWs(ui.ws);
  const tarjetas = createMemo(() => {
    const q = filtros.f.busqueda.trim();
    return delWs().filter((t) => (ui.boardHijas || !t.padre) && pasaFiltros(t) && (!q || coincide(q, camposTarjeta(t))));
  });
  const enCol = (col: string) => delWs().filter((t) => t.estado === col && (ui.boardHijas || !t.padre)).length;
  return (
    <div data-tablero style={{ flex: '1', 'min-height': '0', display: 'flex', 'flex-direction': 'column' }}
      onClick={(e) => { if (e.target === e.currentTarget) setUi('sel', null); }}>
      <Show when={ws()} fallback={<div class="tb-vacio-vista">Sin workspace seleccionado.</div>}>
        <BarraTablero columnas={columnas()} delWs={delWs()} hayHijas={delWs().some((t) => !!t.padre)} />
        <Show when={ui.boardModo === 'sesiones'}>
          <Sesiones />
        </Show>
        <Show when={ui.boardModo === 'tarjetas'}>
        <Show when={!def.error} fallback={
          <div class="tb-vacio-vista" style={{ color: 'var(--error-texto)' }}>
            {textoError(def.error)} <button type="button" class="tb-enlace" onClick={() => refetch()}>Reintentar</button>
          </div>}>
          <div class="tb-columnas" onClick={(e) => { if (e.target === e.currentTarget) setUi('sel', null); }}>
            <For each={visibles()}>
              {(c) => {
                const items = createMemo(() => tarjetas().filter((t) => t.estado === c.id));
                const plegada = () => ui.boardPlegadas.includes(c.id);
                return (
                  <Show when={!plegada()} fallback={
                    <div class="tb-tira-col">
                      <button type="button" class="tb-tira" data-columna-plegada={c.id} onClick={() => alternarColumna(c.id)}
                        title={`Desplegar ${c.nombre}`} aria-label={`Desplegar ${c.nombre} · ${items().length}`}>
                        <span class="tb-tira__nombre">{c.nombre} <span class="tb-tira__n">{items().length}</span></span>
                      </button>
                    </div>
                  }>
                    <section class="tb-columna" data-columna={c.id} aria-label={c.nombre}>
                      <div class="tb-columna__cabecera">
                        <button type="button" class="tb-chevron" aria-label={`Plegar ${c.nombre}`} title="Plegar" onClick={() => alternarColumna(c.id)}>▾</button>
                        <Show when={colorColumna(c)}>{(col) => <span class="tb-punto" style={{ background: col() }} />}</Show>
                        <span class="tb-columna__nombre">{c.nombre}</span>
                        <span class="tb-columna__n">{items().length}</span>
                        <span style={{ flex: '1' }} />
                        <button type="button" class="tb-chevron" title="Nueva tarjeta en esta columna" aria-label={`Nueva tarjeta en ${c.nombre}`}
                          onClick={() => setUi('nuevaTarjeta', { repo: ui.boardRepo, col: c.id })}>+</button>
                      </div>
                      <div class="tb-columna__lista" role="listbox" aria-label={`Tarjetas de ${c.nombre}`}
                        onClick={(e) => { if (e.target === e.currentTarget) setUi('sel', null); }}>
                        <For each={items()}>{(t) => <Tarjeta t={t} col={c} columnas={columnas()} />}</For>
                        <Show when={items().length === 0}>
                          <div class="tb-fantasma" data-vacio-columna={c.id}>{enCol(c.id) ? (filtros.f.busqueda.trim() ? 'sin coincidencias' : 'ninguna con estos filtros') : 'sin tarjetas'}</div>
                        </Show>
                        <Show when={/hecho/.test(c.rol ?? c.id) && items().length > 0}>
                          <div class="tb-pie-hecho">{items().length} hechas · <span class="tb-enlace" title="Pronto: pide confirmación con cuántas">archivar las de hace más de 30 d</span></div>
                        </Show>
                      </div>
                    </section>
                  </Show>
                );
              }}
            </For>
          </div>
        </Show>
        </Show>
      </Show>
    </div>
  );
}
