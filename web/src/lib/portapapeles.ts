// Portapapeles de las terminales de la interfaz: copiar, pegar, atajos al estilo de
// Windows Terminal y el manejador de OSC 52 (la secuencia con la que las aplicaciones
// de terminal, Claude Code entre ellas, piden copiar al portapapeles del sistema).
// Es código sin DOM de Solid para poder probarse en un Chromium real (web/e2e).
import type { Terminal } from '@xterm/xterm';

/** Tope del texto que una aplicación puede copiar por OSC 52, ya decodificado. */
export const LIMITE_OSC52 = 1024 * 1024;

/**
 * Qué decir sobre seleccionar y copiar cuando la aplicación de la terminal captura el
 * ratón (Claude Code, vim, tmux...): xterm deja seleccionar a mano con Shift+arrastrar.
 */
export const AYUDA_COPIAR =
  'Si la aplicación captura el ratón y arrastrar no selecciona: mantén Shift y arrastra para seleccionar con la terminal; ' +
  'luego Ctrl+C o Ctrl+Shift+C copian esa selección (clic derecho también).';

export type Avisar = (texto: string) => void;

/** Escribe en el portapapeles del sistema. Devuelve si el navegador lo permitió. */
export async function copiar(texto: string): Promise<boolean> {
  if (!texto) return false;
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(texto);
      return true;
    }
  } catch { /* sin permiso o sin foco: se prueba el camino viejo */ }
  // Contexto no seguro (se entra por la IP de la red) o permiso denegado: textarea temporal.
  // select() le quita el foco a quien lo tuviera (la textarea de xterm): se le devuelve al
  // terminar, porque OSC 52 llega de forma asíncrona y la terminal no puede perder el teclado.
  const previo = document.activeElement as HTMLElement | null;
  const t = document.createElement('textarea');
  t.value = texto;
  t.setAttribute('readonly', '');
  t.style.cssText = 'position:fixed;opacity:0;top:0;left:0';
  document.body.appendChild(t);
  t.select();
  let ok = false;
  try { ok = document.execCommand('copy'); } catch { /* sin permiso */ }
  t.remove();
  if (previo && previo !== document.body && previo.isConnected) previo.focus({ preventScroll: true });
  return ok;
}

/**
 * Sube una imagen pegada al daemon y devuelve la ruta del archivo donde quedó: la
 * terminal recibe esa ruta, y Claude Code la convierte en una imagen adjunta.
 */
export type SubirImagen = (imagen: Blob) => Promise<string>;

const AVISO_SIN_LECTURA =
  'El navegador no dejó leer el portapapeles. Usa Ctrl+V (no pide permiso), o entra por localhost o https y concede el permiso.';

/** Pega una imagen: la sube y escribe su ruta en la terminal. */
async function pegarImagen(term: Terminal, imagen: Blob, subir: SubirImagen | undefined, avisar: Avisar) {
  if (!subir) {
    avisar('Esta terminal no acepta imágenes pegadas.');
    return;
  }
  try {
    const ruta = await subir(imagen);
    // Con espacio al final, como al arrastrar un archivo: se puede seguir escribiendo.
    term.paste(rutaParaPegar(ruta) + ' ');
  } catch (e) {
    avisar(`No se pudo pegar la imagen: ${e instanceof Error ? e.message : String(e)}`);
  }
}

/** Cita la ruta si lleva espacios o comillas (las que crea amnesia no los llevan). */
export function rutaParaPegar(ruta: string): string {
  return /[\s'"\\]/.test(ruta) ? `'${ruta.replace(/'/g, `'\\''`)}'` : ruta;
}

/** La imagen de un portapapeles cuando no trae texto (con texto, se pega el texto). */
export function imagenDe(datos: DataTransfer | null): File | null {
  if (!datos || datos.getData('text/plain')) return null;
  for (const it of Array.from(datos.items)) {
    if (it.kind === 'file' && it.type.startsWith('image/')) return it.getAsFile();
  }
  return null;
}

/**
 * Pega lo que haya en el portapapeles leyéndolo con la API asíncrona (clic derecho,
 * Ctrl+Shift+V): texto, o una imagen si no hay texto. Necesita permiso de lectura;
 * Ctrl+V no lo necesita porque usa el pegado nativo del navegador.
 */
export async function pegar(term: Terminal, subir?: SubirImagen, avisar: Avisar = () => {}) {
  try {
    if (navigator.clipboard?.read) {
      const items = await navigator.clipboard.read();
      for (const it of items) {
        if (it.types.includes('text/plain')) {
          const t = await (await it.getType('text/plain')).text();
          if (t) term.paste(t);
          return;
        }
      }
      for (const it of items) {
        const tipo = it.types.find((x) => x.startsWith('image/'));
        if (tipo) {
          await pegarImagen(term, await it.getType(tipo), subir, avisar);
          return;
        }
      }
      return;
    }
    const t = await navigator.clipboard.readText();
    if (t) term.paste(t);
  } catch {
    avisar(AVISO_SIN_LECTURA);
  }
}

const AVISO_SIN_PERMISO =
  'El navegador no dejó escribir en el portapapeles, así que lo que la aplicación copió no llegó. ' +
  'Entra por localhost o por https y concede el permiso del portapapeles; mientras tanto, Shift+arrastrar y Ctrl+Shift+C copian a mano.';

export type ResultadoOsc52 =
  | { tipo: 'copiar'; texto: string }
  | { tipo: 'ignorar'; motivo: 'lectura' | 'vacio' | 'invalido' }
  | { tipo: 'excede'; bytes: number };

// Pc: selecciones destino (c portapapeles, p primaria, q secundaria, s selección, 0-7 búfers).
// El navegador solo tiene un portapapeles: cualquier combinación válida va a él.
const SELECCIONES = /^[cpqs0-7]*$/;

/**
 * Interpreta la carga de un OSC 52 («Pc;Pd»). Solo atiende escrituras: la lectura
 * («?») se ignora siempre, porque contestarla le entregaría el portapapeles del
 * usuario a cualquier programa que imprima en la terminal.
 */
export function interpretarOsc52(datos: string): ResultadoOsc52 {
  const i = datos.indexOf(';');
  if (i < 0) return { tipo: 'ignorar', motivo: 'invalido' };
  const pc = datos.slice(0, i);
  const pd = datos.slice(i + 1).replace(/\s+/g, '');
  if (!SELECCIONES.test(pc)) return { tipo: 'ignorar', motivo: 'invalido' };
  if (pd === '?') return { tipo: 'ignorar', motivo: 'lectura' };
  if (pd === '') return { tipo: 'ignorar', motivo: 'vacio' }; // «borrar» no se atiende
  if (!/^[A-Za-z0-9+/]*={0,2}$/.test(pd) || pd.length % 4 === 1) return { tipo: 'ignorar', motivo: 'invalido' };
  // Tamaño decodificado estimado antes de decodificar nada.
  const bytes = Math.floor((pd.length * 3) / 4) - (pd.endsWith('==') ? 2 : pd.endsWith('=') ? 1 : 0);
  if (bytes > LIMITE_OSC52) return { tipo: 'excede', bytes };
  let bin: string;
  try { bin = atob(pd); } catch { return { tipo: 'ignorar', motivo: 'invalido' }; }
  const texto = new TextDecoder('utf-8').decode(Uint8Array.from(bin, (c) => c.charCodeAt(0)));
  if (!texto) return { tipo: 'ignorar', motivo: 'vacio' };
  return { tipo: 'copiar', texto };
}

/**
 * Registra el manejador de OSC 52 en la terminal: las aplicaciones que copian
 * («copiado» en Claude Code) llegan al portapapeles del sistema. xterm.js no trae
 * nada para esto por defecto. Si el navegador no deja escribir, se avisa.
 */
export function manejarOsc52(
  term: Pick<Terminal, 'parser'>,
  opc: { avisar: Avisar; copiar?: (t: string) => Promise<boolean> },
) {
  const escribir = opc.copiar ?? copiar;
  term.parser.registerOscHandler(52, (datos) => {
    const r = interpretarOsc52(datos);
    if (r.tipo === 'excede') {
      opc.avisar(`La aplicación quiso copiar ${r.bytes} bytes y el tope es ${LIMITE_OSC52} bytes (1 MB): no se copió.`);
    } else if (r.tipo === 'copiar') {
      void escribir(r.texto).then((ok) => { if (!ok) opc.avisar(AVISO_SIN_PERMISO); });
    }
    return true; // siempre atendido: nunca se contesta ni se deja pasar
  });
}

// Copiar y pegar como en Windows Terminal: Ctrl+C con selección copia (sin
// selección manda la interrupción), Ctrl+V pega, Ctrl+Shift+C/V y Ctrl/Shift+Insert,
// y el clic derecho copia si hay selección o pega si no. Pegar acepta texto e
// imágenes: una imagen se sube al daemon y se pega su ruta (ver SubirImagen).
export function atajosPortapapeles(term: Terminal, el: HTMLElement, avisar: Avisar, subir?: SubirImagen) {
  const copiarSeleccion = () => {
    void copiar(term.getSelection()).then((ok) => { if (!ok) avisar(AVISO_SIN_PERMISO); });
  };
  term.attachCustomKeyEventHandler((e) => {
    if (e.type !== 'keydown') return true;
    const k = e.key.toLowerCase();
    const copia = (e.ctrlKey && !e.altKey && k === 'c' && (e.shiftKey || term.hasSelection())) || (e.ctrlKey && k === 'insert');
    if (copia) {
      e.preventDefault();
      if (term.hasSelection()) copiarSeleccion();
      if (!e.shiftKey) term.clearSelection();
      return false;
    }
    if ((e.ctrlKey && e.shiftKey && k === 'v') || (e.shiftKey && k === 'insert')) {
      e.preventDefault();
      void pegar(term, subir, avisar);
      return false;
    }
    // Ctrl+V: xterm lo convertiría en ^V y cancelaría el evento, y el navegador no
    // llegaría a pegar. Se le quita a xterm SIN preventDefault: el navegador dispara
    // su pegado nativo (sin pedir permiso) y lo atiende el manejador de «paste».
    if (e.ctrlKey && !e.shiftKey && !e.altKey && !e.metaKey && k === 'v') return false;
    return true;
  });
  // Pegado nativo (Ctrl+V, Cmd+V, el menú del navegador): el texto lo pega xterm; una
  // imagen sola se intercepta antes que xterm, que solo sabe pegar texto.
  el.addEventListener('paste', (e) => {
    const img = imagenDe(e.clipboardData);
    if (!img) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    void pegarImagen(term, img, subir, avisar);
  }, true);
  el.addEventListener('contextmenu', (e) => {
    e.preventDefault();
    if (term.hasSelection()) {
      copiarSeleccion();
      term.clearSelection();
    } else {
      void pegar(term, subir, avisar);
    }
    term.focus();
  });
}

/**
 * Todo el portapapeles de una terminal de la interfaz en un solo punto: atajos de
 * teclado, clic derecho y OSC 52. Lo usan Xterm.tsx y la página de la prueba e2e, para
 * que lo que se prueba sea el cableado real.
 */
export function instalarPortapapeles(term: Terminal, el: HTMLElement, avisar: Avisar, subir?: SubirImagen) {
  atajosPortapapeles(term, el, avisar, subir);
  manejarOsc52(term, { avisar });
}
