package gh

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, nombre string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", nombre))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParsearLista(t *testing.T) {
	prs, err := ParsearLista(fixture(t, "lista.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(prs) != 4 {
		t.Fatalf("se esperaban 4 PRs (el de número 0 se descarta): %d", len(prs))
	}
	casos := []struct {
		numero   int
		estado   string
		base     string
		decision string
		checks   ResumenChecks
	}{
		{12, EstadoAbierto, "main", "aprobado", ResumenChecks{Estado: ChecksCorriendo, OK: 2, Corriendo: 1, Total: 3}},
		{13, EstadoBorrador, "qa", "pendiente", ResumenChecks{Estado: ChecksFalla, Falla: 1, Corriendo: 1, Total: 2}},
		{10, EstadoFusionado, "qa", "cambios", ResumenChecks{Estado: ChecksNinguno}},
		{9, EstadoCerrado, "main", "", ResumenChecks{Estado: ChecksNinguno}},
	}
	for i, c := range casos {
		p := prs[i]
		if p.Numero != c.numero || p.Estado != c.estado || p.Base != c.base || p.Decision != c.decision || p.Checks != c.checks {
			t.Errorf("PR %d: %+v; se esperaba %+v", c.numero, p, c)
		}
		if p.Head != "fix/nub-090" || !strings.HasSuffix(p.URL, "/pull/"+strconv.Itoa(c.numero)) || p.Titulo == "" {
			t.Errorf("PR %d: head/url/título %+v", c.numero, p)
		}
	}
	if !prs[0].Actualizado.Equal(time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("actualizado %v", prs[0].Actualizado)
	}
	if _, err := ParsearLista([]byte("{")); err == nil {
		t.Error("aceptó basura")
	}
}

func TestParsearVista(t *testing.T) {
	d, err := ParsearVista(fixture(t, "vista.json"))
	if err != nil {
		t.Fatal(err)
	}
	if d.Numero != 12 || d.Estado != EstadoAbierto || d.Autor.Login != "ana" || d.Head != "fix/nub-090" || d.Base != "main" {
		t.Fatalf("cabecera %+v", d)
	}
	if d.Fusionado != nil || d.Cerrado != nil {
		t.Errorf("fusionado/cerrado deberían faltar: %v %v", d.Fusionado, d.Cerrado)
	}
	if d.Fusionable != "si" || d.Bloqueo != "detras" || d.Decision != "cambios" {
		t.Errorf("fusionable %q bloqueo %q decision %q", d.Fusionable, d.Bloqueo, d.Decision)
	}
	if d.Adiciones != 40 || d.Borrados != 7 || d.NArchivos != 2 || len(d.Archivos) != 2 || d.Archivos[0] != (Archivo{"api/telefono.go", 30, 5}) {
		t.Errorf("archivos %+v", d.Archivos)
	}
	if len(d.Commits) != 2 || d.Commits[0].Autor != "ana" || d.Commits[1].Autor != "Bot Sin Login" || d.Commits[0].Titulo != "valida prefijo" {
		t.Errorf("commits %+v", d.Commits)
	}
	for _, c := range d.Commits {
		if strings.Contains(c.Autor, "@") {
			t.Errorf("un commit lleva un correo: %q", c.Autor)
		}
	}
	// Checks: test falla (job 222 del run 111), lint omitido, deploy cancelado, status pendiente.
	want := []struct {
		nombre, estado, conclusion string
		run, job                   int64
	}{
		{"test", "terminado", "falla", 111, 222},
		{"lint", "terminado", "omitido", 111, 223},
		{"deploy", "terminado", "cancelado", 115, 300},
		{"ci/legacy", "corriendo", "", 0, 0},
	}
	if len(d.Checks) != len(want) {
		t.Fatalf("checks %+v", d.Checks)
	}
	for i, w := range want {
		c := d.Checks[i]
		if c.Nombre != w.nombre || c.Estado != w.estado || c.Conclusion != w.conclusion || c.RunID != w.run || c.JobID != w.job {
			t.Errorf("check %d: %+v; se esperaba %+v", i, c, w)
		}
	}
	if d.Checks[0].ID != "222" || d.Checks[3].ID != "ci/legacy" || d.Checks[0].Flujo != "CI" || d.Checks[0].Inicio == nil || d.Checks[2].Inicio != nil {
		t.Errorf("ids/flujo/fechas %+v", d.Checks)
	}
	if d.ResumenChecks != (ResumenChecks{Estado: ChecksFalla, OK: 1, Falla: 2, Corriendo: 1, Total: 4}) {
		t.Errorf("resumen %+v", d.ResumenChecks)
	}
	// Revisiones: la PENDING (borrador sin enviar) no sale.
	estados := []string{}
	for _, r := range d.Revisiones {
		estados = append(estados, r.Autor+":"+r.Estado)
	}
	if !slices.Equal(estados, []string{"luis:cambios", "eva:comentario", "mia:descartada"}) {
		t.Errorf("revisiones %v", estados)
	}
	if !slices.Equal(d.RevisoresPedidos, []Revisor{{Login: "luis"}, {Equipo: "backend"}}) {
		t.Errorf("revisores %+v", d.RevisoresPedidos)
	}
	if len(d.Comentarios) != 1 || d.Comentarios[0].ID != "IC_1" || d.Comentarios[0].Autor != "luis" {
		t.Errorf("comentarios %+v", d.Comentarios)
	}
	if !slices.Equal(d.Labels, []Label{{"bug", "d73a4a"}}) || !slices.Equal(d.Asignados, []string{"ana"}) || d.Milestone != "v1.2" {
		t.Errorf("labels %+v asignados %v milestone %q", d.Labels, d.Asignados, d.Milestone)
	}
	if d.AutoMerge == nil || d.AutoMerge.Metodo != "squash" {
		t.Errorf("auto merge %+v", d.AutoMerge)
	}
	// Lo que no trae `pr view` sale como lista vacía, no null.
	if d.HilosRevision == nil || d.Cierra == nil || d.Metodos == nil || d.Avisos == nil {
		t.Error("listas nulas")
	}
}

func TestParsearVistaRechaza(t *testing.T) {
	for _, b := range []string{"no", `{"number":0}`, `[]`} {
		if _, err := ParsearVista([]byte(b)); err == nil {
			t.Errorf("aceptó %q", b)
		}
	}
}

func TestCompletarGraphQL(t *testing.T) {
	d, _ := ParsearVista(fixture(t, "vista.json"))
	if err := CompletarGraphQL(&d, fixture(t, "graphql.json")); err != nil {
		t.Fatal(err)
	}
	if d.Puede != (Permisos{Fusionar: true, Revisar: true, Editar: true}) {
		t.Errorf("puede %+v", d.Puede)
	}
	if !slices.Equal(d.Metodos, []string{"squash", "rebase"}) {
		t.Errorf("métodos %v", d.Metodos)
	}
	if len(d.Cierra) != 1 || d.Cierra[0].Numero != 7 {
		t.Errorf("cierra %+v", d.Cierra)
	}
	if d.Commits[0].Checks != ChecksOK || d.Commits[1].Checks != ChecksFalla {
		t.Errorf("checks por commit %+v", d.Commits)
	}
	if len(d.HilosRevision) != 2 {
		t.Fatalf("hilos %+v", d.HilosRevision)
	}
	h0, h1 := d.HilosRevision[0], d.HilosRevision[1]
	if h0.ID != "PRRT_abc" || h0.Ruta != "api/telefono.go" || h0.Linea != 12 || h0.Resuelto || len(h0.Comentarios) != 2 || h0.Comentarios[1].Autor != "ana" {
		t.Errorf("hilo 0 %+v", h0)
	}
	if h1.Linea != 4 || !h1.Resuelto || !h1.Desactualizado || h1.Comentarios == nil {
		t.Errorf("hilo 1 (línea original, resuelto) %+v", h1)
	}

	// El autor del PR no puede revisarlo; sin permiso de escritura no fusiona.
	d2, _ := ParsearVista(fixture(t, "vista.json"))
	g := strings.Replace(strings.Replace(string(fixture(t, "graphql.json")), `"login":"luis"},`, `"login":"ana"},`, 1), `"WRITE"`, `"READ"`, 1)
	if err := CompletarGraphQL(&d2, []byte(g)); err != nil {
		t.Fatal(err)
	}
	if d2.Puede.Revisar || d2.Puede.Fusionar {
		t.Errorf("puede %+v", d2.Puede)
	}

	if err := CompletarGraphQL(&d, fixture(t, "graphql_error.json")); err == nil || !strings.Contains(err.Error(), "Could not resolve") {
		t.Errorf("err = %v", err)
	}
	if err := CompletarGraphQL(&d, []byte("x")); err == nil {
		t.Error("aceptó basura")
	}
}

func TestTraducciones(t *testing.T) {
	tabla := []struct {
		f        func(string) string
		entrada  string
		esperado string
	}{
		{fusionable, "MERGEABLE", "si"}, {fusionable, "CONFLICTING", "conflictos"}, {fusionable, "UNKNOWN", "desconocido"},
		{bloqueo, "CLEAN", "limpio"}, {bloqueo, "HAS_HOOKS", "limpio"}, {bloqueo, "BLOCKED", "bloqueado"}, {bloqueo, "BEHIND", "detras"},
		{bloqueo, "DIRTY", "conflictos"}, {bloqueo, "UNSTABLE", "inestable"}, {bloqueo, "DRAFT", "borrador"}, {bloqueo, "", "desconocido"},
		{decisionPR, "APPROVED", "aprobado"}, {decisionPR, "CHANGES_REQUESTED", "cambios"}, {decisionPR, "REVIEW_REQUIRED", "pendiente"}, {decisionPR, "", ""},
		{conclusion, "TIMED_OUT", "falla"}, {conclusion, "STARTUP_FAILURE", "falla"}, {conclusion, "STALE", "omitido"}, {conclusion, "NEUTRAL", "neutral"},
		{estadoRollup, "ERROR", ChecksFalla}, {estadoRollup, "EXPECTED", ChecksCorriendo}, {estadoRollup, "SUCCESS", ChecksOK},
	}
	for _, c := range tabla {
		if got := c.f(c.entrada); got != c.esperado {
			t.Errorf("%q → %q; se esperaba %q", c.entrada, got, c.esperado)
		}
	}
}

func TestSlugDeURL(t *testing.T) {
	tabla := []struct {
		url, dueno, nombre string
		ok                 bool
	}{
		{"https://github.com/acme/api/pull/12", "acme", "api", true},
		{"https://ghe.empresa.com/equipo/mi.repo/pull/3", "equipo", "mi.repo", true},
		{"https://github.com/acme", "", "", false},
		{"no es url", "", "", false},
		{"https://github.com/-x/../pull/1", "", "", false},
	}
	for _, c := range tabla {
		d, n, ok := SlugDeURL(c.url)
		if d != c.dueno || n != c.nombre || ok != c.ok {
			t.Errorf("%q → %q %q %v", c.url, d, n, ok)
		}
	}
}

func TestUltimasLineas(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 500; i++ {
		b.WriteString("línea " + strconv.Itoa(i) + "\r\n")
	}
	ls := UltimasLineas([]byte(b.String()), 200, 2000)
	if len(ls) != 200 || ls[0] != "línea 300" || ls[199] != "línea 499" {
		t.Fatalf("%d líneas: %q … %q", len(ls), ls[0], ls[len(ls)-1])
	}
	larga := UltimasLineas([]byte(strings.Repeat("ñ", 3000)), 10, 2001)
	if len(larga) != 1 || len(larga[0]) > 2004 || !strings.HasSuffix(larga[0], "…") || !strings.HasPrefix(larga[0], "ññ") {
		t.Fatalf("recorte: %d bytes", len(larga[0]))
	}
	if got := UltimasLineas(nil, 10, 10); got == nil || len(got) != 0 {
		t.Fatalf("vacío: %v", got)
	}
}

// ejecutorTabla responde por el primer argumento útil (subcomando) y anota las llamadas.
type ejecutorTabla struct {
	salidas  map[string][]byte
	errores  map[string]error
	llamadas [][]string
}

func (e *ejecutorTabla) correr(_ context.Context, _ string, _ []string, args ...string) ([]byte, error) {
	e.llamadas = append(e.llamadas, args)
	k := args[0] + " " + args[1]
	if err := e.errores[k]; err != nil {
		return nil, err
	}
	return e.salidas[k], nil
}

func TestVerPRUneVistaYGraphQL(t *testing.T) {
	e := &ejecutorTabla{salidas: map[string][]byte{"pr view": fixture(t, "vista.json"), "api graphql": fixture(t, "graphql.json")}}
	c := Cliente{Ejecutar: e.correr}
	d, err := c.VerPR(context.Background(), "/repo", "", 12)
	if err != nil {
		t.Fatal(err)
	}
	if d.Slug != "acme/api" || len(d.HilosRevision) != 2 || len(d.Avisos) != 0 {
		t.Fatalf("slug %q hilos %d avisos %v", d.Slug, len(d.HilosRevision), d.Avisos)
	}
	g := e.llamadas[1]
	if !slices.Contains(g, "owner=acme") || !slices.Contains(g, "name=api") || !slices.Contains(g, "n=12") || g[slices.Index(g, "n=12")-1] != "-F" {
		t.Fatalf("graphql %v", g)
	}

	// Si GraphQL falla, el detalle sale igual con un aviso.
	e2 := &ejecutorTabla{salidas: map[string][]byte{"pr view": fixture(t, "vista.json")},
		errores: map[string]error{"api graphql": &ErrSalida{Codigo: 1, Stderr: "HTTP 502"}}}
	d2, err := Cliente{Ejecutar: e2.correr}.VerPR(context.Background(), "/repo", "", 12)
	if err != nil || len(d2.Avisos) != 1 || !strings.Contains(d2.Avisos[0], "502") || d2.Titulo == "" {
		t.Fatalf("d2 %+v err %v", d2.Avisos, err)
	}
	if _, err := (Cliente{Ejecutar: e.correr}).VerPR(context.Background(), "/repo", "", 0); err == nil {
		t.Fatal("aceptó el PR 0")
	}
}

func TestListarPRsSinSesion(t *testing.T) {
	e := &ejecutorTabla{errores: map[string]error{"pr list": &ErrSalida{Codigo: 4, Stderr: "gh auth login"}}}
	if _, err := (Cliente{Ejecutar: e.correr}).ListarPRs(context.Background(), "/r", "x", ""); !errors.Is(err, ErrNoDisponible) {
		t.Fatalf("err = %v", err)
	}
	if _, err := (Cliente{Ejecutar: e.correr}).ListarPRs(context.Background(), "/r", "-x", ""); err == nil || len(e.llamadas) != 1 {
		t.Fatal("aceptó una rama que empieza por -")
	}
}

func TestLogJob(t *testing.T) {
	e := &ejecutorTabla{salidas: map[string][]byte{"run view": []byte("a\nb\nc\n")}}
	ls, err := Cliente{Ejecutar: e.correr}.LogJob(context.Background(), "/r", "", "acme/api", 222, 2)
	if err != nil || !slices.Equal(ls, []string{"b", "c"}) {
		t.Fatalf("%v %v", ls, err)
	}
	if a := e.llamadas[0]; !slices.Equal(a, []string{"run", "view", "--job", "222", "--log", "-R", "acme/api"}) {
		t.Fatalf("args %v", a)
	}
	for _, slug := range []string{"--repo=x/y", "a"} {
		if _, err := (Cliente{Ejecutar: e.correr}).LogJob(context.Background(), "/r", "", slug, 1, 2); err == nil {
			t.Errorf("aceptó el repo %q", slug)
		}
	}
}

func TestColaGuardaElFinal(t *testing.T) {
	c := &cola{max: 10}
	for i := 0; i < 100; i++ {
		c.Write([]byte("0123456789"))
	}
	c.Write([]byte("fin"))
	if got := string(c.Bytes()); got != "3456789fin" {
		t.Fatalf("%q", got)
	}
}
