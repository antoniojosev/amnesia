// Quién usa la app (la persona del daemon local) y en qué host, pedido una vez.
import { createResource, createRoot } from 'solid-js';
import { api } from './api';

export const yo = createRoot(() => {
  const [r] = createResource(() => api.yo().catch(() => ({ persona: '', host: '', persona_por_defecto: false })));
  return Object.assign(() => r()?.persona ?? '', {
    host: () => r()?.host ?? '',
    /** Nadie eligió la persona: es el usuario del sistema (la Bienvenida ofrece cambiarla). */
    porDefecto: () => !!r()?.persona_por_defecto,
  });
});
