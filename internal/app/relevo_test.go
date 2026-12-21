package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/memoria"
)

// seccionesDe devuelve los títulos «## …» de una hoja, en orden.
func seccionesDe(hoja string) []string {
	var out []string
	for _, l := range strings.Split(hoja, "\n") {
		if t, ok := strings.CutPrefix(l, "## "); ok {
			out = append(out, t)
		}
	}
	return out
}

func lineasDe(hoja string) int { return len(strings.Split(strings.TrimRight(hoja, "\n"), "\n")) }

// seccionDe devuelve las líneas de una sección de la hoja.
func seccionDe(hoja, titulo string) []string {
	var out []string
	dentro := false
	for _, l := range strings.Split(hoja, "\n") {
		if t, ok := strings.CutPrefix(l, "## "); ok {
			dentro = t == titulo
			continue
		}
		if dentro && strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func TestArmarHojaTieneLasSeccionesFijasYNoPasaDeCuarentaLineas(t *testing.T) {
	var d DatosRelevo
	d.Titulo = "tarjeta ACME-142 «Roles para fotos»"
	for i := 0; i < 30; i++ {
		d.Objetivo = append(d.Objetivo, fmt.Sprintf("objetivo %d", i))
		d.Hecho = append(d.Hecho, fmt.Sprintf("hecho %d", i))
		d.Pendiente = append(d.Pendiente, fmt.Sprintf("pendiente %d", i))
		d.Ojo = append(d.Ojo, fmt.Sprintf("ojo %d", i))
		d.Decisiones = append(d.Decisiones, DecisionRelevo{Que: fmt.Sprintf("decisión %d", i), PorQue: "porque sí"})
	}
	d.ComandoTests = "go test ./..."
	d.Carpeta, d.Rama, d.Base = "/work/acme/api-roles", "feature/roles", "main"
	d.RutaAnexo = "/home/u/.amnesia/relevos/acme-142.md"

	hoja := ArmarHoja(d)
	if n := lineasDe(hoja); n > MaxLineasHoja {
		t.Fatalf("la hoja tiene %d líneas (tope %d):\n%s", n, MaxLineasHoja, hoja)
	}
	if got := seccionesDe(hoja); strings.Join(got, "|") != strings.Join(SeccionesHoja, "|") {
		t.Fatalf("secciones: %v, quiero %v", got, SeccionesHoja)
	}
	if !strings.HasPrefix(hoja, "# Relevo: tarjeta ACME-142") {
		t.Errorf("la hoja empieza por su título:\n%s", hoja)
	}
	hecho := seccionDe(hoja, "Hecho")
	if len(hecho) != topeHecho || !strings.Contains(hecho[len(hecho)-1], "… y 24 más en el anexo") {
		t.Errorf("una sección que se pasa termina diciendo cuánto falta: %v", hecho)
	}
	if p := seccionDe(hoja, "Cómo probarlo"); len(p) != 2 || !strings.Contains(p[0], "`go test ./...`") || !strings.Contains(p[1], "feature/roles") {
		t.Errorf("cómo probarlo: %v", p)
	}
	if !strings.Contains(strings.Join(seccionDe(hoja, "Detalle"), "\n"), d.RutaAnexo) {
		t.Errorf("el detalle dice dónde está el anexo: %v", seccionDe(hoja, "Detalle"))
	}
	if !strings.Contains(strings.Join(seccionDe(hoja, "Decisiones"), "\n"), "decisión 0. Por qué: porque sí") {
		t.Errorf("decisión con su porqué: %v", seccionDe(hoja, "Decisiones"))
	}
}

func TestArmarHojaVaciaConservaSusSeccionesYDiceQueNoHayTests(t *testing.T) {
	hoja := ArmarHoja(DatosRelevo{Titulo: "hilo «x»"})
	if got := seccionesDe(hoja); strings.Join(got, "|") != strings.Join(SeccionesHoja, "|") {
		t.Fatalf("secciones: %v", got)
	}
	if p := strings.Join(seccionDe(hoja, "Cómo probarlo"), "\n"); !strings.Contains(p, "no declara tests") {
		t.Errorf("sin manifiesto con tests lo dice: %q", p)
	}
	if lineasDe(hoja) > MaxLineasHoja {
		t.Errorf("tope de líneas: %d", lineasDe(hoja))
	}
}

func TestArmarHojaYAnexoTachanLosSecretosYUnPuntoEsUnaLinea(t *testing.T) {
	d := DatosRelevo{
		Titulo:   "hilo «x»",
		Hecho:    []string{"configuré API_TOKEN=ghp_abcdefghijklmnopqrstuvwx\ny luego probé"},
		Archivos: []ArchivoRelevo{{Ruta: "a.env", Estado: "A", Anadidas: 1, Diff: "diff --git a/a.env b/a.env\n+PASSWORD=hunter2hunter2"}},
	}
	hoja, anexo := ArmarHoja(d), ArmarAnexo(d)
	for nombre, texto := range map[string]string{"hoja": hoja, "anexo": anexo} {
		if strings.Contains(texto, "ghp_abc") || strings.Contains(texto, "hunter2") {
			t.Errorf("la %s lleva un secreto:\n%s", nombre, texto)
		}
	}
	if h := seccionDe(hoja, "Hecho"); len(h) != 1 || !strings.Contains(h[0], "y luego probé") {
		t.Errorf("un punto de varias líneas queda en una: %v", h)
	}
}

func TestHojaValida(t *testing.T) {
	if h, err := HojaValida("  # Relevo\n- algo \n\n"); err != nil || h != "# Relevo\n- algo\n" {
		t.Errorf("hoja normal: %q %v", h, err)
	}
	for nombre, entrada := range map[string]string{
		"vacía":      "   \n ",
		"enorme":     strings.Repeat("x", MaxBytesHoja+1),
		"con nulos":  "a\x00b",
		"no es utf8": "a\xffb",
	} {
		if _, err := HojaValida(entrada); err == nil {
			t.Errorf("%s debía rechazarse", nombre)
		}
	}
}

func TestParsearDiffRepartePorArchivoYJuntaLoQueSaleDosVeces(t *testing.T) {
	diff := "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1 +1,2 @@\n-viejo\n+nuevo\n+otro\n" +
		"diff --git a/nuevo.txt b/nuevo.txt\nnew file mode 100644\n--- /dev/null\n+++ b/nuevo.txt\n@@ -0,0 +1 @@\n+hola\n" +
		"\n# Cambios sin commitear\n" +
		"diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-nuevo\n+mejor\n" +
		"diff --git a/viejo.txt b/viejo.txt\ndeleted file mode 100644\n--- a/viejo.txt\n+++ /dev/null\n@@ -1 +0,0 @@\n-adiós\n"
	got := parsearDiff(diff)
	if len(got) != 3 {
		t.Fatalf("archivos: %+v", got)
	}
	if got[0].Ruta != "main.go" || got[0].Estado != "M" || got[0].Anadidas != 3 || got[0].Quitadas != 2 || !strings.Contains(got[0].Diff, "+mejor") {
		t.Errorf("main.go junta lo commiteado y lo no commiteado: %+v", got[0])
	}
	if got[1].Ruta != "nuevo.txt" || got[1].Estado != "A" || got[1].Anadidas != 1 {
		t.Errorf("nuevo.txt: %+v", got[1])
	}
	if got[2].Ruta != "viejo.txt" || got[2].Estado != "D" || got[2].Quitadas != 1 {
		t.Errorf("viejo.txt: %+v", got[2])
	}
}

func TestTestsFallaron(t *testing.T) {
	for linea, quiero := range map[string]bool{
		"tests: 41 ok, 1 falló":                              true,
		"tests: 42 ok, 0 falló":                              false,
		"tests: ok (sin conteo)":                             false,
		"tests: falló (sin conteo, salida 2)":                true,
		"tests: 10 ok, 0 falló (salió con error 1)":          true,
		"tests: cortados a los 5m (sin conteo)":              true,
		"tests: terminaron (sin conteo ni código de salida)": true,
	} {
		if testsFallaron(linea) != quiero {
			t.Errorf("%q: quiero %v", linea, quiero)
		}
	}
}

// mundoRelevo es un workspace con un repo git, un worktree de una tarjeta con
// trabajo hecho (un commit y cambios sin commitear) y la memoria al día.
type mundoRelevo struct {
	*entornoSesiones
	tj  domain.Tarjeta
	wt  string
	men *manifiestoFijo
}

func git0(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func montarMundoRelevo(t *testing.T) *mundoRelevo {
	t.Helper()
	e := nuevoEntornoSesiones(t)
	e.tr.DirRelevos = filepath.Join(t.TempDir(), "relevos")
	wt := filepath.Join(filepath.Dir(e.repo), "catalogo-roles")
	git0(t, e.repo, "worktree", "add", "-q", "-b", "feature/roles", wt, "main")
	// Un commit en la rama y cambios sin commitear, con un secreto de por medio.
	if err := os.WriteFile(filepath.Join(wt, "roles.go"), []byte("package roles\n\nconst Admin = \"admin\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git0(t, wt, "add", "roles.go")
	git0(t, wt, "commit", "-q", "-m", "feat(roles): rol admin")
	if err := os.WriteFile(filepath.Join(wt, "roles.go"), []byte("package roles\n\nconst Admin = \"admin\"\nconst Editor = \"editor\"\nconst Token = \"API_TOKEN=ghp_abcdefghijklmnopqrstuvwx\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "config.env"), []byte("API_TOKEN=ghp_abcdefghijklmnopqrstuvwx\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tj, err := e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{
		Titulo: "Roles para fotos", Spec: "Que cada rol vea solo sus fotos.\n- [x] el rol admin existe\n- [ ] el rol editor sube fotos",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.tr.Svc.Campo(e.ctx, "ls", tj.ID, olga, "repos", []domain.RepoTrabajo{{Repo: "catalogo", Rama: "feature/roles", Base: "main", Worktree: "h:" + wt}}); err != nil {
		t.Fatal(err)
	}
	if err := e.tr.Svc.Decidir(e.ctx, "ls", tj.ID, olga, domain.PayloadDecision{Que: "Los roles viven en una tabla propia", PorQue: "una columna en usuarios no deja roles por foto", Alternativas: []string{"columna en usuarios"}}); err != nil {
		t.Fatal(err)
	}
	if err := e.tr.Svc.Problema(e.ctx, "ls", tj.ID, olga, "el editor aún no puede subir fotos grandes"); err != nil {
		t.Fatal(err)
	}
	if err := e.tr.Svc.Nota(e.ctx, "ls", tj.ID, olga, "rol admin listo"); err != nil {
		t.Fatal(err)
	}
	tj, _ = e.tr.Svc.Tarjeta("ls", tj.ID)

	// La sesión que trabajó la tarjeta, con su resumen, y los tests que fallaron.
	mem, _ := e.tr.Memoria.De("personal")
	se := domain.Sesion{ID: "s-anterior", Workspace: "personal", Repo: "catalogo", Dir: wt, Rama: "feature/roles", Herramienta: domain.HerramientaClaude,
		Origen: domain.OrigenAmnesia, Tablero: "ls", Tarjeta: tj.ID, Terminal: "ses-anterior", Inicio: e.tr.ahora().Add(-time.Hour), Fin: e.tr.ahora(), Resultado: "terminada"}
	if err := mem.GuardarSesion(e.ctx, se); err != nil {
		t.Fatal(err)
	}
	if err := e.tr.ServicioMemoria().FijarCierre(e.ctx, "personal", se.ID, domain.CierreHecho, "Quedó el rol admin; falta el editor.\nSe cambió el modelo de datos."); err != nil {
		t.Fatal(err)
	}
	_, err = e.tr.ServicioMemoria().Observar(e.ctx, memoria.Peticion{Observacion: domain.Observacion{
		Workspace: "personal", Autor: domain.AutorObsTests, Tipo: domain.ObsHecho, Repo: "catalogo", Tarjeta: tj.ID,
		Titulo: "tests: 41 ok, 1 falló", Texto: "tests: 41 ok, 1 falló en 2s. Fallaron: TestEditorSubeFotos. Salida completa en los logs del entorno (tests).",
	}, Tablero: "ls"})
	if err != nil {
		t.Fatal(err)
	}

	men := &manifiestoFijo{m: manifiesto.Manifiesto{Tests: "go test ./..."}}
	e.tr.Entornos = &Entornos{Trabajo: e.tr, Manifiestos: men}
	return &mundoRelevo{entornoSesiones: e, tj: tj, wt: wt, men: men}
}

// La hoja se arma desde una sesión con bitácora, decisiones, diff y un test
// fallido, con sus siete secciones, dentro del tope de líneas y con el anexo
// fuera del repo.
func TestArmarRelevoDeTarjetaConBitacoraDecisionesDiffYTestFallido(t *testing.T) {
	m := montarMundoRelevo(t)
	r, err := m.tr.ArmarRelevo(m.ctx, PeticionRelevo{Tablero: "ls", Tarjeta: m.tj.ID})
	if err != nil {
		t.Fatal(err)
	}
	hoja := r.Hoja
	if n := lineasDe(hoja); n > MaxLineasHoja || r.Lineas != n {
		t.Fatalf("la hoja tiene %d líneas (informa %d, tope %d):\n%s", n, r.Lineas, MaxLineasHoja, hoja)
	}
	if got := seccionesDe(hoja); strings.Join(got, "|") != strings.Join(SeccionesHoja, "|") {
		t.Fatalf("secciones: %v\n%s", got, hoja)
	}
	contiene := func(seccion, quiero string) {
		t.Helper()
		if !strings.Contains(strings.Join(seccionDe(hoja, seccion), "\n"), quiero) {
			t.Errorf("«%s» debía decir %q:\n%s", seccion, quiero, hoja)
		}
	}
	contiene("Objetivo", "Que cada rol vea solo sus fotos")
	contiene("Hecho", "última sesión: Quedó el rol admin; falta el editor.")
	contiene("Hecho", "cumplido: el rol admin existe")
	contiene("Decisiones", "Los roles viven en una tabla propia. Por qué: una columna en usuarios no deja roles por foto")
	contiene("Pendiente", "por cumplir: el rol editor sube fotos")
	contiene("Pendiente", "problema abierto: el editor aún no puede subir fotos grandes")
	contiene("Cómo probarlo", "`go test ./...`")
	contiene("Ojo", "los últimos tests fallaron: tests: 41 ok, 1 falló. Fallaron: TestEditorSubeFotos")
	contiene("Ojo", "archivos sin commitear")

	// El anexo: diff por archivo, el porqué de cada decisión, la bitácora.
	if r.RutaAnexo == "" || len(r.Avisos) != 0 {
		t.Fatalf("anexo: %q avisos %v", r.RutaAnexo, r.Avisos)
	}
	contiene("Detalle", r.RutaAnexo)
	b, err := os.ReadFile(r.RutaAnexo)
	if err != nil {
		t.Fatal(err)
	}
	anexo := string(b)
	for _, quiero := range []string{
		"### `roles.go` (A, +5 −0)", "+const Editor", "Archivos nuevos que git aún no sigue", "- `config.env`", "Por qué: una columna en usuarios no deja roles por foto",
		"Alternativas descartadas: columna en usuarios", "rol admin listo", "Comando del manifiesto: `go test ./...`",
		"Último resultado: tests: 41 ok, 1 falló",
	} {
		if !strings.Contains(anexo, quiero) {
			t.Errorf("el anexo debía decir %q:\n%s", quiero, anexo)
		}
	}
	if strings.Contains(anexo, "ghp_abc") {
		t.Errorf("el anexo lleva un secreto:\n%s", anexo)
	}
	// La hoja también queda guardada, junto al anexo.
	if h, err := os.ReadFile(rutaHoja(r.RutaAnexo)); err != nil || string(h) != hoja {
		t.Errorf("la hoja guardada: %v", err)
	}
	// Nada fuera de la carpeta de relevos: ni el repo ni el worktree tienen un archivo más.
	if st := git0(t, m.wt, "status", "--porcelain"); strings.Contains(st, "relevo") || strings.Contains(st, ".md") {
		t.Errorf("el worktree no debía ganar archivos:\n%s", st)
	}
	if rel, err := filepath.Rel(m.tr.DirRelevos, r.RutaAnexo); err != nil || strings.HasPrefix(rel, "..") {
		t.Errorf("el anexo %s debía estar en %s", r.RutaAnexo, m.tr.DirRelevos)
	}
}

// El anexo nunca se escribe dentro del repo: si la carpeta de relevos cae en el
// worktree o en el repo, la hoja sale sin anexo y con el motivo.
func TestElAnexoNuncaQuedaDentroDelRepo(t *testing.T) {
	m := montarMundoRelevo(t)
	for nombre, dir := range map[string]string{
		"en el worktree":               filepath.Join(m.wt, ".amnesia", "relevos"),
		"en el repo":                   filepath.Join(m.repo, "relevos"),
		"en un subdirectorio del repo": filepath.Join(m.repo, "web", "x"),
	} {
		m.tr.DirRelevos = dir
		r, err := m.tr.ArmarRelevo(m.ctx, PeticionRelevo{Tablero: "ls", Tarjeta: m.tj.ID})
		if err != nil {
			t.Fatalf("%s: %v", nombre, err)
		}
		if r.RutaAnexo != "" || len(r.Avisos) != 1 || !strings.Contains(r.Avisos[0], "dentro del repo") {
			t.Errorf("%s: sin anexo y con aviso: %q %v", nombre, r.RutaAnexo, r.Avisos)
		}
		if strings.Contains(strings.Join(seccionDe(r.Hoja, "Detalle"), "\n"), dir) {
			t.Errorf("%s: la hoja no debía prometer un anexo:\n%s", nombre, r.Hoja)
		}
		// Ni siquiera la carpeta vacía: se comprueba antes de crear nada.
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: no debía crearse la carpeta %s dentro del repo (%v)", nombre, dir, err)
		}
	}
	if st := git0(t, m.repo, "status", "--porcelain"); strings.Contains(st, "relevos") {
		t.Errorf("el repo ganó archivos:\n%s", st)
	}
}

func TestArmarRelevoSinCarpetaDeRelevosDaLaHojaYAvisa(t *testing.T) {
	m := montarMundoRelevo(t)
	m.tr.DirRelevos = ""
	r, err := m.tr.ArmarRelevo(m.ctx, PeticionRelevo{Tablero: "ls", Tarjeta: m.tj.ID})
	if err != nil || r.RutaAnexo != "" || len(r.Avisos) != 1 || len(seccionesDe(r.Hoja)) != len(SeccionesHoja) {
		t.Fatalf("%v %+v", err, r)
	}
}

// El relevo de un hilo parte de la memoria: sus decisiones, sus problemas y el
// diff contra el HEAD con que empezó su primera sesión.
func TestArmarRelevoDeHilo(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	e.tr.DirRelevos = filepath.Join(t.TempDir(), "relevos")
	ctx := context.Background()
	res, err := e.tr.NuevaSesion(ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	leerLanzamiento(t, e.repo)
	hiloID := res.Sesion.Hilo
	if hiloID == "" {
		t.Fatal("la sesión suelta debía tener hilo")
	}
	if err := os.WriteFile(filepath.Join(e.repo, "notas.md"), []byte("# notas\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git0(t, e.repo, "add", "notas.md")
	git0(t, e.repo, "commit", "-q", "-m", "docs: notas")
	if err := os.WriteFile(filepath.Join(e.repo, "notas.md"), []byte("# notas\nmás\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := e.tr.ServicioMemoria()
	for _, o := range []domain.Observacion{
		{Tipo: domain.ObsDecision, Titulo: "Usar sqlite", Texto: "es lo que ya hay.\n\nAlternativas descartadas: postgres; mysql"},
		{Tipo: domain.ObsProblema, Titulo: "falta migrar los datos viejos"},
		{Tipo: domain.ObsNota, Titulo: "hablé con soporte"},
	} {
		o.Workspace, o.Autor, o.Hilo, o.Repo = "personal", domain.AutorObsPersona, hiloID, "catalogo"
		if _, err := m.Observar(ctx, memoria.Peticion{Observacion: o}); err != nil {
			t.Fatal(err)
		}
	}

	r, err := e.tr.ArmarRelevo(ctx, PeticionRelevo{Hilo: hiloID})
	if err != nil {
		t.Fatal(err)
	}
	if r.Sujeto != "hilo" || r.Referencia != hiloID || r.Workspace != "personal" || r.Carpeta != e.repo || r.AgenteAnterior != domain.HerramientaClaude {
		t.Errorf("relevo: %+v", r)
	}
	if got := seccionesDe(r.Hoja); strings.Join(got, "|") != strings.Join(SeccionesHoja, "|") || lineasDe(r.Hoja) > MaxLineasHoja {
		t.Fatalf("hoja:\n%s", r.Hoja)
	}
	for seccion, quiero := range map[string]string{
		"Decisiones": "Usar sqlite. Por qué: es lo que ya hay.",
		"Pendiente":  "problema abierto: falta migrar los datos viejos",
		"Ojo":        "archivos sin commitear",
	} {
		if !strings.Contains(strings.Join(seccionDe(r.Hoja, seccion), "\n"), quiero) {
			t.Errorf("«%s» debía decir %q:\n%s", seccion, quiero, r.Hoja)
		}
	}
	b, _ := os.ReadFile(r.RutaAnexo)
	for _, quiero := range []string{"### `notas.md`", "+más", "Alternativas descartadas: postgres; mysql", "[nota] hablé con soporte"} {
		if !strings.Contains(string(b), quiero) {
			t.Errorf("el anexo debía decir %q:\n%s", quiero, b)
		}
	}
	// Por nombre y sin decir el workspace, también.
	if r2, err := e.tr.ArmarRelevo(ctx, PeticionRelevo{Hilo: hiloID}); err != nil || r2.Referencia != hiloID {
		t.Errorf("sin workspace: %v %+v", err, r2)
	}
}

func TestArmarRelevoPideHiloOTarjetaYLosEncuentra(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	ctx := context.Background()
	for nombre, p := range map[string]PeticionRelevo{
		"nada":         {},
		"los dos":      {Hilo: "x", Tarjeta: "LS-1", Tablero: "ls"},
		"hilo ausente": {Hilo: "no-existe"},
	} {
		if _, err := e.tr.ArmarRelevo(ctx, p); err == nil {
			t.Errorf("%s: debía fallar", nombre)
		}
	}
	if _, err := e.tr.ArmarRelevo(ctx, PeticionRelevo{Tablero: "nada", Tarjeta: "LS-1"}); err == nil || !strings.Contains(err.Error(), "workspace") {
		t.Errorf("tablero sin workspace: %v", err)
	}
	if _, err := e.tr.ArmarRelevo(ctx, PeticionRelevo{Tablero: "ls", Tarjeta: "LS-99"}); err == nil {
		t.Error("tarjeta que no existe")
	}
}

// ArmarRelevoDeSesion (lo que llama el trabajador de cierre) arma el relevo de la
// tarjeta de la sesión; una sesión sin tarjeta ni hilo no deja nada.
func TestArmarRelevoDeSesionUsaLaTarjetaOElHiloYSinNingunoNoHaceNada(t *testing.T) {
	m := montarMundoRelevo(t)
	if err := m.tr.ArmarRelevoDeSesion(m.ctx, "personal", "s-anterior"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.tr.DirRelevos, IDTerminal("ls", m.tj.ID)+".md")); err != nil {
		ls, _ := os.ReadDir(m.tr.DirRelevos)
		t.Fatalf("el relevo de la tarjeta debía quedar guardado: %v (%v)", err, ls)
	}
	mem, _ := m.tr.Memoria.De("personal")
	suelta := domain.Sesion{ID: "s-suelta", Workspace: "personal", Herramienta: domain.HerramientaClaude, Origen: domain.OrigenExterna, Inicio: m.tr.ahora()}
	if err := mem.GuardarSesion(m.ctx, suelta); err != nil {
		t.Fatal(err)
	}
	antes, _ := os.ReadDir(m.tr.DirRelevos)
	if err := m.tr.ArmarRelevoDeSesion(m.ctx, "personal", "s-suelta"); err != nil {
		t.Fatal(err)
	}
	if despues, _ := os.ReadDir(m.tr.DirRelevos); len(despues) != len(antes) {
		t.Errorf("una sesión sin tarjeta ni hilo no deja relevo: %v → %v", antes, despues)
	}
	if err := m.tr.ArmarRelevoDeSesion(m.ctx, "no-existe", "x"); err != nil {
		t.Errorf("un workspace sin memoria no es un error: %v", err)
	}
}

// El repo de la petición no puede sacar el diff de una carpeta ajena: «../ajeno»
// (o una ruta, o un repo que el workspace no declara) se rechaza con 400 antes de
// tocar git, y no deja anexo ni hoja.
func TestArmarRelevoYSeguirRechazanUnRepoQueSaleDelWorkspace(t *testing.T) {
	conOpenCodeFalso(t)
	m := montarMundoRelevo(t)
	// Un repo ajeno, al lado del workspace, con cambios que no deben llegar al anexo.
	ajeno := filepath.Join(filepath.Dir(m.ws.Raiz), "ajeno")
	if err := os.MkdirAll(ajeno, 0o755); err != nil {
		t.Fatal(err)
	}
	git0(t, ajeno, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(ajeno, "secreto.txt"), []byte("DATO-AJENO-NO-DEBE-SALIR\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git0(t, ajeno, "add", "secreto.txt")
	git0(t, ajeno, "commit", "-q", "-m", "ajeno")
	if err := os.WriteFile(filepath.Join(ajeno, "secreto.txt"), []byte("DATO-AJENO-NO-DEBE-SALIR\ncambio\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// La tarjeta sin worktree es donde el repo pedido decide la carpeta.
	tj, err := m.tr.Svc.CrearTarjeta(m.ctx, "ls", olga, NuevaTarjeta{Titulo: "Sin worktree", Spec: "Nada aún."})
	if err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{"../ajeno", "../../ajeno", "a/b", "/etc", "..", "no-declarado"} {
		for nombre, llamada := range map[string]func(PeticionRelevo) error{
			"armar": func(p PeticionRelevo) error { _, err := m.tr.ArmarRelevo(m.ctx, p); return err },
			"seguir": func(p PeticionRelevo) error {
				_, err := m.tr.SeguirCon(m.ctx, PeticionSeguir{Relevo: p, Autor: olga})
				return err
			},
		} {
			for _, id := range []string{tj.ID, m.tj.ID} {
				err := llamada(PeticionRelevo{Tablero: "ls", Tarjeta: id, Repo: repo})
				if !errors.Is(err, ErrPeticionSesion) {
					t.Errorf("%s repo=%q tarjeta=%s: debía ser ErrPeticionSesion (400), dio %v", nombre, repo, id, err)
				}
			}
		}
	}
	if es, err := os.ReadDir(m.tr.DirRelevos); err == nil && len(es) > 0 {
		t.Errorf("un repo rechazado no deja anexo ni hoja: %v", es)
	}
	if _, err := os.Stat(filepath.Join(ajeno, "relevos")); err == nil {
		t.Errorf("no debía escribirse nada en la carpeta ajena")
	}
	// Un repo declarado sigue valiendo.
	if r, err := m.tr.ArmarRelevo(m.ctx, PeticionRelevo{Tablero: "ls", Tarjeta: m.tj.ID, Repo: "catalogo"}); err != nil || strings.Contains(r.Hoja+r.Carpeta, "ajeno") {
		t.Errorf("repo declarado: %v %+v", err, r)
	}
}

// Con el worktree de la tarjeta perdido, «Seguir con…» falla antes de armar nada:
// no deja hoja ni anexo de un relevo que no puede arrancar.
func TestSeguirConWorktreePerdidoNoDejaAnexo(t *testing.T) {
	m := montarMundoRelevo(t)
	git0(t, m.repo, "worktree", "remove", "--force", m.wt)
	_, err := m.tr.SeguirCon(m.ctx, PeticionSeguir{Relevo: PeticionRelevo{Tablero: "ls", Tarjeta: m.tj.ID}, Autor: olga})
	if !errors.Is(err, ErrDirInvalido) {
		t.Fatalf("worktree perdido: %v", err)
	}
	if es, err := os.ReadDir(m.tr.DirRelevos); err == nil && len(es) > 0 {
		t.Errorf("no debía quedar anexo ni hoja: %v", es)
	}
}
