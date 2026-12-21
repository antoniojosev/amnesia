package app

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// madreEHija es un repo real con la madre y una hija con su worktree cada una (la
// rama de la hija sale de la de la madre, como hace Trabajar), registrados en sus
// tarjetas. Los dos worktrees parten con conflicto.txt commiteado.
type madreEHija struct {
	e                   *entornoSesiones
	madre, hija         domain.Tarjeta
	dirMadre, dirHija   string
	ramaMadre, ramaHija string
}

func nuevaMadreEHija(t *testing.T) *madreEHija {
	t.Helper()
	return nuevaMadreEHijaCon(t, nil)
}

// nuevaMadreEHijaCon es nuevaMadreEHija con un paso antes de crear las tarjetas.
func nuevaMadreEHijaCon(t *testing.T, antes func(*entornoSesiones)) *madreEHija {
	t.Helper()
	e := nuevoEntornoSesiones(t)
	if antes != nil {
		antes(e)
	}
	// La identidad de los merges sale del entorno del workspace, no de la máquina.
	e.ws.Identidad.Env = map[string]string{
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com",
	}
	e.tr.UsarWorkspaces([]workspace.Workspace{e.ws})
	raiz := filepath.Dir(e.repo)
	m := &madreEHija{
		e: e, ramaMadre: "feature/madre", ramaHija: "feature/hija",
		dirMadre: filepath.Join(raiz, "web-madre"), dirHija: filepath.Join(raiz, "web-hija"),
	}
	gitSalida(t, e.repo, "worktree", "add", "-q", "-b", m.ramaMadre, m.dirMadre, "main")
	if err := os.WriteFile(filepath.Join(m.dirMadre, "conflicto.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitSalida(t, m.dirMadre, "add", "conflicto.txt")
	gitSalida(t, m.dirMadre, "commit", "-q", "-m", "base del conflicto")
	gitSalida(t, e.repo, "worktree", "add", "-q", "-b", m.ramaHija, m.dirHija, m.ramaMadre)

	var err error
	if m.madre, err = e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{Titulo: "Mapa por estado"}); err != nil {
		t.Fatal(err)
	}
	if m.hija, err = e.tr.Svc.CrearSubtarea(e.ctx, "ls", olga, NuevaSubtarea{Padre: m.madre.ID, Titulo: "Endpoint de estados"}); err != nil {
		t.Fatal(err)
	}
	reg := func(id, rama, base, dir string) {
		repos := []domain.RepoTrabajo{{Repo: filepath.Base(e.repo), Rama: rama, Base: base, Worktree: "h:" + dir}}
		if err := e.tr.Svc.Campo(e.ctx, "ls", id, sistema(), "repos", repos); err != nil {
			t.Fatal(err)
		}
	}
	reg(m.madre.ID, m.ramaMadre, "main", m.dirMadre)
	reg(m.hija.ID, m.ramaHija, m.ramaMadre, m.dirHija)
	return m
}

// escribirYCommitear escribe un archivo en dir y lo commitea.
func escribirYCommitear(t *testing.T, dir, archivo, contenido, mensaje string) {
	t.Helper()
	ruta := filepath.Join(dir, archivo)
	if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ruta, []byte(contenido), 0o644); err != nil {
		t.Fatal(err)
	}
	gitSalida(t, dir, "add", archivo)
	gitSalida(t, dir, "commit", "-q", "-m", mensaje)
}

func (m *madreEHija) integrar(t *testing.T) (ResultadoIntegrar, error) {
	t.Helper()
	return m.e.tr.Integrar(m.e.ctx, PeticionIntegrar{Tablero: "ls", Tarjeta: m.hija.ID, Autor: olga})
}

func (m *madreEHija) tarjeta(t *testing.T, id string) domain.Tarjeta {
	t.Helper()
	tj, err := m.e.tr.Svc.Tarjeta("ls", id)
	if err != nil {
		t.Fatal(err)
	}
	return tj
}

func bitacoraContiene(tj domain.Tarjeta, partes ...string) bool {
	for _, e := range tj.Bitacora {
		ok := true
		for _, p := range partes {
			ok = ok && strings.Contains(e.Texto, p)
		}
		if ok {
			return true
		}
	}
	return false
}

func hayMergeEnCurso(dir string) bool {
	return exec.Command("git", "-C", dir, "rev-parse", "-q", "--verify", "MERGE_HEAD").Run() == nil
}

// Integración limpia: merge --no-ff de la hija en el worktree de la madre (dos
// padres), la hija pasa a hecho y las dos lo anotan en su bitácora.
func TestIntegrarSinConflictos(t *testing.T) {
	m := nuevaMadreEHija(t)
	escribirYCommitear(t, m.dirMadre, "de-la-madre.txt", "madre\n", "trabajo de la madre")
	escribirYCommitear(t, m.dirHija, "de-la-hija.txt", "hija\n", "trabajo de la hija")
	// La madre avanzó después de crear la hija: el merge no es un avance rápido.
	escribirYCommitear(t, m.dirMadre, "otro.txt", "otro\n", "la madre sigue")

	res, err := m.integrar(t)
	if err != nil {
		t.Fatal(err)
	}
	if res.Estado != IntegracionIntegrada || !res.Hecha || len(res.Archivos) != 0 || res.Commit == "" || len(res.Avisos) != 0 {
		t.Fatalf("resultado: %+v", res)
	}
	if res.RamaHija != m.ramaHija || res.RamaMadre != m.ramaMadre || res.Worktree != m.dirMadre || res.Git != "/api/tableros/ls/tarjetas/"+m.madre.ID+"/git" {
		t.Fatalf("resultado: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(m.dirMadre, "de-la-hija.txt")); err != nil {
		t.Fatalf("el trabajo de la hija debe estar en el worktree de la madre: %v", err)
	}
	if padres := strings.Fields(gitSalida(t, m.dirMadre, "rev-list", "--parents", "-n", "1", "HEAD")); len(padres) != 3 {
		t.Fatalf("debe ser un merge --no-ff con dos padres: %v", padres)
	}
	if got := gitSalida(t, m.dirMadre, "log", "-1", "--format=%s"); !strings.Contains(got, m.hija.ID) {
		t.Fatalf("el merge nombra la subtarea: %q", got)
	}
	if got := gitSalida(t, m.dirMadre, "status", "--porcelain"); got != "" {
		t.Fatalf("la madre queda limpia: %q", got)
	}
	if hayMergeEnCurso(m.dirMadre) {
		t.Fatal("no queda fusión a medias")
	}

	hija, madre := m.tarjeta(t, m.hija.ID), m.tarjeta(t, m.madre.ID)
	if hija.Estado != "hecho" {
		t.Fatalf("la hija pasa a hecho: %q", hija.Estado)
	}
	if !bitacoraContiene(hija, "integrada en "+m.madre.ID, m.ramaHija, m.ramaMadre) || !bitacoraContiene(madre, "subtarea "+m.hija.ID+" integrada", res.Commit) {
		t.Fatalf("las dos bitácoras lo anotan:\nhija %+v\nmadre %+v", hija.Bitacora, madre.Bitacora)
	}
	if e := hija.Bitacora[len(hija.Bitacora)-1]; e.Autor.ID != "olga" || e.Autor.Tipo != domain.AutorPersona {
		t.Fatalf("lo anota la persona que integra: %+v", e.Autor)
	}

	// Repetir no vuelve a mezclar ni a anotar: la hija ya estaba integrada y hecha.
	antes := len(m.tarjeta(t, m.madre.ID).Bitacora)
	rep, err := m.integrar(t)
	if err != nil || rep.Estado != IntegracionYaIntegrada || !rep.Hecha {
		t.Fatalf("repetir: %v %+v", err, rep)
	}
	if n := len(m.tarjeta(t, m.madre.ID).Bitacora); n != antes {
		t.Fatalf("repetir no anota otra vez: %d → %d", antes, n)
	}
}

// Conflicto detectado (con la lista de archivos y sin pasar la hija a hecho),
// resuelto a mano en la carpeta de la madre y reintegrado.
func TestIntegrarConConflictoResueltoAManoYReintegrado(t *testing.T) {
	m := nuevaMadreEHija(t)
	escribirYCommitear(t, m.dirHija, "conflicto.txt", "versión de la hija\n", "la hija toca el archivo")
	escribirYCommitear(t, m.dirHija, "limpio.txt", "sin problema\n", "la hija añade otro")
	escribirYCommitear(t, m.dirMadre, "conflicto.txt", "versión de la madre\n", "la madre toca el mismo archivo")

	res, err := m.integrar(t)
	if err != nil {
		t.Fatal(err)
	}
	if res.Estado != IntegracionConflicto || len(res.Archivos) != 1 || res.Archivos[0] != "conflicto.txt" || res.Hecha || res.Commit != "" {
		t.Fatalf("debe detectar el conflicto: %+v", res)
	}
	if res.Git != "/api/tableros/ls/tarjetas/"+m.madre.ID+"/git" {
		t.Fatalf("enlace a la vista Git de la madre: %q", res.Git)
	}
	if !hayMergeEnCurso(m.dirMadre) {
		t.Fatal("el merge queda a medias en la madre, donde se resuelve")
	}
	if st := m.tarjeta(t, m.hija.ID).Estado; st == "hecho" {
		t.Fatalf("con conflicto la hija no pasa a hecho: %q", st)
	}
	if !bitacoraContiene(m.tarjeta(t, m.madre.ID), "dejó conflicto", "conflicto.txt") || !bitacoraContiene(m.tarjeta(t, m.hija.ID), "dejó conflicto", "conflicto.txt") {
		t.Fatal("el conflicto queda anotado en las dos bitácoras")
	}

	// Mientras siga sin resolver, volver a integrar solo informa (sin otro merge ni otra nota).
	notas := len(m.tarjeta(t, m.madre.ID).Bitacora)
	otra, err := m.integrar(t)
	if err != nil || otra.Estado != IntegracionConflicto || len(otra.Archivos) != 1 {
		t.Fatalf("sigue en conflicto: %v %+v", err, otra)
	}
	if n := len(m.tarjeta(t, m.madre.ID).Bitacora); n != notas {
		t.Fatalf("no se anota otra vez: %d → %d", notas, n)
	}

	// La persona lo resuelve y lo commitea con la vista Git; reintegrar lo reconoce.
	if err := os.WriteFile(filepath.Join(m.dirMadre, "conflicto.txt"), []byte("resuelto a mano\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitSalida(t, m.dirMadre, "add", "conflicto.txt")
	gitSalida(t, m.dirMadre, "commit", "-q", "--no-edit")
	fin, err := m.integrar(t)
	if err != nil {
		t.Fatal(err)
	}
	if fin.Estado != IntegracionYaIntegrada || !fin.Hecha || len(fin.Archivos) != 0 {
		t.Fatalf("reintegrar tras resolver: %+v", fin)
	}
	if st := m.tarjeta(t, m.hija.ID).Estado; st != "hecho" {
		t.Fatalf("resuelto, la hija pasa a hecho: %q", st)
	}
	if !bitacoraContiene(m.tarjeta(t, m.hija.ID), "integrada en "+m.madre.ID) || !bitacoraContiene(m.tarjeta(t, m.madre.ID), "subtarea "+m.hija.ID+" integrada") {
		t.Fatal("la integración queda anotada en las dos bitácoras")
	}
	if got, _ := os.ReadFile(filepath.Join(m.dirMadre, "conflicto.txt")); string(got) != "resuelto a mano\n" {
		t.Fatalf("queda lo resuelto: %q", got)
	}
}

// Si la persona resolvió y preparó los archivos pero no hizo commit, reintegrar
// concluye la fusión.
func TestIntegrarConcluyeLaFusionResueltaYPreparada(t *testing.T) {
	m := nuevaMadreEHija(t)
	escribirYCommitear(t, m.dirHija, "conflicto.txt", "hija\n", "hija")
	escribirYCommitear(t, m.dirMadre, "conflicto.txt", "madre\n", "madre")
	if res, err := m.integrar(t); err != nil || res.Estado != IntegracionConflicto {
		t.Fatalf("%v %+v", err, res)
	}
	if err := os.WriteFile(filepath.Join(m.dirMadre, "conflicto.txt"), []byte("resuelto\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitSalida(t, m.dirMadre, "add", "conflicto.txt")

	res, err := m.integrar(t)
	if err != nil || res.Estado != IntegracionIntegrada || !res.Hecha || res.Commit == "" {
		t.Fatalf("debe concluir la fusión: %v %+v", err, res)
	}
	if hayMergeEnCurso(m.dirMadre) {
		t.Fatal("la fusión quedó concluida")
	}
	if padres := strings.Fields(gitSalida(t, m.dirMadre, "rev-list", "--parents", "-n", "1", "HEAD")); len(padres) != 3 {
		t.Fatalf("el commit concluye el merge de la hija: %v", padres)
	}
}

// Nunca integra un agente: ni siquiera con una hija lista, y no toca el repo.
func TestIntegrarRechazaAUnAgente(t *testing.T) {
	m := nuevaMadreEHija(t)
	escribirYCommitear(t, m.dirHija, "de-la-hija.txt", "hija\n", "trabajo de la hija")
	cabeza := gitSalida(t, m.dirMadre, "rev-parse", "HEAD")

	for _, a := range []domain.Autor{agenteA, {Tipo: domain.AutorSistema, ID: "amnesia"}, {Tipo: domain.AutorPersona}} {
		_, err := m.e.tr.Integrar(m.e.ctx, PeticionIntegrar{Tablero: "ls", Tarjeta: m.hija.ID, Autor: a})
		if !errors.Is(err, domain.ErrSoloPersona) {
			t.Fatalf("autor %+v: %v", a, err)
		}
		if _, err := m.e.tr.RelevoDeConflicto(m.e.ctx, PeticionIntegrar{Tablero: "ls", Tarjeta: m.hija.ID, Autor: a}); !errors.Is(err, domain.ErrSoloPersona) {
			t.Fatalf("relevo, autor %+v: %v", a, err)
		}
	}
	if got := gitSalida(t, m.dirMadre, "rev-parse", "HEAD"); got != cabeza {
		t.Fatal("un agente no puede mover la rama de la madre")
	}
	if st := m.tarjeta(t, m.hija.ID).Estado; st == "hecho" {
		t.Fatalf("la hija no cambia: %q", st)
	}
}

// Lo que impide integrar se explica en vez de arriesgar el árbol de la madre.
func TestIntegrarNoPosible(t *testing.T) {
	m := nuevaMadreEHija(t)
	escribirYCommitear(t, m.dirHija, "de-la-hija.txt", "hija\n", "trabajo de la hija")

	// Una tarjeta que no es subtarea.
	if _, err := m.e.tr.Integrar(m.e.ctx, PeticionIntegrar{Tablero: "ls", Tarjeta: m.madre.ID, Autor: olga}); !errors.Is(err, ErrIntegrarSinMadre) {
		t.Fatalf("sin madre: %v", err)
	}
	if _, err := m.e.tr.Integrar(m.e.ctx, PeticionIntegrar{Tablero: "ls", Tarjeta: "LS-099", Autor: olga}); !errors.Is(err, domain.ErrTarjetaNoExiste) {
		t.Fatalf("no existe: %v", err)
	}
	if _, err := m.e.tr.Integrar(m.e.ctx, PeticionIntegrar{Tablero: "no-hay", Tarjeta: m.hija.ID, Autor: olga}); !errors.Is(err, ErrSinWorkspace) {
		t.Fatalf("sin workspace: %v", err)
	}

	// Cambios sin commitear en la madre: no se integra (un conflicto no se podría abortar sin perderlos).
	if err := os.WriteFile(filepath.Join(m.dirMadre, "conflicto.txt"), []byte("a medias\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.integrar(t); !errors.Is(err, ErrIntegrarNoPosible) || !strings.Contains(err.Error(), "conflicto.txt") {
		t.Fatalf("madre con cambios sin commitear: %v", err)
	}
	gitSalida(t, m.dirMadre, "checkout", "--", "conflicto.txt")

	// Otra fusión a medias en la madre (de una rama que no es la de la hija): no se
	// toca su MERGE_HEAD ni se mezcla encima.
	gitSalida(t, m.e.repo, "branch", "ajena", "feature/madre")
	gitSalida(t, m.e.repo, "worktree", "add", "-q", m.dirAjena(), "ajena")
	escribirYCommitear(t, m.dirAjena(), "conflicto.txt", "versión ajena\n", "otra rama toca el archivo")
	escribirYCommitear(t, m.dirMadre, "conflicto.txt", "versión de la madre\n", "la madre toca el archivo")
	if out, err := exec.Command("git", "-C", m.dirMadre, "-c", "user.name=t", "-c", "user.email=t@example.com", "merge", "--no-ff", "-m", "ajena", "ajena").CombinedOutput(); err == nil {
		t.Fatalf("la fusión ajena debía quedar en conflicto: %s", out)
	}
	ajena := gitSalida(t, m.dirMadre, "rev-parse", "MERGE_HEAD")
	if _, err := m.integrar(t); !errors.Is(err, ErrIntegrarNoPosible) || !strings.Contains(err.Error(), "otra fusión") {
		t.Fatalf("madre con otra fusión a medias: %v", err)
	}
	if got := gitSalida(t, m.dirMadre, "rev-parse", "MERGE_HEAD"); got != ajena {
		t.Fatalf("la fusión ajena queda intacta: %s → %s", ajena, got)
	}
	if st := m.tarjeta(t, m.hija.ID).Estado; st == "hecho" {
		t.Fatalf("la hija no cambia: %q", st)
	}
	gitSalida(t, m.dirMadre, "merge", "--abort")

	// La madre con HEAD suelto: sin rama no hay dónde integrar.
	gitSalida(t, m.dirMadre, "checkout", "-q", "--detach")
	if _, err := m.integrar(t); !errors.Is(err, ErrIntegrarNoPosible) || !strings.Contains(err.Error(), "HEAD suelto") {
		t.Fatalf("madre con HEAD suelto: %v", err)
	}
	gitSalida(t, m.dirMadre, "checkout", "-q", m.ramaMadre)

	// La madre en otra rama que la que registra su tarjeta.
	gitSalida(t, m.dirMadre, "checkout", "-q", "-b", "otra")
	if _, err := m.integrar(t); !errors.Is(err, ErrIntegrarNoPosible) || !strings.Contains(err.Error(), "otra") {
		t.Fatalf("madre en otra rama: %v", err)
	}
	gitSalida(t, m.dirMadre, "checkout", "-q", m.ramaMadre)

	// La hija sin worktree en este host.
	sin, err := m.e.tr.Svc.CrearSubtarea(m.e.ctx, "ls", olga, NuevaSubtarea{Padre: m.madre.ID, Titulo: "Sin trabajar"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.e.tr.Integrar(m.e.ctx, PeticionIntegrar{Tablero: "ls", Tarjeta: sin.ID, Autor: olga}); !errors.Is(err, ErrIntegrarNoPosible) || !strings.Contains(err.Error(), "worktree") {
		t.Fatalf("hija sin worktree: %v", err)
	}

	// Con todo en orden, integra.
	if res, err := m.integrar(t); err != nil || res.Estado != IntegracionIntegrada {
		t.Fatalf("%v %+v", err, res)
	}
}

// dirAjena es una tercera carpeta, para la rama de una fusión que no es la de la hija.
func (m *madreEHija) dirAjena() string { return filepath.Join(filepath.Dir(m.dirMadre), "web-ajena") }

// La subtarea y su madre en la misma rama: no hay nada que integrar y no se mueve nada.
func TestIntegrarMismaRamaNoPosible(t *testing.T) {
	m := nuevaMadreEHija(t)
	escribirYCommitear(t, m.dirMadre, "de-la-madre.txt", "madre\n", "trabajo de la madre")
	// La hija apunta a la carpeta y la rama de la madre.
	repos := []domain.RepoTrabajo{{Repo: filepath.Base(m.e.repo), Rama: m.ramaMadre, Base: "main", Worktree: "h:" + m.dirMadre}}
	if err := m.e.tr.Svc.Campo(m.e.ctx, "ls", m.hija.ID, sistema(), "repos", repos); err != nil {
		t.Fatal(err)
	}
	cabeza := gitSalida(t, m.dirMadre, "rev-parse", "HEAD")

	_, err := m.integrar(t)
	if !errors.Is(err, ErrIntegrarNoPosible) || !strings.Contains(err.Error(), "misma rama") {
		t.Fatalf("misma rama: %v", err)
	}
	if gitSalida(t, m.dirMadre, "rev-parse", "HEAD") != cabeza || m.tarjeta(t, m.hija.ID).Estado == "hecho" || bitacoraContiene(m.tarjeta(t, m.hija.ID), "integrada en") {
		t.Fatal("no se mueve ni se anota nada")
	}
}

// Una hija sin commits propios (el agente aún no commiteó, o solo tiene cambios sin
// commitear) no está «ya integrada»: su rama está en la historia de la madre porque
// nunca se separó de ella. No se cierra la subtarea ni se anota nada.
func TestIntegrarHijaSinCommitsPropiosNoPosible(t *testing.T) {
	m := nuevaMadreEHija(t)
	// Con la madre quieta y con la madre avanzada después de crear la hija.
	for i, avanzar := range []bool{false, true} {
		if avanzar {
			escribirYCommitear(t, m.dirMadre, "de-la-madre.txt", "madre\n", "la madre sigue")
		}
		// Un archivo con seguimiento modificado, sin commitear, en la carpeta de la hija.
		if err := os.WriteFile(filepath.Join(m.dirHija, "conflicto.txt"), []byte("a medias\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cabeza := gitSalida(t, m.dirMadre, "rev-parse", "HEAD")
		notasMadre, notasHija := len(m.tarjeta(t, m.madre.ID).Bitacora), len(m.tarjeta(t, m.hija.ID).Bitacora)

		res, err := m.integrar(t)
		if !errors.Is(err, ErrIntegrarNoPosible) || !strings.Contains(err.Error(), "no tiene commits propios") {
			t.Fatalf("caso %d: sin commits propios debe ser 409, fue %v %+v", i, err, res)
		}
		if st := m.tarjeta(t, m.hija.ID).Estado; st == "hecho" {
			t.Fatalf("caso %d: la hija no pasa a hecho: %q", i, st)
		}
		if n := len(m.tarjeta(t, m.madre.ID).Bitacora); n != notasMadre {
			t.Fatalf("caso %d: la bitácora de la madre no cambia: %d → %d", i, notasMadre, n)
		}
		if n := len(m.tarjeta(t, m.hija.ID).Bitacora); n != notasHija {
			t.Fatalf("caso %d: la bitácora de la hija no cambia: %d → %d", i, notasHija, n)
		}
		if gitSalida(t, m.dirMadre, "rev-parse", "HEAD") != cabeza || hayMergeEnCurso(m.dirMadre) {
			t.Fatalf("caso %d: la madre queda como estaba", i)
		}
		gitSalida(t, m.dirHija, "checkout", "--", "conflicto.txt")
	}

	// En cuanto la hija commitea algo, integra con normalidad.
	escribirYCommitear(t, m.dirHija, "de-la-hija.txt", "hija\n", "trabajo de la hija")
	if res, err := m.integrar(t); err != nil || res.Estado != IntegracionIntegrada || !res.Hecha {
		t.Fatalf("con commits propios integra: %v %+v", err, res)
	}
}

// Integrar avisa de que lo sin commitear en la carpeta de la hija no entra.
func TestIntegrarAvisaDeCambiosSinCommitearDeLaHija(t *testing.T) {
	m := nuevaMadreEHija(t)
	escribirYCommitear(t, m.dirHija, "de-la-hija.txt", "hija\n", "trabajo de la hija")
	if err := os.WriteFile(filepath.Join(m.dirHija, "conflicto.txt"), []byte("a medias\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := m.integrar(t)
	if err != nil || res.Estado != IntegracionIntegrada {
		t.Fatalf("%v %+v", err, res)
	}
	if len(res.Avisos) != 1 || !strings.Contains(res.Avisos[0], "sin commitear") {
		t.Fatalf("debe avisar de lo sin commitear: %+v", res.Avisos)
	}
}

// «Pasar el conflicto a un agente» arma el relevo de la madre con los archivos en
// conflicto; sin conflicto no hay nada que pasar.
func TestRelevoDeConflictoLlevaLosArchivosEnConflicto(t *testing.T) {
	m := nuevaMadreEHija(t)
	m.e.tr.DirRelevos = filepath.Join(t.TempDir(), "relevos")
	escribirYCommitear(t, m.dirHija, "conflicto.txt", "hija\n", "hija")
	escribirYCommitear(t, m.dirMadre, "conflicto.txt", "madre\n", "madre")

	pedir := PeticionIntegrar{Tablero: "ls", Tarjeta: m.hija.ID, Autor: olga}
	if _, err := m.e.tr.RelevoDeConflicto(m.e.ctx, pedir); !errors.Is(err, ErrIntegrarNoPosible) {
		t.Fatalf("sin conflicto no hay nada que pasar: %v", err)
	}
	if res, err := m.integrar(t); err != nil || res.Estado != IntegracionConflicto {
		t.Fatalf("%v %+v", err, res)
	}

	r, err := m.e.tr.RelevoDeConflicto(m.e.ctx, pedir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Sujeto != "tarjeta" || r.Referencia != m.madre.ID || r.Carpeta != m.dirMadre || r.Lineas > MaxLineasHoja {
		t.Fatalf("es el relevo de la madre, en su carpeta: %+v", r)
	}
	for _, quiero := range []string{"conflicto.txt", "fusión", m.hija.ID, m.ramaHija} {
		if !strings.Contains(r.Hoja, quiero) {
			t.Errorf("la hoja debe mencionar %q:\n%s", quiero, r.Hoja)
		}
	}
	anexo, err := os.ReadFile(r.RutaAnexo)
	if err != nil || !strings.Contains(string(anexo), "## Conflictos de la fusión en curso") || !strings.Contains(string(anexo), "`conflicto.txt`") {
		t.Fatalf("el anexo lista los conflictos: %v\n%s", err, anexo)
	}
	if !bitacoraContiene(m.tarjeta(t, m.madre.ID), "pasado a un agente", "conflicto.txt") {
		t.Fatalf("queda anotado en la bitácora de la madre: %+v", m.tarjeta(t, m.madre.ID).Bitacora)
	}
}

// Aunque la madre no haya avanzado (un avance rápido bastaría), integrar deja un
// commit de merge: en el historial de la madre se ve dónde entró la subtarea.
func TestIntegrarDejaUnMergeAunqueBastaraUnAvanceRapido(t *testing.T) {
	m := nuevaMadreEHija(t)
	escribirYCommitear(t, m.dirHija, "de-la-hija.txt", "hija\n", "trabajo de la hija")
	antes := gitSalida(t, m.dirMadre, "rev-parse", "HEAD")

	res, err := m.integrar(t)
	if err != nil || res.Estado != IntegracionIntegrada {
		t.Fatalf("%v %+v", err, res)
	}
	padres := strings.Fields(gitSalida(t, m.dirMadre, "rev-list", "--parents", "-n", "1", "HEAD"))
	if len(padres) != 3 || padres[1] != antes {
		t.Fatalf("debe ser un merge --no-ff sobre lo que tenía la madre: %v (antes %s)", padres, antes)
	}
}

// El relevo de conflicto es de la hija cuya fusión está a medias: pedirlo para
// otra hija (o con una fusión ajena) no le atribuye ese conflicto.
func TestRelevoDeConflictoDeOtraHijaNoPosible(t *testing.T) {
	m := nuevaMadreEHija(t)
	m.e.tr.DirRelevos = filepath.Join(t.TempDir(), "relevos")
	dirOtra := filepath.Join(filepath.Dir(m.dirMadre), "web-hija2")
	gitSalida(t, m.e.repo, "worktree", "add", "-q", "-b", "feature/hija2", dirOtra, m.ramaMadre)
	escribirYCommitear(t, dirOtra, "de-la-otra.txt", "otra\n", "trabajo de la otra hija")
	otra, err := m.e.tr.Svc.CrearSubtarea(m.e.ctx, "ls", olga, NuevaSubtarea{Padre: m.madre.ID, Titulo: "Otra hija"})
	if err != nil {
		t.Fatal(err)
	}
	repos := []domain.RepoTrabajo{{Repo: filepath.Base(m.e.repo), Rama: "feature/hija2", Base: m.ramaMadre, Worktree: "h:" + dirOtra}}
	if err := m.e.tr.Svc.Campo(m.e.ctx, "ls", otra.ID, sistema(), "repos", repos); err != nil {
		t.Fatal(err)
	}

	escribirYCommitear(t, m.dirHija, "conflicto.txt", "hija\n", "hija")
	escribirYCommitear(t, m.dirMadre, "conflicto.txt", "madre\n", "madre")
	if res, err := m.integrar(t); err != nil || res.Estado != IntegracionConflicto {
		t.Fatalf("%v %+v", err, res)
	}
	notas := len(m.tarjeta(t, m.madre.ID).Bitacora)
	if _, err := m.e.tr.RelevoDeConflicto(m.e.ctx, PeticionIntegrar{Tablero: "ls", Tarjeta: otra.ID, Autor: olga}); !errors.Is(err, ErrIntegrarNoPosible) || !strings.Contains(err.Error(), otra.ID) {
		t.Fatalf("el conflicto no es de la otra hija: %v", err)
	}
	if n := len(m.tarjeta(t, m.madre.ID).Bitacora); n != notas {
		t.Fatalf("no se anota nada: %d → %d", notas, n)
	}
	if _, err := m.e.tr.RelevoDeConflicto(m.e.ctx, PeticionIntegrar{Tablero: "ls", Tarjeta: m.hija.ID, Autor: olga}); err != nil {
		t.Fatalf("el de la hija del conflicto sí: %v", err)
	}
}

// Si la hija sigue commiteando con su conflicto a medias en la madre, reintegrar
// lo dice así, no como una fusión ajena.
func TestIntegrarConLaHijaAvanzadaDesdeElConflicto(t *testing.T) {
	m := nuevaMadreEHija(t)
	escribirYCommitear(t, m.dirHija, "conflicto.txt", "hija\n", "hija")
	escribirYCommitear(t, m.dirMadre, "conflicto.txt", "madre\n", "madre")
	if res, err := m.integrar(t); err != nil || res.Estado != IntegracionConflicto {
		t.Fatalf("%v %+v", err, res)
	}
	escribirYCommitear(t, m.dirHija, "mas.txt", "más\n", "la hija sigue")
	if _, err := m.integrar(t); !errors.Is(err, ErrIntegrarNoPosible) || !strings.Contains(err.Error(), "avanzó desde el conflicto") {
		t.Fatalf("la hija avanzó: %v", err)
	}
	if !hayMergeEnCurso(m.dirMadre) {
		t.Fatal("la fusión a medias queda intacta")
	}
}

// En un tablero sin columna de rol hecho, repetir Integrar sobre una hija ya
// integrada no anota otra vez en las bitácoras.
func TestIntegrarYaIntegradaSinColumnaDeHechoNoAnotaDosVeces(t *testing.T) {
	m := nuevaMadreEHijaCon(t, func(e *entornoSesiones) {
		h, err := hub.Abrir(e.ctx, hub.NewMemStore())
		if err != nil {
			t.Fatal(err)
		}
		cols := domain.ColumnasBase()
		for i := range cols {
			if cols[i].Rol == domain.RolHecho {
				cols[i].Rol = domain.RolNinguno
			}
		}
		if _, err := h.CrearTablero(e.ctx, domain.Tablero{ID: "ls", Prefijo: "LS", Nombre: "Sin hecho", Columnas: cols, Personas: []string{"olga"}}, olga); err != nil {
			t.Fatal(err)
		}
		e.tr.Svc = NuevoServicio(h)
	})
	escribirYCommitear(t, m.dirHija, "de-la-hija.txt", "hija\n", "trabajo de la hija")
	gitSalida(t, m.dirMadre, "merge", "--no-ff", "-q", "-m", "a mano", m.ramaHija)

	res, err := m.integrar(t)
	if err != nil || res.Estado != IntegracionYaIntegrada || res.Hecha || len(res.Avisos) == 0 {
		t.Fatalf("primera: %v %+v", err, res)
	}
	madre, hija := len(m.tarjeta(t, m.madre.ID).Bitacora), len(m.tarjeta(t, m.hija.ID).Bitacora)
	if !bitacoraContiene(m.tarjeta(t, m.hija.ID), "integrada en "+m.madre.ID) {
		t.Fatal("la primera vez se anota")
	}
	if _, err := m.integrar(t); err != nil {
		t.Fatal(err)
	}
	if a, b := len(m.tarjeta(t, m.madre.ID).Bitacora), len(m.tarjeta(t, m.hija.ID).Bitacora); a != madre || b != hija {
		t.Fatalf("repetir no anota otra vez: madre %d → %d, hija %d → %d", madre, a, hija, b)
	}
}
