package entornoapi

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker/falso"
	gitadapter "github.com/antoniojosev/amnesia/internal/adapters/git"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/ejecutar"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/nivel"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
)

const marcaAppComparar = "app-de-comparar-amnesia"

// TestAppDeComparar no es una prueba: es la app que lanzan las pruebas de la
// comparación (el binario de pruebas con marcaAppComparar). Escucha en PORT y
// responde con lo que hay en el worktree donde corre, que es lo que cambia de
// una rama a otra. Sin marcaAppComparar se salta.
func TestAppDeComparar(t *testing.T) {
	if !slices.Contains(flag.Args(), marcaAppComparar) {
		t.Skip("solo lo lanza el entorno de las pruebas")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })
	mux.HandleFunc("/items", func(w http.ResponseWriter, r *http.Request) {
		b, _ := os.ReadFile(filepath.Join(os.Getenv("AMNESIA_WORKTREE"), "items.json"))
		w.Header().Set("Content-Type", "application/json")
		w.Write(b)
	})
	mux.HandleFunc("/pagina", func(w http.ResponseWriter, r *http.Request) {
		b, _ := os.ReadFile(filepath.Join(os.Getenv("AMNESIA_WORKTREE"), "pagina.html"))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(b)
	})
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"metodo":%q,"auth":%q,"cuerpo":%q}`, r.Method, r.Header.Get("Authorization"), b)
	})
	_ = http.ListenAndServe("127.0.0.1:"+os.Getenv("PORT"), mux)
}

func gitEn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// repoApi vuelve repo git el checkout del repo api, con main en el estado dado.
func (m *mundo) repoApi(archivos map[string]string) string {
	m.t.Helper()
	return m.repoGit("api", archivos)
}

// repoGit vuelve repo git el checkout del repo dado, con main en el estado dado.
func (m *mundo) repoGit(nombre string, archivos map[string]string) string {
	m.t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		m.t.Skip("falta git")
	}
	repo, err := m.tr.CarpetaRepo("personal", nombre)
	if err != nil {
		m.t.Fatal(err)
	}
	gitEn(m.t, repo, "init", "-q", "-b", "main")
	for _, kv := range [][2]string{{"user.email", "olga@example.com"}, {"user.name", "Olga Ruiz"}, {"commit.gpgsign", "false"}} {
		gitEn(m.t, repo, "config", kv[0], kv[1])
	}
	for n, c := range archivos {
		if err := os.WriteFile(filepath.Join(repo, n), []byte(c), 0o644); err != nil {
			m.t.Fatal(err)
		}
	}
	gitEn(m.t, repo, "add", ".")
	gitEn(m.t, repo, "commit", "-q", "-m", "base")
	m.ents.Git = gitadapter.Cliente{}
	return repo
}

// conProxy monta el daemon de la prueba con el proxy de entornos por delante,
// como el real: la comparación pide a los dos entornos por él.
func (m *mundo) conProxy() {
	m.t.Helper()
	proxy := &puertosentorno.Proxy{Destinos: []puertosentorno.Destinos{m.puertos}}
	mux := m.mux()
	m.srv.Close()
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if proxy.Atiende(r) {
			proxy.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	m.tr.URLDaemon = m.srv.URL
}

// conAppReal sustituye el gestor de entornos por uno sin las sondas falsas del
// mundo: el entorno solo está listo cuando la app de verdad responde.
func (m *mundo) conAppReal() {
	m.t.Helper()
	exe, err := os.Executable()
	if err != nil {
		m.t.Fatal(err)
	}
	if strings.ContainsAny(exe, " '\"\\") {
		m.t.Skip("la ruta del binario de pruebas tiene caracteres que el manifiesto interpretaría")
	}
	ejec, err := ejecutar.Nuevo(ejecutar.Config{
		Dir: m.t.TempDir(), Gracia: 300_000_000,
		Capacidades: &ejecutar.Capacidades{Motivo: "prueba sin systemd"},
	})
	if err != nil {
		m.t.Fatal(err)
	}
	m.ej = ejec
	m.ents.Cerrar()
	m.ents = &app.Entornos{
		Trabajo: m.tr, Manifiestos: m.man, Proceso: nivel.NuevoProceso(ejec), Receta: nivel.NuevaReceta(nil),
		Ejecutar: ejec, Dir: m.estados, Git: gitadapter.Cliente{},
	}
	m.tr.Entornos = m.ents
	m.manifiesto(manifiesto.Manifiesto{
		Nivel:   manifiesto.NivelProceso,
		Comando: exe + " -test.run=^TestAppDeComparar$ " + marcaAppComparar,
		App:     &manifiesto.App{Listo: "/health"},
	})
	m.t.Cleanup(func() {
		_ = ejec.PararDueño(context.Background(), puertosentorno.Dueño("personal", "PER-001"))
		_ = ejec.PararDueño(context.Background(), puertosentorno.Dueño("personal", "PER-001"+app.SufijoBase))
	})
}

func (m *mundo) comparar(ruta, cuerpo string) (int, map[string]any) {
	m.t.Helper()
	return m.postJSON(ruta, cuerpo)
}

// postJSON envía un POST y decodifica la respuesta como objeto JSON genérico.
func (m *mundo) postJSON(ruta, cuerpo string) (int, map[string]any) {
	m.t.Helper()
	var body io.Reader
	if cuerpo != "" {
		body = strings.NewReader(cuerpo)
	}
	res, err := http.Post(m.srv.URL+ruta, "application/json", body)
	if err != nil {
		m.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		m.t.Fatalf("%s: %v: %s", ruta, err, b)
	}
	return res.StatusCode, out
}

// La comparación por API: la misma petición al entorno de la tarjeta y a la base
// (main, con el mismo manifiesto) y el diff de JSON.
func TestCompararPorAPIContraMain(t *testing.T) {
	m := montarMundo(t)
	m.repoApi(map[string]string{
		"items.json":  `{"total":1,"items":[{"id":1,"nombre":"taza"}]}`,
		"pagina.html": "<html><body><h1>Tienda</h1><ul><li>taza</li><li>plato</li></ul></body></html>",
	})
	m.conAppReal()
	m.conProxy()
	if err := os.WriteFile(filepath.Join(m.wt, "items.json"), []byte(`{"total":2,"items":[{"id":1,"nombre":"taza"},{"id":2,"nombre":"vaso"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.wt, "pagina.html"), []byte("<html><body><h1>Tienda</h1><ul><li>taza</li><li>vaso</li></ul></body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Sin el entorno de la tarjeta arriba no hay con qué comparar: 409.
	if c, r := m.comparar(rutaEntorno+"/comparar", `{"ruta":"/items"}`); c != 409 || !strings.Contains(r["error"].(string), "levántalo con up") {
		t.Fatalf("sin entorno: %d %v", c, r)
	}
	if c, _, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 {
		t.Fatalf("up: %d %s", c, cuerpo)
	}
	if c, b := m.postJSON(rutaEntorno+"/base/up", `{"esperar":true,"base":"no-existe"}`); c != 400 || !strings.Contains(b["error"].(string), "no existe en el repo") {
		t.Fatalf("base inexistente: %d %v", c, b)
	}

	// Sin permiso para levantar la base: 409 con cómo seguir.
	if c, r := m.comparar(rutaEntorno+"/comparar", `{"ruta":"/items","no_arrancar":true}`); c != 409 || !strings.Contains(r["error"].(string), "base/up") {
		t.Fatalf("no_arrancar: %d %v", c, r)
	}

	c, r := m.comparar(rutaEntorno+"/comparar", `{"ruta":"/items"}`)
	if c != 200 {
		t.Fatalf("comparar: %d %v", c, r)
	}
	if r["igual"] != false || r["formato"] != "json" || r["metodo"] != "GET" || r["ruta"] != "/items" {
		t.Fatalf("%v", r)
	}
	difs, _ := r["diferencias"].([]any)
	vistas := map[string]string{}
	for _, d := range difs {
		d := d.(map[string]any)
		vistas[d["ruta"].(string)] = d["tipo"].(string)
	}
	if len(vistas) != 2 || vistas["$.total"] != "cambiado" || vistas["$.items[1]"] != "solo_rama" {
		t.Fatalf("diferencias: %v", difs)
	}
	base := r["base"].(map[string]any)
	if base["estado"] != "listo" || base["ref"] != "main" || base["slug"] != "per-001-base" {
		t.Fatalf("base: %v", base)
	}
	if rb := r["respuesta_base"].(map[string]any); rb["estado"] != float64(200) || !strings.Contains(rb["url"].(string), "per-001-base.localhost") {
		t.Fatalf("respuesta de la base: %v", rb)
	}
	if rr := r["respuesta_rama"].(map[string]any); !strings.Contains(rr["url"].(string), "per-001.localhost") {
		t.Fatalf("respuesta de la rama: %v", rr)
	}

	// Un HTML se compara por líneas: llegan trozos con lo que solo tiene cada lado.
	c, r = m.comparar(rutaEntorno+"/comparar", `{"ruta":"/pagina"}`)
	if c != 200 || r["igual"] != false || r["formato"] != "html" {
		t.Fatalf("comparar HTML: %d %v", c, r)
	}
	trozos, _ := r["trozos"].([]any)
	var quitada, anadida bool
	for _, tr := range trozos {
		lineas, _ := tr.(map[string]any)["lineas"].([]any)
		for _, l := range lineas {
			l := l.(map[string]any)
			quitada = quitada || (l["op"] == "-" && l["texto"] == "<li>plato</li>")
			anadida = anadida || (l["op"] == "+" && l["texto"] == "<li>vaso</li>")
		}
	}
	if !quitada || !anadida {
		t.Fatalf("el HTML debía mostrar plato → vaso: %v", r["trozos"])
	}

	// La misma petición, con método, cabeceras y cuerpo, llega igual a los dos.
	c, r = m.comparar(rutaEntorno+"/comparar", `{"ruta":"/echo","metodo":"POST","cuerpo":"hola","cabeceras":{"Authorization":"Bearer x"}}`)
	if c != 200 || r["igual"] != true {
		t.Fatalf("el eco debe ser igual en los dos: %d %v", c, r)
	}

	// La forma de ruta de /api/tableros/… hace lo mismo; ignorar tapa lo que cambia.
	c, r = m.comparar(rutaTablero+"/comparar", `{"ruta":"/items","ignorar":["total","$.items[1]"]}`)
	if c != 200 || r["igual"] != true {
		t.Fatalf("con lo que difiere ignorado deben ser iguales: %d %v", c, r)
	}

	// Estado de la base por API, y apagarla.
	var b app.BaseEntorno
	if c := pedir(t, m.srv, rutaEntorno+"/base", &b); c != 200 || b.Estado != domain.EntornoListo || b.Commit == "" {
		t.Fatalf("GET base: %d %+v", c, b)
	}
	if c, o := m.postJSON(rutaEntorno+"/base/down", ""); c != 200 || o["estado"] != "apagado" {
		t.Fatalf("base/down: %d %v", c, o)
	}
	if c := pedir(t, m.srv, rutaEntorno+"/base", &b); c != 200 || b.Estado != domain.EntornoVacio {
		t.Fatalf("GET base tras down: %d %+v", c, b)
	}
	// El entorno de la tarjeta sigue en pie.
	if en := m.get(rutaEntorno); en.Estado != domain.EntornoListo {
		t.Fatalf("la tarjeta: %+v", en)
	}
	if c, o := m.postJSON(rutaEntorno+"/base/destroy", ""); c != 200 || o["estado"] != "vacio" {
		t.Fatalf("base/destroy: %d %v", c, o)
	}
}

func TestCompararPeticionesInvalidas(t *testing.T) {
	m := montarMundo(t)
	for _, prueba := range []struct {
		ruta, cuerpo string
		quiere       int
		texto        string
	}{
		{rutaEntorno + "/comparar", ``, 400, "cuerpo"},
		{rutaEntorno + "/comparar", `{"ruta":"/x","raro":1}`, 400, "raro"},
		{rutaEntorno + "/comparar", `{"ruta":"http://otro-host/x"}`, 400, "ruta"},
		{rutaEntorno + "/comparar", `{"ruta":"/x","metodo":"TRACE"}`, 400, "TRACE"},
		{rutaEntorno + "/comparar", `{"ruta":"/x","cabeceras":{"Host":"otro"}}`, 400, "Host"},
		{"/api/tarjetas/per/PER-999/entorno/comparar", `{"ruta":"/x"}`, 404, ""},
		{"/api/tarjetas/per/PER-999/entorno/base/up", ``, 404, ""},
		{rutaEntorno + "/base/up", `{"raro":1}`, 400, "raro"},
		// Sin git en este daemon la base no se puede levantar: 503.
		{rutaEntorno + "/base/up", ``, 503, "sin git"},
	} {
		c, r := m.postJSON(prueba.ruta, prueba.cuerpo)
		if c != prueba.quiere || !strings.Contains(fmt.Sprint(r["error"]), prueba.texto) {
			t.Errorf("%s %s: %d %v (quería %d %q)", prueba.ruta, prueba.cuerpo, c, r, prueba.quiere, prueba.texto)
		}
	}
	var b app.BaseEntorno
	if c := pedir(t, m.srv, rutaEntorno+"/base", &b); c != 200 || b.Estado != domain.EntornoVacio || b.Slug != "per-001-base" {
		t.Fatalf("GET base: %d %+v", c, b)
	}
}

// Con compose, la tarjeta y su base conviven: dos proyectos con sus propias
// etiquetas, y la base no se cuenta entre los huérfanos mientras la tarjeta existe.
func TestBaseDeComposeConviveConLaTarjeta(t *testing.T) {
	m := montarMundo(t)
	dk := falso.NuevoDocker()
	m.dk = dk
	m.ents.Cerrar()
	m.ents = m.nuevosEntornos()
	m.tr.Entornos = m.ents
	m.srv.Close()
	m.srv = httptest.NewServer(m.mux())
	m.repoApi(map[string]string{"compose.yaml": "services:\n  web:\n    image: nginx\n    ports:\n      - \"8080:80\"\n"})
	if err := os.WriteFile(filepath.Join(m.wt, "compose.yaml"), []byte("services:\n  web:\n    image: nginx\n    ports:\n      - \"8080:80\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelCompose, Compose: manifiesto.Lista{"compose.yaml"}})

	if c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 || en.Estado != domain.EntornoListo {
		t.Fatalf("up: %d %s", c, cuerpo)
	}
	c, b := m.postJSON(rutaEntorno+"/base/up", `{"esperar":true}`)
	if c != 200 || b["estado"] != "listo" || b["tipo"] != "compose" {
		t.Fatalf("base/up: %d %v", c, b)
	}
	card, base := nivel.NombreProyecto("personal", "per-001"), nivel.NombreProyecto("personal", "per-001-base")
	if got := dk.Proyectos(); !slices.Equal(got, []string{base, card}) && !slices.Equal(got, []string{card, base}) {
		t.Fatalf("proyectos levantados: %v", got)
	}
	// La base lleva su propia etiqueta de tarjeta: sus contenedores no son los de la tarjeta.
	lista, err := dk.ProyectosAmnesia(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	etiquetas := map[string]string{}
	for _, p := range lista {
		etiquetas[p.Nombre] = p.Tarjeta
	}
	if etiquetas[card] != "PER-001" || etiquetas[base] != "PER-001"+app.SufijoBase {
		t.Fatalf("etiquetas: %v", etiquetas)
	}
	// El entorno de la tarjeta sigue siendo el suyo.
	if en := m.get(rutaEntorno); en.Estado != domain.EntornoListo || en.Tipo != "compose" || en.Slug != "per-001" {
		t.Fatalf("la tarjeta: %+v", en)
	}
	// Con la tarjeta viva, la base no es un huérfano.
	lim := &app.Limpieza{Trabajo: m.tr, Entornos: m.ents}
	for _, h := range lim.Huerfanos(context.Background()).Huerfanos {
		if h.Tipo == "compose" {
			t.Fatalf("la base de una tarjeta que existe no es un huérfano: %+v", h)
		}
	}

	// Apagar la base y volver a levantarla conserva sus volúmenes: solo destruir
	// los borra. Ninguna bajada de la base lleva «-v» hasta entonces.
	if c, o := m.postJSON(rutaEntorno+"/base/down", ""); c != 200 || o["estado"] != "apagado" {
		t.Fatalf("base/down: %d %v", c, o)
	}
	if c, o := m.postJSON(rutaEntorno+"/base/up", `{"esperar":true}`); c != 200 || o["estado"] != "listo" {
		t.Fatalf("base/up de nuevo: %d %v", c, o)
	}
	if n := bajasDe(dk, base, true); n != 0 {
		t.Fatalf("apagar y volver a levantar la base borró sus volúmenes (%d bajadas con -v)", n)
	}
	if n := bajasDe(dk, base, false); n == 0 {
		t.Fatal("base/down debía bajar el compose de la base")
	}

	// Apagar la tarjeta apaga su base: los dos proyectos bajan.
	if c, _, cuerpo := m.post(rutaEntorno+"/down", ""); c != 200 {
		t.Fatalf("down: %d %s", c, cuerpo)
	}
	bajados := map[string]bool{}
	for _, l := range dk.Llamadas() {
		if l.Verbo == "down" {
			bajados[l.Proyecto] = true
		}
	}
	if !bajados[card] || !bajados[base] {
		t.Fatalf("down debía bajar la tarjeta y su base: %v", bajados)
	}
	if got := dk.Proyectos(); len(got) != 0 {
		t.Fatalf("quedan proyectos levantados: %v", got)
	}
	// Destruir la tarjeta borra los volúmenes de la base y su carpeta.
	if c, _, cuerpo := m.post(rutaEntorno+"/destroy", ""); c != 200 {
		t.Fatalf("destroy: %d %s", c, cuerpo)
	}
	if _, err := os.Stat(filepath.Join(m.estados, "personal", "per-001")); !os.IsNotExist(err) {
		t.Fatalf("la carpeta de la tarjeta (con la base dentro) debía borrarse: %v", err)
	}
}

// bajasDe cuenta las bajadas de compose de un proyecto, con o sin volúmenes.
func bajasDe(dk *falso.Docker, proyecto string, volumenes bool) int {
	n := 0
	for _, l := range dk.Llamadas() {
		if l.Verbo == "down" && l.Proyecto == proyecto && l.Volumenes == volumenes {
			n++
		}
	}
	return n
}

// Tras reiniciar el daemon, la base que dejó corriendo se baja sin volúmenes:
// con base/down y al volver a levantarla. Solo destruir los borra.
func TestBaseDeComposeTrasReiniciarConservaLosVolumenes(t *testing.T) {
	m := montarMundo(t)
	dk := falso.NuevoDocker()
	m.dk = dk
	m.ents.Cerrar()
	m.ents = m.nuevosEntornos()
	m.tr.Entornos = m.ents
	m.srv.Close()
	m.srv = httptest.NewServer(m.mux())
	const yaml = "services:\n  web:\n    image: nginx\n    ports:\n      - \"8080:80\"\n"
	m.repoApi(map[string]string{"compose.yaml": yaml})
	if err := os.WriteFile(filepath.Join(m.wt, "compose.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelCompose, Compose: manifiesto.Lista{"compose.yaml"}})
	base := nivel.NombreProyecto("personal", "per-001-base")
	reiniciar := func() {
		m.reiniciar()
		m.ents.Git = gitadapter.Cliente{}
	}

	if c, b := m.postJSON(rutaEntorno+"/base/up", `{"esperar":true}`); c != 200 || b["estado"] != "listo" {
		t.Fatalf("base/up: %d %v", c, b)
	}
	// El daemon se reinicia con la base arriba: el nuevo no la supervisa y al
	// levantarla de nuevo limpia lo que dejó, sin tocar sus datos.
	reiniciar()
	if c, b := m.postJSON(rutaEntorno+"/base/up", `{"esperar":true}`); c != 200 || b["estado"] != "listo" {
		t.Fatalf("base/up tras reiniciar: %d %v", c, b)
	}
	if n := bajasDe(dk, base, true); n != 0 {
		t.Fatalf("levantar la base tras reiniciar borró sus volúmenes (%d)", n)
	}
	// Otra vez reiniciado, base/down baja lo que dejó sin borrar sus datos.
	reiniciar()
	if c, o := m.postJSON(rutaEntorno+"/base/down", ""); c != 200 || o["estado"] != "apagado" {
		t.Fatalf("base/down tras reiniciar: %d %v", c, o)
	}
	if n := bajasDe(dk, base, true); n != 0 {
		t.Fatalf("base/down tras reiniciar borró sus volúmenes (%d)", n)
	}
	if n := bajasDe(dk, base, false); n == 0 {
		t.Fatal("base/down tras reiniciar debía bajar el compose que dejó")
	}
	// Solo destruir borra los volúmenes.
	if c, o := m.postJSON(rutaEntorno+"/base/destroy", ""); c != 200 || o["estado"] != "vacio" {
		t.Fatalf("base/destroy: %d %v", c, o)
	}
	if n := bajasDe(dk, base, true); n == 0 {
		t.Fatal("base/destroy debía borrar los volúmenes")
	}
}

// Una base levantada sin el entorno de la tarjeta (la tarjeta sigue «vacio») no
// se queda corriendo cuando la tarjeta termina: el barrido la apaga.
func TestBarridoApagaLaBaseDeUnaTarjetaHecha(t *testing.T) {
	m := montarMundo(t)
	m.repoApi(map[string]string{"items.json": `{"total":1}`})
	m.conAppReal()
	m.conProxy()
	lim := m.conLimpieza(nil)

	c, b := m.postJSON(rutaEntorno+"/base/up", `{"esperar":true}`)
	if c != 200 || b["estado"] != "listo" {
		t.Fatalf("base/up: %d %v", c, b)
	}
	if en := m.get(rutaEntorno); en.Estado != domain.EntornoVacio {
		t.Fatalf("la base no es el entorno de la tarjeta: %+v", en)
	}
	puerto := int(b["app"].(map[string]any)["puerto"].(float64))
	if !slices.Contains(m.puertos.Todos(), puerto) {
		t.Fatal("la base debía tener su puerto reservado")
	}

	// En curso: el barrido no la toca.
	m.mover("en-curso")
	lim.Barrer(context.Background())
	if s, _ := m.ents.EstadoBase(context.Background(), "per", "PER-001"); s.Estado != domain.EntornoListo {
		t.Fatalf("la base de una tarjeta en curso sigue: %+v", s)
	}
	// Hecha: se apaga y suelta su puerto.
	m.mover("hecho")
	lim.Barrer(context.Background())
	if s, _ := m.ents.EstadoBase(context.Background(), "per", "PER-001"); s.Estado != domain.EntornoVacio {
		t.Fatalf("la base de una tarjeta hecha debía apagarse: %+v", s)
	}
	if slices.Contains(m.puertos.Todos(), puerto) {
		t.Fatal("apagar la base no soltó su puerto")
	}

	// Archivar destruye lo que quede de la base (su worktree) aunque la tarjeta no tenga entorno.
	if c, _ := m.postJSON(rutaEntorno+"/base/up", `{"esperar":true}`); c != 200 {
		t.Fatalf("base/up de nuevo: %d", c)
	}
	arbol := filepath.Join(m.dirEstado(), "base", "arbol", "api")
	if !existe(arbol) {
		t.Fatalf("la base debía tener su worktree en %s", arbol)
	}
	if _, err := lim.Archivar(context.Background(), "per", "PER-001"); err != nil {
		t.Fatal(err)
	}
	if existe(filepath.Join(m.dirEstado(), "base")) {
		t.Fatal("archivar debía borrar la base")
	}
}

// reiniciarReal simula un daemon reiniciado en un mundo con la app real: otro
// gestor sin memoria de lo anterior, sobre el mismo ejecutor (los procesos que
// dejó el daemon viejo siguen corriendo, como en la realidad).
func (m *mundo) reiniciarReal() {
	m.t.Helper()
	m.ents.Cerrar()
	m.ents = &app.Entornos{
		Trabajo: m.tr, Manifiestos: m.man, Proceso: nivel.NuevoProceso(m.ej), Receta: nivel.NuevaReceta(nil),
		Ejecutar: m.ej, Dir: m.estados, Git: gitadapter.Cliente{},
	}
	m.tr.Entornos = m.ents
	m.srv.Close()
	m.srv = httptest.NewServer(m.mux())
}

func puertoAbierto(puerto int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", puerto), 200*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// Si main avanza con la base ya lista, no se compara contra el commit viejo sin
// decirlo: la base y la comparación llevan un aviso hasta que se rehace la base.
func TestBaseAvisaSiLaRamaAvanzo(t *testing.T) {
	m := montarMundo(t)
	repo := m.repoApi(map[string]string{"items.json": `{"total":1}`})
	m.conAppReal()
	m.conProxy()
	if err := os.WriteFile(filepath.Join(m.wt, "items.json"), []byte(`{"total":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if c, _, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 {
		t.Fatalf("up: %d %s", c, cuerpo)
	}
	c, r := m.comparar(rutaEntorno+"/comparar", `{"ruta":"/items"}`)
	if c != 200 {
		t.Fatalf("comparar: %d %v", c, r)
	}
	if avisos, _ := r["base"].(map[string]any)["avisos"].([]any); len(avisos) != 0 {
		t.Fatalf("la base recién levantada no debía avisar: %v", avisos)
	}

	// main avanza.
	if err := os.WriteFile(filepath.Join(repo, "items.json"), []byte(`{"total":3}`), 0o644); err != nil {
		t.Fatal(err)
	}
	gitEn(t, repo, "commit", "-q", "-am", "main avanza")
	tieneAviso := func(avisos any) bool {
		l, _ := avisos.([]any)
		return len(l) == 1 && strings.Contains(fmt.Sprint(l[0]), "main avanzó") && strings.Contains(fmt.Sprint(l[0]), "base/down")
	}
	c, r = m.comparar(rutaEntorno+"/comparar", `{"ruta":"/items"}`)
	if c != 200 || !tieneAviso(r["base"].(map[string]any)["avisos"]) {
		t.Fatalf("comparar con main adelantada debía avisar: %d %v", c, r["base"])
	}
	var b app.BaseEntorno
	if c := pedir(t, m.srv, rutaEntorno+"/base", &b); c != 200 || len(b.Avisos) != 1 || !strings.Contains(b.Avisos[0], "main avanzó") {
		t.Fatalf("GET base: %d %+v", c, b)
	}

	// Rehacer la base la pone al día y quita el aviso.
	if c, _ := m.postJSON(rutaEntorno+"/base/down", ""); c != 200 {
		t.Fatalf("base/down: %d", c)
	}
	c, r = m.comparar(rutaEntorno+"/comparar", `{"ruta":"/items"}`)
	if c != 200 {
		t.Fatalf("comparar tras rehacer: %d %v", c, r)
	}
	if avisos, _ := r["base"].(map[string]any)["avisos"].([]any); len(avisos) != 0 {
		t.Fatalf("la base rehecha no debía avisar: %v", avisos)
	}
	if dif, _ := r["diferencias"].([]any); len(dif) != 1 {
		t.Fatalf("la base rehecha debía comparar contra el commit nuevo: %v", r["diferencias"])
	}
}

// Tras reiniciar el daemon, los procesos de la base siguen corriendo: el barrido
// los apaga cuando la tarjeta termina aunque este daemon ya no los supervise y la
// deja marcada como apagada (que no repita el trabajo lo prueba
// TestBarridoNoRepiteElTrabajoConLaBaseApagada).
func TestBarridoApagaLaBaseQueDejoUnDaemonAnterior(t *testing.T) {
	m := montarMundo(t)
	m.repoApi(map[string]string{"items.json": `{"total":1}`})
	m.conAppReal()
	m.conProxy()
	c, b := m.postJSON(rutaEntorno+"/base/up", `{"esperar":true}`)
	if c != 200 || b["estado"] != "listo" {
		t.Fatalf("base/up: %d %v", c, b)
	}
	puerto := int(b["app"].(map[string]any)["puerto"].(float64))
	if !puertoAbierto(puerto) {
		t.Fatal("la base debía estar escuchando")
	}

	m.reiniciarReal()
	lim := m.conLimpieza(nil)
	if s, _ := m.ents.EstadoBase(context.Background(), "per", "PER-001"); s.Estado != domain.EntornoVacio {
		t.Fatalf("el daemon nuevo no supervisa la base: %+v", s)
	}
	m.mover("en-curso")
	lim.Barrer(context.Background())
	if !puertoAbierto(puerto) {
		t.Fatal("con la tarjeta en curso el barrido no toca la base")
	}
	m.mover("hecho")
	lim.Barrer(context.Background())
	cerrado := false
	for i := 0; i < 30 && !cerrado; i++ {
		if cerrado = !puertoAbierto(puerto); !cerrado {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if !cerrado {
		t.Fatal("el barrido debía apagar la base que dejó el daemon anterior")
	}
	if !existe(filepath.Join(m.dirEstado(), "base", "arbol", "api")) {
		t.Fatal("apagar la base conserva su worktree")
	}
	if !existe(filepath.Join(m.dirEstado(), "base", "apagada")) {
		t.Fatal("la base apagada debía quedar marcada para que el barrido no repita el trabajo")
	}
}

// Una tarjeta terminada cuyo entorno ya está apagado (o no se levantó nunca) no
// deja la base corriendo: el barrido la apaga aunque DecidirLimpieza no tenga
// nada que hacer con el entorno de la tarjeta (aún no toca destruirlo).
func TestBarridoApagaLaBaseConElEntornoDeLaTarjetaApagado(t *testing.T) {
	m := montarMundo(t)
	m.repoApi(map[string]string{"items.json": `{"total":1}`})
	m.conAppReal()
	m.conProxy()
	lim := m.conLimpieza(nil)

	if c, _, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 {
		t.Fatalf("up: %d %s", c, cuerpo)
	}
	if c, _, cuerpo := m.post(rutaEntorno+"/down", ""); c != 200 {
		t.Fatalf("down: %d %s", c, cuerpo)
	}
	// La base se levanta después de apagar la tarjeta, así que down no la apagó.
	c, b := m.postJSON(rutaEntorno+"/base/up", `{"esperar":true}`)
	if c != 200 || b["estado"] != "listo" {
		t.Fatalf("base/up: %d %v", c, b)
	}
	puerto := int(b["app"].(map[string]any)["puerto"].(float64))
	if en := m.get(rutaEntorno); en.Estado != domain.EntornoApagado {
		t.Fatalf("la tarjeta debía quedar con el entorno apagado: %+v", en)
	}

	m.mover("hecho")
	res := lim.Barrer(context.Background())
	if len(res.Acciones) != 0 {
		t.Fatalf("con el entorno apagado y recién terminada la tarjeta no hay acción sobre su entorno: %+v", res.Acciones)
	}
	if s, _ := m.ents.EstadoBase(context.Background(), "per", "PER-001"); s.Estado != domain.EntornoVacio {
		t.Fatalf("la base de una tarjeta hecha con el entorno apagado debía apagarse: %+v", s)
	}
	if slices.Contains(m.puertos.Todos(), puerto) {
		t.Fatal("apagar la base no soltó su puerto")
	}
	cerrado := false
	for i := 0; i < 30 && !cerrado; i++ {
		if cerrado = !puertoAbierto(puerto); !cerrado {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if !cerrado {
		t.Fatal("el proceso de la base seguía escuchando")
	}
	if en := m.get(rutaEntorno); en.Estado != domain.EntornoApagado {
		t.Fatalf("el barrido no toca el entorno apagado de la tarjeta: %+v", en)
	}
}

// El barrido no repite el trabajo con una base ya apagada: tras la primera
// pasada, las siguientes no vuelven a bajar su compose. Con o sin reinicio del
// daemon entre medias (sin él, la base ni siquiera está en memoria).
func TestBarridoNoRepiteElTrabajoConLaBaseApagada(t *testing.T) {
	for _, caso := range []struct {
		nombre    string
		reiniciar bool
	}{{"con el daemon que la levantó", false}, {"tras reiniciar el daemon", true}} {
		t.Run(caso.nombre, func(t *testing.T) {
			m := montarMundo(t)
			dk := falso.NuevoDocker()
			m.dk = dk
			m.ents.Cerrar()
			m.ents = m.nuevosEntornos()
			m.tr.Entornos = m.ents
			m.srv.Close()
			m.srv = httptest.NewServer(m.mux())
			const yaml = "services:\n  web:\n    image: nginx\n    ports:\n      - \"8080:80\"\n"
			m.repoApi(map[string]string{"compose.yaml": yaml})
			if err := os.WriteFile(filepath.Join(m.wt, "compose.yaml"), []byte(yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelCompose, Compose: manifiesto.Lista{"compose.yaml"}})
			base := nivel.NombreProyecto("personal", "per-001-base")

			if c, b := m.postJSON(rutaEntorno+"/base/up", `{"esperar":true}`); c != 200 || b["estado"] != "listo" {
				t.Fatalf("base/up: %d %v", c, b)
			}
			if caso.reiniciar {
				m.reiniciar()
				m.ents.Git = gitadapter.Cliente{}
			}
			lim := m.conLimpieza(nil)
			m.mover("hecho")

			lim.Barrer(context.Background())
			primera := bajasDe(dk, base, false)
			if primera == 0 {
				t.Fatal("el primer barrido debía bajar el compose de la base")
			}
			if got := dk.Proyectos(); len(got) != 0 {
				t.Fatalf("quedan proyectos levantados: %v", got)
			}
			lim.Barrer(context.Background())
			lim.Barrer(context.Background())
			if n := bajasDe(dk, base, false); n != primera {
				t.Fatalf("los barridos siguientes repitieron el trabajo con la base apagada: %d bajadas tras el primero, %d después", primera, n)
			}
			if n := bajasDe(dk, base, true); n != 0 {
				t.Fatalf("apagar la base no borra sus volúmenes (%d bajadas con -v)", n)
			}
		})
	}
}

// Sin el binario git en el host, levantar la base dice «503 este daemon no
// puede» y no un 400 o un 500 que parezcan culpa de la petición.
func TestBaseSinGitEs503(t *testing.T) {
	m := montarMundo(t)
	m.repoApi(map[string]string{"items.json": `{"total":1}`})
	m.conAppReal()
	m.conProxy()
	t.Setenv("PATH", t.TempDir()) // ningún git en el PATH

	c, b := m.postJSON(rutaEntorno+"/base/up", `{"esperar":true}`)
	if c != 503 || !strings.Contains(fmt.Sprint(b["error"]), "git") {
		t.Fatalf("base/up sin git: %d %v", c, b)
	}
	if c, r := m.comparar(rutaEntorno+"/comparar", `{"ruta":"/items"}`); c == 200 || c == 500 {
		t.Fatalf("comparar sin git: %d %v", c, r)
	}
}

// Destruir la base quita el registro de su worktree en el repo aunque el repo ya
// no sea de la tarjeta, y solo el suyo: el de un worktree ajeno se queda.
func TestDestruirLaBaseQuitaSuWorktreeDeUnRepoQuitado(t *testing.T) {
	m := montarMundo(t)
	repo := m.repoApi(map[string]string{"items.json": `{"total":1}`})
	m.conAppReal()
	m.conProxy()
	ajeno := filepath.Join(t.TempDir(), "ajeno")
	gitEn(t, repo, "worktree", "add", "--detach", ajeno, "main")

	if c, b := m.postJSON(rutaEntorno+"/base/up", `{"esperar":true}`); c != 200 {
		t.Fatalf("base/up: %d %v", c, b)
	}
	arbol := filepath.Join(m.dirEstado(), "base", "arbol", "api")
	if lista := gitEn(t, repo, "worktree", "list", "--porcelain"); !strings.Contains(lista, filepath.Base(arbol)) || !strings.Contains(lista, "base") {
		t.Fatalf("la base debía estar registrada: %s", lista)
	}
	// La tarjeta ya no tiene el repo.
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if err := m.tr.Svc.Campo(context.Background(), "per", "PER-001", yo, "repos", []domain.RepoTrabajo{}); err != nil {
		t.Fatal(err)
	}
	if c, o := m.postJSON(rutaEntorno+"/base/destroy", ""); c != 200 {
		t.Fatalf("base/destroy: %d %v", c, o)
	}
	lista := gitEn(t, repo, "worktree", "list", "--porcelain")
	if strings.Contains(lista, arbol) || strings.Contains(lista, "/base/arbol/") {
		t.Fatalf("el repo seguía registrando el worktree de la base: %s", lista)
	}
	if !strings.Contains(lista, ajeno) {
		t.Fatalf("el worktree ajeno debía seguir registrado: %s", lista)
	}
}

// Con una tarjeta de dos repos, comparar con el repo de otro entorno que el que
// corre no mezcla dos apps: es un 409. Sin indicar repo se compara contra el main
// del repo que corre.
func TestCompararDeOtroRepoQueElQueCorre(t *testing.T) {
	m := montarMundo(t)
	m.repoApi(map[string]string{"items.json": `{"de":"api-main"}`})
	m.repoGit("web", map[string]string{"items.json": `{"de":"web-main"}`})
	m.conAppReal()
	m.conProxy()
	// Web lleva el mismo manifiesto que api: la app es la misma, lo que cambia es su items.json.
	mf, err := m.man.EfectivoEn("personal", "api", m.wt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.man.Guardar("personal", "web", mf); err != nil {
		t.Fatal(err)
	}
	wtWeb := t.TempDir()
	if err := os.WriteFile(filepath.Join(m.wt, "items.json"), []byte(`{"de":"api-rama"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtWeb, "items.json"), []byte(`{"de":"web-rama"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if err := m.tr.Svc.Campo(context.Background(), "per", "PER-001", yo, "repos", []domain.RepoTrabajo{
		{Repo: "api", Rama: "x", Worktree: "mi-host:" + m.wt},
		{Repo: "web", Rama: "x", Worktree: "mi-host:" + wtWeb},
	}); err != nil {
		t.Fatal(err)
	}
	if c, _, cuerpo := m.post(rutaEntorno+"/up", `{"repo":"api","esperar":true}`); c != 200 {
		t.Fatalf("up de api: %d %s", c, cuerpo)
	}

	// Pedir otro repo que el que corre: 409, y no levanta la base de ese otro repo.
	c, r := m.comparar(rutaEntorno+"/comparar", `{"ruta":"/items","repo":"web"}`)
	if c != http.StatusConflict || !strings.Contains(fmt.Sprint(r["error"]), `"web"`) || !strings.Contains(fmt.Sprint(r["error"]), `"api"`) {
		t.Fatalf("comparar con otro repo: %d %v", c, r)
	}
	var b app.BaseEntorno
	if c := pedir(t, m.srv, rutaEntorno+"/base", &b); c != 200 || b.Estado != domain.EntornoVacio {
		t.Fatalf("el 409 no debía levantar ninguna base: %d %+v", c, b)
	}

	// Sin repo, o con el que corre: contra el main de api, nunca el de web.
	for _, cuerpo := range []string{`{"ruta":"/items"}`, `{"ruta":"/items","repo":"api"}`} {
		c, r = m.comparar(rutaEntorno+"/comparar", cuerpo)
		if c != 200 {
			t.Fatalf("comparar %s: %d %v", cuerpo, c, r)
		}
		difs, _ := r["diferencias"].([]any)
		if len(difs) != 1 {
			t.Fatalf("comparar %s: diferencias %v", cuerpo, difs)
		}
		d := difs[0].(map[string]any)
		if !strings.Contains(fmt.Sprint(d["base"]), "api-main") || !strings.Contains(fmt.Sprint(d["rama"]), "api-rama") {
			t.Fatalf("comparar %s mezcló repos: %v", cuerpo, d)
		}
		if base := r["base"].(map[string]any); base["repo"] != "api" {
			t.Fatalf("la base debía ser la de api: %v", base)
		}
	}
}
