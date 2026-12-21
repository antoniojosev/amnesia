// Modelo de la superficie Archivos, uno por tarjeta (módulo-nivel: al cambiar de
// tarjeta y volver se conservan pestañas, selección, carpetas abiertas y ediciones).
import { batch } from 'solid-js';
import { createStore, reconcile } from 'solid-js/store';
import { EditorState, Text } from '@codemirror/state';
import type { EditorView } from '@codemirror/view';
import { api, ErrorAPI, type Coincidencia, type EntradaArchivo, type RefSup } from './api';
import { claveTarjeta, type RefTarjeta } from './ui';
import { cargarLenguaje } from './editor/lenguajes';
import { crearEstado, textoDe } from './editor/estado';

export type EstadoPestana = 'cargando' | 'ok' | 'binario' | 'grande' | 'error';

export interface Pestana {
  ruta: string;
  estado: EstadoPestana;
  error?: string;
  lenguaje: string;
  crlf: boolean;
  sucio: boolean; // tiene ediciones sin guardar
  nuevo: boolean; // sin seguimiento en git
  lineas: number[]; // cambiadas respecto a HEAD
  version: number; // sube cuando el contenido se reemplaza desde el disco
  destacar?: { linea: number; q?: string; n: number };
}

export interface Fallo { codigo: number; mensaje: string }
export interface Aviso { texto: string; error: boolean }

interface Datos {
  /** carpeta: ruta absoluta de la raíz en su host ('' con un daemon viejo). */
  meta: { tipo: 'worktree' | 'repo'; soloLectura: boolean; rama: string; carpeta: string } | null;
  fallo: Fallo | null;
  arbol: Record<string, EntradaArchivo[]>;
  expandidas: Record<string, boolean>;
  seleccion: string | null; // archivo o carpeta marcada en el árbol
  pestanas: Pestana[];
  activa: string | null;
  creando: { dir: string; tipo: 'dir' | 'archivo'; error?: string } | null;
  buscar: { abierta: boolean; q: string; cargando: boolean; resultados: Coincidencia[]; error?: string };
  aviso: Aviso | null;
}

const mensaje = (e: unknown) => (e instanceof Error ? e.message : String(e));
const dirDe = (ruta: string) => (ruta.includes('/') ? ruta.slice(0, ruta.lastIndexOf('/')) : '');
const lineasDe = (c: string, crlf: boolean) => Text.of(c.split(crlf ? '\r\n' : '\n'));

function crear(ref: RefSup) {
  const { host, tablero, id } = ref;
  const [s, set] = createStore<Datos>({
    meta: null, fallo: null, arbol: {}, expandidas: {}, seleccion: null, pestanas: [], activa: null, creando: null,
    buscar: { abierta: false, q: '', cargando: false, resultados: [] }, aviso: null,
  });
  // No reactivo: estados de CodeMirror (con su undo), contenido en disco y el editor vivo.
  const estados = new Map<string, EditorState>();
  const bases = new Map<string, Text>();
  const ed = { vivo: null as null | { ruta: string; view: EditorView } };
  let tAviso: ReturnType<typeof setTimeout> | undefined;
  let tBuscar: ReturnType<typeof setTimeout> | undefined;
  let secBuscar = 0;

  const pestana = (ruta: string) => s.pestanas.find((p) => p.ruta === ruta);
  const setPestana = (ruta: string, cambios: Partial<Pestana>) => {
    const i = s.pestanas.findIndex((p) => p.ruta === ruta);
    if (i >= 0) set('pestanas', i, cambios);
  };
  const avisar = (texto: string, error = false, ms = 2500) => {
    clearTimeout(tAviso);
    set('aviso', { texto, error });
    if (!error) tAviso = setTimeout(() => set('aviso', null), ms);
  };

  async function cargarDir(dir: string): Promise<boolean> {
    try {
      const l = await api.archivos(ref, dir);
      batch(() => {
        set('arbol', dir, reconcile(l.entradas, { key: 'ruta' }));
        if (dir === '') set('fallo', null);
      });
      return true;
    } catch (e) {
      if (dir === '') set('fallo', { codigo: e instanceof ErrorAPI ? e.estado : 0, mensaje: mensaje(e) });
      else if (e instanceof ErrorAPI && e.estado === 404) set('arbol', dir, undefined as never);
      return false;
    }
  }

  /** Lista la raíz y actualiza los metadatos; devuelve si cambió el tipo de raíz. */
  async function cargarRaiz(): Promise<boolean> {
    try {
      const l = await api.archivos(ref, '');
      const cambio = !!s.meta && s.meta.tipo !== l.raiz_tipo;
      batch(() => {
        set('meta', { tipo: l.raiz_tipo, soloLectura: l.solo_lectura, rama: l.rama, carpeta: l.carpeta ?? '' });
        set('arbol', '', reconcile(l.entradas, { key: 'ruta' }));
        set('fallo', null);
      });
      return cambio;
    } catch (e) {
      set('fallo', { codigo: e instanceof ErrorAPI ? e.estado : 0, mensaje: mensaje(e) });
      return false;
    }
  }

  const dirsAbiertos = () => Object.keys(s.expandidas).filter((d) => s.expandidas[d]);

  async function revelar(ruta: string) {
    const partes = dirDe(ruta).split('/').filter(Boolean);
    for (let i = 1; i <= partes.length; i++) {
      const d = partes.slice(0, i).join('/');
      set('expandidas', d, true);
      if (!s.arbol[d]) await cargarDir(d);
    }
  }

  function nueva(ruta: string): Pestana {
    return { ruta, estado: 'cargando', lenguaje: 'texto', crlf: false, sucio: false, nuevo: false, lineas: [], version: 0 };
  }

  function estadoNuevo(ruta: string, p: Pestana, doc: Text): EditorState {
    return crearEstado({
      doc, crlf: p.crlf, lenguaje: p.lenguaje, soloLectura: s.meta?.soloLectura ?? true,
      alEditar: (st) => {
        const base = bases.get(ruta);
        setPestana(ruta, { sucio: !base || !st.doc.eq(base) });
      },
    });
  }

  /** Estado de CodeMirror de una pestaña abierta (se crea la primera vez). */
  function estadoDe(ruta: string): EditorState | undefined {
    let st = estados.get(ruta);
    const p = pestana(ruta);
    const base = bases.get(ruta);
    if (!st && p && base) { st = estadoNuevo(ruta, p, base); estados.set(ruta, st); }
    return st;
  }

  async function cargarArchivo(ruta: string) {
    try {
      const c = await api.archivo(ref, ruta);
      if (!pestana(ruta)) return; // se cerró mientras cargaba
      if (c.binario) { setPestana(ruta, { estado: 'binario', lenguaje: c.lenguaje }); return; }
      await cargarLenguaje(c.lenguaje);
      const crlf = c.contenido.includes('\r\n');
      bases.set(ruta, lineasDe(c.contenido, crlf));
      estados.delete(ruta);
      setPestana(ruta, {
        estado: 'ok', error: undefined, lenguaje: c.lenguaje, crlf, sucio: false, nuevo: c.nuevo,
        lineas: c.lineas_cambiadas ?? [], version: (pestana(ruta)?.version ?? 0) + 1,
      });
    } catch (e) {
      if (!pestana(ruta)) return;
      if (e instanceof ErrorAPI && e.estado === 413) setPestana(ruta, { estado: 'grande' });
      else setPestana(ruta, { estado: 'error', error: mensaje(e) });
    }
  }

  const acciones = {
    /** Lo que enseña: la tarjeta o el hilo. */
    ref,
    s, ed,
    estadoDe,
    guardarEstado(ruta: string, st: EditorState) { if (pestana(ruta)) estados.set(ruta, st); },

    async iniciar() {
      if (!s.meta) await cargarRaiz();
      else await acciones.refrescar();
    },

    /** Vuelve a pedir el árbol visible y los archivos abiertos sin tocar las ediciones sin guardar. */
    async refrescar() {
      const cambioRaiz = await cargarRaiz();
      if (s.fallo) return;
      await Promise.all(dirsAbiertos().map(cargarDir));
      if (cambioRaiz) estados.clear();
      await Promise.all(s.pestanas.filter((p) => p.estado !== 'cargando').map(async (p) => {
        try {
          const c = await api.archivo(ref, p.ruta);
          if (!pestana(p.ruta) || c.binario) return;
          const crlf = c.contenido.includes('\r\n');
          const doc = lineasDe(c.contenido, crlf);
          const igual = bases.get(p.ruta)?.eq(doc) ?? false;
          if (!pestana(p.ruta)?.sucio && (!igual || cambioRaiz || p.estado !== 'ok')) {
            await cargarLenguaje(c.lenguaje);
            bases.set(p.ruta, doc);
            estados.delete(p.ruta);
            setPestana(p.ruta, {
              estado: 'ok', error: undefined, lenguaje: c.lenguaje, crlf, nuevo: c.nuevo,
              lineas: c.lineas_cambiadas ?? [], version: p.version + 1,
            });
          } else if (!pestana(p.ruta)?.sucio) {
            setPestana(p.ruta, { nuevo: c.nuevo, lineas: c.lineas_cambiadas ?? [] });
          }
        } catch (e) {
          if (e instanceof ErrorAPI && e.estado === 404 && !pestana(p.ruta)?.sucio) {
            setPestana(p.ruta, { estado: 'error', error: 'el archivo ya no existe' });
          }
        }
      }));
    },

    async alternarDir(ruta: string) {
      const abierta = !s.expandidas[ruta];
      batch(() => { set('expandidas', ruta, abierta); set('seleccion', ruta); });
      if (abierta) await cargarDir(ruta);
    },

    seleccionar(ruta: string) { set('seleccion', ruta); },

    async abrir(ruta: string, linea?: number, q?: string) {
      if (!pestana(ruta)) set('pestanas', (ps) => [...ps, nueva(ruta)]);
      batch(() => { set('activa', ruta); set('seleccion', ruta); });
      void revelar(ruta);
      if (pestana(ruta)?.estado === 'cargando') await cargarArchivo(ruta);
      if (linea) setPestana(ruta, { destacar: { linea, q, n: Date.now() } });
    },

    limpiarDestacar(ruta: string) { setPestana(ruta, { destacar: undefined }); },

    /**
     * Abre una ruta tal como la imprimió una terminal: relativa a la raíz (con o sin `./`) o absoluta dentro de
     * ella. Si no está, lo dice en el aviso de Archivos en vez de abrir una pestaña rota.
     */
    async abrirDesdeTerminal(ruta: string, linea?: number) {
      let rel = ruta;
      if (rel.startsWith('/')) {
        if (!s.meta) await cargarRaiz();
        const c = s.meta?.carpeta.replace(/\/+$/, '') ?? '';
        if (!c || !(rel === c || rel.startsWith(c + '/'))) {
          avisar(`${ruta} está fuera de la carpeta de ${ref.hilo ? 'este hilo' : 'esta tarjeta'}`, true);
          return;
        }
        rel = rel.slice(c.length + 1);
      }
      while (rel.startsWith('./')) rel = rel.slice(2);
      if (!rel || rel.split('/').some((x) => x === '..')) {
        avisar(`no se puede abrir ${ruta} desde aquí: usa una ruta dentro de la carpeta`, true);
        return;
      }
      if (!pestana(rel)) {
        try {
          await api.archivo(ref, rel);
        } catch (e) {
          // Solo «no existe» corta: grande, binario o un fallo pasajero se ven en la pestaña, como al abrirlo a mano.
          if (e instanceof ErrorAPI && (e.estado === 404 || e.estado === 400)) {
            avisar(`no encontré ${rel} en la carpeta de ${ref.hilo ? 'este hilo' : 'esta tarjeta'}`, true);
            return;
          }
        }
      }
      await acciones.abrir(rel, linea);
    },

    activar(ruta: string) { batch(() => { set('activa', ruta); set('seleccion', ruta); }); },

    /** Cierra la pestaña; con ediciones sin guardar pide confirmación. */
    cerrar(ruta: string) {
      const p = pestana(ruta);
      if (!p) return;
      if (p.sucio && !window.confirm(`${ruta} tiene cambios sin guardar. ¿Cerrar sin guardar?`)) return;
      const i = s.pestanas.findIndex((x) => x.ruta === ruta);
      batch(() => {
        set('pestanas', (ps) => ps.filter((x) => x.ruta !== ruta));
        if (s.activa === ruta) set('activa', s.pestanas[Math.min(i, s.pestanas.length - 1)]?.ruta ?? null);
      });
      estados.delete(ruta);
      bases.delete(ruta);
    },

    async guardar() {
      const ruta = s.activa;
      const p = ruta ? pestana(ruta) : undefined;
      if (!ruta || !p || p.estado !== 'ok') return;
      if (s.meta?.soloLectura) { avisar('solo lectura', true); return; }
      const st = ed.vivo?.ruta === ruta ? ed.vivo.view.state : estados.get(ruta);
      if (!st) return;
      const doc = st.doc;
      try {
        await api.guardarArchivo(ref, ruta, textoDe(st));
        bases.set(ruta, doc);
        const actual = ed.vivo?.ruta === ruta ? ed.vivo.view.state.doc : (estados.get(ruta)?.doc ?? doc);
        setPestana(ruta, { sucio: !actual.eq(doc) });
        avisar('guardado');
        void api.archivo(ref, ruta).then((c) => {
          if (pestana(ruta)) setPestana(ruta, { nuevo: c.nuevo, lineas: c.lineas_cambiadas ?? [] });
        }).catch(() => undefined);
        void Promise.all(['', ...dirsAbiertos()].map(cargarDir));
      } catch (e) {
        avisar(`no se guardó: ${mensaje(e)}`, true);
      }
    },

    // ---- crear archivo / carpeta ----
    dirObjetivo(): string {
      const sel = s.seleccion;
      if (sel === null) return '';
      const entrada = Object.values(s.arbol).flat().find((e) => e?.ruta === sel);
      return entrada?.dir ? sel : dirDe(sel);
    },

    async iniciarCrear(tipo: 'dir' | 'archivo') {
      if (!s.meta || s.meta.soloLectura) return;
      const dir = acciones.dirObjetivo();
      batch(() => { set('buscar', 'abierta', false); set('creando', { dir, tipo }); });
      if (dir) { set('expandidas', dir, true); if (!s.arbol[dir]) await cargarDir(dir); }
    },

    cancelarCrear() { set('creando', null); },

    async crear(nombre: string) {
      const c = s.creando;
      const n = nombre.trim();
      if (!c) return;
      if (!n) { set('creando', null); return; }
      if (n.startsWith('/') || n.split('/').some((x) => x === '..' || x === '.git')) {
        set('creando', 'error', 'nombre no válido');
        return;
      }
      const ruta = c.dir ? `${c.dir}/${n}` : n;
      try {
        await api.crearArchivo(ref, ruta, c.tipo);
      } catch (e) {
        set('creando', 'error', e instanceof ErrorAPI && e.estado === 409 ? 'ya existe' : mensaje(e));
        return;
      }
      set('creando', null);
      await Promise.all(['', ...dirsAbiertos(), dirDe(ruta)].map(cargarDir));
      if (c.tipo === 'archivo') await acciones.abrir(ruta);
      else { set('expandidas', ruta, true); await cargarDir(ruta); }
    },

    // ---- búsqueda ----
    alternarBuscar() {
      batch(() => { set('buscar', 'abierta', !s.buscar.abierta); set('creando', null); });
    },
    abrirBuscar() { batch(() => { set('buscar', 'abierta', true); set('creando', null); }); },
    cerrarBuscar() { set('buscar', 'abierta', false); },

    buscar(q: string) {
      set('buscar', { q, error: undefined });
      clearTimeout(tBuscar);
      const seq = ++secBuscar;
      if (!q.trim()) { set('buscar', { resultados: [], cargando: false }); return; }
      set('buscar', 'cargando', true);
      tBuscar = setTimeout(async () => {
        try {
          const r = await api.buscarArchivos(ref, q.trim());
          if (seq === secBuscar) set('buscar', { resultados: r.resultados ?? [], cargando: false });
        } catch (e) {
          if (seq === secBuscar) set('buscar', { resultados: [], cargando: false, error: mensaje(e) });
        }
      }, 250);
    },
  };
  return acciones;
}

export type Modelo = ReturnType<typeof crear>;

const modelos = new Map<string, Modelo>();

/** Modelo de la tarjeta (se crea la primera vez y se conserva). */
export function modeloDe(ref: RefSup): Modelo {
  const k = (ref.hilo ? 'hilo:' : '') + claveTarjeta(ref);
  let m = modelos.get(k);
  if (!m) { m = crear(ref); modelos.set(k, m); }
  return m;
}

