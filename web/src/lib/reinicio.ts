// Reiniciar un daemon (el propio o uno vinculado, por /h/<host>/) y esperar a que vuelva: lo aplica todo lo
// que config.yaml solo lee al arrancar. Lo usan la Bienvenida y «Reiniciar ahora» de Configuración (V7).
import { api } from './api';

const dormir = (ms: number) => new Promise((ok) => setTimeout(ok, ms));

/** Pide el reinicio y resuelve cuando /healthz responde con otro `inicio` (hasta ~30 s). */
export async function reiniciarYEsperar(host = '', intentos = 60, cada = 500): Promise<void> {
  const antes = (await api.salud(host).catch(() => undefined))?.inicio;
  await api.reiniciarDaemon(host);
  for (let i = 0; i < intentos; i++) {
    await dormir(cada);
    const s = await api.salud(host).catch(() => undefined);
    if (s?.ok && s.inicio && s.inicio !== antes) return;
  }
  throw new Error('amnesia no volvió en 30 s: recarga la página');
}
