// Superficie Bitácora (P4 · H42): solo añadir. Bitácora + decisiones + problemas por fecha en columnas
// fecha · autor (avatar, «agente» o «amnesia») · tipo · texto; repeticiones seguidas en «×N». Campo de nota al pie:
// ↵ nota · «/dec qué — por qué» decisión · «/prob texto» problema.
import { For, Show, createMemo, createSignal } from 'solid-js';
import { abierta } from '../../lib/abierta';
import { api } from '../../lib/api';
import { estado } from '../../lib/ui';
import { yo } from '../../lib/yo';
import type { Autor } from '../../lib/tipos';
import { Pildora, type TonoPildora } from '../../componentes/base';
import { Vacio, hora, MESES } from './comun';

// H42: columnas fecha · autor · tipo · texto; los filtros usan los mismos tipos.
type Tipo = 'decision' | 'problema' | 'commit' | 'cierre' | 'nota';
/** Autor: una persona (avatar), el agente o «amnesia» (sistema y cierres). */
interface Quien { nombre: string; tipo: 'persona' | 'agente' | 'amnesia' }
interface Fila { ts: string; quien: Quien; texto: string; detalle?: string; tipo: Tipo; veces: number }
const TIPOS: Record<Tipo, { etq: string; filtro: string; tono: TonoPildora }> = {
  decision: { etq: 'decisión', filtro: 'decisiones', tono: 'atencion' },
  problema: { etq: 'problema', filtro: 'problemas', tono: 'error' },
  commit: { etq: 'commit', filtro: 'commits', tono: 'ok' },
  cierre: { etq: 'cierre', filtro: 'cierres', tono: 'otro' },
  nota: { etq: 'nota', filtro: 'notas', tono: 'neutra' },
};
const FILTROS: [string, Tipo | 'todo'][] = [['todo', 'todo'], ...(Object.keys(TIPOS) as Tipo[]).map((k): [string, Tipo] => [TIPOS[k].filtro, k])];

function actor(a: Autor): Quien {
  if (a.id.startsWith('cierre:') || a.tipo === 'sistema') return { nombre: 'amnesia', tipo: 'amnesia' };
  if (a.tipo === 'agente') return { nombre: 'agente', tipo: 'agente' };
  if (a.tipo === 'commit') return { nombre: 'amnesia', tipo: 'amnesia' };
  const n = a.persona || a.id || a.tipo;
  return { nombre: n === yo() ? 'tú' : n, tipo: 'persona' };
}

function Autor(p: { q: Quien }) {
  return (
    <span class="bt-autor" title={p.q.nombre}>
      <Show when={p.q.tipo === 'persona'} fallback={<span class="bt-autor__texto" classList={{ 'bt-autor__texto--agente': p.q.tipo === 'agente' }}>{p.q.nombre}</span>}>
        <span class="bt-avatar" aria-label={p.q.nombre}>{p.q.nombre.slice(0, 1).toUpperCase()}</span>
      </Show>
    </span>
  );
}

function cuando(iso: string) {
  const d = new Date(iso), h = new Date(), ayer = new Date(h.getTime() - 86400000);
  if (d.toDateString() === h.toDateString()) return hora(iso);
  if (d.toDateString() === ayer.toDateString()) return 'ayer';
  return `${d.getDate()} ${MESES[d.getMonth()]}`;
}

/** «/dec qué — por qué» (también «:» o «porque»), «/prob texto» o una nota. */
export function leerEntrada(t: string): { tipo: 'nota' | 'problema' | 'decision'; texto: string; porQue?: string } {
  const s = t.trim();
  const dec = /^\/dec(?:isi[oó]n)?\s+(.*)$/is.exec(s);
  if (dec) {
    const [que, ...resto] = dec[1].split(/\s+[—–-]\s+|:\s+|\s+porque\s+/i);
    return { tipo: 'decision', texto: que.trim(), porQue: resto.join(' ').trim() || undefined };
  }
  const prob = /^\/prob(?:lema)?\s+(.*)$/is.exec(s);
  if (prob) return { tipo: 'problema', texto: prob[1].trim() };
  return { tipo: 'nota', texto: s };
}

export default function Bitacora() {
  const [filtro, setFiltro] = createSignal<Tipo | 'todo'>('todo');
  const filas = createMemo<Fila[]>(() => {
    const d = abierta.detalle();
    if (!d) return [];
    const out: Fila[] = [];
    for (const e of d.bitacora ?? []) {
      const tipo: Tipo = e.autor.tipo === 'commit' ? 'commit' : e.autor.id.startsWith('cierre:') || /^cierre/i.test(e.texto) ? 'cierre' : 'nota';
      out.push({ ts: e.ts, quien: actor(e.autor), texto: e.texto, tipo, veces: 1 });
    }
    for (const x of d.decisiones ?? []) {
      const alt = x.alternativas?.length ? ` Alternativa descartada: ${x.alternativas.join(', ')}.` : '';
      out.push({ ts: x.ts, quien: actor(x.autor), texto: x.que, detalle: `${x.por_que ?? ''}${alt}`.trim(), tipo: 'decision', veces: 1 });
    }
    for (const p of d.problemas ?? []) out.push({ ts: p.ts, quien: actor(p.autor), texto: p.texto, tipo: 'problema', veces: 1 });
    return out.sort((a, b) => (a.ts < b.ts ? 1 : a.ts > b.ts ? -1 : 0));
  });
  // Repeticiones consecutivas idénticas (mismo tipo, autor y texto) en una fila «×N», con la fecha más reciente.
  const agrupar = (xs: Fila[]) => xs.reduce<Fila[]>((acc, f) => {
    const u = acc[acc.length - 1];
    if (u && u.tipo === f.tipo && u.texto === f.texto && u.detalle === f.detalle && u.quien.nombre === f.quien.nombre) acc[acc.length - 1] = { ...u, veces: u.veces + 1 };
    else acc.push(f);
    return acc;
  }, []);
  const vistas = () => agrupar(filas().filter((f) => filtro() === 'todo' || f.tipo === filtro()));

  const [texto, setTexto] = createSignal('');
  const [err, setErr] = createSignal('');
  const [enviando, setEnviando] = createSignal(false);
  const leida = () => leerEntrada(texto());
  async function anadir() {
    const e = leida();
    if (!e.texto) return;
    if (e.tipo === 'decision' && !e.porQue) { setErr('Una decisión necesita el porqué: «/dec qué — por qué».'); return; }
    const c = estado.ui.cur!;
    setEnviando(true); setErr('');
    try {
      if (e.tipo === 'decision') await api.accion(c.host, c.tablero, c.id, 'decision', { que: e.texto, por_que: e.porQue });
      else await api.accion(c.host, c.tablero, c.id, e.tipo, { texto: e.texto });
      setTexto('');
      await abierta.refetch();
    } catch (x) { setErr(x instanceof Error ? x.message : String(x)); } finally { setEnviando(false); }
  }

  return (
    <div data-superficie="log" style={{
      flex: '1', 'min-height': '0', margin: '0 12px 12px', background: 'var(--fondo-hondo)', 'border-radius': 'var(--r-panel)',
      border: '1px solid var(--borde)', display: 'flex', 'flex-direction': 'column', overflow: 'hidden',
    }}>
      <div style={{ display: 'flex', 'align-items': 'center', gap: '12px', padding: '16px 24px 12px', 'flex-wrap': 'wrap' }}>
        <span class="i-etq">Bitácora · solo añadir</span>
        <span style={{ flex: '1' }} />
        <span role="tablist" aria-label="Filtrar por tipo" class="bt-filtros">
          <For each={FILTROS}>{([nombre, k]) => (
            <button type="button" role="tab" class="bt-filtro" aria-selected={filtro() === k} data-filtro-bitacora={k} onClick={() => setFiltro(k)}>{nombre}</button>
          )}</For>
        </span>
      </div>
      <div style={{ flex: '1', 'min-height': '0', overflow: 'auto', padding: '0 24px' }}>
        <Show when={vistas().length > 0} fallback={<Vacio>sin entradas</Vacio>}>
          <For each={vistas()}>{(f) => (
            <div data-entrada={f.tipo} class="bt-fila">
              <span class="bt-fecha" title={new Date(f.ts).toLocaleString()}>{cuando(f.ts)}</span>
              <Autor q={f.quien} />
              <span><Pildora tono={TIPOS[f.tipo].tono} sans>{TIPOS[f.tipo].etq}</Pildora></span>
              <span style={{ color: 'var(--texto-2)', 'text-wrap': 'pretty', 'min-width': '0', 'overflow-wrap': 'anywhere' }}>
                <span style={{ color: f.tipo === 'decision' || f.tipo === 'problema' ? 'var(--texto)' : undefined }}>{f.texto}</span>
                <Show when={f.veces > 1}><span class="bt-veces" title={`${f.veces} veces seguidas`}>×{f.veces}</span></Show>
                <Show when={f.detalle}><span style={{ display: 'block', color: 'var(--texto-meta)', 'margin-top': '2px' }}>{f.detalle}</span></Show>
              </span>
            </div>
          )}</For>
        </Show>
      </div>
      <div style={{ 'border-top': '1px solid var(--borde)', padding: '10px 16px', display: 'flex', 'flex-direction': 'column', gap: '6px', background: 'var(--fondo-panel)' }}>
        <div style={{ display: 'flex', gap: '10px', 'align-items': 'center' }}>
          <Show when={leida().tipo !== 'nota'}>
            <Pildora tono={leida().tipo === 'decision' ? 'atencion' : 'error'} sans>{leida().tipo === 'decision' ? 'decisión' : 'problema'}</Pildora>
          </Show>
          <input data-nota-bitacora class="b-entrada" style={{ flex: '1' }} value={texto()} disabled={enviando()}
            placeholder="Añadir una nota, decisión o problema…"
            onInput={(e) => { setTexto(e.currentTarget.value); setErr(''); }}
            onKeyDown={(e) => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); void anadir(); } }} />
          <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)', 'white-space': 'nowrap' }}>↵ nota · /dec · /prob</span>
        </div>
        <Show when={err()}><span style={{ font: 'var(--t-2)', color: 'var(--error)' }}>{err()}</span></Show>
      </div>
    </div>
  );
}
