// Rama de una tarjeta nueva (P7 · Q-32 · D-13): se calcula con la plantilla mientras escribes y, a los
// 400 ms de quietud, se comprueba. Tres resultados: libre · ya existe (de otra tarjeta: «Usar -2»,
// «Reutilizarla a propósito», «Abrir X») · abierta en otro worktree (no se puede). Nunca se reutiliza
// en silencio. El daemon no expone aún las ramas locales ni las de origin: la comprobación cruza las
// ramas de las tarjetas de la foto (PENDIENTES-BACK § Zona 6).
import type { TarjetaVista } from './datos';
import type { Tarjeta } from './tipos';

export type EstadoRama =
  | { tipo: 'libre' }
  | { tipo: 'existe'; de: TarjetaVista }
  | { tipo: 'worktree'; de: TarjetaVista };

const viva = (t: TarjetaVista) => { const e = t.sesion?.estado; return !!e && e !== 'terminada' && e !== 'falló'; };

/** Cómo está `rama` en el repo `repo` según las tarjetas del tablero. */
export function comprobarRama(rama: string, repo: string | null, tarjetas: TarjetaVista[]): EstadoRama {
  const r = rama.trim();
  if (!r) return { tipo: 'libre' };
  const de = tarjetas.find((t) => t.rama === r && (!repo || !t.repo || t.repo === repo));
  if (!de) return { tipo: 'libre' };
  return viva(de) ? { tipo: 'worktree', de } : { tipo: 'existe', de };
}

/** La primera variante «-2», «-3»… que no choca con ninguna tarjeta. */
export function ramaSiguiente(rama: string, repo: string | null, tarjetas: TarjetaVista[]): string {
  const raiz = rama.replace(/-\d+$/, '');
  for (let n = 2; n < 100; n++) {
    const c = `${raiz}-${n}`;
    if (comprobarRama(c, repo, tarjetas).tipo === 'libre') return c;
  }
  return `${raiz}-${Date.now().toString(36)}`;
}

/** Cuerpo del primer «Trabajar»: la rama pedida al crear la tarjeta (guardada en su repo, sin worktree
 *  aún). Sin ella, el daemon arma la de la plantilla y un «Usar -2» se perdería. */
export function cuerpoTrabajar(t?: Pick<Tarjeta, 'repos'>): { repo?: string; rama?: string } {
  const r = t?.repos?.at(-1);
  if (!r || r.worktree || !r.rama) return {};
  return { repo: r.repo || undefined, rama: r.rama };
}
