// Adónde llevan las rutas y los commits que se pinchan en una terminal: a las pestañas Archivos y Git de la
// tarjeta o del hilo que la muestra. `mostrar` cambia de pestaña (cada vista guarda la suya a su manera).
import type { RefSup } from './api';
import { modeloDe } from './archivos';
import type { DestinoEnlaces } from './enlaces';
import { irGit } from './irgit';
import { claveTarjeta } from './ui';

export function destinoDe(ref: RefSup, mostrar: (superficie: 'files' | 'git') => void): DestinoEnlaces {
  const clave = (ref.hilo ? 'hilo:' : '') + claveTarjeta(ref);
  return {
    abrirArchivo(ruta, linea) {
      mostrar('files');
      void modeloDe(ref).abrirDesdeTerminal(ruta, linea);
    },
    abrirCommit(hash) {
      irGit.pedir({ tarjeta: clave, commits: [hash] });
      mostrar('git');
    },
  };
}
