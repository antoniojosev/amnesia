// Tema de CodeMirror: los tokens del inventario §3.8 (editor 12.5px/1.65 mono).
import { EditorView } from '@codemirror/view';
import { HighlightStyle, syntaxHighlighting } from '@codemirror/language';
import { tags as t } from '@lezer/highlight';

const MONO = "'SF Mono','JetBrains Mono',monospace";

const tema = EditorView.theme({
  '&': { height: '100%', backgroundColor: 'var(--fondo-hondo)', color: 'var(--texto-2)', fontSize: '12.5px' },
  '&.cm-focused': { outline: 'none' },
  '.cm-scroller': { fontFamily: MONO, lineHeight: '1.65', overflow: 'auto' },
  '.cm-content': { caretColor: 'var(--texto-control)', padding: '8px 0 20px' },
  '.cm-line': { padding: '0 24px 0 14px' },
  '.cm-cursor, .cm-dropCursor': { borderLeftColor: 'var(--texto-control)' },
  '&.cm-focused .cm-selectionBackground, .cm-selectionBackground, .cm-content ::selection': { backgroundColor: 'var(--fondo-activo)' },
  '.cm-activeLine': { backgroundColor: '#ffffff08' },
  '.cm-gutters': { backgroundColor: 'transparent', color: 'var(--texto-meta)', border: 'none', padding: '8px 0 20px' },
  '.cm-lineNumbers .cm-gutterElement': { minWidth: '52px', padding: '0 14px 0 0', fontSize: '11px', lineHeight: '20.625px', boxSizing: 'border-box' },
  '.cm-lineNumbers .cm-gutterElement.cm-lc': { color: 'var(--ok)' },
  '.cm-activeLineGutter': { backgroundColor: 'transparent', color: 'var(--texto-meta)' },
  '.cm-linea-hit': { backgroundColor: '#e2a53f1f' },
  '.cm-hit': { backgroundColor: '#6ea2e612', borderRadius: '2px' },
  '.cm-matchingBracket, &.cm-focused .cm-matchingBracket': { backgroundColor: 'var(--fondo-activo)', outline: 'none' },
  '.cm-searchMatch': { backgroundColor: '#6ea2e633' },
  '.cm-searchMatch.cm-searchMatch-selected': { backgroundColor: '#e2a53f55' },
  '.cm-panels': { backgroundColor: 'var(--fondo-panel)', color: 'var(--texto-2)', borderBottom: '1px solid var(--fondo-control)', font: `11.5px ${MONO}` },
  '.cm-panels input, .cm-panels button': { font: `11.5px ${MONO}`, color: 'var(--texto)', background: 'var(--fondo-hondo)', border: '1px solid var(--fondo-hover)', borderRadius: '5px', padding: '2px 6px' },
  '.cm-panels button': { background: 'var(--fondo-control)', cursor: 'pointer' },
  '.cm-panels label': { color: 'var(--texto-meta)' },
  '.cm-panels [name=close]': { background: 'transparent', border: 'none', color: 'var(--texto-meta)' },
}, { dark: true });

const resaltado = HighlightStyle.define([
  { tag: [t.keyword, t.modifier, t.controlKeyword, t.operatorKeyword, t.definitionKeyword, t.moduleKeyword], color: 'var(--otro)' },
  { tag: [t.string, t.special(t.string), t.regexp], color: 'var(--ok-texto)' },
  { tag: [t.number, t.bool, t.null, t.atom], color: 'var(--atencion-texto)' },
  { tag: [t.comment, t.lineComment, t.blockComment, t.docComment], color: 'var(--texto-meta)' },
  { tag: [t.function(t.variableName), t.function(t.propertyName), t.definition(t.function(t.variableName))], color: 'var(--trabajando)' },
  { tag: [t.typeName, t.className, t.namespace], color: 'var(--trabajando)' },
  { tag: [t.tagName], color: 'var(--otro)' },
  { tag: [t.attributeName], color: 'var(--atencion-texto)' },
  { tag: t.heading, color: 'var(--texto)', fontWeight: '600' },
  { tag: [t.link, t.url], color: 'var(--trabajando)' },
  { tag: t.emphasis, fontStyle: 'italic' },
  { tag: t.strong, fontWeight: '600' },
]);

export const temaAmnesia = [tema, syntaxHighlighting(resaltado)];
