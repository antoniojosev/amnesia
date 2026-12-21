// Superficie Archivos (inventario §3.8): explorador perezoso + editor CodeMirror sobre el
// worktree de la tarjeta (o, sin worktree, el checkout del repo en solo lectura).
import type { RefSup } from '../../lib/api';
import { For, Match, Show, Switch, createEffect, createMemo, on, onCleanup, onMount } from 'solid-js';
import { Icono } from '../../componentes/comunes';
import { estado } from '../../lib/ui';
import { abierta } from '../../lib/abierta';
import { modeloDe } from '../../lib/archivos';
import { etiquetaLenguaje } from '../../lib/editor/lenguajes';
import { Vacio } from './comun';
import Arbol, { zonaSoltar } from './archivos/Arbol';
import Busqueda from './archivos/Busqueda';
import Editor from './archivos/Editor';

const MARCO = {
  flex: '1', 'min-height': '0', margin: '0 12px 12px', display: 'flex', background: 'var(--fondo-hondo)', 'border-radius': '10px',
  border: '1px solid var(--fondo-control)', overflow: 'hidden',
} as const;

const nombreDe = (ruta: string) => ruta.slice(ruta.lastIndexOf('/') + 1);

/** Sin sujeto, la tarjeta activa; con él, lo que diga (la carpeta de trabajo de un hilo). */
export default function Archivos(p: { sujeto?: RefSup } = {}) {
  const { ui, setUi } = estado;
  const r = () => (p.sujeto ? undefined : abierta.resumen());
  const cur = () => p.sujeto ?? ui.cur!;
  const m = createMemo(() => modeloDe(cur()));
  const s = () => m().s;
  const pest = () => s().pestanas.find((p) => p.ruta === s().activa);

  // Primera carga o vuelta a la tarjeta; después, al cambiar el resumen (`actualizada` o diff) se refresca.
  const clave = () => `${r()?.actualizada ?? ''}|${r()?.diff?.anadidas ?? ''}|${r()?.diff?.quitadas ?? ''}|${r()?.diff?.archivos ?? ''}`;
  createEffect(on([m, clave], ([mm], previo) => { void (previo && previo[0] === mm ? mm.refrescar() : mm.iniciar()); }));

  // ⌘S / Ctrl+S guarda y ⇧⌘F busca; solo mientras esta superficie está montada.
  onMount(() => {
    const tecla = (e: KeyboardEvent) => {
      if (!(e.metaKey || e.ctrlKey) || e.altKey) return;
      const k = e.key.toLowerCase();
      if (k === 's' && !e.shiftKey) { e.preventDefault(); void m().guardar(); }
      else if (k === 'f' && e.shiftKey) { e.preventDefault(); m().abrirBuscar(); }
    };
    window.addEventListener('keydown', tecla);
    onCleanup(() => window.removeEventListener('keydown', tecla));
  });

  const soloLectura = () => s().meta?.soloLectura ?? true;
  const icono = (ok: boolean) => ({
    width: '24px', height: '24px', padding: '0', border: 'none', 'border-radius': 'var(--r-insignia)', background: 'transparent',
    display: 'flex', 'align-items': 'center', 'justify-content': 'center', cursor: ok ? 'pointer' : 'default', opacity: ok ? '1' : '.35',
  }) as const;
  const metaPestana = () => {
    const p = pest();
    if (!p || p.estado !== 'ok') return '';
    if (p.sucio) return 'sin guardar';
    if (soloLectura()) return 'solo lectura';
    return p.nuevo ? 'nuevo en el worktree · U' : p.lineas.length ? 'cambiado en el worktree · M' : `igual que ${r()?.base || 'main'}`;
  };
  const migas = () => (s().activa ?? '').split('/').slice(0, -1);
  const cambiadas = () => (pest()?.nuevo ? 'archivo nuevo' : pest()?.lineas.length ? `${pest()!.lineas.length} líneas cambiadas` : '');

  return (
    <Show when={!s().fallo} fallback={
      <div style={MARCO}>
        <Vacio sub={s().fallo!.codigo === 422 ? s().fallo!.mensaje.split(': ').slice(1).join(': ') || 'Trabájala para asignarle uno' : s().fallo!.mensaje}>
          {s().fallo!.codigo === 422 ? 'Esta tarjeta no tiene repo.' : 'No se pueden leer los archivos de la tarjeta.'}
        </Vacio>
      </div>
    }>
      <div style={MARCO}>
        <div style={{ width: '300px', flex: 'none', display: 'flex', 'flex-direction': 'column', background: 'var(--fondo-lista)', 'border-right': '1px solid var(--fondo-control)', 'min-height': '0' }}>
          <div style={{
            height: '44px', flex: 'none', display: 'flex', 'align-items': 'center', gap: '6px', padding: '0 10px 0 14px',
            'border-bottom': '1px solid var(--fondo-control)',
          }}>
            <span style={{ flex: '1', font: '12px var(--mono)', color: 'var(--texto-2)', 'white-space': 'nowrap', overflow: 'hidden', 'text-overflow': 'ellipsis' }}>
              <Show when={p.sujeto?.hilo} fallback={<>
                {r()?.repo || 'repo'} <span style={{ color: 'var(--texto-meta)' }}>· {s().meta?.tipo === 'repo' ? 'checkout' : `worktree ${cur()?.id}`}</span>
              </>}>
                {s().meta?.rama || 'sin rama'} <span style={{ color: 'var(--texto-meta)' }}>· carpeta del hilo</span>
              </Show>
            </span>
            <button type="button" class="h-claro" title={soloLectura() ? 'Solo lectura' : 'Nuevo archivo'} aria-label="Nuevo archivo" disabled={soloLectura()}
              onClick={() => void m().iniciarCrear('archivo')} style={icono(!soloLectura())}>
              <Icono nombre="file-plus" tam={14} tinte=".62" />
            </button>
            <button type="button" class="h-claro" title={soloLectura() ? 'Solo lectura' : 'Nueva carpeta'} aria-label="Nueva carpeta" disabled={soloLectura()}
              onClick={() => void m().iniciarCrear('dir')} style={icono(!soloLectura())}>
              <Icono nombre="folder-plus" tam={14} tinte=".62" />
            </button>
            <button type="button" title="Buscar en el repo · ⇧⌘F" aria-label="Buscar en el repo" aria-pressed={s().buscar.abierta} onClick={() => m().alternarBuscar()}
              style={{ ...icono(true), background: s().buscar.abierta ? 'var(--fondo-hover)' : 'transparent' }}>
              <Icono nombre="search" tam={14} tinte=".62" />
            </button>
          </div>
          <Show when={s().meta?.soloLectura}>
            <div style={{ flex: 'none', padding: '6px 14px', font: '11px var(--mono)', color: 'var(--texto-meta)', 'border-bottom': '1px solid var(--fondo-control)' }}>
              solo lectura · sin worktree (Trabajar lo crea)
            </div>
          </Show>
          <Show when={s().meta} fallback={<Vacio>cargando…</Vacio>}>
            <Show when={s().buscar.abierta} fallback={<Arbol m={m()} />}>
              <Busqueda m={m()} repo={r()?.repo ?? ''} tarjeta={cur()?.id ?? ''} />
            </Show>
          </Show>
        </div>
        {/* Sobre el editor, el destino es la carpeta del archivo abierto (o la raíz). */}
        <div data-zona-editor {...zonaSoltar(m(), () => (s().activa ?? '').split('/').slice(0, -1).join('/'))}
          style={{ flex: '1', 'min-width': '0', display: 'flex', 'flex-direction': 'column', 'min-height': '0' }}>
          <div style={{
            height: '36px', flex: 'none', display: 'flex', 'align-items': 'stretch', gap: '2px', padding: '4px 8px 0',
            background: 'var(--fondo-panel)', 'border-bottom': '1px solid var(--fondo-control)', overflow: 'hidden',
          }}>
            <For each={s().pestanas}>
              {(p) => (
                <div onClick={() => m().activar(p.ruta)} title={p.ruta} style={{
                  display: 'flex', 'align-items': 'center', gap: '8px', padding: '0 12px', 'border-radius': '7px 7px 0 0',
                  background: s().activa === p.ruta ? 'var(--fondo-hondo)' : 'transparent', color: s().activa === p.ruta ? 'var(--texto)' : 'var(--texto-meta)',
                  font: '12px var(--mono)', cursor: 'pointer', 'white-space': 'nowrap', 'max-width': '220px',
                }}>
                  <span style={{ overflow: 'hidden', 'text-overflow': 'ellipsis' }}>{nombreDe(p.ruta)}</span>
                  <Show when={p.sucio}><span style={{ width: '7px', height: '7px', 'border-radius': '50%', background: 'var(--atencion)', flex: 'none' }} /></Show>
                  <button type="button" class="h-x" aria-label={`Cerrar ${nombreDe(p.ruta)}`} onClick={(e) => { e.stopPropagation(); m().cerrar(p.ruta); }}
                    style={{ 'font-size': '12px', color: 'var(--texto-meta)', cursor: 'pointer', border: 'none', background: 'transparent', padding: '0' }}>×</button>
                </div>
              )}
            </For>
            <span style={{ flex: '1' }} />
            <span style={{ display: 'flex', 'align-items': 'center', padding: '0 6px', 'margin-bottom': '4px', font: '11px var(--mono)', color: 'var(--texto-meta)', 'white-space': 'nowrap' }}>
              {metaPestana()}
            </span>
          </div>
          <Show when={pest()} fallback={
            <div style={{ flex: '1', display: 'flex', 'flex-direction': 'column', 'min-height': '0' }}>
              <Vacio sub="⇧⌘F busca en el repo">Elige un archivo del árbol.</Vacio>
            </div>
          }>
            <div style={{
              height: '30px', flex: 'none', display: 'flex', 'align-items': 'center', gap: '6px', padding: '0 16px',
              font: '11px var(--mono)', color: 'var(--texto-meta)', 'border-bottom': '1px solid var(--fondo-panel)', 'white-space': 'nowrap', overflow: 'hidden',
            }}>
              <For each={migas()}>{(c) => <><span>{c}</span><span style={{ color: 'var(--texto-apagado)' }}>›</span></>}</For>
              <span style={{ color: 'var(--texto-2)' }}>{nombreDe(s().activa ?? '')}</span>
              <span style={{ flex: '1' }} />
              <Show when={cambiadas()}>
                <span class="h-claro" onClick={() => setUi('superficie', 'git')} style={{ color: 'var(--texto-meta)', cursor: 'pointer' }}>{cambiadas()} · ver diff</span>
              </Show>
            </div>
            <Switch>
              <Match when={pest()!.estado === 'ok'}><Editor m={m()} pestana={() => pest()!} /></Match>
              <Match when={pest()!.estado === 'cargando'}><Vacio>cargando…</Vacio></Match>
              <Match when={pest()!.estado === 'binario'}><Vacio sub={pest()!.ruta}>Archivo binario: no se muestra.</Vacio></Match>
              <Match when={pest()!.estado === 'grande'}><Vacio sub="máximo 2 MiB">El archivo es demasiado grande para editarlo aquí.</Vacio></Match>
              <Match when={pest()!.estado === 'error'}><Vacio sub={pest()!.error}>No se pudo abrir el archivo.</Vacio></Match>
            </Switch>
            <div style={{
              height: '26px', flex: 'none', padding: '0 16px', display: 'flex', 'align-items': 'center', gap: '14px',
              'border-top': '1px solid var(--fondo-panel)', font: '11px var(--mono)', color: 'var(--texto-meta)',
            }}>
              <span>{etiquetaLenguaje(pest()!.lenguaje)}</span><span>UTF-8</span><span>{pest()!.crlf ? 'CRLF' : 'LF'}</span><span style={{ flex: '1' }} />
              <span>{s().meta?.rama || r()?.rama}</span>
              <Show when={s().aviso} fallback={<span style={{ color: 'var(--texto-meta)' }}>{soloLectura() ? 'solo lectura' : '⌘S guarda · el agente ve el cambio'}</span>}>
                <span style={{ color: s().aviso!.error ? 'var(--error)' : 'var(--ok)' }}>{s().aviso!.texto}</span>
              </Show>
            </div>
          </Show>
        </div>
      </div>
    </Show>
  );
}
