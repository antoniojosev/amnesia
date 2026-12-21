// Parser del diff unificado de git a líneas con doble numeración.
export type TipoLinea = 'hunk' | 'ctx' | 'add' | 'del' | 'meta';
export interface LineaDiff { tipo: TipoLinea; viejo?: number; nuevo?: number; texto: string }

const CABECERA = /^(diff --git|index |--- |\+\+\+ |new file mode|deleted file mode|old mode|new mode|similarity index|rename from|rename to|copy from|copy to)/;
const HUNK = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/;

export function parsearDiff(texto: string): LineaDiff[] {
  const out: LineaDiff[] = [];
  let viejo = 0, nuevo = 0, enHunk = false;
  const lineas = texto.split('\n');
  if (lineas[lineas.length - 1] === '') lineas.pop();
  for (const l of lineas) {
    const h = HUNK.exec(l);
    if (h) {
      viejo = Number(h[1]); nuevo = Number(h[2]); enHunk = true;
      out.push({ tipo: 'hunk', texto: l });
      continue;
    }
    if (!enHunk || l.startsWith('diff --git')) {
      if (l.startsWith('diff --git')) enHunk = false;
      if (l.startsWith('Binary files') || l.startsWith('GIT binary patch')) out.push({ tipo: 'meta', texto: 'archivo binario' });
      else if (!CABECERA.test(l) && l) out.push({ tipo: 'meta', texto: l });
      continue;
    }
    if (l.startsWith('+')) out.push({ tipo: 'add', nuevo: nuevo++, texto: l.slice(1) });
    else if (l.startsWith('-')) out.push({ tipo: 'del', viejo: viejo++, texto: l.slice(1) });
    else if (l.startsWith('\\')) out.push({ tipo: 'meta', texto: l.slice(2) });
    else out.push({ tipo: 'ctx', viejo: viejo++, nuevo: nuevo++, texto: l.slice(1) });
  }
  return out;
}

/** "hace 3 d", "ayer", "hoy" a partir de una fecha ISO. */
export function relativa(iso: string, ahora = Date.now()): string {
  const t = new Date(iso).getTime();
  if (isNaN(t)) return '';
  const dias = Math.floor((ahora - t) / 86_400_000);
  if (dias <= 0) return 'hoy';
  if (dias === 1) return 'ayer';
  if (dias < 30) return `hace ${dias} d`;
  const meses = Math.floor(dias / 30);
  return meses < 12 ? `hace ${meses} m` : `hace ${Math.floor(meses / 12)} a`;
}

export function partirRuta(ruta: string): { dir: string; nombre: string } {
  const i = ruta.lastIndexOf('/');
  return i < 0 ? { dir: '', nombre: ruta } : { dir: ruta.slice(0, i + 1), nombre: ruta.slice(i + 1) };
}
