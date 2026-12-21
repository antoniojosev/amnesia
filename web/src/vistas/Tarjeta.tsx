// Vista Tarjeta (prototipo v2): cabecera de 48 px (repo · ID · título, Terminal/Archivos/Git/PR con su cuenta) + la
// superficie elegida. Spec, Bitácora y Arena se abren desde el inspector; la abierta sale a la derecha con su «×».
import { Match, Show, Switch, createEffect, onCleanup, onMount, type JSX } from 'solid-js';
import { estado, type Superficie } from '../lib/ui';
import { abierta } from '../lib/abierta';
import { datos } from '../lib/datos';
import { terminales as sensorTerminales } from '../lib/terminales';
import Terminal from './tarjeta/Terminal';
import Spec from './tarjeta/Spec';
import Bitacora from './tarjeta/Bitacora';
import Archivos from './tarjeta/Archivos';
import Git from './tarjeta/Git';
import PR from './tarjeta/PR';
import { Arena } from './tarjeta/Arena';
import { Vacio } from './tarjeta/comun';
import Subtareas from './tarjeta/Subtareas';
import { prsTarjeta } from '../lib/prsTarjeta';
import { alLado, anchoCentro, cerrarSecundaria, setAnchoCentro, type Secundaria } from '../lib/superficies';

const SEGMENTOS: [Superficie, string][] = [['terminal', 'Terminal'], ['files', 'Archivos'], ['git', 'Git'], ['pr', 'PR']];
const SECUNDARIAS: [Secundaria, string][] = [['spec', 'Spec'], ['log', 'Bitácora'], ['nav', 'Arena']];

function Cabecera() {
  const { ui, setUi } = estado;
  const r = abierta.resumen;
  const ws = () => datos.workspaces().find((w) => w.clave === r()?.ws);
  // Spec · Bitácora · Arena se abren desde el inspector (P4); aquí solo aparece la que está abierta, con su «×».
  const secundaria = () => SECUNDARIAS.find(([k]) => ui.superficie === k || ui.lado === k);
  const nTerminales = () => {
    const c = ui.cur;
    if (!c) return 0;
    const ag = c.id.toLowerCase();
    return sensorTerminales.lista().filter((t) => {
      if (!t.clave.startsWith(`${c.host}/`)) return false;
      const id = t.clave.slice(c.host.length + 1);
      return id === ag || id.startsWith(`${ag}-sh`);
    }).length;
  };
  const cuenta = (k: Superficie) => (k === 'terminal' ? (nTerminales() ? String(nTerminales()) : '') : k === 'pr' ? (prsTarjeta.cuenta() ? String(prsTarjeta.cuenta()) : '') : '');
  return (
    <div class="tj-cabecera">
      <span class="tj-cabecera__titulo">
        <Ruta />
        <span class="tj-cabecera__nombre" title={r()?.titulo}>{r()?.titulo}</span>
      </span>
      <span class="tj-segmentos">
        {SEGMENTOS.map(([k, nombre]) => (
          <span onClick={() => setUi({ superficie: k })} data-segmento={k} class="tj-segmento" classList={{ 'tj-segmento--on': ui.superficie === k }}>
            {nombre}
            <Show when={cuenta(k)}><span class="tj-segmento__n">{cuenta(k)}</span></Show>
          </span>
        ))}
      </span>
      <span class="tj-cabecera__der">
        <Show when={secundaria()}>{(s) => (
          <span data-pildora-sup={s()[0]} class="tj-pildora">
            {s()[1]}
            <span role="button" aria-label={`Cerrar ${s()[1]}`} title={`Cerrar ${s()[1]}`} onClick={() => cerrarSecundaria(s()[0])} class="tj-pildora__x">×</span>
          </span>
        )}</Show>
      </span>
    </div>
  );
}

/** Repo · clave (y madre si es subtarea): en la cabecera o, en la prueba «franja», encima del título. */
function Ruta() {
  const { ui } = estado;
  const r = abierta.resumen;
  const ws = () => datos.workspaces().find((w) => w.clave === r()?.ws);
  // H07 · R12: si la tarjeta no guarda repo y el daemon lo deduce por la rama, se muestra con «deducido».
  const deducido = () => prsTarjeta.repoDeducido();
  const repo = () => r()?.repo || deducido();
  return (
    <>
        <span class="tj-cabecera__ruta">
          <span class="h-chip" style={{ cursor: 'pointer' }} title="Tablero de este repo" onClick={() => r() && estado.abrirTablero(r()!.ws, repo() || null)}>▦ {repo() || 'sin repo'}</span>
          <Show when={!r()?.repo && deducido()}>
            <span class="tj-deducido" data-repo-deducido
              title={`La tarjeta no guarda repo: amnesia lo deduce porque su rama está en ${deducido()}. Se fijará en la tarjeta cuando el daemon guarde la deducción.`}>deducido</span>
          </Show>
          {' · '}<span style={{ color: ws()?.color ?? 'var(--texto-2)', 'font-weight': '600' }}>{ui.cur?.id}</span>
        </span>
        <Show when={r()?.padre}>
          <span class="h-chip tj-cabecera__ruta" data-padre={r()!.padre} onClick={() => ui.cur && estado.abrirTarjeta({ ...ui.cur, id: r()!.padre! }, r()!.ws)}
            title={`Subtarea de ${r()!.padre}: su rama parte de la de la madre. Clic para abrir la madre.`} style={{ cursor: 'pointer' }}>↳ {r()!.padre}</span>
        </Show>
    </>
  );
}


function Cuerpo(p: { s: Superficie }) {
  return (
    <Switch>
      <Match when={p.s === 'terminal'}><Terminal /></Match>
      <Match when={p.s === 'files'}><Archivos /></Match>
      <Match when={p.s === 'git'}><Git /></Match>
      <Match when={p.s === 'pr'}><PR /></Match>
      <Match when={p.s === 'nav'}><Arena /></Match>
      <Match when={p.s === 'spec'}><Spec /></Match>
      <Match when={p.s === 'log'}><Bitacora /></Match>
    </Switch>
  );
}

export default function Tarjeta() {
  const { ui, setUi } = estado;
  let caja!: HTMLDivElement;
  onMount(() => {
    const ro = new ResizeObserver(([e]) => setAnchoCentro(e.contentRect.width));
    ro.observe(caja);
    onCleanup(() => { ro.disconnect(); setAnchoCentro(0); });
  });
  // Por debajo de 1600 px lo de «al lado» pasa a sustituir a la superficie activa.
  createEffect(() => { if (anchoCentro() > 0 && !alLado() && ui.lado) setUi({ superficie: ui.lado, lado: null }); });
  const lado = () => (alLado() ? ui.lado : null);
  const columna: JSX.CSSProperties = { display: 'flex', 'flex-direction': 'column', 'min-width': '0', 'min-height': '0' };
  return (
    <div ref={caja} style={{ flex: '1', 'min-height': '0', display: 'flex', 'flex-direction': 'column' }}>
      <Show when={ui.cur} fallback={<Vacio>Ninguna tarjeta abierta</Vacio>}>
        <Cabecera />
        <Subtareas />
        <Show when={lado()} fallback={<Cuerpo s={ui.superficie} />}>
          {(l) => (
            <div data-al-lado style={{ flex: '1', 'min-height': '0', display: 'grid', 'grid-template-columns': '56fr 44fr' }}>
              <div style={columna}><Cuerpo s={ui.superficie} /></div>
              <div style={{ ...columna, 'margin-left': '-12px' }}><Cuerpo s={l()} /></div>
            </div>
          )}
        </Show>
      </Show>
    </div>
  );
}
