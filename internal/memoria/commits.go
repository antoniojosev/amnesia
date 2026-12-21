package memoria

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/commits"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// Los commits de una sesión entran a la memoria sin que nadie los marque: al
// cerrar, el daemon lee el `git log` de la rama y deja una observación «hecho»
// por commit. Funciona igual en el modo invisible (sin ids en los mensajes ni
// ganchos en el repo) que en el visible; lo que cambia entre ambos es solo qué
// se le pide escribir al agente y si el repo lleva el gancho post-commit.

// MaxCommitsPorSesion acota cuántos commits se leen de una vez (los más recientes).
const MaxCommitsPorSesion = 200

// Topes del texto de la observación de un commit.
const maxCuerpoCommit = 1500 // bytes del cuerpo del mensaje

// ClaveCommit es la clave de meta que marca un commit como ya registrado en la
// memoria del workspace: un commit se registra una sola vez aunque el cierre
// corra varias veces o la sesión se retome.
func ClaveCommit(sha string) string { return "commit:" + sha }

// ClaveHeadInicio es la clave de meta donde se anota el HEAD del repo cuando
// empezó la sesión: el punto de partida de sus commits si no hay rama base.
func ClaveHeadInicio(sesion string) string { return "head_inicio:" + sesion }

// Commits registra los commits de las sesiones. Git nil usa git de verdad.
type Commits struct {
	Memoria *Servicio
	Git     commits.Exec
}

func (c Commits) escaner() commits.Escaner { return commits.Escaner{Git: c.Git} }

// AnotarInicio guarda el HEAD de dir como punto de partida de la sesión. Solo la
// primera vez: retomar una sesión no mueve su punto de partida. Un dir sin git o
// sin commits no es un error: no hay nada que anotar.
func (c Commits) AnotarInicio(ctx context.Context, workspace, sesion, dir string) error {
	if dir == "" {
		return nil
	}
	head := c.escaner().Head(ctx, dir)
	if head == "" {
		return nil
	}
	mem, err := c.Memoria.Almacenes.De(workspace)
	if err != nil {
		return err
	}
	if _, ok, err := mem.Meta(ctx, ClaveHeadInicio(sesion)); err != nil || ok {
		return err
	}
	return mem.PonerMeta(ctx, ClaveHeadInicio(sesion), head)
}

// PeticionCommits es lo que hace falta para registrar los commits de una sesión.
// Lo que se deja vacío (carpeta, repo, hilo, tablero, tarjeta) se toma de la
// sesión guardada en la memoria.
type PeticionCommits struct {
	Workspace string
	Sesion    string
	// Dir es el worktree (o la carpeta del repo) donde trabajó la sesión.
	Dir string
	// Base es la rama sobre la que se creó el worktree de la tarjeta: sus
	// commits son `Base..HEAD`. Vacía (una sesión sin tarjeta): se parte del
	// HEAD que tenía el repo al empezar la sesión y, si no se anotó, de los
	// commits posteriores al inicio de la sesión.
	Base    string
	Repo    string
	Hilo    string
	Tablero string
	Tarjeta string
}

// ResultadoCommits cuenta lo que hizo Registrar.
type ResultadoCommits struct {
	// Rama es la rama del worktree al leer ("" con HEAD suelto).
	Rama string
	// Registrados son las observaciones nuevas, de la más antigua a la más reciente.
	Registrados []domain.Observacion
	// Existentes son los commits que ya estaban registrados (no se repiten).
	Existentes int
	// ErrReflejo agrupa los fallos al copiar a la tarjeta del hub; las
	// observaciones ya están en la memoria.
	ErrReflejo error
}

// Registrar lee los commits de la sesión y deja una observación «hecho» por
// cada uno que aún no esté registrado (autor «commit», con repo, sesión, hilo y
// tarjeta de la sesión, y los archivos que tocó). Con tarjeta, cada una se
// refleja además en su bitácora. Es idempotente por sha. Un repo sin commits, o
// una sesión sin carpeta, no es un error: no hay nada que registrar.
func (c Commits) Registrar(ctx context.Context, p PeticionCommits) (ResultadoCommits, error) {
	if strings.TrimSpace(p.Workspace) == "" || strings.TrimSpace(p.Sesion) == "" {
		return ResultadoCommits{}, fmt.Errorf("%w: registrar commits pide workspace y sesión", domain.ErrMemoriaInvalida)
	}
	mem, err := c.Memoria.Almacenes.De(p.Workspace)
	if err != nil {
		return ResultadoCommits{}, err
	}
	var inicio time.Time
	switch se, err := mem.Sesion(ctx, p.Sesion); {
	case err == nil:
		p.Dir = primero(p.Dir, se.Dir)
		p.Repo = primero(p.Repo, se.Repo)
		p.Hilo = primero(p.Hilo, se.Hilo)
		p.Tablero = primero(p.Tablero, se.Tablero)
		p.Tarjeta = primero(p.Tarjeta, se.Tarjeta)
		inicio = se.Inicio
	case !errors.Is(err, memstore.ErrNoEncontrado):
		return ResultadoCommits{}, err
	}
	if p.Dir == "" {
		return ResultadoCommits{}, nil
	}
	esc := c.escaner()
	if esc.Head(ctx, p.Dir) == "" {
		return ResultadoCommits{}, nil // no es un repo, o aún no tiene commits
	}

	cs, err := c.leer(ctx, mem, esc, p, inicio)
	if err != nil {
		return ResultadoCommits{}, fmt.Errorf("leer los commits de %s: %w", p.Dir, err)
	}
	res := ResultadoCommits{Rama: esc.Rama(ctx, p.Dir)}
	var errs []error
	for _, cm := range cs {
		if _, ok, err := mem.Meta(ctx, ClaveCommit(cm.SHA)); err != nil {
			return res, err
		} else if ok {
			res.Existentes++
			continue
		}
		archivos, _ := esc.Archivos(ctx, p.Dir, cm.SHA) // sin la lista, la observación sigue valiendo
		r, err := c.Memoria.Observar(ctx, Peticion{
			Observacion: observacionDeCommit(p, cm, res.Rama, archivos),
			Tablero:     p.Tablero,
			Autor:       domain.Autor{Tipo: domain.AutorCommit, ID: cm.SHA, Persona: cm.Autor},
		})
		if err != nil {
			return res, fmt.Errorf("registrar el commit %s: %w", corto(cm.SHA), err)
		}
		if err := mem.PonerMeta(ctx, ClaveCommit(cm.SHA), r.Observacion.ID); err != nil {
			return res, err
		}
		if r.ErrReflejo != nil {
			errs = append(errs, fmt.Errorf("commit %s: %w", corto(cm.SHA), r.ErrReflejo))
		}
		res.Registrados = append(res.Registrados, r.Observacion)
	}
	res.ErrReflejo = errors.Join(errs...)
	return res, nil
}

// leer elige el punto de partida: la rama base de la tarjeta, el HEAD que se
// anotó al empezar la sesión (si sigue en el repo) o, como último recurso, la
// fecha de inicio de la sesión.
func (c Commits) leer(ctx context.Context, mem *memstore.Store, esc commits.Escaner, p PeticionCommits, inicio time.Time) ([]commits.Commit, error) {
	if p.Base != "" {
		return esc.Rango(ctx, p.Dir, p.Base, MaxCommitsPorSesion)
	}
	if sha, ok, err := mem.Meta(ctx, ClaveHeadInicio(p.Sesion)); err != nil {
		return nil, err
	} else if ok && esc.EsCommit(ctx, p.Dir, sha) {
		return esc.Rango(ctx, p.Dir, sha, MaxCommitsPorSesion)
	}
	if inicio.IsZero() {
		return nil, nil // sin punto de partida no se adivina qué es de la sesión
	}
	return esc.Desde(ctx, p.Dir, inicio, MaxCommitsPorSesion)
}

func observacionDeCommit(p PeticionCommits, cm commits.Commit, rama string, archivos []string) domain.Observacion {
	asunto, cuerpo, _ := strings.Cut(strings.TrimSpace(cm.Mensaje), "\n")
	asunto = strings.TrimSpace(asunto)
	var texto strings.Builder
	if cuerpo = strings.TrimSpace(cuerpo); cuerpo != "" {
		texto.WriteString(recortar(cuerpo, maxCuerpoCommit) + "\n\n")
	}
	texto.WriteString("Commit " + cm.SHA)
	if rama != "" {
		texto.WriteString(" en " + rama)
	}
	if cm.Autor != "" {
		texto.WriteString(" de " + cm.Autor)
	}
	texto.WriteString(".")
	o := domain.Observacion{
		Workspace: p.Workspace, Autor: domain.AutorObsCommit, Tipo: domain.ObsHecho,
		Repo: p.Repo, Tarjeta: p.Tarjeta, Hilo: p.Hilo, Sesion: p.Sesion,
		Titulo: "commit " + corto(cm.SHA) + ": " + asunto, Texto: texto.String(), Archivos: archivos,
	}
	if t, err := time.Parse(time.RFC3339, cm.Fecha); err == nil {
		o.TS = t
	}
	return o
}

func primero(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func corto(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
