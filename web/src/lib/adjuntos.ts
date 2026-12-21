// Imágenes pegadas en un texto que lee un agente (el spec de una tarjeta, el primer mensaje de un hilo). Al
// pegar una imagen: se sube como adjunto del workspace, en el cursor queda ![captura N](adjunto:<nombre>) y,
// debajo, su transcripción hecha por un modelo, editable como el resto del texto. El archivo se conserva y el
// agente lo recibe con su ruta (app/adjuntos.go). Mientras sube o transcribe queda una marca entre corchetes
// que se sustituye al terminar; si la persona la borra, no se pisa nada.
import { createSignal, type Accessor } from 'solid-js';
import { api, type Adjunto } from './api';

export const RE_REF_ADJUNTO = /adjunto:([0-9]{8}-[0-9]{6}-[0-9a-f]{8}\.(?:png|jpg|gif|webp))/;

export type EstadoAdjunto = 'subiendo' | 'transcribiendo' | 'listo' | 'error';
export interface AdjuntoPegado { n: number; estado: EstadoAdjunto; adjunto?: Adjunto; url?: string; error?: string }

/** La imagen del portapapeles de un evento de pegado, si la hay. */
export function imagenDelPegado(e: ClipboardEvent): File | null {
  for (const it of Array.from(e.clipboardData?.items ?? [])) {
    if (it.kind === 'file' && it.type.startsWith('image/')) return it.getAsFile();
  }
  return null;
}

const marcaSubiendo = (n: number) => `[subiendo captura ${n}…]`;
const marcaTranscribiendo = (n: number) => `[transcribiendo captura ${n}…]`;

/** Inserta `bloque` en `texto` en la selección [desde, hasta), con un salto antes y después si hace falta. */
export function insertar(texto: string, desde: number, hasta: number, bloque: string): { texto: string; cursor: number } {
  const antes = texto.slice(0, desde), despues = texto.slice(hasta);
  const pre = antes && !antes.endsWith('\n') ? '\n' : '';
  const post = despues && !despues.startsWith('\n') ? '\n' : '';
  const nuevo = `${antes}${pre}${bloque}${post}${despues}`;
  return { texto: nuevo, cursor: (antes + pre + bloque).length };
}

export interface OpcionesPegado {
  host: Accessor<string | undefined>;
  ws: Accessor<string | undefined>; // nombre del workspace
  valor: Accessor<string>;
  poner: (v: string) => void;
}

/**
 * Pegado de imágenes en un textarea. `alPegar` devuelve true si el evento era una imagen (y ya lo atendió):
 * quien llama no debe hacer nada más con él. `adjuntos` es lo pegado en esta edición, para las miniaturas.
 */
export function pegadoDeImagenes(o: OpcionesPegado) {
  const [adjuntos, setAdjuntos] = createSignal<AdjuntoPegado[]>([]);
  const actualizar = (n: number, cambio: Partial<AdjuntoPegado>) => setAdjuntos((xs) => xs.map((x) => (x.n === n ? { ...x, ...cambio } : x)));
  /** Sustituye la marca por el texto; si la persona la borró, no toca nada. */
  const sustituir = (marca: string, por: string) => {
    const v = o.valor();
    if (v.includes(marca)) o.poner(v.replace(marca, por));
  };
  const siguiente = () => {
    const usados = [...o.valor().matchAll(/!\[captura (\d+)\]/g)].map((m) => Number(m[1]));
    return Math.max(0, ...usados, ...adjuntos().map((x) => x.n)) + 1;
  };

  async function transcribir(n: number, a: Adjunto) {
    const host = o.host(), ws = o.ws();
    if (!host || !ws) return;
    actualizar(n, { estado: 'transcribiendo', error: undefined });
    try {
      const { texto } = await api.transcribirAdjunto(host, ws, a.nombre);
      sustituir(marcaTranscribiendo(n), texto.trim() ? `Captura ${n}, transcrita:\n${texto.trim()}` : '');
      actualizar(n, { estado: 'listo' });
    } catch (e) {
      sustituir(marcaTranscribiendo(n), '');
      actualizar(n, { estado: 'error', error: e instanceof Error ? e.message : 'no se pudo transcribir' });
    }
  }

  function alPegar(e: ClipboardEvent): boolean {
    const img = imagenDelPegado(e);
    if (!img) return false;
    e.preventDefault();
    const el = e.currentTarget as HTMLTextAreaElement;
    const host = o.host(), ws = o.ws();
    const n = siguiente();
    if (!host || !ws) {
      setAdjuntos((xs) => [...xs, { n, estado: 'error', error: 'elige un workspace para pegar imágenes' }]);
      return true;
    }
    const r = insertar(o.valor(), el.selectionStart ?? o.valor().length, el.selectionEnd ?? o.valor().length, marcaSubiendo(n));
    o.poner(r.texto);
    queueMicrotask(() => { el.selectionStart = el.selectionEnd = r.cursor; });
    setAdjuntos((xs) => [...xs, { n, estado: 'subiendo', url: URL.createObjectURL(img) }]);
    void (async () => {
      try {
        const a = await api.subirAdjunto(host, ws, img);
        sustituir(marcaSubiendo(n), `![captura ${n}](${a.ref})\n\n${marcaTranscribiendo(n)}`);
        actualizar(n, { adjunto: a });
        await transcribir(n, a);
      } catch (err) {
        sustituir(marcaSubiendo(n), '');
        actualizar(n, { estado: 'error', error: err instanceof Error ? err.message : 'no se pudo subir la imagen' });
      }
    })();
    return true;
  }

  /** Vuelve a transcribir una captura que falló: añade su transcripción tras su referencia. */
  async function reintentar(n: number) {
    const x = adjuntos().find((a) => a.n === n);
    if (!x?.adjunto) return;
    const ref = `![captura ${n}](${x.adjunto.ref})`;
    if (!o.valor().includes(ref)) return;
    o.poner(o.valor().replace(ref, `${ref}\n\n${marcaTranscribiendo(n)}`));
    await transcribir(n, x.adjunto);
  }

  const ocupado = () => adjuntos().some((x) => x.estado === 'subiendo' || x.estado === 'transcribiendo');
  return { alPegar, adjuntos, reintentar, ocupado };
}
