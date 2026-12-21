// Superficie Arena (P10 · Q-44): barra 36 (‹ › ↻ · URL con la ruta editable · estado · ↗ · Logs · Parar ·
// «···») · cuerpo según el estado · pie 28 (nombre, desde, última petición, regla de recarga). La vista es
// un iframe y nada más: amnesia no toca el DOM de la app. Los logs no viven aquí: «Logs» abre la pestaña ▣
// de solo lectura en el panel de terminales.
import { For, Match, Show, Switch, createEffect, createMemo, createSignal, on, onCleanup } from 'solid-js';
import { api, type LineaLog } from '../../lib/api';
import { arena, arranque, ESTADO_ARENA, modoDatos, type EstadoArena } from '../../lib/arena';
import { abierta } from '../../lib/abierta';
import { datos } from '../../lib/datos';
import { interfaces } from '../../lib/interfaces';
import { estado, claveTarjeta } from '../../lib/ui';
import { Boton } from '../../componentes/base';
import Menu from '../../componentes/base/Menu';
import Hoja from '../../componentes/base/Hoja';
import { FONDO_RAYAS, PANEL, hora } from './comun';

/** Id de la pestaña ▣ de logs de la arena en el panel de terminales. */
export const LOGS_ARENA = 'arena-logs';
/** Tiempo máximo de arranque que se cuenta en «arrancando» (Q-43: 90 s por defecto). */
const MAX_ARRANQUE_S = 90;

/** Lleva a la pestaña ▣ del panel de terminales (con la arena al lado, la deja abierta). */
export function verLogsArena() {
  const { ui, setUi } = estado;
  if (!ui.cur) return;
  if (ui.superficie !== 'terminal') setUi('superficie', 'terminal');
  setUi('termActiva', claveTarjeta(ui.cur), LOGS_ARENA);
}

// El src sale de la clave del Show, no de una señal: volver a asignarlo (cada sondeo trae un objeto nuevo)
// recargaría la app. Solo se recarga al cambiar la clave (otra URL o ↻).
const sinClave = (k: string) => k.slice(0, k.lastIndexOf('#'));
const sinProto = (u: string) => u.replace(/^https?:\/\//, '').replace(/\/$/, '');
export function duracion(desde?: string, ahora = Date.now()): string {
  if (!desde) return '';
  const s = Math.max(0, Math.round((ahora - new Date(desde).getTime()) / 1000));
  if (s < 60) return `${s} s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m} min`;
  const h = Math.floor(m / 60);
  return h < 24 ? `${h} h ${m % 60} min` : `${Math.floor(h / 24)} d`;
}

// Reloj de 1 s compartido (tiempos que corren en la barra y en «arrancando»).
const [ahora, setAhora] = createSignal(Date.now());
setInterval(() => setAhora(Date.now()), 1000);

/** Últimas líneas del log de la arena mientras `activo`. */
function useUltimas(n: number, activo: () => boolean) {
  const [lineas, setLineas] = createSignal<LineaLog[]>([]);
  createEffect(on(() => [activo(), estado.ui.cur ? claveTarjeta(estado.ui.cur) : ''] as const, ([si]) => {
    setLineas([]);
    const c = estado.ui.cur;
    if (!si || !c) return;
    let vivo = true;
    const pedir = () => api.logsEntorno(c.host, c.tablero, c.id, 0, n).then((l) => { if (vivo) setLineas(l.lineas ?? []); }).catch(() => undefined);
    void pedir();
    const t = setInterval(pedir, 1500);
    onCleanup(() => { vivo = false; clearInterval(t); });
  }));
  return lineas;
}

function Mono(p: { children: any; color?: string }) {
  return <span style={{ font: 'var(--m-base)', color: p.color ?? 'var(--texto-2)' }}>{p.children}</span>;
}

/** Cuerpo de los estados sin app: una línea que dice qué pasa, un dato en mono, una acción (P1). */
function Estado(p: { linea: any; dato?: any; children?: any; nota?: any; data: string }) {
  return (
    <div data-arena-cuerpo={p.data} style={{
      flex: '1', 'min-height': '0', display: 'flex', 'flex-direction': 'column', 'align-items': 'center', 'justify-content': 'center',
      gap: '10px', padding: '24px', 'text-align': 'center', background: FONDO_RAYAS,
    }}>
      <span style={{ font: 'var(--t-base)', color: 'var(--texto)' }}>{p.linea}</span>
      <Show when={p.dato}><span style={{ display: 'flex', 'flex-direction': 'column', gap: '4px', 'align-items': 'center' }}>{p.dato}</span></Show>
      <Show when={p.children}><div style={{ display: 'flex', gap: '8px', 'margin-top': '4px' }}>{p.children}</div></Show>
      <Show when={p.nota}><span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)', 'max-width': '440px' }}>{p.nota}</span></Show>
    </div>
  );
}

function Log(p: { lineas: LineaLog[] }) {
  return (
    <Show when={p.lineas.length}>
      <div data-arena-log style={{
        'align-self': 'stretch', 'max-width': '640px', margin: '0 auto', width: '100%', 'text-align': 'left', padding: '10px 12px',
        background: 'var(--fondo-hondo)', 'border-radius': '8px', border: '1px solid var(--fondo-control)', font: '12px/1.6 var(--mono)', color: 'var(--texto-2)',
        'white-space': 'pre-wrap', 'word-break': 'break-all',
      }}>
        <For each={p.lineas}>{(l) => <div style={{ color: l.nivel === 'error' ? 'var(--error-texto)' : undefined }}>{l.texto}</div>}</For>
      </div>
    </Show>
  );
}

export function Arena() {
  const { ui, setUi } = estado;
  const e = arena.entorno;
  const r = () => arena.receta()?.efectivo;
  const est = (): EstadoArena => arena.estado();
  const t = () => abierta.resumen();
  const gris = () => !!t()?.gris;
  const url = () => e()?.app?.url || e()?.url || '';
  const conApp = () => est() === 'lista' && !!url();
  const [menu, setMenu] = createSignal<HTMLElement | null>(null);
  const [destruir, setDestruir] = createSignal(false);
  const [observada, setObservada] = createSignal(''); // app levantada desde una terminal, vista sin arena

  // Ruta editable (⏎ navega, Esc restaura) e historial propio: el iframe es de otro origen.
  const [historial, setHistorial] = createSignal<string[]>(['']);
  const [pos, setPos] = createSignal(0);
  const [borrador, setBorrador] = createSignal('');
  createEffect(on(() => (ui.cur ? claveTarjeta(ui.cur) : ''), () => { const r0 = arena.rutaDe(); setHistorial([r0]); setPos(0); setBorrador(r0); setObservada(''); }));
  const ir = (ruta: string) => {
    const limpia = ruta.trim() ? (ruta.trim().startsWith('/') ? ruta.trim() : `/${ruta.trim()}`) : '';
    const h = [...historial().slice(0, pos() + 1), limpia];
    setHistorial(h); setPos(h.length - 1); arena.fijarRuta(limpia); setBorrador(limpia); arena.recargar();
  };
  const mover = (d: number) => { const n = pos() + d; if (n < 0 || n >= historial().length) return; setPos(n); arena.fijarRuta(historial()[n]); setBorrador(historial()[n]); arena.recargar(); };
  const destino = () => (observada() || (conApp() ? `${url().replace(/\/$/, '')}${arena.rutaDe()}` : ''));
  const abrirFuera = () => { if (destino()) window.open(destino(), '_blank', 'noopener'); };

  const ws = () => datos.workspaces().find((w) => w.clave === t()?.ws);
  const recargaModo = () => (t() && arena.repo() ? arena.ajustes(t()!.host, t()!.ws, arena.repo()).recarga : 'turno');
  const textoRegla = () => (recargaModo() === 'mano' ? 'recarga a mano' : 'recarga al terminar el turno del agente');
  const seed = () => r()?.datos?.cargar;
  const puerto = () => e()?.app?.puerto || e()?.puertos?.asignados?.[0];
  const marcha = () => ['creando', 'arrancando', 'lista', 'caida'].includes(est());
  const ultimas = useUltimas(5, () => est() === 'arrancando' || est() === 'caida');

  const items = () => [
    { texto: 'Reiniciar', onClick: () => void arena.reiniciar(), deshabilitado: !marcha() },
    { texto: 'Copiar URL', onClick: () => void navigator.clipboard?.writeText(destino()), deshabilitado: !destino() },
    { texto: 'Variables', onClick: () => ws() && estado.abrirConfig('workspace', 'secrets', ws()!.clave) },
    { texto: 'Receta del repo', onClick: () => ws() && estado.abrirConfig('workspace', 'arena', ws()!.clave) },
    { texto: est() === 'creando' ? 'Cancelar' : 'Destruir…', destructivo: est() !== 'creando', separadorAntes: true,
      onClick: () => (est() === 'creando' ? void arena.parar() : setDestruir(true)), deshabilitado: est() === 'sin-arena' || est() === 'sin-receta' },
  ];

  const boton = { padding: '0 6px', cursor: 'pointer', background: 'none', border: 'none', color: 'inherit', font: 'inherit', height: '26px', 'border-radius': '6px' } as const;
  const apagado = { ...boton, color: 'var(--texto-apagado)', cursor: 'default' } as const;

  return (
    <div data-arena={est()} style={{ ...PANEL, display: 'flex', 'flex-direction': 'column' }}>
      {/* Barra 36: siempre igual; lo que no aplica, en gris. */}
      <div style={{
        height: '36px', flex: 'none', display: 'flex', 'align-items': 'center', gap: '4px', padding: '0 8px',
        background: 'var(--fondo-panel)', 'border-bottom': '1px solid var(--fondo-control)', 'font-size': '12.5px', color: 'var(--texto-meta)',
      }}>
        <button type="button" aria-label="Atrás" style={pos() > 0 && conApp() ? boton : apagado} onClick={() => mover(-1)}>‹</button>
        <button type="button" aria-label="Adelante" style={pos() < historial().length - 1 && conApp() ? boton : apagado} onClick={() => mover(1)}>›</button>
        <button type="button" aria-label="Recargar" data-arena-recargar style={destino() ? boton : apagado} onClick={() => destino() && arena.recargar()}>↻</button>
        <span style={{
          flex: '1', 'min-width': '0', height: '26px', display: 'flex', 'align-items': 'center', gap: '0', padding: '0 10px', margin: '0 6px',
          background: 'var(--fondo-hondo)', 'border-radius': '6px', font: '12px var(--mono)',
        }}>
          <Show when={conApp() || observada()} fallback={<span style={{ color: 'var(--texto-meta)' }}>sin URL</span>}>
            <span data-arena-host style={{ color: 'var(--texto-meta)', 'white-space': 'nowrap' }}>{sinProto(observada() || url())}</span>
            <Show when={!observada()}>
              <input data-arena-ruta aria-label="Ruta de la app" value={borrador()} placeholder="/" spellcheck={false}
                onInput={(ev) => setBorrador(ev.currentTarget.value)}
                onKeyDown={(ev) => { if (ev.key === 'Enter') ir(borrador()); if (ev.key === 'Escape') { setBorrador(arena.rutaDe()); ev.currentTarget.blur(); } }}
                style={{ flex: '1', 'min-width': '0', background: 'transparent', border: '0', outline: 'none', color: 'var(--texto)', font: 'inherit', padding: '0' }} />
            </Show>
          </Show>
        </span>
        <span data-arena-estado={est()} title={e()?.motivo} style={{
          display: 'flex', 'align-items': 'center', gap: '6px', height: '22px', padding: '0 8px', 'border-radius': '6px',
          background: 'var(--fondo-control)', color: 'var(--texto-2)', 'white-space': 'nowrap', 'font-size': '12px',
        }}>
          <span style={{ color: ESTADO_ARENA[est()].color, font: '11px var(--mono)' }}>{ESTADO_ARENA[est()].glifo}</span>
          {ESTADO_ARENA[est()].texto}
          <Show when={est() === 'lista' && e()?.creado}><span style={{ color: 'var(--texto-meta)' }}>· {duracion(e()!.creado, ahora())}</span></Show>
        </span>
        <button type="button" aria-label="Abrir en el navegador" title="Abrir en el navegador del sistema: tamaños y devtools" style={destino() ? boton : apagado} onClick={abrirFuera}>↗</button>
        <button type="button" data-arena-logs style={marcha() || est() === 'apagada' ? boton : apagado} onClick={() => (marcha() || est() === 'apagada') && verLogsArena()}>Logs</button>
        <button type="button" data-arena-parar style={marcha() && est() !== 'creando' && !gris() ? boton : apagado}
          onClick={() => marcha() && est() !== 'creando' && !gris() && void arena.parar()}>Parar</button>
        <button type="button" data-arena-mas aria-label="Más acciones de la arena" aria-haspopup="menu" style={boton} onClick={(ev) => setMenu(menu() ? null : ev.currentTarget)}>···</button>
        <Show when={menu()}><Menu ancla={menu()!} items={items()} onCerrar={() => setMenu(null)} alinear="derecha" minAncho={200} /></Show>
      </div>

      <Show when={arena.recetaCambio()}>
        <div data-arena-receta-cambio role="status" style={linea('atencion')}>
          <span style={{ color: 'var(--atencion)' }}>●</span><span>la receta cambió</span><span style={{ flex: '1' }} />
          <Boton pequeno variante="secundaria" onClick={() => void arena.reiniciar()}>Reiniciar</Boton>
        </div>
      </Show>
      <Show when={arena.pendiente() && !arena.recetaCambio()}>
        <div data-arena-pendiente role="status" style={linea('primario')}>
          <span style={{ color: 'var(--primario)' }}>●</span><span>el agente terminó su turno · la vista no se recargó</span><span style={{ flex: '1' }} />
          <Boton pequeno variante="secundaria" onClick={() => arena.recargar()}>Recargar</Boton>
        </div>
      </Show>
      <Show when={arena.error()}>
        <div role="alert" style={linea('error')}><span>{arena.error()}</span></div>
      </Show>

      <Switch>
        <Match when={gris()}>
          <Estado data="dormido" linea={`${t()?.host} está dormido: no se sabe cómo está la arena.`}
            dato={<Mono color="var(--texto-meta)">último estado: {ESTADO_ARENA[est()].texto}</Mono>}
            nota="No es «caída»: el host no responde.">
            <Boton pequeno onClick={() => void api.despertar(t()!.host).catch(() => undefined)}>Despertar host</Boton>
          </Estado>
        </Match>
        <Match when={observada()}>
          <Show when={`${observada()}#${arena.recargas()}`} keyed>
            {(k: string) => <iframe data-arena-iframe title="App de la terminal" src={sinClave(k)} style={{ flex: '1', border: '0', background: 'var(--sobre-primario)' }} />}
          </Show>
        </Match>
        <Match when={est() === 'lista'}>
          <Show when={url()} fallback={<Estado data="lista-sin-url" linea="La arena está lista pero no dice en qué puerto sirve." nota="La receta no declara app ni puerto: Configuración › Workspace › Arena." />}>
            <Show when={`${destino()}#${arena.recargas()}`} keyed>
              {(k: string) => <iframe data-arena-iframe title="App de la arena" src={sinClave(k)} style={{ flex: '1', border: '0', background: 'var(--sobre-primario)' }} />}
            </Show>
          </Show>
        </Match>
        <Match when={est() === 'creando'}>
          <Estado data="creando" linea="Levantando la arena…" dato={<Mono>{arranque(r()) || 'la receta del repo'}</Mono>}
            nota="Cancelar en el «···». Suele tardar hasta 90 s." />
        </Match>
        <Match when={est() === 'arrancando'}>
          <Estado data="arrancando"
            linea={<>Esperando {r()?.app?.listo ? <Mono>GET {r()!.app!.listo}</Mono> : 'a que el puerto responda'}{puerto() ? <> en <Mono>:{puerto()}</Mono></> : ''} · {duracion(e()?.ultima_actividad || e()?.creado, ahora()) || '0 s'} de {MAX_ARRANQUE_S}</>}
            nota="Si a los 90 s no responde, pasa a «caída» con el log entero a mano.">
            <Log lineas={ultimas().slice(-3)} />
          </Estado>
        </Match>
        <Match when={est() === 'caida'}>
          <Estado data="caida" linea={<>Se cayó{e()?.ultima_actividad ? ` hace ${duracion(e()!.ultima_actividad, ahora())}` : ''}{e()?.motivo ? ` · ${e()!.motivo}` : ''}</>}
            dato={<Log lineas={ultimas()} />}>
            <Boton pequeno onClick={() => void arena.levantar()}>Reintentar</Boton>
            <Boton pequeno variante="plana" onClick={verLogsArena}>Ver logs</Boton>
          </Estado>
        </Match>
        <Match when={est() === 'apagada'}>
          <Estado data="apagada" linea={<>Apagada{e()?.apagado_en ? ` ${fechaHora(e()!.apagado_en!)}` : ''}</>}
            dato={<Mono color="var(--texto-meta)">{modoDatos(r()) === 'propia' ? `base ${e()?.slug ?? 'propia'} · se conserva` : 'sin datos propios'}</Mono>}
            nota="Levantar vuelve con sus datos · «Destruir…» en el «···» para empezar de cero.">
            <Boton pequeno data-arena-levantar onClick={() => void arena.levantar()} noDisponible={gris() ? 'El host está dormido' : ''}>Levantar</Boton>
          </Estado>
        </Match>
        <Match when={est() === 'no-disponible'}>
          <Estado data="no-disponible" linea={e()?.motivo || 'Este host no puede levantar esta arena.'}
            nota={(e()?.avisos ?? [])[0]}>
            <Boton pequeno variante="secundaria" onClick={() => void arena.levantar()}>Reintentar</Boton>
          </Estado>
        </Match>
        <Match when={est() === 'sin-receta'}>
          <Estado data="sin-receta" linea={`${arena.repo() || 'Este repo'} no dice cómo arrancar.`}
            dato={<span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>amnesia buscó package.json, Procfile y compose: nada que proponer.</span>}
            nota={`Configuración › Workspace › Arena · vale para todas las tarjetas de ${arena.repo() || 'este repo'}`}>
            <Boton pequeno onClick={() => ws() && estado.abrirConfig('workspace', 'arena', ws()!.clave)}>Configurar receta…</Boton>
          </Estado>
        </Match>
        <Match when={true}>
          <Estado data="sin-arena" linea="Esta tarjeta no tiene arena."
            dato={<>
              <Mono>{[arranque(r()), r()?.app?.puerto || r()?.app?.puerto_interno ? `:${r()!.app!.puerto || r()!.app!.puerto_interno}` : ':47xx', seed() ? `seed ${seed()}` : ''].filter(Boolean).join(' · ')}</Mono>
              <Show when={!arena.receta()}><span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>leyendo la receta del repo…</span></Show>
            </>}
            nota={<>Levantar suele tardar hasta 90 s · <span style={{ color: 'var(--texto-2)' }}>Arena: despliegue de prueba de esta tarjeta</span></>}>
            <Boton pequeno data-arena-levantar noDisponible={!arena.repo() ? 'La tarjeta no tiene repo' : ''} onClick={() => void arena.levantar()}>Levantar</Boton>
            <For each={interfaces.lista().slice(0, 1)}>{(i) => (
              <Boton pequeno variante="plana" data-arena-observada onClick={() => setObservada(i.url)} title="Una app que ya escucha desde una terminal de la tarjeta">
                Ver {sinProto(i.url)}
              </Boton>
            )}</For>
          </Estado>
        </Match>
      </Switch>

      {/* Pie 28. */}
      <div style={{
        height: '28px', flex: 'none', display: 'flex', 'align-items': 'center', gap: '12px', padding: '0 12px',
        background: 'var(--fondo-panel)', 'border-top': '1px solid var(--fondo-control)', font: '11px var(--mono)', color: 'var(--texto-meta)', 'white-space': 'nowrap', overflow: 'hidden',
      }}>
        <Show when={e()?.slug || observada()} fallback={<span>sin arena</span>}>
          <span>▣ {observada() ? 'app de la terminal' : `arena-${e()!.slug}`}</span>
          <Show when={!observada() && e()?.creado}><span>desde {hora(e()!.creado!)}</span></Show>
        </Show>
        <Show when={arena.peticion() && !observada()}>
          {(_) => {
            const p = arena.peticion()!;
            return (
              <span data-arena-peticion role="button" onClick={verLogsArena} title="Ver los logs" style={{ cursor: 'pointer', color: 'var(--texto-2)', overflow: 'hidden', 'text-overflow': 'ellipsis' }}>
                {p.metodo} {p.ruta} <span style={{ color: p.estado >= 500 ? 'var(--error-texto)' : p.estado >= 400 ? 'var(--atencion-texto)' : 'var(--ok)' }}>{p.estado || p.error || '—'}</span> · {Math.round(p.duracion_ms)} ms
              </span>
            );
          }}
        </Show>
        <span style={{ flex: '1' }} />
        <span data-arena-regla>{arena.recargada() || textoRegla()}</span>
      </div>

      <Show when={destruir()}>
        <Hoja data-hoja="destruir-arena" titulo={`Destruir la arena de ${ui.cur?.id ?? ''}`} sub={e()?.slug ? `arena-${e()!.slug}` : undefined}
          onCerrar={() => setDestruir(false)}
          efecto="No se puede deshacer."
          primaria={{ texto: 'Destruir', destructiva: true, onClick: () => { setDestruir(false); void arena.destruir(); } }}>
          <ul style={{ margin: '0', padding: '0 0 0 18px', display: 'flex', 'flex-direction': 'column', gap: '6px', font: 'var(--t-base)', color: 'var(--texto-2)' }}>
            <li>Se para la app si sigue en marcha.</li>
            <li>{modoDatos(r()) === 'propia' ? `Se borra su base propia (${r()?.datos?.tipo ?? 'datos'}) y lo que amnesia guardó de ella.` : 'Se borra lo que amnesia guardó de ella.'}</li>
            <li>La próxima vez se levanta de cero{seed() ? `, con el seed ${seed()}` : ''}.</li>
          </ul>
        </Hoja>
      </Show>
    </div>
  );
}

function linea(tono: 'atencion' | 'primario' | 'error') {
  const fondo = { atencion: 'var(--atencion-fondo)', primario: 'var(--fondo-panel)', error: 'var(--fondo-panel)' }[tono];
  const color = { atencion: 'var(--atencion-texto)', primario: 'var(--texto-2)', error: 'var(--error-texto)' }[tono];
  return {
    height: '34px', flex: 'none', display: 'flex', 'align-items': 'center', gap: '10px', padding: '0 10px 0 14px',
    background: fondo, color, 'border-bottom': '1px solid var(--fondo-control)', 'font-size': '12.5px',
  } as const;
}

function fechaHora(iso: string): string {
  const d = new Date(iso), hoy = new Date();
  const ayer = new Date(hoy.getTime() - 864e5);
  const hh = d.toLocaleTimeString('es', { hour: '2-digit', minute: '2-digit' });
  if (d.toDateString() === hoy.toDateString()) return `hoy ${hh}`;
  if (d.toDateString() === ayer.toDateString()) return `ayer ${hh}`;
  return `el ${d.toLocaleDateString('es', { day: 'numeric', month: 'short' })} ${hh}`;
}
