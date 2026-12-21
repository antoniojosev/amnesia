// Avatar de persona (S03 · S04): 18 px en filas y tarjetas, 36 solo en el perfil. Un solo color por
// persona en toda la interfaz: tú con el color de tu workspace, el resto derivado de su nombre.
import { colorWorkspace } from '../../lib/datos';
import { yo } from '../../lib/yo';
import { datos } from '../../lib/datos';
import { estado } from '../../lib/ui';

/** Color de una persona: la única función de color de avatar. */
export const colorPersona = (persona: string) => (persona === yo()
  ? datos.workspaces().find((w) => w.clave === estado.ui.ws)?.color ?? 'var(--primario-texto)'
  : colorWorkspace(persona));

export default function Avatar(p: { persona: string; grande?: boolean; title?: string }) {
  const inicial = () => (p.persona || '?').slice(0, 1).toUpperCase();
  return (
    <span class={`b-avatar${p.grande ? ' b-avatar--grande' : ''}`} role="img"
      aria-label={p.title ?? (p.persona === yo() ? `${p.persona} (tú)` : p.persona)} title={p.title ?? p.persona}
      style={{ background: colorPersona(p.persona) }}>{inicial()}</span>
  );
}
