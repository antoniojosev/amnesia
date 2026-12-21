// Editor de la pestaña activa (CodeMirror 6). Un solo EditorView por montaje; al
// cambiar de pestaña se guarda su estado (texto sin guardar + undo) y se carga el de la otra.
import { createEffect, onCleanup, onMount } from 'solid-js';
import { EditorView } from '@codemirror/view';
import { EditorState } from '@codemirror/state';
import { fijarLineas, resaltar } from '../../../lib/editor/estado';
import type { Modelo, Pestana } from '../../../lib/archivos';

export default function Editor(p: { m: Modelo; pestana: () => Pestana }) {
  let host!: HTMLDivElement;
  let view: EditorView | undefined;
  let actual: string | undefined;
  const { m } = p;

  const guardarActual = () => {
    if (view && actual) m.guardarEstado(actual, view.state);
  };

  onMount(() => {
    view = new EditorView({ parent: host, state: EditorState.create({ doc: '' }) });
  });

  // Carga el estado de la pestaña (al activarla o cuando el disco reemplazó su contenido).
  createEffect(() => {
    const t = p.pestana();
    const ruta = t.ruta;
    t.version;
    if (!view) return;
    if (actual && actual !== ruta) guardarActual();
    const st = m.estadoDe(ruta);
    if (!st) return;
    view.setState(st);
    actual = ruta;
    m.ed.vivo = { ruta, view };
  });

  createEffect(() => {
    const t = p.pestana();
    t.version;
    const lineas = [...t.lineas];
    const todas = t.nuevo;
    if (view && actual === t.ruta) view.dispatch({ effects: fijarLineas.of({ lineas, todas }) });
  });

  createEffect(() => {
    const t = p.pestana();
    t.version;
    const d = t.destacar;
    if (!view || !d || actual !== t.ruta) return;
    const doc = view.state.doc;
    const linea = Math.min(Math.max(d.linea, 1), doc.lines);
    view.dispatch({
      effects: [resaltar.of({ linea, q: d.q }), EditorView.scrollIntoView(doc.line(linea).from, { y: 'center' })],
    });
    m.limpiarDestacar(t.ruta);
  });

  onCleanup(() => {
    guardarActual();
    if (m.ed.vivo?.view === view) m.ed.vivo = null;
    view?.destroy();
  });

  return <div ref={host} style={{ flex: '1', 'min-height': '0', 'min-width': '0', overflow: 'hidden' }} />;
}
