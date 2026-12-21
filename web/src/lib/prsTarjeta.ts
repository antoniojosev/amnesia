// PRs de la tarjeta abierta o seleccionada (H05 · H45 · H07): una sola fuente para la cuenta del segmento PR,
// la celda PR del Inspector y el repo deducido de la cabecera. La fuente es la lista en vivo del daemon (que
// deduce el repo por la rama); si el daemon no la da, se cae a repos[].prs del detalle (solo números).
import { createMemo, createResource, createRoot } from 'solid-js';
import { abierta } from './abierta';
import { prs, type Decision, type EstadoChecks } from './prs';

export interface PRCorto { repo: string; numero: number; base: string; estado?: string; decision?: Decision; checks?: EstadoChecks; actualizado?: string }

const corto = (repo: string) => repo.split('/').filter(Boolean).pop() ?? '';

function crear() {
  // Se vuelve a pedir al cambiar de tarjeta o cuando cambian los PRs que guarda la tarjeta.
  const clave = createMemo(() => {
    const r = abierta.ref();
    if (!r) return undefined;
    const firma = JSON.stringify((abierta.detalle.latest?.repos ?? []).map((x) => x.prs ?? null));
    return `${r.host}\0${r.tablero}\0${r.id}\0${firma}`;
  });
  const [lista] = createResource(clave, async (k) => {
    const [host, tablero, id] = k.split('\0');
    const res = await prs.lista({ tipo: 'tarjeta', host, tablero, id }).catch(() => ({ prs: [], avisos: [] as string[] }));
    return { k: `${host}\0${tablero}\0${id}`, ...res };
  });
  const propia = () => {
    const r = abierta.ref(), l = lista.latest;
    return r && l && l.k === `${r.host}\0${r.tablero}\0${r.id}` ? l : undefined;
  };

  /** Del daemon si los conoce; si no, los números que guarda la tarjeta (un 0 o un repetido no es un PR). */
  const todos = createMemo<PRCorto[]>(() => {
    // Con repo deducido el daemon trae los PRs del repo: se quedan los de la rama de la tarjeta si alguno coincide.
    const rama = abierta.resumen()?.rama;
    const delDaemon = propia()?.prs ?? [];
    const deRama = rama ? delDaemon.filter((x) => x.head === rama) : [];
    const vivos = deRama.length ? deRama : delDaemon;
    if (vivos.length) {
      return vivos.filter((x) => x.numero > 0).map((x) => ({
        repo: corto(x.repo), numero: x.numero, base: x.base, estado: x.estado, decision: x.decision, checks: x.checks?.estado, actualizado: x.actualizado,
      }));
    }
    const out: PRCorto[] = [];
    const vistos = new Set<number>();
    const pe = abierta.resumen()?.pr_estado;
    for (const x of [...(abierta.detalle.latest?.repos ?? [])].reverse()) {
      const p = x.prs ?? {};
      const poner = (n: number, base: string) => {
        if (n <= 0 || vistos.has(n)) return;
        vistos.add(n);
        const conEstado = pe && pe.numero === n;
        out.push({
          repo: corto(x.repo), numero: n, base, estado: p.detalle?.find((q) => q.numero === n)?.estado,
          decision: conEstado ? (pe.decision as Decision) : undefined, checks: conEstado ? pe.checks : undefined,
        });
      };
      for (const n of p.main ?? []) poner(n, 'main');
      if (p.qa) poner(p.qa, 'qa');
    }
    return out;
  });

  /** El que se enseña: el PR a main si existe (el más reciente), si no el último. */
  const principal = createMemo<PRCorto | undefined>(() => {
    const l = [...todos()].sort((a, b) => (b.actualizado ?? '').localeCompare(a.actualizado ?? ''));
    return l.find((x) => x.base === 'main' || x.base === 'master') ?? l[0];
  });

  /** Repo que el daemon dedujo por la rama cuando la tarjeta no guarda ninguno (H07 · R12). */
  const repoDeducido = createMemo(() => {
    if (abierta.resumen()?.repo) return '';
    return (propia()?.prs ?? []).map((x) => corto(x.repo)).find(Boolean) ?? '';
  });

  return {
    todos, principal, repoDeducido,
    cuenta: () => todos().length,
    avisos: () => propia()?.avisos ?? [],
    cargando: () => lista.loading && !propia(),
  };
}

export const prsTarjeta = createRoot(crear);
