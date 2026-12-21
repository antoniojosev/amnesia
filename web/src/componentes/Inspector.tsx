// Inspector (inventario §3.4): tarjeta abierta o tablero del workspace activo.
import { For, Match, Show, Switch, createMemo, createResource, createSignal, onCleanup, type JSX } from 'solid-js';
import { estado, claveTarjeta, type Superficie } from '../lib/ui';
import { abierta } from '../lib/abierta';
import { GLIFO, datos, hace } from '../lib/datos';
import { api } from '../lib/api';
import type { Columna, Sesion } from '../lib/tipos';
import { yo } from '../lib/yo';
import { permisos } from '../lib/permisos';
import { avisos } from '../lib/avisos';
import { casillasVista, marcarCasilla } from '../lib/spec';
import { abrirSuperficie, alLado } from '../lib/superficies';
import { Boton, Casilla, Estado, Menu, type ItemMenu } from './base';
import { EnLinea } from './Markdown';
import { ChipProp, FilaProp } from './InspectorFilas';
import { textoDiff } from './comunes';
import { fechaCorta } from '../vistas/tarjeta/comun';
import { setAnadiendoSubtarea } from '../vistas/tarjeta/Subtareas';
import { archivar } from './HojaArchivar';
import { cuerpoTrabajar } from '../lib/ramas';
import { arena, estadoArena, ESTADO_ARENA, type EstadoArena } from '../lib/arena';
import { CHECKS, DECISION } from '../lib/prs';
import { prsTarjeta } from '../lib/prsTarjeta';
import { InspectorHilo } from '../vistas/HiloAbierto';
import type { RefTarjeta } from '../lib/ui';
import { fijadas } from '../lib/fijadas';
import { colorPersona } from '../vistas/Tablero';
import { SeguirConHoja } from '../hojas/SeguirCon';
import { CambiarRepoHoja } from '../hojas/CambiarRepo';

/** Ref de un hilo del workspace activo (host + nombre del workspace + id). */
function hilosRef(id: string): RefTarjeta | undefined {
  const w = datos.workspaces().find((x) => x.clave === estado.ui.ws);
  return w ? { host: w.host, tablero: w.nombre, id } : undefined;
}

export default function Inspector() {
  const { ui } = estado;
  return (
    <div class="i-raiz">
      <Switch fallback={<Show when={abierta.ref()} fallback={<InspectorTablero />}><InspectorTarjeta /></Show>}>
        <Match when={ui.vista === 'hilo' && ui.hiloCur}>{(r) => <InspectorHilo r={r()} />}</Match>
        <Match when={ui.vista === 'board' && ui.boardModo === 'sesiones'}>
          <Show when={ui.selHilo ? hilosRef(ui.selHilo) : undefined} keyed fallback={<><div class="i-cabecera"><span class="i-etq">Hilos</span></div><div class="i-cuerpo"><span class="i-vacio-bloque">Selecciona un hilo para ver su detalle.</span></div></>}>
            {(r) => <InspectorHilo r={r} enLista />}
          </Show>
        </Match>
      </Switch>
    </div>
  );
}

// ---- Inspector de la tarjeta (P4 · Q-20): que respire ----
// Arriba, Sesión · Rama · Cierre con la etiqueta encima del valor (sus valores son largos). Debajo, las
// propiedades cortas como filas estilo Linear (R10 opción 3): icono + nombre + valor clicable; las vacías
// «+ añadir» si hay acción o «—» si no; la acción vive dentro de su propiedad (H34).

function Prop(p: { etiqueta: string; children: JSX.Element; accion?: JSX.Element; dato?: string }) {
  return (
    <div class="i-prop" data-prop={p.dato}>
      <span class="i-etq">{p.etiqueta}</span>
      <div class="i-valor">{p.children}</div>
      <Show when={p.accion}><div class="i-accion">{p.accion}</div></Show>
    </div>
  );
}

/** Texto de una casilla con el mismo Markdown seguro que el PR (H04), más ~~tachado~~. */
function TextoCasilla(p: { texto: string }) {
  const partes = () => p.texto.split(/(~~[^~]+~~)/g).filter(Boolean);
  return <For each={partes()}>{(x) => (x.startsWith('~~') && x.endsWith('~~') ? <s><EnLinea texto={x.slice(2, -2)} /></s> : <EnLinea texto={x} />)}</For>;
}

const estadoSesion: Record<Sesion['estado'], string> = {
  preparando: 'preparando', trabajando: 'trabajando', 'te-necesita': 'te necesita', idle: 'quieta', 'falló': 'falló', terminada: 'terminada',
};
const corta = (s: string, n = 28) => (s.length > n ? `…${s.slice(-(n - 1))}` : s);

/** Estado de la arena de la tarjeta seleccionada en el tablero: lo pregunta al daemon igual que la superficie (H37). */
function arenaSeleccion(ref: () => RefTarjeta | null) {
  const [e, { refetch }] = createResource(() => { const r = ref(); return r ? `${r.host}\0${r.tablero}\0${r.id}` : undefined; },
    (k) => { const [h, t, id] = k.split('\0'); return api.entorno(h, t, id).catch(() => undefined); });
  const t = setInterval(() => void refetch(), 8000);
  onCleanup(() => clearInterval(t));
  return { estado: (): EstadoArena => estadoArena(e.latest, undefined), puerto: () => e.latest?.app?.puerto };
}

function InspectorTarjeta() {
  const { ui, setUi } = estado;
  const r = abierta.resumen;
  const r0 = r;
  const d = () => abierta.detalle.latest;
  const cur = () => abierta.ref()!;
  const enTablero = () => ui.vista === 'board';
  const specs = () => d()?.spec ?? [];
  const ultimaSpec = () => specs().at(-1);
  const casillas = createMemo(() => (abierta.ref() ? casillasVista(abierta.ref()!, specs()) : []));
  const hechas = () => casillas().filter((c) => c.marcada).length;
  const columna = () => abierta.columnas().find((c) => c.id === r()?.estado);
  const enRevision = () => /revisi[oó]n|review/i.test(columna()?.rol ?? r()?.estado ?? '');
  const dormido = () => !!r()?.gris;
  const cambio = () => {
    const s = r()?.sesion, v = ultimaSpec()?.version ?? r()?.spec_version ?? 0;
    return !!s && s.spec_vista > 0 && s.spec_vista < v;
  };
  const repo = () => d()?.repos?.at(-1);
  const sesion = () => r()?.sesion;
  const permiso = () => { const s = sesion(); return s?.terminal ? permisos.deTerminal(cur().host, s.terminal) : undefined; };
  const viva = () => { const e = sesion()?.estado; return !!e && e !== 'terminada' && e !== 'falló'; };
  // Spec visible en el centro (superficie o «al lado»): el bloque del Inspector se pliega (H04).
  const specVisible = () => !enTablero() && (ui.superficie === 'spec' || (ui.lado === 'spec' && alLado()));

  const [ocupado, setOcupado] = createSignal(false);
  const [err, setErr] = createSignal('');
  async function trabajar() {
    if (ocupado()) return;
    setOcupado(true); setErr('');
    try {
      const res = await api.trabajar(cur().host, cur().tablero, cur().id, cuerpoTrabajar(d()));
      if (!enTablero()) estado.fijarActivo(); // trabajar en la tarjeta la fija (como editar en VS Code)
      setUi('termActiva', claveTarjeta(cur()), res.terminal);
      if (enTablero()) abrirSel();
      setUi({ superficie: 'terminal', termTick: ui.termTick + 1 });
      void abierta.refetch();
    } catch (e) { setErr(e instanceof Error ? e.message : String(e)); } finally { setOcupado(false); }
  }
  const abrirSel = () => { const r = r0(); if (r) estado.abrirTarjeta(cur(), r.ws); };
  const ir = (sup: Superficie) => { if (enTablero()) abrirSel(); abrirSuperficie(sup); };
  const verTerminal = () => { if (enTablero()) abrirSel(); if (sesion()?.terminal) setUi('termActiva', claveTarjeta(cur()), sesion()!.terminal); setUi('superficie', 'terminal'); };

  const textoSesion = () => {
    const s = sesion();
    if (!s) return 'sin sesión';
    if (permiso()) return `${s.agente} · pide permiso · ${hace(permiso()!.fecha).replace('hace ', '')}`;
    return `${s.agente} · ${s.estado === 'te-necesita' ? (s.necesita === 'pregunta' ? 'pregunta' : 'te necesita') : estadoSesion[s.estado]}`;
  };
  const glifo = () => GLIFO[r()?.ag ?? 'none'];

  const cierre = () => {
    const c = d()?.cierre;
    const e = [...(d()?.bitacora ?? [])].reverse().find((x) => x.autor.id.startsWith('cierre:'));
    return { c, e };
  };
  const fallo = () => cierre().c === 'falló';
  const carpeta = () => datos.workspaces().find((w) => w.clave === r()?.ws)?.carpetaContexto ?? '';
  const alternarContexto = async () => {
    try { await api.campo(cur().host, cur().tablero, cur().id, 'sin_contexto', !d()?.sin_contexto); void abierta.refetch(); } catch { /* queda como estaba */ }
  };

  // Arena de una sola fuente (H37): la tarjeta abierta sigue el store; la seleccionada en el tablero
  // pregunta al daemon por la suya. El puerto solo se enseña aquí.
  const sel = arenaSeleccion(() => (enTablero() ? abierta.ref() : null));
  const estArena = (): EstadoArena => (enTablero() ? sel.estado() : arena.estado());
  const puertoArena = () => (enTablero() ? sel.puerto() : arena.entorno()?.app?.puerto) || r()?.puerto;

  const mover = async (col: Columna) => {
    setErr('');
    try { await api.mover(cur().host, cur().tablero, cur().id, col.id); abierta.refetch(); } catch (e) { setErr(e instanceof Error ? e.message : 'no se pudo mover'); }
  };
  let botonMas!: HTMLButtonElement;
  const [mas, setMas] = createSignal(false);
  const [seguir, setSeguir] = createSignal(false);
  const [cambiarRepo, setCambiarRepo] = createSignal(false);
  const itemsMas = (): ItemMenu[] => [
    { texto: 'Seguir con…', derecha: 'relevo', deshabilitado: dormido(), onClick: () => setSeguir(true) },
    { texto: 'Cambiar de repo…', derecha: 'traspaso', deshabilitado: dormido(), onClick: () => setCambiarRepo(true) },
    { texto: 'Nueva subtarea…', onClick: () => { if (enTablero()) abrirSel(); setAnadiendoSubtarea(true); } },
    { texto: fijadas.es(cur()) ? 'Quitar de fijadas' : 'Fijar', derecha: '★', onClick: () => fijadas.alternar(cur()) },
    { texto: 'Copiar amnesia open', derecha: 'cli', onClick: () => void copiar(`amnesia open ${cur().id}`) },
    { texto: 'Archivar…', separadorAntes: true, onClick: () => archivar(cur()) },
    { texto: 'Borrar rama y worktree…', destructivo: true, deshabilitado: true },
  ];

  const responsable = () => d()?.responsable || r()!.responsable || '';
  const pr = () => prsTarjeta.principal();
  const otrosPR = () => prsTarjeta.todos().filter((x) => x !== pr());

  return (
    <Show when={r()}>
      <div class="i-cabecera">
        <Estado pequeno={enTablero()} columnas={abierta.columnas()} actual={r()!.estado} onCambiar={(c) => void mover(c)} onArchivar={() => archivar(cur())}
          abierto={ui.moverAbierto} onAbierto={(v) => setUi('moverAbierto', v)} />
        {/* En el tablero el Inspector no identifica (H36): Abrir y Trabajar junto a la píldora. */}
        <Show when={enTablero()} fallback={<span class="i-meta" title={d()?.estado_desde}>{dormido() ? 'host dormido' : hace(d()?.estado_desde)}</span>}>
          <span class="i-cabecera__acciones" data-inspector-seleccion>
            <Boton pequeno variante="primaria" atajo="↵" data-abrir-sel onClick={abrirSel}>Abrir</Boton>
            <Show when={!viva() && !dormido()}><Boton pequeno title="Trabajar (t)" data-trabajar-sel cargando={ocupado() && 'Abriendo'} onClick={() => void trabajar()}>{fallo() ? 'Reintentar' : sesion() ? 'Retomar' : 'Trabajar'}</Boton></Show>
          </span>
        </Show>
        <span style={{ flex: '1' }} />
        <button ref={botonMas} type="button" class="b-boton b-boton--mas" aria-label="Más acciones de la tarjeta" aria-haspopup="menu" aria-expanded={mas()} data-mas-tarjeta onClick={() => setMas(!mas())}>···</button>
        <Show when={mas()}><Menu ancla={botonMas} items={itemsMas()} onCerrar={() => setMas(false)} alinear="derecha" minAncho={240} /></Show>
        <Show when={seguir()}>
          <SeguirConHoja destino={{ tipo: 'tarjeta', host: cur().host, tablero: cur().tablero, id: cur().id, nombre: d()?.titulo || cur().id }} onCerrar={() => setSeguir(false)} />
        </Show>
        <Show when={cambiarRepo()}>
          <CambiarRepoHoja destino={{ host: cur().host, tablero: cur().tablero, id: cur().id, nombre: d()?.titulo || cur().id, repoActual: repo()?.repo }} onCerrar={() => setCambiarRepo(false)} />
        </Show>
      </div>

      <div class="i-cuerpo" classList={{ 'i-bloques--dormido': dormido() }}>
        <Show when={!enTablero()}>
          <div data-inspector-titulo class="i-titulo-prueba">
            <div class="i-titulo-prueba__nombre">{r()!.titulo}</div>
            <div class="i-mono i-sub i-titulo-prueba__ruta">{cur().id}{r()!.repo ? ` · ${r()!.repo}` : ''}</div>
          </div>
        </Show>

        <Show when={cambio()}>
          <div class="i-aviso" data-spec-cambio>
            <span class="i-aviso__punto">●</span>
            <span>La spec cambió a v{ultimaSpec()?.version} mientras la sesión trabajaba con v{sesion()?.spec_vista}. Se le avisó al agente; lo lee en su siguiente mensaje.</span>
          </div>
        </Show>
        <Show when={err()}><div class="i-aviso i-aviso--error">{err()}</div></Show>

        {/* H03: un solo «Trabajar» primario, el de la Terminal; aquí es un enlace de acción. */}
        <Prop etiqueta="Sesión" dato="sesion" accion={
          <Switch>
            <Match when={dormido()}>{null}</Match>
            <Match when={permiso()}><Boton variante="primaria" class="i-boton-accion" data-decidir-inspector onClick={() => permisos.mostrar(permiso()!.id)}>Decidir</Boton></Match>
            <Match when={sesion()?.estado === 'te-necesita'}><Boton class="i-boton-accion" onClick={verTerminal}>Responder</Boton></Match>
            <Match when={!viva() && !enTablero() && !fallo()}>
              <button type="button" class="i-enlace-accion" data-retomar disabled={ocupado()} onClick={() => void trabajar()}>
                {ocupado() ? 'Abriendo…' : `${sesion() ? 'Retomar' : 'Trabajar'} ↗`}
              </button>
            </Match>
          </Switch>
        }>
          <span class="i-sesion" classList={{ 'i-sesion--atencion': !!permiso() || sesion()?.estado === 'te-necesita', 'i-sesion--vacia': !sesion() }}>
            <span class="i-sesion__glifo" style={{ color: glifo()[1] }}>{glifo()[0]}</span>
            <span>{textoSesion()}</span>
            <Show when={sesion() && viva() && !permiso()}><span class="i-meta">{hace(sesion()!.desde).replace('hace ', '')}</span></Show>
          </span>
        </Prop>

        <Prop etiqueta="Rama" dato="rama">
          <Show when={repo()?.rama} fallback={<span class="i-vacio">sin rama</span>}>
            <span class="i-mono" title={repo()!.rama} style={{ color: 'var(--texto)' }}>{corta(repo()!.rama!)}</span>
            <span class="i-mono i-sub">← {repo()!.base ?? 'main'}<Show when={textoDiff(r()?.diff)}> · {textoDiff(r()?.diff)}</Show></span>
          </Show>
        </Prop>

        <Show when={enRevision()}>
          <Prop etiqueta="Revisión" dato="revision">
            <span style={{ color: r()!.casillas_pendientes > 0 ? 'var(--atencion-texto)' : 'var(--texto-meta)' }}>
              {r()!.casillas_pendientes > 0 ? `${r()!.casillas_pendientes} casilla${r()!.casillas_pendientes === 1 ? '' : 's'} sin marcar · ` : ''}
              {(d()?.espera_a ?? []).length ? `espera a ${d()!.espera_a!.join(', ')} ${hace(d()?.estado_desde).replace('hace', 'desde hace')}` : `en revisión ${hace(d()?.estado_desde)}`}
            </span>
          </Prop>
        </Show>

        <Prop etiqueta="Cierre" dato="cierre" accion={fallo() && !dormido()
          ? <Boton class="i-boton-accion" data-reintentar cargando={ocupado() && 'Abriendo'} onClick={() => void trabajar()}>Reintentar</Boton> : undefined}>
          <Switch fallback={<span class="i-vacio">sin cierre{viva() ? ' · la sesión sigue viva' : ''}</span>}>
            <Match when={cierre().c === 'hecho'}>
              <span><span style={{ color: 'var(--ok)' }}>✓ hecho</span><span class="i-meta"> · {cierre().e ? fechaCorta(cierre().e!.ts) : ''}</span></span>
              <Show when={cierre().e?.texto}><p class="i-texto">{cierre().e!.texto}</p></Show>
            </Match>
            <Match when={fallo()}>
              <span style={{ color: 'var(--error)' }}>✕ falló<span class="i-meta"> · {cierre().e ? fechaCorta(cierre().e!.ts) : ''}</span></span>
            </Match>
            <Match when={cierre().c === 'pendiente'}><span style={{ color: 'var(--atencion-texto)' }}>pendiente</span></Match>
          </Switch>
        </Prop>

        <div class="i-sep" />

        <div class="i-filas">
          <FilaProp icono="◯" nombre="Responsable" dato="responsable">
            <Show when={responsable()} fallback={<span class="i-vacio">—</span>}>
              <ChipProp>
                <span class="i-avatar" style={{ background: colorPersona(responsable()) }}>{responsable().slice(0, 1).toUpperCase()}</span>
                {responsable() === yo() ? 'tú' : responsable()}
              </ChipProp>
            </Show>
          </FilaProp>
          <FilaProp icono="↳" nombre="Subtareas" dato="subtareas">
            <Show when={(r()!.hijas ?? 0) > 0} fallback={
              <Show when={!dormido()} fallback={<span class="i-vacio">—</span>}>
                <ChipProp vacio etiqueta="Añadir subtarea" onClick={() => { if (enTablero()) abrirSel(); setAnadiendoSubtarea(true); }}>+ añadir</ChipProp>
              </Show>
            }>
              <ChipProp><span class="i-mono">{r()!.hijas_hechas ?? 0}/{r()!.hijas}</span></ChipProp>
            </Show>
          </FilaProp>
          {/* H05 · H45: el PR a main (o el último) con su base y decisión; sin número no hay decisión. */}
          <FilaProp icono="⇄" nombre="PR" dato="pr" title={prsTarjeta.avisos().join('\n') || undefined}>
            <Show when={pr()} fallback={
              <Show when={!dormido()} fallback={<span class="i-vacio">—</span>}>
                <ChipProp vacio etiqueta="Crear PR" onClick={() => ir('pr')}>+ crear</ChipProp>
              </Show>
            }>{(x) => (
              <>
                <ChipProp onClick={() => ir('pr')} data-pr-estado={x().checks} title={x().checks ? CHECKS[x().checks!][2] : undefined}>
                  <Show when={x().checks && x().checks !== 'ninguno'}><span style={{ color: CHECKS[x().checks!][1] }}>{CHECKS[x().checks!][0]}</span></Show>
                  <span class="i-mono">#{x().numero}</span>
                  <span class="i-chip__meta">→ {x().base}<Show when={x().estado && x().estado !== 'abierto'}> · {x().estado}</Show><Show when={x().decision !== undefined && x().estado !== 'fusionado' && x().estado !== 'cerrado'}> · {DECISION[x().decision ?? '']?.texto}</Show></span>
                </ChipProp>
                <Show when={otrosPR().length}>
                  <span class="i-meta" title={otrosPR().map((y) => `${y.repo || 'repo'} #${y.numero} → ${y.base}${y.estado ? ` · ${y.estado}` : ''}`).join('\n')}>y {otrosPR().length} más</span>
                </Show>
              </>
            )}</Show>
          </FilaProp>
          <FilaProp icono="▶" nombre="Arena" dato="arena" accion={['sin-arena', 'apagada'].includes(estArena()) && !dormido()
            ? <button type="button" class="i-enlace-accion i-enlace-accion--fila" data-inspector-levantar onClick={() => { if (enTablero()) abrirSel(); void arena.levantar(); ir('nav'); }}>Levantar</button> : undefined}>
            <ChipProp onClick={() => ir('nav')} vacio={['sin-arena', 'sin-receta'].includes(estArena())} data-arena-inspector={estArena()} etiqueta="Abrir la arena">
              <span style={{ color: ['sin-arena', 'sin-receta'].includes(estArena()) ? 'var(--texto-meta)' : ESTADO_ARENA[estArena()].color }}>
                {ESTADO_ARENA[estArena()].texto}{estArena() === 'lista' && puertoArena() ? ` · :${puertoArena()}` : ''}
              </span>
            </ChipProp>
          </FilaProp>
          <FilaProp icono="◫" nombre="Contexto" dato="contexto" title={!carpeta() ? 'El workspace no tiene carpeta de contexto' : d()?.sin_contexto
            ? `Esta tarjeta no hereda la carpeta de contexto (${carpeta()}). Clic para heredarla en las próximas sesiones.`
            : `Las sesiones de esta tarjeta heredan ${carpeta()}. Clic para apagarlo solo en esta tarjeta.`}>
            <Show when={carpeta()} fallback={<span class="i-vacio">—</span>}>
              <button type="button" class="i-chip" classList={{ 'i-chip--on': !d()?.sin_contexto, 'i-chip--vacio': !!d()?.sin_contexto }} data-alternar-contexto
                role="switch" aria-checked={!d()?.sin_contexto} aria-label="Heredar la carpeta de contexto" onClick={() => void alternarContexto()}>
                {d()?.sin_contexto ? 'sin contexto' : `${carpeta().split('/').filter(Boolean).pop()} ✓`}
              </button>
            </Show>
          </FilaProp>
          <FilaProp icono="⇡" nombre="Despliegue" dato="despliegue">
            {d()?.despliegue?.prod ? <ChipProp>prod · {d()!.despliegue.prod}</ChipProp> : d()?.despliegue?.qa ? <ChipProp>qa · {d()!.despliegue.qa}</ChipProp> : <span class="i-vacio">—</span>}
          </FilaProp>
        </div>

        <div class="i-sep" />

        <div class="i-spec" data-spec-inspector classList={{ 'i-spec--plegada': specVisible() }}>
          <div class="i-titulo">
            <span class="i-etq">Spec{ultimaSpec() ? ` v${ultimaSpec()!.version}` : ''}</span>
            <span class="i-mono i-spec__cuenta" classList={{ 'i-spec__cuenta--ok': !!casillas().length && hechas() === casillas().length }}>
              {casillas().length ? `· ${hechas()}/${casillas().length}` : ''}
            </span>
            <span style={{ flex: '1' }} />
            <Show when={specVisible()} fallback={<button type="button" class="i-enlace-accion i-enlace-accion--fila" data-editar-spec onClick={() => ir('spec')}>editar</button>}>
              <span class="i-meta">{ui.superficie === 'spec' ? 'abierta' : 'abierta al lado'}</span>
            </Show>
          </div>
          <Show when={!specVisible()}>
            <Show when={casillas().length} fallback={<span class="i-vacio">{ultimaSpec() ? 'sin casillas' : 'sin spec todavía'}</span>}>
              <div class="i-casillas">
                <For each={casillas()}>{(c, i) => (
                  <Casilla texto={<TextoCasilla texto={c.texto} />} estado={c.estado} soloLectura={dormido()} title={c.texto}
                    meta={c.estado === 'cambiada' ? `${c.novedad === 'nueva' ? 'nueva' : 'cambiada'} en v${ultimaSpec()!.version}` : undefined}
                    onClick={() => void marcarCasilla(cur(), i(), !c.marcada)} />
                )}</For>
              </div>
            </Show>
            <span class="i-nota">Marcar aquí escribe en la bitácora.</span>
          </Show>
        </div>
        <div class="i-titulo" data-bitacora-inspector>
          <span class="i-etq">Bitácora</span>
          <span style={{ flex: '1' }} />
          <Show when={ui.superficie === 'log' || ui.lado === 'log'} fallback={<button type="button" class="i-enlace-accion i-enlace-accion--fila" data-abrir-bitacora onClick={() => ir('log')}>abrir</button>}>
            <span class="i-meta">abierta</span>
          </Show>
        </div>

        <Show when={dormido()}>
          <div class="i-sep" />
          <div class="i-prop" data-host-dormido>
            <span class="i-etq">{cur().host} dormido</span>
            <p class="i-texto">Lo que ves es lo último que se supo. Spec y bitácora se pueden leer; el borrador se publicará al despertar.</p>
            <div class="i-accion"><Boton pequeno onClick={() => void api.despertar(cur().host).catch(() => {})}>Despertar host</Boton></div>
          </div>
        </Show>
      </div>
    </Show>
  );
}

async function copiar(texto: string) {
  try { await navigator.clipboard.writeText(texto); avisos.avisar({ glifo: '✓', texto: `Copiado: ${texto}` }); } catch { avisos.avisar({ glifo: '✕', texto: 'No se pudo copiar' }); }
}

/** Inspector del tablero sin selección (H17 opción a): no repite columnas ni el workspace. */
function InspectorTablero() {
  let bMas!: HTMLButtonElement;
  const [mas, setMas] = createSignal(false);
  const items = (): ItemMenu[] => [{ texto: 'Editar tablero…', derecha: 'pronto', deshabilitado: true }];
  return (
    <>
      <div class="i-cabecera">
        <span class="i-etq">Tablero</span>
        <span style={{ flex: '1' }} />
        <button ref={bMas} type="button" class="b-boton b-boton--mas" aria-label="Más acciones del tablero" aria-haspopup="menu" aria-expanded={mas()} data-mas-tablero onClick={() => setMas(!mas())}>···</button>
        <Show when={mas()}><Menu ancla={bMas} items={items()} onCerrar={() => setMas(false)} alinear="derecha" minAncho={220} /></Show>
      </div>
      <div class="i-cuerpo">
        <span class="i-vacio-bloque" data-inspector-tablero>Selecciona una tarjeta para ver su detalle.</span>
      </div>
    </>
  );
}
