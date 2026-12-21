package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
)

// daemonHilos responde las rutas de hilos y guarda lo que recibe.
type daemonHilos struct {
	metodo, ruta string
	cuerpo       map[string]any
	consulta     map[string][]string
}

func montarDaemonHilos(t *testing.T) (*daemonHilos, string) {
	t.Helper()
	d := &daemonHilos{}
	hilo := domain.Hilo{ID: "checkout-3fa9", Workspace: "personal", Nombre: "Checkout del cliente", Repos: []string{"catalogo", "api"},
		Estado: domain.HiloAbierto, Creado: time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)}
	guardar := func(r *http.Request) {
		d.metodo, d.ruta, d.consulta, d.cuerpo = r.Method, r.URL.Path, r.URL.Query(), nil
		_ = json.NewDecoder(r.Body).Decode(&d.cuerpo)
	}
	responder := func(w http.ResponseWriter, codigo int, v any) {
		w.WriteHeader(codigo)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/workspaces/{ws}/hilos", func(w http.ResponseWriter, r *http.Request) {
		guardar(r)
		responder(w, http.StatusCreated, hilo)
	})
	mux.HandleFunc("GET /api/workspaces/{ws}/hilos", func(w http.ResponseWriter, r *http.Request) {
		guardar(r)
		responder(w, 200, []app.HiloVista{{Hilo: hilo, Sesiones: 3, Tarjeta: "LS-7"}, {Hilo: domain.Hilo{ID: "notas-aaaa", Nombre: "Notas", Estado: domain.HiloCerrado, Creado: hilo.Creado}}})
	})
	mux.HandleFunc("POST /api/workspaces/{ws}/hilos/{id}/cerrar", func(w http.ResponseWriter, r *http.Request) {
		guardar(r)
		responder(w, 200, hilo)
	})
	mux.HandleFunc("POST /api/workspaces/{ws}/hilos/{id}/tarjeta", func(w http.ResponseWriter, r *http.Request) {
		guardar(r)
		responder(w, 201, app.ResultadoConversion{Tarjeta: domain.Tarjeta{ID: "LS-7", Titulo: "Checkout del cliente"}, Sesiones: 2, Observaciones: 5, Avisos: []string{"algo no se copió"}})
	})
	mux.HandleFunc("PUT /api/workspaces/{ws}/sesiones/{id}/hilo", func(w http.ResponseWriter, r *http.Request) {
		guardar(r)
		out := map[string]any{"sesion": domain.Sesion{ID: r.PathValue("id")}}
		if d.cuerpo["hilo"] != "" {
			out["hilo"] = hilo
		}
		responder(w, 200, out)
	})
	mux.HandleFunc("GET /api/workspaces/{ws}/hilos/sugerencia", func(w http.ResponseWriter, r *http.Request) {
		guardar(r)
		responder(w, 200, app.SugerenciaHilo{Guardada: &hilo, Candidatas: []domain.CandidatoHilo{{Hilo: hilo, EnNombre: 1, EnContenido: 1}}})
	})
	mux.HandleFunc("POST /api/workspaces/{ws}/sesiones/{id}/tarjeta", func(w http.ResponseWriter, r *http.Request) {
		guardar(r)
		responder(w, 201, app.ResultadoConversion{Tarjeta: domain.Tarjeta{ID: "LS-8", Titulo: "Suelta"}, Sesiones: 1})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	home := t.TempDir()
	cfg := "host: h\nlisten: " + strings.TrimPrefix(srv.URL, "http://") + "\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return d, home
}

func TestHiloNew(t *testing.T) {
	d, home := montarDaemonHilos(t)
	out, err := correr(t, home, "thread", "new", "personal", "Checkout del cliente", "--repo", "catalogo", "--repo", "api")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if d.metodo != "POST" || d.ruta != "/api/workspaces/personal/hilos" || d.cuerpo["nombre"] != "Checkout del cliente" {
		t.Errorf("petición: %s %s %v", d.metodo, d.ruta, d.cuerpo)
	}
	if repos, _ := d.cuerpo["repos"].([]any); len(repos) != 2 || repos[0] != "catalogo" || repos[1] != "api" {
		t.Errorf("repos: %v", d.cuerpo["repos"])
	}
	for _, quiero := range []string{"Hilo checkout-3fa9 creado", "amnesia session new personal --thread checkout-3fa9"} {
		if !strings.Contains(out, quiero) {
			t.Errorf("la salida no dice %q:\n%s", quiero, out)
		}
	}
	if _, err := correr(t, home, "thread", "new", "personal"); err == nil {
		t.Error("falta el nombre")
	}
}

func TestHiloLs(t *testing.T) {
	d, home := montarDaemonHilos(t)
	out, err := correr(t, home, "thread", "ls", "personal", "--open", "--repo", "catalogo")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if d.metodo != "GET" || d.ruta != "/api/workspaces/personal/hilos" || d.consulta["estado"][0] != "abierto" || d.consulta["repo"][0] != "catalogo" {
		t.Errorf("petición: %s %s %v", d.metodo, d.ruta, d.consulta)
	}
	for _, quiero := range []string{"checkout-3fa9", "Checkout del cliente", "catalogo,api", "LS-7", "notas-aaaa", "confirmado", "2026-10-12"} {
		if !strings.Contains(out, quiero) {
			t.Errorf("la lista no dice %q:\n%s", quiero, out)
		}
	}
	if _, err := correr(t, home, "thread", "ls", "personal", "--closed"); err != nil || d.consulta["estado"][0] != "cerrado" {
		t.Errorf("--cerrados: %v %v", err, d.consulta)
	}
	if _, err := correr(t, home, "thread", "ls", "personal", "--open", "--closed"); err == nil {
		t.Error("--abiertos y --cerrados juntos")
	}
	if _, err := correr(t, home, "thread", "ls", "personal", "--archived"); err != nil || d.consulta["estado"][0] != "archivado" {
		t.Errorf("--archivados: %v %v", err, d.consulta)
	}
	if _, err := correr(t, home, "thread", "ls", "personal", "--open", "--archived"); err == nil {
		t.Error("--abiertos y --archivados juntos")
	}
}

func TestImprimirHilosMarcaLosArchivados(t *testing.T) {
	t0 := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	var b strings.Builder
	imprimirHilos(&b, []app.HiloVista{{Hilo: domain.Hilo{ID: "viejo-1", Nombre: "Viejo", Estado: domain.HiloAbierto, Creado: t0, Archivado: t0.Add(time.Hour)}}})
	if !strings.Contains(b.String(), "archivado") {
		t.Errorf("un hilo archivado se marca:\n%s", b.String())
	}
}

func TestHiloCloseToCardSetYSuggest(t *testing.T) {
	d, home := montarDaemonHilos(t)

	out, err := correr(t, home, "thread", "close", "personal", "checkout")
	if err != nil || d.metodo != "POST" || d.ruta != "/api/workspaces/personal/hilos/checkout/cerrar" || !strings.Contains(out, "cerrado") {
		t.Fatalf("close: %v %s %s\n%s", err, d.metodo, d.ruta, out)
	}

	out, err = correr(t, home, "thread", "to-card", "personal", "checkout-3fa9", "--title", "Mi tarjeta")
	if err != nil || d.ruta != "/api/workspaces/personal/hilos/checkout-3fa9/tarjeta" || d.cuerpo["titulo"] != "Mi tarjeta" {
		t.Fatalf("to-card: %v %s %v\n%s", err, d.ruta, d.cuerpo, out)
	}
	for _, quiero := range []string{"Tarjeta LS-7 creada", "2 sesión(es) y 5 observación(es)", "Aviso: algo no se copió"} {
		if !strings.Contains(out, quiero) {
			t.Errorf("to-card no dice %q:\n%s", quiero, out)
		}
	}

	out, err = correr(t, home, "thread", "set", "personal", "s1", "checkout")
	if err != nil || d.metodo != "PUT" || d.ruta != "/api/workspaces/personal/sesiones/s1/hilo" || d.cuerpo["hilo"] != "checkout" || !strings.Contains(out, "está en el hilo checkout-3fa9") {
		t.Fatalf("set: %v %s %s %v\n%s", err, d.metodo, d.ruta, d.cuerpo, out)
	}
	out, err = correr(t, home, "thread", "set", "personal", "s1", "ninguno")
	if err != nil || d.cuerpo["hilo"] != "" || !strings.Contains(out, "ya no está en ningún hilo") {
		t.Fatalf("set ninguno: %v %v\n%s", err, d.cuerpo, out)
	}
	// Como en el MCP, «ninguno» no distingue mayúsculas ni espacios alrededor.
	for _, ref := range []string{"Ninguno", " NINGUNO "} {
		out, err = correr(t, home, "thread", "set", "personal", "s1", ref)
		if err != nil || d.cuerpo["hilo"] != "" || !strings.Contains(out, "ya no está en ningún hilo") {
			t.Fatalf("set %q: %v %v\n%s", ref, err, d.cuerpo, out)
		}
	}

	out, err = correr(t, home, "thread", "suggest", "personal", "s1")
	if err != nil || d.ruta != "/api/workspaces/personal/hilos/sugerencia" || d.consulta["sesion"][0] != "s1" {
		t.Fatalf("suggest: %v %s %v\n%s", err, d.ruta, d.consulta, out)
	}
	for _, quiero := range []string{"El cierre sugirió el hilo checkout-3fa9", "Se parece: checkout-3fa9", "puntaje 3", "amnesia thread set personal s1"} {
		if !strings.Contains(out, quiero) {
			t.Errorf("suggest no dice %q:\n%s", quiero, out)
		}
	}
}

func TestSessionToCard(t *testing.T) {
	d, home := montarDaemonHilos(t)
	out, err := correr(t, home, "session", "to-card", "personal", "s1", "--title", "Suelta")
	if err != nil || d.ruta != "/api/workspaces/personal/sesiones/s1/tarjeta" || d.cuerpo["titulo"] != "Suelta" || !strings.Contains(out, "Tarjeta LS-8 creada") {
		t.Fatalf("to-card: %v %s %v\n%s", err, d.ruta, d.cuerpo, out)
	}
}

func TestHiloErrorDelDaemonLlegaAlUsuario(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/workspaces/{ws}/hilos", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"ya hay un hilo abierto con ese nombre: «Checkout» (checkout-3fa9)"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("host: h\nlisten: "+strings.TrimPrefix(srv.URL, "http://")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := correr(t, home, "thread", "new", "personal", "Checkout")
	if err == nil || !strings.Contains(err.Error(), "ya hay un hilo abierto") {
		t.Fatalf("el error del daemon debe llegar: %v", err)
	}
}

// TestHiloArchivarImportados arma una memoria temporal con hilos creados solos
// por el escáner (sesión externa terminada, uno abierto y uno terminado) y otros
// que no se tocan, y corre el subcomando con --seco y de verdad.
func TestHiloArchivarImportados(t *testing.T) {
	home := t.TempDir()
	ctx := context.Background()
	alm := &memstore.Almacenes{Dir: config.Rutas(home).Workspaces}
	svc := &memoria.Servicio{Almacenes: alm}
	mem, err := alm.De("personal")
	if err != nil {
		t.Fatal(err)
	}
	ahora := time.Now()
	alta := func(id string, mutar func(*domain.Sesion)) string {
		t.Helper()
		se := domain.Sesion{ID: id, Workspace: "personal", Dir: "/w/" + id, Herramienta: domain.HerramientaClaude,
			Origen: domain.OrigenExterna, Inicio: ahora.Add(-2 * time.Hour), Fin: ahora.Add(-time.Hour), Resultado: "terminada"}
		if mutar != nil {
			mutar(&se)
		}
		if err := mem.GuardarSesion(ctx, se); err != nil {
			t.Fatal(err)
		}
		a, err := svc.AsegurarHilo(ctx, "personal", id)
		if err != nil || a.Hilo.ID == "" {
			t.Fatalf("hilo de %s: %+v %v", id, a, err)
		}
		return a.Hilo.ID
	}
	importado := alta("ext-1", nil)
	terminado := alta("ext-2", nil)
	if _, err := mem.FijarEstadoHilo(ctx, terminado, domain.HiloTerminado, ahora); err != nil {
		t.Fatal(err)
	}
	deAmnesia := alta("am-1", func(s *domain.Sesion) { s.Origen = domain.OrigenAmnesia })
	retomado := alta("ext-3", func(s *domain.Sesion) { s.Terminal = "sesion-ext-3" })
	// Un hilo creado a mano con una sesión externa: no lo creó el escáner.
	manual, err := domain.NuevoHilo("personal", "a mano", nil, ahora)
	if err != nil {
		t.Fatal(err)
	}
	if err := mem.GuardarHilo(ctx, manual); err != nil {
		t.Fatal(err)
	}
	if err := mem.GuardarSesion(ctx, domain.Sesion{ID: "ext-4", Workspace: "personal", Herramienta: domain.HerramientaClaude,
		Origen: domain.OrigenExterna, Hilo: manual.ID, Inicio: ahora.Add(-2 * time.Hour), Fin: ahora.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	_ = alm.Cerrar()

	estado := func(id string) domain.Hilo {
		t.Helper()
		a := &memstore.Almacenes{Dir: config.Rutas(home).Workspaces}
		defer a.Cerrar()
		m, err := a.De("personal")
		if err != nil {
			t.Fatal(err)
		}
		h, err := m.Hilo(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}

	out, err := correr(t, home, "thread", "archive-imported", "--dry-run")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "Se archivarían") || !strings.Contains(out, importado) || !strings.Contains(out, terminado) {
		t.Fatalf("--seco no lista los importados:\n%s", out)
	}
	for _, otro := range []string{deAmnesia, retomado, manual.ID} {
		if strings.Contains(out, otro) {
			t.Errorf("--seco lista %s, que no es del escáner:\n%s", otro, out)
		}
	}
	if h := estado(importado); h.EstaArchivado() {
		t.Fatal("--seco no debe escribir")
	}
	if h := estado(terminado); !h.Terminado() {
		t.Fatal("--seco no debe cambiar el estado")
	}

	out, err = correr(t, home, "thread", "archive-imported", "--workspace", "personal")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "Archivados en personal: 2") {
		t.Fatalf("salida:\n%s", out)
	}
	for _, id := range []string{importado, terminado} {
		if h := estado(id); h.EstadoVisible() != domain.HiloArchivadoVisible {
			t.Errorf("%s debía quedar archivado: %+v", id, h)
		}
	}
	for _, id := range []string{deAmnesia, retomado, manual.ID} {
		if h := estado(id); h.EstaArchivado() {
			t.Errorf("%s no debía archivarse", id)
		}
	}

	// Una segunda pasada no encuentra nada; un workspace sin memoria es un error.
	if out, err = correr(t, home, "thread", "archive-imported"); err != nil || !strings.Contains(out, "No hay hilos importados") {
		t.Fatalf("segunda pasada: %v\n%s", err, out)
	}
	if _, err = correr(t, home, "thread", "archive-imported", "--workspace", "otro"); err == nil {
		t.Fatal("un workspace sin memoria debía dar error")
	}
}

// TestHiloBorrarImportados arma una memoria temporal con un hilo del escáner con
// de todo colgando (turnos, observaciones propias y una compartida con tarjeta,
// avisos, bloques, recuperaciones, enviadas, marcas en meta y copia del
// transcript), otro ya archivado, y tres que no se tocan (sesión de amnesia,
// externa retomada y hilo manual). --seco no escribe; la pasada real borra lo
// importado sin dejar huérfanos y la segunda no encuentra nada.
func TestHiloBorrarImportados(t *testing.T) {
	home := t.TempDir()
	ctx := context.Background()
	rutas := config.Rutas(home)
	alm := &memstore.Almacenes{Dir: rutas.Workspaces}
	svc := &memoria.Servicio{Almacenes: alm}
	mem, err := alm.De("personal")
	if err != nil {
		t.Fatal(err)
	}
	dirT, err := alm.DirTranscripts("personal")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirT, 0o700); err != nil {
		t.Fatal(err)
	}
	ahora := time.Now()
	alta := func(id string, mutar func(*domain.Sesion)) string {
		t.Helper()
		se := domain.Sesion{ID: id, Workspace: "personal", Dir: "/w/" + id, Herramienta: domain.HerramientaClaude,
			Origen: domain.OrigenExterna, Inicio: ahora.Add(-2 * time.Hour), Fin: ahora.Add(-time.Hour), Resultado: "terminada"}
		if mutar != nil {
			mutar(&se)
		}
		if err := mem.GuardarSesion(ctx, se); err != nil {
			t.Fatal(err)
		}
		a, err := svc.AsegurarHilo(ctx, "personal", id)
		if err != nil || a.Hilo.ID == "" {
			t.Fatalf("hilo de %s: %+v %v", id, a, err)
		}
		return a.Hilo.ID
	}
	copia := filepath.Join(dirT, "ext-1.jsonl.gz")
	fuera := filepath.Join(home, "fuera-ext-2.jsonl")
	for _, f := range []string{copia, fuera} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	importado := alta("ext-1", func(s *domain.Sesion) { s.Transcript = copia })
	archivado := alta("ext-2", func(s *domain.Sesion) { s.Transcript = fuera })
	if _, err := mem.ArchivarHilo(ctx, archivado, ahora); err != nil {
		t.Fatal(err)
	}
	deAmnesia := alta("am-1", func(s *domain.Sesion) { s.Origen = domain.OrigenAmnesia })
	retomado := alta("ext-3", func(s *domain.Sesion) { s.Terminal = "sesion-ext-3" })
	manual, err := domain.NuevoHilo("personal", "a mano", nil, ahora)
	if err != nil {
		t.Fatal(err)
	}
	if err := mem.GuardarHilo(ctx, manual); err != nil {
		t.Fatal(err)
	}
	if err := mem.GuardarSesion(ctx, domain.Sesion{ID: "ext-4", Workspace: "personal", Herramienta: domain.HerramientaClaude,
		Origen: domain.OrigenExterna, Hilo: manual.ID, Inicio: ahora.Add(-2 * time.Hour), Fin: ahora.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	_ = alm.Cerrar()

	db, err := sql.Open("sqlite", filepath.Join(rutas.Workspaces, "personal", memstore.ArchivoMemoria))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ejecutar := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// Marcas en meta que se borran: las 6 de abajo y, por hilo, hilo_auto,
	// hilo_auto_sesion e hilo_nombre_provisional (las pone AsegurarHilo).
	// Turnos de todas las sesiones; la palabra «zanahoria» solo en los importados.
	for _, s := range []string{"ext-1", "ext-2", "am-1", "ext-3", "ext-4"} {
		for n := 1; n <= 2; n++ {
			p := "turno de " + s
			if s == "ext-1" || s == "ext-2" {
				p += " zanahoria"
			}
			ejecutar(`INSERT INTO turnos (sesion, n, ts, prompt) VALUES (?, ?, 1, ?)`, s, n, p)
		}
	}
	obs := func(id, sesion, hilo, tarjeta, reemplaza string) {
		ejecutar(`INSERT INTO observaciones (id, workspace, ts, autor, tipo, sesion, hilo, tarjeta, titulo, reemplaza)
			VALUES (?, 'personal', 1, 'claude', 'nota', ?, ?, ?, ?, ?)`, id, sesion, hilo, tarjeta, "obs "+id+" zanahoria", reemplaza)
	}
	obs("o-1", "ext-1", importado, "", "")     // de la sesión importada: se borra
	obs("o-2", "", importado, "", "")          // del hilo sin sesión: se borra
	obs("o-3", "ext-1", importado, "LS-1", "") // con tarjeta: se conserva desligada
	obs("o-4", "ext-2", archivado, "", "")     // del archivado: se borra
	obs("o-5", "ext-1", "", "", "")            // de la sesión, sin hilo: se borra
	obs("o-6", "am-1", deAmnesia, "", "")      // de otro hilo: intacta
	obs("o-7", "ext-1", "", "", "o-6")         // reemplaza a una que queda: se conserva
	ejecutar(`INSERT INTO recuperaciones (observacion, sesion, ts) VALUES ('o-1', 'am-1', 1), ('o-6', 'ext-1', 1), ('o-6', 'am-1', 1)`)
	ejecutar(`INSERT INTO enviadas (sesion, observacion) VALUES ('am-1', 'o-1'), ('ext-1', 'o-6'), ('am-1', 'o-6')`)
	for _, s := range []string{"ext-1", "am-1"} {
		ejecutar(`INSERT INTO avisos (id, sesion, tipo, clave, prioridad, resumen, fecha) VALUES (?, ?, 't', 'k', 'p', 'r', 1)`, "av-"+s, s)
		ejecutar(`INSERT INTO bloques_contexto (id, sesion, bloque, fecha) VALUES (?, ?, 'memoria', 1)`, "bl-"+s, s)
		ejecutar(`INSERT INTO meta (clave, valor) VALUES (?, '1')`, "head_inicio:"+s)
	}
	ejecutar(`INSERT INTO meta (clave, valor) VALUES ('escaner_huella:ext-1', 'x'), ('reflejada:o-1', '1'),
		('commit:abc', 'o-1'), ('commit:def', 'o-6'), ('hilo_sugerido:am-1', ?), ('hilo_tarjeta:'||?, 'p/LS-1')`, importado, importado)

	tablas := []string{"sesiones", "turnos", "observaciones", "hilos", "recuperaciones", "enviadas", "avisos", "bloques_contexto", "meta"}
	contar := func() map[string]int {
		t.Helper()
		out := map[string]int{}
		for _, tb := range tablas {
			var n int
			if err := db.QueryRow(`SELECT count(*) FROM ` + tb).Scan(&n); err != nil {
				t.Fatal(err)
			}
			out[tb] = n
		}
		return out
	}
	antes := contar()

	out, err := correr(t, home, "thread", "delete-imported", "--dry-run")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "Se borrarían") || !strings.Contains(out, importado) || !strings.Contains(out, archivado) || !strings.Contains(out, copia) {
		t.Fatalf("--seco no lista lo importado:\n%s", out)
	}
	for _, otro := range []string{deAmnesia, retomado, manual.ID, fuera} {
		if strings.Contains(out, otro) {
			t.Errorf("--seco lista %s, que no se borra:\n%s", otro, out)
		}
	}
	if despues := contar(); !reflect.DeepEqual(antes, despues) {
		t.Fatalf("--seco escribió: %v → %v", antes, despues)
	}
	if _, err := os.Stat(copia); err != nil {
		t.Fatal("--seco borró la copia del transcript")
	}

	out, err = correr(t, home, "thread", "delete-imported", "--workspace", "personal")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := "Total: 2 hilo(s), 2 sesión(es), 4 turno(s), 4 observación(es) (2 desligada(s) que se conservan), " +
		"2 recuperación(es), 2 enviada(s), 1 aviso(s), 1 bloque(s) de contexto, 12 marca(s) en meta, 1 archivo(s)."
	if !strings.Contains(out, "Borrados en personal: 2 hilo(s)") || !strings.Contains(out, want) {
		t.Fatalf("salida:\n%s\nquería: %s", out, want)
	}

	uno := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := db.QueryRow(q, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	// Nada de lo importado queda; nada queda huérfano.
	for _, id := range []string{importado, archivado} {
		if uno(`SELECT count(*) FROM hilos WHERE id = ?`, id) != 0 {
			t.Errorf("el hilo %s sigue", id)
		}
	}
	huerfanas := map[string]string{
		"turnos":           `SELECT count(*) FROM turnos WHERE sesion NOT IN (SELECT id FROM sesiones)`,
		"avisos":           `SELECT count(*) FROM avisos WHERE sesion NOT IN (SELECT id FROM sesiones)`,
		"bloques_contexto": `SELECT count(*) FROM bloques_contexto WHERE sesion NOT IN (SELECT id FROM sesiones)`,
		"recuperaciones":   `SELECT count(*) FROM recuperaciones WHERE sesion NOT IN (SELECT id FROM sesiones) OR observacion NOT IN (SELECT id FROM observaciones)`,
		"enviadas":         `SELECT count(*) FROM enviadas WHERE sesion NOT IN (SELECT id FROM sesiones) OR observacion NOT IN (SELECT id FROM observaciones)`,
		"observaciones": `SELECT count(*) FROM observaciones WHERE (sesion <> '' AND sesion NOT IN (SELECT id FROM sesiones))
			OR (hilo <> '' AND hilo NOT IN (SELECT id FROM hilos)) OR (reemplaza <> '' AND reemplaza NOT IN (SELECT id FROM observaciones))`,
		"sesiones": `SELECT count(*) FROM sesiones WHERE hilo <> '' AND hilo NOT IN (SELECT id FROM hilos)`,
		"meta": `SELECT count(*) FROM meta WHERE clave IN ('escaner_huella:ext-1', 'head_inicio:ext-1', 'reflejada:o-1', 'commit:abc', 'hilo_sugerido:am-1')
			OR clave LIKE 'hilo_%:' || ? OR clave LIKE 'hilo_%:' || ? OR valor IN (?, ?, 'o-1', 'o-2', 'o-4', 'o-5')`,
	}
	for tb, q := range huerfanas {
		args := []any{}
		if tb == "meta" {
			args = []any{importado, archivado, importado, archivado}
		}
		if n := uno(q, args...); n != 0 {
			t.Errorf("%s: %d fila(s) huérfana(s)", tb, n)
		}
	}
	for _, fts := range []string{"turnos_fts", "observaciones_fts"} {
		ejecutar(`INSERT INTO ` + fts + ` (` + fts + `) VALUES ('integrity-check')`)
	}
	if n := uno(`SELECT count(*) FROM turnos_fts WHERE turnos_fts MATCH 'zanahoria'`); n != 0 {
		t.Errorf("el FTS de turnos aún encuentra %d turno(s) borrados", n)
	}
	// Lo compartido se conserva desligado; lo demás, intacto.
	if n := uno(`SELECT count(*) FROM observaciones WHERE id IN ('o-3', 'o-7') AND sesion = '' AND hilo = ''`); n != 2 {
		t.Errorf("o-3 y o-7 debían quedar desligadas: %d", n)
	}
	if n := uno(`SELECT count(*) FROM observaciones WHERE id = 'o-6' AND sesion = 'am-1'`); n != 1 {
		t.Error("o-6 debía quedar intacta")
	}
	for _, s := range []string{"am-1", "ext-3", "ext-4"} {
		if n := uno(`SELECT count(*) FROM turnos WHERE sesion = ?`, s); n != 2 {
			t.Errorf("la sesión %s perdió turnos: %d", s, n)
		}
	}
	for _, id := range []string{deAmnesia, retomado, manual.ID} {
		if n := uno(`SELECT count(*) FROM hilos WHERE id = ?`, id); n != 1 {
			t.Errorf("el hilo %s no debía borrarse", id)
		}
	}
	if n := uno(`SELECT count(*) FROM meta WHERE clave IN ('head_inicio:am-1', 'commit:def')`); n != 2 {
		t.Error("las marcas de lo que queda no debían tocarse")
	}
	if _, err := os.Stat(copia); !os.IsNotExist(err) {
		t.Errorf("la copia del transcript debía borrarse: %v", err)
	}
	if _, err := os.Stat(fuera); err != nil {
		t.Errorf("un archivo fuera de la carpeta de transcripts no se toca: %v", err)
	}

	if out, err = correr(t, home, "thread", "delete-imported"); err != nil || !strings.Contains(out, "No hay hilos importados") {
		t.Fatalf("segunda pasada: %v\n%s", err, out)
	}
}
