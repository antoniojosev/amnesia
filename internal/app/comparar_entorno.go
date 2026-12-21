package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/comparar"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/nivel"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
	"github.com/antoniojosev/amnesia/internal/entorno/readiness"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// SufijoBase se añade al slug (y al dueño y a la etiqueta de los contenedores)
// del entorno de la base: nub-144 → nub-144-base. Es también el nombre público
// del entorno en el proxy: nub-144-base.localhost.
const SufijoBase = "-base"

// carpetaBase es la subcarpeta de la carpeta de estado de la tarjeta donde vive
// todo lo de su base (logs, override de compose y el worktree). Al anidarla en la
// carpeta de la tarjeta, destruir el entorno de la tarjeta la lleva consigo y el
// listado de huérfanos no la ve como una carpeta de entorno más.
const carpetaBase = "base"

// marcaBaseApagada es el archivo que deja DownBase en la carpeta de la base: dice
// que ya se apagó y que lo único que queda es su worktree. Sin ella, una base con
// carpeta puede tener procesos o contenedores vivos que un daemon anterior dejó.
// Arrancar la base la quita.
const marcaBaseApagada = "apagada"

func claveBase(tablero, tarjeta string) string { return claveEntorno(tablero, tarjeta) + "#base" }

// ArbolesBase es lo que hace falta de git para tener la base a mano: un
// worktree con HEAD suelto (lo cumple adapters/git.Cliente).
type ArbolesBase interface {
	// RamaPorDefecto es main o master (u origin/HEAD) del repo.
	RamaPorDefecto(ctx context.Context, repo string) (string, error)
	// BaseActual es la rama o el commit en el que está el repo, si no hay main ni master.
	BaseActual(ctx context.Context, repo string) (string, error)
	// RefExiste dice si ref resuelve a un commit del repo.
	RefExiste(ctx context.Context, repo, ref string) bool
	WorktreeAddDetach(ctx context.Context, repo, ruta, ref string) error
	// CheckoutDetach lleva el worktree al commit de ref; devuelve si cambió de commit.
	CheckoutDetach(ctx context.Context, dir, ref string) (bool, error)
	Cabeza(ctx context.Context, dir string) (string, error)
	// CommitDe es el commit completo al que apunta ref ahora en el repo.
	CommitDe(ctx context.Context, repo, ref string) (string, error)
	// RepoDeWorktree es la carpeta común de git del repo al que pertenece un worktree.
	RepoDeWorktree(ctx context.Context, dir string) (string, error)
	WorktreeRemove(ctx context.Context, repo, ruta string, force bool) error
}

// PeticionBase identifica la base de comparación de una tarjeta.
type PeticionBase struct {
	Tablero string
	Tarjeta string
	// Repo es el repo de la tarjeta cuyo entorno se compara. Vacío: el único.
	Repo string
	// Base es la rama o el commit con el que se compara. Vacío: el de la tarjeta
	// (la rama de la que partió), el del workspace o main/master.
	Base string
	// Esperar bloquea UpBase hasta que la base deja de estar arrancando.
	Esperar bool
}

// BaseEntorno es el estado de la base de comparación de una tarjeta: el mismo
// entorno que el de la tarjeta (mismo manifiesto) pero con el código de la
// rama base.
type BaseEntorno struct {
	// Estado: vacio (no está levantada), arrancando, listo, caido, apagado o no_disponible.
	Estado string `json:"estado"`
	Motivo string `json:"motivo,omitempty"`
	// Slug es el nombre del entorno en el proxy (<tarjeta>-base).
	Slug string `json:"slug"`
	// URL es la dirección de la base por el proxy del daemon.
	URL  string      `json:"url,omitempty"`
	App  *domain.App `json:"app,omitempty"`
	Repo string      `json:"repo,omitempty"`
	Tipo string      `json:"tipo,omitempty"`
	// Ref es la rama o el commit del que sale; Commit, el commit en el que está.
	Ref    string   `json:"ref,omitempty"`
	Commit string   `json:"commit,omitempty"`
	Avisos []string `json:"avisos,omitempty"`
}

// ErrBaseSinGit: este daemon no puede crear el worktree de la base.
var ErrBaseSinGit = fmt.Errorf("%w: sin git para crear el worktree de la base", ErrEntornosNoDisponibles)

// ---------------------------------------------------------------- plan

// planBase resuelve el plan de la base de la tarjeta: el mismo manifiesto que el
// de su entorno (el efectivo en el worktree de la tarjeta) pero corriendo en un
// worktree de la base, con otro slug, dueño y carpeta. Devuelve también la
// carpeta del repo, desde donde se crea el worktree.
func (e *Entornos) planBase(tablero string, tj domain.Tarjeta, repo string) (plan, string, error) {
	pl, err := e.armar(tablero, tj, repo)
	if err != nil {
		return plan{}, "", err
	}
	pl.slug += SufijoBase
	if !puertosentorno.SlugValido(pl.slug) {
		return plan{}, "", fmt.Errorf("%w: el id %q es demasiado largo para dar nombre a la base", ErrEntornoPeticion, tj.ID)
	}
	repoRuta, err := e.Trabajo.CarpetaRepo(pl.ws.Nombre, pl.repo)
	if err != nil {
		return plan{}, "", fmt.Errorf("%w: %w", ErrEntornoSinWorktree, err)
	}
	pl.base = true
	pl.dueño = puertosentorno.Dueño(pl.ws.Nombre, tj.ID+SufijoBase)
	pl.estadoDir = filepath.Join(pl.estadoDir, carpetaBase)
	pl.worktree = arbolBase(pl.estadoDir, pl.repo)
	return pl, repoRuta, nil
}

// arbolBase es la carpeta del worktree de la base de un repo. Lleva el nombre del
// repo: lo que dependa del nombre de la carpeta (el proyecto de Compose por
// defecto, un package.json) ve lo mismo que en el repo.
func arbolBase(estadoDirBase, repo string) string {
	return filepath.Join(estadoDirBase, "arbol", carpetaSegura(repo))
}

// refDeBase elige de dónde sale la base: la que se pidió, la rama de la que
// partió la tarjeta, la base del workspace, o main o master. Todo lo que no
// sea un nombre de rama válido se descarta: la ref llega a git como argumento.
func (e *Entornos) refDeBase(ctx context.Context, pl plan, rt domain.RepoTrabajo, repoRuta, pedida string) (string, error) {
	if pedida = strings.TrimSpace(pedida); pedida != "" {
		if !workspace.RamaValida(pedida) {
			return "", fmt.Errorf("%w: %q no es un nombre de rama o commit válido", ErrEntornoPeticion, pedida)
		}
		return pedida, nil
	}
	for _, c := range []string{rt.Base, pl.ws.Worktrees.BasePorDefecto} {
		if c = strings.TrimSpace(c); c != "" && workspace.RamaValida(c) {
			return c, nil
		}
	}
	if r, err := e.Git.RamaPorDefecto(ctx, repoRuta); err == nil {
		return r, nil
	}
	r, err := e.Git.BaseActual(ctx, repoRuta)
	if err != nil {
		return "", fmt.Errorf("no se sabe con qué base comparar: %w; indícala", err)
	}
	return r, nil
}

// prepararArbol crea el worktree de la base, o lo lleva al commit actual de ref
// si ya existe, y corre el bootstrap del workspace cuando es nuevo o el commit
// cambió. Un bootstrap que falla no impide seguir: la base puede arrancar igual
// y, si no, el motivo lo dice el log; se deja un aviso.
func (e *Entornos) prepararArbol(ctx context.Context, pl *plan, repoRuta, ref string) error {
	destino := pl.worktree
	nuevo := true
	if st, err := os.Stat(destino); err == nil && st.IsDir() {
		cambio, err := e.Git.CheckoutDetach(ctx, destino, ref)
		if err != nil {
			return fmt.Errorf("no se pudo llevar el worktree de la base a %s: %w", ref, err)
		}
		nuevo = cambio
	} else {
		if err := os.MkdirAll(filepath.Dir(destino), 0o700); err != nil {
			return fmt.Errorf("carpeta de la base: %w", err)
		}
		if err := e.Git.WorktreeAddDetach(ctx, repoRuta, destino, ref); err != nil {
			return fmt.Errorf("no se pudo crear el worktree de la base en %s: %w", ref, err)
		}
	}
	commit, err := e.Git.Cabeza(ctx, destino)
	if err != nil {
		return fmt.Errorf("no se pudo leer el commit de la base: %w", err)
	}
	pl.refBase, pl.commitBase = ref, commit
	if nuevo && pl.ws.Worktrees.Bootstrap != "" {
		log := filepath.Join(pl.estadoDir, "bootstrap.log")
		if err := workspace.BootstrapEn(ctx, pl.ws, pl.tj.ID, repoRuta, destino, log); err != nil {
			e.log().Warn("bootstrap del worktree de la base", "slug", pl.slug, "err", err)
			pl.avisosBase = append(pl.avisosBase, "El bootstrap del workspace falló en el worktree de la base; si la base no arranca, mira "+log+".")
		}
	}
	return nil
}

// ---------------------------------------------------------------- ciclo de la base

// UpBase levanta la base de comparación de la tarjeta: un worktree de la base
// (main, o la rama de la que partió la tarjeta) con el mismo manifiesto que su
// entorno. Es idempotente: con la base arrancando o lista, no hace nada. Con
// Esperar bloquea hasta que sale de «arrancando».
//
// La base es un entorno aparte: otro slug (<tarjeta>-base), otros puertos y otra
// carpeta, y no se refleja en el entorno de la tarjeta. No recibe el proyecto de
// errores ni el atrapa-correos de la tarjeta; sí sus secretos (sin ellos no
// arrancaría igual).
func (e *Entornos) UpBase(ctx context.Context, p PeticionBase) (BaseEntorno, error) {
	if err := e.abierto(); err != nil {
		return BaseEntorno{}, err
	}
	tj, err := e.Trabajo.Svc.Tarjeta(p.Tablero, p.Tarjeta)
	if err != nil {
		return BaseEntorno{}, err
	}
	if e.Git == nil || !gitDisponible(e.Git) {
		return BaseEntorno{}, ErrBaseSinGit
	}
	ent, err := e.arrancarBase(ctx, p, tj)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) { // git desapareció a mitad de camino
			return BaseEntorno{}, ErrBaseSinGit
		}
		return BaseEntorno{}, err
	}
	if p.Esperar {
		e.esperarBase(ctx, ent)
	}
	return e.avisarBaseVieja(ctx, p.Tablero, e.estadoBase(ent)), nil
}

// gitDisponible dice si el git que se usará para crear el worktree de la base
// existe en este host. Un git que no sabe decirlo (una implementación de prueba)
// se da por disponible: ya fallará con su propio error si no lo está.
func gitDisponible(g ArbolesBase) bool {
	if d, ok := g.(interface{ Disponible() bool }); ok {
		return d.Disponible()
	}
	return true
}

// avisarBaseVieja añade a la base un aviso si su rama avanzó desde que se
// levantó: una base lista no se rehace sola, y comparar contra un commit viejo
// sin decirlo daría diferencias que no son de la rama. Sin poder saberlo (sin
// git, sin la ref) no avisa.
func (e *Entornos) avisarBaseVieja(ctx context.Context, tablero string, b BaseEntorno) BaseEntorno {
	if e.Git == nil || b.Ref == "" || b.Commit == "" || b.Repo == "" {
		return b
	}
	if b.Estado != readiness.Arrancando && b.Estado != readiness.Listo {
		return b
	}
	ws, ok := e.Trabajo.Workspace(tablero)
	if !ok {
		return b
	}
	repoRuta, err := e.Trabajo.CarpetaRepo(ws.Nombre, b.Repo)
	if err != nil {
		return b
	}
	actual, err := e.Git.CommitDe(ctx, repoRuta, b.Ref)
	if err != nil || actual == b.Commit {
		return b
	}
	b.Avisos = append(slices.Clone(b.Avisos), fmt.Sprintf(
		"%s avanzó desde que se levantó la base (compara contra %s, ahora está en %s): apaga la base con base/down y vuelve a comparar.",
		b.Ref, abreviar(b.Commit), abreviar(actual)))
	return b
}

// abreviar acorta un hash de commit para mostrarlo.
func abreviar(commit string) string {
	if len(commit) > 10 {
		return commit[:10]
	}
	return commit
}

func (e *Entornos) arrancarBase(ctx context.Context, p PeticionBase, tj domain.Tarjeta) (*entrada, error) {
	clave := claveBase(p.Tablero, tj.ID)
	defer e.bloquear(clave)()
	if ent := e.entrada(clave); ent != nil {
		switch ent.corrida.Estado().Estado {
		case readiness.Arrancando, readiness.Listo:
			if p.Repo != "" && p.Repo != ent.repo {
				return nil, fmt.Errorf("%w: la base en marcha es la del repo %q; apágala antes de levantar la de %q", ErrEntornoOtroRepo, ent.repo, p.Repo)
			}
			if p.Base != "" && p.Base != ent.baseRef {
				return nil, fmt.Errorf("%w: la base en marcha sale de %q; apágala antes de levantarla desde %q", ErrEntornoPeticion, ent.baseRef, p.Base)
			}
			return ent, nil
		}
		// Cayó o se apagó sola: se detiene del todo antes de volver a arrancar.
		if err := e.detener(ctx, ent, false); err != nil {
			return nil, err
		}
	}
	pl, repoRuta, err := e.planBase(p.Tablero, tj, p.Repo)
	if err != nil {
		return nil, err
	}
	if pl.m.Nivel == manifiesto.NivelObservar {
		return nil, fmt.Errorf("%w: el manifiesto de %q es de nivel 0 (solo observar); no hay nada que levantar para comparar", ErrEntornoSinManifiesto, pl.repo)
	}
	rt, err := repoDeEntorno(tj, pl.repo)
	if err != nil {
		return nil, err
	}
	ref, err := e.refDeBase(ctx, pl, rt, repoRuta, p.Base)
	if err != nil {
		return nil, err
	}
	if !e.Git.RefExiste(ctx, repoRuta, ref) {
		return nil, fmt.Errorf("%w: la rama o el commit %q no existe en el repo %q; indica otra con «base»", ErrEntornoPeticion, ref, pl.repo)
	}
	// Lo que un daemon anterior dejó corriendo de la base se detiene primero: no
	// queda registrado en la tarjeta y reservaría el puerto y el slug.
	e.limpiarRestosBase(ctx, pl.ws.Nombre, pl.slug, pl.dueño, false)
	_ = os.Remove(filepath.Join(pl.estadoDir, marcaBaseApagada))
	if err := e.prepararArbol(ctx, &pl, repoRuta, ref); err != nil {
		return nil, err
	}
	ent, err := e.lanzar(ctx, p.Tablero, pl, false)
	if err != nil {
		if r, ok := nivel.EstadoDeError(err); ok {
			return nil, fmt.Errorf("%w: %s", ErrEntornosNoDisponibles, r.Motivo)
		}
		return nil, err
	}
	return ent, nil
}

// esperarBase espera, hasta el tope, a que la base salga de «arrancando».
func (e *Entornos) esperarBase(ctx context.Context, ent *entrada) {
	tope := e.Tope
	if tope <= 0 {
		tope = readiness.TopeArranque
	}
	wctx, cancel := context.WithTimeout(ctx, tope+30*time.Second)
	defer cancel()
	_, _ = ent.corrida.Esperar(wctx) // vence con el estado que haya: se devuelve tal cual
	e.sincronizar(ent)
}

// estadoBase es el estado vivo de una base que este daemon supervisa.
func (e *Entornos) estadoBase(ent *entrada) BaseEntorno {
	r := ent.corrida.Estado()
	return BaseEntorno{
		Estado: r.Estado, Motivo: r.Motivo, Slug: ent.slug, URL: ent.url, App: ent.app,
		Repo: ent.repo, Tipo: ent.tipo, Ref: ent.baseRef, Commit: ent.baseCommit,
		Avisos: slices.Clone(ent.avisos),
	}
}

// EstadoBase dice cómo está la base de comparación de la tarjeta. Sin base en
// marcha en este daemon, el estado es «vacio».
func (e *Entornos) EstadoBase(ctx context.Context, tablero, tarjeta string) (BaseEntorno, error) {
	tj, err := e.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return BaseEntorno{}, err
	}
	if ent := e.entrada(claveBase(tablero, tj.ID)); ent != nil {
		return e.avisarBaseVieja(ctx, tablero, e.estadoBase(ent)), nil
	}
	return BaseEntorno{Estado: domain.EntornoVacio, Slug: strings.ToLower(tj.ID) + SufijoBase}, nil
}

// DownBase apaga la base de comparación: detiene lo que lanzó y suelta sus
// puertos. El worktree se conserva (la próxima vez solo se lleva al commit
// actual de la base). Idempotente.
func (e *Entornos) DownBase(ctx context.Context, tablero, tarjeta string) (BaseEntorno, error) {
	return e.apagarBaseDe(ctx, tablero, tarjeta, false)
}

// DestroyBase es DownBase y además borra el worktree de la base y lo que amnesia
// guardó de ella (y los volúmenes de su compose). Es lo único que borra, y solo
// lo que amnesia creó para esa base.
func (e *Entornos) DestroyBase(ctx context.Context, tablero, tarjeta string) (BaseEntorno, error) {
	return e.apagarBaseDe(ctx, tablero, tarjeta, true)
}

func (e *Entornos) apagarBaseDe(ctx context.Context, tablero, tarjeta string, destruir bool) (BaseEntorno, error) {
	if err := e.abierto(); err != nil {
		return BaseEntorno{}, err
	}
	tj, err := e.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return BaseEntorno{}, err
	}
	return e.bajarBase(ctx, tablero, tj, destruir)
}

func (e *Entornos) bajarBase(ctx context.Context, tablero string, tj domain.Tarjeta, destruir bool) (BaseEntorno, error) {
	ws, ok := e.Trabajo.Workspace(tablero)
	if !ok {
		return BaseEntorno{}, fmt.Errorf("%w: %s", ErrSinWorkspace, tablero)
	}
	slug := strings.ToLower(tj.ID) + SufijoBase
	clave := claveBase(tablero, tj.ID)
	defer e.bloquear(clave)()
	dueño := puertosentorno.Dueño(ws.Nombre, tj.ID+SufijoBase)
	dir := filepath.Join(e.Dir, carpetaSegura(ws.Nombre), strings.ToLower(tj.ID), carpetaBase)

	if ent := e.entrada(clave); ent != nil {
		if err := e.detener(ctx, ent, destruir); err != nil {
			return BaseEntorno{}, err
		}
	} else if destruir || !baseMarcadaApagada(dir) {
		e.limpiarRestosBase(ctx, ws.Nombre, slug, dueño, destruir)
	}
	if destruir {
		e.quitarArbolesBase(ctx, tj, dir)
		e.borrarCarpeta(dir, slug)
		return BaseEntorno{Estado: domain.EntornoVacio, Slug: slug}, nil
	}
	e.marcarBaseApagada(dir)
	return BaseEntorno{Estado: domain.EntornoApagado, Slug: slug}, nil
}

// limpiarRestosBase detiene lo que una base dejó corriendo y este daemon ya no
// supervisa (el daemon se reinició): los procesos por su dueño y, si hay Docker,
// su proyecto de Compose por su nombre. Solo actúa si la base dejó su carpeta de
// estado: sin ella nunca se levantó. Los volúmenes del compose solo se borran al
// destruir: apagar o volver a levantar la base los conserva. Un fallo se
// registra y no impide seguir.
func (e *Entornos) limpiarRestosBase(ctx context.Context, wsNombre, slug, dueño string, destruir bool) {
	dir := filepath.Join(e.Dir, carpetaSegura(wsNombre), strings.TrimSuffix(slug, SufijoBase), carpetaBase)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return
	}
	if e.Ejecutar != nil {
		if err := e.Ejecutar.PararDueño(ctx, dueño); err != nil {
			e.log().Warn("detener los procesos que dejó la base", "slug", slug, "err", err)
		}
	}
	if e.Docker != nil {
		if err := e.bajarProyecto(ctx, wsNombre, slug, true, destruir); err != nil {
			e.log().Warn("detener el compose que dejó la base", "slug", slug, "err", err)
		}
	}
	e.liberar(ctx, dueño)
}

// baseMarcadaApagada dice si la base ya se apagó (DownBase dejó su marca).
func baseMarcadaApagada(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, marcaBaseApagada))
	return err == nil
}

// marcarBaseApagada deja la marca de base apagada, si su carpeta existe.
func (e *Entornos) marcarBaseApagada(dir string) {
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return
	}
	if err := os.WriteFile(filepath.Join(dir, marcaBaseApagada), nil, 0o600); err != nil {
		e.log().Warn("marcar la base como apagada", "err", err)
	}
}

// quitarArbolesBase quita con git los worktrees de la base que hay en su carpeta
// de estado, para que el repo no los siga registrando. Recorre la carpeta, no los
// repos de la tarjeta: la base pudo levantarse para un repo que luego se quitó de
// ella. De qué repo es cada uno lo dice el propio worktree; si git no lo sabe, se
// prueba con los repos de la tarjeta. Lo que git no pueda quitar lo borra después
// borrarCarpeta, que solo borra dentro de la carpeta de estado.
func (e *Entornos) quitarArbolesBase(ctx context.Context, tj domain.Tarjeta, dir string) {
	if e.Git == nil {
		return
	}
	arboles, err := os.ReadDir(filepath.Join(dir, "arbol"))
	if err != nil {
		return
	}
	for _, a := range arboles {
		if !a.IsDir() {
			continue
		}
		wt := filepath.Join(dir, "arbol", a.Name())
		repo, err := e.Git.RepoDeWorktree(ctx, wt)
		if err != nil {
			repo = e.repoDeArbolBase(tj, a.Name())
		}
		if repo == "" {
			continue
		}
		if err := e.Git.WorktreeRemove(ctx, repo, wt, true); err != nil {
			e.log().Warn("quitar el worktree de la base", "tarjeta", tj.ID, "arbol", a.Name(), "err", err)
		}
	}
}

// repoDeArbolBase busca entre los repos de la tarjeta el de la carpeta de un
// worktree de la base ("" si ninguno).
func (e *Entornos) repoDeArbolBase(tj domain.Tarjeta, carpeta string) string {
	ws, ok := e.Trabajo.Workspace(tj.Tablero)
	if !ok {
		return ""
	}
	for _, r := range tj.Repos {
		if carpetaSegura(r.Repo) != carpeta {
			continue
		}
		if ruta, err := e.Trabajo.CarpetaRepo(ws.Nombre, r.Repo); err == nil {
			return ruta
		}
	}
	return ""
}

// apagarBaseCon apaga (o destruye) la base de la tarjeta si la hay, al apagar o
// destruir su entorno: la base no tiene sentido sin él. Solo actúa si hay una
// base en marcha o que dejó su carpeta; un fallo se registra y no impide el
// apagado del entorno.
func (e *Entornos) apagarBaseCon(ctx context.Context, tablero, tarjeta string, destruir bool) {
	if e.Trabajo == nil || e.Trabajo.Svc == nil || e.abierto() != nil {
		return
	}
	tj, err := e.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return
	}
	ws, ok := e.Trabajo.Workspace(tablero)
	if !ok {
		return
	}
	dir := filepath.Join(e.Dir, carpetaSegura(ws.Nombre), strings.ToLower(tj.ID), carpetaBase)
	if e.entrada(claveBase(tablero, tj.ID)) == nil {
		// Sin base en este daemon: solo hay algo que hacer si dejó su carpeta
		// (pudo dejar procesos o contenedores al reiniciarse el daemon). Una base ya
		// apagada solo tiene su worktree, que se borra al destruir y no antes.
		if st, err := os.Stat(dir); err != nil || !st.IsDir() || (!destruir && baseMarcadaApagada(dir)) {
			return
		}
	}
	if _, err := e.bajarBase(ctx, tablero, tj, destruir); err != nil {
		e.log().Warn("apagar la base de comparación", "tablero", tablero, "tarjeta", tj.ID, "err", err)
	}
}

// ---------------------------------------------------------------- comparar

// PeticionComparar es una petición a comparar entre la tarjeta y su base.
type PeticionComparar struct {
	Tablero string
	Tarjeta string
	// Repo y Base: ver PeticionBase.
	Repo string
	Base string
	// Solicitud es la petición que se hace a los dos entornos, igual.
	Solicitud SolicitudEntorno
	// Opciones de la comparación (claves JSON a ignorar, topes).
	Opciones comparar.Opciones
	// NoArrancar: si la base no está en marcha, es un error en vez de levantarla.
	NoArrancar bool
}

// LadoComparacion resume la respuesta de uno de los dos entornos.
type LadoComparacion struct {
	Estado     int    `json:"estado"`
	DuracionMS int64  `json:"duracion_ms"`
	CuerpoTam  int64  `json:"cuerpo_tam"`
	Truncado   bool   `json:"truncado,omitempty"`
	Binario    bool   `json:"binario,omitempty"`
	URL        string `json:"url"`
}

// Comparacion es el resultado de comparar una petición contra la base.
type Comparacion struct {
	Metodo string `json:"metodo"`
	Ruta   string `json:"ruta"`
	// Base es el estado de la base con la que se comparó.
	Base BaseEntorno `json:"base"`
	// RespuestaBase y RespuestaRama resumen lo que respondió cada entorno.
	RespuestaBase LadoComparacion `json:"respuesta_base"`
	RespuestaRama LadoComparacion `json:"respuesta_rama"`
	comparar.Resultado
}

// Comparar hace la misma petición al entorno de la tarjeta y al de su base y
// devuelve en qué difieren las respuestas (JSON por estructura, HTML y texto por
// líneas). Si la base no está en marcha la levanta (UpBase, esperando a que esté
// lista) salvo NoArrancar.
//
// La petición va a los dos por el proxy del daemon, como lo haría un navegador:
// el inspector, si está activo, la registra en cada uno. Es la misma petición,
// con el mismo método, cuerpo y cabeceras: si no es de lectura, cada entorno la
// ejecuta contra sus propios datos (y contra los compartidos, si los hay).
func (e *Entornos) Comparar(ctx context.Context, p PeticionComparar) (Comparacion, error) {
	if err := e.abierto(); err != nil {
		return Comparacion{}, err
	}
	// La petición se valida antes de levantar nada: una ruta inválida no arranca una base.
	if _, _, err := validarSolicitud(p.Solicitud); err != nil {
		return Comparacion{}, err
	}
	tj, err := e.Trabajo.Svc.Tarjeta(p.Tablero, p.Tarjeta)
	if err != nil {
		return Comparacion{}, err
	}
	slug := strings.ToLower(tj.ID)
	if !puertosentorno.SlugValido(slug) || !puertosentorno.SlugValido(slug+SufijoBase) {
		return Comparacion{}, fmt.Errorf("%w: el id %q no sirve de nombre de entorno", ErrEntornoPeticion, tj.ID)
	}
	en, err := e.Trabajo.EntornoTarjeta(ctx, p.Tablero, tj.ID)
	if err != nil {
		return Comparacion{}, err
	}
	if en.App == nil || !enMarchaParaPedir(en.Estado) {
		return Comparacion{}, fmt.Errorf("%w: el entorno de la tarjeta no tiene una app a la que pedir (estado: %s); levántalo con up", ErrEntornoNoCorre, estadoLegible(en.Estado))
	}

	// La rama sale del entorno que corre: la base tiene que ser la del mismo repo,
	// o se compararían dos apps distintas sin avisar.
	if p.Repo != "" && en.Repo != "" && p.Repo != en.Repo {
		return Comparacion{}, fmt.Errorf("%w: el entorno que corre es el del repo %q y se pide comparar el de %q; compara el que corre o apágalo (down) y levanta el otro", ErrEntornoOtroRepo, en.Repo, p.Repo)
	}
	if p.Repo == "" {
		p.Repo = en.Repo
	}
	base, err := e.baseLista(ctx, p, tj)
	if err != nil {
		return Comparacion{}, err
	}
	dBase, err := e.Trabajo.destinoEntorno(slug + SufijoBase)
	if err != nil {
		return Comparacion{}, err
	}
	dRama, err := e.Trabajo.destinoEntorno(slug)
	if err != nil {
		return Comparacion{}, err
	}
	c, err := compararDestinos(ctx, dBase, dRama, p.Solicitud, p.Opciones)
	if err != nil {
		return Comparacion{}, err
	}
	c.Base = base
	return c, nil
}

// baseLista da la base en marcha y lista, levantándola si hace falta y se permite.
func (e *Entornos) baseLista(ctx context.Context, p PeticionComparar, tj domain.Tarjeta) (BaseEntorno, error) {
	pb := PeticionBase{Tablero: p.Tablero, Tarjeta: tj.ID, Repo: p.Repo, Base: p.Base, Esperar: true}
	if p.NoArrancar && !e.enMarcha(claveBase(p.Tablero, tj.ID)) {
		return BaseEntorno{}, fmt.Errorf("%w: la base de comparación no está levantada; levántala con base/up", ErrEntornoNoCorre)
	}
	b, err := e.UpBase(ctx, pb)
	if err != nil {
		return BaseEntorno{}, err
	}
	if b.Estado != readiness.Listo {
		motivo := ""
		if b.Motivo != "" {
			motivo = ": " + b.Motivo
		}
		return b, fmt.Errorf("%w: la base de comparación no está lista (estado: %s)%s", ErrEntornoNoCorre, estadoLegible(b.Estado), motivo)
	}
	return b, nil
}

func enMarchaParaPedir(estado string) bool {
	switch estado {
	case domain.EntornoVacio, domain.EntornoApagado, domain.EntornoCaido, domain.EntornoNoDisponible, "":
		return false
	}
	return true
}

func estadoLegible(estado string) string {
	if estado == "" {
		return domain.EntornoVacio
	}
	return estado
}

// compararDestinos hace la misma petición a dos destinos, a la vez, y compara
// las respuestas. Es la parte que no sabe de tarjetas ni de entornos: dos
// direcciones y una petición.
func compararDestinos(ctx context.Context, base, rama destinoPeticion, p SolicitudEntorno, op comparar.Opciones) (Comparacion, error) {
	metodo, ruta, err := validarSolicitud(p)
	if err != nil {
		return Comparacion{}, err
	}
	var (
		wg           sync.WaitGroup
		rBase, rRama RespuestaSolicitud
		eBase, eRama error
	)
	wg.Add(2)
	go func() { defer wg.Done(); rBase, eBase = pedirA(ctx, base, metodo, ruta, p) }()
	go func() { defer wg.Done(); rRama, eRama = pedirA(ctx, rama, metodo, ruta, p) }()
	wg.Wait()
	switch {
	case eBase != nil && eRama != nil:
		return Comparacion{}, fmt.Errorf("ninguno de los dos entornos respondió: la base: %w; la rama: %w", eBase, eRama)
	case eBase != nil:
		return Comparacion{}, fmt.Errorf("la base no respondió (la rama sí: HTTP %d): %w", rRama.Estado, eBase)
	case eRama != nil:
		return Comparacion{}, fmt.Errorf("la rama no respondió (la base sí: HTTP %d): %w", rBase.Estado, eRama)
	}
	return Comparacion{
		Metodo: metodo, Ruta: ruta,
		RespuestaBase: ladoDe(rBase), RespuestaRama: ladoDe(rRama),
		Resultado: comparar.Comparar(paraComparar(rBase), paraComparar(rRama), op),
	}, nil
}

func paraComparar(r RespuestaSolicitud) comparar.Lado {
	return comparar.Lado{
		Estado: r.Estado, Cabeceras: r.Cabeceras, Cuerpo: r.Cuerpo, CuerpoTam: r.CuerpoTam,
		Truncado: r.Truncado, Binario: r.Binario,
	}
}

func ladoDe(r RespuestaSolicitud) LadoComparacion {
	return LadoComparacion{
		Estado: r.Estado, DuracionMS: r.DuracionMS, CuerpoTam: r.CuerpoTam,
		Truncado: r.Truncado, Binario: r.Binario, URL: r.URL,
	}
}
