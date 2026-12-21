// Spec · Bitácora · Arena (Q-21): píldoras junto al segmentado que se abren «al lado». Con ≥ 1600 px de
// centro parten la vista con la superficie activa (56/44); por debajo, la sustituyen.
import { createSignal } from 'solid-js';
import { estado, type Superficie } from './ui';

export const ANCHO_AL_LADO = 1600;
export type Secundaria = 'spec' | 'log' | 'nav';
export const esSecundaria = (s: Superficie): s is Secundaria => s === 'spec' || s === 'log' || s === 'nav';

/** Ancho del centro de la vista Tarjeta; lo mide la propia vista. */
export const [anchoCentro, setAnchoCentro] = createSignal(0);
export const alLado = () => anchoCentro() >= ANCHO_AL_LADO;

export function abrirSuperficie(s: Superficie) {
  const { ui, setUi } = estado;
  if (!esSecundaria(s)) { setUi('superficie', s); return; }
  if (alLado()) {
    setUi({ lado: ui.lado === s ? null : s, ...(esSecundaria(ui.superficie) ? { superficie: 'terminal' as Superficie } : {}) });
  } else {
    setUi({ superficie: s, lado: null });
  }
}

export function cerrarSecundaria(s: Secundaria) {
  const { ui, setUi } = estado;
  if (ui.lado === s) setUi('lado', null);
  if (ui.superficie === s) setUi('superficie', 'terminal');
}
