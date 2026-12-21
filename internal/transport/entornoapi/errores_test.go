package entornoapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/trapline"
	"github.com/antoniojosev/amnesia/internal/adapters/trapline/tltest"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/integraciones"
)

const (
	rutaErrores        = rutaEntorno + "/errores"
	rutaErroresTablero = rutaTablero + "/errores"
	dsnPrueba          = "http://abcdef0123456789@127.0.0.1:41000/7"
)

// presetFalso es un adaptador de primera mano de mentira: se le puede quitar la
// instalación, hacerlo fallar y poner errores en su resumen.
type presetFalso struct {
	mu         sync.Mutex
	disponible bool
	motivo     string
	ayuda      string
	errProy    error
	errResumen error
	proyectos  map[string]contratos.ProyectoErrores // por nombre de entorno
	borrados   []string
	llamadas   int // Proyecto
	resumen    contratos.ResumenErrores
	siguiente  int
}

func nuevoPreset() *presetFalso {
	return &presetFalso{disponible: true, proyectos: map[string]contratos.ProyectoErrores{}, resumen: contratos.ResumenErrores{Ultimos: []contratos.ErrorVisto{}}}
}

func (p *presetFalso) Disponibilidad(context.Context) (bool, string, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.disponible, p.motivo, p.ayuda
}

func (p *presetFalso) Proyecto(_ context.Context, en domain.Entorno) (contratos.ProyectoErrores, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.llamadas++
	if p.errProy != nil {
		return contratos.ProyectoErrores{}, p.errProy
	}
	nombre := en.Workspace + " " + en.Slug
	if pr, ok := p.proyectos[nombre]; ok {
		return pr, nil
	}
	p.siguiente++
	id := fmt.Sprint(p.siguiente)
	pr := contratos.ProyectoErrores{ID: id, DSN: strings.Replace(dsnPrueba, "/7", "/"+id, 1), Panel: "http://127.0.0.1:41000/projects/" + id}
	p.proyectos[nombre] = pr
	return pr, nil
}

func (p *presetFalso) Resumen(_ context.Context, id string) (contratos.ResumenErrores, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.errResumen != nil {
		return contratos.ResumenErrores{}, p.errResumen
	}
	r := p.resumen
	for _, pr := range p.proyectos { // como trapline: el proyecto vigente va con el resumen
		if pr.ID == id {
			r.Proyecto = pr
		}
	}
	return r, nil
}

// mover simula que la herramienta volvió a arrancar en otro puerto: cambian el
// DSN y el panel de todos sus proyectos, no sus ids.
func (p *presetFalso) mover(puerto string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, pr := range p.proyectos {
		pr.DSN = strings.Replace(pr.DSN, "41000", puerto, 1)
		pr.Panel = strings.Replace(pr.Panel, "41000", puerto, 1)
		p.proyectos[k] = pr
	}
}

func (p *presetFalso) Borrar(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.borrados = append(p.borrados, id)
	for k, v := range p.proyectos {
		if v.ID == id {
			delete(p.proyectos, k)
		}
	}
	return nil
}

func (p *presetFalso) conError(titulo string, veces int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.resumen.SinResolver++
	p.resumen.Ultimos = append(p.resumen.Ultimos, contratos.ErrorVisto{Titulo: titulo, Veces: veces, UltimaVez: time.Now().UTC(), URL: "http://127.0.0.1:41000/projects/1"})
}

// mundoErrores es un mundo con la herramienta de errores montada.
type mundoErrores struct {
	*mundo
	errores *app.ErroresEntorno
	cfg     *integraciones.Config
	preset  *presetFalso
	logs    *bytes.Buffer
	dir     string // donde se guardan los enlaces
}

func montarErrores(t *testing.T, preset *presetFalso, errores integraciones.Origen) *mundoErrores {
	t.Helper()
	m := montarMundo(t)
	cfg := &integraciones.Config{Errores: errores}
	me := &mundoErrores{mundo: m, cfg: cfg, preset: preset, logs: &bytes.Buffer{}, dir: t.TempDir()}
	me.errores = me.nuevoServicio()
	m.ents.Errores = me.errores
	m.ents.AlDestruir = me.errores.Olvidar
	m.tr.ErroresDe = me.errores.ErroresDe
	m.srv.Close()
	m.srv = httptest.NewServer(me.mux())
	return me
}

func (me *mundoErrores) nuevoServicio() *app.ErroresEntorno {
	s := &app.ErroresEntorno{
		Trabajo: me.tr,
		Config:  func(string) (integraciones.Config, error) { return *me.cfg, nil },
		Dir:     me.dir,
		Log:     slog.New(slog.NewTextHandler(me.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	if me.preset != nil {
		s.Trapline = func(string) app.ErroresPreset { return me.preset }
	}
	return s
}

func (me *mundoErrores) mux() *http.ServeMux {
	mux := me.mundo.mux()
	RegistrarErrores(mux, me.errores)
	return mux
}

// reiniciar simula un daemon nuevo con la misma carpeta de enlaces.
func (me *mundoErrores) reiniciarErrores() {
	me.errores = me.nuevoServicio()
	me.ents.Errores = me.errores
	me.ents.AlDestruir = me.errores.Olvidar
	me.tr.ErroresDe = me.errores.ErroresDe
	me.srv.Close()
	me.srv = httptest.NewServer(me.mux())
}

// pedirErrores hace la petición y decodifica la respuesta de la herramienta de errores.
func (me *mundoErrores) pedirErrores(metodo, ruta string) (int, app.RespuestaErrores, string) {
	me.t.Helper()
	req, _ := http.NewRequest(metodo, me.srv.URL+ruta, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		me.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var r app.RespuestaErrores
	if res.StatusCode == 200 {
		if err := json.Unmarshal(b, &r); err != nil {
			me.t.Fatalf("%s %s: %v: %s", metodo, ruta, err, b)
		}
	}
	return res.StatusCode, r, string(b)
}

func (me *mundoErrores) comandoDSN() {
	me.t.Helper()
	me.manifiesto(manifiesto.Manifiesto{
		Nivel:   manifiesto.NivelProceso,
		Comando: `sh -c 'echo "dsn=[$SENTRY_DSN]"; exec sleep 300'`,
	})
}

func (me *mundoErrores) up() {
	me.t.Helper()
	if c, _, cuerpo := me.post(rutaEntorno+"/up", `{"esperar":false}`); c != 200 {
		me.t.Fatalf("up: %d %s", c, cuerpo)
	}
}

func preset(proveedor string) integraciones.Origen { return integraciones.Origen{Proveedor: proveedor} }

// Sin herramienta configurada la API lo dice y explica cómo activarla; no es un error.
func TestErroresSinConfigurar(t *testing.T) {
	me := montarErrores(t, nuevoPreset(), integraciones.Origen{})
	for _, base := range []string{rutaErrores, rutaErroresTablero} { // las dos formas de ruta responden lo mismo
		for _, metodo := range []string{"GET", "POST"} {
			c, r, cuerpo := me.pedirErrores(metodo, base)
			if c != 200 || r.Configurado || r.Disponible || r.Proveedor != "" || r.Resumen != nil || r.DSN != "" {
				t.Fatalf("%s %s: %d %s", metodo, base, c, cuerpo)
			}
			if !strings.Contains(r.Motivo, "no hay una herramienta de errores configurada") || !strings.Contains(r.Ayuda, "proveedor: trapline") || !strings.Contains(r.Ayuda, "comando") {
				t.Errorf("la respuesta debe explicar cómo activarla: %+v", r)
			}
		}
	}
	if me.preset.llamadas != 0 {
		t.Error("sin configurar no se pide nada a trapline")
	}
	// Borrar sin herramienta: 503 con el motivo y la ayuda.
	c, _, cuerpo := me.pedirErrores("DELETE", rutaErrores)
	var e map[string]any
	_ = json.Unmarshal([]byte(cuerpo), &e)
	if c != http.StatusServiceUnavailable || e["configurado"] != false || e["ayuda"] == nil {
		t.Errorf("DELETE sin herramienta: %d %s", c, cuerpo)
	}
	// La proyección del entorno no trae nada de errores.
	if en := me.get(rutaEntorno); en.Errores != nil {
		t.Errorf("sin proyecto no hay errores en el entorno: %+v", en.Errores)
	}
}

// Con trapline configurado y sin instalar, la API lo dice y explica cómo
// instalarlo; el entorno arranca igual, sin DSN.
func TestErroresTraplineSinInstalar(t *testing.T) {
	p := nuevoPreset()
	p.disponible, p.motivo = false, "trapline no está instalado: no está en el PATH"
	p.ayuda = trapline.AyudaInstalar("")
	me := montarErrores(t, p, preset("trapline"))

	c, r, cuerpo := me.pedirErrores("GET", rutaErrores)
	if c != 200 || r.Proveedor != "trapline" || !r.Configurado || r.Disponible {
		t.Fatalf("GET: %d %s", c, cuerpo)
	}
	if !strings.Contains(r.Motivo, "no está instalado") || !strings.Contains(r.Ayuda, "go build") || !strings.Contains(r.Ayuda, "integraciones.errores.ruta") {
		t.Errorf("debe explicar cómo instalarlo: %+v", r)
	}
	if c, r, _ := me.pedirErrores("POST", rutaErrores); c != 200 || r.Disponible || r.Ayuda == "" {
		t.Errorf("POST sin trapline: %d %+v", c, r)
	}
	if c, _, cuerpo := me.pedirErrores("DELETE", rutaErrores); c != http.StatusServiceUnavailable || !strings.Contains(cuerpo, "go build") {
		t.Errorf("DELETE sin trapline: %d %s", c, cuerpo)
	}

	me.comandoDSN()
	me.up()
	esperarEnArchivo(t, filepath.Join(me.dirEstado(), "proceso.log"), "dsn=[]")
	if p.llamadas != 0 {
		t.Error("sin trapline no se pide un proyecto")
	}

	// Un daemon sin el adaptador de trapline lo dice igual.
	me.preset = nil
	me.reiniciarErrores()
	if c, r, _ := me.pedirErrores("GET", rutaErrores); c != 200 || r.Disponible || !strings.Contains(r.Motivo, "adaptador de trapline") {
		t.Errorf("sin adaptador: %d %+v", c, r)
	}
}

// El ciclo completo con trapline: sin proyecto, crear, resumen con enlace,
// proyección del entorno, borrar.
func TestErroresCiclo(t *testing.T) {
	me := montarErrores(t, nuevoPreset(), preset("trapline"))

	c, r, cuerpo := me.pedirErrores("GET", rutaErrores)
	if c != 200 || !r.Disponible || r.Proveedor != "trapline" || r.ProyectoID != "" || r.Resumen != nil || !strings.Contains(r.Motivo, "aún no tiene proyecto") {
		t.Fatalf("GET sin proyecto: %d %s", c, cuerpo)
	}
	if me.preset.llamadas != 0 {
		t.Fatal("GET no crea proyectos")
	}

	c, r, cuerpo = me.pedirErrores("POST", rutaErrores)
	if c != 200 || r.ProyectoID != "1" || r.DSN != strings.Replace(dsnPrueba, "/7", "/1", 1) || r.Panel != "http://127.0.0.1:41000/projects/1" {
		t.Fatalf("POST: %d %s", c, cuerpo)
	}
	if r.Resumen == nil || r.Resumen.SinResolver != 0 || r.Resumen.Ultimos == nil || len(r.Resumen.Ultimos) != 0 {
		t.Errorf("sin errores el resumen es vacío: %+v", r.Resumen)
	}
	// Idempotente: pedir de nuevo no crea otro.
	if c, r2, _ := me.pedirErrores("POST", rutaTablero+"/errores"); c != 200 || r2.ProyectoID != "1" || me.preset.llamadas != 1 {
		t.Errorf("POST de nuevo: %d %+v llamadas=%d", c, r2, me.preset.llamadas)
	}

	me.preset.conError("ValueError: boom", 3)
	c, r, cuerpo = me.pedirErrores("GET", rutaErrores)
	if c != 200 || r.Resumen == nil || r.Resumen.SinResolver != 1 || len(r.Resumen.Ultimos) != 1 || r.Resumen.Ultimos[0].Titulo != "ValueError: boom" || r.Resumen.Ultimos[0].URL == "" {
		t.Fatalf("GET con errores: %d %s", c, cuerpo)
	}
	if r.Panel != "http://127.0.0.1:41000/projects/1" {
		t.Errorf("el resumen va con el enlace al panel: %q", r.Panel)
	}

	// La proyección del entorno lleva el proyecto, sin llamar a la herramienta.
	me.preset.mu.Lock()
	me.preset.errResumen = errors.New("trapline no responde")
	me.preset.mu.Unlock()
	en := me.get(rutaEntorno)
	if en.Errores == nil || en.Errores.Proveedor != "trapline" || en.Errores.ProyectoID != "1" || en.Errores.DSN == "" || en.Errores.Panel == "" {
		t.Fatalf("Entorno.Errores: %+v", en.Errores)
	}
	if en2 := me.get(rutaTablero); en2.Errores == nil || en2.Errores.ProyectoID != "1" {
		t.Errorf("la otra forma de ruta: %+v", en2.Errores)
	}
	// Si la herramienta no contesta, GET errores es 502 y no esconde por qué.
	if c, _, cuerpo := me.pedirErrores("GET", rutaErrores); c != http.StatusBadGateway || !strings.Contains(cuerpo, "trapline no responde") {
		t.Errorf("GET con la herramienta caída: %d %s", c, cuerpo)
	}
	me.preset.mu.Lock()
	me.preset.errResumen = nil
	me.preset.mu.Unlock()

	// DELETE borra el proyecto en la herramienta y deja al entorno sin él.
	c, r, cuerpo = me.pedirErrores("DELETE", rutaErrores)
	if c != 200 || !r.Borrado || len(me.preset.borrados) != 1 || me.preset.borrados[0] != "1" {
		t.Fatalf("DELETE: %d %s %v", c, cuerpo, me.preset.borrados)
	}
	if en := me.get(rutaEntorno); en.Errores != nil {
		t.Errorf("tras borrar, el entorno no apunta a un proyecto que no existe: %+v", en.Errores)
	}
	if c, r, _ := me.pedirErrores("GET", rutaErrores); c != 200 || r.ProyectoID != "" {
		t.Errorf("GET tras borrar: %d %+v", c, r)
	}
	if c, _, _ := me.pedirErrores("DELETE", rutaErrores); c != http.StatusNotFound {
		t.Errorf("borrar sin proyecto es 404, fue %d", c)
	}
}

func TestErroresDeUnaTarjetaQueNoExiste(t *testing.T) {
	me := montarErrores(t, nuevoPreset(), preset("trapline"))
	for _, metodo := range []string{"GET", "POST", "DELETE"} {
		for _, ruta := range []string{"/api/tarjetas/per/PER-999/entorno/errores", "/api/tarjetas/nada/PER-001/entorno/errores", "/api/tableros/nada/tarjetas/X/entorno/errores"} {
			if c, _, cuerpo := me.pedirErrores(metodo, ruta); c != http.StatusNotFound {
				t.Errorf("%s %s: %d %s", metodo, ruta, c, cuerpo)
			}
		}
	}
	// El cuerpo de un POST no puede traer campos: no aporta nada a nadie.
	req, _ := http.NewRequest("POST", me.srv.URL+rutaErrores, strings.NewReader(`{"comando":"rm -rf /"}`))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Errorf("un cuerpo con campos es 400, fue %d", res.StatusCode)
	}
}

// up inyecta SENTRY_DSN, sea proceso o receta, y es idempotente con el proyecto.
func TestUpInyectaElDSN(t *testing.T) {
	dsn := strings.Replace(dsnPrueba, "/7", "/1", 1)
	t.Run("proceso", func(t *testing.T) {
		me := montarErrores(t, nuevoPreset(), preset("trapline"))
		me.comandoDSN()
		me.up()
		esperarEnArchivo(t, filepath.Join(me.dirEstado(), "proceso.log"), "dsn=["+dsn+"]")
		if en := me.get(rutaEntorno); en.Errores == nil || en.Errores.DSN != dsn {
			t.Errorf("tras el up el entorno enlaza su proyecto: %+v", en.Errores)
		}
		// Apagar y volver a arrancar reutiliza el proyecto.
		if c, _, cuerpo := me.post(rutaEntorno+"/down", ""); c != 200 {
			t.Fatalf("down: %d %s", c, cuerpo)
		}
		me.up()
		// El up verifica el enlace pidiendo el proyecto (idempotente por nombre):
		// se pide otra vez, pero es el mismo y no se crea otro.
		if me.preset.llamadas != 2 || len(me.preset.proyectos) != 1 {
			t.Errorf("el proyecto se pidió %d veces y hay %d, quiero 2 y 1", me.preset.llamadas, len(me.preset.proyectos))
		}
	})
	t.Run("receta", func(t *testing.T) {
		me := montarErrores(t, nuevoPreset(), preset("trapline"))
		script := "#!/bin/sh\ncase \"$1\" in\n up) echo \"dsn=[$SENTRY_DSN]\";;\n status) exit 3;;\nesac\n"
		if err := os.WriteFile(filepath.Join(me.wt, "receta.sh"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		me.receta(nil)
		me.up()
		esperarEnArchivo(t, filepath.Join(me.dirEstado(), "receta.log"), "dsn=["+dsn+"]")
	})
	t.Run("sin herramienta no hay variable", func(t *testing.T) {
		me := montarErrores(t, nuevoPreset(), integraciones.Origen{})
		me.comandoDSN()
		me.up()
		esperarEnArchivo(t, filepath.Join(me.dirEstado(), "proceso.log"), "dsn=[]")
	})
}

// Un fallo de la herramienta de errores no impide arrancar el entorno.
func TestUpSigueSiLaHerramientaFalla(t *testing.T) {
	p := nuevoPreset()
	p.errProy = errors.New("trapline no respondió")
	me := montarErrores(t, p, preset("trapline"))
	me.comandoDSN()
	if c, en, cuerpo := me.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 || en.Estado != domain.EntornoListo {
		t.Fatalf("up: %d %s", c, cuerpo)
	}
	esperarEnArchivo(t, filepath.Join(me.dirEstado(), "proceso.log"), "dsn=[]")
	if !strings.Contains(me.logs.String(), "sin proyecto de errores") {
		t.Errorf("el fallo se registra: %q", me.logs.String())
	}
}

// El proyecto se pide una sola vez aunque el entorno arranque a la vez que se
// consulta la API.
func TestErroresEnParaleloNoDuplicanProyectos(t *testing.T) {
	me := montarErrores(t, nuevoPreset(), preset("trapline"))
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if c, _, cuerpo := me.pedirErrores("POST", rutaErrores); c != 200 {
				t.Errorf("POST: %d %s", c, cuerpo)
			}
		}()
	}
	wg.Wait()
	// El preset falso es idempotente por nombre; lo que se comprueba es que el
	// servicio tampoco insiste una vez que tiene el enlace.
	if me.preset.llamadas != 1 {
		t.Errorf("Proyecto se llamó %d veces", me.preset.llamadas)
	}
}

// El enlace se guarda con permisos 0600, sobrevive a un reinicio y destroy lo
// suelta sin borrar nada en la herramienta.
func TestEnlaceSeGuardaSobreviveYSeSuelta(t *testing.T) {
	me := montarErrores(t, nuevoPreset(), preset("trapline"))
	if c, _, cuerpo := me.pedirErrores("POST", rutaErrores); c != 200 {
		t.Fatalf("POST: %d %s", c, cuerpo)
	}
	archivo := filepath.Join(me.dir, "personal", "per-001.json")
	fi, err := os.Stat(archivo)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("el enlace debe ser 0600: %v", fi.Mode().Perm())
	}
	if di, _ := os.Stat(filepath.Dir(archivo)); di.Mode().Perm() != 0o700 {
		t.Errorf("la carpeta debe ser 0700: %v", di.Mode().Perm())
	}

	me.reiniciarErrores()
	if en := me.get(rutaEntorno); en.Errores == nil || en.Errores.ProyectoID != "1" {
		t.Fatalf("tras reiniciar el entorno sigue enlazado: %+v", en.Errores)
	}
	if me.preset.llamadas != 1 {
		t.Errorf("no debe volver a pedir el proyecto: %d", me.preset.llamadas)
	}

	// Cambiar de herramienta deja de mostrar el enlace de la anterior.
	me.cfg.Errores = integraciones.Origen{}
	if en := me.get(rutaEntorno); en.Errores != nil {
		t.Errorf("sin herramienta configurada no se muestra un enlace viejo: %+v", en.Errores)
	}
	me.cfg.Errores = preset("trapline")

	// destroy suelta el enlace y NO borra el proyecto.
	me.receta(nil)
	me.up()
	me.hastaEstado(rutaEntorno, domain.EntornoListo)
	if c, _, cuerpo := me.post(rutaEntorno+"/destroy", ""); c != 200 {
		t.Fatalf("destroy: %d %s", c, cuerpo)
	}
	if _, err := os.Stat(archivo); err == nil {
		t.Error("destroy debe soltar el enlace")
	}
	if len(me.preset.borrados) != 0 {
		t.Errorf("destroy no borra proyectos de la herramienta: %v", me.preset.borrados)
	}
}

// Si el proyecto se borró en la herramienta, GET lo dice y up pide otro en vez
// de repartir un DSN que ya no recibe nada.
func TestProyectoBorradoEnLaHerramienta(t *testing.T) {
	me := montarErrores(t, nuevoPreset(), preset("trapline"))
	if c, _, cuerpo := me.pedirErrores("POST", rutaErrores); c != 200 {
		t.Fatalf("POST: %d %s", c, cuerpo)
	}
	me.preset.mu.Lock()
	me.preset.errResumen = fmt.Errorf("trapline: %w", contratos.ErrNoEncontrado)
	me.preset.proyectos = map[string]contratos.ProyectoErrores{} // la herramienta ya no lo tiene
	me.preset.mu.Unlock()

	c, r, cuerpo := me.pedirErrores("GET", rutaErrores)
	if c != 200 || r.ProyectoID != "" || !strings.Contains(r.Motivo, "ya no existe") {
		t.Fatalf("GET: %d %s", c, cuerpo)
	}
	if en := me.get(rutaEntorno); en.Errores != nil {
		t.Errorf("el enlace roto se olvida: %+v", en.Errores)
	}

	// Con el enlace guardado y el proyecto desaparecido, el up crea uno nuevo.
	me.preset.mu.Lock()
	me.preset.errResumen = nil
	me.preset.mu.Unlock()
	if c, _, _ := me.pedirErrores("POST", rutaErrores); c != 200 {
		t.Fatal("POST")
	}
	me.preset.mu.Lock()
	me.preset.errResumen = fmt.Errorf("trapline: %w", contratos.ErrNoEncontrado)
	delete(me.preset.proyectos, "personal per-001")
	me.preset.mu.Unlock()
	me.comandoDSN()
	me.up()
	esperarEnArchivo(t, filepath.Join(me.dirEstado(), "proceso.log"), "dsn=[http://")
	if me.preset.llamadas != 3 {
		t.Errorf("Proyecto debía llamarse de nuevo en el up: %d", me.preset.llamadas)
	}
}

// Si la herramienta vuelve a arrancar en otro puerto cambian el DSN y el panel de
// sus proyectos: el up inyecta el DSN nuevo (no el guardado, que apunta a un
// puerto muerto) y GET …/errores y GET …/entorno devuelven los vigentes.
func TestHerramientaEnOtroPuertoActualizaElEnlace(t *testing.T) {
	viejo := strings.Replace(dsnPrueba, "/7", "/1", 1)
	nuevo := strings.Replace(viejo, "41000", "42000", 1)

	t.Run("up", func(t *testing.T) {
		me := montarErrores(t, nuevoPreset(), preset("trapline"))
		me.comandoDSN()
		me.up()
		esperarEnArchivo(t, filepath.Join(me.dirEstado(), "proceso.log"), "dsn=["+viejo+"]")
		if c, _, cuerpo := me.post(rutaEntorno+"/down", ""); c != 200 {
			t.Fatalf("down: %d %s", c, cuerpo)
		}
		me.preset.mover("42000")
		me.up()
		esperarEnArchivo(t, filepath.Join(me.dirEstado(), "proceso.log"), "dsn=["+nuevo+"]")
		if len(me.preset.proyectos) != 1 {
			t.Errorf("el proyecto no se duplica: %v", me.preset.proyectos)
		}
		en := me.get(rutaEntorno)
		if en.Errores == nil || en.Errores.DSN != nuevo || en.Errores.Panel != "http://127.0.0.1:42000/projects/1" {
			t.Errorf("el entorno enlaza el proyecto vigente: %+v", en.Errores)
		}
		// El enlace nuevo sobrevive a un reinicio del daemon.
		me.reiniciarErrores()
		if en := me.get(rutaEntorno); en.Errores == nil || en.Errores.DSN != nuevo {
			t.Errorf("el enlace guardado es el nuevo: %+v", en.Errores)
		}
	})

	t.Run("GET errores", func(t *testing.T) {
		me := montarErrores(t, nuevoPreset(), preset("trapline"))
		if c, _, cuerpo := me.pedirErrores("POST", rutaErrores); c != 200 {
			t.Fatalf("POST: %d %s", c, cuerpo)
		}
		me.preset.mover("42000")
		c, r, cuerpo := me.pedirErrores("GET", rutaErrores)
		if c != 200 || r.DSN != nuevo || r.Panel != "http://127.0.0.1:42000/projects/1" || r.ProyectoID != "1" {
			t.Fatalf("GET debe traer el DSN y el panel vigentes: %d %s", c, cuerpo)
		}
		if en := me.get(rutaEntorno); en.Errores == nil || en.Errores.DSN != nuevo || en.Errores.Panel != r.Panel {
			t.Errorf("GET …/entorno coincide: %+v", en.Errores)
		}
		if me.preset.llamadas != 1 {
			t.Errorf("GET no pide ni crea proyectos: %d", me.preset.llamadas)
		}
		// El resumen no deja escapar el campo interno.
		if strings.Contains(cuerpo, `"Proyecto"`) {
			t.Errorf("el proyecto interno del resumen no viaja: %s", cuerpo)
		}
	})
}

// El DSN no sale en los registros.
func TestElDSNNoSaleEnLosLogs(t *testing.T) {
	me := montarErrores(t, nuevoPreset(), preset("trapline"))
	me.comandoDSN()
	me.up()
	esperarEnArchivo(t, filepath.Join(me.dirEstado(), "proceso.log"), "dsn=[http://")
	me.pedirErrores("GET", rutaErrores)
	if strings.Contains(me.logs.String(), "abcdef0123456789") {
		t.Errorf("el DSN aparece en los logs: %q", me.logs.String())
	}
}

// proveedorShell es un proveedor por comando de verdad: JSON por stdin y stdout.
const proveedorShell = `#!/bin/sh
cat > /dev/null
echo "$1 ws=$AMNESIA_WORKSPACE entorno=$AMNESIA_ENV tarjeta=$AMNESIA_CARD" >> "$(dirname "$0")/vistos"
case "$1" in
  proyecto) echo '{"id":"p-7","dsn":"http://clave@127.0.0.1:1/7","panel":"http://127.0.0.1:1/p/7"}';;
  resumen) echo '{"sin_resolver":2,"ultimos":[{"titulo":"boom","veces":3,"ultima_vez":"2026-10-13T10:00:00Z","url":"http://127.0.0.1:1/p/7/i/1"}]}';;
  borrar) echo '{}';;
  *) exit 64;;
esac
`

// Un proveedor por comando atiende Errores igual que el preset de trapline.
func TestErroresConProveedorPorComando(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "errores.sh")
	if err := os.WriteFile(script, []byte(proveedorShell), 0o755); err != nil {
		t.Fatal(err)
	}
	me := montarErrores(t, nil, integraciones.Origen{Comando: integraciones.Comando{script}})

	c, r, cuerpo := me.pedirErrores("GET", rutaErrores)
	if c != 200 || r.Proveedor != "comando" || !r.Configurado || !r.Disponible || r.ProyectoID != "" {
		t.Fatalf("GET sin proyecto: %d %s", c, cuerpo)
	}
	c, r, cuerpo = me.pedirErrores("POST", rutaErrores)
	if c != 200 || r.ProyectoID != "p-7" || r.DSN != "http://clave@127.0.0.1:1/7" || r.Panel != "http://127.0.0.1:1/p/7" {
		t.Fatalf("POST: %d %s", c, cuerpo)
	}
	if r.Resumen == nil || r.Resumen.SinResolver != 2 || len(r.Resumen.Ultimos) != 1 || r.Resumen.Ultimos[0].Titulo != "boom" || r.Resumen.Ultimos[0].Veces != 3 {
		t.Errorf("resumen: %+v", r.Resumen)
	}
	// El proveedor recibe el contexto de la tarjeta.
	b, _ := os.ReadFile(filepath.Join(dir, "vistos"))
	if !strings.Contains(string(b), "proyecto ws=personal entorno=per-001 tarjeta=PER-001") {
		t.Errorf("el proveedor no recibió el contexto: %q", b)
	}

	// up inyecta su DSN.
	me.comandoDSN()
	me.up()
	esperarEnArchivo(t, filepath.Join(me.dirEstado(), "proceso.log"), "dsn=[http://clave@127.0.0.1:1/7]")

	if c, r, _ := me.pedirErrores("DELETE", rutaErrores); c != 200 || !r.Borrado {
		t.Errorf("DELETE: %d %+v", c, r)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "vistos")); !strings.Contains(string(b), "borrar ") {
		t.Errorf("no se invocó borrar: %q", b)
	}

	// Un proveedor que falla es 502 con su mensaje, nunca con la salida.
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat >/dev/null\necho 'SECRETO' \necho 'no puedo' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	c, _, cuerpo = me.pedirErrores("POST", rutaErrores)
	if c != http.StatusBadGateway || !strings.Contains(cuerpo, "no puedo") || strings.Contains(cuerpo, "SECRETO") {
		t.Errorf("proveedor que falla: %d %s", c, cuerpo)
	}
}

// Un comando que no existe también se explica.
func TestErroresConComandoInexistente(t *testing.T) {
	me := montarErrores(t, nil, integraciones.Origen{Comando: integraciones.Comando{"/no/existe/errores.sh"}})
	c, _, cuerpo := me.pedirErrores("POST", rutaErrores)
	if c != http.StatusBadGateway || !strings.Contains(cuerpo, "errores.sh") {
		t.Errorf("%d %s", c, cuerpo)
	}
}

// El trapline de verdad, de punta a punta: up inyecta el DSN, un error que
// llega a ese DSN aparece en el resumen en menos de 5 s, con su enlace al panel.
// Usa el binario del PATH, TRAPLINE_BIN o el repo hermano; si no hay, se salta
// (los demás tests cubren el contrato con un fake).
func TestErroresConTraplineDeVerdad(t *testing.T) {
	bin := tltest.Binario(t)
	m := montarMundo(t)
	ad := trapline.Nuevo(trapline.Config{Dir: filepath.Join(t.TempDir(), "trapline"), Ejecutar: m.ej, Ruta: bin, Espera: 30 * time.Second})
	t.Cleanup(func() { _ = m.ej.PararDueño(context.Background(), trapline.Dueño) })
	errores := &app.ErroresEntorno{
		Trabajo: m.tr, Dir: t.TempDir(),
		Config: func(string) (integraciones.Config, error) {
			return integraciones.Config{Errores: preset("trapline")}, nil
		},
		Trapline: func(ruta string) app.ErroresPreset { return ad.Errores(ruta) },
	}
	m.ents.Errores = errores
	m.srv.Close()
	mux := m.mux()
	RegistrarErrores(mux, errores)
	m.srv = httptest.NewServer(mux)
	me := &mundoErrores{mundo: m, errores: errores}

	m.manifiesto(manifiesto.Manifiesto{
		Nivel:   manifiesto.NivelProceso,
		Comando: `sh -c 'echo "dsn=[$SENTRY_DSN]"; exec sleep 300'`,
	})
	if c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":false}`); c != 200 {
		t.Fatalf("up: %d %s (estado %s)", c, cuerpo, en.Estado)
	}
	log := filepath.Join(m.dirEstado(), "proceso.log")
	esperarEnArchivo(t, log, "dsn=[http://")
	b, _ := os.ReadFile(log)
	dsn := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(string(bytes.SplitN(b, []byte("\n"), 2)[0])), "dsn=["), "]")

	c, r, cuerpo := me.pedirErrores("GET", rutaErrores)
	if c != 200 || !r.Disponible || r.DSN != dsn || r.Resumen == nil || r.Resumen.SinResolver != 0 {
		t.Fatalf("antes del error: %d %s", c, cuerpo)
	}
	if !strings.HasPrefix(r.Panel, "http://127.0.0.1:") {
		t.Errorf("el enlace al panel: %q", r.Panel)
	}

	inicio := time.Now()
	tltest.EnviarError(t, dsn, "panic: desde el proceso del entorno")
	for time.Since(inicio) < 5*time.Second {
		if _, r, _ = me.pedirErrores("GET", rutaErrores); r.Resumen != nil && r.Resumen.SinResolver == 1 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if r.Resumen == nil || r.Resumen.SinResolver != 1 || len(r.Resumen.Ultimos) != 1 || !strings.Contains(r.Resumen.Ultimos[0].Titulo, "panic") || r.Resumen.Ultimos[0].URL != r.Panel {
		t.Fatalf("el error no apareció en el resumen en 5 s: %+v", r)
	}

	if c, r, cuerpo := me.pedirErrores("DELETE", rutaErrores); c != 200 || !r.Borrado {
		t.Errorf("DELETE: %d %s", c, cuerpo)
	}
}
