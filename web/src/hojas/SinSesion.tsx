// Sin sesión: la API del daemon pide credencial y este navegador no la tiene (o caducó). No hay nada que
// enseñar sin ella, así que la hoja no se cierra: explica cómo entrar y deja reintentar.
import { Show, createSignal } from 'solid-js';
import { sinSesion } from '../lib/acceso';
import Hoja from '../componentes/base/Hoja';
import Boton from '../componentes/base/Boton';

const ORDEN = 'amnesia open';

export default function SinSesion() {
  const [copiado, setCopiado] = createSignal(false);
  const copiar = async () => {
    try { await navigator.clipboard.writeText(ORDEN); setCopiado(true); setTimeout(() => setCopiado(false), 1500); } catch { /* sin portapapeles: se copia a mano */ }
  };
  return (
    <Show when={sinSesion()}>
      <Hoja data-hoja="sin-sesion" titulo="Entra a amnesia desde una terminal" onCerrar={() => { /* no se cierra: sin sesión no hay datos */ }}
        bloqueada cerrarConVelo={false} sinPie>
        <p class="h-intro">amnesia controla terminales, git y archivos, así que su API pide credencial. En una terminal del mismo usuario que corre amnesia, ejecuta:</p>
        <pre class="h-orden" data-orden>{ORDEN}</pre>
        <p class="h-intro">Se abre esta interfaz en el navegador, ya con sesión. El enlace vale una vez y la sesión dura 30 días. Si entras por otra dirección (p. ej. amnesia.localhost), añade <code>--base</code> con ella.</p>
        <div class="b-hoja__pie">
          <div class="b-hoja__efecto" />
          <Boton variante="plana" onClick={() => void copiar()}>{copiado() ? 'Copiada' : 'Copiar la orden'}</Boton>
          <Boton variante="primaria" onClick={() => window.location.reload()}>Ya entré, recargar</Boton>
        </div>
      </Hoja>
    </Show>
  );
}
