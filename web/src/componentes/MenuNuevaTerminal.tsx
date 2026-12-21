// «+ ▾» (P5, Q-24): qué abrir (shell · claude · opencode · terminal externa) y dónde (worktree de la
// tarjeta · workspace · repo · «~»). Por defecto, el worktree de la tarjeta o el workspace activo. En la
// Terminal general claude y opencode abren sueltos (su CLI con su config, sin hilo); en la tarjeta, su
// sesión. Lo que el daemon aún no sabe abrir sale deshabilitado con su motivo.
import { For, Show, createMemo, createResource, createSignal } from 'solid-js';
import Flotante from './base/Flotante';
import { api, type PerfilShell } from '../lib/api';
import { datos, type Workspace, nombreHost } from '../lib/datos';
import { estado } from '../lib/ui';

export interface TerminalAbierta { host: string; terminal: string; nombre: string }

interface Lugar { clave: string; host: string; texto: string; glifo: string; dir?: string; ws?: Workspace; worktree?: boolean; titulo?: boolean }
interface Opcion { texto: string; glifo: string; derecha?: string; motivo?: string; abrir?: () => Promise<TerminalAbierta | void> }

export interface PropsMenuNuevaTerminal {
  ancla: HTMLElement;
  onCerrar: () => void;
  onAbierta: (t: TerminalAbierta) => void;
  onError: (msg: string) => void;
  /** En una tarjeta: su worktree es el lugar por defecto. */
  tarjeta?: { host: string; tablero: string; id: string; ws: string; repo?: string; agenteVivo: boolean; trabajar: () => Promise<void> };
}

const base = (ruta: string) => ruta.split('/').filter(Boolean).pop() || ruta;
const rutaRepo = (w: Workspace, r: string) => (r.startsWith('/') ? r : `${w.raiz.replace(/\/+$/, '')}/${r}`);

export default function MenuNuevaTerminal(p: PropsMenuNuevaTerminal) {
  const propio = () => p.tarjeta?.host ?? datos.hostPropio();
  const wsActivo = createMemo(() => {
    const clave = p.tarjeta?.ws ?? estado.ui.ws;
    return datos.workspaces().find((w) => w.clave === clave && w.raiz && (!p.tarjeta || w.host === p.tarjeta.host));
  });
  // En la tarjeta: su worktree, su workspace y «~» de su host. En la Terminal general: cada host despierto (el
  // propio primero) con su «~», sus workspaces y los repos del workspace activo.
  // Un entorno vinculado de solo ver no abre terminales.
  const hosts = () => (p.tarjeta ? [p.tarjeta.host] : datos.foto.hosts.filter((h) => h.estado === 'despierto' && h.alcance !== 'view')
    .sort((a, b) => Number(b.propio) - Number(a.propio) || a.host.localeCompare(b.host)).map((h) => h.host));
  const distro = (h: string) => nombreHost(h);

  const lugares = createMemo<Lugar[]>(() => {
    const out: Lugar[] = [];
    const varios = hosts().length > 1;
    for (const h of hosts()) {
      if (varios) out.push({ clave: `h:${h}`, host: h, texto: distro(h), glifo: '', titulo: true });
      if (p.tarjeta) out.push({ clave: 'wt', host: h, texto: `${p.tarjeta.repo ?? p.tarjeta.id} · worktree`, glifo: '▦', worktree: true });
      const wss = datos.workspaces().filter((w) => w.host === h && w.raiz);
      for (const w of p.tarjeta ? wss.filter((x) => x === wsActivo()) : wss) {
        out.push({ clave: `ws:${h}:${w.nombre}`, host: h, texto: w.nombre, glifo: '▣', dir: w.raiz, ws: w });
        if (!p.tarjeta && w === wsActivo()) {
          for (const r of w.repos) out.push({ clave: `repo:${h}:${rutaRepo(w, r)}`, host: h, texto: `  ${base(r)}`, glifo: '', dir: rutaRepo(w, r), ws: w });
        }
      }
      out.push({ clave: `~:${h}`, host: h, texto: '~', glifo: '' });
    }
    return out;
  });
  const elegibles = () => lugares().filter((l) => !l.titulo);
  const [donde, setDonde] = createSignal(p.tarjeta ? 'wt' : wsActivo() ? `ws:${wsActivo()!.host}:${wsActivo()!.nombre}` : `~:${propio()}`);
  const lugar = () => elegibles().find((l) => l.clave === donde()) ?? elegibles()[0];
  const host = () => lugar()?.host ?? propio();

  const [perfiles] = createResource(() => host(), (h) => api.perfiles(h).then((r) => r.shells).catch(() => [] as PerfilShell[]));
  const defecto = () => perfiles()?.find((s) => s.defecto);

  const shell = (s?: PerfilShell) => async (): Promise<TerminalAbierta> => {
    const l = lugar();
    const t = l.worktree && p.tarjeta
      ? await api.abrirShellTarjeta(p.tarjeta.host, p.tarjeta.tablero, p.tarjeta.id)
      : await api.abrirShell(host(), l.dir, s?.nombre);
    return { host: host(), terminal: t.id, nombre: s?.nombre ?? base(t.cmd?.[0] ?? 'shell') };
  };

  // claude/opencode sueltos: la CLI tal cual, con su propia config, en la carpeta elegida (sin hilo ni sesión).
  const suelto = (agente: 'claude' | 'opencode') => async (): Promise<TerminalAbierta> => {
    const t = await api.abrirAgenteSuelto(host(), agente, lugar().dir);
    return { host: host(), terminal: t.id, nombre: agente };
  };

  const opciones = createMemo<Opcion[]>(() => {
    const l = lugar();
    const shellOp: Opcion = { texto: 'Shell', glifo: '>', derecha: defecto()?.nombre ?? '', abrir: shell(l.worktree ? undefined : defecto()) };
    const externa: Opcion = { texto: 'Terminal externa', glifo: '↗', motivo: 'Aún no: el daemon no abre la carpeta en una terminal externa.' };
    // Terminal general: aparte del tablero y de los hilos. Nada de lo que abre crea un hilo ni una sesión.
    if (!p.tarjeta) {
      return [shellOp, { texto: 'claude', glifo: '◐', abrir: suelto('claude') }, { texto: 'opencode', glifo: '◐', abrir: suelto('opencode') }, externa];
    }
    const claude: Opcion = { texto: 'claude', glifo: '◐' };
    if (l.worktree) {
      if (p.tarjeta.agenteVivo) claude.motivo = 'Esta tarjeta ya tiene su claude abierto: el daemon abre uno por tarjeta.';
      else { const tj = p.tarjeta; claude.abrir = async () => { await tj.trabajar(); }; claude.derecha = 't'; }
    } else if (l.ws && l.dir === l.ws.raiz) {
      const w = l.ws;
      claude.abrir = async () => {
        const r = await api.sesionWorkspace(host(), w.nombre);
        return { host: host(), terminal: r.terminal, nombre: 'claude' };
      };
    } else {
      claude.motivo = 'claude se abre en el worktree de la tarjeta o en su workspace.';
    }
    const opencode: Opcion = { texto: 'opencode', glifo: '◐', motivo: 'En una tarjeta, usa «Seguir con…».' };
    return [shellOp, claude, opencode, externa];
  });
  // Otras shells del host (bash, fish…): solo donde se puede elegir el perfil (fuera del worktree).
  const otras = () => (lugar().worktree ? [] : (perfiles() ?? []).filter((s) => !s.defecto));

  async function elegir(o: Opcion) {
    if (!o.abrir) return;
    p.onCerrar();
    try {
      const t = await o.abrir();
      if (t) p.onAbierta(t);
    } catch (e) { p.onError(e instanceof Error ? e.message : String(e)); }
  }

  const Item = (o: Opcion) => (
    <button type="button" class="b-menu__item" aria-disabled={o.abrir ? undefined : 'true'} title={o.motivo}
      data-abrir={o.texto} onClick={() => void elegir(o)}>
      <span class="b-menu__glifo" style={{ color: o.glifo === '◐' ? 'var(--trabajando)' : 'var(--texto-meta)' }}>{o.glifo}</span>
      <span class="b-menu__texto">{o.texto}</span>
      <Show when={o.derecha}><span class="b-menu__derecha">{o.derecha}</span></Show>
    </button>
  );

  return (
    <Flotante ancla={p.ancla} onCerrar={p.onCerrar} ancho={250} data-flotante="nueva-terminal">
      <div class="b-menu__titulo t-meta">Nueva terminal</div>
      <For each={opciones()}>{(o) => Item(o)}</For>
      <Show when={otras().length}>
        <For each={otras()}>{(s) => Item({ texto: `Shell · ${s.nombre}`, glifo: '>', abrir: shell(s) })}</For>
      </Show>
      <div class="b-menu__separador" role="separator" />
      <div class="b-menu__titulo t-meta">Dónde</div>
      <For each={lugares()}>{(l) => l.titulo ? (
        <div class="t-meta" style={{ padding: '6px 10px 2px 32px', color: 'var(--texto-meta)' }}>{l.texto}</div>
      ) : (
        <button type="button" class="b-menu__item" data-donde={l.clave} title={l.dir ?? (l.worktree ? 'El worktree de la tarjeta' : 'Tu carpeta personal')}
          onClick={() => setDonde(l.clave)}>
          <span class="b-menu__check">{l.clave === donde() ? '✓' : ''}</span>
          <span class="b-menu__glifo" style={{ color: 'var(--texto-meta)' }}>{l.glifo}</span>
          <span class="b-menu__texto" style={{ 'white-space': 'pre' }}>{l.texto}</span>
        </button>
      )}</For>
    </Flotante>
  );
}
