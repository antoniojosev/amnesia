// Hilo abierto en un tab (tarjeta con tipo hilo): misma cabecera y superficies que la tarjeta, sin spec ni
// columna. Su inspector (InspectorHilo) muestra el estado abierto · terminado · confirmado · archivado, la
// sesión, la rama actual (o «Rama propia…»), el cierre de la IA y la lista de sesiones. «Convertir en
// tarjeta…» siempre está: si el repo no tiene tablero, el daemon crea el primero.
import { For, Match, Show, Switch, createMemo, createResource, createSignal, onCleanup } from 'solid-js';
import { estado, claveTarjeta, type RefTarjeta } from '../lib/ui';
import { datos, hace } from '../lib/datos';
import { api, type HiloVista } from '../lib/api';
import { carpetaHilo, claveHilo, estadoHilo, glifoHilo, hilos, nombreHilo } from '../lib/hilos';
import { terminales as sensorTerminales, claveTerminal, glifoTerminal } from '../lib/terminales';
import { ChipProp, FilaProp } from '../componentes/InspectorFilas';
import { avisos } from '../lib/avisos';
import Xterm from '../componentes/Xterm';
import { Boton, Menu, type ItemMenu } from '../componentes/base';
import Hoja, { Campo } from '../componentes/base/Hoja';
import { Pestana, Vacio, fechaCorta } from './tarjeta/comun';
import { SeguirConHoja } from '../hojas/SeguirCon';
import { textoError } from './partes/acciones';
import { textoDiff } from '../componentes/comunes';
import { SuperficiePR } from './tarjeta/PR';
import Archivos from './tarjeta/Archivos';
import Git from './tarjeta/Git';
import { destinoDe } from '../lib/destinos';

const REFRESCO_MS = 5000;
const ESTADOS: Record<string, { texto: string; color: string }> = {
  abierto: { texto: 'abierto', color: 'var(--trabajando)' }, terminado: { texto: 'terminado', color: 'var(--otro)' },
  confirmado: { texto: 'confirmado', color: 'var(--ok)' }, archivado: { texto: 'archivado', color: 'var(--texto-meta)' },
};

/** Detalle del hilo con sus sesiones, refrescado mientras se mira. */
function usarHilo(ref: () => RefTarjeta | null) {
  const [d, { refetch }] = createResource(() => { const r = ref(); return r ? `${r.host}\0${r.tablero}\0${r.id}` : undefined; }, (k) => {
    const [h, w, id] = k.split('\0');
    return api.hilo(h, w, id).catch(() => hilos.porId(id));
  });
  const t = setInterval(() => void refetch(), REFRESCO_MS);
  onCleanup(() => clearInterval(t));
  const hilo = () => d.latest ?? (ref() ? hilos.porId(ref()!.id) : undefined);
  return { hilo, refetch };
}

/** H08: la sesión está viva en el daemon pero no hay pestaña suya aquí (corre fuera de amnesia). */
const fueraDeAqui = (h: HiloVista) => h.vivas > 0 && !h.terminal && !(h.sesiones_lista ?? []).some((s) => s.viva && s.terminal);

/** Ruta de la cabecera (H33): «▦ repo · clave», o «⌂ carpeta · clave» si no hay repo. */
function RutaHilo(p: { h: HiloVista; color?: string }) {
  return (
    <span class="tj-cabecera__ruta" title={p.h.repo ? undefined : p.h.carpeta || undefined}>
      {p.h.repo ? `▦ ${p.h.repo}` : carpetaHilo(p.h) ? `⌂ ${carpetaHilo(p.h)}` : '▦ sin repo'} · <span style={{ color: p.color ?? 'var(--texto-2)', 'font-weight': '600' }}>{claveHilo(p.h)}</span>
    </span>
  );
}

const [convertir, setConvertir] = createSignal<{ ref: RefTarjeta; h: HiloVista } | null>(null);
export { setConvertir };

export default function HiloAbierto() {
  const { ui, setUi } = estado;
  const ref = () => ui.hiloCur;
  const { hilo } = usarHilo(ref);
  const w = () => datos.workspaces().find((x) => x.clave === ui.ws);
  const [sup, setSup] = createSignal<'terminal' | 'files' | 'git' | 'pr'>('terminal');
  // Terminales del hilo: las de sus sesiones vivas (o la última conocida).
  const terminales = createMemo(() => {
    const h = hilo();
    if (!h) return [] as { id: string; nombre: string; viva: boolean }[];
    const l = (h.sesiones_lista ?? []).filter((s) => s.terminal && s.viva).map((s, i) => ({ id: s.terminal!, nombre: `${s.agente} #${i + 1}`, viva: true }));
    if (!l.length && h.terminal) l.push({ id: h.terminal, nombre: h.ultimo_agente || 'sesión', viva: true });
    return l;
  });
  const clave = () => (ref() ? claveTarjeta(ref()!) : '');
  const activa = () => {
    const a = ui.termActiva[clave()];
    return terminales().find((t) => t.id === a)?.id ?? terminales()[0]?.id;
  };
  // ◐ solo si el sensor dice que el agente trabaja (H08); sin sensor, el glifo neutro.
  const glifoTab = (id: string) => glifoTerminal(sensorTerminales.lista().find((t) => t.clave === claveTerminal(ref()!.host, id)));
  const SEG: ['terminal' | 'files' | 'git' | 'pr', string][] = [['terminal', 'Terminal'], ['files', 'Archivos'], ['git', 'Git'], ['pr', 'PR']];
  const cuenta = (k: string) => (k === 'terminal' ? (terminales().length ? String(terminales().length) : '') : k === 'pr' && (hilo()?.pr ?? 0) > 0 ? '1' : '');

  return (
    <div data-hilo-abierto style={{ flex: '1', 'min-height': '0', display: 'flex', 'flex-direction': 'column' }}>
      <Show when={hilo()} fallback={<Vacio>Cargando el hilo…</Vacio>}>
        {(h) => (
          <>
            <div class="tj-cabecera">
              <span class="tj-cabecera__titulo">
                <RutaHilo h={h()} color={w()?.color} />
                <span class="tj-cabecera__nombre" title={h().nombre}>{nombreHilo(h()) || 'sin nombre todavía'}</span>
              </span>
              <span class="tj-segmentos">
                <For each={SEG}>{([k, n]) => (
                  <span class="tj-segmento" data-segmento={k} classList={{ 'tj-segmento--on': sup() === k }} onClick={() => setSup(k)}>
                    {n}<Show when={cuenta(k)}><span class="tj-segmento__n">{cuenta(k)}</span></Show>
                  </span>
                )}</For>
              </span>
              <span class="tj-cabecera__der" />
            </div>
            <Switch>
              <Match when={sup() === 'terminal'}>
                <div style={{ flex: '1', 'min-height': '0', margin: '0 12px 12px', display: 'flex', 'flex-direction': 'column', background: 'var(--fondo-hondo)', border: '1px solid var(--borde)', 'border-radius': 'var(--r-panel)', overflow: 'hidden' }}>
                  <div style={{ height: '36px', flex: 'none', display: 'flex', 'align-items': 'center', gap: '4px', padding: '0 6px', 'border-bottom': '1px solid var(--borde)' }}>
                    <For each={terminales()}>{(t) => (
                      <Pestana pildora activa={t.id === activa()} onClick={() => setUi('termActiva', clave(), t.id)}>
                        <span style={{ font: 'var(--m-meta)', color: glifoTab(t.id).color }} title={glifoTab(t.id).titulo}>{glifoTab(t.id).g}</span><span>{t.nombre}</span>
                      </Pestana>
                    )}</For>
                  </div>
                  <Show when={activa()} fallback={
                    <div class="tj-sin-sesion" data-hilo-fuera={fueraDeAqui(h()) ? '' : undefined}>
                      <Show when={fueraDeAqui(h())} fallback={<>
                        <div style={{ color: 'var(--texto-2)' }}>Este hilo no tiene una sesión viva.</div>
                        <div style={{ font: 'var(--m-base)', color: 'var(--texto-meta)' }}>{h().ultima?.texto || h().resumen || 'sin resumen'}</div>
                      </>}>
                        <div style={{ color: 'var(--texto-2)' }}>La sesión de este hilo corre fuera de esta terminal.</div>
                        <div style={{ font: 'var(--m-base)', color: 'var(--texto-meta)' }}>
                          {h().ultima?.agente || h().ultimo_agente || 'agente'} · trabajando{h().ultima?.cuando ? ` · desde ${hace(h().ultima!.cuando)}` : ''}
                        </div>
                      </Show>
                      <Show when={ref()}>{(r) => <SeguirBoton r={r()} h={h()} />}</Show>
                    </div>
                  }>
                    {(id) => <Xterm host={ref()!.host} id={id()} fondo="var(--fondo-hondo)" pad="12px 18px 16px"
                      destino={destinoDe({ ...ref()!, hilo: true }, setSup)} />}
                  </Show>
                </div>
              </Match>
              <Match when={sup() === 'pr' && ref()} keyed>{(r) => <SuperficiePR sujeto={{ tipo: 'hilo', host: r.host, ws: r.tablero, id: h().id }} />}</Match>
              {/* Archivos y Git de la carpeta donde trabaja el hilo (la raíz de su repo). */}
              <Match when={sup() === 'files' && ref()} keyed>{(r) => <Archivos sujeto={{ ...r, hilo: true }} />}</Match>
              <Match when={sup() === 'git' && ref()} keyed>{(r) => <Git sujeto={{ ...r, hilo: true }} />}</Match>
              <Match when={true}>
                <Vacio sub="Abre el hilo desde su workspace.">Este hilo no se puede mostrar aquí</Vacio>
              </Match>
            </Switch>
          </>
        )}
      </Show>
    </div>
  );
}

function SeguirBoton(p: { r: RefTarjeta; h: HiloVista }) {
  const [abierto, setAbierto] = createSignal(false);
  return (
    <>
      <Boton variante="primaria" onClick={() => setAbierto(true)} style={{ 'margin-top': '4px' }}>Seguir con…</Boton>
      <Show when={abierto()}>
        <SeguirConHoja destino={{ tipo: 'hilo', host: p.r.host, ws: p.r.tablero, id: p.h.id, nombre: nombreHilo(p.h) }} onCerrar={() => setAbierto(false)} />
      </Show>
    </>
  );
}

/** Inspector del hilo (tab abierto o fila elegida en Sesiones). */
export function InspectorHilo(p: { r: RefTarjeta; enLista?: boolean }) {
  const { hilo, refetch } = usarHilo(() => p.r);
  const [err, setErr] = createSignal('');
  const [ocupado, setOcupado] = createSignal(false);
  const [mas, setMas] = createSignal(false);
  const [menuEstado, setMenuEstado] = createSignal(false);
  const [seguir, setSeguir] = createSignal(false);
  const [unir, setUnir] = createSignal(false);
  let bMas!: HTMLButtonElement, bEstado!: HTMLButtonElement;
  const est = () => (hilo() ? estadoHilo(hilo()!) : 'abierto');
  const correr = async (f: () => Promise<unknown>, ok?: string) => {
    if (ocupado()) return;
    setOcupado(true); setErr('');
    try { await f(); if (ok) avisos.avisar({ glifo: '✓', texto: ok }); void refetch(); hilos.refrescar(); } catch (e) { setErr(textoError(e)); } finally { setOcupado(false); }
  };
  const confirmar = () => correr(() => api.confirmarHilo(p.r.host, p.r.tablero, p.r.id), 'Hilo confirmado');
  const reabrir = () => correr(() => api.reabrirHilo(p.r.host, p.r.tablero, p.r.id), 'Hilo reabierto');
  const ramaPropia = () => correr(() => api.ramaPropiaHilo(p.r.host, p.r.tablero, p.r.id), 'Rama propia creada: las sesiones nuevas van ahí');
  const itemsEstado = (): ItemMenu[] => [
    { texto: 'abierto', activo: est() === 'abierto', onClick: () => void reabrir(), deshabilitado: est() === 'abierto' },
    { texto: 'terminado', derecha: 'lo dice la IA', activo: est() === 'terminado', deshabilitado: true },
    { texto: 'confirmado', derecha: 'tú', activo: est() === 'confirmado', onClick: () => void confirmar(), deshabilitado: est() === 'confirmado' },
  ];
  const itemsMas = (): ItemMenu[] => [
    { texto: 'Seguir con…', derecha: 'relevo', onClick: () => setSeguir(true) },
    // Solo un hilo creado solo, con una única sesión, se une a otro (la sesión es la suya).
    { texto: hilo()?.propuesta ? `Unir a «${nombreHilo(hilo()!.propuesta!.hilo)}»…` : 'Unir a…', deshabilitado: !sesionUnible(), onClick: () => setUnir(true) },
    { texto: 'Archivar', separadorAntes: true, onClick: () => void correr(() => api.cerrarHilo(p.r.host, p.r.tablero, p.r.id), 'Hilo archivado') },
  ];
  const sesionUnible = () => { const h = hilo(); return h && h.auto && h.sesiones === 1 ? h.sesion || h.propuesta?.sesion || '' : ''; };
  const itemsUnir = (): ItemMenu[] => hilos.lista().filter((x) => x.id !== p.r.id && estadoHilo(x) === 'abierto').map((x) => ({
    texto: `${claveHilo(x)} · ${nombreHilo(x)}`, derecha: x.id === hilo()?.propuesta?.hilo.id ? 'se parece' : undefined,
    onClick: () => void correr(() => api.unirSesionAHilo(p.r.host, p.r.tablero, sesionUnible(), x.id), `Unido a ${claveHilo(x)}`),
  }));
  const vivas = () => (hilo()?.sesiones_lista ?? []).filter((s) => s.viva);
  const ramaPropiaPosible = () => !hilo()?.rama || hilo()!.rama === 'main' || hilo()!.rama === 'master';
  const textoSesionHilo = (h: HiloVista) => {
    if (h.vivas <= 0) return 'sin sesión viva';
    const ag = h.ultima?.agente || h.ultimo_agente || 'agente';
    return fueraDeAqui(h) ? `${ag} · trabajando · fuera de amnesia` : `${ag} · ${h.ultima?.texto || 'trabajando'}`;
  };
  return (
    <Show when={hilo()} fallback={<div class="i-cuerpo"><span class="i-vacio">cargando…</span></div>}>
      {(h) => (
        <>
          <div class="i-cabecera">
            <button ref={bEstado} type="button" class="b-estado" data-estado-hilo={est()} onClick={() => setMenuEstado(!menuEstado())}>
              <span class="b-estado__punto" style={{ background: ESTADOS[est()].color }} />{ESTADOS[est()].texto}<span class="b-estado__flecha">▾</span>
            </button>
            <Show when={menuEstado()}><Menu ancla={bEstado} items={itemsEstado()} onCerrar={() => setMenuEstado(false)} minAncho={200} /></Show>
            <span class="i-meta">{hace(h().actualizado || h().creado)}</span>
            <span style={{ flex: '1' }} />
            <button ref={bMas} type="button" class="b-boton b-boton--mas" aria-label="Más acciones del hilo" data-mas-hilo onClick={() => setMas(!mas())}>···</button>
            <Show when={mas()}><Menu ancla={bMas} items={itemsMas()} onCerrar={() => setMas(false)} alinear="derecha" minAncho={240} /></Show>
            <Show when={unir()}><Menu ancla={bMas} items={itemsUnir().length ? itemsUnir() : [{ texto: 'No hay otros hilos abiertos', deshabilitado: true }]} onCerrar={() => setUnir(false)} alinear="derecha" minAncho={300} /></Show>
            <Show when={seguir()}>
              <SeguirConHoja destino={{ tipo: 'hilo', host: p.r.host, ws: p.r.tablero, id: h().id, nombre: nombreHilo(h()) }} onCerrar={() => setSeguir(false)} />
            </Show>
          </div>
          <div class="i-cuerpo">
            <Show when={!p.enLista}>
              <div data-inspector-titulo class="i-titulo-prueba">
                <div style={{ font: '600 13px/1.4 var(--sans)', color: 'var(--texto)' }}>{nombreHilo(h()) || 'sin nombre todavía'}</div>
                <div class="i-mono i-sub" style={{ 'font-size': '11px', 'margin-top': '3px' }}>{claveHilo(h())}</div>
              </div>
            </Show>
            <Show when={p.enLista}>
              <div class="i-seleccion" data-inspector-seleccion>
                <span class="i-mono i-sub i-titulo-prueba__ruta">{h().repo ? `▦ ${h().repo}` : carpetaHilo(h()) ? `⌂ ${carpetaHilo(h())}` : '▦ sin repo'} · {claveHilo(h())}</span>
                <span class="i-seleccion__titulo" title={h().nombre}>{nombreHilo(h()) || 'sin nombre todavía'}</span>
                <div class="i-accion" style={{ 'margin-top': '6px' }}>
                  <Boton pequeno variante="primaria" atajo="↵" data-abrir-hilo onClick={() => estado.abrirHilo(p.r, estado.ui.ws)}>Abrir</Boton>
                </div>
              </div>
              <div class="i-sep" />
            </Show>
            <Show when={err()}><div class="i-aviso i-aviso--error">{err()}</div></Show>
            <div class="i-prop" data-prop="sesion">
              <span class="i-etq">Sesión</span>
              <div class="i-valor">
                <span class="i-sesion" classList={{ 'i-sesion--vacia': !(vivas().length || h().vivas) }} data-sesion-fuera={fueraDeAqui(h()) ? '' : undefined}>
                  <span class="i-sesion__glifo" style={{ color: glifoHilo(h())[1] }}>{glifoHilo(h())[0]}</span>
                  <span>{textoSesionHilo(h())}</span>
                </span>
              </div>
              <Show when={est() === 'terminado'}>
                <div class="i-accion">
                  <Boton variante="primaria" class="i-boton-accion" data-confirmar-hilo cargando={ocupado() && 'Confirmando'} onClick={() => void confirmar()}>Confirmar</Boton>
                  <Boton class="i-boton-accion" onClick={() => void reabrir()}>Reabrir</Boton>
                </div>
              </Show>
            </div>
            <div class="i-prop" data-prop="rama">
              <span class="i-etq">Rama</span>
              <Show when={h().rama} fallback={<span class="i-vacio">sin rama</span>}>
                <span class="i-mono" style={{ color: 'var(--texto)' }}>{h().rama}</span>
                <span class="i-mono i-sub">actual del repo<Show when={textoDiff(h().diff)}> · {textoDiff(h().diff)}</Show></span>
              </Show>
              <Show when={ramaPropiaPosible()}>
                <button type="button" class="i-enlace-accion" data-rama-propia disabled={ocupado()} onClick={() => void ramaPropia()}>Rama propia</button>
              </Show>
            </div>
            <div class="i-prop" data-prop="cierre">
              <span class="i-etq" title="Lo escribe la IA al terminar la sesión">Cierre</span>
              <Show when={h().resumen} fallback={<span class="i-vacio">sin cierre todavía</span>}><p class="i-texto">{h().resumen}</p></Show>
            </div>
            <div class="i-prop" data-prop="sesiones">
              <span class="i-etq">Sesiones · {h().sesiones}</span>
              <For each={h().sesiones_lista ?? []} fallback={<span class="i-vacio">{h().sesiones ? `${h().sesiones} sesi${h().sesiones === 1 ? 'ón' : 'ones'}` : 'ninguna'}</span>}>{(s, i) => (
                <span class="i-texto" style={{ margin: '0' }}>
                  <span class="i-mono i-sub i-titulo-prueba__ruta">#{i() + 1} · {fechaCorta(s.inicio)}</span>{' '}
                  {s.viva ? <span class="i-sub">{fueraDeAqui(h()) && !s.terminal ? 'trabajando fuera de amnesia' : 'trabajando…'}</span> : s.resumen ? s.resumen : <span class="i-sub">sin resumen</span>}
                </span>
              )}</For>
            </div>
            <div class="i-sep" />
            {/* H09: sin Agente (ya está en Sesión), Despliegue ni Arena (un hilo no los tiene); con Carpeta. */}
            <div class="i-filas">
              <FilaProp icono="⌂" nombre="Carpeta" dato="carpeta" title={h().carpeta || undefined}>
                <Show when={carpetaHilo(h())} fallback={<span class="i-vacio">—</span>}><ChipProp><span class="i-mono">{carpetaHilo(h())}</span></ChipProp></Show>
              </FilaProp>
              <FilaProp icono="⇄" nombre="PR" dato="pr">
                <Show when={(h().pr ?? 0) > 0} fallback={<span class="i-vacio">—</span>}><ChipProp><span class="i-mono">#{h().pr}</span></ChipProp></Show>
              </FilaProp>
            </div>
            <div class="i-fila-botones">
              <Boton data-convertir-hilo onClick={() => setConvertir({ ref: p.r, h: h() })}>Convertir en tarjeta…</Boton>
            </div>
          </div>
        </>
      )}
    </Show>
  );
}

/** Hoja «Convertir en tarjeta»: título, columna, rama y la spec en borrador desde los resúmenes. */
export function HojaConvertir() {
  const c = convertir;
  const w = () => datos.workspaces().find((x) => x.nombre === c()?.ref.tablero && x.host === c()?.ref.host);
  const [def] = createResource(() => (w() ? `${w()!.host}\0${w()!.tablero}` : undefined), (k) => { const [h, t] = k.split('\0'); return api.tablero(h, t).catch(() => undefined); });
  const cols = () => (def()?.columnas ?? []).filter((x) => !/hecho|descart|qa|prod/.test(`${x.rol ?? ''} ${x.id}`));
  const [titulo, setTitulo] = createSignal(c() ? nombreHilo(c()!.h) : '');
  const [col, setCol] = createSignal<string>('en-curso');
  const [rama, setRama] = createSignal<'seguir' | 'propia'>('seguir');
  const borrador = () => {
    const h = c()?.h;
    const l = (h?.sesiones_lista ?? []).map((s) => s.resumen).filter(Boolean) as string[];
    return (l.length ? l : h?.resumen ? [h.resumen] : []).map((x) => `- [ ] ${x}`).join('\n');
  };
  const [spec, setSpec] = createSignal(borrador());
  const [ocupado, setOcupado] = createSignal(false);
  const [err, setErr] = createSignal('');
  const sinTablero = () => !w()?.tablero || (def.state === 'ready' && !def());
  async function hacer() {
    const x = c();
    if (!x || ocupado()) return;
    setOcupado(true); setErr('');
    try {
      const r = await api.convertirHilo(x.ref.host, x.ref.tablero, x.h.id, { titulo: titulo().trim() || undefined, columna: col(), rama: rama(), spec: spec().trim() || undefined });
      setConvertir(null);
      hilos.refrescar();
      avisos.avisar({ glifo: '✓', texto: `Convertido en tarjeta${r.id ? ` ${r.id}` : ''}` });
      if (r.id && w()) estado.abrirTarjeta({ host: x.ref.host, tablero: r.tablero || w()!.tablero, id: r.id }, w()!.clave);
    } catch (e) { setErr(textoError(e)); } finally { setOcupado(false); }
  }
  return (
    <Show when={c()}>
      <Hoja data-hoja="convertir-hilo" titulo="Convertir en tarjeta" sub={`${claveHilo(c()!.h)} → tarjeta nueva`} onCerrar={() => setConvertir(null)}
        efecto={err() ? <span style={{ color: 'var(--error)' }}>{err()}</span> : `Se lleva ${c()!.h.sesiones} sesi${c()!.h.sesiones === 1 ? 'ón' : 'ones'}, la bitácora${textoDiff(c()!.h.diff) ? ` y ${textoDiff(c()!.h.diff)}` : ''}`}
        primaria={{ texto: 'Convertir', onClick: () => void hacer(), cargando: ocupado() && 'Convirtiendo' }}>
        <Campo etiqueta="Título" for="cv-titulo">
          <input id="cv-titulo" class="b-entrada" value={titulo()} onInput={(e) => setTitulo(e.currentTarget.value)} />
        </Campo>
        <div style={{ display: 'grid', 'grid-template-columns': '1fr 1fr', gap: '18px 24px' }}>
          <Campo etiqueta="Columna" for="cv-col">
            <div class="nh-opciones" id="cv-col">
              <For each={cols().length ? cols() : [{ id: 'por-hacer', nombre: 'Por hacer' }, { id: 'en-curso', nombre: 'En curso' }, { id: 'revision', nombre: 'Revisión' }]}>{(x) => (
                <button type="button" class="nh-op" classList={{ 'nh-op--on': col() === x.id }} onClick={() => setCol(x.id)}>{x.nombre}</button>
              )}</For>
            </div>
          </Campo>
          <Campo etiqueta="Rama" for="cv-rama">
            <div class="nh-opciones" id="cv-rama">
              <button type="button" class="nh-op" classList={{ 'nh-op--on': rama() === 'seguir' }} onClick={() => setRama('seguir')}>Seguir en {c()!.h.rama || 'la actual'}</button>
              <button type="button" class="nh-op" classList={{ 'nh-op--on': rama() === 'propia' }} onClick={() => setRama('propia')}>Rama propia</button>
            </div>
          </Campo>
        </div>
        <Campo etiqueta="Spec · borrador desde el resumen" for="cv-spec">
          <textarea id="cv-spec" class="b-entrada" rows={4} value={spec()} onInput={(e) => setSpec(e.currentTarget.value)} style={{ resize: 'vertical', font: 'var(--m-base)' }} />
        </Campo>
        <Show when={sinTablero()}>
          <div class="i-aviso">● Este workspace no tiene tablero todavía: se crea uno con las columnas de serie.</div>
        </Show>
      </Hoja>
    </Show>
  );
}
