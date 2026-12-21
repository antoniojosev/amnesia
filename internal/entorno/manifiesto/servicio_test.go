package manifiesto

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// servicioDe monta un Servicio con un workspace «empresa» y un repo «api» en dir.
func servicioDe(t *testing.T, dir string) (*Servicio, string) {
	t.Helper()
	home := t.TempDir()
	return &Servicio{
		Dir: home,
		Repo: func(ws, repo string) (string, error) {
			if ws != "empresa" || repo != "api" {
				return "", fmt.Errorf("%w: %s/%s", ErrNoExiste, ws, repo)
			}
			return dir, nil
		},
	}, home
}

func TestObtenerSinPropioDaElBorrador(t *testing.T) {
	s, _ := servicioDe(t, "testdata/node-next")
	r, err := s.Obtener("empresa", "api")
	if err != nil {
		t.Fatal(err)
	}
	igual(t, "origen", r.Origen, OrigenNinguno)
	if r.Propio != nil {
		t.Error("no hay manifiesto propio")
	}
	igual(t, "efectivo es el borrador", r.Efectivo, r.Borrador)
	igual(t, "comando", r.Efectivo.Comando, "pnpm run dev")
	if r.Avisos == nil || r.Stacks == nil {
		t.Error("las listas salen como [], no como null")
	}
}

func TestGuardarEscribeSoloEnElWorkspaceYLoUsa(t *testing.T) {
	repoDir := repoDe(t, map[string]string{"compose.yaml": "services:\n  web:\n    build: .\n    ports: ['3000']\n"})
	s, home := servicioDe(t, repoDir)
	antes := listar(t, repoDir)

	r, err := s.Guardar("empresa", "api", Manifiesto{
		Origen: "lo-que-diga-el-cliente", // se ignora
		Nivel:  NivelReceta, Receta: "~/recetas/receta.sh",
		App:      &App{Puerto: 8000, Listo: "/health"},
		Acciones: map[string]string{"Recargar datos": "seed"},
		Limites:  &Limites{CPUs: 1.5, Memoria: "2G"},
	})
	if err != nil {
		t.Fatal(err)
	}
	igual(t, "origen", r.Origen, OrigenPropio)
	igual(t, "efectivo", r.Efectivo.Receta, "~/recetas/receta.sh")
	igual(t, "el borrador sigue saliendo del repo", r.Borrador.Origen, OrigenCompose)

	ruta := filepath.Join(home, "empresa", "entornos", "api.yaml")
	st, err := os.Stat(ruta)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if st.Mode().Perm() != 0o600 {
			t.Errorf("el archivo propio debe ser 0600, es %v", st.Mode().Perm())
		}
		d, _ := os.Stat(filepath.Dir(ruta))
		if d.Mode().Perm() != 0o700 {
			t.Errorf("la carpeta debe ser 0700, es %v", d.Mode().Perm())
		}
	}
	b, _ := os.ReadFile(ruta)
	if strings.Contains(string(b), "origen") {
		t.Errorf("el origen no se escribe en el archivo:\n%s", b)
	}
	igual(t, "el repo queda intacto", listar(t, repoDir), antes)
	ents, _ := os.ReadDir(filepath.Dir(ruta))
	if len(ents) != 1 {
		t.Errorf("no deben quedar temporales: %v", ents)
	}

	// Una segunda lectura lo encuentra, y guardar de nuevo lo reemplaza.
	r, err = s.Obtener("empresa", "api")
	if err != nil || r.Propio == nil || r.Propio.Nivel != NivelReceta {
		t.Fatalf("%+v %v", r.Propio, err)
	}
	if _, err := s.Guardar("empresa", "api", Manifiesto{Nivel: NivelProceso, Comando: "make dev"}); err != nil {
		t.Fatal(err)
	}
	r, _ = s.Obtener("empresa", "api")
	igual(t, "reemplazado", r.Efectivo.Comando, "make dev")
	if r.Efectivo.Receta != "" || r.Efectivo.Acciones != nil {
		t.Errorf("guardar reemplaza, no mezcla: %+v", r.Efectivo)
	}
}

func listar(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestGuardarRechazaLoInvalido(t *testing.T) {
	s, home := servicioDe(t, t.TempDir())
	casos := map[string]Manifiesto{
		"nivel fuera de rango":              {Nivel: 4},
		"nivel 1 sin comando":               {Nivel: NivelProceso},
		"nivel 2 sin compose":               {Nivel: NivelCompose},
		"nivel 3 sin receta":                {Nivel: NivelReceta},
		"comando con salto de línea":        {Nivel: NivelProceso, Comando: "ls\nrm -rf x"},
		"dir que sale del repo":             {Dir: "../otro"},
		"dir absoluto":                      {Dir: "/etc"},
		"dir en .git":                       {Dir: ".git/hooks"},
		"compose que sale del repo":         {Nivel: NivelCompose, Compose: Lista{"../../x.yml"}},
		"compose con barra invertida":       {Nivel: NivelCompose, Compose: Lista{`a\\b.yml`}},
		"receta relativa que sale del repo": {Nivel: NivelReceta, Receta: "../../../etc/x"},
		"receta relativa en .git":           {Nivel: NivelReceta, Receta: ".git/hooks/x"},
		"devcontainer absoluto":             {Nivel: NivelCompose, Devcontainer: "/x/devcontainer.json"},
		"puerto fuera de rango":             {Puertos: []int{70000}},
		"app con puerto negativo":           {App: &App{Puerto: -1}},
		"servicio con caracteres raros":     {App: &App{Servicio: "a b;rm"}},
		"datos desconocidos":                {Datos: &Datos{Tipo: "oracle"}},
		"acción sin nombre":                 {Acciones: map[string]string{" ": "x"}},
		"acción vacía":                      {Acciones: map[string]string{"A": " "}},
		"acción con control":                {Acciones: map[string]string{"A": "x\x00y"}},
		"memoria mal escrita":               {Limites: &Limites{Memoria: "mucha"}},
		"cpus negativas":                    {Limites: &Limites{CPUs: -1}},
		"comando enorme":                    {Nivel: NivelProceso, Comando: strings.Repeat("a", maxTexto+1)},
	}
	for nombre, m := range casos {
		_, err := s.Guardar("empresa", "api", m)
		if !errors.Is(err, ErrInvalido) {
			t.Errorf("%s: se esperaba ErrInvalido, fue %v", nombre, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "empresa")); !os.IsNotExist(err) {
		t.Error("un manifiesto inválido no debe dejar nada escrito")
	}
	// El error de un comando no cita su texto: puede llevar una credencial.
	_, err := s.Guardar("empresa", "api", Manifiesto{Nivel: NivelProceso, Comando: "psql postgres://u:contraseña-secreta@h/db\n"})
	if err == nil || strings.Contains(err.Error(), "contraseña-secreta") {
		t.Errorf("el error no debe citar el comando: %v", err)
	}
}

func TestGuardarRechazaUnEnlaceQueEscapaDelRepo(t *testing.T) {
	fuera := t.TempDir()
	dir := t.TempDir()
	if err := os.Symlink(fuera, filepath.Join(dir, "sub")); err != nil {
		t.Skip("sin symlinks:", err)
	}
	s, _ := servicioDe(t, dir)
	_, err := s.Guardar("empresa", "api", Manifiesto{Nivel: NivelProceso, Comando: "x", Dir: "sub"})
	if !errors.Is(err, ErrInvalido) {
		t.Errorf("se esperaba ErrInvalido, fue %v", err)
	}
}

func TestNombresDesconocidosOConRutaNoLlegan(t *testing.T) {
	s, home := servicioDe(t, t.TempDir())
	for _, c := range [][2]string{{"otro", "api"}, {"empresa", "otro"}} {
		if _, err := s.Obtener(c[0], c[1]); !errors.Is(err, ErrNoExiste) {
			t.Errorf("%v: %v", c, err)
		}
		if _, err := s.Guardar(c[0], c[1], Manifiesto{}); !errors.Is(err, ErrNoExiste) {
			t.Errorf("%v: %v", c, err)
		}
	}
	// Aunque Repo dejara pasar un nombre con ruta, el servicio no arma la ruta con él.
	laxo := &Servicio{Dir: home, Repo: func(string, string) (string, error) { return t.TempDir(), nil }}
	for _, c := range [][2]string{{"..", "api"}, {"empresa", "../api"}, {"empresa", "a/b"}, {"", "api"}, {"empresa", "."}} {
		if _, err := laxo.Guardar(c[0], c[1], Manifiesto{}); !errors.Is(err, ErrNoExiste) {
			t.Errorf("%q: se esperaba ErrNoExiste, fue %v", c, err)
		}
	}
	if ents, _ := os.ReadDir(home); len(ents) != 0 {
		t.Errorf("no se debe escribir nada: %v", ents)
	}
}

func TestPropioCorruptoSeIgnoraConAviso(t *testing.T) {
	s, home := servicioDe(t, "testdata/node-next")
	ruta := filepath.Join(home, "empresa", "entornos", "api.yaml")
	if err := os.MkdirAll(filepath.Dir(ruta), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, contenido := range []string{"level: [", "level: 1\n", "level: 9\n"} { // YAML roto, sin comando, nivel inválido
		if err := os.WriteFile(ruta, []byte(contenido), 0o600); err != nil {
			t.Fatal(err)
		}
		r, err := s.Obtener("empresa", "api")
		if err != nil {
			t.Fatal(err)
		}
		if r.Propio != nil || r.Origen != OrigenNinguno || !strings.Contains(strings.Join(r.Avisos, "\n"), "manifiesto propio no se pudo leer") {
			t.Errorf("%q: %+v %v", contenido, r.Propio, r.Avisos)
		}
	}
}

func TestPropioEscritoAManoConFormasFlexiblesYCamposNuevos(t *testing.T) {
	s, home := servicioDe(t, t.TempDir())
	ruta := filepath.Join(home, "empresa", "entornos", "api.yaml")
	_ = os.MkdirAll(filepath.Dir(ruta), 0o700)
	// compose como texto, y un campo que esta versión no conoce (de una más nueva).
	yamlManual := "level: 2\ncompose: compose.yaml\napp: { service: api, internal_port: 8000, ready: /up }\ncampo_futuro: {x: 1}\n"
	if err := os.WriteFile(ruta, []byte(yamlManual), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := s.Obtener("empresa", "api")
	if err != nil || r.Propio == nil {
		t.Fatalf("%v %v", r.Avisos, err)
	}
	igual(t, "compose como texto", r.Propio.Compose, Lista{"compose.yaml"})
	igual(t, "app", r.Propio.App, &App{Servicio: "api", PuertoInterno: 8000, Listo: "/up"})
}

func TestElArchivoPropioSeVuelveAParsearIgual(t *testing.T) {
	m := Manifiesto{
		Nivel: NivelCompose, Stack: "compose", Compose: Lista{"compose.yaml", "o.yml"}, Preparar: []string{"npm ci"},
		Puertos: []int{3000}, App: &App{Servicio: "web", PuertoInterno: 3000, Listo: "/up", Falla: "Fatal"},
		Datos:    &Datos{Tipo: DatosPostgres, Servicio: "db", Cargar: "make seed"},
		Acciones: map[string]string{"Limpiar: caché": "cache-clear"}, Tests: "go test ./...",
		Limites: &Limites{CPUs: 2, Memoria: "512M"},
	}
	b, err := yaml.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var otro Manifiesto
	if err := yaml.Unmarshal(b, &otro); err != nil {
		t.Fatal(err)
	}
	igual(t, "ida y vuelta", otro, m)
}

func TestGuardarRecetaAbsolutaSigueValiendo(t *testing.T) {
	s, _ := servicioDe(t, t.TempDir())
	for _, receta := range []string{"/opt/recetas/up.sh", "~/recetas/up.sh", "recetas/up.sh"} {
		if _, err := s.Guardar("empresa", "api", Manifiesto{Nivel: NivelReceta, Receta: receta}); err != nil {
			t.Errorf("%s: %v", receta, err)
		}
	}
}

// «~/...» es una ruta fuera del repo: no se comprueba contra el repo, así que un
// enlace llamado «~» que apunta afuera no la vuelve un «sale del repo» (E1.1).
func TestGuardarRecetaDeHomeNoPasaPorElRepo(t *testing.T) {
	fuera := t.TempDir()
	dir := t.TempDir()
	if err := os.Symlink(fuera, filepath.Join(dir, "~")); err != nil {
		t.Skip("sin symlinks:", err)
	}
	s, _ := servicioDe(t, dir)
	for _, receta := range []string{"~/recetas/up.sh", "~/../x.sh"} {
		if _, err := s.Guardar("empresa", "api", Manifiesto{Nivel: NivelReceta, Receta: receta}); err != nil {
			t.Errorf("%s: %v", receta, err)
		}
	}
}

func TestEsAbsoluta(t *testing.T) {
	for p, want := range map[string]bool{
		"/opt/up.sh": true, "~/recetas/up.sh": true, "recetas/up.sh": false,
		"~": false, "~otro/up.sh": false, "./~/up.sh": false, "": false,
	} {
		if got := esAbsoluta(p); got != want {
			t.Errorf("esAbsoluta(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestGuardarRecetaRelativaPorEnlaceQueEscapaEsInvalida(t *testing.T) {
	fuera := t.TempDir()
	dir := t.TempDir()
	if err := os.Symlink(fuera, filepath.Join(dir, "sub")); err != nil {
		t.Skip("sin symlinks:", err)
	}
	s, _ := servicioDe(t, dir)
	_, err := s.Guardar("empresa", "api", Manifiesto{Nivel: NivelReceta, Receta: "sub/up.sh"})
	if !errors.Is(err, ErrInvalido) {
		t.Errorf("se esperaba ErrInvalido, fue %v", err)
	}
}

func TestGuardarUnFalloDeLaRaizNoEsUnManifiestoInvalido(t *testing.T) {
	// La carpeta del repo ya no existe: no es culpa del manifiesto (500, no 400).
	dir := filepath.Join(t.TempDir(), "desaparecido")
	s, _ := servicioDe(t, dir)
	_, err := s.Guardar("empresa", "api", Manifiesto{Nivel: NivelProceso, Comando: "x", Dir: "sub"})
	if err == nil {
		t.Fatal("se esperaba un error")
	}
	if errors.Is(err, ErrInvalido) {
		t.Errorf("un fallo de E/S no debe ser ErrInvalido: %v", err)
	}
}

// EfectivoEn lee el worktree de la tarjeta y no el checkout del workspace: lo que
// el repo trae sin commitear no viaja al worktree, y es ahí donde corre el entorno.
// El manifiesto propio sigue siendo el del workspace y manda sobre el borrador.
func TestEfectivoEnLeeElWorktree(t *testing.T) {
	checkout := repoDe(t, map[string]string{"compose.yaml": "services:\n  web:\n    build: .\n    ports: ['3000']\n"})
	s, _ := servicioDe(t, checkout)

	m, err := s.EfectivoEn("empresa", "api", "testdata/node-next") // el «worktree»: otro contenido
	if err != nil {
		t.Fatal(err)
	}
	igual(t, "nivel del worktree", m.Nivel, NivelProceso)
	igual(t, "comando del worktree", m.Comando, "pnpm run dev")
	if o, err := s.Obtener("empresa", "api"); err != nil || o.Efectivo.Nivel != NivelCompose {
		t.Fatalf("Obtener sigue leyendo el checkout: %v %+v", err, o.Efectivo)
	}

	// El manifiesto propio manda, venga el worktree de donde venga.
	if _, err := s.Guardar("empresa", "api", Manifiesto{Nivel: NivelProceso, Comando: "make dev"}); err != nil {
		t.Fatal(err)
	}
	m, err = s.EfectivoEn("empresa", "api", "testdata/node-next")
	if err != nil {
		t.Fatal(err)
	}
	igual(t, "comando propio", m.Comando, "make dev")
	igual(t, "origen propio", m.Origen, OrigenPropio)

	// Un workspace o un repo que el daemon no conoce no se resuelven, aunque se dé una carpeta.
	if _, err := s.EfectivoEn("otro", "api", "testdata/node-next"); !errors.Is(err, ErrNoExiste) {
		t.Errorf("workspace desconocido: %v", err)
	}
	if _, err := s.EfectivoEn("empresa", "../x", "testdata/node-next"); !errors.Is(err, ErrNoExiste) {
		t.Errorf("repo desconocido: %v", err)
	}
}

// Un archivo propio con las claves antiguas (en español) se lee igual, con un
// aviso, sin reescribirlo; al guardarlo queda con las claves nuevas.
func TestPropioConClavesAntiguasSeLeeConAviso(t *testing.T) {
	s, home := servicioDe(t, t.TempDir())
	ruta := filepath.Join(home, "empresa", "entornos", "api.yaml")
	_ = os.MkdirAll(filepath.Dir(ruta), 0o700)
	antiguo := "nivel: 2\ncompose: compose.yaml\napp: { servicio: api, puerto_interno: 8000, listo: /up, falla: Fatal }\ndatos: { tipo: postgres, servicio: db, cargar: make seed }\nacciones: { Seed: seed }\nlimites: { cpus: 2, memoria: 512M }\n"
	if err := os.WriteFile(ruta, []byte(antiguo), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := s.Obtener("empresa", "api")
	if err != nil || r.Propio == nil {
		t.Fatalf("%v %v", r.Avisos, err)
	}
	igual(t, "app", r.Propio.App, &App{Servicio: "api", PuertoInterno: 8000, Listo: "/up", Falla: "Fatal"})
	igual(t, "datos", r.Propio.Datos, &Datos{Tipo: DatosPostgres, Servicio: "db", Cargar: "make seed"})
	igual(t, "limites", r.Propio.Limites, &Limites{CPUs: 2, Memoria: "512M"})
	if r.Propio.Nivel != NivelCompose || r.Propio.Acciones["Seed"] != "seed" {
		t.Fatalf("%+v", r.Propio)
	}
	avisos := strings.Join(r.Avisos, "\n")
	if !strings.Contains(avisos, "claves antiguas") || !strings.Contains(avisos, "nivel → level") {
		t.Fatalf("avisos: %q", r.Avisos)
	}
	if b, _ := os.ReadFile(ruta); string(b) != antiguo {
		t.Fatalf("el archivo propio no se reescribe al leer: %q", b)
	}
	if _, err := os.Stat(ruta + ".antes-idioma"); err == nil {
		t.Fatal("no debe haber respaldo: no se reescribió nada")
	}
	// Guardar lo deja con las claves nuevas y el aviso desaparece.
	r, err = s.Guardar("empresa", "api", *r.Propio)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(ruta)
	txt := string(b)
	for _, q := range []string{"level: 2", "service: api", "internal_port: 8000", "ready: /up", "fails: Fatal", "data:", "type: postgres", "load: make seed", "actions:", "limits:", "memory: 512M"} {
		if !strings.Contains(txt, q) {
			t.Errorf("falta %q en:\n%s", q, txt)
		}
	}
	for _, viejo := range []string{"nivel:", "servicio:", "puerto_interno:", "listo:", "falla:", "datos:", "tipo:", "cargar:", "acciones:", "limites:", "memoria:"} {
		if strings.Contains(txt, viejo) {
			t.Errorf("queda %q en:\n%s", viejo, txt)
		}
	}
	if strings.Contains(strings.Join(r.Avisos, "\n"), "claves antiguas") {
		t.Fatalf("tras guardar no debe avisar: %q", r.Avisos)
	}
}
