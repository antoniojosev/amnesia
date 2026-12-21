// Tarjeta flotante «te necesita»: aparece abajo a la derecha cuando una terminal que no tienes
// a la vista está bloqueada (un agente espera) o terminó con error un comando largo. «Ver el
// error» abre su pestaña. «Aprobar» abre la ventana del permiso que esa terminal espera (si el agente
// lo pidió con la interfaz abierta; si no, queda apagado). «Mandar a…» lleva el comando que falló (o lo que
// se ve en la pantalla de un agente bloqueado) a otra sesión viva del workspace.
import { For, Show, createMemo } from 'solid-js';
import { estado } from '../lib/ui';
import { terminales, esVisible, nombre, verTerminal } from '../lib/terminales';
import { COLOR_ATENCION, fallo } from '../lib/sensor';
import MandarA from './MandarA';
import { permisos } from '../lib/permisos';

const MAX = 3;
const hueco = {
  height: '24px', padding: '0 10px', 'border-radius': '6px', border: '1px solid var(--fondo-hover)', background: 'transparent', color: 'var(--texto-meta)',
  font: '500 12px var(--sans)', cursor: 'not-allowed',
} as const;

export default function AvisoTerminales() {
  const { ui } = estado;
  const pendientes = createMemo(() => terminales.necesitan().filter((t) => !terminales.estaDescartada(t) && !esVisible(t)));
  const ofrecerNotificar = () => terminales.permiso() === 'default' && !terminales.notifica();
  return (
    <Show when={pendientes().length > 0}>
      <div role="alert" aria-label="Terminales que te necesitan" data-aviso-terminales style={{
        position: 'absolute', right: '16px', bottom: `${ui.terminal === 'acoplada' ? ui.dockAlto + 16 : 16}px`, width: '340px', 'z-index': '40',
        display: 'flex', 'flex-direction': 'column', gap: '8px',
      }}>
        <For each={pendientes().slice(0, MAX)}>{(t) => (
          <div data-aviso-terminal={t.id} style={{
            background: 'var(--fondo-panel)', border: `1px solid ${COLOR_ATENCION.necesita}`, 'border-radius': '10px', padding: '10px 12px',
            'box-shadow': '0 12px 32px rgba(0,0,0,.5)', display: 'flex', 'flex-direction': 'column', gap: '8px',
          }}>
            <div style={{ display: 'flex', 'align-items': 'center', gap: '8px' }}>
              <span aria-hidden="true" style={{ width: '8px', height: '8px', 'border-radius': '50%', background: COLOR_ATENCION.necesita, flex: 'none' }} />
              <span style={{ flex: '1', 'min-width': '0', 'font-size': '13px', 'font-weight': '600', color: 'var(--texto)', overflow: 'hidden', 'text-overflow': 'ellipsis', 'white-space': 'nowrap' }}>
                {t.estado?.titulo || nombre(t)} te necesita
              </span>
              <button type="button" aria-label="Descartar el aviso" title="Descartar" onClick={() => terminales.descartar(t)} style={{
                border: 'none', background: 'transparent', color: 'var(--texto-meta)', 'font-size': '14px', cursor: 'pointer', padding: '0 2px',
              }}>×</button>
            </div>
            <div style={{ 'font-size': '12px', color: 'var(--texto-2)', 'overflow-wrap': 'anywhere', 'max-height': '72px', overflow: 'hidden' }}>{t.motivo}</div>
            <div style={{ display: 'flex', gap: '6px', 'flex-wrap': 'wrap' }}>
              <button type="button" onClick={() => verTerminal(t)} style={{
                height: '24px', padding: '0 10px', 'border-radius': '6px', border: 'none', background: 'var(--fondo-activo)', color: 'var(--texto)',
                font: '500 12px var(--sans)', cursor: 'pointer',
              }}>Ver el error</button>
              <Show when={permisos.deTerminal(t.host, t.id)} fallback={
                <button type="button" disabled data-hueco="aprobar" title="Aprobar desde aquí se activa cuando el agente pide un permiso con amnesia abierta" style={hueco}>Aprobar</button>
              }>{(pd) => (
                <button type="button" data-aprobar-permiso={pd().id} title="Ver lo que pide y decidir" onClick={() => permisos.mostrar(pd().id)} style={{
                  height: '24px', padding: '0 10px', 'border-radius': '6px', border: 'none', background: 'var(--primario)', color: 'var(--sobre-primario)', font: '500 12px var(--sans)', cursor: 'pointer',
                }}>Aprobar</button>
              )}</Show>
              <MandarA host={t.host} terminal={t.id} cuanto={t.estado && fallo(t.estado) ? 'fallo' : 'pantalla'} variante="texto" />
            </div>
          </div>
        )}</For>
        <Show when={pendientes().length > MAX}>
          <div style={{ 'font-size': '11.5px', color: 'var(--texto-meta)', 'text-align': 'right' }}>y {pendientes().length - MAX} más en la Mesa</div>
        </Show>
        <Show when={ofrecerNotificar()}>
          <button type="button" data-notificar onClick={() => void terminales.activarNotificaciones()} style={{
            'align-self': 'flex-end', border: 'none', background: 'transparent', color: 'var(--enlace)', 'font-size': '11.5px', cursor: 'pointer', padding: '0',
          }}>Avisarme también con una notificación del navegador</button>
        </Show>
      </div>
    </Show>
  );
}
