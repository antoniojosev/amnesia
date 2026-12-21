// WebSocket falso para la prueba e2e: sustituye al del navegador ANTES de montar
// Xterm.tsx, de modo que el componente real recibe "salida de la aplicación" desde la
// página y lo que la terminal le escribiría a la aplicación queda anotado.
export interface Registro {
  /** Lo que la terminal enviaría a la aplicación (pulsaciones, respuestas a consultas). */
  salida: string[];
  /** Mensajes de control en JSON (tamaño). */
  control: string[];
}

export const registro: Registro = { salida: [], control: [] };
let abierto: FalsoWS | undefined;

class FalsoWS {
  static CONNECTING = 0;
  static OPEN = 1;
  static CLOSING = 2;
  static CLOSED = 3;
  readyState = 0;
  binaryType = 'blob';
  onopen: (() => void) | null = null;
  onmessage: ((e: { data: unknown }) => void) | null = null;
  onclose: (() => void) | null = null;
  constructor(public url: string) {
    abierto = this;
    queueMicrotask(() => { this.readyState = 1; this.onopen?.(); });
  }
  send(d: string | Uint8Array) {
    if (typeof d === 'string') registro.control.push(d);
    else registro.salida.push(new TextDecoder().decode(d));
  }
  close() { this.readyState = 3; }
}

/** Entrega bytes a la terminal como si los hubiera impreso la aplicación. */
export function imprimir(texto: string) {
  const u = new TextEncoder().encode(texto);
  abierto?.onmessage?.({ data: u.buffer.slice(u.byteOffset, u.byteOffset + u.byteLength) });
}

(window as unknown as { WebSocket: unknown }).WebSocket = FalsoWS;
