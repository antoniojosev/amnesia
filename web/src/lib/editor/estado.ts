// Estado de CodeMirror por archivo: extensiones, marcas de líneas cambiadas y resalte de hallazgos.
import { EditorState, RangeSet, StateEffect, StateField, type Extension, type Text } from '@codemirror/state';
import {
  Decoration, EditorView, GutterMarker, drawSelection, highlightActiveLine, highlightActiveLineGutter,
  keymap, lineNumberMarkers, lineNumbers, type DecorationSet,
} from '@codemirror/view';
import { defaultKeymap, history, historyKeymap, indentWithTab } from '@codemirror/commands';
import { bracketMatching, indentOnInput } from '@codemirror/language';
import { search, searchKeymap } from '@codemirror/search';
import { temaAmnesia } from './tema';
import { lenguajeCargado } from './lenguajes';

class MarcaCambio extends GutterMarker { elementClass = 'cm-lc'; }
const marca = new MarcaCambio();

/** Fija las líneas cambiadas (1-based); `todas` marca el archivo entero (sin seguimiento). */
export const fijarLineas = StateEffect.define<{ lineas: number[]; todas: boolean }>();

const campoLineas = StateField.define<RangeSet<GutterMarker>>({
  create: () => RangeSet.empty,
  update(v, tr) {
    for (const e of tr.effects) {
      if (!e.is(fijarLineas)) continue;
      const doc = tr.state.doc;
      const ns = e.value.todas ? Array.from({ length: doc.lines }, (_, i) => i + 1) : [...new Set(e.value.lineas)].sort((a, b) => a - b);
      return RangeSet.of(ns.filter((n) => n >= 1 && n <= doc.lines).map((n) => marca.range(doc.line(n).from)));
    }
    return v.map(tr.changes);
  },
  provide: (f) => lineNumberMarkers.from(f),
});

/** Resalta una línea (hallazgo de búsqueda) y las coincidencias del texto buscado. */
export const resaltar = StateEffect.define<{ linea?: number; q?: string } | null>();

const MAX_COINCIDENCIAS = 2000;
const campoResalte = StateField.define<DecorationSet>({
  create: () => Decoration.none,
  update(v, tr) {
    for (const e of tr.effects) {
      if (!e.is(resaltar)) continue;
      if (!e.value) return Decoration.none;
      const doc = tr.state.doc;
      const rangos = [];
      if (e.value.linea && e.value.linea >= 1 && e.value.linea <= doc.lines) {
        rangos.push(Decoration.line({ class: 'cm-linea-hit' }).range(doc.line(e.value.linea).from));
      }
      const q = e.value.q;
      if (q) {
        const texto = doc.toString();
        for (let i = texto.indexOf(q), n = 0; i >= 0 && n < MAX_COINCIDENCIAS; i = texto.indexOf(q, i + q.length), n++) {
          rangos.push(Decoration.mark({ class: 'cm-hit' }).range(i, i + q.length));
        }
      }
      return Decoration.set(rangos, true);
    }
    return tr.docChanged ? Decoration.none : v;
  },
  provide: (f) => EditorView.decorations.from(f),
});

export interface OpcionesEstado {
  doc: Text;
  crlf: boolean;
  lenguaje: string;
  soloLectura: boolean;
  alEditar: (st: EditorState) => void;
}

export function crearEstado(o: OpcionesEstado): EditorState {
  const ext: Extension[] = [
    lineNumbers(), highlightActiveLine(), highlightActiveLineGutter(), drawSelection(), history(), indentOnInput(), bracketMatching(),
    search({ top: true }), campoLineas, campoResalte, temaAmnesia, lenguajeCargado(o.lenguaje),
    keymap.of([...defaultKeymap, ...historyKeymap, ...searchKeymap, indentWithTab]),
    EditorState.tabSize.of(2),
    EditorView.updateListener.of((u) => { if (u.docChanged) o.alEditar(u.state); }),
  ];
  if (o.crlf) ext.push(EditorState.lineSeparator.of('\r\n'));
  if (o.soloLectura) ext.push(EditorState.readOnly.of(true));
  return EditorState.create({ doc: o.doc, extensions: ext });
}

export const textoDe = (st: EditorState) => st.doc.sliceString(0, st.doc.length, st.lineBreak);
