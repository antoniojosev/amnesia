package entornoapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/adapters/docker/falso"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/ejecutar"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/nivel"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
	"github.com/antoniojosev/amnesia/internal/entorno/readiness"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/testsys"
	"github.com/antoniojosev/amnesia/internal/transport/terminalesapi"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// recetaPrueba es una receta de verdad: un script que guarda su estado en
// archivos del worktree (que recibe como AMNESIA_WORKTREE).
const recetaPrueba = `#!/bin/sh
D="$AMNESIA_WORKTREE/.estado"
mkdir -p "$D"
case "$1" in
  up)
    echo up >> "$D/verbos"
    touch "$D/arriba"
    echo "up: listo"
    ;;
  down)
    echo down >> "$D/verbos"
    rm -f "$D/arriba"
    echo "down: hecho"
    ;;
  status)
    if [ -f "$D/arriba" ]; then echo "listo"; exit 0; fi
    echo "apagado: no hay nada"
    exit 3
    ;;
  logs)
    echo "log de la receta"
    ;;
  sembrar)
    echo sembrar >> "$D/acciones"
    ;;
  romper)
    exit 5
    ;;
  *)
    echo "verbo desconocido: $1" >&2
    exit 64
    ;;
esac
`

// dockerSin es un Docker que no está.
type dockerSin struct{}

func (dockerSin) Disponible(context.Context) error {
	return &docker.SinDocker{Motivo: "Docker no responde (prueba)"}
}
func (dockerSin) Up(context.Context, docker.Orden, []string) error { return errors.New("sin docker") }
func (dockerSin) Down(context.Context, docker.Orden, bool) error   { return errors.New("sin docker") }
func (dockerSin) PS(context.Context, docker.Orden) ([]docker.ServicioEstado, error) {
	return nil, errors.New("sin docker")
}
func (dockerSin) Exec(context.Context, docker.Orden, string, []string) error {
	return errors.New("sin docker")
}
func (dockerSin) Logs(context.Context, docker.Orden, time.Time, int) (string, error) {
	return "", errors.New("sin docker")
}

// dockerCaido es un Docker falso al que se le puede quitar la voz: Down falla
// mientras caido sea true.
type dockerCaido struct {
	*falso.Docker
	caido atomic.Bool
}

func (d *dockerCaido) Down(ctx context.Context, o docker.Orden, volumenes bool) error {
	if d.caido.Load() {
		return &docker.SinDocker{Motivo: "Docker no responde (prueba)"}
	}
	return d.Docker.Down(ctx, o, volumenes)
}

// mundo es un daemon de prueba: hub en memoria, una tarjeta con worktree, los
// tres niveles de arranque y el servidor HTTP con las rutas del entorno.
type mundo struct {
	t       *testing.T
	srv     *httptest.Server
	hub     *hub.Hub
	tr      *app.Trabajo
	ents    *app.Entornos
	man     *manifiesto.Servicio
	ej      *ejecutar.Ejecutor
	wt      string // el worktree de la tarjeta
	estados string // <Dir> de los entornos
	puertos *puertosentorno.Propio
	manDir  string
	dk      docker.Motor // el Docker de los entornos (por defecto, uno que no está)
}

func requiereShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("las pruebas lanzan procesos con sh")
	}
	for _, p := range []string{"sh", "sleep"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip("falta " + p)
		}
	}
}

func montarMundo(t *testing.T) *mundo {
	t.Helper()
	requiereShell(t)
	ctx := context.Background()
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "per", "PER", "Personal", []string{"olga"}, yo); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CrearTarjeta(ctx, "per", yo, app.NuevaTarjeta{Titulo: "una"}); err != nil {
		t.Fatal(err)
	}

	raiz := t.TempDir()
	for _, repo := range []string{"api", "web"} { // el checkout de cada repo
		if err := os.MkdirAll(filepath.Join(raiz, repo), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	wt := t.TempDir() // el worktree de la tarjeta
	if err := os.WriteFile(filepath.Join(wt, "receta.sh"), []byte(recetaPrueba), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := svc.Campo(ctx, "per", "PER-001", yo, "repos", []domain.RepoTrabajo{{Repo: "api", Rama: "x", Worktree: "mi-host:" + wt}}); err != nil {
		t.Fatal(err)
	}

	m := &mundo{t: t, hub: h, wt: wt, estados: t.TempDir(), manDir: t.TempDir(), dk: dockerSin{}}
	m.tr = &app.Trabajo{Svc: svc, URLDaemon: "http://127.0.0.1:9810"}
	m.tr.UsarWorkspaces([]workspace.Workspace{{
		Nombre: "personal", Host: "mi-host", Raiz: raiz,
		Repos:   workspace.Repos{Gestionados: []string{"api", "web"}},
		Tablero: workspace.Tablero{ID: "per", Prefijo: "PER"},
	}})
	m.puertos = puertosentorno.Nuevo(puertosentorno.Config{})
	m.tr.Puertos = m.puertos
	m.man = &manifiesto.Servicio{Dir: m.manDir, Repo: m.tr.CarpetaRepo}
	m.ej, err = ejecutar.Nuevo(ejecutar.Config{
		Dir: t.TempDir(), Gracia: 300 * time.Millisecond,
		Capacidades: &ejecutar.Capacidades{Motivo: "prueba sin systemd"},
	})
	if err != nil {
		t.Fatal(err)
	}
	m.ents = m.nuevosEntornos()
	m.tr.Entornos = m.ents

	m.srv = httptest.NewServer(m.mux())
	t.Cleanup(func() {
		m.srv.Close()
		// Lo que una prueba deje vivo no sobrevive a la prueba.
		_ = m.ej.PararDueño(context.Background(), puertosentorno.Dueño("personal", "PER-001"))
		m.ents.Cerrar()
	})
	return m
}

func (m *mundo) mux() *http.ServeMux {
	mux := http.NewServeMux()
	Registrar(mux, m.tr)
	RegistrarCiclo(mux, m.ents)
	terminalesapi.Registrar(mux, m.tr) // …/interfaces
	return mux
}

// reiniciar simula un daemon reiniciado: otro gestor sobre el mismo hub, el
// mismo ejecutor y la misma carpeta de estados, sin memoria de lo anterior.
func (m *mundo) reiniciar() {
	m.ents.Cerrar()
	m.ents = m.nuevosEntornos()
	m.tr.Entornos = m.ents
	m.srv.Close()
	m.srv = httptest.NewServer(m.mux())
}

// nuevosEntornos arma un gestor sobre los mismos hub, ejecutor y carpeta de
// estados: sirve también para simular un daemon reiniciado.
func (m *mundo) nuevosEntornos() *app.Entornos {
	return &app.Entornos{
		Trabajo: m.tr, Manifiestos: m.man,
		Proceso: nivel.NuevoProceso(m.ej), Compose: nivel.NuevoCompose(m.dk), Receta: nivel.NuevaReceta(nil),
		Ejecutar: m.ej, Docker: m.dk, Dir: m.estados,
		// El puerto de la app «responde» sin red: las pruebas tratan del ciclo, no de TCP.
		Sondas: &readiness.Sondas{
			Puerto: func(context.Context, int) bool { return true },
			Salud:  func(context.Context, int, string) bool { return true },
		},
	}
}

func (m *mundo) manifiesto(mf manifiesto.Manifiesto) {
	m.t.Helper()
	if _, err := m.man.Guardar("personal", "api", mf); err != nil {
		m.t.Fatal(err)
	}
}

func (m *mundo) receta(acciones map[string]string) {
	m.t.Helper()
	m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelReceta, Receta: "receta.sh", Acciones: acciones})
}

// post envía un POST con JSON y decodifica la respuesta como entorno (o error).
func (m *mundo) post(ruta string, cuerpo string) (int, domain.Entorno, string) {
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
	var en domain.Entorno
	if res.StatusCode == 200 {
		if err := json.Unmarshal(b, &en); err != nil {
			m.t.Fatalf("%s: %v: %s", ruta, err, b)
		}
	}
	return res.StatusCode, en, string(b)
}

func (m *mundo) get(ruta string) domain.Entorno {
	m.t.Helper()
	var en domain.Entorno
	if c := pedir(m.t, m.srv, ruta, &en); c != 200 {
		m.t.Fatalf("GET %s: %d", ruta, c)
	}
	return en
}

// tarjeta es el entorno tal como lo registra la tarjeta en el hub.
func (m *mundo) tarjeta() domain.Entorno {
	m.t.Helper()
	tj, err := m.hub.Tarjeta("per", "PER-001")
	if err != nil {
		m.t.Fatal(err)
	}
	return tj.Entorno
}

// hastaEstado espera a que el entorno que consulta la API tenga ese estado.
func (m *mundo) hastaEstado(ruta, estado string) domain.Entorno {
	m.t.Helper()
	fin := time.Now().Add(15 * time.Second)
	for {
		en := m.get(ruta)
		if en.Estado == estado {
			return en
		}
		if time.Now().After(fin) {
			m.t.Fatalf("el entorno no llegó a %q: %+v", estado, en)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (m *mundo) verbos() []string {
	b, _ := os.ReadFile(filepath.Join(m.wt, ".estado", "verbos"))
	return strings.Fields(string(b))
}

const (
	rutaEntorno = "/api/tarjetas/per/PER-001/entorno"
	rutaTablero = "/api/tableros/per/tarjetas/PER-001/entorno"
)

// El ciclo completo de una receta por la API: up (esperando), estado, acción,
// down y destroy; la tarjeta refleja el estado y el hub recibe cada cambio.
func TestCicloCompletoDeUnaReceta(t *testing.T) {
	m := montarMundo(t)
	m.receta(map[string]string{"Sembrar datos": "sembrar", "Romper": "romper"})

	// Para ver los eventos que llegan al hub.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub, err := m.hub.Suscribir(ctx, "per", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancelar()

	// Antes de arrancar: vacío, sin acciones.
	if en := m.get(rutaEntorno); en.Estado != domain.EntornoVacio || len(en.Acciones) != 0 {
		t.Fatalf("toda tarjeta tiene entorno, aunque vacío: %+v", en)
	}

	// up esperando: llega listo, con la URL del proxy y sus puertos.
	codigo, en, cuerpo := m.post(rutaTablero+"/up", `{"esperar": true}`)
	if codigo != 200 || en.Estado != domain.EntornoListo {
		t.Fatalf("up: %d %s", codigo, cuerpo)
	}
	if en.Slug != "per-001" || en.URL != "http://per-001.localhost:9810" || en.Tipo != "receta" || en.Workspace != "personal" || en.Repo != "api" {
		t.Fatalf("up: %+v", en)
	}
	if en.Manifiesto == nil || en.Manifiesto.Nivel != manifiesto.NivelReceta || en.Manifiesto.Origen != manifiesto.OrigenPropio {
		t.Fatalf("manifiesto: %+v", en.Manifiesto)
	}
	if len(en.PuertosAsignados()) != 1 || en.App == nil || en.App.Puerto != en.PuertosAsignados()[0] {
		t.Fatalf("puertos y app: %+v %+v", en.Puertos, en.App)
	}
	if !slices.Equal(en.Acciones, []string{"Romper", "Sembrar datos"}) || len(en.Lanzados) != 1 || en.Lanzados[0].Tipo != "receta" {
		t.Fatalf("acciones y lanzados: %+v", en)
	}
	// El proxy del daemon ya enruta el nombre del entorno a su puerto.
	if p, ok := m.puertos.Destino("per-001"); !ok || p != en.App.Puerto {
		t.Fatalf("el proxy no enruta per-001: %d %v", p, ok)
	}

	// La tarjeta refleja Entorno.Estado (lo que lee la UI) y la consulta, lo mismo.
	if tj := m.tarjeta(); tj.Estado != domain.EntornoListo || tj.URL != en.URL || tj.Slug != "per-001" {
		t.Fatalf("la tarjeta no refleja el entorno: %+v", tj)
	}
	if got := m.get(rutaEntorno); got.Estado != domain.EntornoListo || !slices.Equal(got.Acciones, en.Acciones) {
		t.Fatalf("GET: %+v", got)
	}

	// up es idempotente: no vuelve a correr la receta.
	if c, en2, cuerpo := m.post(rutaEntorno+"/up", ""); c != 200 || en2.Estado != domain.EntornoListo {
		t.Fatalf("up de nuevo: %d %s", c, cuerpo)
	}
	if v := m.verbos(); !slices.Equal(v, []string{"up"}) {
		t.Fatalf("la receta corrió %v, quiero un solo up", v)
	}

	// Una acción del manifiesto se ejecuta; la que no está, 400; sin nombre, 400.
	if c, _, cuerpo := m.post(rutaEntorno+"/accion", `{"nombre":"Sembrar datos"}`); c != 200 {
		t.Fatalf("acción: %d %s", c, cuerpo)
	}
	if b, _ := os.ReadFile(filepath.Join(m.wt, ".estado", "acciones")); string(b) != "sembrar\n" {
		t.Fatalf("la acción no corrió: %q", b)
	}
	for _, mal := range []string{`{"nombre":"borrar todo"}`, `{"nombre":"sembrar"}`, `{"nombre":""}`, `{"nombre":"x; rm -rf /"}`} {
		if c, _, cuerpo := m.post(rutaEntorno+"/accion", mal); c != 400 {
			t.Fatalf("%s: %d %s, quiero 400", mal, c, cuerpo)
		}
	}
	if c, _, cuerpo := m.post(rutaEntorno+"/accion", `{"nombre":"Romper"}`); c != http.StatusUnprocessableEntity || !strings.Contains(cuerpo, "código 5") {
		t.Fatalf("una acción que falla es 422: %d %s", c, cuerpo)
	}
	if c, _, _ := m.post(rutaEntorno+"/accion", `{"nombre":"Sembrar datos","comando":"rm"}`); c != 400 {
		t.Fatalf("un campo que no existe es 400, fue %d", c)
	}
	if c, _, _ := m.post(rutaEntorno+"/accion", ``); c != 400 {
		t.Fatalf("sin cuerpo es 400, fue %d", c)
	}

	// down: apaga la receta, suelta los puertos y la tarjeta queda apagada.
	puerto := en.App.Puerto
	codigo, en, cuerpo = m.post(rutaEntorno+"/down", "")
	if codigo != 200 || en.Estado != domain.EntornoApagado || len(en.Acciones) != 0 || len(en.Lanzados) != 0 || en.ApagadoEn.IsZero() {
		t.Fatalf("down: %d %s", codigo, cuerpo)
	}
	if v := m.verbos(); !slices.Equal(v, []string{"up", "down"}) {
		t.Fatalf("verbos: %v", v)
	}
	if tj := m.tarjeta(); tj.Estado != domain.EntornoApagado || tj.URL != "" || tj.App != nil || tj.Puertos != nil {
		t.Fatalf("la tarjeta no quedó apagada, sin dirección ni puertos: %+v", tj)
	}
	var is map[string][]map[string]any
	if pedir(t, m.srv, "/api/tableros/per/tarjetas/PER-001/interfaces", &is); len(is["interfaces"]) != 0 {
		t.Fatalf("un entorno apagado no es una página del navegador: %+v", is)
	}
	if _, ok := m.puertos.Destino("per-001"); ok || slices.Contains(m.puertos.Todos(), puerto) {
		t.Fatal("down no soltó los puertos ni la ruta del proxy")
	}
	// down de nuevo no hace nada; una acción sin entorno en marcha es 409.
	if c, en, _ := m.post(rutaEntorno+"/down", ""); c != 200 || en.Estado != domain.EntornoApagado {
		t.Fatalf("down de nuevo: %d %+v", c, en)
	}
	if c, _, _ := m.post(rutaEntorno+"/accion", `{"nombre":"Sembrar datos"}`); c != http.StatusConflict {
		t.Fatalf("una acción con el entorno apagado es 409, fue %d", c)
	}

	// Se vuelve a arrancar y destroy deja la tarjeta vacía y borra lo que amnesia guardó.
	if c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 || en.Estado != domain.EntornoListo {
		t.Fatalf("up tras down: %d %s", c, cuerpo)
	}
	dirEstado := filepath.Join(m.estados, "personal", "per-001")
	if _, err := os.Stat(dirEstado); err != nil {
		t.Fatalf("el entorno no guardó su carpeta de estado: %v", err)
	}
	if c, en, cuerpo := m.post(rutaEntorno+"/destroy", ""); c != 200 || en.Estado != domain.EntornoVacio || en.Lanzados != nil {
		t.Fatalf("destroy: %d %s", c, cuerpo)
	}
	if _, err := os.Stat(dirEstado); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destroy no borró la carpeta de estado: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.wt, "receta.sh")); err != nil {
		t.Fatalf("destroy tocó el worktree: %v", err)
	}
	if tj := m.tarjeta(); tj.Estado != domain.EntornoVacio {
		t.Fatalf("la tarjeta tras destroy: %+v", tj)
	}

	// El hub recibió los cambios en orden: arrancando → listo → apagado → arrancando → listo → vacío.
	var estados []string
	for len(estados) < 6 {
		select {
		case ev := <-sub.Eventos:
			if ev.Tipo != domain.EvEntornoCambiado {
				continue
			}
			var p domain.PayloadEntorno
			if err := ev.Decodificar(&p); err != nil {
				t.Fatal(err)
			}
			if p.Entorno.Observados != nil || p.Entorno.Avisos != nil {
				t.Fatalf("lo efímero no se guarda en el log: %+v", p.Entorno)
			}
			estados = append(estados, p.Entorno.Estado)
		case <-time.After(5 * time.Second):
			t.Fatalf("faltan eventos entorno.cambiado: %v", estados)
		}
	}
	quiero := []string{"arrancando", "listo", "apagado", "arrancando", "listo", "vacio"}
	if !slices.Equal(estados, quiero) {
		t.Fatalf("eventos: %v, quiero %v", estados, quiero)
	}
}

// Una receta que falla en up deja el entorno caído, con el motivo; un nuevo up lo reintenta.
func TestUpFallidoQuedaCaidoYSeReintenta(t *testing.T) {
	m := montarMundo(t)
	m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelReceta, Receta: "receta.sh"})
	// up falla si existe este archivo.
	if err := os.WriteFile(filepath.Join(m.wt, "receta.sh"), []byte(strings.Replace(recetaPrueba, "  up)\n", "  up)\n    if [ -f \"$AMNESIA_WORKTREE/falla\" ]; then echo \"Fatal error: no hay base\"; exit 1; fi\n", 1)), 0o755); err != nil {
		t.Fatal(err)
	}
	falla := filepath.Join(m.wt, "falla")
	if err := os.WriteFile(falla, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`)
	if c != 200 || en.Estado != domain.EntornoCaido || !strings.Contains(en.Motivo, "up") {
		t.Fatalf("up fallido: %d %s", c, cuerpo)
	}
	if tj := m.tarjeta(); tj.Estado != domain.EntornoCaido || tj.Motivo == "" {
		t.Fatalf("la tarjeta no refleja la caída: %+v", tj)
	}

	// Arreglado, un nuevo up lo detiene del todo y lo vuelve a arrancar.
	if err := os.Remove(falla); err != nil {
		t.Fatal(err)
	}
	if c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 || en.Estado != domain.EntornoListo {
		t.Fatalf("up tras arreglar: %d %s", c, cuerpo)
	}
	if c, en, _ := m.post(rutaEntorno+"/down", ""); c != 200 || en.Estado != domain.EntornoApagado {
		t.Fatalf("down: %d %+v", c, en)
	}
}

// Un entorno de nivel proceso corre el comando del manifiesto y down lo mata
// con todo su árbol.
func TestCicloDeUnProceso(t *testing.T) {
	m := montarMundo(t)
	m.manifiesto(manifiesto.Manifiesto{
		Nivel: manifiesto.NivelProceso, Comando: `sh -c 'echo "servidor escuchando"; exec sleep 300'`,
		App: &manifiesto.App{ListoLog: "servidor escuchando"},
	})
	c, en, cuerpo := m.post(rutaTablero+"/up", `{"esperar":true}`)
	if c != 200 || en.Estado != domain.EntornoListo || en.Tipo != "proceso" {
		t.Fatalf("up: %d %s", c, cuerpo)
	}
	if len(en.Lanzados) != 1 || len(en.Lanzados[0].PIDs) != 1 || en.Lanzados[0].Unidad == "" {
		t.Fatalf("lanzado: %+v", en.Lanzados)
	}
	pid := en.Lanzados[0].PIDs[0]
	if !testsys.Vivo(pid) {
		t.Fatalf("el proceso %d no está vivo", pid)
	}
	if en.App == nil || en.URL == "" || len(en.PuertosAsignados()) != 1 {
		t.Fatalf("puerto y url: %+v", en)
	}
	if tj := m.tarjeta(); tj.Estado != domain.EntornoListo {
		t.Fatalf("la tarjeta: %+v", tj)
	}
	// Una acción sobre un entorno que no es receta no existe: 400.
	if c, _, cuerpo := m.post(rutaEntorno+"/accion", `{"nombre":"x"}`); c != 400 {
		t.Fatalf("acción en un proceso: %d %s", c, cuerpo)
	}
	if c, en, cuerpo := m.post(rutaEntorno+"/down", ""); c != 200 || en.Estado != domain.EntornoApagado {
		t.Fatalf("down: %d %s", c, cuerpo)
	}
	esperarMuerto(t, pid)
}

func esZombi(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	i := bytes.LastIndexByte(b, ')')
	return i > 0 && i+2 < len(b) && b[i+2] == 'Z'
}

// Un proceso que imprime un error fatal pasa a caído y la tarjeta lo dice.
func TestProcesoQueFallaQuedaCaido(t *testing.T) {
	m := montarMundo(t)
	m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelProceso, Comando: `sh -c 'echo "Fatal error: no hay base"; exec sleep 300'`})
	c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`)
	if c != 200 || en.Estado != domain.EntornoCaido || en.Motivo == "" {
		t.Fatalf("up: %d %s", c, cuerpo)
	}
	if strings.Contains(en.Motivo, "no hay base") {
		t.Fatalf("el motivo no cita el log: %q", en.Motivo)
	}
	if tj := m.tarjeta(); tj.Estado != domain.EntornoCaido {
		t.Fatalf("la tarjeta: %+v", tj)
	}
}

// Sin Docker, un entorno compose queda «no_disponible» con su motivo: no es un
// error, y down limpia el estado.
func TestComposeSinDockerEsUnEstado(t *testing.T) {
	m := montarMundo(t)
	m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelCompose, Compose: manifiesto.Lista{"compose.yaml"}})
	c, en, cuerpo := m.post(rutaEntorno+"/up", "")
	if c != 200 || en.Estado != domain.EntornoNoDisponible || !strings.Contains(en.Motivo, "Docker") {
		t.Fatalf("up sin docker: %d %s", c, cuerpo)
	}
	if tj := m.tarjeta(); tj.Estado != domain.EntornoNoDisponible || tj.Motivo == "" {
		t.Fatalf("la tarjeta: %+v", tj)
	}
	if c, en, _ := m.post(rutaEntorno+"/down", ""); c != 200 || en.Estado == domain.EntornoNoDisponible {
		t.Fatalf("down tras no disponible: %d %+v", c, en)
	}
}

func TestUpErrores(t *testing.T) {
	m := montarMundo(t)
	// Manifiesto de nivel 0: no hay nada que arrancar.
	m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelObservar})
	if c, _, cuerpo := m.post(rutaEntorno+"/up", ""); c != http.StatusConflict || !strings.Contains(cuerpo, "nivel 0") {
		t.Fatalf("nivel 0: %d %s", c, cuerpo)
	}
	// Tarjeta, tablero y repo que no existen.
	m.receta(nil)
	for _, ruta := range []string{"/api/tarjetas/per/PER-999/entorno/up", "/api/tarjetas/nada/PER-001/entorno/up", "/api/tarjetas/per/PER-999/entorno/down", "/api/tarjetas/per/PER-999/entorno/destroy"} {
		if c, _, cuerpo := m.post(ruta, ""); c != 404 {
			t.Fatalf("%s: %d %s", ruta, c, cuerpo)
		}
	}
	if c, _, cuerpo := m.post("/api/tarjetas/per/PER-999/entorno/accion", `{"nombre":"x"}`); c != 404 {
		t.Fatalf("acción de una tarjeta que no existe: %d %s", c, cuerpo)
	}
	if c, _, cuerpo := m.post(rutaEntorno+"/up", `{"repo":"otro"}`); c != http.StatusConflict {
		t.Fatalf("repo sin worktree: %d %s", c, cuerpo)
	}
	// Cuerpos que no sirven.
	for _, mal := range []string{`{"esperar":"si"}`, `{"nuevo":1}`, `{"esperar":true} {}`, `no es json`} {
		if c, _, cuerpo := m.post(rutaEntorno+"/up", mal); c != 400 {
			t.Fatalf("%s: %d %s", mal, c, cuerpo)
		}
	}
	// Una tarjeta sin worktree no tiene dónde correr.
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := m.tr.Svc.CrearTarjeta(context.Background(), "per", yo, app.NuevaTarjeta{Titulo: "sin worktree"}); err != nil {
		t.Fatal(err)
	}
	if c, _, cuerpo := m.post("/api/tarjetas/per/PER-002/entorno/up", ""); c != http.StatusConflict || !strings.Contains(cuerpo, "worktree") {
		t.Fatalf("sin worktree: %d %s", c, cuerpo)
	}
	// Un worktree de otro host tampoco.
	if err := m.tr.Svc.Campo(context.Background(), "per", "PER-002", yo, "repos", []domain.RepoTrabajo{{Repo: "api", Worktree: "otro-host:/wt"}}); err != nil {
		t.Fatal(err)
	}
	if c, _, cuerpo := m.post("/api/tarjetas/per/PER-002/entorno/up", ""); c != http.StatusConflict || !strings.Contains(cuerpo, "otro host") {
		t.Fatalf("worktree de otro host: %d %s", c, cuerpo)
	}
	// Un daemon sin gestor de entornos no monta las rutas del ciclo: no hay 500 ni pánico.
	mux := http.NewServeMux()
	Registrar(mux, m.tr)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	res, err := http.Post(srv.URL+rutaEntorno+"/up", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode == 200 || res.StatusCode >= 500 {
		t.Fatalf("sin ciclo montado: %d", res.StatusCode)
	}
}

// El WebSocket entrega el entorno al conectar y cada cambio de estado después.
func TestWebSocketDeEstado(t *testing.T) {
	m := montarMundo(t)
	m.receta(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	url := "ws" + strings.TrimPrefix(m.srv.URL, "http") + rutaEntorno + "/ws"
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	leer := func() domain.Entorno {
		t.Helper()
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var en domain.Entorno
		if err := json.Unmarshal(b, &en); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		return en
	}
	if en := leer(); en.Estado != domain.EntornoVacio {
		t.Fatalf("lo primero es el entorno completo: %+v", en)
	}
	if cod, _, cuerpo := m.post(rutaEntorno+"/up", ""); cod != 200 {
		t.Fatalf("up: %d %s", cod, cuerpo)
	}
	vistos := []string{}
	for {
		en := leer()
		vistos = append(vistos, en.Estado)
		if en.Estado == domain.EntornoListo {
			break
		}
	}
	if vistos[0] != domain.EntornoArrancando {
		t.Fatalf("estados vistos: %v", vistos)
	}
	if cod, _, cuerpo := m.post(rutaEntorno+"/down", ""); cod != 200 {
		t.Fatalf("down: %d %s", cod, cuerpo)
	}
	if en := leer(); en.Estado != domain.EntornoApagado {
		t.Fatalf("tras down: %+v", en)
	}

	// Los orígenes ajenos no abren el WebSocket; el que no existe, 404 antes del handshake.
	_, res, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://evil.example"}}})
	if err == nil || res == nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("un origen ajeno debe ser 403: %v %v", err, res)
	}
	_, res, err = websocket.Dial(ctx, "ws"+strings.TrimPrefix(m.srv.URL, "http")+"/api/tarjetas/per/PER-999/entorno/ws", nil)
	if err == nil || res == nil || res.StatusCode != http.StatusNotFound {
		t.Fatalf("una tarjeta que no existe debe ser 404: %v %v", err, res)
	}
}

// Tras reiniciar el daemon, una receta que sigue arriba se vuelve a vigilar y un
// proceso que ya nadie supervisa se registra como observado y down lo detiene.
func TestReinicioDelDaemon(t *testing.T) {
	m := montarMundo(t)
	m.receta(map[string]string{"Sembrar datos": "sembrar"})
	if c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 || en.Estado != domain.EntornoListo {
		t.Fatalf("up: %d %s", c, cuerpo)
	}

	m.reiniciar() // otro gestor sobre el mismo hub, sin saber de la corrida anterior

	m.ents.Reconciliar(context.Background())
	if en := m.hastaEstado(rutaEntorno, domain.EntornoListo); !slices.Equal(en.Acciones, []string{"Sembrar datos"}) {
		t.Fatalf("la receta no se retomó con sus acciones: %+v", en)
	}
	if c, _, cuerpo := m.post(rutaEntorno+"/accion", `{"nombre":"Sembrar datos"}`); c != 200 {
		t.Fatalf("acción tras el reinicio: %d %s", c, cuerpo)
	}
	if c, en, cuerpo := m.post(rutaEntorno+"/down", ""); c != 200 || en.Estado != domain.EntornoApagado {
		t.Fatalf("down tras el reinicio: %d %s", c, cuerpo)
	}
	if v := m.verbos(); !slices.Equal(v, []string{"up", "down"}) {
		t.Fatalf("verbos: %v", v)
	}
}

func TestReinicioConProcesoSinSupervisar(t *testing.T) {
	m := montarMundo(t)
	m.manifiesto(manifiesto.Manifiesto{
		Nivel: manifiesto.NivelProceso, Comando: `sh -c 'echo "servidor escuchando"; exec sleep 300'`,
		App: &manifiesto.App{ListoLog: "servidor escuchando"},
	})
	c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`)
	if c != 200 || en.Estado != domain.EntornoListo {
		t.Fatalf("up: %d %s", c, cuerpo)
	}
	pid := en.Lanzados[0].PIDs[0]

	m.reiniciar()

	m.ents.Reconciliar(context.Background())
	tj := m.tarjeta()
	if tj.Estado != domain.EntornoObservado || !strings.Contains(tj.Motivo, "reinició") || tj.Lanzados != nil {
		t.Fatalf("la tarjeta no dejó de decir que lo supervisa: %+v", tj)
	}
	if c, en, cuerpo := m.post(rutaEntorno+"/down", ""); c != 200 || en.Estado != domain.EntornoApagado {
		t.Fatalf("down de un huérfano: %d %s", c, cuerpo)
	}
	esperarMuerto(t, pid)
}

// up sobre un huérfano detiene primero lo que dejó el daemon anterior: no quedan dos.
func TestUpDetieneAlHuerfano(t *testing.T) {
	m := montarMundo(t)
	m.manifiesto(manifiesto.Manifiesto{
		Nivel: manifiesto.NivelProceso, Comando: `sh -c 'echo "servidor escuchando"; exec sleep 300'`,
		App: &manifiesto.App{ListoLog: "servidor escuchando"},
	})
	_, en, _ := m.post(rutaEntorno+"/up", `{"esperar":true}`)
	viejo := en.Lanzados[0].PIDs[0]

	m.reiniciar()
	m.ents.Reconciliar(context.Background())

	c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`)
	if c != 200 || en.Estado != domain.EntornoListo || len(en.Lanzados) != 1 || en.Lanzados[0].PIDs[0] == viejo {
		t.Fatalf("up sobre un huérfano: %d %s", c, cuerpo)
	}
	esperarMuerto(t, viejo)
}

func esperarMuerto(t *testing.T, pid int) {
	t.Helper()
	fin := time.Now().Add(5 * time.Second)
	for testsys.Vivo(pid) && !esZombi(pid) {
		if time.Now().After(fin) {
			t.Fatalf("el proceso %d sigue vivo", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// estadosDelHub devuelve, en orden, los estados de los eventos entorno.cambiado
// que el tablero lleva hasta ahora.
func (m *mundo) estadosDelHub() []string {
	m.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub, err := m.hub.Suscribir(ctx, "per", 0)
	if err != nil {
		m.t.Fatal(err)
	}
	var estados []string
	for {
		select {
		case ev := <-sub.Eventos:
			if ev.Tipo != domain.EvEntornoCambiado {
				continue
			}
			var p domain.PayloadEntorno
			if err := ev.Decodificar(&p); err != nil {
				m.t.Fatal(err)
			}
			estados = append(estados, p.Entorno.Estado)
		case <-time.After(300 * time.Millisecond): // ya no hay más: lo anterior se reproduce de golpe
			return estados
		}
	}
}

// destroy sobre un entorno que ya está apagado (el uso normal: down y, más
// tarde, destroy) termina en «vacio» y borra la carpeta de estado. Es lo que
// necesita quien destruye los entornos apagados hace tiempo.
func TestDestroyTrasDownBorraTodo(t *testing.T) {
	for _, caso := range []struct {
		nombre string
		mf     manifiesto.Manifiesto
	}{
		{"receta", manifiesto.Manifiesto{Nivel: manifiesto.NivelReceta, Receta: "receta.sh"}},
		{"proceso", manifiesto.Manifiesto{
			Nivel: manifiesto.NivelProceso, Comando: `sh -c 'echo "servidor escuchando"; exec sleep 300'`,
			App: &manifiesto.App{ListoLog: "servidor escuchando"},
		}},
	} {
		t.Run(caso.nombre, func(t *testing.T) {
			m := montarMundo(t)
			m.manifiesto(caso.mf)
			if c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 || en.Estado != domain.EntornoListo {
				t.Fatalf("up: %d %s", c, cuerpo)
			}
			dirEstado := filepath.Join(m.estados, "personal", "per-001")
			if _, err := os.Stat(dirEstado); err != nil {
				t.Fatalf("el entorno no guardó su carpeta de estado: %v", err)
			}
			if c, en, cuerpo := m.post(rutaEntorno+"/down", ""); c != 200 || en.Estado != domain.EntornoApagado {
				t.Fatalf("down: %d %s", c, cuerpo)
			}
			if _, err := os.Stat(dirEstado); err != nil {
				t.Fatalf("down no debe borrar el estado: %v", err)
			}

			c, en, cuerpo := m.post(rutaEntorno+"/destroy", "")
			if c != 200 || en.Estado != domain.EntornoVacio || en.Lanzados != nil {
				t.Fatalf("destroy tras down: %d %s", c, cuerpo)
			}
			if _, err := os.Stat(dirEstado); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("destroy tras down no borró la carpeta de estado: %v", err)
			}
			if _, err := os.Stat(filepath.Join(m.wt, "receta.sh")); err != nil {
				t.Fatalf("destroy tocó el worktree: %v", err)
			}
			if tj := m.tarjeta(); tj.Estado != domain.EntornoVacio {
				t.Fatalf("la tarjeta tras destroy: %+v", tj)
			}
			// Otro destroy no tiene qué borrar y no mete eventos de más.
			if c, en, _ := m.post(rutaEntorno+"/destroy", ""); c != 200 || en.Estado != domain.EntornoVacio {
				t.Fatalf("segundo destroy: %d %+v", c, en)
			}
			if got, quiero := m.estadosDelHub(), []string{"arrancando", "listo", "apagado", "vacio"}; !slices.Equal(got, quiero) {
				t.Fatalf("eventos: %v, quiero %v", got, quiero)
			}
		})
	}
}

const composePrueba = "services:\n  web:\n    image: nginx\n"

// En compose, destroy tras down borra los volúmenes (Down con destruir) por el
// nombre del proyecto, aunque el worktree ya no exista.
func TestDestroyTrasDownDeComposeBorraLosVolumenes(t *testing.T) {
	m := montarMundo(t)
	dk := falso.NuevoDocker()
	m.dk = dk
	m.ents.Cerrar()
	m.ents = m.nuevosEntornos()
	m.tr.Entornos = m.ents
	m.srv.Close()
	m.srv = httptest.NewServer(m.mux())

	if err := os.WriteFile(filepath.Join(m.wt, "compose.yaml"), []byte(composePrueba), 0o644); err != nil {
		t.Fatal(err)
	}
	m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelCompose, Compose: manifiesto.Lista{"compose.yaml"}})
	if c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 || en.Estado != domain.EntornoListo {
		t.Fatalf("up: %d %s", c, cuerpo)
	}
	proyecto := nivel.NombreProyecto("personal", "per-001")
	if c, en, cuerpo := m.post(rutaEntorno+"/down", ""); c != 200 || en.Estado != domain.EntornoApagado {
		t.Fatalf("down: %d %s", c, cuerpo)
	}
	bajadas := func(volumenes bool) int {
		n := 0
		for _, l := range dk.Llamadas() {
			if l.Verbo == "down" && l.Proyecto == proyecto && l.Volumenes == volumenes {
				n++
			}
		}
		return n
	}
	if bajadas(true) != 0 || bajadas(false) == 0 {
		t.Fatalf("down no debe borrar volúmenes: %+v", dk.Llamadas())
	}

	// El worktree se borró entre tanto: destroy igual limpia el proyecto.
	if err := os.RemoveAll(m.wt); err != nil {
		t.Fatal(err)
	}
	dirEstado := filepath.Join(m.estados, "personal", "per-001")
	c, en, cuerpo := m.post(rutaEntorno+"/destroy", "")
	if c != 200 || en.Estado != domain.EntornoVacio {
		t.Fatalf("destroy tras down: %d %s", c, cuerpo)
	}
	if bajadas(true) != 1 {
		t.Fatalf("destroy no pidió Down con destruir=true para %s: %+v", proyecto, dk.Llamadas())
	}
	if _, err := os.Stat(dirEstado); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destroy no borró la carpeta de estado: %v", err)
	}
	if tj := m.tarjeta(); tj.Estado != domain.EntornoVacio {
		t.Fatalf("la tarjeta tras destroy: %+v", tj)
	}
	// Otro destroy no vuelve a llamar a Docker.
	if c, _, _ := m.post(rutaEntorno+"/destroy", ""); c != 200 || bajadas(true) != 1 {
		t.Fatalf("segundo destroy: %d, bajadas con volúmenes %d", c, bajadas(true))
	}
}

// Un destroy con el compose apagado y Docker caído no da el entorno por
// destruido: los volúmenes siguen ahí y se puede reintentar.
func TestDestroyDeComposeSinDockerNoMientre(t *testing.T) {
	m := montarMundo(t)
	dk := &dockerCaido{Docker: falso.NuevoDocker()}
	m.dk = dk
	m.ents.Cerrar()
	m.ents = m.nuevosEntornos()
	m.tr.Entornos = m.ents
	m.srv.Close()
	m.srv = httptest.NewServer(m.mux())

	if err := os.WriteFile(filepath.Join(m.wt, "compose.yaml"), []byte(composePrueba), 0o644); err != nil {
		t.Fatal(err)
	}
	m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelCompose, Compose: manifiesto.Lista{"compose.yaml"}})
	m.post(rutaEntorno+"/up", `{"esperar":true}`)
	m.post(rutaEntorno+"/down", "")

	dk.caido.Store(true)
	// Docker caído es «no disponible» (503), no un fallo interno (500): lo que
	// falta es el host, y la persona puede reintentar al volver Docker.
	if c, _, cuerpo := m.post(rutaEntorno+"/destroy", ""); c != http.StatusServiceUnavailable {
		t.Fatalf("destroy con Docker caído: %d %s, quiero 503", c, cuerpo)
	}
	if tj := m.tarjeta(); tj.Estado != domain.EntornoApagado {
		t.Fatalf("el estado debe seguir apagado: %+v", tj)
	}
	if _, err := os.Stat(filepath.Join(m.estados, "personal", "per-001")); err != nil {
		t.Fatalf("no se debe borrar el estado mientras los volúmenes sigan: %v", err)
	}
	// Con Docker de vuelta, el reintento sí destruye.
	dk.caido.Store(false)
	if c, en, cuerpo := m.post(rutaEntorno+"/destroy", ""); c != 200 || en.Estado != domain.EntornoVacio {
		t.Fatalf("reintento de destroy: %d %s", c, cuerpo)
	}
}

// Un entorno «no_disponible» (sin Docker): down lo difunde a quien sigue el WS,
// destroy lo deja en «vacio», y un up nuevo no mete un «apagado» de más.
func TestNoDisponibleDownYDestroy(t *testing.T) {
	m := montarMundo(t)
	m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelCompose, Compose: manifiesto.Lista{"compose.yaml"}})

	if c, en, _ := m.post(rutaEntorno+"/up", ""); c != 200 || en.Estado != domain.EntornoNoDisponible {
		t.Fatalf("up: %d %+v", c, en)
	}
	// Otro up desde no_disponible: sigue igual, sin pasar por «apagado».
	if c, en, _ := m.post(rutaEntorno+"/up", ""); c != 200 || en.Estado != domain.EntornoNoDisponible {
		t.Fatalf("segundo up: %d %+v", c, en)
	}
	if got := m.estadosDelHub(); !slices.Equal(got, []string{"no_disponible", "no_disponible"}) {
		t.Fatalf("up desde no_disponible metió eventos de más: %v", got)
	}

	_, cambios, cancelar, err := m.ents.Seguir(context.Background(), "per", "PER-001")
	if err != nil {
		t.Fatal(err)
	}
	defer cancelar()
	if c, en, _ := m.post(rutaEntorno+"/down", ""); c != 200 || en.Estado != domain.EntornoApagado {
		t.Fatalf("down: %d %+v", c, en)
	}
	select {
	case en := <-cambios:
		if en.Estado != domain.EntornoApagado {
			t.Fatalf("el WS vio %q", en.Estado)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("down de un no_disponible no se difundió a quien sigue el entorno")
	}

	// no_disponible → destroy termina en vacio, con la carpeta de estado borrada.
	if c, en, _ := m.post(rutaEntorno+"/up", ""); c != 200 || en.Estado != domain.EntornoNoDisponible {
		t.Fatalf("up tras down: %d %+v", c, en)
	}
	<-cambios // el no_disponible del up
	c, en, cuerpo := m.post(rutaEntorno+"/destroy", "")
	if c != 200 || en.Estado != domain.EntornoVacio {
		t.Fatalf("destroy de un no_disponible: %d %s", c, cuerpo)
	}
	select {
	case en := <-cambios:
		if en.Estado != domain.EntornoVacio {
			t.Fatalf("el WS vio %q tras destroy", en.Estado)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("destroy de un no_disponible no se difundió")
	}
	if tj := m.tarjeta(); tj.Estado != domain.EntornoVacio {
		t.Fatalf("la tarjeta: %+v", tj)
	}
	want := []string{"no_disponible", "no_disponible", "apagado", "no_disponible", "vacio"}
	if got := m.estadosDelHub(); !slices.Equal(got, want) {
		t.Fatalf("eventos: %v, quiero %v", got, want)
	}
}

// Con una tarjeta de dos repos, pedir el entorno de uno mientras corre el del
// otro no responde 200 con el entorno equivocado: es un conflicto que lo dice.
func TestUpDeOtroRepoMientrasCorreElPrimero(t *testing.T) {
	m := montarMundo(t)
	wtWeb := t.TempDir()
	if err := os.WriteFile(filepath.Join(wtWeb, "receta.sh"), []byte(recetaPrueba), 0o755); err != nil {
		t.Fatal(err)
	}
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if err := m.tr.Svc.Campo(context.Background(), "per", "PER-001", yo, "repos", []domain.RepoTrabajo{
		{Repo: "api", Rama: "x", Worktree: "mi-host:" + m.wt},
		{Repo: "web", Rama: "x", Worktree: "mi-host:" + wtWeb},
	}); err != nil {
		t.Fatal(err)
	}
	m.receta(nil)
	if _, err := m.man.Guardar("personal", "web", manifiesto.Manifiesto{Nivel: manifiesto.NivelReceta, Receta: "receta.sh"}); err != nil {
		t.Fatal(err)
	}

	if c, en, cuerpo := m.post(rutaEntorno+"/up", `{"repo":"api","esperar":true}`); c != 200 || en.Estado != domain.EntornoListo || en.Repo != "api" {
		t.Fatalf("up de api: %d %s", c, cuerpo)
	}
	c, _, cuerpo := m.post(rutaEntorno+"/up", `{"repo":"web"}`)
	if c != http.StatusConflict || !strings.Contains(cuerpo, `corre el de \"api\"`) || !strings.Contains(cuerpo, `el de \"web\"`) {
		t.Fatalf("up de web con api corriendo: %d %s", c, cuerpo)
	}
	// Lo que corre sigue siendo api, y pedir api otra vez es idempotente.
	if en := m.tarjeta(); en.Repo != "api" || en.Estado != domain.EntornoListo {
		t.Fatalf("la tarjeta cambió: %+v", en)
	}
	if c, en, cuerpo := m.post(rutaEntorno+"/up", `{"repo":"api"}`); c != 200 || en.Repo != "api" {
		t.Fatalf("up de api otra vez: %d %s", c, cuerpo)
	}
	// Tras apagarlo, el otro repo sí se puede arrancar.
	m.post(rutaEntorno+"/down", "")
	if c, en, cuerpo := m.post(rutaEntorno+"/up", `{"repo":"web","esperar":true}`); c != 200 || en.Repo != "web" || en.Estado != domain.EntornoListo {
		t.Fatalf("up de web tras down: %d %s", c, cuerpo)
	}
}
