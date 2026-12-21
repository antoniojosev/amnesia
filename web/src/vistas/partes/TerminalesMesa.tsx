// Terminales en la Mesa: las que te necesitan (agente bloqueado o comando largo que falló) y
// las que trabajan, según el sensor del daemon. Una terminal de una tarjeta que ya aparece en
// ese mismo grupo no se repite.
import { Show } from 'solid-js';
import { GLIFO, datos, hace } from '../../lib/datos';
import { nombre, verTerminal, type TerminalVista } from '../../lib/terminales';
import { COLOR_ATENCION, fallo } from '../../lib/sensor';
import MandarA from '../../componentes/MandarA';
import { Boton } from '../../componentes/base';

const base = (ruta: string) => ruta.split('/').pop() || ruta;

const donde = (t: TerminalVista) => {
  const distro = datos.foto.hosts.find((h) => h.host === t.host && !h.propio)?.distro;
  return [t.tarjeta ?? '', t.dir ? base(t.dir) : '', distro ?? ''].filter(Boolean).join(' · ');
};
const etiqueta = (t: TerminalVista) => (t.atencion === 'necesita' ? (t.estado?.agente === 'blocked' ? 'TE NECESITA' : 'FALLÓ') : 'TRABAJANDO');
const color = (t: TerminalVista) => COLOR_ATENCION[t.atencion === 'necesita' ? 'necesita' : 'trabaja'];
const glifo = (t: TerminalVista) => (t.atencion === 'necesita' ? GLIFO.fail : GLIFO.work);
const cuando = (t: TerminalVista) => hace(t.estado?.desde);
/** Qué se manda con «Mandar a…»: el comando que falló o, si es un agente bloqueado, lo que se ve en su pantalla. */
const cuanto = (t: TerminalVista) => (t.estado && fallo(t.estado) ? 'fallo' : 'pantalla');

export function TarjetaTerminal(p: { t: TerminalVista }) {
  const t = () => p.t;
  return (
    <div class="h-tarjeta" data-terminal={t().id} data-atencion={t().atencion} onClick={() => verTerminal(t())} style={{
      background: 'var(--fondo-panel)', border: '1px solid var(--fondo-control)', 'border-radius': 'var(--r-panel)', padding: 'var(--e-8) var(--e-12)', display: 'flex',
      'flex-direction': 'column', gap: 'var(--e-8)', cursor: 'pointer',
    }}>
      <div style={{ display: 'flex', gap: '8px', 'align-items': 'flex-start' }}>
        <span style={{ font: 'var(--m-meta)', color: glifo(t())[1], width: '10px', flex: 'none', 'padding-top': '3px' }}>{glifo(t())[0]}</span>
        <span style={{ flex: '1', font: 'var(--t-base)', color: 'var(--texto)', 'text-wrap': 'pretty' }}>
          {t().estado?.titulo || nombre(t())}
        </span>
        <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)', border: '1px solid var(--fondo-hover)', 'border-radius': 'var(--r-insignia)', padding: '0 var(--e-4)', height: '16px', display: 'inline-flex', 'align-items': 'center' }}>terminal</span>
      </div>
      <div style={{ display: 'flex', 'flex-wrap': 'wrap', 'padding-left': '18px', font: 'var(--m-meta)', color: 'var(--texto-meta)', gap: 'var(--e-8)' }}>
        <span>{t().id}</span>
        <Show when={donde(t())}><span>{donde(t())}</span></Show>
      </div>
      <div style={{ 'margin-left': '18px', display: 'flex', gap: 'var(--e-8)', font: 'var(--t-2)', color: t().atencion === 'necesita' ? 'var(--error-texto)' : 'var(--trabajando-texto)' }}>
        <span style={{ font: 'var(--t-meta)', 'text-transform': 'uppercase', color: color(t()), 'padding-top': '2px', 'white-space': 'nowrap' }}>{etiqueta(t())}</span>
        <span style={{ 'min-width': '0', 'overflow-wrap': 'anywhere' }}>{t().motivo}</span>
      </div>
      <div style={{ 'margin-left': '18px', display: 'flex', 'align-items': 'center', gap: '6px' }}>
        <Boton pequeno onClick={(e: MouseEvent) => { e.stopPropagation(); verTerminal(t()); }}>{t().atencion === 'necesita' ? 'Ver terminal' : 'Abrir'}</Boton>
        <Show when={t().atencion === 'necesita'}>
          <MandarA host={t().host} terminal={t().id} cuanto={cuanto(t())} variante="texto" />
        </Show>
        <span style={{ flex: '1' }} />
        <span style={{ font: 'var(--t-meta)', color: 'var(--texto-meta)' }}>{cuando(t())}</span>
      </div>
    </div>
  );
}

/** Fila de la Lista (mismas columnas que FilaLista de la Mesa). */
export function FilaTerminal(p: { t: TerminalVista; columnas: string }) {
  const t = () => p.t;
  const elip = { overflow: 'hidden', 'text-overflow': 'ellipsis', 'white-space': 'nowrap' } as const;
  return (
    <div class="h-fila" data-terminal={t().id} data-atencion={t().atencion} onClick={() => verTerminal(t())} style={{
      display: 'grid', 'grid-template-columns': p.columnas, 'align-items': 'center', height: '32px', 'border-radius': '6px',
      font: 'var(--t-base)', cursor: 'pointer',
    }}>
      <span style={{ font: 'var(--m-base)', color: glifo(t())[1], 'padding-left': '4px' }}>{glifo(t())[0]}</span>
      <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)', ...elip }}>{t().id}</span>
      <span style={{ color: 'var(--texto)', 'padding-right': '12px', ...elip }}>{t().estado?.titulo || nombre(t())}</span>
      <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>terminal</span>
      <span style={{ display: 'flex', 'align-items': 'center', gap: '6px', 'min-width': '0' }}>
        <span style={{ font: 'var(--t-2)', color: t().atencion === 'necesita' ? 'var(--error-texto)' : 'var(--trabajando-texto)', ...elip }}>{t().motivo}</span>
        <Show when={t().atencion === 'necesita'}>
          <MandarA host={t().host} terminal={t().id} cuanto={cuanto(t())} variante="icono" />
        </Show>
      </span>
      <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)', ...elip }}>{donde(t()) || '—'}</span>
      <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>—</span>
      <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>{cuando(t())}</span>
    </div>
  );
}
