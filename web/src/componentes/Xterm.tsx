// xterm.js enlazado al WebSocket de una terminal del daemon. Una instancia viva por
// terminal (host + id), cacheada: al cambiar de pestaña/tarjeta solo se desmonta y
// vuelve a montar el elemento, sin reconectar.
import { Show, createEffect, createMemo, createSignal, onCleanup, untrack, type Accessor, type JSX } from 'solid-js';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { WebglAddon } from '@xterm/addon-webgl';
import '@xterm/xterm/css/xterm.css';
import { api } from '../lib/api';
import { proveedorEnlaces, type DestinoEnlaces } from '../lib/enlaces';
import { terminales } from '../lib/terminales';
import { AYUDA_COPIAR, instalarPortapapeles } from '../lib/portapapeles';

// Symbols Nerd Font Mono entra de respaldo para los iconos de prompts como powerlevel10k.
const FUENTE = "'SF Mono','JetBrains Mono','Symbols Nerd Font Mono',monospace";
const TAM = 13;
const ALTO_FILA = TAM * 1.6; // 20,8 px: las filas deben medir lo mismo que en el prototipo

interface Sesion {
  clave: string;
  host: string;
  id: string;
  term: Terminal;
  fit: FitAddon;
  el: HTMLDivElement;
  ws?: WebSocket;
  abierto: boolean;
  fin: Accessor<number | undefined>;
  setFin: (c: number) => void;
  /** El daemon ya no tiene esta terminal (se reinició o la cerró otra pestaña). */
  perdida: Accessor<boolean>;
  setPerdida: (v: boolean) => void;
  descartada: boolean;
  intento: number;
  alguna: boolean; // alguna conexión llegó a abrirse
  reconectando: boolean;
  timer?: number;
  /** Aviso de copiado fallido (el navegador no dejó escribir en el portapapeles). */
  aviso: Accessor<string>;
  setAviso: (t: string) => void;
  /** Adónde llevan las rutas y los commits: lo fija la vista que la muestra ahora (tarjeta o hilo). */
  destino?: DestinoEnlaces;
}

const cache = new Map<string, Sesion>();
// Se incrementa al descartar una sesión para que los Xterm montados vuelvan a engancharse.
const [generacion, setGeneracion] = createSignal(0);

const tema = (fondo: string) => ({
  background: fondo, foreground: 'var(--texto-2)', cursor: 'var(--texto-control)', cursorAccent: fondo,
  selectionBackground: 'var(--fondo-activo)',
  black: 'var(--fondo-control)', red: 'var(--error)', green: 'var(--ok)', yellow: 'var(--atencion)',
  blue: 'var(--trabajando)', magenta: 'var(--otro)', cyan: '#4fb8b0', white: 'var(--texto-2)',
  brightBlack: 'var(--texto-apagado)', brightRed: 'var(--error-texto)', brightGreen: 'var(--ok-texto)', brightYellow: 'var(--atencion-texto)',
  brightBlue: 'var(--trabajando-texto)', brightMagenta: 'var(--otro-texto)', brightCyan: '#7fd0ca', brightWhite: 'var(--texto)',
});

function enviarTam(s: Sesion) {
  if (s.ws?.readyState !== WebSocket.OPEN) return;
  s.ws.send(JSON.stringify({ tipo: 'tam', cols: s.term.cols, rows: s.term.rows }));
}

function conectar(s: Sesion) {
  if (s.descartada) return;
  const ws = new WebSocket(api.terminalWS(s.host, s.id));
  ws.binaryType = 'arraybuffer';
  s.ws = ws;
  ws.onopen = () => {
    s.intento = 0;
    // Al reconectar el servidor reenvía el buffer entero: se parte de cero.
    if (s.reconectando) s.term.reset();
    s.reconectando = true;
    s.alguna = true;
    enviarTam(s);
  };
  ws.onmessage = (e) => {
    if (typeof e.data === 'string') {
      try {
        const m = JSON.parse(e.data);
        if (m.tipo === 'fin') s.setFin(m.codigo ?? 0);
        else if (m.tipo === 'estado') terminales.publicarEstado(s.host, s.id, m.estado); // lo que ve el sensor del daemon
      } catch { /* control desconocido */ }
      return; // 'lento': el servidor corta y reconectamos en onclose
    }
    s.term.write(new Uint8Array(e.data as ArrayBuffer));
  };
  ws.onclose = () => {
    if (s.ws !== ws || s.descartada || s.fin() !== undefined) return;
    // Tras unos reintentos fallidos se pregunta al daemon si la terminal sigue existiendo:
    // si no (p. ej. el daemon se reinició), se dice en vez de reintentar en silencio
    // mientras lo que se escribe no llega a ninguna parte.
    if (s.intento >= 3) {
      void api.terminales(s.host).then((ts) => {
        if (s.descartada || s.ws !== ws) return;
        if (!ts.some((t) => t.id === s.id)) { s.setPerdida(true); return; }
        s.timer = window.setTimeout(() => conectar(s), 3000);
      }).catch(() => { s.timer = window.setTimeout(() => conectar(s), 3000); });
      s.intento++;
      return;
    }
    s.timer = window.setTimeout(() => conectar(s), Math.min(3000, 200 * 2 ** s.intento++));
  };
}

function crear(host: string, id: string, fondo: string): Sesion {
  const el = document.createElement('div');
  el.style.cssText = 'width:100%;height:100%';
  const term = new Terminal({
    fontFamily: FUENTE, fontSize: TAM, lineHeight: 1, cursorBlink: true, cursorStyle: 'block',
    scrollback: 5000, theme: tema(fondo), allowProposedApi: false,
  });
  const fit = new FitAddon();
  term.loadAddon(fit);
  const [fin, setFin] = createSignal<number | undefined>(undefined);
  const [perdida, setPerdida] = createSignal(false);
  const [aviso, setAvisoSenal] = createSignal('');
  let timerAviso: number | undefined;
  const setAviso = (t: string) => {
    setAvisoSenal(t);
    window.clearTimeout(timerAviso);
    if (t) timerAviso = window.setTimeout(() => setAvisoSenal(''), 12000);
  };
  const s: Sesion = {
    clave: `${host}\0${id}`, host, id, term, fit, el, abierto: false, fin, setFin, perdida, setPerdida,
    descartada: false, intento: 0, alguna: false, reconectando: false, aviso, setAviso,
  };
  term.registerLinkProvider(proveedorEnlaces(term, () => s.destino));
  const enc = new TextEncoder();
  term.onData((d) => { if (s.ws?.readyState === WebSocket.OPEN) s.ws.send(enc.encode(d)); });
  term.onBinary((d) => { if (s.ws?.readyState === WebSocket.OPEN) s.ws.send(Uint8Array.from(d, (c) => c.charCodeAt(0))); });
  term.onResize(() => enviarTam(s));
  // Atajos, clic derecho y OSC 52 (Claude Code y otros copian así; sin esto «copiado» no llega al portapapeles).
  // Una imagen pegada se sube a su daemon y se pega su ruta (Claude Code la adjunta).
  instalarPortapapeles(term, el, setAviso, (img) => api.subirImagen(host, id, img));
  return s;
}

// WebGL dibuja los separadores de powerline y los bloques como formas que llenan la
// celda (customGlyphs); el renderizador DOM los saca de la fuente y, con filas de 1,6,
// quedan más bajos que la línea. Si el navegador retira el contexto (hay un tope de
// contextos por página), la terminal vuelve al DOM sin perder nada.
function usarWebgl(term: Terminal) {
  try {
    const gl = new WebglAddon();
    gl.onContextLoss(() => gl.dispose());
    term.loadAddon(gl);
  } catch { /* sin WebGL: renderizador DOM */ }
}

function abrir(s: Sesion) {
  s.term.open(s.el);
  s.abierto = true;
  // lineHeight de xterm es un multiplicador de la altura de glifo medida: se calibra para 13/1.6.
  try {
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    const h = (s.term as any)._core?._renderService?.dimensions?.css?.cell?.height as number | undefined;
    if (h && h > 0) s.term.options.lineHeight = ALTO_FILA / h;
  } catch { /* se queda en 1 */ }
  usarWebgl(s.term);
  conectar(s);
}

function ajustar(s: Sesion) {
  if (!s.abierto || !s.el.isConnected || s.el.clientWidth === 0 || s.el.clientHeight === 0) return;
  try { s.fit.fit(); } catch { /* aún sin medida */ }
}

/** Cierra la conexión y olvida la instancia (al cerrar una terminal o al retomar una sesión). */
export function descartarXterm(host: string, id: string) {
  const s = cache.get(`${host}\0${id}`);
  if (!s) return;
  s.descartada = true;
  window.clearTimeout(s.timer);
  s.ws?.close();
  s.term.dispose();
  s.el.remove();
  cache.delete(s.clave);
  setGeneracion((n) => n + 1);
}

interface Props {
  host: string;
  id: string;
  fondo: string;
  pad: string; // padding del cuerpo, p. ej. '6px 18px 16px'
  /** No pintar la tarjeta genérica "Sesión terminada" (la pinta quien lo monta). */
  sinFin?: boolean;
  /** Rutas y commits clicables: a qué Archivos y Git llevan. Sin él, solo las URL son enlaces. */
  destino?: DestinoEnlaces;
}

export default function Xterm(p: Props) {
  let cont!: HTMLDivElement;
  const [sesion, setSesion] = createSignal<Sesion>();

  // Host e id por memo: quien monta la terminal los saca de objetos que la foto del daemon renueva
  // cada pocos segundos. Leídos a pelo, el efecto se repetía con cada foto, sacaba la terminal del
  // DOM y el foco caía al body mientras escribías. El memo solo avisa si cambia el texto.
  const host = createMemo(() => p.host);
  const id = createMemo(() => p.id);
  let anterior = '';
  // Si la terminal tenía el foco cuando el efecto se limpió, se le devuelve al re-engancharla.
  let teniaFoco = false;
  createEffect(() => {
    generacion();
    const h = host(), i = id();
    const clave = `${h}\0${i}`;
    // Solo se toma el foco al montar o al cambiar de terminal: cuando se descarta otra
    // terminal, todas las montadas se re-enganchan y no deben robárselo a la que lo tiene.
    const tomarFoco = clave !== anterior || teniaFoco;
    anterior = clave;
    teniaFoco = false;
    let s = cache.get(clave);
    if (!s) { const fondo = untrack(() => p.fondo); s = crear(h, i, fondo); cache.set(clave, s); }
    const ses = s;
    if (cont.firstChild !== ses.el) cont.replaceChildren(ses.el);
    setSesion(ses);
    let vivo = true;
    const listo = async () => {
      if (!ses.abierto) {
        // Cada ejecución del efecto espera a las fuentes; abre la primera que siga viva
        // al terminar (una ejecución anterior pudo quedar invalidada a mitad de la espera).
        // fonts.ready solo espera fuentes ya en uso: las de la terminal se piden explícitamente.
        try {
          await Promise.all([
            document.fonts.load(`${TAM}px "JetBrains Mono"`),
            document.fonts.load(`${TAM}px "Symbols Nerd Font Mono"`, '\ue0b0'),
          ]);
          await document.fonts.ready;
        } catch { /* sin API de fuentes */ }
        if (!vivo || ses.descartada || !ses.el.isConnected) return;
        if (!ses.abierto) abrir(ses);
      }
      if (!vivo) return;
      ajustar(ses);
      if (tomarFoco) ses.term.focus();
    };
    void listo();
    // Cada cambio de tamaño es un SIGWINCH y prompts como powerlevel10k se repintan
    // en cada uno: al arrastrar el alto se ajusta una sola vez, cuando el tamaño se asienta.
    let espera: number | undefined;
    const ro = new ResizeObserver(() => {
      window.clearTimeout(espera);
      espera = window.setTimeout(() => ajustar(ses), 120);
    });
    ro.observe(cont);
    onCleanup(() => {
      vivo = false;
      window.clearTimeout(espera);
      ro.disconnect();
      teniaFoco = ses.el.contains(document.activeElement);
      if (ses.el.parentElement === cont) ses.el.remove();
    });
  });

  // La sesión está cacheada y puede montarse en otra vista: el destino es el de quien la muestra ahora.
  createEffect(() => {
    const ses = sesion(), d = p.destino;
    if (!ses) return;
    ses.destino = d;
    onCleanup(() => { if (ses.destino === d) ses.destino = undefined; });
  });

  const fin = () => sesion()?.fin();
  const perdida = () => !!sesion()?.perdida() && fin() === undefined;
  return (
    <div style={{ flex: '1', 'min-height': '0', display: 'flex', 'flex-direction': 'column' }}>
      <div ref={cont} title={AYUDA_COPIAR} style={{ flex: '1', 'min-height': '0', overflow: 'hidden', padding: p.pad, 'box-sizing': 'border-box' } as JSX.CSSProperties} />
      <Show when={sesion()?.aviso()}>
        <div style={{ padding: '0 18px 10px' }}>
          <div role="status" style={{
            display: 'flex', 'align-items': 'center', gap: '12px', padding: '10px 14px', background: 'var(--atencion-fondo)',
            'border-radius': '8px', color: 'var(--atencion-texto)', 'font-family': 'var(--sans)', 'font-size': '12.5px',
          }}>
            <span style={{ flex: '1' }}>{sesion()?.aviso()}</span>
            <button type="button" data-cerrar-aviso onClick={() => { sesion()?.setAviso(''); sesion()?.term.focus(); }} style={{
              background: 'transparent', border: '1px solid var(--atencion-texto)', 'border-radius': '6px', color: 'var(--atencion-texto)',
              'font-family': 'inherit', 'font-size': '12px', padding: '3px 10px', cursor: 'pointer',
            }}>Cerrar</button>
          </div>
        </div>
      </Show>
      <Show when={perdida()}>
        <div style={{ padding: '0 18px 16px' }}>
          <div style={{
            display: 'flex', 'align-items': 'center', gap: '12px', padding: '10px 14px', background: 'var(--error-fondo)',
            'border-radius': '8px', color: 'var(--error-texto)', 'font-family': 'var(--sans)', 'font-size': '12.5px',
          }}>
            <span style={{ flex: '1' }}>Esta terminal ya no existe en el daemon (se reinició o se cerró). Lo que escribas aquí no llega: ciérrala y abre otra.</span>
          </div>
        </div>
      </Show>
      <Show when={fin() !== undefined && !p.sinFin}>
        <div style={{ padding: '0 18px 16px' }}>
          <div style={{
            display: 'flex', 'align-items': 'center', gap: '12px', padding: '10px 14px', background: 'var(--fondo-panel)',
            'border-radius': '8px', color: 'var(--texto-2)', 'font-family': 'var(--sans)', 'font-size': '12.5px',
          }}>
            <span style={{ flex: '1' }}>Sesión terminada · código {fin()}</span>
          </div>
        </div>
      </Show>
    </div>
  );
}
