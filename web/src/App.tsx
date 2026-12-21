// Marco de la aplicación (inventario §1.1): barra 44 px + fila de tabs 36 px sobre el centro; fila riel | barra lateral |
// centro | inspector; Terminal general como ventana dentro de la app (T02: flotante, maximizada sin tapar el Riel o
// acoplada abajo); hojas encima.
// Regla de anchos (H38): ≥ 1440 todo; 1280–1439 la Lateral se pliega (lib/ui la pliega al cruzar el umbral);
// < 1280 el Inspector pasa a 260 px (variable --ancho-inspector).
import { Match, Show, Switch, onCleanup, onMount } from 'solid-js';
import Barra from './componentes/Barra';
import Riel from './componentes/Riel';
import Lateral from './componentes/Lateral';
import Inspector from './componentes/Inspector';
import TerminalGeneral from './componentes/TerminalGeneral';
import AvisoTerminales from './componentes/AvisoTerminales';
import Tarjeta from './vistas/Tarjeta';
import Tablero from './vistas/Tablero';
import Mesa from './vistas/Mesa';
import Permisos from './vistas/Permisos';
import Configuracion from './vistas/Configuracion';
import Tabs from './componentes/Tabs';
import VentanaPermiso from './componentes/VentanaPermiso';
import HojaCerrarTerminal from './componentes/HojaCerrarTerminal';
import HojaArchivar from './componentes/HojaArchivar';
import HojasRevision from './componentes/HojasRevision';
import HojaSubir from './componentes/HojaSubir';
import Paleta from './hojas/Paleta';
import NuevaTarjeta from './hojas/NuevaTarjeta';
import NuevoHilo from './hojas/NuevoHilo';
import HiloAbierto, { HojaConvertir } from './vistas/HiloAbierto';
import AnadirRepo from './hojas/AnadirRepo';
import CarpetaContexto from './hojas/CarpetaContexto';
import { ANCHO_ESTRECHO, ANCHO_INSPECTOR, ANCHO_INSPECTOR_ESTRECHO, estado } from './lib/ui';
import { atajos } from './lib/atajos';
import { paneles } from './lib/paneles';
import { iniciarFoco } from './lib/foco';
import { Toasts } from './componentes/base';
import Galeria from './vistas/Galeria';
import Bienvenida, { debeVerseBienvenida } from './hojas/Bienvenida';
import SinSesion from './hojas/SinSesion';

export default function App() {
  const { ui } = estado;
  onMount(() => { window.addEventListener('keydown', atajos); iniciarFoco(); });
  onCleanup(() => window.removeEventListener('keydown', atajos));
  // Galería de componentes base: solo en desarrollo, con #galeria en la URL.
  const galeria = import.meta.env.DEV && window.location.hash === '#galeria';
  return (
    <div style={{
      '--ancho-inspector': `${estado.ancho() < ANCHO_ESTRECHO ? ANCHO_INSPECTOR_ESTRECHO : ANCHO_INSPECTOR}px`,
      width: '100vw', height: '100vh', 'min-width': '1024px', 'min-height': '720px', display: 'flex',
      'flex-direction': 'column', background: 'var(--fondo-app)', 'font-family': 'var(--sans)', color: 'var(--texto)', position: 'relative',
    }}>
      <Barra />
      {/* El riel baja hasta el piso. */}
      <div style={{ flex: '1', 'min-height': '0', display: 'flex' }}>
        <Riel />
        <div style={{ flex: '1', 'min-width': '0', display: 'flex', 'flex-direction': 'column', position: 'relative' }}>
      <div style={{ flex: '1', 'min-height': '0', display: 'flex' }}>
        <Show when={paneles.lateral()}><Lateral /></Show>
        <div style={{ flex: '1', 'min-width': '0', display: 'flex', 'flex-direction': 'column', background: 'var(--fondo-app)' }}>
          <Show when={!galeria && (ui.vista === 'board' || ui.vista === 'card' || ui.vista === 'hilo' || ui.vista === 'config' || ui.tabs.length > 0)}><Tabs /></Show>
          <Switch>
            <Match when={galeria}><Galeria /></Match>
            <Match when={ui.vista === 'card'}><Tarjeta /></Match>
            <Match when={ui.vista === 'hilo'}><HiloAbierto /></Match>
            <Match when={ui.vista === 'board'}><Tablero /></Match>
            <Match when={ui.vista === 'mesa'}><Mesa /></Match>
            <Match when={ui.vista === 'permisos'}><Permisos /></Match>
            <Match when={ui.vista === 'config'}><Configuracion /></Match>
          </Switch>
        </div>
        <Show when={paneles.inspector()}><Inspector /></Show>
      </div>
      {/* Terminal general (T02): minimizada vive en el icono `>_` del Riel; abierta, en este contenedor (todo menos el Riel). */}
      <Show when={ui.terminal !== 'cerrada'}><TerminalGeneral /></Show>
        </div>
      </div>
      <AvisoTerminales />
      <Toasts />
      <VentanaPermiso />
      <HojaCerrarTerminal />
      <HojaArchivar />
      <HojasRevision />
      <HojaSubir />
      <Show when={ui.cmd}><Paleta /></Show>
      <Show when={ui.nuevaTarjeta}><NuevaTarjeta /></Show>
      <Show when={ui.nuevoHilo}><NuevoHilo /></Show>
      <HojaConvertir />
      <Show when={ui.anadirRepo}><AnadirRepo /></Show>
      <Show when={ui.contextoWs}><CarpetaContexto /></Show>
      <Show when={debeVerseBienvenida()}><Bienvenida /></Show>
      <SinSesion />
    </div>
  );
}
