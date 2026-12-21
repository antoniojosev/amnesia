// Tablero › Hilos (H21): los hilos del workspace en lista, agrupados (Esperan tu confirmación · Hoy · Ayer ·
// Esta semana). Columnas: ID · nombre y última sesión · rama · sesiones · diff · PR · cuándo (o la acción:
// Confirmar, Responder, Decidir). La barra es la del tablero (Tablero.tsx): el mismo buscador y el panel
// de filtros (sesiones de tarjetas, ocultar confirmados, repos). Clic selecciona (el inspector la muestra),
// doble clic o ↵ la abre en un tab.
import { For, Show, createMemo } from 'solid-js';
import { estado, type RefTarjeta } from '../lib/ui';
import { datos, hace, GLIFO, type TarjetaVista } from '../lib/datos';
import { api, type HiloVista } from '../lib/api';
import { claveHilo, estadoHilo, glifoHilo, hilos, nombreHilo } from '../lib/hilos';
import { permisos } from '../lib/permisos';
import { terminales as sensor, claveTerminal } from '../lib/terminales';
import { textoDiff } from '../componentes/comunes';
import { Boton } from '../componentes/base';
import { baseRepo, filtros } from '../lib/filtros';
import { coincide } from '../lib/busqueda';
import { avisos } from '../lib/avisos';
import { textoError, abrir as abrirTarjeta } from './partes/acciones';

interface Fila {
  clave: string; id: string; nombre: string; linea: string; lineaAtencion: boolean; rama: string; ses: number;
  diff?: { anadidas: number; quitadas: number } | null; pr: number; cuando: string; fecha: Date;
  glifo: [string, string]; grupo: 'confirmar' | 'hoy' | 'ayer' | 'semana'; apagada: boolean;
  accion?: { texto: string; correr: () => void };
  hilo?: HiloVista; tarjeta?: TarjetaVista;
}

const dia = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
function grupoDe(d: Date): Fila['grupo'] {
  const dias = Math.round((dia(new Date()) - dia(d)) / 86400000);
  return dias <= 0 ? 'hoy' : dias === 1 ? 'ayer' : 'semana';
}
function cuando(d: Date): string {
  const g = grupoDe(d);
  const hm = `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
  if (g === 'hoy') return hace(d.toISOString());
  if (g === 'ayer') return `ayer ${hm}`;
  const dias = Math.round((dia(new Date()) - dia(d)) / 86400000);
  return dias < 7 ? ['dom', 'lun', 'mar', 'mié', 'jue', 'vie', 'sáb'][d.getDay()] : `hace ${Math.floor(dias / 7)} sem`;
}
const GRUPOS: [Fila['grupo'], string][] = [['confirmar', 'Esperan tu confirmación'], ['hoy', 'Hoy'], ['ayer', 'Ayer'], ['semana', 'Esta semana']];

export default function Sesiones() {
  const { ui, setUi } = estado;
  const ws = () => datos.workspaces().find((w) => w.clave === ui.ws);
  const ref = (h: HiloVista): RefTarjeta => ({ host: ws()!.host, tablero: ws()!.nombre, id: h.id });

  const correr = async (f: () => Promise<unknown>, ok: string) => {
    try { await f(); avisos.avisar({ glifo: '✓', texto: ok }); hilos.refrescar(); } catch (e) { avisos.avisar({ glifo: '✕', texto: textoError(e) }); }
  };

  const filas = createMemo<Fila[]>(() => {
    const w = ws();
    if (!w) return [];
    const { f } = filtros;
    const q = f.busqueda.trim();
    const pasaRepo = (r: string | undefined) => !f.repos.length || f.repos.some((x) => baseRepo(x) === baseRepo(r ?? ''));
    const out: Fila[] = [];
    for (const h of hilos.lista()) {
      const e = estadoHilo(h);
      if (e === 'archivado') continue;
      if (f.sinConfirmados && e === 'confirmado') continue;
      if (!pasaRepo(h.repo)) continue;
      if (q && !coincide(q, [claveHilo(h), h.nombre, h.resumen, h.ultima?.texto, h.rama, h.repo])) continue;
      const fecha = new Date(h.actualizado || h.creado || Date.now());
      const permiso = h.terminal ? permisos.deTerminal(w.host, h.terminal) : undefined;
      const pide = h.terminal ? sensor.lista().find((t) => t.clave === claveTerminal(w.host, h.terminal!))?.atencion === 'necesita' : false;
      let linea = h.ultima?.texto ? `${h.ultima.agente ? `${h.ultima.agente} · ` : ''}${h.ultima.texto}` : h.resumen || '';
      let lineaAtencion = false;
      let accion: Fila['accion'];
      if (e === 'terminado') {
        linea = `la IA lo marcó terminado${h.resumen ? ` · «${h.resumen}»` : ''}`; lineaAtencion = true;
        accion = { texto: 'Confirmar', correr: () => void correr(() => api.confirmarHilo(w.host, w.nombre, h.id), `${claveHilo(h)} confirmado`) };
      } else if (permiso) {
        linea = `● ${permiso.herramienta} pide permiso`; lineaAtencion = true;
        accion = { texto: 'Decidir', correr: () => permisos.mostrar(permiso.id) };
      } else if (pide) {
        linea = `● ${linea || 'te necesita'}`; lineaAtencion = true;
        accion = { texto: 'Responder', correr: () => estado.abrirHilo(ref(h), w.clave) };
      } else if (e === 'confirmado') {
        linea = `confirmado por ti${h.resumen ? ` · «${h.resumen}»` : ''}`;
      }
      // Comparte rama con otros hilos vivos del mismo repo.
      if (!lineaAtencion && h.rama && h.vivas === 0) {
        const otros = hilos.lista().filter((o) => o.id !== h.id && o.vivas > 0 && o.repo === h.repo && o.rama === h.rama);
        if (otros.length) { linea = `● comparte ${h.rama} con ${otros.map(claveHilo).join(' y ')}, que ${otros.length === 1 ? 'está vivo' : 'están vivos'}`; lineaAtencion = true; }
      }
      out.push({
        clave: claveHilo(h), id: h.id, nombre: nombreHilo(h) || 'sin nombre todavía', linea, lineaAtencion, rama: h.rama ?? '', ses: h.sesiones,
        diff: h.diff, pr: h.pr ?? 0, cuando: cuando(fecha), fecha, glifo: permiso || pide ? ['●', 'var(--atencion)'] : glifoHilo(h),
        grupo: e === 'terminado' ? 'confirmar' : grupoDe(fecha), apagada: e === 'confirmado', accion, hilo: h,
      });
    }
    if (f.sesionesDeTarjetas) {
      for (const t of datos.porWs(ui.ws).filter((x) => !!x.sesion)) {
        if (!pasaRepo(t.repo)) continue;
        if (q && !coincide(q, [t.id, t.titulo, t.rama, t.repo, t.sesion?.motivo])) continue;
        const fecha = new Date(t.sesion!.desde || t.actualizada);
        out.push({
          clave: t.id, id: t.id, nombre: t.titulo, linea: `${t.sesion!.agente} · ${t.sesion!.estado.replace('-', ' ')}${t.sesion!.motivo ? ` · ${t.sesion!.motivo}` : ''}`,
          lineaAtencion: t.ag === 'need', rama: t.rama ?? '', ses: 1, diff: t.diff, pr: 0, cuando: cuando(fecha), fecha,
          glifo: GLIFO[t.ag], grupo: grupoDe(fecha), apagada: false, tarjeta: t,
          accion: t.ag === 'need' ? { texto: 'Responder', correr: () => abrirTarjeta(t) } : undefined,
        });
      }
    }
    return out.sort((a, b) => b.fecha.getTime() - a.fecha.getTime());
  });

  const abrirFila = (f: Fila) => {
    if (f.hilo && ws()) estado.abrirHilo(ref(f.hilo), ws()!.clave);
    else if (f.tarjeta) abrirTarjeta(f.tarjeta);
  };
  const seleccionar = (f: Fila) => { if (f.hilo) setUi('selHilo', f.hilo.id); else if (f.tarjeta) setUi('sel', { host: f.tarjeta.host, tablero: f.tarjeta.tablero, id: f.tarjeta.id }); };

  return (
    <div class="se-lista" data-sesiones role="listbox" aria-label="Hilos" onClick={(e) => { if (e.target === e.currentTarget) setUi('selHilo', null); }}>
      <div class="se-fila se-fila--cab"><span /><span>ID</span><span>Nombre · última sesión</span><span>Rama</span><span>Sesiones</span><span>Diff</span><span>PR</span><span class="se-der">Cuándo</span></div>
      <Show when={filas().length} fallback={
        <div class="tb-vacio-bloque" data-vacio-hilos>
          <Show when={!hilos.error()} fallback={<>No se pudieron leer los hilos: {hilos.error()}.</>}>
            <Show when={filtros.f.busqueda.trim()} fallback={<>
              <span>Sin hilos esta semana.</span>
              <Boton pequeno onClick={() => setUi('nuevoHilo', { repo: ui.boardRepo })}>Nuevo hilo</Boton>
            </>}>
              <span>Ningún hilo coincide con «{filtros.f.busqueda.trim()}».</span>
              <Boton pequeno onClick={() => filtros.setF('busqueda', '')}>Limpiar la búsqueda</Boton>
            </Show>
          </Show>
        </div>
      }>
        <For each={GRUPOS}>{([g, nombre]) => {
          const del = () => filas().filter((f) => f.grupo === g);
          return (
            <Show when={del().length}>
              <div class="se-grupo" classList={{ 'se-grupo--atencion': g === 'confirmar' }}>{nombre}{g === 'confirmar' ? ` · ${del().length}` : ''}</div>
              <For each={del()}>{(f) => (
                <div class="se-fila" role="option" tabIndex={0} data-sesion-fila={f.clave}
                  aria-selected={!!f.hilo && ui.selHilo === f.hilo.id}
                  classList={{ 'se-fila--confirmar': g === 'confirmar', 'se-fila--apagada': f.apagada, 'se-fila--sel': !!f.hilo && ui.selHilo === f.hilo.id }}
                  onClick={() => seleccionar(f)} onDblClick={() => abrirFila(f)} onKeyDown={(e) => { if (e.key === 'Enter') abrirFila(f); }}>
                  <span style={{ font: 'var(--m-meta)', color: f.glifo[1] }}>{f.glifo[0]}</span>
                  <span class="se-id" style={{ color: ws()?.color }}>{f.clave}</span>
                  <span class="se-nombre"><b>{f.nombre}</b><Show when={f.linea}><span classList={{ 'se-atencion': f.lineaAtencion }}>{f.linea}</span></Show></span>
                  <span class="se-mono se-meta" title={f.rama}>{f.rama ? `⑂ ${f.rama}` : '—'}</span>
                  <span class="se-meta">{f.ses}</span>
                  <span class="se-mono"><Show when={textoDiff(f.diff)} fallback={<span class="se-meta">—</span>}>
                    <span style={{ color: 'var(--ok-texto)' }}>+{f.diff!.anadidas}</span>{f.diff!.quitadas ? <> <span style={{ color: 'var(--error-texto)' }}>−{f.diff!.quitadas}</span></> : ''}
                  </Show></span>
                  <span class="se-mono">{f.pr > 0 ? <span style={{ color: 'var(--enlace)' }}>#{f.pr}</span> : <span class="se-meta">sin PR</span>}</span>
                  <span class="se-der">
                    <Show when={f.accion} fallback={<span class="se-meta">{f.cuando}</span>}>
                      <Boton pequeno variante="primaria" data-accion-sesion={f.accion!.texto} onClick={(e) => { e.stopPropagation(); f.accion!.correr(); }}>{f.accion!.texto}</Boton>
                    </Show>
                  </span>
                </div>
              )}</For>
            </Show>
          );
        }}</For>
      </Show>
    </div>
  );
}
