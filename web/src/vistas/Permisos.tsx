// Vista de permisos (H29: el único sitio de las reglas «siempre»; Configuración enlaza aquí): lo que los agentes esperan que decidas y las reglas «siempre» vivas, por
// workspace y, dentro de cada uno, por terminal; más qué comandos preguntan siempre en ese
// workspace. Las reglas valen solo para su sesión y mueren con ella; aquí se pueden retirar antes.
import { For, Show, createMemo, createSignal } from 'solid-js';
import { datos, hace } from '../lib/datos';
import { permisos, type PermisoVista, type ReglaVista } from '../lib/permisos';
import { nombre, terminales } from '../lib/terminales';
import { Boton } from '../componentes/base';

interface GrupoTerminal { terminal: string; titulo: string; pendientes: PermisoVista[]; reglas: ReglaVista[] }
interface GrupoWs { clave: string; host: string; workspace: string; destructivos: string[]; terminales: GrupoTerminal[]; total: number }

const primeraLinea = (s: string) => (s.split('\n').find((l) => l.trim()) ?? '').slice(0, 140);

export default function Permisos() {
  const [error, setError] = createSignal('');
  const grupos = createMemo<GrupoWs[]>(() => {
    const mapa = new Map<string, GrupoWs>();
    const dar = (host: string, workspace: string): GrupoWs => {
      const clave = `${host}\0${workspace}`;
      let g = mapa.get(clave);
      if (!g) {
        g = { clave, host, workspace, destructivos: permisos.destructivos(host, workspace), terminales: [], total: 0 };
        mapa.set(clave, g);
      }
      return g;
    };
    const terminal = (g: GrupoWs, id: string): GrupoTerminal => {
      let t = g.terminales.find((x) => x.terminal === id);
      if (!t) {
        const viva = terminales.lista().find((x) => x.host === g.host && x.id === id);
        t = { terminal: id, titulo: id ? (viva ? `${nombre(viva)} · ${id}` : id) : 'sin terminal', pendientes: [], reglas: [] };
        g.terminales.push(t);
      }
      return t;
    };
    // Todos los workspaces de los hosts despiertos salen, para ver qué destructivos rigen en cada uno.
    for (const w of datos.workspaces()) if (w.hostEstado === 'despierto') dar(w.host, w.nombre);
    for (const p of permisos.pendientes()) { const g = dar(p.host, p.workspace ?? ''); terminal(g, p.terminal ?? '').pendientes.push(p); g.total++; }
    for (const r of permisos.reglas()) { const g = dar(r.host, r.workspace ?? ''); terminal(g, r.terminal ?? '').reglas.push(r); g.total++; }
    return [...mapa.values()].sort((a, b) => b.total - a.total || a.workspace.localeCompare(b.workspace));
  });
  const hayAlgo = createMemo(() => permisos.pendientes().length + permisos.reglas().length > 0);

  async function quitar(r: ReglaVista) {
    setError('');
    try { await permisos.quitarRegla(r); } catch (e) { setError(e instanceof Error ? e.message : 'no se pudo quitar la regla'); }
  }

  return (
    <div data-vista-permisos class="pm-vista">
      <div class="pm-cabeza">
        <h1 class="pm-cabeza__titulo" style={{ margin: '0' }}>Permisos de los agentes</h1>
        <span class="pm-cabeza__sub">
          Cuando un agente va a pedirte permiso y tienes amnesia abierta, lo decides aquí en vez de en su terminal.
          «Siempre» vale para una herramienta y solo en esa sesión: muere con ella. Lo destructivo pregunta siempre.
        </span>
      </div>
      <Show when={error()}><div role="alert" class="h-aviso h-aviso--error">{error()}</div></Show>
      <Show when={!hayAlgo()}>
        <div data-sin-permisos class="b-vacio">Ningún agente espera una decisión y no hay reglas «siempre» vivas.</div>
      </Show>
      <For each={grupos()}>{(g) => (
        <section data-permisos-ws={g.workspace || '-'} class="pm-ws">
          <div class="pm-ws__cabeza">
            <h2 class="pm-ws__nombre" style={{ margin: '0' }}>{g.workspace || 'Sin workspace'}</h2>
            <span class="pm-ws__host">{g.host}</span>
          </div>
          <div class="h-chips">
            <span class="t-meta">Siempre preguntan</span>
            <For each={g.destructivos}>{(d) => <code data-destructivo-ws class="cfg-ficha cfg-ficha--atencion">{d}</code>}</For>
          </div>
          <For each={g.terminales}>{(t) => (
            <div data-permisos-terminal={t.terminal} class="pm-terminal">
              <span class="pm-terminal__titulo">{t.titulo}</span>
              <For each={t.pendientes}>{(p) => (
                <div data-pendiente={p.id} class="pm-fila">
                  <span class="t-meta pm-etiqueta--espera">espera</span>
                  <span class="pm-fila__que">{p.herramienta}</span>
                  <span class="pm-fila__detalle">{primeraLinea(p.detalle)}</span>
                  <Boton pequeno variante="primaria" data-ver-pendiente onClick={() => permisos.mostrar(p.id)}>Decidir</Boton>
                </div>
              )}</For>
              <For each={t.reglas}>{(r) => (
                <div data-regla={r.id} class="pm-fila">
                  <span class="t-meta pm-etiqueta--siempre">siempre</span>
                  <span class="pm-fila__que">{r.herramienta}</span>
                  <span class="pm-fila__meta">{r.tipo === 'contexto' ? 'cualquier terminal' : `sesión ${r.sesion.slice(0, 8)}`} · {hace(r.desde)}</span>
                  <Boton pequeno variante="destructiva" data-quitar-regla onClick={() => void quitar(r)}>Quitar</Boton>
                </div>
              )}</For>
            </div>
          )}</For>
        </section>
      )}</For>
    </div>
  );
}
