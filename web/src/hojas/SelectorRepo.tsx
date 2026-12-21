// Selector de repo de la hoja Nuevo (H28): el mismo en Tarjeta e Hilo. Con 8 repos o menos, chips; con
// más, un campo que abre una lista con búsqueda (recientes primero, ↵ elige el primero). «Sin repo» solo
// donde vale (la tarjeta puede ser solo registro) y «Añadir repo…» como enlace.
import { For, Show, createMemo, createSignal } from 'solid-js';
import { Boton, Chip, Flotante } from '../componentes/base';
import { Icono } from '../componentes/comunes';

export const MAX_CHIPS_REPO = 8;
const nombreCorto = (r: string) => r.split('/').filter(Boolean).pop() ?? r;

export interface PropsSelectorRepo {
  id?: string;
  repos: string[];
  valor: string | null;
  onElegir: (r: string | null) => void;
  /** «3 tarjetas»: a la derecha de cada opción de la lista. */
  meta?: (r: string) => string;
  /** Aviso corto del repo («sin commits») con su explicación larga en el title. */
  aviso?: (r: string) => { corto: string; largo: string } | undefined;
  recientes?: string[];
  /** Ofrece «Sin repo» (la tarjeta queda como registro). */
  sinRepo?: boolean;
  onAnadir?: () => void;
  nombreWs?: string;
}

export default function SelectorRepo(p: PropsSelectorRepo) {
  const [abierto, setAbierto] = createSignal(false);
  const [q, setQ] = createSignal('');
  let campo!: HTMLButtonElement;
  const recientes = () => p.recientes ?? [];
  const opciones = createMemo(() => {
    const t = q().trim().toLowerCase();
    return p.repos.filter((r) => !t || r.toLowerCase().includes(t))
      .sort((a, b) => Number(recientes().includes(b)) - Number(recientes().includes(a)));
  });
  const elegir = (r: string | null) => { p.onElegir(r); setAbierto(false); setQ(''); };

  return (
    <Show when={p.repos.length > MAX_CHIPS_REPO} fallback={
      <div class="h-chips" id={p.id} role="group" aria-label="Repo" data-nt-repo-chips>
        <For each={p.repos} fallback={<span class="b-campo__ayuda">sin repos en {p.nombreWs ?? 'este workspace'}</span>}>{(r) => (
          <Chip mono activo={p.valor === r} data-repo-opcion={r} title={p.aviso?.(r)?.largo ?? r} onClick={() => p.onElegir(r)}
            meta={p.aviso?.(r)?.corto}>▦ {nombreCorto(r)}</Chip>
        )}</For>
        <Show when={p.sinRepo}><Chip activo={p.valor === null} data-repo-opcion="" onClick={() => p.onElegir(null)}>sin repo</Chip></Show>
        <Show when={p.onAnadir}><Boton variante="enlace" onClick={() => p.onAnadir!()}>Añadir repo…</Boton></Show>
      </div>
    }>
      <button ref={campo} type="button" id={p.id} class="b-entrada h-combo" data-nt-repo aria-haspopup="listbox" aria-expanded={abierto() ? 'true' : 'false'}
        onClick={() => setAbierto(!abierto())}>
        <span class="h-combo__valor" classList={{ 'h-combo__valor--vacio': !p.valor }}>{p.valor ? `▦ ${nombreCorto(p.valor)}` : 'Elegir repo…'}</span>
        <Icono nombre="chevrons-up-down" tam={13} tinte=".62" />
      </button>
      <Show when={abierto()}>
        <Flotante ancla={campo} onCerrar={() => { setAbierto(false); setQ(''); }} ancho={Math.max(300, campo.offsetWidth)} data-flotante="repos">
          <div class="h-combo__buscar">
            <Icono nombre="search" tam={13} tinte=".62" />
            <input ref={(el) => queueMicrotask(() => el.focus())} value={q()} aria-label="Buscar repo" placeholder={`Buscar repo en ${p.nombreWs ?? 'el workspace'}…`}
              onInput={(e) => setQ(e.currentTarget.value)}
              onKeyDown={(e) => { if (e.key === 'Enter' && opciones()[0]) { e.preventDefault(); elegir(opciones()[0]); } }} />
            <span class="h-combo__cuenta">{opciones().length} / {p.repos.length}</span>
          </div>
          <div class="h-combo__lista" role="listbox" aria-label="Repos">
            <For each={opciones()} fallback={<div class="h-combo__vacio">ningún repo coincide</div>}>{(r) => (
              <button type="button" role="option" aria-selected={p.valor === r ? 'true' : 'false'} class="h-combo__opcion" data-repo-opcion={r} onClick={() => elegir(r)}>
                <span class="h-combo__nombre">{r}</span>
                <Show when={p.aviso?.(r)}>{(a) => <span class="h-combo__aviso" title={a().largo}>{a().corto}</span>}</Show>
                <span class="h-combo__meta">{p.meta?.(r) ?? ''}</span>
                <Show when={recientes().includes(r)}><span class="t-meta">reciente</span></Show>
              </button>
            )}</For>
          </div>
          <Show when={p.sinRepo || p.onAnadir}>
            <div class="h-combo__pie">
              <Show when={p.sinRepo}><Boton variante="enlace" class="h-enlace-2" data-repo-opcion="" onClick={() => elegir(null)}>Sin repo</Boton></Show>
              <span style={{ flex: '1' }} />
              <Show when={p.onAnadir}><Boton variante="enlace" onClick={() => { setAbierto(false); p.onAnadir!(); }}>Añadir repo…</Boton></Show>
            </div>
          </Show>
        </Flotante>
      </Show>
    </Show>
  );
}
