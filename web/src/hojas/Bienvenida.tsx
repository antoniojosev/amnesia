// Bienvenida (onboarding mínimo): la primera vez que se abre amnesia y nadie eligió la persona (el daemon usa el
// usuario del sistema), pregunta solo «¿cómo te llamas?». Es opcional: «Omitir» se queda con la propuesta.
// Guardar escribe `person` en config.yaml y reinicia el daemon (la persona se lee al arrancar); al volver, Inicio.
import { Show, createSignal } from 'solid-js';
import { api } from '../lib/api';
import { reiniciarYEsperar } from '../lib/reinicio';
import { yo } from '../lib/yo';
import { estado } from '../lib/ui';
import { textoError } from '../vistas/partes/acciones';
import Hoja, { Campo } from '../componentes/base/Hoja';

const CLAVE = 'amnesia.bienvenida';

/** Mismo criterio que el daemon (config.LimpiarPersona): sin dominio, minúsculas y solo [a-z0-9._-]. */
export function limpiarPersona(nombre: string): string {
  let n = nombre.trim();
  n = n.slice(Math.max(n.lastIndexOf('\\'), n.lastIndexOf('/')) + 1);
  const arroba = n.indexOf('@');
  if (arroba >= 0) n = n.slice(0, arroba);
  return n.toLowerCase().replace(/[^a-z0-9._-]+/g, '-').replace(/^[-.]+|[-.]+$/g, '').slice(0, 32);
}

/** La bienvenida se ofrece una vez: si la persona es la del sistema y no se respondió en este navegador. */
export const debeVerseBienvenida = () => {
  if (!yo.porDefecto()) return false;
  try { return !localStorage.getItem(CLAVE); } catch { return true; }
};

export default function Bienvenida() {
  const [visible, setVisible] = createSignal(true);
  const [nombre, setNombre] = createSignal(yo());
  const [ocupado, setOcupado] = createSignal(false);
  const [progreso, setProgreso] = createSignal('');
  const [err, setErr] = createSignal('');
  const limpio = () => limpiarPersona(nombre());

  const recordar = () => { try { localStorage.setItem(CLAVE, 'respondida'); } catch { /* sin almacenamiento: volverá a ofrecerse */ } };
  const guardarPersona = (p: string) => api.cambiarAjustesHost(yo.host(), { person: p });

  // «Omitir»: la propuesta queda escrita en config.yaml para no volver a preguntar; no hace falta reiniciar.
  const omitir = async () => {
    if (ocupado()) return;
    recordar();
    setVisible(false);
    try { await guardarPersona(yo()); } catch { /* sin guardar: se preguntará en el próximo arranque */ }
  };

  const empezar = async () => {
    const p = limpio();
    if (!p || ocupado()) return;
    setErr(''); setOcupado(true);
    try {
      if (p === yo()) { await guardarPersona(p); recordar(); setVisible(false); estado.abrirMesa(); return; }
      setProgreso('Guardando…');
      await guardarPersona(p);
      setProgreso('Reiniciando amnesia…');
      await reiniciarYEsperar();
      recordar(); window.location.reload();
    } catch (e) { setErr(textoError(e)); setProgreso(''); setOcupado(false); }
  };

  return (
    <Show when={visible()}>
      <Hoja data-hoja="bienvenida" titulo="Te damos la bienvenida a amnesia" onCerrar={() => void omitir()} bloqueada={ocupado()}
        textoCancelar="Omitir" cerrarConVelo={false}
        efecto={err() ? <span class="h-error">{err()}</span> : progreso() || 'Puedes cambiarlo después en Configuración › Cuenta.'}
        primaria={{ texto: 'Empezar', onClick: () => void empezar(), cargando: ocupado() && 'Un momento', deshabilitada: !limpio() }}>
        <p class="h-intro">amnesia firma con tu nombre lo que haces: tarjetas, movimientos y notas de la bitácora. Así se distingue lo tuyo de lo de tus agentes y de otras personas.</p>
        <Campo etiqueta="¿Cómo te llamas?" for="bv-nombre"
          ayuda={limpio() && limpio() !== nombre().trim() ? `Se guardará como «${limpio()}»: minúsculas, números, puntos y guiones.` : 'Un nombre corto, sin espacios.'}>
          <input id="bv-nombre" class="b-entrada" value={nombre()} autofocus disabled={ocupado()}
            onInput={(e) => { setNombre(e.currentTarget.value); setErr(''); }}
            onKeyDown={(e) => { if (e.key === 'Enter') void empezar(); }} placeholder="olga" />
        </Campo>
      </Hoja>
    </Show>
  );
}
