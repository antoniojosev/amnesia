// Superficie Terminal (P5): pestañas de sesión (agente + shells) con glifo y primer plano, franja
// ámbar de 34 px cuando la sesión te necesita, «+ ▾» y cuerpo xterm real con «navegador al lado».
// amnesia no escribe nada dentro de la PTY (D-09): todo lo suyo va en la pestaña o en la franja.
import { For, Match, Show, Switch, createEffect, createMemo, createResource, createSignal } from 'solid-js';
import { api, ErrorAPI } from '../../lib/api';
import { estado, claveTarjeta } from '../../lib/ui';
import { abierta } from '../../lib/abierta';
import { datos, hace } from '../../lib/datos';
import { verTerminal } from '../../lib/terminales';
import { destinoDe } from '../../lib/destinos';
import type { Terminal as Term } from '../../lib/tipos';
import Xterm, { descartarXterm } from '../../componentes/Xterm';
import MandarA from '../../componentes/MandarA';
import { Pestana, TarjetaAviso, fechaCorta } from './comun';
import { LogsArena } from './LogsArena';
import { LOGS_ARENA } from './Arena';
import { arena, ESTADO_ARENA } from '../../lib/arena';
import { terminales as sensorTerminales, claveTerminal, glifoTerminal, primerPlano, type Glifo } from '../../lib/terminales';
import { permisos } from '../../lib/permisos';
import { cerrarTerminal } from '../../lib/cierre';
import { cuerpoTrabajar } from '../../lib/ramas';
import MenuNuevaTerminal, { type TerminalAbierta } from '../../componentes/MenuNuevaTerminal';
import { Boton } from '../../componentes/base';

interface Tab { id: string; etiqueta: string; glifo: Glifo; real: boolean; agente: boolean; fg: string; logs?: boolean }

export default function Terminal() {
  const { ui, setUi } = estado;
  const cur = () => ui.cur!;
  const idAg = () => cur().id.toLowerCase();
  const sesion = () => abierta.resumen()?.sesion;
  const [tick, setTick] = createSignal(0);
  const [err, setErr] = createSignal('');
  const [ocupado, setOcupado] = createSignal(false);
  createEffect(() => { const a = ui.avisoTerminal; if (a) { setErr(a); setUi('avisoTerminal', null); } });

  // Terminales de la tarjeta: se vuelven a pedir al cambiar la sesión viva y tras cada acción.
  const [lista] = createResource(
    () => ({ h: cur().host, id: cur().id, s: `${sesion()?.id}|${sesion()?.estado}`, t: tick(), u: ui.termTick }),
    (k) => api.terminales(k.h, k.id),
  );
  const terminales = createMemo<Term[]>(() => {
    const a = idAg();
    // Además del agente y sus shells: las sesiones que arranca «Seguir con…» (ses-…) en esta tarjeta.
    return (lista.latest ?? []).filter((t) => t.id === a || t.id.startsWith(`${a}-sh`) || t.id.startsWith('ses-'));
  });

  const nClaude = () => Math.max(1, (abierta.detalle()?.sesiones ?? []).filter((s) => s.agente === 'claude').length);
  const vistaDe = (id: string) => sensorTerminales.lista().find((t) => t.clave === claveTerminal(cur().host, id));
  // El agente sin sensor (daemon antiguo) se lee por el estado de su sesión.
  const glifoSesion = (): Glifo => {
    switch (sesion()?.estado) {
      case 'trabajando': case 'preparando': return { g: '◐', color: 'var(--trabajando)', titulo: 'trabajando' };
      case 'te-necesita': return { g: '●', color: 'var(--atencion)', titulo: 'te necesita' };
      default: return { g: '○', color: 'var(--texto-apagado)', titulo: 'sin sesión' };
    }
  };

  const tabs = createMemo<Tab[]>(() => {
    const ts = terminales();
    const out: Tab[] = [];
    const ag = ts.find((t) => t.id === idAg());
    const vAg = ag ? vistaDe(ag.id) : undefined;
    out.push({
      id: idAg(), etiqueta: ag ? `claude #${nClaude()}` : 'claude', real: !!ag, agente: true, fg: '',
      glifo: vAg?.estado ? glifoTerminal(vAg) : glifoSesion(),
    });
    for (const t of ts) {
      if (t.id === idAg()) continue;
      const v = vistaDe(t.id);
      const glifo = glifoTerminal(v ?? { ...t, estado: undefined });
      if (t.id.startsWith('ses-')) {
        const oc = t.cmd.some((c) => c.includes("'opencode'"));
        out.push({ id: t.id, etiqueta: oc ? 'opencode · relevo' : 'relevo', glifo, real: true, agente: false, fg: '' });
        continue;
      }
      const n = parseInt(t.id.slice(idAg().length + 3), 10) || 1;
      out.push({ id: t.id, etiqueta: n === 1 ? 'shell' : `shell ${n}`, glifo, real: true, agente: false, fg: primerPlano(v) });
    }
    // ▣ arena: los logs de la arena, de solo lectura (Q-44). Está mientras la arena existe.
    const ea = arena.estado();
    if (!['sin-arena', 'sin-receta', 'no-disponible'].includes(ea)) {
      const g = ESTADO_ARENA[ea];
      out.push({ id: LOGS_ARENA, etiqueta: 'arena', glifo: { g: '▣', color: g.color, titulo: `arena ${g.texto} · logs de solo lectura` }, real: false, agente: false, fg: '', logs: true });
    }
    return out;
  });
  const activaId = () => {
    const a = ui.termActiva[claveTarjeta(cur())];
    return tabs().some((t) => t.id === a) ? a : tabs()[0].id;
  };
  const activa = () => tabs().find((t) => t.id === activaId())!;
  const elegir = (id: string) => setUi('termActiva', claveTarjeta(cur()), id);

  const msg = (e: unknown) => (e instanceof ErrorAPI || e instanceof Error ? e.message : String(e));

  function cerrar(t: Tab) {
    setErr('');
    cerrarTerminal({ host: cur().host, id: t.id, nombre: t.etiqueta, donde: cur().id }).catch((e) => setErr(msg(e)));
  }
  const [anclaMenu, setAnclaMenu] = createSignal<HTMLElement>();
  const repoTarjeta = () => abierta.detalle()?.repos?.[0]?.repo.split('/').filter(Boolean).pop();
  // Una terminal abierta fuera del worktree (workspace, «~») no es de la tarjeta: va al dock.
  const verAbierta = (t: TerminalAbierta) =>
    verTerminal({ host: t.host, id: t.terminal, clave: claveTerminal(t.host, t.terminal), cmd: [t.nombre], estado: undefined });
  async function trabajar() {
    setErr('');
    setOcupado(true);
    const { host, tablero, id } = cur();
    try {
      const r = await api.trabajar(host, tablero, id, cuerpoTrabajar(abierta.detalle()));
      estado.fijarActivo(); // trabajar en la tarjeta la fija (como editar en VS Code)
      descartarXterm(host, r.terminal); // si retoma, la instancia vieja ya terminó
      elegir(r.terminal);
      setTick((n) => n + 1);
      void abierta.refetch();
    } catch (e) { setErr(msg(e)); } finally { setOcupado(false); }
  }

  // H03: Trabajar (sin sesión) · Retomar (hubo sesión) · Reintentar (solo si el cierre falló).
  const nombreTrabajar = () => (abierta.detalle()?.cierre === 'falló' ? 'Reintentar' : sesion() || terminada() ? 'Retomar' : 'Trabajar');
  const terminada = () => { const e = sesion()?.estado; return e === 'terminada' || e === 'falló'; };
  const textoTerminada = () => {
    const d = abierta.detalle();
    const ult = d?.sesiones?.[d.sesiones.length - 1];
    const cuando = fechaCorta(ult?.fin || sesion()?.desde);
    const cierre = d?.cierre ? ` · cierre ${d.cierre}` : sesion()?.estado === 'falló' ? ' · falló' : '';
    return `Sesión terminada${cuando ? ` el ${cuando}` : ''}${cierre}`;
  };
  // Franja (P5): un texto y una acción. Permiso → «Decidir» (abre la ventana). Pregunta o comando que
  // falló → sin botón: se responde en la terminal, que ya tiene el foco. Terminó → sin franja.
  const permiso = () => (activa().real ? permisos.deTerminal(cur().host, activa().id) : undefined);
  const franja = createMemo<{ texto: string; detalle?: string; desde?: string; cola?: string; decidir?: () => void; accion?: string } | undefined>(() => {
    const p = permiso();
    if (p) {
      const total = permisos.pendientes().length;
      const k = permisos.pendientes().findIndex((x) => x.id === p.id) + 1;
      const pregunta = p.tipo === 'pregunta';
      return {
        texto: p.tipo === 'contexto' ? `Dar contexto a «${p.destino}»` : pregunta ? `${p.agente} te pregunta:` : `«${p.herramienta}» pide permiso:`,
        detalle: p.tipo === 'contexto' ? undefined : p.detalle.split('\n')[0], desde: p.fecha,
        cola: total > 1 ? `${k} de ${total}` : undefined, decidir: () => permisos.mostrar(p.id), accion: pregunta ? 'Responder' : 'Decidir',
      };
    }
    const v = activa().real ? vistaDe(activa().id) : undefined;
    if (v?.atencion === 'necesita') return { texto: v.motivo || 'te necesita', desde: v.estado?.desde };
    const s = sesion();
    if (activa().agente && s?.estado === 'te-necesita' && !v?.estado) return { texto: s.motivo || s.necesita || 'te necesita', desde: s.desde };
    return undefined;
  });


  return (
    <div style={{ flex: '1', 'min-height': '0', margin: '0 12px 12px', display: 'flex', gap: '12px' }}>
      <div style={{
        flex: '1', 'min-width': '0', display: 'flex', 'flex-direction': 'column', background: 'var(--fondo-hondo)',
        'border-radius': 'var(--r-panel)', border: '1px solid var(--borde)', overflow: 'hidden',
      }}>
        <div style={{
          height: '36px', flex: 'none', display: 'flex', 'align-items': 'center', gap: '4px', padding: '0 6px',
          'border-bottom': '1px solid var(--borde)', overflow: 'hidden',
        }}>
          <For each={tabs()}>{(t) => (
            <Pestana pildora activa={t.id === activaId()} onClick={() => elegir(t.id)} cerrar={t.real ? () => cerrar(t) : undefined}
              atencion={t.real ? sensorTerminales.atencionDe(cur().host, t.id) : t.glifo.g === '●' ? 'necesita' : ''}
              titulo={t.glifo.titulo} nombre={t.etiqueta}
              acciones={t.real ? <MandarA host={cur().host} terminal={t.id} variante="icono" /> : undefined}>
              <span data-glifo style={{ font: '12px var(--mono)', color: t.glifo.color }}>{t.glifo.g}</span>
              <span>{t.etiqueta}</span>
              <Show when={t.fg && t.fg !== t.etiqueta}>
                <span data-primer-plano style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)', 'max-width': '140px', overflow: 'hidden', 'text-overflow': 'ellipsis' }}>{t.fg}</span>
              </Show>
            </Pestana>
          )}</For>
          <button type="button" class="tj-nueva" data-mas-menu onMouseDown={(e) => e.preventDefault()} onClick={(e) => setAnclaMenu(anclaMenu() ? undefined : e.currentTarget)}
            title="Nueva terminal · qué y dónde" aria-label="Nueva terminal: qué y dónde" aria-haspopup="menu" classList={{ 'tj-nueva--on': !!anclaMenu() }}>
            + <span style={{ 'font-size': '11px' }}>▾</span>
          </button>
          <Show when={anclaMenu()}>
            <MenuNuevaTerminal ancla={anclaMenu()!} onCerrar={() => setAnclaMenu(undefined)} onError={setErr}
              onAbierta={(t) => { if (t.host === cur().host && (t.terminal.startsWith(`${idAg()}-sh`) || t.terminal === idAg())) { elegir(t.terminal); setTick((n) => n + 1); } else { verAbierta(t); } }}
              tarjeta={{
                host: cur().host, tablero: cur().tablero, id: cur().id, ws: datos.tarjetas().find((x) => x.host === cur().host && x.id === cur().id)?.ws ?? estado.ui.ws,
                repo: repoTarjeta(), agenteVivo: tabs()[0].real, trabajar,
              }} />
          </Show>
          <Show when={err()}>
            <span style={{ display: 'flex', 'align-items': 'center', 'font-size': '11px', color: 'var(--error)', 'white-space': 'nowrap', overflow: 'hidden', 'text-overflow': 'ellipsis' }}>{err()}</span>
          </Show>
        </div>
        <Show when={franja()}>{(f) => (
          <div data-franja role="status" class="tj-franja">
            <span style={{ font: 'var(--m-meta)' }}>●</span>
            <span style={{ flex: '1', 'min-width': '0', 'white-space': 'nowrap', overflow: 'hidden', 'text-overflow': 'ellipsis' }}>
              {f().texto}<Show when={f().detalle}>{' '}<code style={{ font: 'var(--m-base)', color: 'var(--texto)' }}>{f().detalle}</code></Show>
              <span> · {hace(f().desde).replace('hace ', '')}</span><Show when={f().cola}> · {f().cola}</Show>
            </span>
            <Show when={f().decidir}>
              <button type="button" data-decidir class="b-boton b-boton--primaria b-boton--pequeno" onClick={() => f().decidir!()}>{f().accion ?? 'Decidir'}</button>
            </Show>
          </div>
        )}</Show>
        <Switch>
          <Match when={activa().logs}><LogsArena /></Match>
          <Match when={activa().real}>
            <Xterm host={cur().host} id={activa().id} fondo="var(--fondo-hondo)" pad={activa().agente ? '6px 18px 16px' : '12px 18px 16px'} sinFin={activa().agente}
              destino={destinoDe({ host: cur().host, tablero: cur().tablero, id: cur().id }, (s) => estado.setUi('superficie', s))} />
            <Show when={activa().agente && terminada()}>
              <div style={{ padding: '0 18px 16px' }}>
                <TarjetaAviso texto={textoTerminada()} boton={nombreTrabajar()} onBoton={() => void trabajar()} ocupado={ocupado()} />
              </div>
            </Show>
          </Match>
          <Match when={true}>
            <div data-sin-sesion class="tj-sin-sesion">
              <div style={{ color: 'var(--texto-2)' }}>{terminada() ? textoTerminada() : sesion() ? 'Las terminales de esta tarjeta están cerradas.' : 'Esta tarjeta no tiene una sesión viva.'}</div>
              <div style={{ font: 'var(--m-base)', color: 'var(--texto-meta)' }}>{abierta.detalle()?.cierre ? `último cierre: ${abierta.detalle()!.cierre}` : 'sin cierre'}</div>
              <Boton variante="primaria" atajo="t" data-trabajar cargando={ocupado() && 'Abriendo'} onClick={() => void trabajar()} style={{ 'margin-top': '4px' }}>
                {nombreTrabajar()}
              </Boton>
              <div style={{ 'font-size': '11px', color: 'var(--texto-meta)' }}>crea el worktree si falta y abre claude con la spec</div>
            </div>
          </Match>
        </Switch>
      </div>
    </div>
  );
}
