// Interfaces web de la tarjeta abierta: el daemon detecta los servidores HTML que
// escuchan desde sus terminales, su worktree o su puerto reservado. Se consultan
// cada pocos segundos mientras la tarjeta está a la vista; sin ninguna, no hay
// «navegador al lado».
import { createEffect, createMemo, createRoot, createSignal, onCleanup } from 'solid-js';
import { api, type InterfazWeb } from './api';
import { abierta } from './abierta';
import { estado, claveTarjeta } from './ui';

const CADA_MS = 4000;

function crear() {
  const { ui } = estado;
  const [detectadas, setDetectadas] = createSignal<{ tarjeta: string; lista: InterfazWeb[] } | null>(null);
  const [elegidas, setElegidas] = createSignal<Record<string, string>>({});
  const clave = () => (ui.vista === 'card' && ui.cur ? claveTarjeta(ui.cur) : '');

  createEffect(() => {
    const k = clave(), c = ui.cur;
    if (!k || !c) return;
    let vivo = true;
    const pedir = () => {
      if (document.visibilityState !== 'visible') return;
      api.interfaces(c.host, c.tablero, c.id)
        // Un daemon viejo no tiene la ruta: sólo cuenta el entorno registrado.
        .catch(() => (abierta.detalle()?.entorno?.url ? [{ url: abierta.detalle()!.entorno!.url!, origen: 'entorno' as const }] : []))
        .then((lista) => { if (vivo) setDetectadas({ tarjeta: k, lista }); });
    };
    pedir();
    const t = setInterval(pedir, CADA_MS);
    document.addEventListener('visibilitychange', pedir);
    onCleanup(() => { vivo = false; clearInterval(t); document.removeEventListener('visibilitychange', pedir); });
  });

  const lista = createMemo<InterfazWeb[]>(() => {
    const d = detectadas();
    return d && d.tarjeta === clave() ? d.lista : [];
  }, [], { equals: (a, b) => a.length === b.length && a.every((x, i) => x.url === b[i].url && x.titulo === b[i].titulo) });
  // La elegida por tarjeta; si se apagó, la primera que quede.
  const actual = () => {
    const ls = lista(), u = elegidas()[clave()];
    return ls.find((i) => i.url === u) ?? ls[0];
  };
  const elegir = (url: string) => setElegidas({ ...elegidas(), [clave()]: url });
  return { lista, actual, elegir };
}

export const interfaces = createRoot(crear);
