package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Integrar una subtarea es meter el trabajo de la hija en la madre: un
// `git merge --no-ff` de la rama de la hija en el worktree de la madre. Lo hace
// siempre una persona (nunca un agente) y deja el resultado a la vista:
//
//   - sin conflictos, el merge queda commiteado, la hija pasa a «hecho» y las dos
//     lo anotan en su bitácora;
//   - con conflictos, el merge se deja a medias en el worktree de la madre (como lo
//     deja git), se devuelve la lista de archivos y la persona los resuelve con la
//     vista Git de la madre o los pasa a un agente (RelevoDeConflicto). Volver a
//     integrar, ya resueltos, concluye la fusión.
//
// Integrar es idempotente: repetirlo con la fusión a medias solo informa de lo que
// falta, y con la hija ya integrada no vuelve a mezclar nada.

// Errores de la integración.
var (
	// ErrIntegrarSinMadre: la tarjeta no es una subtarea.
	ErrIntegrarSinMadre = errors.New("la tarjeta no es una subtarea: no tiene madre en la que integrar")
	// ErrIntegrarNoPosible: falta algo para integrar (worktree, rama) o el worktree
	// de la madre no está en condiciones. El mensaje dice qué.
	ErrIntegrarNoPosible = errors.New("no se puede integrar")
)

// tiempoMerge limita cada llamada a git de la integración (el merge corre los
// hooks del repo).
const tiempoMerge = 2 * time.Minute

// maxArchivosConflicto acota la lista de archivos que se devuelve y se anota.
const maxArchivosConflicto = 200

// Estados de una integración.
const (
	IntegracionIntegrada   = "integrada"    // se hizo el merge ahora
	IntegracionYaIntegrada = "ya-integrada" // la rama de la hija ya estaba en la de la madre
	IntegracionConflicto   = "conflicto"    // el merge quedó a medias: hay archivos que resolver
)

// PeticionIntegrar pide integrar una hija en su madre (o pasar su conflicto a un agente).
type PeticionIntegrar struct {
	Tablero string
	Tarjeta string // la hija
	Autor   domain.Autor
}

// ResultadoIntegrar es lo que quedó de integrar una hija.
type ResultadoIntegrar struct {
	// Estado es integrada, ya-integrada o conflicto.
	Estado    string   `json:"estado"`
	Hija      string   `json:"hija"`
	Madre     string   `json:"madre"`
	RamaHija  string   `json:"rama_hija"`
	RamaMadre string   `json:"rama_madre"`
	Repo      string   `json:"repo"`
	Worktree  string   `json:"worktree"` // el de la madre, donde está (o estuvo) el merge
	Commit    string   `json:"commit,omitempty"`
	Hecha     bool     `json:"hecha"`              // la hija está en la columna de rol hecho
	Archivos  []string `json:"archivos,omitempty"` // los que están en conflicto
	// Git es la ruta de la vista Git de la madre, donde se ven y se resuelven los
	// archivos en conflicto.
	Git    string   `json:"git,omitempty"`
	Avisos []string `json:"avisos,omitempty"`
}

// contextoIntegrar es lo que hace falta saber para integrar una hija.
type contextoIntegrar struct {
	ws                  workspace.Workspace
	hija, madre         domain.Tarjeta
	repo                string
	dirHija, dirMadre   string
	ramaHija, ramaMadre string
}

// Integrar hace el merge de la hija en su madre. Solo una persona integra: un
// agente recibe domain.ErrSoloPersona.
func (t *Trabajo) Integrar(ctx context.Context, p PeticionIntegrar) (ResultadoIntegrar, error) {
	if !p.Autor.EsPersona() {
		return ResultadoIntegrar{}, fmt.Errorf("integrar una subtarea: %w", domain.ErrSoloPersona)
	}
	t.muIntegrar.Lock()
	defer t.muIntegrar.Unlock()

	c, err := t.contextoIntegrar(ctx, p.Tablero, p.Tarjeta)
	if err != nil {
		return ResultadoIntegrar{}, err
	}
	res := ResultadoIntegrar{
		Hija: c.hija.ID, Madre: c.madre.ID, RamaHija: c.ramaHija, RamaMadre: c.ramaMadre, Repo: c.repo, Worktree: c.dirMadre,
		Git: "/api/tableros/" + p.Tablero + "/tarjetas/" + c.madre.ID + "/git",
	}
	if n := len(t.cambiosSinCommitear(ctx, c.ws, c.dirHija)); n > 0 {
		res.Avisos = append(res.Avisos, fmt.Sprintf("la subtarea tiene %d archivos con cambios sin commitear en su carpeta: no entran en la integración", n))
	}
	sha, err := t.puntaHija(ctx, c)
	if err != nil {
		return ResultadoIntegrar{}, err
	}

	// ¿Hay una fusión a medias en el worktree de la madre?
	if hay, err := t.fusionDeLaHija(ctx, c, sha); err != nil {
		return ResultadoIntegrar{}, err
	} else if hay {
		if archivos := t.archivosEnConflicto(ctx, c.ws, c.dirMadre); len(archivos) > 0 {
			res.Estado, res.Archivos = IntegracionConflicto, archivos
			return res, nil // sigue en conflicto: no se anota otra vez
		}
		// Resuelta y preparada a mano: se concluye la fusión.
		if _, err := t.gitIntegrar(ctx, c.ws, c.dirMadre, "commit", "--no-edit"); err != nil {
			return ResultadoIntegrar{}, noPosible("no se pudo concluir la fusión resuelta: %v", err)
		}
		res.Estado = IntegracionIntegrada
		return t.cerrarIntegracion(ctx, c, res, p.Autor), nil
	}

	// Con cambios sin commitear en la madre, un conflicto no se podría abortar sin
	// perderlos: se pide commitear antes.
	if sucios := t.cambiosSinCommitear(ctx, c.ws, c.dirMadre); len(sucios) > 0 {
		return ResultadoIntegrar{}, noPosible("el worktree de la madre tiene cambios sin commitear (%s): commitéalos antes de integrar", resumenArchivos(sucios))
	}

	if _, err := t.gitIntegrar(ctx, c.ws, c.dirMadre, "merge-base", "--is-ancestor", sha, "HEAD"); err == nil {
		// Que la rama de la hija esté en la historia de la madre no basta para darla
		// por integrada: también lo está una hija que aún no tiene commits propios (su
		// rama sigue en el punto del que salió). Una integración deja un merge cuyo
		// segundo padre es la hija; si en cambio su punta cuelga de la línea principal
		// de la madre, nunca se fusionó nada.
		if t.enLineaPrincipal(ctx, c.ws, c.dirMadre, sha) {
			return ResultadoIntegrar{}, noPosible("la subtarea %s no tiene commits propios que integrar (su rama %s no se ha separado de %s): commitea su trabajo en su carpeta antes", c.hija.ID, c.ramaHija, c.ramaMadre)
		}
		res.Estado = IntegracionYaIntegrada
		return t.cerrarIntegracion(ctx, c, res, p.Autor), nil
	}

	msg := fmt.Sprintf("Integra la subtarea %s: %s", c.hija.ID, unaLinea(c.hija.Titulo, 100))
	if _, err := t.gitIntegrar(ctx, c.ws, c.dirMadre, "merge", "--no-ff", "-m", msg, sha); err != nil {
		if archivos := t.archivosEnConflicto(ctx, c.ws, c.dirMadre); len(archivos) > 0 {
			res.Estado, res.Archivos = IntegracionConflicto, archivos
			t.anotarConflicto(ctx, c, archivos, p.Autor)
			return res, nil
		}
		return ResultadoIntegrar{}, noPosible("git no pudo fusionar %s en %s: %v", c.ramaHija, c.ramaMadre, err)
	}
	res.Estado = IntegracionIntegrada
	return t.cerrarIntegracion(ctx, c, res, p.Autor), nil
}

// RelevoDeConflicto pasa a un agente el conflicto de integrar una hija: arma el
// relevo de la madre (c2), cuya hoja lleva los archivos en conflicto, y lo anota
// en su bitácora. La persona sigue con «Seguir con…» sobre la madre. Sin
// conflicto en el worktree de la madre, no hay nada que pasar.
func (t *Trabajo) RelevoDeConflicto(ctx context.Context, p PeticionIntegrar) (Relevo, error) {
	if !p.Autor.EsPersona() {
		return Relevo{}, fmt.Errorf("pasar un conflicto de integración: %w", domain.ErrSoloPersona)
	}
	t.muIntegrar.Lock()
	c, err := t.contextoIntegrar(ctx, p.Tablero, p.Tarjeta)
	var archivos []string
	if err == nil {
		archivos, err = t.conflictoDeLaHija(ctx, c)
	}
	t.muIntegrar.Unlock()
	if err != nil {
		return Relevo{}, err
	}
	if len(archivos) == 0 {
		return Relevo{}, noPosible("la madre %s no tiene conflictos de integración que pasar", c.madre.ID)
	}
	r, err := t.ArmarRelevo(ctx, PeticionRelevo{
		Tablero: p.Tablero, Tarjeta: c.madre.ID, Repo: c.repo,
		Integrando: fmt.Sprintf("fusión en curso de la subtarea %s «%s» (rama %s) en esta rama", c.hija.ID, unaLinea(c.hija.Titulo, 60), c.ramaHija),
	})
	if err != nil {
		return Relevo{}, err
	}
	_ = t.Svc.Nota(ctx, p.Tablero, c.madre.ID, p.Autor, fmt.Sprintf("conflicto de integrar %s pasado a un agente: relevo armado con %s", c.hija.ID, resumenArchivos(archivos)))
	return r, nil
}

// conflictoDeLaHija devuelve los archivos en conflicto de la madre solo si la
// fusión a medias es la de esta hija: el relevo no le atribuye el conflicto de
// otra hija o de una rama ajena. Con t.muIntegrar tomado.
func (t *Trabajo) conflictoDeLaHija(ctx context.Context, c contextoIntegrar) ([]string, error) {
	archivos := t.archivosEnConflicto(ctx, c.ws, c.dirMadre)
	if len(archivos) == 0 {
		return nil, nil
	}
	sha, err := t.puntaHija(ctx, c)
	if err != nil {
		return nil, err
	}
	hay, err := t.fusionDeLaHija(ctx, c, sha)
	if err != nil {
		return nil, err
	}
	if !hay {
		return nil, noPosible("los conflictos de la madre %s no son de una fusión de la subtarea %s", c.madre.ID, c.hija.ID)
	}
	return archivos, nil
}

// puntaHija es el commit de la punta de la rama de la hija.
func (t *Trabajo) puntaHija(ctx context.Context, c contextoIntegrar) (string, error) {
	sha, err := t.gitIntegrar(ctx, c.ws, c.dirMadre, "rev-parse", "--verify", "--quiet", "refs/heads/"+c.ramaHija+"^{commit}")
	if err != nil {
		return "", noPosible("la rama %s de la subtarea no existe en el repo", c.ramaHija)
	}
	return strings.TrimSpace(sha), nil
}

// fusionDeLaHija dice si el worktree de la madre tiene una fusión a medias y si
// es la de la hija con su punta sha. Una fusión de otra rama, o la de la hija con
// una punta anterior (siguió commiteando), da un error que lo explica.
func (t *Trabajo) fusionDeLaHija(ctx context.Context, c contextoIntegrar, sha string) (bool, error) {
	mh, ok := t.mergeHead(ctx, c.ws, c.dirMadre)
	switch {
	case !ok:
		return false, nil
	case mh == sha:
		return true, nil
	}
	if _, err := t.gitIntegrar(ctx, c.ws, c.dirMadre, "merge-base", "--is-ancestor", mh, sha); err == nil {
		return true, noPosible("la subtarea %s avanzó desde el conflicto: concluye (git commit) o aborta (git merge --abort) la fusión en curso en el worktree de la madre antes de integrarla otra vez", c.hija.ID)
	}
	return true, noPosible("el worktree de la madre tiene otra fusión sin concluir: termínala (o aborta con git merge --abort) antes de integrar %s", c.hija.ID)
}

// contextoIntegrar resuelve la hija, su madre y dónde están las dos en este host.
func (t *Trabajo) contextoIntegrar(ctx context.Context, tablero, id string) (contextoIntegrar, error) {
	ws, ok := t.Workspace(tablero)
	if !ok {
		return contextoIntegrar{}, fmt.Errorf("%w: %s", ErrSinWorkspace, tablero)
	}
	hija, err := t.Svc.Tarjeta(tablero, id)
	if err != nil {
		return contextoIntegrar{}, err
	}
	if hija.Padre == "" {
		return contextoIntegrar{}, fmt.Errorf("%w: %s", ErrIntegrarSinMadre, hija.ID)
	}
	madre, err := t.Svc.Tarjeta(tablero, hija.Padre)
	if err != nil {
		return contextoIntegrar{}, fmt.Errorf("la madre %s de %s: %w", hija.Padre, hija.ID, err)
	}
	c := contextoIntegrar{ws: ws, hija: hija, madre: madre}

	// El repo es el último de la hija que tiene worktree en este host y del que la
	// madre también tiene el suyo.
	hayHija := false
	for i := len(hija.Repos) - 1; i >= 0; i-- {
		repo := hija.Repos[i].Repo
		rh, okH := worktreeDeTarjeta(hija, ws, repo)
		if !okH {
			continue
		}
		hayHija = true
		rm, okM := worktreeDeTarjeta(madre, ws, repo)
		if !okM {
			continue
		}
		c.repo = repo
		c.dirHija = strings.TrimPrefix(rh.Worktree, ws.Host+":")
		c.dirMadre = strings.TrimPrefix(rm.Worktree, ws.Host+":")
		c.ramaHija, c.ramaMadre = rh.Rama, rm.Rama
		break
	}
	switch {
	case c.repo == "" && !hayHija:
		return c, noPosible("la subtarea %s no tiene worktree en este host: trabájala antes de integrarla", hija.ID)
	case c.repo == "":
		return c, noPosible("la madre %s no tiene worktree del repo de la subtarea en este host: trabaja la madre antes de integrar", madre.ID)
	}

	// La rama de verdad es la que tiene ahora el worktree: quien trabaja en él pudo
	// cambiarla. La madre debe estar en una rama, y la que su tarjeta registra.
	if r := ramaDe(ctx, c.dirHija); r != "" {
		c.ramaHija = r
	}
	if c.ramaHija == "" {
		return c, noPosible("la subtarea %s no tiene rama (su worktree está con HEAD suelto)", hija.ID)
	}
	actual := ramaDe(ctx, c.dirMadre)
	switch {
	case actual == "":
		return c, noPosible("el worktree de la madre %s está con HEAD suelto: vuelve a su rama antes de integrar", madre.ID)
	case c.ramaMadre != "" && actual != c.ramaMadre:
		return c, noPosible("el worktree de la madre %s está en la rama %s, no en %s: vuelve a ella antes de integrar", madre.ID, actual, c.ramaMadre)
	}
	c.ramaMadre = actual
	if c.ramaHija == c.ramaMadre {
		return c, noPosible("la subtarea y su madre están en la misma rama (%s): no hay nada que integrar", c.ramaHija)
	}
	return c, nil
}

// cerrarIntegracion pasa la hija a hecho y lo anota en la bitácora de las dos. Es
// lo que sigue a un merge hecho (ahora o a mano): sus fallos no deshacen el merge,
// se devuelven como avisos. Repetirlo con la hija ya hecha no anota otra vez.
func (t *Trabajo) cerrarIntegracion(ctx context.Context, c contextoIntegrar, res ResultadoIntegrar, autor domain.Autor) ResultadoIntegrar {
	if sha, err := t.gitIntegrar(ctx, c.ws, c.dirMadre, "rev-parse", "--short", "HEAD"); err == nil {
		res.Commit = strings.TrimSpace(sha)
	}
	tab, errTab := t.Svc.Tablero(c.hija.Tablero)
	colHecho, hayHecho := tab.ConRol(domain.RolHecho)
	yaHecha := errTab == nil && hayHecho && c.hija.Estado == colHecho.ID
	if res.Estado == IntegracionYaIntegrada && yaHecha {
		res.Hecha = true
		return res // nada que cambiar: es solo una consulta repetida
	}
	// Sin columna de hecho (o sin tablero) no se sabe por la columna si ya se cerró:
	// lo dice la bitácora de la hija, para no anotar otra vez al repetir.
	if res.Estado == IntegracionYaIntegrada && !yaHecha && (errTab != nil || !hayHecho) && yaAnotada(c) {
		return res
	}
	switch {
	case errTab != nil:
		res.Avisos = append(res.Avisos, "no se pudo leer el tablero: la subtarea no pasó a hecho")
	case !hayHecho:
		res.Avisos = append(res.Avisos, "el tablero no tiene columna de hecho: la subtarea no cambió de columna")
	case yaHecha:
		res.Hecha = true
	default:
		if _, err := t.Svc.Mover(ctx, c.hija.Tablero, c.hija.ID, autor, colHecho.ID); err != nil {
			res.Avisos = append(res.Avisos, "la subtarea no pasó a «"+colHecho.Nombre+"»: "+err.Error())
		} else {
			res.Hecha = true
		}
	}
	como := "merge --no-ff"
	if res.Estado == IntegracionYaIntegrada {
		como = "ya estaba fusionada"
	}
	detalle := fmt.Sprintf("%s → %s, %s", c.ramaHija, c.ramaMadre, como)
	if res.Commit != "" {
		detalle += ", commit " + res.Commit
	}
	if err := t.Svc.Nota(ctx, c.madre.Tablero, c.madre.ID, autor, fmt.Sprintf("subtarea %s integrada (%s)", c.hija.ID, detalle)); err != nil {
		res.Avisos = append(res.Avisos, "no se anotó en la bitácora de la madre: "+err.Error())
	}
	if err := t.Svc.Nota(ctx, c.hija.Tablero, c.hija.ID, autor, fmt.Sprintf("integrada en %s (%s)", c.madre.ID, detalle)); err != nil {
		res.Avisos = append(res.Avisos, "no se anotó en la bitácora de la subtarea: "+err.Error())
	}
	return res
}

// yaAnotada dice si la bitácora de la hija ya registra su integración en la madre.
func yaAnotada(c contextoIntegrar) bool {
	for _, e := range c.hija.Bitacora {
		if strings.HasPrefix(e.Texto, "integrada en "+c.madre.ID+" (") {
			return true
		}
	}
	return false
}

// anotarConflicto deja en la bitácora de la madre y de la hija que integrar
// terminó en conflicto (una vez, al intentarlo).
func (t *Trabajo) anotarConflicto(ctx context.Context, c contextoIntegrar, archivos []string, autor domain.Autor) {
	_ = t.Svc.Nota(ctx, c.madre.Tablero, c.madre.ID, autor, fmt.Sprintf("integrar %s dejó conflicto en %s: se resuelve en esta carpeta", c.hija.ID, resumenArchivos(archivos)))
	_ = t.Svc.Nota(ctx, c.hija.Tablero, c.hija.ID, autor, fmt.Sprintf("integrar en %s dejó conflicto en %s", c.madre.ID, resumenArchivos(archivos)))
}

// ---- Git ----

// noPosible arma un ErrIntegrarNoPosible con el motivo.
func noPosible(formato string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrIntegrarNoPosible, fmt.Sprintf(formato, a...))
}

// resumenArchivos nombra hasta tres archivos y cuenta el resto.
func resumenArchivos(as []string) string {
	if len(as) == 0 {
		return "ningún archivo"
	}
	if len(as) == 1 {
		return "1 archivo (" + unaLinea(as[0], 80) + ")"
	}
	n := min(len(as), 3)
	nombres := make([]string, n)
	for i := range n {
		nombres[i] = unaLinea(as[i], 80)
	}
	s := fmt.Sprintf("%d archivos (%s", len(as), strings.Join(nombres, ", "))
	if len(as) > n {
		s += fmt.Sprintf(" y %d más", len(as)-n)
	}
	return s + ")"
}

// gitIntegrar corre git en dir con el entorno del workspace (no el del daemon),
// sin preguntas ni editor, y devuelve su salida. Un fallo trae lo que git dijo.
func (t *Trabajo) gitIntegrar(ctx context.Context, ws workspace.Workspace, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, tiempoMerge)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = workspace.EntornoProceso(ws, map[string]string{
		"LC_ALL": "C", "GIT_TERMINAL_PROMPT": "0", "GIT_EDITOR": "true", "GIT_MERGE_AUTOEDIT": "no",
	})
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("git %s: %w", args[0], ctx.Err())
		}
		if m := unaLinea(errb.String()+" "+out.String(), 300); m != "" {
			return out.String(), fmt.Errorf("git %s: %s", args[0], m)
		}
		return out.String(), fmt.Errorf("git %s: %w", args[0], err)
	}
	return out.String(), nil
}

// mergeHead es el commit que se está fusionando en dir, si hay una fusión a medias.
func (t *Trabajo) mergeHead(ctx context.Context, ws workspace.Workspace, dir string) (string, bool) {
	out, err := t.gitIntegrar(ctx, ws, dir, "rev-parse", "--verify", "--quiet", "MERGE_HEAD")
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(out), true
}

// enLineaPrincipal dice si sha está en la línea de primeros padres de HEAD en dir:
// los commits que la rama ha ido sumando por sí misma, sin contar lo que entró por
// el segundo padre de un merge. Lo que git no sabe decir se da por que no.
func (t *Trabajo) enLineaPrincipal(ctx context.Context, ws workspace.Workspace, dir, sha string) bool {
	cabeza, err := t.gitIntegrar(ctx, ws, dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return false
	}
	if strings.TrimSpace(cabeza) == sha {
		return true
	}
	// Cada línea es «commit padre1 [padre2…]» de lo que HEAD tiene y sha no: sha está
	// en la línea principal si algún commit de esos cuelga de él por su primer padre.
	out, err := t.gitIntegrar(ctx, ws, dir, "rev-list", "--first-parent", "--parents", sha+"..HEAD")
	if err != nil {
		return false
	}
	for _, l := range strings.Split(out, "\n") {
		if campos := strings.Fields(l); len(campos) >= 2 && campos[1] == sha {
			return true
		}
	}
	return false
}

// archivosEnConflicto son los archivos sin resolver de la fusión de dir (vacío si
// no hay o si git no responde).
func (t *Trabajo) archivosEnConflicto(ctx context.Context, ws workspace.Workspace, dir string) []string {
	out, err := t.gitIntegrar(ctx, ws, dir, "diff", "--name-only", "--diff-filter=U", "-z")
	if err != nil {
		return nil
	}
	return listaNUL(out, maxArchivosConflicto)
}

// cambiosSinCommitear son los archivos con seguimiento que difieren de HEAD en dir.
func (t *Trabajo) cambiosSinCommitear(ctx context.Context, ws workspace.Workspace, dir string) []string {
	out, err := t.gitIntegrar(ctx, ws, dir, "status", "--porcelain", "--untracked-files=no", "-z")
	if err != nil {
		return nil
	}
	var rutas []string
	campos := strings.Split(out, "\x00")
	for i := 0; i < len(campos); i++ {
		c := campos[i]
		if len(c) < 4 {
			continue
		}
		rutas = append(rutas, c[3:])
		if c[0] == 'R' || c[0] == 'C' { // el siguiente campo es el origen del renombrado
			i++
		}
	}
	return rutas
}

// listaNUL parte una lista de rutas separadas por NUL, con a lo sumo max.
func listaNUL(s string, max int) []string {
	var out []string
	for _, r := range strings.Split(s, "\x00") {
		if r = strings.TrimSpace(r); r != "" {
			out = append(out, r)
			if len(out) == max {
				break
			}
		}
	}
	return out
}
