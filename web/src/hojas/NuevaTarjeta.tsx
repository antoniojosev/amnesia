// Hoja Nueva tarjeta (P7 · H28/R14): la misma anatomía que Nuevo hilo (Hoja + Campo, SelectorRepo, Chip,
// verbo «Crear tarjeta»). Las sugerencias a la vista: la rama sugerida bajo el campo Rama (con su estado y
// «editar») y el tipo sugerido marcado en sus chips. La rama se calcula con la plantilla mientras escribes y a los 400 ms se comprueba:
// libre · ya existe (de otra tarjeta) · abierta en otro worktree. Nunca se reutiliza en silencio. Rama y
// worktree se crean al primer «Trabajar», salvo «Abrir claude al crear». «Pegar y separar»: pegar un
// texto con varias líneas en la spec lo reparte en título, «Qué» y casillas, con «Deshacer».
import { For, Match, Show, Switch, createEffect, createMemo, createResource, createSignal, onCleanup, untrack } from 'solid-js';
import { api, TIPOS_RAMA } from '../lib/api';
import type { SugerenciaRama, TipoRama } from '../lib/api';
import { datos } from '../lib/datos';
import { estado, claveTarjeta } from '../lib/ui';
import { textoError } from '../vistas/partes/acciones';
import { ROL, rolDe, textoAvisoRepo } from '../lib/tipos';
import Hoja, { Campo } from '../componentes/base/Hoja';
import { Boton, Chip } from '../componentes/base';
import SelectorRepo from './SelectorRepo';
import { ConmutadorNuevo } from './NuevoHilo';
import { comprobarRama, ramaSiguiente, type EstadoRama } from '../lib/ramas';
import { separarPegado } from '../lib/spec';
import { yo } from '../lib/yo';
import { pegadoDeImagenes } from '../lib/adjuntos';
import AdjuntosPegados from '../componentes/AdjuntosPegados';

const CLAVE_ABRIR = 'amnesia.abrirClaudeAlCrear';
const leerAbrir = () => { try { return localStorage.getItem(CLAVE_ABRIR) !== '0'; } catch { return true; } };
const guardarAbrir = (v: boolean) => { try { localStorage.setItem(CLAVE_ABRIR, v ? '1' : '0'); } catch { /* sin almacenamiento */ } };

export default function NuevaTarjeta() {
  const { ui, setUi } = estado;
  // Igual si no cambió lo que la hoja usa: cada foto trae objetos nuevos y relanzaría la sugerencia de rama.
  const ws = createMemo(() => datos.workspaces().find((w) => w.clave === ui.ws) ?? datos.workspaces()[0], undefined, {
    equals: (a, b) => !!a && !!b && a.clave === b.clave && a.host === b.host && a.tablero === b.tablero && a.repos.join() === b.repos.join(),
  });
  const [def] = createResource(() => (ws() ? { h: ws()!.host, t: ws()!.tablero } : undefined), (k) => api.tablero(k.h, k.t));
  const columnas = () => (def()?.columnas ?? []).filter((c) => ![ROL.hecho, 'qa', 'prod'].includes(rolDe(c) || c.id) && !['hecho', 'qa', 'prod'].includes(c.id));
  // Sin nombres vacíos (tableros creados por un daemon sin persona); si no queda nadie, tú.
  const personas = () => {
    const l = (def()?.personas ?? []).filter((p) => p.trim());
    return l.length ? l : yo() ? [yo()] : [];
  };

  const [titulo, setTitulo] = createSignal('');
  const [repo, setRepo] = createSignal<string | null>(ui.nuevaTarjeta?.repo ?? null);
  const [colSel, setColSel] = createSignal<string | null>(ui.nuevaTarjeta?.col ?? null);
  const [resp, setResp] = createSignal<string | null>(null);
  const [que, setQue] = createSignal('');
  const imagenes = pegadoDeImagenes({ host: () => ws()?.host, ws: () => ws()?.nombre, valor: que, poner: setQue });
  const [rama, setRama] = createSignal('');
  const [base, setBase] = createSignal('');
  const [tipo, setTipo] = createSignal<TipoRama>('feature');
  const [tipoTocado, setTipoTocado] = createSignal(false);
  const [sug, setSug] = createSignal<SugerenciaRama | null>(null);
  const [editarRama, setEditarRama] = createSignal(false);
  const [abrirClaude, setAbrirClaude] = createSignal(leerAbrir());
  const [err, setErr] = createSignal('');
  const [tituloTocado, setTituloTocado] = createSignal(false);
  const [reutilizar, setReutilizar] = createSignal('');
  const [estadoRama, setEstadoRama] = createSignal<EstadoRama>({ tipo: 'libre' });
  const [casillas, setCasillas] = createSignal<string[]>([]);
  const [separado, setSeparado] = createSignal<{ crudo: string; tituloPuesto: boolean } | null>(null);
  const [ocupado, setOcupado] = createSignal(false);
  let queEl!: HTMLTextAreaElement;

  // Un repo recién añadido desde el combobox queda seleccionado.
  createEffect(() => {
    const n = ui.repoNuevo;
    if (n && n.ws === ws()?.clave) { setRepo(n.repo); setUi('repoNuevo', null); }
  });
  // Repos del workspace con el nº de tarjetas; los "recientes" son los de las tarjetas tocadas hace poco.
  const tarjetasWs = createMemo(() => (ws() ? datos.porWs(ws()!.clave) : []));
  const recientes = createMemo(() => {
    const out: string[] = [];
    for (const t of [...tarjetasWs()].sort((a, b) => b.actualizada.localeCompare(a.actualizada))) {
      if (t.repo && ws()!.repos.includes(t.repo) && !out.includes(t.repo)) out.push(t.repo);
      if (out.length >= 3) break;
    }
    return out;
  });
  const metaRepo = (r: string) => { const n = tarjetasWs().filter((t) => t.repo === r).length; return n ? `${n} tarjeta${n === 1 ? '' : 's'}` : ''; };

  const col = () => colSel() ?? (columnas().find((c) => c.id === 'por-hacer') ?? columnas()[0])?.id ?? '';
  const persona = () => resp() ?? personas()[0] ?? '';
  const cerrar = () => setUi('nuevaTarjeta', null);

  const spec = () => {
    const q = que().trim(), cs = casillas().map((c) => c.trim()).filter(Boolean);
    if (!cs.length) return q || undefined;
    return `${q}\n\nHecho cuando\n${cs.map((c) => `- [ ] ${c}`).join('\n')}`;
  };

  // Id que tendrá la tarjeta: prefijo + (mayor correlativo del tablero + 1), como lo asigna el hub.
  // Memo: la foto llega cada pocos segundos y un id igual no debe relanzar la sugerencia (que espera 700 ms).
  const idSiguiente = createMemo(() => {
    const w = ws();
    if (!w) return undefined;
    let max = 0;
    for (const t of datos.tarjetas()) {
      if (t.host !== w.host || t.tablero !== w.tablero) continue;
      const m = /-(\d+)$/.exec(t.id);
      if (m) max = Math.max(max, parseInt(m[1], 10));
    }
    return `${w.clave}-${String(max + 1).padStart(3, '0')}`;
  });
  const claveSug = () => `${titulo().trim()}\0${que().trim()}`;
  const [sugPara, setSugPara] = createSignal('');
  // Sugerencia de tipo y rama: tras 700 ms sin cambios en título/spec (150 ms si el usuario ya fijó el tipo).
  createEffect(() => {
    const w = ws();
    const t = titulo().trim();
    const s = que().trim();
    if (!t) { setSug(null); return; }
    if (!w) return;
    const forzado = tipoTocado() ? tipo() : undefined;
    const r = repo() ?? undefined;
    const id = idSiguiente();
    const clave = claveSug();
    let vigente = true;
    const timer = setTimeout(async () => {
      try {
        const x = await api.sugerirRama(w.host, w.tablero, { titulo: t, spec: s || undefined, repo: r, tipo: forzado, id });
        if (!vigente) return;
        setSug(x); setSugPara(clave);
        if (!untrack(tipoTocado)) setTipo(x.tipo);
      } catch { /* la sugerencia es opcional */ }
    }, forzado ? 150 : 700);
    onCleanup(() => { vigente = false; clearTimeout(timer); });
  });
  const elegirTipo = (t: TipoRama) => { setTipoTocado(true); setTipo(t); };
  const ramaVista = () => rama().trim() || sug()?.rama || '';
  // Comprobación a los 400 ms de quietud (D-13): contra las ramas de las tarjetas del tablero.
  // Solo lo que importa para comprobar (rama, repo, sesión viva): la foto nueva con lo mismo no reinicia la espera.
  const conRama = createMemo(() => tarjetasWs().filter((t) => t.rama), undefined, {
    equals: (a, b) => a.length === b.length && a.every((t, i) => t.id === b[i].id && t.rama === b[i].rama && t.repo === b[i].repo && t.sesion?.estado === b[i].sesion?.estado),
  });
  createEffect(() => {
    const r = ramaVista(), rp = repo(), ts = conRama();
    const timer = setTimeout(() => setEstadoRama(comprobarRama(r, rp, ts)), 400);
    onCleanup(() => clearTimeout(timer));
  });
  // Cambiar de rama invalida la decisión de reutilizar la anterior.
  createEffect(() => { if (reutilizar() && reutilizar() !== ramaVista()) setReutilizar(''); });
  const usarSiguiente = () => setRama(ramaSiguiente(ramaVista(), repo(), conRama()));
  const bloqueoRama = () => {
    const e = estadoRama();
    if (!repo()) return '';
    if (e.tipo === 'worktree') return `La rama está abierta en el worktree de ${e.de.id}: usa otra.`;
    if (e.tipo === 'existe' && reutilizar() !== ramaVista()) return `La rama ya es de ${e.de.id}: usa «-2» o reutilízala a propósito.`;
    return '';
  };
  const errTitulo = () => (tituloTocado() && !titulo().trim() ? 'Falta el título.' : '');
  function pegar(e: ClipboardEvent) {
    if (imagenes.alPegar(e)) return; // una imagen: se sube, se referencia y se transcribe
    const texto = e.clipboardData?.getData('text/plain') ?? '';
    const r = separarPegado(texto);
    if (!r || (!r.casillas.length && !r.titulo)) return;
    e.preventDefault();
    const ponerTitulo = !!r.titulo && !titulo().trim();
    if (ponerTitulo) setTitulo(r.titulo!);
    setQue(ponerTitulo || !r.titulo ? r.que : `${r.titulo}\n\n${r.que}`.trim());
    setCasillas(r.casillas);
    setSeparado({ crudo: texto, tituloPuesto: ponerTitulo });
  }
  function deshacerSeparado() {
    const s = separado();
    if (!s) return;
    if (s.tituloPuesto) setTitulo('');
    setQue(s.crudo); setCasillas([]); setSeparado(null);
  }
  // El slug sugerido solo vale si corresponde al título y spec actuales.
  const slugVigente = () => (sug() && sugPara() === claveSug() ? sug()!.slug : undefined);
  const cambiarAbrir = (v: boolean) => { setAbrirClaude(v); guardarAbrir(v); setErr(''); };

  const crear = async () => {
    const w = ws();
    if (!w || ocupado()) return;
    setTituloTocado(true);
    if (!titulo().trim()) return;
    if (bloqueoRama()) return;
    const abrir = abrirClaude() && !!repo(); // sin repo no hay dónde abrir claude: se crea la tarjeta y ya
    setErr(''); setOcupado(true);
    try {
      const t = await api.crearTarjeta(w.host, w.tablero, { titulo: titulo().trim(), estado: col(), responsable: persona() || undefined, spec: spec() });
      // La rama que viste es la que se crea al primer «Trabajar» (lib/ramas · cuerpoTrabajar).
      const ramaFinal = ramaVista();
      if (repo()) await api.campo(w.host, w.tablero, t.id, 'repos', [{ repo: repo(), ...(ramaFinal ? { rama: ramaFinal } : {}), ...(base().trim() ? { base: base().trim() } : {}), prs: {} }]);
      const e = estadoRama();
      if (repo() && e.tipo === 'existe' && reutilizar() === ramaFinal) {
        await api.accion(w.host, w.tablero, t.id, 'nota', { texto: `rama compartida con ${e.de.id} (${ramaFinal}), reutilizada a propósito` }).catch(() => {});
      }
      if (abrir) {
        // La tarjeta ya existe: si trabajar falla se abre igual y la Terminal muestra el error.
        const ref = { host: w.host, tablero: w.tablero, id: t.id };
        try {
          const r = await api.trabajar(w.host, w.tablero, t.id, {
            repo: repo()!, tipo: tipo(), slug: slugVigente(), rama: ramaFinal || undefined, base: base().trim() || undefined,
          });
          estado.setUi('termActiva', claveTarjeta(ref), r.terminal); // aterriza en la pestaña del agente
        } catch (e) { estado.setUi('avisoTerminal', textoError(e)); }
        estado.abrirTarjeta(ref, w.clave);
        estado.setUi('superficie', 'terminal');
      }
      cerrar();
    } catch (e) { setErr(textoError(e)); } finally { setOcupado(false); }
  };

  const efecto = () => {
    if (err()) return <span class="h-error">{err()}</span>;
    const c = columnas().find((x) => x.id === col())?.nombre ?? col();
    if (!repo()) return `Crea la tarjeta en ${c}. Sin repo no hay rama ni worktree: es solo registro.`;
    return abrirClaude()
      ? `Crea la tarjeta en ${c}, la rama ${ramaVista() || '(de la plantilla)'} y su worktree en ${repo()}, y abre claude.`
      : `Crea la tarjeta en ${c}. La rama y el worktree se crean al primer «Trabajar».`;
  };
  const abrirOtra = (de: { host: string; tablero: string; id: string; ws: string }) => { cerrar(); estado.abrirTarjeta({ host: de.host, tablero: de.tablero, id: de.id }, de.ws); };
  // La sugerencia (de la IA o de la heurística) se ve marcada en el tipo mientras no lo toques.
  const tipoSugerido = () => (sug() && !tipoTocado() ? sug()!.tipo : undefined);
  const textoEstadoRama = () => {
    const e = estadoRama().tipo;
    if (e === 'libre') return '✓ libre';
    if (e === 'existe') return reutilizar() === ramaVista() ? 'reutilizada a propósito' : 'ya existe';
    return 'en otro worktree';
  };

  return (
    <Hoja data-hoja="nueva-tarjeta" ancho="ancha" titulo="Nuevo" junto={<ConmutadorNuevo tipo="tarjeta" repo={repo()} />} sub={ws() ? `${ws()!.nombre} · será ${idSiguiente() ?? ''}` : undefined}
      onCerrar={cerrar} efecto={efecto()}
      extra={
        <label class="h-casilla">
          <input type="checkbox" data-abrir-claude checked={abrirClaude()} onChange={(e) => cambiarAbrir(e.currentTarget.checked)} />
          Abrir claude al crear
        </label>
      }
      primaria={{ texto: 'Crear tarjeta', onClick: () => void crear(), cargando: ocupado() && 'Creando', deshabilitada: !!bloqueoRama() || imagenes.ocupado(), atajo: '⌘↵' }}>
      <Campo etiqueta="Título" for="nt-titulo" error={errTitulo()}>
        <input id="nt-titulo" class="b-entrada" data-nt-titulo value={titulo()}
          onInput={(e) => { setTitulo(e.currentTarget.value); setTituloTocado(true); }} placeholder="Qué se va a hacer, en una línea" />
      </Campo>

      <Campo etiqueta="Repo" for="nt-repo" ayuda={repo() ? metaRepo(repo()!) || 'sin tarjetas aún' : 'sin repo: la tarjeta es solo registro'}>
        <SelectorRepo id="nt-repo" repos={ws()?.repos ?? []} valor={repo()} onElegir={setRepo} nombreWs={ws()?.nombre} recientes={recientes()} meta={metaRepo}
          aviso={(r) => { const a = ws()?.avisos[r]; return a ? textoAvisoRepo(a) : undefined; }} sinRepo
          onAnadir={() => setUi('anadirRepo', { papel: 'trabajo', desdeTarjeta: true })} />
      </Campo>

      <Show when={repo()}>
        <Campo etiqueta={editarRama() ? `Rama · en ${repo()}` : `Rama · ${rama().trim() ? 'a mano' : 'sugerida'}`} for="nt-rama" data-campo="rama">
          <div data-nt-rama class="h-rama">
            <div class="h-rama__fila">
              <span class="h-rama__nombre" classList={{ 'h-rama__nombre--vacia': !ramaVista() }}>{ramaVista() || 'se calcula al escribir el título'}</span>
              <Show when={ramaVista()}>
                <span data-estado-rama={estadoRama().tipo} class={`h-rama__estado h-rama__estado--${estadoRama().tipo}`} title="comprobada contra las tarjetas del tablero">{textoEstadoRama()}</span>
              </Show>
            </div>
            <span class="h-sugerencia">
              {rama().trim() ? 'escrita a mano' : sug()?.origen === 'ia' ? 'sugerida por la IA' : 'de la plantilla de ramas'}
              {' · base '}{base().trim() || 'main o master'}
              {' · '}<Boton variante="enlace" data-editar-rama aria-expanded={editarRama() ? 'true' : 'false'} onClick={() => setEditarRama(!editarRama())}>{editarRama() ? 'listo' : 'editar'}</Boton>
            </span>
            <Show when={editarRama()}>
              <div class="h-rejilla2">
                <Campo etiqueta="Nombre de rama" for="nt-rama">
                  <input id="nt-rama" class="b-entrada b-entrada--mono" data-nt-rama-manual value={rama()} onInput={(e) => setRama(e.currentTarget.value)}
                    placeholder={sug()?.rama || 'automática (plantilla)'} />
                </Campo>
                <Campo etiqueta="Base" for="nt-base">
                  <input id="nt-base" class="b-entrada b-entrada--mono" value={base()} onInput={(e) => setBase(e.currentTarget.value)} placeholder="main o master (automático)" />
                </Campo>
              </div>
            </Show>
            <Switch>
              <Match when={estadoRama().tipo === 'existe' && estadoRama() as Extract<EstadoRama, { tipo: 'existe' }>}>{(e) => (
                <p data-rama-aviso class="h-aviso h-aviso--atencion">
                  ● Es la rama de {e().de.id} · {e().de.titulo} ({e().de.estado}{e().de.responsable ? `, ${e().de.responsable === yo() ? 'tuya' : e().de.responsable}` : ''}).{' '}
                  <Boton variante="enlace" data-usar-siguiente onClick={usarSiguiente}>Usar «-2»</Boton> ·{' '}
                  <Boton variante="enlace" data-reutilizar onClick={() => setReutilizar(ramaVista())}>Reutilizarla a propósito</Boton> ·{' '}
                  <Boton variante="enlace" onClick={() => abrirOtra(e().de)}>Abrir {e().de.id} en vez de crear</Boton>
                </p>
              )}</Match>
              <Match when={estadoRama().tipo === 'worktree' && estadoRama() as Extract<EstadoRama, { tipo: 'worktree' }>}>{(e) => (
                <p data-rama-aviso class="h-aviso h-aviso--error">
                  ✕ Está abierta en el worktree de {e().de.id}. Git no permite dos worktrees en la misma rama.{' '}
                  <Boton variante="enlace" onClick={() => abrirOtra(e().de)}>Abrir {e().de.id}</Boton> ·{' '}
                  <Boton variante="enlace" data-usar-siguiente onClick={usarSiguiente}>Usar «-2»</Boton>
                </p>
              )}</Match>
            </Switch>
          </div>
        </Campo>
      </Show>

      <div class="h-rejilla2">
        <Campo etiqueta="Tipo">
          <div class="h-chips" role="group" aria-label="Tipo">
            <For each={TIPOS_RAMA}>{(t) => (
              <Chip activo={tipo() === t} data-tipo={t} onClick={() => elegirTipo(t)} meta={tipoSugerido() === t ? <span class="h-ia">sugerido</span> : undefined}>{t}</Chip>
            )}</For>
          </div>
        </Campo>
        <Campo etiqueta="Columna">
          <div class="h-chips" role="group" aria-label="Columna">
            <For each={columnas()}>{(c) => <Chip activo={col() === c.id} onClick={() => setColSel(c.id)}>{c.nombre}</Chip>}</For>
          </div>
        </Campo>
      </div>

      <Show when={personas().length > 0}>
        <Campo etiqueta="Responsable">
          <div class="h-chips" role="group" aria-label="Responsable">
            <For each={personas()}>{(x) => <Chip activo={persona() === x} onClick={() => setResp(x)}>{x === yo() ? `${x} · tú` : x}</Chip>}</For>
          </div>
        </Campo>
      </Show>

      <Campo etiqueta="Spec · opcional" for="nt-spec" ayuda={<>El agente la lee al empezar. <b class="h-fuerte">Pegar y separar</b>: pega aquí un texto de Notion o Markdown y se reparte en título, «Qué» y casillas.</>}>
        <div class="h-pila">
          <Show when={separado()}>
            <div data-separado class="h-separado">
              ✓ Separado del pegado: {[separado()!.tituloPuesto ? 'título' : '', que().trim() ? 'qué' : '', casillas().length ? `${casillas().length} casilla${casillas().length === 1 ? '' : 's'}` : ''].filter(Boolean).join(' · ')}
              <Boton variante="enlace" data-deshacer-separado onClick={deshacerSeparado}>Deshacer</Boton>
            </div>
          </Show>
          <textarea id="nt-spec" ref={queEl} class="b-entrada h-area" data-nt-spec value={que()} onInput={(e) => setQue(e.currentTarget.value)} onPaste={pegar}
            placeholder="Qué hay que hacer y por qué. Puedes pegar capturas: se adjuntan y se transcriben." />
          <AdjuntosPegados adjuntos={imagenes.adjuntos()} onReintentar={(n) => void imagenes.reintentar(n)} />
          <Show when={casillas().length}>
            <div data-casillas-separadas class="h-pila">
              <For each={casillas().slice(0, 3)}>{(c) => <div class="h-casilla-vista"><span class="h-casilla-vista__caja" aria-hidden="true" />{c}</div>}</For>
              <Show when={casillas().length > 3}><span class="b-campo__ayuda">+{casillas().length - 3} casillas · editable después en la tarjeta</span></Show>
            </div>
          </Show>
        </div>
      </Campo>
    </Hoja>
  );
}
