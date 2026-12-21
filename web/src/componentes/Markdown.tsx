// Markdown mínimo y seguro (descripción y comentarios de un PR): encabezados, listas, casillas, citas,
// bloques de código, `código`, **negrita**, *cursiva*, ~~tachado~~ y enlaces http(s). Se arman nodos: nunca innerHTML,
// así nada de lo que venga de GitHub se ejecuta. Imágenes, solo las adjuntas de amnesia (una línea
// ![alt](adjunto:<nombre>)) y solo si quien pinta sabe resolverlas (`adjunto`): nunca se pide una URL de fuera.
import { For, Match, Switch, type JSX } from 'solid-js';

type Bloque =
  | { t: 'h'; n: number; texto: string } | { t: 'p'; texto: string } | { t: 'code'; texto: string }
  | { t: 'cita'; texto: string } | { t: 'lista'; items: { texto: string; casilla?: boolean }[]; orden: boolean } | { t: 'hr' }
  | { t: 'img'; alt: string; nombre: string };

const RE_IMG = /^\s*!\[([^\]]*)\]\(adjunto:([0-9]{8}-[0-9]{6}-[0-9a-f]{8}\.(?:png|jpg|gif|webp))\)\s*$/;

function bloques(md: string): Bloque[] {
  const out: Bloque[] = [];
  const lineas = md.replace(/\r\n/g, '\n').split('\n');
  let i = 0;
  while (i < lineas.length) {
    const l = lineas[i];
    if (/^```/.test(l)) {
      const cod: string[] = [];
      i++;
      while (i < lineas.length && !/^```/.test(lineas[i])) cod.push(lineas[i++]);
      i++; out.push({ t: 'code', texto: cod.join('\n') }); continue;
    }
    const img = RE_IMG.exec(l);
    if (img) { out.push({ t: 'img', alt: img[1], nombre: img[2] }); i++; continue; }
    const h = /^(#{1,6})\s+(.*)$/.exec(l);
    if (h) { out.push({ t: 'h', n: h[1].length, texto: h[2] }); i++; continue; }
    if (/^\s*([-*_])\s*\1\s*\1[\s\-*_]*$/.test(l)) { out.push({ t: 'hr' }); i++; continue; }
    if (/^>\s?/.test(l)) {
      const c: string[] = [];
      while (i < lineas.length && /^>\s?/.test(lineas[i])) c.push(lineas[i++].replace(/^>\s?/, ''));
      out.push({ t: 'cita', texto: c.join(' ') }); continue;
    }
    if (/^\s*([-*+]|\d+[.)])\s+/.test(l)) {
      const orden = /^\s*\d/.test(l);
      const items: { texto: string; casilla?: boolean }[] = [];
      while (i < lineas.length && /^\s*([-*+]|\d+[.)])\s+/.test(lineas[i])) {
        const x = lineas[i++].replace(/^\s*([-*+]|\d+[.)])\s+/, '');
        const c = /^\[( |x|X)\]\s+(.*)$/.exec(x);
        items.push(c ? { texto: c[2], casilla: c[1] !== ' ' } : { texto: x });
      }
      out.push({ t: 'lista', items, orden }); continue;
    }
    if (!l.trim()) { i++; continue; }
    const p: string[] = [];
    while (i < lineas.length && lineas[i].trim() && !RE_IMG.test(lineas[i]) && !/^(#{1,6}\s|```|>|\s*([-*+]|\d+[.)])\s+)/.test(lineas[i])) p.push(lineas[i++]);
    out.push({ t: 'p', texto: p.join(' ') });
  }
  return out;
}

/** Texto en línea: `código`, **negrita**, *cursiva*, [enlace](https://…) y URLs sueltas. */
export function EnLinea(p: { texto: string }): JSX.Element {
  const partes: JSX.Element[] = [];
  const re = /(`[^`]+`)|(\*\*[^*]+\*\*)|(\*[^*\s][^*]*\*)|(\[[^\]]+\]\((https?:\/\/[^)\s]+)\))|(https?:\/\/[^\s)]+)|(~~[^~]+~~)/g;
  let ultimo = 0, m: RegExpExecArray | null;
  while ((m = re.exec(p.texto))) {
    if (m.index > ultimo) partes.push(p.texto.slice(ultimo, m.index));
    if (m[1]) partes.push(<code class="md-code">{m[1].slice(1, -1)}</code>);
    else if (m[2]) partes.push(<strong>{m[2].slice(2, -2)}</strong>);
    else if (m[3]) partes.push(<em>{m[3].slice(1, -1)}</em>);
    else if (m[4]) partes.push(<a class="md-a" href={m[5]} target="_blank" rel="noopener noreferrer">{m[4].slice(1, m[4].indexOf(']'))}</a>);
    else if (m[7]) partes.push(<s>{m[7].slice(2, -2)}</s>);
    else if (m[6]) partes.push(<a class="md-a" href={m[6]} target="_blank" rel="noopener noreferrer">{m[6]}</a>);
    ultimo = re.lastIndex;
  }
  if (ultimo < p.texto.length) partes.push(p.texto.slice(ultimo));
  return <>{partes}</>;
}

/** `adjunto`: da la URL de un adjunto por su nombre; sin él, las imágenes salen como su texto alternativo. */
export default function Markdown(p: { texto: string; vacio?: string; adjunto?: (nombre: string) => string | undefined }) {
  return (
    <div class="md">
      <For each={bloques(p.texto)} fallback={<span class="md-vacio">{p.vacio ?? 'sin descripción'}</span>}>{(b) => (
        <Switch>
          <Match when={b.t === 'h' && b}>{(x) => <div class={`md-h md-h${Math.min(x().n, 3)}`}><EnLinea texto={x().texto} /></div>}</Match>
          <Match when={b.t === 'p' && b}>{(x) => <p><EnLinea texto={x().texto} /></p>}</Match>
          <Match when={b.t === 'code' && b}>{(x) => <pre class="md-pre">{x().texto}</pre>}</Match>
          <Match when={b.t === 'cita' && b}>{(x) => <blockquote class="md-cita"><EnLinea texto={x().texto} /></blockquote>}</Match>
          <Match when={b.t === 'hr'}><hr class="md-hr" /></Match>
          <Match when={b.t === 'img' && b}>{(x) => {
            const url = p.adjunto?.(x().nombre);
            return url
              ? <a class="md-img" href={url} target="_blank" rel="noopener noreferrer" data-adjunto-img={x().nombre} onClick={(e) => e.stopPropagation()}><img src={url} alt={x().alt} loading="lazy" /></a>
              : <p class="md-vacio">[{x().alt || 'imagen'}]</p>;
          }}</Match>
          <Match when={b.t === 'lista' && b}>{(x) => (
            <ul class="md-lista" classList={{ 'md-lista--orden': x().orden }}>
              <For each={x().items}>{(it) => (
                <li classList={{ 'md-casilla': it.casilla !== undefined }}>
                  {it.casilla !== undefined ? <span class="md-caja" classList={{ 'md-caja--on': it.casilla }}>{it.casilla ? '✓' : ''}</span> : null}
                  <span><EnLinea texto={it.texto} /></span>
                </li>
              )}</For>
            </ul>
          )}</Match>
        </Switch>
      )}</For>
    </div>
  );
}
