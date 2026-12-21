// Hoja Nuevo workspace (sobre Hoja/Campo · S04): elige dónde vive (este entorno, uno vinculado o una distro WSL, instalando amnesia si falta), raíz y repos, y lo crea en caliente.
import { For, Show, createEffect, createMemo, createResource, createSignal, on } from 'solid-js';
import { api, ErrorAPI, type Distro } from '../lib/api';
import { datos } from '../lib/datos';
import { avisos } from '../lib/avisos';
import { estado } from '../lib/ui';
import { textoError } from '../vistas/partes/acciones';
import SelectorCarpeta from './SelectorCarpeta';
import Hoja, { Campo } from '../componentes/base/Hoja';
import { Boton, Chip } from '../componentes/base';

const dormir = (ms: number) => new Promise((r) => setTimeout(r, ms));

export default function NuevoWorkspace() {
  const { setUi } = estado;
  const [distros, { refetch }] = createResource(() => api.distros());
  const [sel, setSel] = createSignal<string | null>(null);
  const [nombre, setNombre] = createSignal('');
  const [prefijo, setPrefijo] = createSignal('');
  const [prefijoManual, setPrefijoManual] = createSignal(false);
  const [raiz, setRaiz] = createSignal('');
  const [repos, setRepos] = createSignal<string[]>([]);
  const [elegidos, setElegidos] = createSignal<Set<string>>(new Set());
  const [base, setBase] = createSignal('');
  // Carpeta de contexto (opcional): instrucciones, agentes y documentos que heredan todas las sesiones.
  const [contexto, setContexto] = createSignal('');
  const [errContexto, setErrContexto] = createSignal('');
  const [err, setErr] = createSignal('');
  const [progreso, setProgreso] = createSignal('');
  const [ocupado, setOcupado] = createSignal(false);
  const [detectando, setDetectando] = createSignal(false);
  // La raíz se propone sola (~/amnesia/<nombre>) hasta que el usuario la escribe.
  const [raizTocada, setRaizTocada] = createSignal(false);
  const [gestionada, setGestionada] = createSignal<{ existe: boolean } | null>(null);
  const [errRaiz, setErrRaiz] = createSignal('');
  const [selector, setSelector] = createSignal(false);
  const [dialogo, setDialogo] = createSignal<false | 'raiz' | 'contexto'>(false);

  // «Este equipo»: el propio host cuando no es una distro WSL (Windows nativo, macOS, Linux). Ya tiene
  // daemon, así que no se instala ni se despierta nada; en una distro el propio host ya sale en la lista.
  const equipo = createMemo<Distro | undefined>(() => {
    const h = datos.foto.hosts.find((x) => x.propio);
    return h && !h.distro ? { nombre: 'Este equipo', estado: 'Running', version: 0, amnesia: true, host: h.host, local: true } : undefined;
  });
  // Entornos vinculados con control que no son distros WSL (esas ya salen en la lista de distros): otro
  // usuario de este equipo, una máquina por túnel… Tienen daemon; no se instala ni se despierta nada.
  const vinculados = createMemo<Distro[]>(() => datos.foto.hosts
    .filter((h) => !h.propio && h.vinculado && h.alcance !== 'view' && !h.distro && h.tipo !== 'wsl')
    .map((h) => ({ nombre: h.etiqueta || h.host, estado: h.estado === 'despierto' ? 'Running' : 'Stopped', version: 0, amnesia: true, host: h.host, vinculado: true })));
  const destinos = createMemo<Distro[]>(() => [...(equipo() ? [equipo()!] : []), ...vinculados(), ...(distros() ?? [])]);
  const distro = createMemo<Distro | undefined>(() => {
    const ds = destinos();
    return ds.find((d) => d.nombre === sel()) ?? ds.find((d) => d.host === datos.hostPropio()) ?? ds[0];
  });
  const cerrar = () => setUi('nuevoWorkspace', false);
  // El orquestador vincula solo el daemon de una distro recién instalada; si no pudo, se dice cómo hacerlo.
  const avisarVinculo = (distro: string, motivo?: string) => {
    if (!motivo) return;
    avisos.avisar({ nivel: 'interrumpe', clave: `vinculo-${distro}`, glifo: '!', texto: `amnesia quedó instalado en ${distro}, pero sin vínculo: ${motivo}`,
      accion: { texto: 'Abrir Entornos', onClick: () => estado.abrirConfig('entornos', 'vincular') } });
  };

  const ponerNombre = (v: string) => {
    const n = v.toLowerCase().replace(/[^a-z0-9-]/g, '-').replace(/^-+/, '').slice(0, 31);
    setNombre(n);
    if (!prefijoManual()) setPrefijo(n.replace(/[^a-z0-9]/g, '').slice(0, 3).toUpperCase());
  };
  const ponerPrefijo = (v: string) => { setPrefijoManual(true); setPrefijo(v.toUpperCase().replace(/[^A-Z0-9]/g, '').slice(0, 8)); };
  const alternar = (r: string) => {
    const s = new Set(elegidos());
    if (!s.delete(r)) s.add(r);
    setElegidos(s);
  };
  const cargarRepos = (lista: string[]) => { setRepos(lista); setElegidos(new Set(lista)); };

  // Host del daemon de la distro elegida (null si aún no hay amnesia).
  const hostDe = () => (distro()?.amnesia ? distro()!.host ?? null : null);
  // Distro sin amnesia: carpetas y repos se resuelven desde el orquestador (wsl.exe), sin instalar nada.
  const sinDaemon = () => { const d = distro(); return !!d && !d.local && !d.amnesia ? d.nombre : null; };

  const detectar = async (propuesta = false) => {
    const h = hostDe(), d = sinDaemon();
    if (!h && !d) return;
    setErrRaiz(''); setDetectando(true);
    try {
      const pedida = propuesta ? '' : raiz().trim();
      const r = h ? await api.sugerirRepos(h, pedida, nombre()) : await api.sugerirReposDistro(d!, pedida, nombre());
      if (propuesta || !raiz().trim()) setRaiz(r.raiz);
      setGestionada(r.gestionada ? { existe: r.existe } : null);
      cargarRepos(r.repos);
      if (!propuesta && r.existe && !r.repos.length) setErrRaiz('No hay repos git directamente bajo esa carpeta');
    } catch (e) { setErrRaiz(textoError(e)); } finally { setDetectando(false); }
  };
  // Carpeta elegida en el selector: cuenta como escrita por el usuario y detecta sus repos.
  const elegirRaiz = (ruta: string) => {
    setSelector(false); setRaizTocada(true); setGestionada(null); setRaiz(ruta); cargarRepos([]);
    void detectar(false);
  };
  // «Elegir…»: diálogo nativo de Windows vía el daemon (o vía el orquestador si la distro aún no
  // tiene amnesia); sin él (501/red) cae al explorador propio, que necesita el daemon de la distro.
  const elegirNativo = async (para: 'raiz' | 'contexto' = 'raiz') => {
    const h = hostDe(), d = sinDaemon();
    if ((!h && !d) || dialogo()) return;
    const setError = para === 'raiz' ? setErrRaiz : setErrContexto;
    const inicial = (para === 'raiz' ? raiz() : contexto() || raiz()).trim();
    setError(''); setDialogo(para);
    try {
      const r = h ? await api.elegirCarpeta(h, inicial) : await api.elegirCarpetaDistro(d!, inicial);
      if (r.ruta) { if (para === 'raiz') elegirRaiz(r.ruta); else setContexto(r.ruta); }
    } catch (e) {
      if (e instanceof ErrorAPI && (e.estado === 400 || e.estado === 409 || e.estado === 408)) setError(e.message);
      else if (h && para === 'raiz') setSelector(true);
      else setError(`No se pudo abrir el selector de Windows: escribe la ruta a mano. (${textoError(e)})`);
    } finally { setDialogo(false); }
  };
  // Proponer la carpeta gestionada al cambiar de destino o de nombre.
  createEffect(on([() => distro()?.nombre, hostDe, nombre], () => { if (!raizTocada()) void detectar(true); }));
  // Cambiar de destino: la raíz y los repos de otro sistema no valen aquí.
  const elegirDestino = (n: string) => {
    if (n === distro()?.nombre) return;
    setSel(n); setRaiz(''); setRaizTocada(false); setGestionada(null); setErrRaiz(''); cargarRepos([]);
    setContexto(''); setErrContexto('');
  };

  const hostDespierto = (host: string, nombreDistro: string) =>
    datos.foto.hosts.some((x) => (x.host === host || x.distro?.toLowerCase() === nombreDistro.toLowerCase()) && x.estado === 'despierto');

  const esperarDespierto = async (host: string, nombreDistro: string) => {
    setProgreso('Esperando a su daemon…');
    for (let i = 0; i < 120; i++) {
      if (hostDespierto(host, nombreDistro)) return;
      await dormir(500);
    }
    throw new Error(`El daemon de ${nombreDistro} no despertó en 60 s`);
  };

  // Distro que ya tiene amnesia: copia el binario nuevo y reinicia su daemon. Corta las
  // sesiones vivas de esa distro, así que se pide confirmación.
  const actualizar = async () => {
    const d = distro();
    if (!d || !d.amnesia || d.local || d.vinculado || ocupado()) return;
    if (!window.confirm(`Se actualizará amnesia en ${d.nombre} y se reiniciará su daemon: las sesiones y terminales vivas de esa distro se cortan. ¿Seguir?`)) return;
    setErr(''); setOcupado(true);
    try {
      setProgreso(`Actualizando amnesia en ${d.nombre}…`);
      const inst = await api.instalarDistro(d.nombre);
      const host = inst.host;
      avisarVinculo(d.nombre, inst.vinculo);
      await esperarDespierto(host, d.nombre);
      setProgreso(`amnesia actualizado en ${d.nombre}`);
      await dormir(1500);
    } catch (e) { setErr(textoError(e)); } finally { setOcupado(false); setProgreso(''); void refetch(); }
  };

  const crear = async () => {
    const d = distro();
    if (!d || ocupado()) return;
    if (!nombre()) { setErr('Falta el nombre'); return; }
    if (prefijo().length < 2) { setErr('El prefijo lleva de 2 a 8 caracteres'); return; }
    const ctx = contexto().trim();
    if (ctx && !d.local && !ctx.startsWith('/')) { setErrContexto(`Debe ser una ruta de Linux absoluta en ${d.nombre} (/home/…)`); return; }
    if (ctx && !/^(\/|[A-Za-z]:[\\/]|\\\\)/.test(ctx)) { setErrContexto('Debe ser una ruta absoluta'); return; }
    setErrContexto('');
    if (raiz().trim() && !d.local && !raiz().trim().startsWith('/')) { setErr(`La raíz debe ser una ruta de Linux absoluta en ${d.nombre} (/home/…)`); return; }
    if (raiz().trim() && !/^(\/|[A-Za-z]:[\\/]|\\\\)/.test(raiz().trim())) { setErr('La raíz debe ser una ruta absoluta'); return; }
    setErr(''); setOcupado(true);
    try {
      let host = d.host ?? '';
      if (d.local) {
        // El propio daemon: nada que instalar ni despertar.
      } else if (d.vinculado) {
        if (!hostDespierto(host, d.nombre)) throw new Error(`${d.nombre} no responde: arranca allí su daemon (amnesia setup systemd) y vuelve a intentarlo`);
      } else if (!d.amnesia) {
        setProgreso(`Instalando amnesia en ${d.nombre}…`);
        const inst = await api.instalarDistro(d.nombre);
        host = inst.host;
        avisarVinculo(d.nombre, inst.vinculo);
        await esperarDespierto(host, d.nombre);
      } else if (!hostDespierto(host, d.nombre)) {
        setProgreso(`Despertando ${d.nombre}…`);
        await api.despertar(host);
        await esperarDespierto(host, d.nombre);
      }
      // Una distro recién instalada no podía proponer raíz: se pide ahora.
      const raizFinal = raizTocada() ? raiz().trim() : '';
      const lista = [...elegidos()].filter((r) => repos().includes(r));
      setProgreso('Creando workspace…');
      const ws = await api.crearWorkspace(host, {
        nombre: nombre(), prefijo: prefijo(), raiz: raizFinal, repos: lista, base_por_defecto: base().trim() || undefined,
      });
      if (ctx) {
        setProgreso('Fijando la carpeta de contexto…');
        try {
          await api.fijarContexto(host, ws.nombre, { carpeta: ctx, memoria_compartida: false });
          datos.contextoFijado(host, ws.nombre, ctx, false);
        } catch (e) {
          // El workspace ya existe: no se deshace por esto. Se avisa y se ofrece arreglarlo.
          avisos.avisar({
            nivel: 'interrumpe', clave: `contexto-${ws.nombre}`, glifo: '!',
            texto: `Workspace ${ws.nombre} creado, pero la carpeta de contexto no se fijó: ${textoError(e)}`,
            accion: { texto: 'Elegir otra', onClick: () => estado.setUi('contextoWs', true) },
          });
        }
      }
      cerrar();
      estado.abrirTablero(ws.prefijo);
    } catch (e) { setErr(textoError(e)); void refetch(); } finally { setOcupado(false); setProgreso(''); }
  };

  const meta = (d: Distro) => (d.vinculado ? `vinculado · ${d.host}` : d.amnesia ? `amnesia · ${d.host}` : 'sin amnesia') + (d.estado === 'Stopped' ? (d.vinculado ? ' · no responde' : ' · apagada') : '');
  const notaRaiz = () => errRaiz() || (!hostDe() && !sinDaemon()
    ? undefined
    : gestionada()
      ? gestionada()!.existe
        ? 'Carpeta de amnesia. Los repos que pongas aquí se gestionan desde el workspace.'
        : 'Carpeta de amnesia: se crea al guardar. Clona o mueve aquí tus repos, o escribe otra ruta.'
      : undefined);

  return (
    <>
      <Hoja data-hoja="nuevo-workspace" ancho="xl" titulo="Nuevo workspace" onCerrar={cerrar} bloqueada={ocupado()}
        efecto={err() ? <span class="h-error">{err()}</span> : progreso() || (distro()?.local ? 'Este workspace vive en este entorno; sus tarjetas y credenciales no salen de él.' : 'Cada workspace vive en su entorno; sus tarjetas, credenciales y archivos no salen de él.')}
        primaria={{ texto: 'Crear workspace', onClick: () => void crear(), cargando: ocupado() && 'Creando', deshabilitada: !distro() }}>
        <Campo etiqueta="Dónde" ayuda={distro()?.local ? 'Carpetas y repos de este entorno, sin distros ni instalación.' : distro()?.vinculado
          ? `Vive en ${distro()!.nombre}, con su usuario y sus credenciales: amnesia de allí lo guarda y lo ejecuta.` : distro() && !distro()!.amnesia
          ? `Se instalará amnesia en ${distro()!.nombre} (binario en ~/.local/bin, daemon de usuario en 127.0.0.1).`
          : distro()?.amnesia && !distro()!.vinculado ? <>amnesia ya está en {distro()!.nombre}. <Boton variante="enlace" disabled={ocupado()} onClick={() => void actualizar()}
            title="Copia el binario de este amnesia a la distro y reinicia su daemon">Actualizar</Boton></> : undefined}>
          <Show when={!distros.loading || equipo()} fallback={<span class="b-vacio">cargando…</span>}>
            <Show when={!distros.error || equipo()} fallback={<span class="h-error h-nota">{textoError(distros.error)}</span>}>
              <div class="h-chips" role="group" aria-label="Dónde">
                <For each={destinos()} fallback={<span class="b-vacio">sin distros</span>}>{(d) => (
                  <Chip disabled={ocupado()} activo={distro()?.nombre === d.nombre} meta={meta(d)} onClick={() => elegirDestino(d.nombre)}>{d.nombre}</Chip>
                )}</For>
              </div>
            </Show>
          </Show>
        </Campo>
        <div class="h-rejilla2">
          <Campo etiqueta="Nombre" for="nw-nombre">
            <input id="nw-nombre" class="b-entrada" value={nombre()} onInput={(e) => ponerNombre(e.currentTarget.value)} placeholder="mi-proyecto" />
          </Campo>
          <Campo etiqueta="Prefijo" for="nw-prefijo" ayuda="De 2 a 8: lo llevan los IDs de las tarjetas.">
            <input id="nw-prefijo" class="b-entrada b-entrada--mono" value={prefijo()} onInput={(e) => ponerPrefijo(e.currentTarget.value)} placeholder="MIP" />
          </Campo>
        </div>
        <Campo etiqueta="Raíz" for="nw-raiz" error={errRaiz() || undefined} ayuda={errRaiz() ? undefined : notaRaiz()}>
          <div class="h-linea">
            <input id="nw-raiz" class="b-entrada b-entrada--mono" value={raiz()} onInput={(e) => { setRaizTocada(true); setGestionada(null); setRaiz(e.currentTarget.value); cargarRepos([]); }}
              placeholder="carpeta de amnesia (la crea amnesia)" />
            <Boton disabled={ocupado() || !!dialogo()} cargando={dialogo() === 'raiz' && 'Eligiendo'} noDisponible={hostDe() || sinDaemon() ? '' : 'Elige dónde vive el workspace'}
              title="Elegir la carpeta (diálogo del sistema si lo hay; si no, el explorador de amnesia)" onClick={() => void elegirNativo('raiz')}>Elegir…</Boton>
            <Show when={hostDe()}>
              <Boton variante="plana" disabled={ocupado()} title="Explorar las carpetas dentro de amnesia" onClick={() => setSelector(true)}>Explorar</Boton>
            </Show>
            <Boton disabled={ocupado()} cargando={detectando() && 'Detectando'} onClick={() => void detectar(false)}>Detectar repos</Boton>
          </div>
        </Campo>
        <Show when={repos().length > 0}>
          <Campo etiqueta={`Repos · ${elegidos().size} de ${repos().length}`}>
            <div class="h-chips" role="group" aria-label="Repos">
              <For each={repos()}>{(r) => <Chip mono disabled={ocupado()} activo={elegidos().has(r)} onClick={() => alternar(r)}>{r}</Chip>}</For>
            </div>
          </Campo>
        </Show>
        <Campo etiqueta="Carpeta de contexto · opcional" for="nw-contexto" error={errContexto() || undefined}
          ayuda={errContexto() ? undefined : 'Instrucciones, agentes y documentos que heredan todas las sesiones del workspace. Puedes ponerla o cambiarla después.'}>
          <div class="h-linea">
            <input id="nw-contexto" class="b-entrada b-entrada--mono" value={contexto()} onInput={(e) => { setContexto(e.currentTarget.value); setErrContexto(''); }}
              placeholder={distro()?.local ? 'C:\\Users\\tu-usuario\\mi-carpeta' : '/home/tu-usuario/mi-carpeta'} />
            <Boton disabled={ocupado() || !!dialogo()} cargando={dialogo() === 'contexto' && 'Eligiendo'} noDisponible={hostDe() || sinDaemon() ? '' : 'Elige dónde vive el workspace'}
              title="Elegir la carpeta (diálogo del sistema si lo hay; si no, el explorador de amnesia)" onClick={() => void elegirNativo('contexto')}>Elegir…</Boton>
          </div>
        </Campo>
        <Campo etiqueta="Rama base" for="nw-base">
          <input id="nw-base" class="b-entrada b-entrada--mono" value={base()} onInput={(e) => setBase(e.currentTarget.value)} placeholder="main o master (automático)" />
        </Campo>
      </Hoja>
      <Show when={selector() && hostDe()}>
        <SelectorCarpeta host={hostDe()!} inicio={raiz().trim()} onElegir={elegirRaiz} onCerrar={() => setSelector(false)} />
      </Show>
    </>
  );
}
