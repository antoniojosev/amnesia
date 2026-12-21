// Hoja Añadir repo (v2 · S04 sobre Hoja/Campo): clonar una URL o registrar un checkout que ya está bajo la raíz del workspace.
// "Desde GitHub" (lista de la org con selección múltiple) no tiene backend: queda con su estado vacío.
import { For, Show, createMemo, createResource, createSignal } from 'solid-js';
import { api } from '../lib/api';
import { datos } from '../lib/datos';
import { estado } from '../lib/ui';
import { Icono } from '../componentes/comunes';
import Hoja, { Campo } from '../componentes/base/Hoja';
import { Chip } from '../componentes/base';
import { textoError } from '../vistas/partes/acciones';

type Modo = 'gh' | 'url' | 'local';
const MODOS: [Modo, string][] = [['gh', 'Desde GitHub'], ['url', 'Clonar URL'], ['local', 'Carpeta local']];

/** Nombre de carpeta que deduce el daemon de una url de clonado (mismo criterio que workspace.NombreDeURL). */
function nombreDeURL(u: string): string {
  const t = u.trim().replace(/\/+$/, '').replace(/\.git$/, '');
  return t.slice(Math.max(t.lastIndexOf('/'), t.lastIndexOf(':')) + 1);
}

export default function AnadirRepo() {
  const { ui, setUi } = estado;
  const ws = createMemo(() => datos.workspaces().find((w) => w.clave === ui.ws) ?? datos.workspaces()[0]);
  const [modo, setModo] = createSignal<Modo>('url');
  const [papel, setPapel] = createSignal<'trabajo' | 'contexto'>(ui.anadirRepo?.papel ?? 'trabajo');
  const [url, setUrl] = createSignal('');
  const [nombre, setNombre] = createSignal('');
  const [carpeta, setCarpeta] = createSignal('');
  const [err, setErr] = createSignal('');
  const [ocupado, setOcupado] = createSignal(false);

  // Checkouts que ya hay bajo la raíz y aún no están en el workspace.
  const [sueltos] = createResource(() => (ws() && ws()!.raiz ? { h: ws()!.host, r: ws()!.raiz } : undefined), async (k) => {
    try { return (await api.sugerirRepos(k.h, k.r)).repos; } catch { return []; }
  });
  const libres = () => (sueltos() ?? []).filter((r) => !ws()!.repos.includes(r) && !ws()!.contexto.includes(r));

  const deducido = () => nombreDeURL(url());
  const destino = () => nombre().trim() || deducido();
  const cerrar = () => setUi('anadirRepo', null);
  const identidad = () => (ws()?.identidadPropia ? 'identidad del host' : 'identidad compartida');

  const valido = () => (modo() === 'url' ? url().trim() !== '' : modo() === 'local' ? carpeta().trim() !== '' : false);
  const anadir = async () => {
    const w = ws();
    if (!w || ocupado() || !valido()) return;
    setErr(''); setOcupado(true);
    try {
      const cuerpo = modo() === 'url'
        ? { url: url().trim(), nombre: nombre().trim() || undefined, papel: papel() }
        : { carpeta: carpeta().trim(), papel: papel() };
      await api.anadirRepo(w.host, w.nombre, cuerpo);
      const repo = modo() === 'url' ? destino() : carpeta().trim().split('/').filter(Boolean).pop()!;
      datos.repoAnadido(w.host, w.nombre, repo, papel());
      if (ui.anadirRepo?.desdeTarjeta && papel() === 'trabajo') setUi('repoNuevo', { ws: w.clave, repo });
      cerrar();
    } catch (e) { setErr(textoError(e)); } finally { setOcupado(false); }
  };

  const pie = () => {
    if (err()) return <span class="h-error" title={err()}>{err()}</span>;
    if (ocupado()) return modo() === 'url' ? 'Clonando… puede tardar unos minutos (máx. 5).' : 'Registrando…';
    if (modo() === 'url') return `Se clona en ${ws()?.raiz ?? ''}/ con git, sin pedir credenciales.`;
    if (modo() === 'local') return 'La carpeta se registra tal cual; nada se mueve.';
    return '';
  };
  const alEnter = (e: KeyboardEvent) => { if (e.key === 'Enter') void anadir(); };
  const PAPELES = [['trabajo', 'Repo de trabajo', 'Tiene tarjetas, ramas y worktrees. Aparece en la barra lateral.'], ['contexto', 'Solo contexto', 'El agente lo lee; no se crean tarjetas ni ramas.']] as const;

  return (
    <Hoja data-hoja="anadir-repo" ancho="ancha" titulo="Añadir repo" sub={ws() ? `a ${ws()!.nombre} · ${identidad()}` : undefined}
      onCerrar={cerrar} bloqueada={ocupado()} efecto={pie()}
      primaria={modo() === 'gh' ? undefined : {
        texto: modo() === 'url' ? 'Clonar y añadir' : 'Añadir', onClick: () => void anadir(), cargando: ocupado() && (modo() === 'url' ? 'Clonando' : 'Añadiendo'), deshabilitada: !valido(),
      }}>
      <div class="b-segmentado h-modos" role="tablist" aria-label="Cómo añadirlo">
        <For each={MODOS}>{([k, label]) => (
          <button type="button" role="tab" class="b-segmentado__item" aria-selected={modo() === k ? 'true' : 'false'} disabled={ocupado()} onClick={() => { setModo(k); setErr(''); }}>{label}</button>
        )}</For>
      </div>

      <Show when={modo() === 'gh'}>
        <div class="h-pila">
          <div class="b-entrada h-linea">
            <Icono nombre="search" tam={13} tinte=".62" />
            <input disabled aria-label="Buscar en GitHub" placeholder="Buscar en GitHub…" class="h-sin-borde" />
          </div>
          <div class="b-vacio b-vacio--centro">
            Listar los repos de GitHub aún no está disponible en este daemon.
            <span class="h-nota">Usa «Clonar URL» o «Carpeta local».</span>
          </div>
        </div>
      </Show>

      <Show when={modo() === 'url'}>
        <Campo etiqueta="URL" for="ar-url">
          <input id="ar-url" class="b-entrada b-entrada--mono" value={url()} onInput={(e) => setUrl(e.currentTarget.value)} onKeyDown={alEnter}
            placeholder="git@github.com:org/repo.git" />
        </Campo>
        <Campo etiqueta="Carpeta" for="ar-nombre" ayuda="Si la carpeta ya existe no se toca: amnesia nunca pisa un checkout.">
          <div class="b-entrada h-prefijo">
            <span class="h-prefijo__fijo">{ws()?.raiz}/</span>
            <input id="ar-nombre" value={nombre()} onInput={(e) => setNombre(e.currentTarget.value)} placeholder={deducido() || 'nombre-del-repo'} />
          </div>
        </Campo>
      </Show>

      <Show when={modo() === 'local'}>
        <Campo etiqueta="Carpeta" for="ar-carpeta" ayuda={<>
          Debe ser un repositorio git directamente bajo la raíz del workspace. Amnesia no mueve la carpeta.
          <Show when={!sueltos.loading && libres().length === 0}> No hay otros repos git sin registrar en esa raíz.</Show>
        </>}>
          <div class="h-pila">
            <div class="b-entrada h-prefijo">
              <span class="h-prefijo__fijo">{ws()?.raiz}/</span>
              <input id="ar-carpeta" value={carpeta()} onInput={(e) => setCarpeta(e.currentTarget.value)} onKeyDown={alEnter} placeholder="nombre-de-la-carpeta" />
            </div>
            <Show when={libres().length > 0}>
              <div class="h-chips" role="group" aria-label="Repos sin registrar">
                <For each={libres()}>{(r) => <Chip mono activo={carpeta() === r} disabled={ocupado()} onClick={() => setCarpeta(r)}>{r}</Chip>}</For>
              </div>
            </Show>
          </div>
        </Campo>
      </Show>

      <Campo etiqueta="Papel">
        <div class="h-opciones h-opciones--fila" role="group" aria-label="Papel">
          <For each={PAPELES}>{([k, label, hint]) => (
            <button type="button" class="h-opcion" aria-pressed={papel() === k ? 'true' : 'false'} disabled={ocupado()} onClick={() => setPapel(k)}>
              <span class="h-opcion__titulo">{label}</span>
              <span class="h-opcion__meta">{hint}</span>
            </button>
          )}</For>
        </div>
      </Campo>
    </Hoja>
  );
}
