// Configuración (P8 · Q-36): catálogo de ajustes con su clave en el yaml y su valor por defecto, tal como
// los define el daemon (internal/config y internal/workspace). Cada ajuste dice su defecto; los que el
// daemon ya sabe guardar por API (carpeta de contexto, memoria, reglas de permiso) se guardan al momento,
// el resto se lee aquí y se edita en el archivo hasta que exista la API (PENDIENTES-BACK § Zona 8).

export type Archivo = 'config' | 'workspace';

export interface Ajuste {
  clave: string; // ruta en el yaml: «permissions.wait_s»
  nombre: string;
  defecto: string; // cómo se lee el valor por defecto
  ayuda?: string;
}

export interface Seccion { id: string; nombre: string; archivo: Archivo; ajustes: Ajuste[] }

export const DESTRUCTIVOS_POR_DEFECTO = ['rm -rf', 'git push --force', 'git reset --hard', 'DROP', 'TRUNCATE'];
export const PLANTILLA_RAMA_POR_DEFECTO = '{tipo}/{slug}';
export const PIEZAS_RAMA = ['{tipo}', '{id}', '{slug}', '{titulo}', '{repo}'];

/** Pestaña Host: lo del daemon de esta máquina (<home>/config.yaml). */
export const SECCIONES_HOST: Seccion[] = [
  {
    id: 'daemon', nombre: 'Daemon', archivo: 'config', ajustes: [
      { clave: 'host', nombre: 'Nombre del host', defecto: 'el de la distro WSL o el de la máquina' },
      { clave: 'person', nombre: 'Persona', defecto: 'el usuario del sistema', ayuda: 'Autor por defecto de lo que se hace desde este host.' },
      { clave: 'log.level', nombre: 'Nivel de log', defecto: 'info' },
      { clave: 'closing.model', nombre: 'Modelo de cierre', defecto: 'haiku', ayuda: 'El que redacta el resumen al cerrar una tarjeta.' },
      { clave: 'prs.refresh_s', nombre: 'Refresco de PRs (s)', defecto: '180', ayuda: 'Cada cuánto se consulta GitHub en segundo plano (mínimo 30; -1 lo apaga).' },
      { clave: 'prs.max_per_cycle', nombre: 'PRs por ronda', defecto: '15', ayuda: 'Cuántas tarjetas o hilos se consultan como mucho en cada ronda.' },
      { clave: 'updates.check', nombre: 'Avisar de versiones nuevas', defecto: 'sí', ayuda: 'Una vez al día pregunta a GitHub por la última versión publicada y avisa en la Bandeja. Solo contacta con GitHub.' },
    ],
  },
  {
    id: 'red', nombre: 'Red', archivo: 'config', ajustes: [
      { clave: 'listen', nombre: 'Escucha en', defecto: '127.0.0.1:9810' },
      { clave: 'allow_network', nombre: 'Permitir red', defecto: 'no', ayuda: 'Con red, se entra con persona y contraseña (Cuenta).' },
      { clave: 'allowed_hosts', nombre: 'Hosts permitidos', defecto: 'solo localhost, *.localhost e IPs' },
      { clave: 'network_ip', nombre: 'IP de red local', defecto: 'la IP privada de la primera interfaz' },
    ],
  },
  {
    id: 'peers', nombre: 'Peers', archivo: 'config', ajustes: [
      { clave: 'peers.dir', nombre: 'Carpeta de anuncios', defecto: 'autodetectar (%USERPROFILE%\\.amnesia\\peers en WSL)' },
      { clave: 'peers.orchestrator', nombre: 'Orquestador', defecto: 'sí en Windows, no en Linux y macOS', ayuda: 'Uno por máquina: sigue a los demás hosts.' },
    ],
  },
  {
    id: 'agentes', nombre: 'Agentes y avisos', archivo: 'config', ajustes: [
      { clave: 'sensor.length_s', nombre: 'Comando largo desde', defecto: '30 s', ayuda: 'Al terminar uno así, la interfaz avisa.' },
      { clave: 'channel.max_per_hour', nombre: 'Avisos con texto por hora', defecto: '6', ayuda: 'El resto llega resumido en una línea.' },
      { clave: 'channel.max_tokens', nombre: 'Tope por entrega', defecto: '400 tokens' },
      { clave: 'channel.channels', nombre: 'Entrega inmediata (channels)', defecto: 'apagada' },
      { clave: 'threads.archive_days', nombre: 'Archivar hilos sin actividad', defecto: '14 días' },
    ],
  },
  {
    id: 'copias', nombre: 'Copias de datos', archivo: 'config', ajustes: [
      { clave: 'snapshots.max_per_env', nombre: 'Copias por entorno', defecto: '5' },
      { clave: 'snapshots.max_mb', nombre: 'Espacio por entorno', defecto: '2048 MB' },
    ],
  },
];

/** Pestaña Workspace: lo de cada workspace (<home>/workspaces/<nombre>.yaml). */
export const SECCIONES_WORKSPACE: Seccion[] = [
  { id: 'identidad', nombre: 'Identidad y repos', archivo: 'workspace', ajustes: [] },
  {
    id: 'ramas', nombre: 'Ramas y git', archivo: 'workspace', ajustes: [
      { clave: 'worktrees.branch', nombre: 'Plantilla de rama', defecto: PLANTILLA_RAMA_POR_DEFECTO },
      { clave: 'worktrees.default_base', nombre: 'Rama base por defecto', defecto: 'la rama actual del repo', ayuda: 'Cada tarjeta puede cambiarla.' },
      { clave: 'worktrees.path', nombre: 'Carpeta del worktree', defecto: '{repo}/.claude/worktrees/{slug}' },
      { clave: 'prs.qa_branch', nombre: 'Rama de QA', defecto: '«qa» si el repo la tiene', ayuda: 'Un PR fusionado en ella cuenta como «en QA».' },
    ],
  },
  {
    id: 'terminales', nombre: 'Terminales', archivo: 'workspace', ajustes: [
      { clave: 'model', nombre: 'Modelo de las sesiones', defecto: 'opusplan', ayuda: 'La tarjeta o la petición pueden fijar otro.' },
      { clave: 'cleanup.destroy_days', nombre: 'Destruir entornos de tarjetas hechas', defecto: 'a los 7 días', ayuda: 'Apagarlos es siempre; -1 = no destruir nunca.' },
    ],
  },
  {
    id: 'general', nombre: 'Terminal general', archivo: 'workspace', ajustes: [
      { clave: 'general_access', nombre: 'Qué puede hacer aquí el asistente', defecto: 'el del host (si no dice nada: todo)',
        ayuda: 'full: todo · delegate: pedir trabajo a sus hilos y ver el resultado · view: ver tableros y tarjetas · none: nada. Tú, desde la interfaz, no quedas limitado.' },
    ],
  },
  { id: 'permisos', nombre: 'Permisos', archivo: 'workspace', ajustes: [] },
  { id: 'contexto', nombre: 'Carpeta de contexto', archivo: 'workspace', ajustes: [] },
  { id: 'memoria', nombre: 'Memoria', archivo: 'workspace', ajustes: [] },
  {
    id: 'tablero', nombre: 'Tablero y cierre', archivo: 'workspace', ajustes: [
      { clave: 'closing.model', nombre: 'Modelo de cierre', defecto: 'el del daemon (haiku)' },
      { clave: 'closing.blocking', nombre: 'Cierre bloqueante', defecto: 'no', ayuda: 'Si sí, la tarjeta no pasa a hecho hasta tener el resumen.' },
    ],
  },
  { id: 'secrets', nombre: 'Secrets', archivo: 'workspace', ajustes: [] },
  {
    id: 'arena', nombre: 'Arena', archivo: 'workspace', ajustes: [
      { clave: 'ports.from', nombre: 'Puertos desde', defecto: 'sin rango propio' },
      { clave: 'ports.to', nombre: 'Puertos hasta', defecto: 'sin rango propio' },
    ],
  },
];

/** Plazo del hook de permisos (P8): 30 s · 60 s · 2 min · sin plazo (-1 = el agente pregunta en su terminal). */
export const PLAZOS_PERMISO: { s: number; nombre: string }[] = [
  { s: 30, nombre: '30 s' }, { s: 60, nombre: '60 s' }, { s: 120, nombre: '2 min' }, { s: -1, nombre: 'sin plazo' },
];

/** Ruta del archivo en el host según su sistema. */
export function rutaArchivo(archivo: Archivo, ws: string, plataforma = 'linux'): string {
  const home = plataforma === 'windows' ? '%LOCALAPPDATA%\\amnesia' : '~/.amnesia';
  const sep = plataforma === 'windows' ? '\\' : '/';
  return archivo === 'config' ? `${home}${sep}config.yaml` : `${home}${sep}workspaces${sep}${ws}.yaml`;
}

/** Las claves de una sección como yaml anidado: lo que «Ver en config.yaml» enseña. Lo que se conoce va con
 *  su valor y el defecto en comentario; lo que no, comentado con su defecto (copiarlo no deja claves vacías). */
export function yamlDe(secciones: Seccion[], valores: Record<string, string | undefined> = {}): string {
  const lineas: string[] = [];
  const abiertos: string[] = [];
  const claves = secciones.flatMap((s) => s.ajustes.map((a) => a.clave));
  const conValor = (prefijo: string) => claves.some((c) => c.startsWith(`${prefijo}.`) && valores[c]);
  for (const s of secciones) {
    for (const a of s.ajustes) {
      const partes = a.clave.split('.');
      const hoja = partes.pop()!;
      let comun = 0;
      while (comun < partes.length && abiertos[comun] === partes[comun]) comun++;
      abiertos.length = comun;
      for (let i = comun; i < partes.length; i++) {
        const pre = partes.slice(0, i + 1).join('.');
        lineas.push(`${'  '.repeat(i)}${conValor(pre) ? '' : '# '}${partes[i]}:`);
        abiertos.push(partes[i]);
      }
      const v = valores[a.clave];
      const sangria = '  '.repeat(partes.length);
      lineas.push(v ? `${sangria}${hoja}: ${v}  # por defecto: ${a.defecto}` : `${sangria}# ${hoja}: ${a.defecto}`);
    }
  }
  return lineas.join('\n');
}

// ---- Plantilla de rama: misma expansión que el daemon (workspace.Slug / expandir) ----

const PLEGADO: Record<string, string> = {
  á: 'a', à: 'a', ä: 'a', â: 'a', ã: 'a', å: 'a', é: 'e', è: 'e', ë: 'e', ê: 'e', í: 'i', ì: 'i', ï: 'i', î: 'i',
  ó: 'o', ò: 'o', ö: 'o', ô: 'o', õ: 'o', ú: 'u', ù: 'u', ü: 'u', û: 'u', ñ: 'n', ç: 'c', ß: 'ss',
};

export function slugify(s: string): string {
  const plano = [...s.toLowerCase()].map((c) => PLEGADO[c] ?? c).join('');
  return plano.replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '');
}

/** Slug de una tarjeta como lo arma el daemon: id + título, 48 caracteres como mucho. */
export function slugTarjeta(id: string, titulo: string): string {
  const s = slugify(`${id} ${titulo}`);
  return s.length > 48 ? s.slice(0, 48).replace(/^-+|-+$/g, '') : s;
}

/** La rama que saldría con `plantilla` para una tarjeta. */
export function expandirRama(plantilla: string, t: { id: string; titulo: string; repo?: string }, tipo = 'feature'): string {
  const slug = slugTarjeta(t.id, t.titulo);
  let titulo = slug.startsWith(slugify(t.id)) ? slug.slice(slugify(t.id).length).replace(/^-/, '') : slug;
  if (!titulo || !t.id) titulo = slug;
  return plantilla
    .replaceAll('{repo}', t.repo ?? '')
    .replaceAll('{slug}', slug)
    .replaceAll('{id}', slugify(t.id))
    .replaceAll('{titulo}', titulo)
    .replaceAll('{tipo}', tipo);
}

/** Problemas de una plantilla de rama: piezas desconocidas o caracteres que git no admite. */
export function problemaPlantilla(p: string): string {
  const t = p.trim();
  if (!t) return 'vacía: se usará la de por defecto';
  const raras = (t.match(/\{[^}]*\}/g) ?? []).filter((x) => !PIEZAS_RAMA.includes(x));
  if (raras.length) return `${raras.join(' ')} no es una pieza`;
  if (/[\s~^:?*[\\]|\.\.|\/\/|^\/|\/$|\.lock$/.test(t.replace(/\{[^}]*\}/g, 'x'))) return 'git no admite esa rama';
  return '';
}
