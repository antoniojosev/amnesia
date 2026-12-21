// Selector de carpetas del daemon de una distro (sobre Hoja · S04): migas, lista navegable y «Nueva
// carpeta». Se abre encima de otra hoja (Nuevo workspace, Carpeta de contexto); Esc cierra solo el
// selector (o la fila de carpeta nueva si está abierta).
import { For, Show, createEffect, createMemo, createSignal, onCleanup, onMount } from 'solid-js';
import { api, type CarpetaFs, type ListadoCarpetas } from '../lib/api';
import { textoError } from '../vistas/partes/acciones';
import Hoja from '../componentes/base/Hoja';
import { Boton } from '../componentes/base';

interface Props {
  host: string;
  /** Carpeta donde abrir; si no existe se abre el home. */
  inicio: string;
  onElegir: (ruta: string) => void;
  onCerrar: () => void;
}

/** Migas: `~` es el home y cada tramo siguiente lleva su ruta absoluta. */
export function migas(ruta: string, home: string): { texto: string; ruta: string }[] {
  const out = [{ texto: '~', ruta: home }];
  if (ruta === home || !ruta.startsWith(home + '/')) return out;
  let acc = home;
  for (const t of ruta.slice(home.length + 1).split('/')) { acc += '/' + t; out.push({ texto: t, ruta: acc }); }
  return out;
}

export default function SelectorCarpeta(p: Props) {
  const [lista, setLista] = createSignal<ListadoCarpetas | null>(null);
  const [cargando, setCargando] = createSignal(true);
  const [err, setErr] = createSignal('');
  const [sel, setSel] = createSignal<string | null>(null);
  const [ocultas, setOcultas] = createSignal(false);
  const [nueva, setNueva] = createSignal<string | null>(null); // nombre en edición; null = fila cerrada
  let pedido = 0;
  let cuerpo: HTMLDivElement | undefined;

  const cargar = async (ruta: string, elegir?: string) => {
    const n = ++pedido;
    setCargando(true); setErr('');
    try {
      const l = await api.carpetas(p.host, ruta);
      if (n !== pedido) return;
      setLista(l); setSel(elegir ?? null); setNueva(null);
      if (cuerpo) cuerpo.scrollTop = 0;
    } catch (e) {
      if (n !== pedido) return;
      // La carpeta inicial pudo no existir: se cae al home. Otro fallo se muestra.
      if (!lista() && ruta) { void cargar(''); return; }
      setErr(textoError(e));
    } finally { if (n === pedido) setCargando(false); }
  };

  const visibles = createMemo(() => (lista()?.carpetas ?? []).filter((c) => !c.oculta || ocultas()));
  const nOcultas = createMemo(() => (lista()?.carpetas ?? []).filter((c) => c.oculta).length);
  const destino = () => sel() ?? lista()?.ruta ?? '';
  const entrar = (c: CarpetaFs) => void cargar(c.ruta);
  const subir = () => { const l = lista(); if (l?.padre) void cargar(l.padre, l.ruta); };

  const mover = (d: 1 | -1) => {
    const v = visibles();
    if (!v.length) return;
    const i = v.findIndex((c) => c.ruta === sel());
    setSel(v[i < 0 ? (d > 0 ? 0 : v.length - 1) : Math.min(v.length - 1, Math.max(0, i + d))].ruta);
  };
  createEffect(() => {
    const s = sel();
    if (s) cuerpo?.querySelector<HTMLElement>(`[data-ruta="${CSS.escape(s)}"]`)?.scrollIntoView({ block: 'nearest' });
  });

  const crear = async () => {
    const nombre = (nueva() ?? '').trim();
    const l = lista();
    if (!nombre || !l) return;
    if (nombre.includes('/')) { setErr('El nombre no puede llevar /'); return; }
    try {
      const r = await api.crearCarpeta(p.host, `${l.ruta}/${nombre}`);
      await cargar(l.ruta, r.ruta);
    } catch (e) { setErr(textoError(e)); }
  };

  // Esc lo atiende la Hoja (solo la de arriba): cierra la fila nueva o el selector. Aquí, las flechas.
  const cerrar = () => { if (nueva() !== null) setNueva(null); else p.onCerrar(); };
  const teclas = (e: KeyboardEvent) => {
    if (!cuerpo?.isConnected) return;
    const enInput = (e.target as HTMLElement)?.closest?.('input');
    if (enInput || e.key === 'Escape') return;
    if (e.key === 'ArrowDown') { e.preventDefault(); mover(1); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); mover(-1); }
    else if (e.key === 'Enter') {
      const c = visibles().find((x) => x.ruta === sel());
      if (c) { e.preventDefault(); entrar(c); }
    } else if (e.key === 'Backspace') { e.preventDefault(); subir(); }
  };
  onMount(() => {
    window.addEventListener('keydown', teclas, true);
    void cargar(p.inicio);
  });
  onCleanup(() => window.removeEventListener('keydown', teclas, true));

  return (
    <Hoja data-hoja="selector-carpeta" titulo="Elegir carpeta" onCerrar={cerrar}
      sub={<span title={destino()}>{destino()}</span>}
      efecto={err() ? <span class="h-error">{err()}</span> : <Boton pequeno variante="plana" disabled={!lista()} onClick={() => setNueva(nueva() === null ? '' : null)}>Nueva carpeta</Boton>}
      primaria={{ texto: 'Usar esta carpeta', onClick: () => p.onElegir(destino()), deshabilitada: !lista() }}>
      <nav class="h-migas" aria-label="Ruta">
        <Show when={lista()}>
          <For each={migas(lista()!.ruta, lista()!.home)}>{(m, i) => (
            <>
              <Show when={i() > 0}><span class="h-migas__sep">/</span></Show>
              <Boton variante="plana" onClick={() => void cargar(m.ruta)}>{m.texto}</Boton>
            </>
          )}</For>
        </Show>
      </nav>
      <div ref={cuerpo} class="h-carpetas" role="listbox" aria-label="Carpetas">
        <Show when={nueva() !== null}>
          <div class="h-carpeta-nueva">
            <span class="h-carpeta__glifo">▸</span>
            <input class="b-entrada" aria-label="Nombre de la carpeta nueva" ref={(el) => queueMicrotask(() => el.focus())} value={nueva() ?? ''} placeholder="nombre de la carpeta"
              onInput={(e) => setNueva(e.currentTarget.value)}
              onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); void crear(); } }} />
          </div>
        </Show>
        <Show when={lista()?.padre}>
          <button type="button" class="h-carpeta h-carpeta--oculta" onClick={subir}><span class="h-carpeta__glifo">↑</span>..</button>
        </Show>
        <For each={visibles()}>{(c) => (
          <button type="button" role="option" data-ruta={c.ruta} aria-selected={sel() === c.ruta ? 'true' : 'false'} class="h-carpeta" classList={{ 'h-carpeta--oculta': c.oculta }}
            onClick={() => setSel(c.ruta)} onDblClick={() => entrar(c)}>
            <span class="h-carpeta__glifo">▸</span>
            <span class="h-carpeta__nombre">{c.nombre}</span>
            <Show when={c.repo}><span class="h-carpeta__git">git</span></Show>
          </button>
        )}</For>
        <Show when={!cargando() && lista() && !visibles().length && nueva() === null}><div class="b-vacio h-carpeta">sin subcarpetas</div></Show>
        <Show when={cargando() && !lista()}><div class="b-vacio h-carpeta">cargando…</div></Show>
        <Show when={nOcultas() > 0}>
          <button type="button" class="h-carpeta h-carpeta--accion" onClick={() => setOcultas(!ocultas())}>
            {ocultas() ? 'ocultar ocultas' : `mostrar ocultas (${nOcultas()})`}
          </button>
        </Show>
        <Show when={lista()?.truncado}><div class="h-nota h-carpeta">Se muestran las primeras 500 carpetas.</div></Show>
      </div>
    </Hoja>
  );
}
