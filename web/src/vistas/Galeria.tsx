// Galería de componentes base (zona 1): todos los estados a la vista para revisar el sistema y para
// las capturas de la bitácora. Solo en desarrollo: se abre con `#galeria` en la URL.
import { For, Show, createSignal } from 'solid-js';
import { Boton, Casilla, Estado, Fila, Hoja, Campo, Menu, Pildora, type ItemMenu } from '../componentes/base';
import { avisos } from '../lib/avisos';
import { Glifo } from '../componentes/comunes';
import type { Columna } from '../lib/tipos';

const COLUMNAS: Columna[] = [
  { id: 'backlog', nombre: 'backlog' }, { id: 'por-hacer', nombre: 'por hacer' }, { id: 'en-curso', nombre: 'en curso', rol: 'in-progress' },
  { id: 'revision', nombre: 'revisión', rol: 'review' }, { id: 'hecho', nombre: 'hecho', rol: 'done' }, { id: 'descartada', nombre: 'descartada', rol: 'discarded' },
];

const TOKENS_FONDO = ['app', 'riel', 'panel', 'tarjeta', 'control', 'hover', 'activo', 'hondo', 'dock'];
const TOKENS_TEXTO = ['texto', 'texto-control', 'texto-2', 'texto-meta', 'texto-apagado'];
const SEMANTICOS = ['atencion', 'trabajando', 'ok', 'error', 'primario', 'otro'];

function Seccion(p: { titulo: string; nota?: string; children: any }) {
  return (
    <section style={{ display: 'flex', 'flex-direction': 'column', gap: '12px' }}>
      <header style={{ display: 'flex', 'align-items': 'baseline', gap: '10px', 'border-bottom': '1px solid var(--borde)', 'padding-bottom': '6px' }}>
        <span style={{ font: 'var(--t-base-fuerte)', color: 'var(--texto)' }}>{p.titulo}</span>
        <Show when={p.nota}><span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>{p.nota}</span></Show>
      </header>
      {p.children}
    </section>
  );
}
const Fila2 = (p: { children: any }) => <div style={{ display: 'flex', 'flex-wrap': 'wrap', gap: '10px', 'align-items': 'center' }}>{p.children}</div>;

export default function Galeria() {
  const [estado, setEstado] = createSignal('en-curso');
  const [menu, setMenu] = createSignal<HTMLElement | null>(null);
  const [hoja, setHoja] = createSignal(false);
  const [casillas, setCasillas] = createSignal<Record<number, boolean>>({ 0: true });
  const items: ItemMenu[] = [
    { texto: 'Seguir con claude', derecha: 't' }, { texto: 'Nueva subtarea…' }, { texto: 'Recordarme…' }, { texto: 'Fijar', derecha: '★' },
    { texto: 'Copiar amnesia open', derecha: '⌘C' }, { texto: 'Archivar…', separadorAntes: true }, { texto: 'Borrar rama y worktree…', destructivo: true },
  ];
  return (
    <div style={{ flex: '1', overflow: 'auto', padding: '24px 32px 48px', display: 'flex', 'flex-direction': 'column', gap: '28px', 'max-width': '1100px', color: 'var(--texto-2)', font: 'var(--t-base)' }}>
      <div>
        <h1 style={{ font: 'var(--t-titulo)', color: 'var(--texto)', margin: '0 0 4px' }}>Sistema visual v2 · zona 1</h1>
        <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>tokens.css · componentes.css · componentes/base</span>
      </div>

      <Seccion titulo="Fondos" nota="de más claro a más hondo según la capa">
        <Fila2>
          <For each={TOKENS_FONDO}>{(t) => (
            <div style={{ width: '104px' }}>
              <div style={{ height: '44px', 'border-radius': 'var(--r-control)', background: `var(--fondo-${t})`, border: '1px solid var(--borde-fuerte)' }} />
              <div style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)', 'margin-top': '4px' }}>--fondo-{t}</div>
            </div>
          )}</For>
        </Fila2>
      </Seccion>

      <Seccion titulo="Texto" nota="meta (#8a8a8e) es el mínimo para texto: 4.7:1 sobre panel">
        <div style={{ display: 'flex', gap: '24px', 'flex-wrap': 'wrap', padding: '12px 16px', background: 'var(--fondo-panel)', 'border-radius': 'var(--r-panel)' }}>
          <For each={TOKENS_TEXTO}>{(t) => <span style={{ color: `var(--${t})`, font: 'var(--t-base)' }}>--{t}</span>}</For>
          <span class="t-meta">cabecera de sección</span>
          <span style={{ font: 'var(--m-base)', color: 'var(--texto-2)' }}>feature/…pedidos-app</span>
          <span style={{ font: 'var(--m-meta)', color: 'var(--texto-meta)' }}>NUB-071 · 3/7</span>
        </div>
      </Seccion>

      <Seccion titulo="Semánticos" nota="base · texto · fondo al 14 %. Ámbar es el único color de atención.">
        <Fila2>
          <For each={SEMANTICOS}>{(s) => (
            <div style={{ display: 'flex', 'align-items': 'center', gap: '8px', padding: '6px 10px', 'border-radius': 'var(--r-control)', background: `var(--${s}-fondo)` }}>
              <span style={{ width: '10px', height: '10px', 'border-radius': '50%', background: `var(--${s})` }} />
              <span style={{ color: `var(--${s === 'primario' ? 'enlace' : `${s}-texto`})`, font: 'var(--t-control)' }}>--{s}</span>
            </div>
          )}</For>
        </Fila2>
        <Fila2>
          <For each={(['need', 'work', 'review', 'idle', 'done', 'fail', 'blocked', 'none'] as const)}>{(g) => (
            <span style={{ display: 'inline-flex', gap: '6px', 'align-items': 'center', font: 'var(--t-2)' }}><Glifo ag={g} tam={12} /> {g}</span>
          )}</For>
        </Fila2>
      </Seccion>

      <Seccion titulo="Botón" nota="28 px · radio 7 · una primaria por contenedor · destructivo relleno solo dentro de una confirmación">
        <Fila2>
          <Boton variante="primaria">Crear y abrir claude</Boton>
          <Boton variante="primaria" atajo="↵">Pasar a hecho</Boton>
          <Boton variante="secundaria">Devolver…</Boton>
          <Boton variante="secundaria" atajo="n">Nueva tarjeta</Boton>
          <Boton variante="plana">Cancelar</Boton>
          <Boton variante="destructiva">Rechazar</Boton>
          <Boton variante="destructiva-rellena">Borrar rama y worktree</Boton>
          <Boton variante="mas" title="Más acciones" />
        </Fila2>
        <Fila2>
          <Boton variante="primaria" disabled>Fusionar</Boton>
          <Boton variante="primaria" cargando="Creando…">Crear</Boton>
          <Boton variante="secundaria" noDisponible="El host está dormido: lo que ves es lo último que se sabía">Trabajar</Boton>
          <Boton variante="secundaria" pequeno>Decidir</Boton>
          <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>← deshabilitado 55 % · cargando en gerundio · no disponible con motivo (title) · pequeño 24</span>
        </Fila2>
      </Seccion>

      <Seccion titulo="Estado (columna)" nota="un solo componente para tablero, inspector, paleta y Nueva tarjeta; punto del rol solo si el tablero tiene roles">
        <Fila2>
          <Estado columnas={COLUMNAS} actual={estado()} onCambiar={(c) => setEstado(c.id)} onArchivar={() => avisos.avisar({ texto: 'Archivar… abriría la hoja', glifo: '›' })} />
          <Estado columnas={COLUMNAS} actual="revision" soloLectura />
          <Estado columnas={COLUMNAS} actual="hecho" pequeno soloLectura />
          <Estado columnas={COLUMNAS.map(({ rol: _r, ...c }) => c)} actual="en-curso" soloLectura />
          <span style={{ font: 'var(--t-2)', color: 'var(--texto-meta)' }}>← el último es un tablero sin roles: sin punto</span>
        </Fila2>
      </Seccion>

      <Seccion titulo="Píldora" nota="radio 4 · mono 11">
        <Fila2>
          <Pildora>v3</Pildora>
          <Pildora tono="atencion">checks 2/3</Pildora>
          <Pildora tono="trabajando">anotación</Pildora>
          <Pildora tono="ok">lista · :4703</Pildora>
          <Pildora tono="error">caída</Pildora>
          <Pildora tono="primario">nuevo</Pildora>
          <Pildora tono="otro">en revisión</Pildora>
          <Pildora sans>NUB</Pildora>
        </Fila2>
      </Seccion>

      <Seccion titulo="Fila de Lateral" nota="30 px · glifo · título · ID meta · seleccionada con --fondo-hover">
        <div style={{ width: '260px', background: 'var(--fondo-panel)', padding: '6px', 'border-radius': 'var(--r-panel)' }}>
          <Fila glifo={<Glifo ag="need" />} titulo="Card: Actualización de consultas de la app" meta="NUB-071" seleccionada />
          <Fila glifo={<Glifo ag="work" />} titulo="Descuentos por volumen en el carrito" meta="NUB-001" />
          <Fila glifo={<Glifo ag="none" />} titulo="Migrar colas a NATS" meta="NUB-059" />
          <Fila glifo={<Glifo ag="idle" />} titulo="Reintentos en pagos rechazados" meta="NUB-064" densa />
        </div>
      </Seccion>

      <Seccion titulo="Menú · Hoja · Toast" nota="menú 120 ms · hoja 150 ms · toast 8 s; ámbar solo para «interrumpe»">
        <Fila2>
          <Boton variante="mas" onClick={(e) => setMenu(menu() ? null : (e.currentTarget as HTMLElement))} aria-expanded={menu() ? 'true' : 'false'} />
          <Boton variante="secundaria" onClick={() => setHoja(true)}>Archivar…</Boton>
          <Boton variante="secundaria" onClick={() => avisos.avisar({ nivel: 'interrumpe', glifo: '●', clave: 'demo', texto: 'NUB-071 · claude #3 quiere ejecutar rm -rf dist/', accion: { texto: 'Decidir', onClick: () => {} } })}>Toast interrumpe</Boton>
          <Boton variante="secundaria" onClick={() => avisos.avisar({ glifo: '✓', texto: 'PR #412 creado → qa' })}>Toast info</Boton>
        </Fila2>
        <Show when={menu()}><Menu ancla={menu()!} items={items} onCerrar={() => setMenu(null)} /></Show>
        <Show when={hoja()}>
          <Hoja
            titulo="Archivar NUB-071" sub="Card: Actualización de consultas de la app · nimbo · bodega" onCerrar={() => setHoja(false)}
            efecto="Se respalda el worktree, se apaga la arena y se pliegan las terminales. Spec y bitácora se conservan."
            primaria={{ texto: 'Archivar', onClick: () => { setHoja(false); avisos.avisar({ glifo: '✓', texto: 'NUB-071 archivada · Restaurar desde Archivadas' }); } }}
          >
            <Campo etiqueta="Motivo" ayuda="Opcional. Queda en la bitácora con tu nombre y la hora."><input class="b-entrada" placeholder="p. ej. la reemplaza NUB-090" /></Campo>
            <Campo etiqueta="Rama" ayuda="La rama se conserva en el repo; solo se quita el worktree."><input class="b-entrada b-entrada--mono" value="feature/pedidos-app" readOnly /></Campo>
          </Hoja>
        </Show>
      </Seccion>

      <Seccion titulo="Casilla de spec" nota="16 px · hecha con autor·hora · «?» ámbar cuando cambió en vN y nadie la miró">
        <div style={{ display: 'flex', 'flex-direction': 'column', gap: '12px', width: '420px' }}>
          <For each={['Listado de consultas obsoletas con su columna rota', 'Consultas migradas sin cambiar la API pública', 'Tests de integración en verde (incluido el e2e de pagos)']}>{(t, i) => (
            <Casilla
              texto={t} estado={i() === 2 ? 'cambiada' : casillas()[i()] ? 'hecha' : 'pendiente'}
              meta={i() === 2 ? 'cambiada en v3' : casillas()[i()] ? 'agente · lun 11:20' : undefined}
              onClick={() => setCasillas((c) => ({ ...c, [i()]: !c[i()] }))}
            />
          )}</For>
        </div>
      </Seccion>

      <Seccion titulo="Franja · Segmentado · Chip · Interruptor">
        <div class="b-franja" style={{ 'border-radius': 'var(--r-control)' }}>
          <span style={{ color: 'var(--atencion)', font: 'var(--m-meta)' }}>●</span>
          <span class="b-franja__texto">«rm -rf dist/» pide permiso · 20 s · 1 de 1</span>
          <Boton variante="primaria" pequeno>Decidir</Boton>
        </div>
        <Fila2>
          <div class="b-segmentado" role="tablist">
            <button class="b-segmentado__item" role="tab" aria-selected="true">Terminal <Pildora>2</Pildora></button>
            <button class="b-segmentado__item" role="tab">Archivos</button>
            <button class="b-segmentado__item" role="tab">Git <Pildora>6</Pildora></button>
            <button class="b-segmentado__item" role="tab">PR <span style={{ font: 'var(--m-meta)' }}>#412</span></button>
          </div>
          <button class="b-chip" aria-pressed="true">todas</button>
          <button class="b-chip">mías</button>
          <button class="b-chip"><span style={{ color: 'var(--atencion)' }}>●</span> te necesitan <Pildora tono="atencion">2</Pildora></button>
          <button class="b-interruptor" role="switch" aria-checked="true" aria-label="Hereda el contexto" />
          <button class="b-interruptor" role="switch" aria-checked="false" aria-label="Sin contexto" />
        </Fila2>
      </Seccion>

      <Seccion titulo="Lo vacío se escribe" nota="nunca «—», «0/0» ni fechas cero">
        <Fila2>
          <span class="b-vacio">sin PR</span><span class="b-vacio">sin arena</span><span class="b-vacio">sin sesión</span><span class="b-vacio">sin casillas</span>
          <span class="b-vacio">dormido · visto hace 3 h · lo que ves es lo último que se sabía</span>
        </Fila2>
      </Seccion>
    </div>
  );
}
