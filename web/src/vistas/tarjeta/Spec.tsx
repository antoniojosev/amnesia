// Superficie Spec (P4 · Q-19): documento editable en el lugar + versiones con diff. Escribir en el «Qué»
// o en una casilla crea un borrador local (por persona): nadie más lo ve y el agente sigue con la
// versión publicada. «Publicar versión…» lo convierte en vN+1 con motivo opcional. Marcar no es
// borrador: es un hecho y va directo al daemon. Las casillas cambiadas o nuevas quedan «?» hasta que
// alguien las mira.
import { For, Index, Show, createMemo, createSignal } from 'solid-js';
import { api } from '../../lib/api';
import { estado } from '../../lib/ui';
import { abierta } from '../../lib/abierta';
import type { SpecVersion } from '../../lib/tipos';
import {
  borrador, borradorDesde, cambiosBorrador, casillasVista, diffSpec, limpias, marcarCasilla, marcarVista, normalizar,
  ponerBorrador, textoBorrador, tramoCambiado, type Borrador,
} from '../../lib/spec';
import { yo } from '../../lib/yo';
import { Boton, Casilla, Hoja, Campo } from '../../componentes/base';
import Markdown, { EnLinea } from '../../componentes/Markdown';
import AdjuntosPegados from '../../componentes/AdjuntosPegados';
import { pegadoDeImagenes } from '../../lib/adjuntos';
import { datos } from '../../lib/datos';
import { Vacio, fechaCorta } from './comun';

const autorDe = (v: SpecVersion) => {
  const a = v.autor;
  if (a.tipo === 'agente') return 'agente';
  const n = a.persona || a.id || a.tipo;
  return n === yo() ? 'tú' : n;
};

export default function Spec() {
  const { ui } = estado;
  const d = abierta.detalle;
  const ref = () => ui.cur!;
  const specs = () => d()?.spec ?? [];
  const ult = () => specs().at(-1);
  const guardado = () => borrador(ref());
  const doc = (): Borrador => guardado() ?? borradorDesde(ult());
  const base = () => specs().find((v) => v.version === doc().base);
  const cambios = () => (guardado() ? cambiosBorrador(guardado()!, base()) : 0);
  const vistas = createMemo(() => casillasVista(ref(), specs()));
  const [verVersion, setVerVersion] = createSignal<number | null>(null);
  const [publicando, setPublicando] = createSignal(false);
  const [arrastrando, setArrastrando] = createSignal(-1);
  // H26: en lectura, Markdown; al enfocar o hacer clic, el texto crudo.
  const [editQue, setEditQue] = createSignal(false);
  let campoQue: HTMLTextAreaElement | undefined;
  // Capturas pegadas en el «Qué»: se adjuntan al workspace de la tarjeta, se transcriben y entran al borrador.
  const wsNombre = () => datos.workspaces().find((w) => w.host === ref().host && w.tablero === ref().tablero)?.nombre;
  const urlAdjunto = (nombre: string) => { const w = wsNombre(); return w ? api.urlAdjunto(ref().host, w, nombre) : undefined; };
  const imagenes = pegadoDeImagenes({
    host: () => ref().host, ws: wsNombre, valor: () => doc().que, poner: (v) => editar((b) => ({ ...b, que: v })),
  });

  /** Edita el borrador; si vuelve a ser igual a la base, desaparece. */
  function editar(f: (b: Borrador) => Borrador) {
    const sig = f({ ...doc(), casillas: [...doc().casillas] });
    ponerBorrador(ref(), cambiosBorrador(sig, base()) === 0 && sig.casillas.every((c) => c.trim()) ? undefined : sig);
  }
  const publicada = (texto: string) => {
    const i = (ult()?.hecho_cuando ?? []).findIndex((c) => normalizar(c.texto) === normalizar(texto));
    return i >= 0 ? { i, vista: vistas()[i] } : undefined;
  };
  let lista!: HTMLDivElement;
  function anadir(tras = doc().casillas.length - 1) {
    editar((b) => { b.casillas.splice(tras + 1, 0, ''); return b; });
    queueMicrotask(() => lista?.querySelectorAll('[data-fila-casilla]')[tras + 1]?.querySelector<HTMLInputElement>('input[data-casilla-texto]')?.focus());
  }
  function soltar(destino: number) {
    const desde = arrastrando();
    setArrastrando(-1);
    if (desde < 0 || desde === destino) return;
    editar((b) => { const [x] = b.casillas.splice(desde, 1); b.casillas.splice(destino, 0, x); return b; });
  }
  const totalCasillas = () => limpias(doc()).length;
  const marcadas = () => limpias(doc()).filter((t) => publicada(t)?.vista.marcada).length;
  const seleccionada = () => specs().find((v) => v.version === (verVersion() ?? ult()?.version));

  return (
    <Show when={d()} fallback={<Vacio>cargando…</Vacio>}>
      <div data-superficie="spec" style={{ flex: '1', 'min-height': '0', margin: '0 12px 12px', display: 'grid', 'grid-template-columns': 'minmax(0,1fr) 300px', gap: '12px' }}>
        <div style={{ background: 'var(--fondo-hondo)', 'border-radius': 'var(--r-panel)', border: '1px solid var(--borde)', overflow: 'auto', display: 'flex', 'flex-direction': 'column' }}>
          <Show when={cambios() > 0}>
            <div data-barra-borrador style={{
              position: 'sticky', top: '0', 'z-index': '1', display: 'flex', 'align-items': 'center', gap: '10px', padding: '8px 12px 8px 20px',
              background: 'var(--primario-fondo)', 'border-bottom': '1px solid var(--borde)', font: 'var(--t-2)', color: 'var(--texto-2)', 'backdrop-filter': 'blur(8px)',
            }}>
              <span style={{ color: 'var(--enlace)', font: 'var(--t-base-fuerte)' }}>Borrador</span>
              <span>· {cambios()} cambio{cambios() === 1 ? '' : 's'} sobre v{doc().base || 0} · solo lo ves tú</span>
              <Show when={ult() && doc().base < ult()!.version}>
                <span style={{ color: 'var(--atencion-texto)' }}>· la vigente ya es v{ult()!.version}</span>
              </Show>
              <span style={{ flex: '1' }} />
              <Boton variante="plana" pequeno onClick={() => ponerBorrador(ref(), undefined)}>Descartar</Boton>
              <Boton variante="primaria" pequeno data-publicar onClick={() => setPublicando(true)} disabled={!doc().que.trim() && totalCasillas() === 0}>Publicar versión…</Boton>
            </div>
          </Show>
          <div style={{ padding: '28px 36px', display: 'flex', 'flex-direction': 'column', gap: '24px', font: 'var(--t-base)', 'line-height': '1.6', color: 'var(--texto-2)' }}>
            <div style={{ display: 'flex', 'align-items': 'baseline', gap: '12px' }}>
              <span style={{ font: 'var(--t-vista)', color: 'var(--texto)' }}>{d()!.titulo}</span>
              <span style={{ flex: '1' }} />
              <Show when={ult()}><span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>v{ult()!.version}</span></Show>
            </div>

            <section style={{ display: 'flex', 'flex-direction': 'column', gap: '8px' }}>
              <span class="i-etq">Qué</span>
              <Show when={editQue() || !doc().que.trim()} fallback={
                <div data-spec-que-leer class="s-editable s-leer" role="button" tabIndex={0} title="Clic para editar"
                  onClick={(e) => { if ((e.target as HTMLElement).closest('a')) return; setEditQue(true); queueMicrotask(() => campoQue?.focus()); }}
                  onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); setEditQue(true); queueMicrotask(() => campoQue?.focus()); } }}>
                  <Markdown texto={doc().que} adjunto={urlAdjunto} />
                </div>
              }>
                <textarea data-spec-que value={doc().que} placeholder="Qué hay que hacer y por qué. Escribir aquí crea un borrador."
                  onInput={(e) => { const v = e.currentTarget.value; editar((b) => ({ ...b, que: v })); auto(e.currentTarget); }}
                  onFocus={() => setEditQue(true)} onBlur={() => setEditQue(false)} onPaste={(e) => imagenes.alPegar(e)}
                  ref={(el) => { campoQue = el; queueMicrotask(() => auto(el)); }} rows={2} spellcheck={false}
                  class="s-editable" style={{ font: 'var(--t-base)', 'line-height': '1.6', 'min-height': '48px' }} />
              </Show>
              <AdjuntosPegados adjuntos={imagenes.adjuntos()} onReintentar={(n) => void imagenes.reintentar(n)} />
            </section>

            <section style={{ display: 'flex', 'flex-direction': 'column', gap: '10px' }}>
              <div style={{ display: 'flex', gap: '8px', 'align-items': 'baseline' }}>
                <span class="i-etq">Hecho cuando</span>
                <Show when={totalCasillas()}><span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>{marcadas()}/{totalCasillas()}</span></Show>
              </div>
              <div ref={lista} style={{ display: 'flex', 'flex-direction': 'column', gap: '4px' }}>
                <Index each={doc().casillas}>{(texto, i) => {
                  const pub = () => publicada(texto());
                  const v = () => pub()?.vista;
                  const enBorrador = () => !!guardado() && !pub() && texto().trim() !== '';
                  const [ed, setEd] = createSignal(false);
                  let campo: HTMLInputElement | undefined;
                  const editarTexto = () => { setEd(true); queueMicrotask(() => campo?.focus()); };
                  const meta = () => {
                    if (enBorrador()) return 'nueva · borrador';
                    const x = v();
                    if (!x?.novedad) return '';
                    return `${x.novedad === 'nueva' ? 'nueva' : 'cambiada'} en v${ult()!.version}${x.vista ? ' · vista' : ''}`;
                  };
                  return (
                    <div data-fila-casilla class="s-fila" classList={{ 's-fila--soltar': arrastrando() >= 0 && arrastrando() !== i }}
                      onDragOver={(e) => { if (arrastrando() >= 0) e.preventDefault(); }} onDrop={() => soltar(i)}>
                      <span class="s-asa" draggable={true} title="Arrastra para reordenar"
                        onDragStart={(e) => { setArrastrando(i); e.dataTransfer?.setData('text/plain', String(i)); }}
                        onDragEnd={() => setArrastrando(-1)}>⋮⋮</span>
                      <span class="s-caja" title={pub() ? undefined : 'Publica la versión para poder marcarla'}>
                        <Casilla texto="" estado={v()?.estado ?? 'pendiente'} soloLectura={!pub()}
                          onClick={() => { const p = pub(); if (p) { marcarVista(ref(), ult()!.version, texto()); void marcarCasilla(ref(), p.i, !p.vista.marcada); } }} />
                      </span>
                      <Show when={ed() || !texto().trim()} fallback={
                        <span data-casilla-leer class="s-editable s-casilla-texto s-leer" classList={{ 's-casilla-texto--hecha': !!v()?.marcada }}
                          role="button" tabIndex={0} title="Clic para editar"
                          onClick={(e) => { if (!(e.target as HTMLElement).closest('a')) editarTexto(); }}
                          onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); editarTexto(); } }}>
                          <EnLinea texto={texto()} />
                        </span>
                      }>
                      <input data-casilla-texto ref={(el) => { campo = el; }} value={texto()} placeholder="Qué tiene que ser cierto" spellcheck={false}
                        class="s-editable s-casilla-texto" classList={{ 's-casilla-texto--hecha': !!v()?.marcada }}
                        onFocus={() => setEd(true)} onBlur={() => setEd(false)}
                        onInput={(e) => { const t = e.currentTarget.value; editar((b) => { b.casillas[i] = t; return b; }); }}
                        onKeyDown={(e) => {
                          if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); anadir(i); }
                          if (e.key === 'Backspace' && !e.currentTarget.value) { e.preventDefault(); editar((b) => { b.casillas.splice(i, 1); return b; }); }
                        }} />
                      </Show>
                      <Show when={meta()}>
                        <span class="s-meta" classList={{ 's-meta--novedad': !!v()?.novedad && !v()!.vista }}
                          title={v()?.novedad && !v()!.vista ? 'Clic: ya la miré' : undefined}
                          onClick={() => { if (v()?.novedad && !v()!.vista) marcarVista(ref(), ult()!.version, texto()); }}>{meta()}</span>
                      </Show>
                      <button type="button" class="s-quitar" aria-label={`Quitar «${texto()}»`} title="Quitar (va al borrador)"
                        onClick={() => editar((b) => { b.casillas.splice(i, 1); return b; })}>×</button>
                    </div>
                  );
                }}</Index>
              </div>
              <button type="button" data-anadir-casilla class="s-anadir" onClick={() => anadir()}>+ Añadir casilla <span style={{ color: 'var(--texto-meta)' }}>· ↵ en la última también añade</span></button>
            </section>

            <section style={{ display: 'flex', 'flex-direction': 'column', gap: '6px' }}>
              <span class="i-etq">Origen</span>
              <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>
                {d()!.origen?.tipo || 'manual'}
                <Show when={d()!.origen?.url}> · <a href={d()!.origen.url} target="_blank" rel="noreferrer" style={{ color: 'var(--enlace)' }}>abrir ↗</a></Show>
              </span>
            </section>
          </div>
        </div>

        <aside style={{ background: 'var(--fondo-panel)', 'border-radius': 'var(--r-panel)', border: '1px solid var(--borde)', overflow: 'auto', padding: '14px 12px', display: 'flex', 'flex-direction': 'column', gap: '6px' }}>
          <div style={{ display: 'flex', 'align-items': 'baseline', gap: '8px', padding: '0 4px 6px' }}>
            <span class="i-etq">Versiones</span><span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>{specs().length}</span>
          </div>
          <For each={[...specs()].reverse()} fallback={<span style={{ color: 'var(--texto-meta)', padding: '0 4px' }}>sin versiones</span>}>{(v) => {
            const prev = () => specs()[specs().indexOf(v) - 1];
            const df = () => diffSpec(v, prev());
            const sel = () => seleccionada()?.version === v.version;
            return (
              <div data-version={v.version} class={sel() ? '' : 'h-ver'} role="button" tabIndex={0} aria-pressed={sel()}
                onClick={() => setVerVersion(v.version)} onKeyDown={(e) => { if (e.key === 'Enter') setVerVersion(v.version); }} style={{
                background: sel() ? 'var(--fondo-control)' : 'transparent', 'border-radius': 'var(--r-control)', padding: '8px', cursor: 'pointer',
                display: 'flex', 'flex-direction': 'column', gap: '4px',
              }}>
                <div style={{ display: 'flex', gap: '8px', 'align-items': 'baseline' }}>
                  <span style={{ font: '600 12px var(--mono)', color: 'var(--texto)' }}>v{v.version}</span>
                  <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>{fechaCorta(v.ts)} · {autorDe(v)}</span>
                  <span style={{ flex: '1' }} />
                  <Show when={prev()}>
                    <span style={{ font: 'var(--m-meta)' }}>
                      <Show when={df().mas.length - df().cambiadas}><span style={{ color: 'var(--ok)' }}>+{df().mas.length - df().cambiadas} </span></Show>
                      <Show when={df().cambiadas || df().que}><span style={{ color: 'var(--atencion)' }}>~{df().cambiadas + (df().que ? 1 : 0)} </span></Show>
                      <Show when={df().menos.length - df().cambiadas}><span style={{ color: 'var(--error)' }}>−{df().menos.length - df().cambiadas}</span></Show>
                    </span>
                  </Show>
                </div>
                <Show when={v.motivo && v.motivo !== '?'} fallback={<Show when={!prev()}><span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>{v.origen?.tipo && v.origen.tipo !== 'manual' ? `creada desde ${v.origen.tipo}` : 'versión inicial'}</span></Show>}>
                  <span style={{ font: 'var(--t-2)', color: 'var(--texto-2)' }}>«{v.motivo}»</span>
                </Show>
              </div>
            );
          }}</For>

          {/* H27/R13: con una sola versión, solo su tarjeta; con varias, «v2 ← v1» como título del diff. */}
          <Show when={specs().length > 1 && seleccionada()}>{(v) => {
            const prev = () => specs()[specs().indexOf(v()) - 1];
            const df = () => diffSpec(v(), prev());
            return (
              <div data-diff-version style={{ 'margin-top': '8px', 'border-top': '1px solid var(--borde)', 'padding-top': '12px', display: 'flex', 'flex-direction': 'column', gap: '8px', font: 'var(--t-2)' }}>
                <Show when={prev()}>
                <span class="i-etq">v{v().version} ← v{prev()!.version}</span>
                  <Show when={df().que}>{(q) => {
                    const t = () => tramoCambiado(q().antes, q().despues);
                    return (
                      <p style={{ margin: '0', 'line-height': '1.5', color: 'var(--texto-meta)' }}>
                        Qué · …{t().pre.slice(-40)}<Show when={t().quitado.trim()}><del class="s-menos">{t().quitado}</del></Show>
                        <Show when={t().puesto.trim()}><ins class="s-mas">{t().puesto}</ins></Show>{t().post.slice(0, 40)}…
                      </p>
                    );
                  }}</Show>
                  <div style={{ display: 'flex', 'flex-direction': 'column', gap: '4px', font: '11px/1.5 var(--mono)' }}>
                    <For each={df().menos}>{(t) => <span class="s-linea s-linea--menos">− {t}</span>}</For>
                    <For each={df().mas}>{(t) => <span class="s-linea s-linea--mas">+ {t}</span>}</For>
                  </div>
                  <Show when={!df().que && !df().mas.length && !df().menos.length}><span style={{ color: 'var(--texto-meta)' }}>sin cambios de texto</span></Show>
                  <span style={{ color: 'var(--texto-meta)', 'line-height': '1.45' }}>Las casillas con texto idéntico conservan la marca; la cambiada pierde la suya y queda «?» hasta que alguien la mira.</span>
                </Show>
                <Show when={v().version !== ult()?.version}>
                  <span class="i-enlace" role="button" tabIndex={0} style={{ 'margin-top': '0' }} data-restaurar-version onClick={() => ponerBorrador(ref(), { ...borradorDesde(v()), base: ult()!.version })}>
                    Restaurar v{v().version} como borrador
                  </span>
                </Show>
              </div>
            );
          }}</Show>
        </aside>
      </div>
      <Show when={publicando()}>
        <HojaPublicar doc={doc()} base={base()} ult={ult()} onCerrar={() => setPublicando(false)} />
      </Show>
    </Show>
  );
}

function auto(el: HTMLTextAreaElement) {
  el.style.height = 'auto';
  el.style.height = `${el.scrollHeight}px`;
}

/** Hoja «Publicar versión» (P4 · P7): motivo opcional, resumen del diff y qué pasa con la sesión viva. */
function HojaPublicar(p: { doc: Borrador; base?: SpecVersion; ult?: SpecVersion; onCerrar: () => void }) {
  const { ui } = estado;
  const [motivo, setMotivo] = createSignal('');
  const [cargando, setCargando] = createSignal(false);
  const [err, setErr] = createSignal('');
  const df = () => diffSpec({ que: p.doc.que, hecho_cuando: limpias(p.doc).map((texto) => ({ texto, marcada: false })) }, p.ult);
  const sig = () => (p.ult?.version ?? 0) + 1;
  const sesionViva = () => { const e = abierta.resumen()?.sesion?.estado; return !!e && e !== 'terminada' && e !== 'falló'; };
  async function publicar() {
    const c = ui.cur!;
    setCargando(true); setErr('');
    try {
      await api.accion(c.host, c.tablero, c.id, 'spec', {
        texto: textoBorrador(p.doc, p.ult), origen: { tipo: 'manual' }, ...(motivo().trim() ? { motivo: motivo().trim() } : {}),
      });
      ponerBorrador(c, undefined);
      await abierta.refetch();
      p.onCerrar();
    } catch (e) { setErr(e instanceof Error ? e.message : String(e)); } finally { setCargando(false); }
  }
  return (
    <Hoja data-hoja="publicar-version" titulo={`Publicar v${sig()}`} sub={`${ui.cur!.id} · v${p.ult?.version ?? 0} → v${sig()}`} onCerrar={p.onCerrar}
      efecto={<Show when={err()} fallback={sesionViva() ? 'La sesión viva recibirá la spec nueva en su siguiente mensaje.' : 'Queda en la bitácora con tu nombre y la hora.'}>
        <span style={{ color: 'var(--error)' }}>{err()}</span>
      </Show>}
      primaria={{ texto: `Publicar v${sig()}`, onClick: () => void publicar(), cargando: cargando() && 'Publicando', atajo: '⌘↵' }}>
      <Campo etiqueta="Motivo" for="motivo-version" ayuda="Opcional. Sin motivo, la versión dice solo «vN · tú · fecha» y el aviso al agente lleva el diff.">
        <input id="motivo-version" class="b-entrada" value={motivo()} onInput={(e) => setMotivo(e.currentTarget.value)} placeholder="por qué cambia, en una línea"
          onKeyDown={(e) => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); void publicar(); } }} />
      </Campo>
      <div data-resumen-diff style={{ display: 'flex', 'flex-direction': 'column', gap: '4px', font: '11px/1.5 var(--mono)' }}>
        <Show when={df().que}><span class="s-linea s-linea--cambio">~ el «Qué» cambia</span></Show>
        <For each={df().menos}>{(t) => <span class="s-linea s-linea--menos">− {t}</span>}</For>
        <For each={df().mas}>{(t) => <span class="s-linea s-linea--mas">+ {t}</span>}</For>
        <Show when={!df().que && !df().mas.length && !df().menos.length}><span style={{ color: 'var(--texto-meta)' }}>Solo cambia el orden de las casillas.</span></Show>
      </div>
    </Hoja>
  );
}
