package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// TimeoutBootstrap limita la ejecución del script de bootstrap.
const TimeoutBootstrap = 10 * time.Minute

// ErrBootstrap envuelve el fallo del script de bootstrap: es el único error de
// Preparar tras el que el worktree existe y se puede seguir trabajando.
var ErrBootstrap = errors.New("bootstrap")

// GitPort es lo que Preparar necesita de git (lo cumple adapters/git.Cliente).
type GitPort interface {
	WorktreeAdd(ctx context.Context, repo, ruta, rama, base string) error
	// RamaPorDefecto es main o master (u origin/HEAD) cuando nadie fija la base.
	RamaPorDefecto(ctx context.Context, repo string) (string, error)
	// BaseActual es la rama (o el commit, si HEAD está suelto) en la que está el repo.
	BaseActual(ctx context.Context, repo string) (string, error)
	// RamaActual es la rama con checkout en dir ("" si HEAD está suelto).
	RamaActual(ctx context.Context, dir string) string
	// WorktreeDeRama es el worktree donde la rama ya tiene checkout ("" si en ninguno).
	WorktreeDeRama(ctx context.Context, repo, rama string) string
}

// Estados de un repo gestionado en los que no se pueden crear worktrees.
const (
	RepoSinGit     = "sin-git"
	RepoSinCommits = "sin-commits"
)

// EstadoRepo dice si dir admite worktrees: "" si es un checkout con commits,
// RepoSinGit si no es un repo git y RepoSinCommits si aún no tiene ninguno.
// Solo lee el disco (se llama al listar workspaces), salvo con reftable.
func EstadoRepo(dir string) string {
	if !EsCheckout(dir) {
		return RepoSinGit
	}
	gitDir := filepath.Join(dir, ".git")
	if _, err := os.Stat(filepath.Join(gitDir, "reftable")); err == nil {
		cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", "HEAD")
		cmd.Dir = dir
		if cmd.Run() != nil {
			return RepoSinCommits
		}
		return ""
	}
	b, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return RepoSinGit
	}
	ref, simbolico := strings.CutPrefix(strings.TrimSpace(string(b)), "ref: ")
	if !simbolico { // HEAD suelto: apunta a un commit
		return ""
	}
	if _, err := os.Stat(filepath.Join(gitDir, filepath.FromSlash(ref))); err == nil {
		return ""
	}
	if p, err := os.ReadFile(filepath.Join(gitDir, "packed-refs")); err == nil {
		for _, l := range strings.Split(string(p), "\n") {
			if strings.HasSuffix(l, " "+ref) {
				return ""
			}
		}
	}
	return RepoSinCommits
}

// AvisoRepo explica qué pasa al trabajar un repo en ese estado.
func AvisoRepo(estado string) string {
	switch estado {
	case RepoSinGit:
		return "la carpeta no es un repo git: se trabaja directamente en ella, sin worktree ni rama"
	case RepoSinCommits:
		return "el repo aún no tiene commits: se trabaja en su carpeta, sin worktree ni rama"
	}
	return ""
}

// PuertosPort es lo que Preparar necesita de las reservas (adapters/puertos.Reservas).
type PuertosPort interface {
	Reservar(ctx context.Context, ws, tarjeta string, desde, hasta int) (int, error)
}

// Preparador orquesta "Trabajar una tarjeta".
type Preparador struct {
	Git     GitPort
	Puertos PuertosPort
	// Home es el directorio de datos de amnesia; los logs van a <Home>/logs/bootstrap.
	Home string
}

// Resultado de Preparar.
type Resultado struct {
	Rama         string
	Base         string // de la que partió (o partiría) la rama
	Worktree     string
	Puerto       int
	LogBootstrap string // vacío si no hay bootstrap configurado
	// Aviso no vacío = se trabaja en la carpeta del repo (sin git o sin commits):
	// Worktree es la propia carpeta, sin Rama ni Base ni bootstrap.
	Aviso string
}

var ramaRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)

// RamaValida acepta nombres de rama simples (letras, dígitos, . _ - /): sin
// espacios, sin empezar por "-", sin "..", sin "//", sin terminar en "/" ni ".lock".
func RamaValida(r string) bool {
	return ramaRe.MatchString(r) && !strings.Contains(r, "..") && !strings.Contains(r, "//") &&
		!strings.HasSuffix(r, "/") && !strings.HasSuffix(r, ".lock") && !strings.HasSuffix(r, ".")
}

// Preparar crea rama+worktree, reserva puerto y corre el bootstrap del usuario.
// Si el bootstrap falla devuelve el Resultado parcial junto a un error que
// envuelve ErrBootstrap y NO borra el worktree; con cualquier otro error el
// worktree puede no existir aunque Resultado.Worktree venga relleno. slugDado (kebab ascii, opcional) reemplaza al título en el slug; tipo (vacío = feature) alimenta {tipo} de la plantilla de rama. amnesia nunca ejecuta migraciones ni seeds por su cuenta.
func (p Preparador) Preparar(ctx context.Context, ws Workspace, tarjetaID, titulo, repo, base, rama, tipo, slugDado string) (Resultado, error) {
	var res Resultado
	if !contiene(ws.Repos.Gestionados, repo) {
		return res, fmt.Errorf("el repo %q no es gestionado por el workspace %q", repo, ws.Nombre)
	}
	if base == "" {
		base = ws.Worktrees.BasePorDefecto
	}
	if tipo != "" && !TipoValido(tipo) {
		return res, fmt.Errorf("%w: tipo %q no válido (%s)", ErrInvalido, tipo, strings.Join(Tipos, ", "))
	}
	if slugDado != "" && !SlugValido(slugDado) {
		return res, fmt.Errorf("%w: slug %q no válido", ErrInvalido, slugDado)
	}
	slug := Slug(tarjetaID, titulo)
	if slugDado != "" { // el sugerido al crear la tarjeta pisa al del título
		slug = Slug(tarjetaID, slugDado)
	}
	res.Rama = ResolverRama(ws, repo, slug, tarjetaID, tipo)
	if rama != "" { // la elegida al crear la tarjeta pisa la plantilla del workspace
		if !RamaValida(rama) {
			return res, fmt.Errorf("%w: nombre de rama %q no válido", ErrInvalido, rama)
		}
		res.Rama = rama
	}
	res.Worktree = ResolverRuta(ws, repo, slug, tarjetaID)
	repoRuta := filepath.Join(ws.Raiz, repo)
	if st, err := os.Stat(repoRuta); err != nil || !st.IsDir() {
		return Resultado{}, fmt.Errorf("la carpeta del repo %s no existe", repoRuta)
	}
	if estado := EstadoRepo(repoRuta); estado != "" {
		// Sin commits no hay de dónde sacar un worktree: se trabaja en la carpeta.
		res = Resultado{Worktree: repoRuta, Aviso: AvisoRepo(estado)}
		puerto, err := p.Puertos.Reservar(ctx, ws.Nombre, tarjetaID, ws.Puertos.Desde, ws.Puertos.Hasta)
		if err != nil {
			return res, fmt.Errorf("reservar puerto: %w", err)
		}
		res.Puerto = puerto
		return res, nil
	}
	if base == "" { // sin configurar: main o master según el repo, si no la rama actual
		b, err := p.Git.RamaPorDefecto(ctx, repoRuta)
		if err != nil {
			if b, err = p.Git.BaseActual(ctx, repoRuta); err != nil {
				return res, err
			}
		}
		base = b
	}
	res.Base = base

	// La rama ya puede estar con checkout en otro worktree (hecho a mano o con otra plantilla de
	// ruta): git no deja sacarla dos veces, así que se trabaja en ese. Si es la carpeta del propio
	// repo no se toca: trabajar ahí movería el checkout principal.
	if w := p.Git.WorktreeDeRama(ctx, repoRuta, res.Rama); w != "" {
		if mismaRuta(w, repoRuta) {
			return res, fmt.Errorf("crear worktree: la rama %s está con checkout en la carpeta del repo (%s); cámbiala allí de rama o elige otra para la tarjeta", res.Rama, repoRuta)
		}
		res.Worktree = w
		return p.reservarYBootstrap(ctx, ws, tarjetaID, repoRuta, res)
	}

	if err := os.MkdirAll(filepath.Dir(res.Worktree), 0o755); err != nil {
		return res, err
	}
	if err := p.Git.WorktreeAdd(ctx, repoRuta, res.Worktree, res.Rama, base); err != nil {
		return res, fmt.Errorf("crear worktree: %w", err)
	}
	return p.reservarYBootstrap(ctx, ws, tarjetaID, repoRuta, res)
}

// Retomar vuelve al worktree en el que la tarjeta ya trabaja, tal como está: no
// crea rama ni worktree ni cambia de rama, porque quien trabaja en él (la persona
// o el agente) puede haberse movido a otra a propósito. Reserva el puerto y corre
// el bootstrap igual que Preparar. Rama es la que tiene ahora ("" con HEAD suelto)
// y Base queda vacía: es de cuando se creó la rama y la guarda la tarjeta.
func (p Preparador) Retomar(ctx context.Context, ws Workspace, tarjetaID, repo, worktree string) (Resultado, error) {
	if !contiene(ws.Repos.Gestionados, repo) {
		return Resultado{}, fmt.Errorf("el repo %q no es gestionado por el workspace %q", repo, ws.Nombre)
	}
	if st, err := os.Stat(worktree); err != nil || !st.IsDir() {
		return Resultado{}, fmt.Errorf("el worktree %s no existe", worktree)
	}
	res := Resultado{Worktree: worktree, Rama: p.Git.RamaActual(ctx, worktree)}
	return p.reservarYBootstrap(ctx, ws, tarjetaID, filepath.Join(ws.Raiz, repo), res)
}

// reservarYBootstrap reserva el puerto de la tarjeta y corre el bootstrap del
// workspace en res.Worktree.
func (p Preparador) reservarYBootstrap(ctx context.Context, ws Workspace, tarjetaID, repoRuta string, res Resultado) (Resultado, error) {
	puerto, err := p.Puertos.Reservar(ctx, ws.Nombre, tarjetaID, ws.Puertos.Desde, ws.Puertos.Hasta)
	if err != nil {
		return res, fmt.Errorf("reservar puerto: %w", err)
	}
	res.Puerto = puerto

	if ws.Worktrees.Bootstrap == "" {
		return res, nil
	}
	log := filepath.Join(p.Home, "logs", "bootstrap", slugify(tarjetaID)+".log")
	if err := os.MkdirAll(filepath.Dir(log), 0o755); err != nil {
		return res, err
	}
	res.LogBootstrap = log
	if err := correrBootstrap(ctx, ws, tarjetaID, repoRuta, res, log); err != nil {
		return res, fmt.Errorf("%w (log: %s): %w", ErrBootstrap, log, err)
	}
	return res, nil
}

func correrBootstrap(ctx context.Context, ws Workspace, tarjetaID, repoRuta string, r Resultado, log string) error {
	f, err := os.Create(log)
	if err != nil {
		return err
	}
	defer f.Close()
	ctx, cancel := context.WithTimeout(ctx, TimeoutBootstrap)
	defer cancel()
	cmd := exec.CommandContext(ctx, ws.Worktrees.Bootstrap)
	cmd.Dir = r.Worktree
	extra := map[string]string{
		"AMNESIA_CARD":     tarjetaID,
		"AMNESIA_WORKTREE": r.Worktree,
		"AMNESIA_REPO":     repoRuta,
		"AMNESIA_BRANCH":   r.Rama,
	}
	if r.Puerto > 0 { // el worktree de una base no reserva puerto de tarjeta
		extra["PORT"] = strconv.Itoa(r.Puerto)
	}
	cmd.Env = EntornoProceso(ws, extra)
	cmd.Stdout, cmd.Stderr = f, f
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("timeout tras %s", TimeoutBootstrap)
		}
		return err
	}
	return nil
}

// BootstrapEn corre el bootstrap del workspace (worktrees.bootstrap) en dir, que
// es un worktree que amnesia creó fuera de Preparar, como el de la base con la
// que se compara una tarjeta. Sin bootstrap configurado no hace nada. La salida
// va a log. El script recibe las mismas variables que al preparar una tarjeta,
// salvo PORT (no hay puerto reservado) y AMNESIA_BRANCH (el worktree está suelto).
func BootstrapEn(ctx context.Context, ws Workspace, tarjetaID, repoRuta, dir, log string) error {
	if ws.Worktrees.Bootstrap == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(log), 0o755); err != nil {
		return err
	}
	return correrBootstrap(ctx, ws, tarjetaID, repoRuta, Resultado{Worktree: dir}, log)
}

func contiene(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// mismaRuta compara dos carpetas resolviendo enlaces simbólicos (las dos existen).
func mismaRuta(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}
