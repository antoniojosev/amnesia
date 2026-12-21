// Superficie Git (inventario §3.9): como el control de código de VS Code —
// cambios preparados, cambios, sin seguimiento, stashes, historial y diff por archivo,
// con sus acciones (stage, unstage, descartar, commit/enmendar/deshacer, stash, pull/push/fetch).
// Habla con el daemon (git sobre el worktree de la tarjeta o, sin worktree, sobre el
// repo donde vive su rama; ahí es solo lectura). PR llega después.
import { createEffect, createMemo, createResource, createSignal, on, onCleanup, onMount } from 'solid-js';
import { irGit } from '../../lib/irgit';
import { api, ErrorAPI, type AccionGit, type PreguntaGit, type RefSup } from '../../lib/api';
import { abierta } from '../../lib/abierta';
import { estado, claveTarjeta } from '../../lib/ui';
import { PANEL } from './comun';
import Lista, { type Seleccion } from './git/Lista';
import PanelDiff from './git/PanelDiff';
import { alternarVisto, anotacionesDe, esVisto, estaResuelta, recorrido } from '../../lib/anotaciones';
import { modeloDe } from '../../lib/archivos';

const mensajeError = (e: unknown) => {
  if (e instanceof ErrorAPI && (e.estado === 404 || e.estado === 422)) return 'esta tarjeta no tiene repo ni rama en este host';
  return e instanceof Error ? e.message : String(e);
};

const NOMBRE: Record<AccionGit['accion'], string> = {
  preparar: 'preparando', despreparar: 'quitando del stage', descartar: 'descartando', commit: 'commit', 'deshacer-commit': 'deshaciendo',
  stash: 'stash', 'stash-aplicar': 'aplicando stash', 'stash-pop': 'pop', 'stash-borrar': 'borrando stash', push: 'push', pull: 'pull', fetch: 'fetch',
};
// Las que hablan con el remoto: su salida se muestra aunque salgan bien.
const REMOTAS = new Set<AccionGit['accion']>(['push', 'pull', 'fetch']);

/** Sin sujeto, la tarjeta activa; con él, lo que diga (la carpeta de trabajo de un hilo, sin anotaciones). */
export default function Git(p: { sujeto?: RefSup } = {}) {
  const { ui } = estado;
  const r = () => (p.sujeto ? undefined : abierta.resumen());
  const cur = (): RefSup | null => p.sujeto ?? ui.cur;
  // Clave de lo que se ve (la de un hilo no choca con la de una tarjeta).
  const claveSup = () => { const c = cur(); return c ? (c.hilo ? 'hilo:' : '') + claveTarjeta(c) : ''; };
  const [tick, setTick] = createSignal(0);
  const [sel, setSel] = createSignal<{ tarjeta: string; s: Seleccion } | null>(null);
  const [ocupado, setOcupado] = createSignal('');
  const [aviso, setAviso] = createSignal<{ tarjeta: string; error: boolean; texto: string } | null>(null);
  // Lo que git/ssh preguntan durante push/pull/fetch; se consulta mientras la acción corre.
  const [pregunta, setPregunta] = createSignal<PreguntaGit | null>(null);
  const respondidas = new Set<string>(); // un sondeo en vuelo no debe reabrir la que ya se contestó
  // Mensaje de commit por tarjeta, para no perderlo al ir y volver.
  const [mensajes, setMensajes] = createSignal<Record<string, string>>({});

  // Se vuelve a pedir al cambiar el resumen de la tarjeta (`actualizada` o diff), al volver a la ventana y tras cada acción.
  const clave = createMemo(() => {
    const c = cur();
    if (!c) return undefined;
    const d = r()?.diff;
    return { ...c, v: `${r()?.actualizada ?? ''}|${d?.anadidas ?? ''}|${d?.quitadas ?? ''}|${d?.archivos ?? ''}|${tick()}` };
  }, undefined, { equals: (a, b) => a?.v === b?.v && a?.id === b?.id && a?.tablero === b?.tablero && a?.host === b?.host });
  const [e] = createResource(clave, (k) => api.git(k));

  onMount(() => {
    const enfoque = () => setTick((n) => n + 1);
    window.addEventListener('focus', enfoque);
    onCleanup(() => window.removeEventListener('focus', enfoque));
  });
  // Cambiar de tarjeta suelta la selección.
  createEffect(on(() => claveSup(), () => setSel(null), { defer: true }));

  const datos = () => (e.error ? undefined : e.latest); // `latest` relanza el error del recurso
  const seleccion = createMemo<Seleccion | null>(() => {
    const s = sel(), c = cur(), x = datos();
    if (!s || !c || s.tarjeta !== claveSup() || !x) return null;
    if (s.s.commit) return s.s.externo || x.commits.some((k) => k.hash === s.s.commit) ? s.s : null;
    const existe = s.s.sinSeguimiento ? x.sin_seguimiento.includes(s.s.ruta)
      : (s.s.preparado ? x.preparados : x.cambios).some((k) => k.ruta === s.s.ruta);
    return existe ? s.s : null;
  });
  const claveDiff = createMemo(() => {
    const s = seleccion(), c = clave();
    return s && c ? { ...c, ruta: s.ruta, preparado: s.preparado, commit: s.commit ?? '' } : undefined;
  }, undefined, {
    equals: (a, b) => a?.v === b?.v && a?.id === b?.id && a?.ruta === b?.ruta && a?.preparado === b?.preparado && a?.commit === b?.commit,
  });
  const [d] = createResource(claveDiff, (k) => api.diffGit(k, k.ruta, k.commit, k.preparado));

  const claveCur = () => claveSup();
  const hacer = async (a: AccionGit, confirmar?: string): Promise<boolean> => {
    const c = cur();
    if (!c || ocupado()) return false;
    if (confirmar && !window.confirm(confirmar)) return false;
    const tarjeta = claveSup();
    setOcupado(NOMBRE[a.accion]);
    setAviso(null);
    let sondeo: ReturnType<typeof setInterval> | undefined;
    if (REMOTAS.has(a.accion)) {
      sondeo = setInterval(() => {
        api.preguntaGit(c).then((r) => {
          const n = r.pregunta && !respondidas.has(r.pregunta.id) ? r.pregunta : null;
          // La misma pregunta no se reemplaza: el formulario conserva lo que ya se escribió.
          setPregunta((prev) => (prev?.id === n?.id ? prev : n));
        }, () => {});
      }, 600);
    }
    try {
      const res = await api.accionGit(c, a);
      if (REMOTAS.has(a.accion)) setAviso({ tarjeta, error: false, texto: res.salida || `${a.accion}: listo` });
      return true;
    } catch (err) {
      setAviso({ tarjeta, error: true, texto: mensajeError(err) });
      return false;
    } finally {
      clearInterval(sondeo);
      setPregunta(null);
      setOcupado('');
      setTick((n) => n + 1);
    }
  };
  const responder = async (respuesta: string, cancelar: boolean) => {
    const c = cur(), q = pregunta();
    if (!c || !q) return;
    respondidas.add(q.id);
    setPregunta(null);
    try {
      await api.responderGit(c, { id: q.id, respuesta, cancelar });
    } catch { /* la pregunta ya se cerró: el resultado de la acción lo dirá */ }
  };
  const cargarCommit = (hash: string) => {
    const c = cur()!;
    return api.commitGit(c, hash);
  };
  // Pedido de la pestaña PR: abrir un commit (o un archivo en el commit más reciente del PR que lo toque).
  createEffect(on(() => [irGit.pedido(), datos()] as const, async ([pd, x]) => {
    const c = cur();
    if (!pd || !c || !x || pd.tarjeta !== claveSup()) return;
    irGit.listo();
    const local = (oid: string) => x.commits.find((k) => k.hash.startsWith(oid) || oid.startsWith(k.hash))?.hash;
    for (const oid of pd.commits) {
      let det;
      try { det = await cargarCommit(local(oid) ?? oid); } catch { continue; }
      const a = pd.ruta ? det.archivos.find((f) => f.ruta === pd.ruta) : det.archivos[0];
      if (!a) continue;
      setSel({ tarjeta: claveSup(), s: { ruta: a.ruta, sinSeguimiento: false, preparado: false, commit: det.hash, cambio: a, externo: !local(oid) } });
      return;
    }
    setAviso({ tarjeta: claveSup(), error: true, texto: pd.ruta
      ? `No encontré ${pd.ruta} en los commits del PR que hay en este equipo (¿falta «Traer»?).`
      : 'Ese commit no está en este equipo (¿falta «Traer»?).' });
  }));
  const avisoActual = () => {
    const a = aviso();
    return a && a.tarjeta === claveCur() ? a : undefined;
  };
  const cambioSel = () => {
    const s = seleccion();
    if (!s) return undefined;
    if (s.commit) return s.cambio;
    return (s.preparado ? datos()?.preparados : datos()?.cambios)?.find((c) => c.ruta === s.ruta);
  };

  // ---- Anotaciones y recorrido (P6 · Q-29) ----
  const anots = createMemo(() => anotacionesDe(abierta.detalle()));
  /** La selección de un archivo de la lista de cambios por su ruta (si sigue en ella). */
  const selDe = (ruta: string): Seleccion | null => {
    const x = datos();
    if (!x) return null;
    if (x.cambios.some((c) => c.ruta === ruta)) return { ruta, preparado: false, sinSeguimiento: false };
    if (x.preparados.some((c) => c.ruta === ruta)) return { ruta, preparado: true, sinSeguimiento: false };
    if (x.sin_seguimiento.includes(ruta)) return { ruta, preparado: false, sinSeguimiento: true };
    return null;
  };
  const archivosCambiados = createMemo(() => {
    const x = datos();
    if (!x) return [];
    return [...new Set([...x.cambios.map((c) => c.ruta), ...x.preparados.map((c) => c.ruta), ...x.sin_seguimiento])];
  });
  const paradas = createMemo(() => {
    const enLista = new Set(archivosCambiados());
    return recorrido(anots().filter((a) => enLista.has(a.archivo)), archivosCambiados());
  });
  const [activa, setActiva] = createSignal<string | null>(null);
  createEffect(on(() => seleccion()?.ruta, () => { if (!anots().some((a) => a.id === activa() && a.archivo === seleccion()?.ruta)) setActiva(null); }, { defer: true }));
  const kActual = () => {
    const ps = paradas(), ruta = seleccion()?.ruta, id = activa();
    const i = ps.findIndex((x) => (id ? x.anotacion?.id === id : x.archivo === ruta));
    return i;
  };
  const irA = (i: number) => {
    const ps = paradas();
    if (!ps.length || !cur()) return;
    const x = ps[(i + ps.length) % ps.length];
    const s = selDe(x.archivo);
    if (s) setSel({ tarjeta: claveSup(), s });
    setActiva(x.anotacion?.id ?? null);
  };
  const anterior = () => irA(kActual() < 0 ? paradas().length - 1 : kActual() - 1);
  const siguiente = () => irA(kActual() + 1);
  const marcarVisto = () => {
    const ruta = seleccion()?.ruta;
    const c = cur();
    if (!ruta || !c) return;
    const ya = esVisto(c, ruta);
    alternarVisto(c, ruta, !ya);
    // «v» marca visto y pasa al siguiente archivo del recorrido.
    if (!ya) {
      const ps = paradas();
      const sig = ps.findIndex((x, i) => i > kActual() && x.archivo !== ruta);
      if (sig >= 0) irA(sig);
    }
  };
  onMount(() => {
    const tecla = (ev: KeyboardEvent) => {
      const t = ev.target as HTMLElement | null;
      if (t?.closest?.('input, textarea, [contenteditable="true"], .xterm, [role="dialog"]:not([data-popover-anotacion])')) return;
      if (ev.altKey && (ev.key === 'ArrowUp' || ev.key === 'ArrowDown')) { ev.preventDefault(); if (ev.key === 'ArrowUp') anterior(); else siguiente(); }
      else if (!ev.altKey && !ev.metaKey && !ev.ctrlKey && ev.key === 'v' && seleccion()) { ev.preventDefault(); marcarVisto(); }
    };
    window.addEventListener('keydown', tecla);
    onCleanup(() => window.removeEventListener('keydown', tecla));
  });
  const insignia = (ruta: string) => {
    const c = cur();
    if (!c) return undefined;
    const xs = anots().filter((a) => a.archivo === ruta);
    const visto = esVisto(c, ruta);
    if (!xs.length && !visto) return undefined;
    return { n: xs.length, decision: xs.some((a) => a.tipo === 'decision' && !estaResuelta(c, a)), visto };
  };
  const abrirArchivo = () => {
    const ruta = seleccion()?.ruta, c = cur();
    if (!ruta || !c) return;
    void modeloDe(c).abrir(ruta);
    estado.setUi('superficie', 'files');
  };

  return (
    <div style={{ ...PANEL, display: 'flex' }}>
      <Lista e={datos()} error={e.error ? mensajeError(e.error) : undefined} seleccion={seleccion()}
        onElegir={(s) => cur() && setSel({ tarjeta: claveSup(), s })}
        hacer={hacer} ocupado={ocupado()} aviso={avisoActual()} cerrarAviso={() => setAviso(null)}
        mensaje={mensajes()[claveCur()] ?? ''} setMensaje={(m) => setMensajes({ ...mensajes(), [claveCur()]: m })}
        cargarCommit={cargarCommit} pregunta={pregunta()} responder={responder} insignia={insignia} />
      <PanelDiff ruta={seleccion()?.ruta ?? null} sinSeguimiento={seleccion()?.sinSeguimiento ?? false}
        commit={seleccion()?.commit} cambio={cambioSel()}
        diff={d.error ? undefined : d.latest?.ruta === seleccion()?.ruta ? d.latest : undefined} cargando={d.loading}
        error={d.error ? mensajeError(d.error) : undefined}
        anot={ui.cur && !p.sujeto && !seleccion()?.commit ? {
          ref: ui.cur, anotaciones: anots().filter((a) => a.archivo === seleccion()?.ruta), activa: activa(), onActivar: setActiva,
          k: kActual() + 1, n: paradas().length, anterior, siguiente,
          visto: !!seleccion() && esVisto(ui.cur, seleccion()!.ruta), marcarVisto, abrirArchivo,
        } : undefined} />
    </div>
  );
}
