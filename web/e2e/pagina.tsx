// Página mínima para la prueba e2e: monta el componente REAL (src/componentes/Xterm.tsx)
// con un WebSocket falso, sin daemon. Así lo que se prueba es el cableado de producción
// (atajos, OSC 52, aviso), no una copia suya.
// Parámetro de la URL: sin=1 monta un xterm pelado, sin ningún manejador de portapapeles
// (la terminal tal como estaba antes del arreglo): es el control que confirma la causa.
// destino=1 monta la terminal con un destino de enlaces que anota en __t.enlaces lo que se pincha (rutas, commits).
import { imprimir, registro } from './falso-ws';
import { render } from 'solid-js/web';
import { Terminal } from '@xterm/xterm';
import '@xterm/xterm/css/xterm.css';
import Xterm from '../src/componentes/Xterm';

declare global {
  interface Window {
    __t: { registro: typeof registro; imprimir: (t: string) => Promise<void>; enlaces: string[] };
  }
}

const raiz = document.getElementById('t')!;
const q = new URLSearchParams(location.search);
const esperar = (ms: number) => new Promise<void>((ok) => setTimeout(ok, ms));

if (q.has('sin')) {
  const term = new Terminal({ cols: 60, rows: 10, fontFamily: 'monospace', fontSize: 14 });
  term.open(raiz);
  term.onData((d) => registro.salida.push(d));
  window.__t = { registro, imprimir: (t) => new Promise<void>((ok) => term.write(t, ok)), enlaces: [] };
} else {
  const enlaces: string[] = [];
  const destino = q.has('destino') ? {
    abrirArchivo: (ruta: string, linea?: number) => enlaces.push(`archivo ${ruta}${linea ? `:${linea}` : ''}`),
    abrirCommit: (hash: string) => enlaces.push(`commit ${hash}`),
  } : undefined;
  render(() => <Xterm host="" id="e2e" fondo="#000000" pad="0" destino={destino} />, raiz);
  // La terminal tarda en abrirse (fuentes, ajuste); imprimir espera a que esté conectada.
  window.__t = {
    registro,
    enlaces,
    imprimir: async (t) => {
      while (!document.querySelector('.xterm-helper-textarea')) await esperar(20);
      await esperar(50);
      imprimir(t);
      await esperar(80); // xterm procesa la escritura en su propio ciclo
    },
  };
}
