// Alertas (niveles de alerta por evento): una sola lista, derivada de lo que ya llega
// (foto, terminales, permisos), que pinta la Bandeja y la insignia de la barra. El nivel lo fija el
// evento, nunca la persona:
//   · interrumpe (ámbar): permiso, pregunta, sesión caída, host que no responde. Toast 8 s (salvo que
//     ya lo estés viendo o que el permiso ya tenga su ventana), notificación del sistema si la pestaña
//     no está a la vista, sin detalle sensible. No resuelto queda en la Bandeja hasta resolverse.
//   · insignia (azul): pasó a revisión, terminaron sus subtareas. Sin toast ni sonido; se apaga al ver
//     la tarjeta o con «Marcar visto».
//   · silencioso: solo bitácora; aquí no existe.
// Solo lo tuyo: asignadas a ti o, sin responsable, con una sesión (en loopback las arrancas tú).
// Los recordatorios y el resto de novedades (PR, spec, menciones) esperan eventos del daemon
// (PENDIENTES-BACK § Zona 9).
import { createEffect, createMemo, createRoot, createSignal, on } from 'solid-js';
import { api } from './api';
import { claveHilo, estadoHilo, hilos } from './hilos';
import { avisos } from './avisos';
import { datos, type TarjetaVista } from './datos';
import { permisos } from './permisos';
import { nombre, terminales, terminalesDe, verTerminal } from './terminales';
import { motivo } from './sensor';
import { estado, mismaRef } from './ui';
import { yo } from './yo';
import { arena } from './arena';
import { versionNueva } from './version';

export type NivelAlerta = 'interrumpe' | 'insignia';
export type TipoAlerta = 'permiso' | 'pregunta' | 'caida' | 'arena' | 'host' | 'revision' | 'subtareas' | 'hilo-terminado' | 'version';

export interface Alerta {
  id: string; // estable mientras dure la causa: así nada avisa dos veces
  nivel: NivelAlerta;
  tipo: TipoAlerta;
  titulo: string; // «NUB-071 · Migrar consultas» o el nombre de la terminal/host
  texto: string; // qué pasa, sin comando ni pregunta
  /** Cuerpo de la notificación del sistema si dice más que el del tipo (nunca el detalle). */
  cuerpo?: string;
  desde: string;
  tarjeta?: TarjetaVista;
  accion: { texto: string; run: () => void };
}

/** Lo que dice cada tipo; también el cuerpo de la notificación del sistema (nunca el detalle). */
export const TEXTO: Record<TipoAlerta, string> = {
  permiso: 'espera tu decisión', pregunta: 'espera tu respuesta', caida: 'la sesión se detuvo con la tarjeta en curso',
  arena: 'la arena se cayó', host: 'no responde', revision: 'pasó a revisión', subtareas: 'terminaron todas sus subtareas', 'hilo-terminado': 'la IA lo marcó terminado · confirmar',
  version: 'hay una versión nueva',
};
const CUERPO: Record<TipoAlerta, string> = {
  permiso: 'Un agente espera tu decisión.', pregunta: 'Un agente espera tu respuesta.', caida: 'Una sesión se detuvo.', arena: 'Una arena se cayó.',
  host: 'Un host no responde.', revision: '', subtareas: '', 'hilo-terminado': '', version: '',
};

const CLAVE_VISTAS = 'amnesia.alertas.vistas';
const refDe = (t: Pick<TarjetaVista, 'host' | 'tablero' | 'id'>) => `${t.host}/${t.tablero}/${t.id}`;
function leerVistas(): Record<string, string> {
  try { return JSON.parse(localStorage.getItem(CLAVE_VISTAS) ?? '{}') ?? {}; } catch { return {}; }
}

/** La tarjeta es tuya: asignada a ti o, sin responsable, con una sesión. */
export function esMia(t: Pick<TarjetaVista, 'responsable' | 'sesion'>, persona: string): boolean {
  return t.responsable ? t.responsable === persona : !!t.sesion;
}

function crear() {
  const { ui, setUi } = estado;
  const [vistas, setVistas] = createSignal<Record<string, string>>(leerVistas());
  const guardar = (v: Record<string, string>) => { setVistas(v); try { localStorage.setItem(CLAVE_VISTAS, JSON.stringify(v)); } catch { /* sin almacenamiento */ } };
  const marcarVista = (t: Pick<TarjetaVista, 'host' | 'tablero' | 'id'>) => guardar({ ...vistas(), [refDe(t)]: new Date().toISOString() });
  const noVista = (t: TarjetaVista) => { const v = vistas()[refDe(t)]; return !v || v < t.actualizada; };
  // La versión nueva se marca vista por su número: no vuelve hasta que salga otra.
  const claveVersion = (v: string) => `version:${v}`;
  const marcarVersionVista = (v: string) => guardar({ ...vistas(), [claveVersion(v)]: new Date().toISOString() });

  const abrir = (t: TarjetaVista) => { estado.abrirTarjeta({ host: t.host, tablero: t.tablero, id: t.id }, t.ws); setUi('pop', false); };
  const tituloDe = (t: TarjetaVista) => `${t.id} · ${t.titulo}`;

  const lista = createMemo<Alerta[]>(() => {
    const persona = yo();
    const out: Alerta[] = [];
    const conPermiso = new Set<string>();
    // Permisos pendientes: uno por pedido; la ventana de permiso es su acción.
    for (const p of permisos.pendientes()) {
      const t = p.tarjeta ? datos.tarjetas().find((x) => x.host === p.host && x.id === p.tarjeta) : undefined;
      if (t && !esMia(t, persona)) continue;
      if (t) conPermiso.add(refDe(t));
      const pregunta = p.tipo === 'pregunta';
      out.push({
        id: `permiso:${p.host}/${p.id}`, nivel: 'interrumpe', tipo: pregunta ? 'pregunta' : 'permiso', tarjeta: t, desde: '',
        titulo: t ? tituloDe(t) : `${p.agente}${p.terminal ? ` · ${p.terminal}` : ''}`, texto: pregunta ? TEXTO.pregunta : TEXTO.permiso,
        accion: { texto: pregunta ? 'Responder' : 'Decidir', run: () => { permisos.mostrar(p.id); setUi('pop', false); } },
      });
    }
    for (const t of datos.tarjetas()) {
      if (!esMia(t, persona) || t.gris) continue;
      const s = t.sesion;
      if (s?.estado === 'te-necesita' && !conPermiso.has(refDe(t))) {
        const tipo: TipoAlerta = s.necesita === 'permiso' ? 'permiso' : 'pregunta';
        out.push({
          id: `necesita:${refDe(t)}:${s.id}`, nivel: 'interrumpe', tipo, tarjeta: t, desde: s.desde, titulo: tituloDe(t), texto: TEXTO[tipo],
          accion: { texto: tipo === 'permiso' ? 'Decidir' : 'Responder', run: () => { verTerminal({ host: t.host, id: s.terminal, tarjeta: t.id, clave: `${t.host}/${s.terminal}`, cmd: [], estado: undefined }); setUi('pop', false); } },
        });
      } else if (s?.estado === 'falló') {
        out.push({
          id: `caida:${refDe(t)}:${s.id}`, nivel: 'interrumpe', tipo: 'caida', tarjeta: t, desde: s.desde, titulo: tituloDe(t), texto: TEXTO.caida,
          accion: { texto: 'Ver terminal', run: () => abrir(t) },
        });
      } else if (t.grupo === 'review' && noVista(t)) {
        out.push({ id: `revision:${refDe(t)}`, nivel: 'insignia', tipo: 'revision', tarjeta: t, desde: t.actualizada, titulo: tituloDe(t), texto: TEXTO.revision, accion: { texto: 'Revisar', run: () => abrir(t) } });
      } else if ((t.hijas ?? 0) > 0 && t.hijas_hechas === t.hijas && noVista(t)) {
        out.push({ id: `subtareas:${refDe(t)}`, nivel: 'insignia', tipo: 'subtareas', tarjeta: t, desde: t.actualizada, titulo: tituloDe(t), texto: TEXTO.subtareas, accion: { texto: 'Abrir', run: () => abrir(t) } });
      }
    }
    // Arenas caídas (P10 · tabla de 04): solo las que amnesia sigue en esta sesión, de tarjetas tuyas.
    for (const [clave, a] of Object.entries(arena.conocidos())) {
      if (a.estado !== 'caida') continue;
      const t = datos.tarjetas().find((x) => refDe(x) === clave);
      if (!t || !esMia(t, persona) || t.gris) continue;
      out.push({
        id: `arena:${clave}:${a.desde}`, nivel: 'interrumpe', tipo: 'arena', tarjeta: t, desde: a.desde, titulo: tituloDe(t), texto: TEXTO.arena,
        accion: { texto: 'Ver', run: () => { abrir(t); setUi('superficie', 'nav'); } },
      });
    }
    // Terminales sueltas (sin tarjeta) que esperan respuesta.
    for (const t of terminalesDe('need')) {
      if (t.tarjeta) continue;
      out.push({
        id: `terminal:${t.clave}:${t.estado?.desde ?? ''}`, nivel: 'interrumpe', tipo: 'pregunta', desde: t.estado?.desde ?? '',
        titulo: t.estado?.titulo || nombre(t), texto: TEXTO.pregunta,
        // «pide permiso», «espera una respuesta»… sin lo que pide: el SO guarda las notificaciones.
        cuerpo: t.estado?.agente === 'blocked' ? motivo(t.estado, false) : undefined,
        accion: { texto: 'Responder', run: () => { verTerminal(t); setUi('pop', false); } },
      });
    }
    // Hilos que la IA dio por terminados: novedad (azul) hasta que los confirmes.
    const wsH = hilos.ws();
    for (const h of hilos.lista()) {
      if (!wsH || estadoHilo(h) !== 'terminado') continue;
      const ref = { host: wsH.host, tablero: wsH.nombre, id: h.id };
      out.push({
        id: `hilo:${wsH.host}/${h.id}:terminado`, nivel: 'insignia', tipo: 'hilo-terminado', desde: h.actualizado ?? '',
        titulo: `${claveHilo(h)} · ${h.nombre}`, texto: TEXTO['hilo-terminado'],
        accion: { texto: 'Abrir', run: () => { estado.abrirHilo(ref, wsH.clave); setUi('pop', false); } },
      });
    }
    // Versión nueva de amnesia: novedad hasta marcarla vista; la de seguridad lo dice en su texto.
    const v = versionNueva.nueva();
    if (v && v.ultima && !vistas()[claveVersion(v.ultima)]) {
      const ultima = v.ultima;
      out.push({
        id: claveVersion(ultima), nivel: 'insignia', tipo: 'version', desde: v.publicada ?? '',
        titulo: `amnesia ${ultima}`,
        texto: `${v.seguridad ? 'actualización de seguridad' : TEXTO.version} · tienes ${v.actual}`,
        accion: {
          texto: 'Ver novedades',
          run: () => {
            if (v.url) window.open(v.url, '_blank', 'noopener,noreferrer');
            marcarVersionVista(ultima);
            setUi('pop', false);
          },
        },
      });
    }
    // Hosts que no responden (el propio no puede avisar de sí mismo).
    for (const h of datos.foto.resumen) {
      if (h.propio || h.estado === 'despierto') continue;
      out.push({
        id: `host:${h.host}`, nivel: 'interrumpe', tipo: 'host', desde: '', titulo: h.host, texto: TEXTO.host,
        accion: { texto: 'Reintentar', run: () => { void api.despertar(h.host).catch(() => undefined); } },
      });
    }
    return out;
  }, [], { equals: (a, b) => a.length === b.length && a.every((x, i) => x.id === b[i].id && x.titulo === b[i].titulo) });

  const interrumpen = createMemo(() => lista().filter((a) => a.nivel === 'interrumpe'));
  const novedades = createMemo(() => lista().filter((a) => a.nivel === 'insignia'));

  /** «Ya lo estás viendo»: la tarjeta abierta, con la pestaña del navegador a la vista. */
  const viendo = (a: Alerta) => !!a.tarjeta && ui.vista === 'card' && mismaRef(ui.cur, a.tarjeta) && document.visibilityState === 'visible';

  // Ver la tarjeta apaga su insignia (y la deja vista mientras siga abierta).
  createEffect(on(() => [ui.vista, ui.cur?.host, ui.cur?.tablero, ui.cur?.id, novedades().length] as const, () => {
    if (ui.vista !== 'card' || !ui.cur) return;
    if (novedades().some((a) => a.tarjeta && mismaRef(ui.cur, a.tarjeta))) marcarVista(ui.cur);
  }));

  // Toast y notificación del sistema: una vez por alerta nueva; lo que ya estaba al cargar no avisa.
  const avisadas = new Set<string>();
  let primera = true;
  createEffect(on(() => [interrumpen(), datos.conectado(), terminales.cargado()] as const, ([actuales, conectado, cargado]) => {
    if (!conectado || !cargado) return;
    const ids = new Set(actuales.map((a) => a.id));
    for (const id of [...avisadas]) if (!ids.has(id)) { avisadas.delete(id); avisos.resolver(id); }
    if (primera) { primera = false; actuales.forEach((a) => avisadas.add(a.id)); return; }
    for (const a of actuales) {
      if (avisadas.has(a.id)) continue;
      avisadas.add(a.id);
      notificar(a);
      // El permiso ya abre su ventana (P5): un toast encima sería avisar dos veces.
      if (a.tipo === 'permiso' || viendo(a)) continue;
      avisos.avisar({ nivel: 'interrumpe', clave: a.id, glifo: '●', texto: `${a.titulo} · ${a.texto}`, accion: { texto: a.accion.texto, onClick: a.accion.run } });
    }
  }));

  function notificar(a: Alerta) {
    if (typeof Notification === 'undefined' || !terminales.notifica() || terminales.permiso() !== 'granted') return;
    if (document.visibilityState === 'visible' && document.hasFocus()) return;
    try {
      const quien = a.tarjeta ? a.tarjeta.id : a.titulo;
      const n = new Notification(a.tipo === 'host' ? `${quien} no responde` : a.tipo === 'arena' ? `${quien} · arena caída` : `${quien} te necesita`, { body: a.cuerpo || CUERPO[a.tipo], tag: a.id });
      n.onclick = () => { window.focus(); a.accion.run(); n.close(); };
    } catch { /* el navegador no deja notificar */ }
  }

  const marcarTodoVisto = () => {
    const v = { ...vistas() };
    const ahora = new Date().toISOString();
    for (const a of novedades()) {
      if (a.tarjeta) v[refDe(a.tarjeta)] = ahora;
      else if (a.tipo === 'version') v[a.id] = ahora;
    }
    guardar(v);
  };

  return { lista, interrumpen, novedades, marcarVista, marcarTodoVisto, viendo };
}

export const alertas = createRoot(crear);
