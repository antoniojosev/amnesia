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
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/kip"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/proveedor"
	"github.com/antoniojosev/amnesia/internal/integraciones"
)

const (
	rutaSecretos        = rutaEntorno + "/secretos"
	rutaSecretosTablero = rutaTablero + "/secretos"

	// Valores y clave que no deben aparecer en ningún sitio salvo en el .env, el
	// proceso y el enlace que se entrega al pedirlo.
	valorSecreto = "valor-ultra-secreto-9f8e7d"
	claveEnlace  = "CLAVEdelEnlaceMUYsecreta42"
)

// kipPrueba es un kip de mentira como adaptador de primera mano: se le puede
// quitar la instalación y hacerlo fallar, y recuerda lo que se le pidió.
type kipPrueba struct {
	mu           sync.Mutex
	disponible   bool
	motivo       string
	ayuda        string
	compartidas  []map[string]string
	opciones     []contratos.OpcionesCompartir
	errCompartir error
	traer        map[string]string
	errTraer     error
	traidos      int
	enlaces      []string // los enlaces con los que se pidió Traer
}

func nuevoKip() *kipPrueba { return &kipPrueba{disponible: true} }

func (k *kipPrueba) Disponibilidad(context.Context) (bool, string, string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.disponible, k.motivo, k.ayuda
}

func (k *kipPrueba) Cargar(context.Context, contratos.Workspace) (map[string]string, error) {
	return nil, contratos.ErrNoSoportado
}

func (k *kipPrueba) Compartir(_ context.Context, vars map[string]string, o contratos.OpcionesCompartir) (contratos.Link, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.errCompartir != nil {
		return contratos.Link{}, k.errCompartir
	}
	k.compartidas = append(k.compartidas, vars)
	k.opciones = append(k.opciones, o)
	return contratos.Link{URL: "https://kip.example.com/s/abc123#" + claveEnlace, Caduca: time.Date(2026, 10, 14, 10, 0, 0, 0, time.UTC)}, nil
}

func (k *kipPrueba) Traer(_ context.Context, enlace string) (map[string]string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.traidos++
	k.enlaces = append(k.enlaces, enlace)
	if k.errTraer != nil {
		return nil, k.errTraer
	}
	return k.traer, nil
}

// mundoSecretos es un mundo con los secretos montados.
type mundoSecretos struct {
	*mundo
	sec   *app.SecretosEntorno
	cfg   *integraciones.Config
	kip   func(ruta string) app.SecretosPreset
	logs  *bytes.Buffer
	dir   string // donde se recuerdan los enlaces compartidos
	raiz  string // la raíz del workspace, donde vive su .env
	ahora time.Time
}

func montarSecretosPrueba(t *testing.T, cfg integraciones.Config, k app.SecretosPreset) *mundoSecretos {
	t.Helper()
	m := montarMundo(t)
	ws, ok := m.tr.Workspace("per")
	if !ok {
		t.Fatal("el mundo no tiene workspace")
	}
	ms := &mundoSecretos{mundo: m, cfg: &cfg, logs: &bytes.Buffer{}, dir: t.TempDir(), raiz: ws.Raiz, ahora: time.Date(2026, 10, 13, 10, 0, 0, 0, time.UTC)}
	if k != nil {
		ms.kip = func(string) app.SecretosPreset { return k }
	}
	ms.sec = ms.nuevoServicio()
	m.ents.Secretos = ms.sec
	m.srv.Close()
	m.srv = httptest.NewServer(ms.mux())
	return ms
}

func (ms *mundoSecretos) nuevoServicio() *app.SecretosEntorno {
	return &app.SecretosEntorno{
		Trabajo: ms.tr,
		Config:  func(string) (integraciones.Config, error) { return *ms.cfg, nil },
		Kip:     ms.kip,
		Dir:     ms.dir,
		Log:     slog.New(slog.NewTextHandler(ms.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Ahora:   func() time.Time { return ms.ahora },
	}
}

func (ms *mundoSecretos) mux() *http.ServeMux {
	mux := ms.mundo.mux()
	RegistrarSecretos(mux, ms.sec)
	return mux
}

func (ms *mundoSecretos) env(texto string) {
	ms.t.Helper()
	if err := os.WriteFile(filepath.Join(ms.raiz, ".env"), []byte(texto), 0o600); err != nil {
		ms.t.Fatal(err)
	}
}

func (ms *mundoSecretos) leerEnv() string {
	b, err := os.ReadFile(filepath.Join(ms.raiz, ".env"))
	if err != nil {
		return ""
	}
	return string(b)
}

func (ms *mundoSecretos) pedirRaw(metodo, ruta, cuerpo string) (int, string) {
	ms.t.Helper()
	var body io.Reader
	if cuerpo != "" {
		body = strings.NewReader(cuerpo)
	}
	req, _ := http.NewRequest(metodo, ms.srv.URL+ruta, body)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		ms.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func decodificar[T any](t *testing.T, cuerpo string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(cuerpo), &v); err != nil {
		t.Fatalf("%v: %s", err, cuerpo)
	}
	return v
}

func (ms *mundoSecretos) estado() app.RespuestaSecretos {
	ms.t.Helper()
	c, cuerpo := ms.pedirRaw("GET", rutaSecretos, "")
	if c != 200 {
		ms.t.Fatalf("GET secretos: %d %s", c, cuerpo)
	}
	return decodificar[app.RespuestaSecretos](ms.t, cuerpo)
}

func (ms *mundoSecretos) comandoVars() {
	ms.t.Helper()
	ms.manifiesto(manifiesto.Manifiesto{
		Nivel:   manifiesto.NivelProceso,
		Comando: `sh -c 'echo "foo=[$FOO] port=[$PORT] amn=[$AMNESIA_X] dsn=[$SENTRY_DSN]"; exec sleep 300'`,
	})
}

func (ms *mundoSecretos) up() {
	ms.t.Helper()
	if c, _, cuerpo := ms.post(rutaEntorno+"/up", `{"esperar":false}`); c != 200 {
		ms.t.Fatalf("up: %d %s", c, cuerpo)
	}
}

// todoLoQueQuedo junta lo que amnesia deja escrito de la tarjeta (su bitácora y
// el resto de su estado), los logs del daemon y lo recordado en disco.
func (ms *mundoSecretos) todoLoQueQuedo() string {
	ms.t.Helper()
	tj, err := ms.hub.Tarjeta("per", "PER-001")
	if err != nil {
		ms.t.Fatal(err)
	}
	b, _ := json.Marshal(tj)
	var todo strings.Builder
	todo.Write(b)
	todo.WriteString(ms.logs.String())
	_ = filepath.Walk(ms.dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			c, _ := os.ReadFile(p)
			todo.Write(c)
		}
		return nil
	})
	return todo.String()
}

func cmdSh(script string) integraciones.Comando { return integraciones.Comando{"sh", "-c", script} }

// ---------------------------------------------------------------- cargar

// El .env del workspace llega por defecto al proceso que lanza amnesia; lo que
// fija amnesia (PORT, AMNESIA_*) no se pisa; la API habla de nombres, no de valores.
func TestSecretosEnvDelWorkspaceLlegaAlProceso(t *testing.T) {
	ms := montarSecretosPrueba(t, integraciones.Config{}, nil)
	ms.env("FOO=" + valorSecreto + "\nPORT=1234\nAMNESIA_X=pisado\nOTRA=1\n")
	ms.comandoVars()
	ms.up()
	log := filepath.Join(ms.dirEstado(), "proceso.log")
	esperarEnArchivo(t, log, "foo=["+valorSecreto+"]")
	b, _ := os.ReadFile(log)
	if strings.Contains(string(b), "port=[1234]") {
		t.Errorf("el PORT del .env pisó el puerto que amnesia reservó: %s", b)
	}
	if strings.Contains(string(b), "amn=[pisado]") {
		t.Errorf("una AMNESIA_* del .env llegó al proceso: %s", b)
	}

	c, cuerpo := ms.pedirRaw("GET", rutaSecretos, "")
	if c != 200 {
		t.Fatalf("GET: %d %s", c, cuerpo)
	}
	if strings.Contains(cuerpo, valorSecreto) {
		t.Errorf("la API entrega un valor: %s", cuerpo)
	}
	r := decodificar[app.RespuestaSecretos](t, cuerpo)
	if r.Origen != "env" || !reflect.DeepEqual(r.Variables, []string{"FOO", "OTRA"}) || !reflect.DeepEqual(r.Omitidas, []string{"AMNESIA_X", "PORT"}) {
		t.Errorf("estado: %+v", r)
	}
	if strings.Contains(ms.todoLoQueQuedo(), valorSecreto) {
		t.Error("el valor quedó escrito en la bitácora, en los logs del daemon o en disco")
	}
	// La otra forma de ruta responde lo mismo.
	if c2, cuerpo2 := ms.pedirRaw("GET", rutaSecretosTablero, ""); c2 != 200 || cuerpo2 != cuerpo {
		t.Errorf("la forma /api/tableros difiere: %d %s", c2, cuerpo2)
	}
}

// También llegan a una receta.
func TestSecretosLlegaAUnaReceta(t *testing.T) {
	ms := montarSecretosPrueba(t, integraciones.Config{}, nil)
	ms.env("FOO=" + valorSecreto + "\nAMNESIA_ENV=pisado\n")
	script := "#!/bin/sh\ncase \"$1\" in\n up) echo \"foo=[$FOO] entorno=[$AMNESIA_ENV]\";;\n status) exit 3;;\nesac\n"
	if err := os.WriteFile(filepath.Join(ms.wt, "receta.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ms.receta(nil)
	ms.up()
	// Llega el valor y no pisa la AMNESIA_ENV que fija amnesia.
	esperarEnArchivo(t, filepath.Join(ms.dirEstado(), "receta.log"), "foo=["+valorSecreto+"] entorno=[per-001]")
}

// Sin .env no hay variables y nada falla.
func TestSecretosSinEnvNoEsError(t *testing.T) {
	ms := montarSecretosPrueba(t, integraciones.Config{}, nil)
	r := ms.estado()
	if r.Origen != "env" || len(r.Variables) != 0 || r.ErrorCarga != "" || r.Compartidos == nil {
		t.Errorf("estado: %+v", r)
	}
	ms.comandoVars()
	ms.up()
	esperarEnArchivo(t, filepath.Join(ms.dirEstado(), "proceso.log"), "foo=[]")
}

// Un comando que imprime K=V carga variables, y sustituye al .env.
func TestSecretosCargarPorComandoKV(t *testing.T) {
	ms := montarSecretosPrueba(t, integraciones.Config{Secretos: integraciones.Secretos{
		Cargar: integraciones.Origen{Comando: cmdSh(`printf '# del gestor\nFOO=%s\nexport OTRA="con espacios"\n' ` + valorSecreto)},
	}}, nil)
	ms.env("FOO=del-env\nSOLO_ENV=1\n")
	ms.comandoVars()
	ms.up()
	esperarEnArchivo(t, filepath.Join(ms.dirEstado(), "proceso.log"), "foo=["+valorSecreto+"]")

	r := ms.estado()
	if r.Origen != "comando" || !reflect.DeepEqual(r.Variables, []string{"FOO", "OTRA"}) {
		t.Errorf("el comando sustituye al .env: %+v", r)
	}
	if strings.Contains(ms.todoLoQueQuedo(), valorSecreto) {
		t.Error("el valor quedó escrito")
	}
}

// Y también lo que imprime en JSON.
func TestSecretosCargarPorComandoJSON(t *testing.T) {
	ms := montarSecretosPrueba(t, integraciones.Config{Secretos: integraciones.Secretos{
		Cargar: integraciones.Origen{Comando: cmdSh(`printf '{"variables":{"FOO":"` + valorSecreto + `","B":"2"}}'`)},
	}}, nil)
	ms.comandoVars()
	ms.up()
	esperarEnArchivo(t, filepath.Join(ms.dirEstado(), "proceso.log"), "foo=["+valorSecreto+"]")
	if r := ms.estado(); !reflect.DeepEqual(r.Variables, []string{"B", "FOO"}) {
		t.Errorf("estado: %+v", r)
	}
}

// El comando recibe el contexto del entorno y corre en la raíz del workspace.
func TestSecretosComandoRecibeElContexto(t *testing.T) {
	ms := montarSecretosPrueba(t, integraciones.Config{Secretos: integraciones.Secretos{
		Cargar: integraciones.Origen{Comando: cmdSh(`echo "WS=$AMNESIA_WORKSPACE"; echo "T=$AMNESIA_CARD"; echo "E=$AMNESIA_ENV"; echo "DIR=$(pwd)"`)},
	}}, nil)
	r := ms.estado()
	if !reflect.DeepEqual(r.Variables, []string{"DIR", "E", "T", "WS"}) {
		t.Fatalf("estado: %+v", r)
	}
}

// Si cargar falla, el entorno arranca igual, se dice por qué en la API y no se
// registra el texto del fallo ni se detiene nada.
func TestSecretosFalloDeCargarNoImpideArrancar(t *testing.T) {
	ms := montarSecretosPrueba(t, integraciones.Config{Secretos: integraciones.Secretos{
		Cargar: integraciones.Origen{Comando: cmdSh(`echo "no hay sesion: ` + valorSecreto + `" >&2; exit 3`)},
	}}, nil)
	ms.comandoVars()
	if c, en, cuerpo := ms.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 || en.Estado != "listo" {
		t.Fatalf("up: %d %s", c, cuerpo)
	}
	esperarEnArchivo(t, filepath.Join(ms.dirEstado(), "proceso.log"), "foo=[]")
	if !strings.Contains(ms.logs.String(), "arranca sin los secretos") {
		t.Errorf("el fallo se registra: %q", ms.logs.String())
	}
	if strings.Contains(ms.logs.String(), "no hay sesion") {
		t.Errorf("el log cita lo que dijo el comando: %q", ms.logs.String())
	}
	r := ms.estado()
	if !strings.Contains(r.ErrorCarga, "código 3") || len(r.Variables) != 0 {
		t.Errorf("la API debe decir por qué: %+v", r)
	}
}

// Un .env roto se explica por línea, sin el valor.
func TestSecretosEnvRotoSeExplica(t *testing.T) {
	ms := montarSecretosPrueba(t, integraciones.Config{}, nil)
	ms.env("OK=1\nROTA=\"" + valorSecreto + "\n")
	r := ms.estado()
	if !strings.Contains(r.ErrorCarga, "línea 2") || strings.Contains(r.ErrorCarga, valorSecreto) {
		t.Errorf("error_carga: %q", r.ErrorCarga)
	}
}

// Lo que amnesia fija manda; SENTRY_DSN de la herramienta de errores gana al del .env.
func TestSecretosNoPisanLoQueFijaAmnesia(t *testing.T) {
	const dsnDeProduccion = "https://de-produccion@sentry.example.com/1"
	ms := montarSecretosPrueba(t, integraciones.Config{}, nil)
	ms.env("SENTRY_DSN=" + dsnDeProduccion + "\nFOO=1\n")
	ms.comandoVars()
	ms.up()
	// Sin herramienta de errores el del .env llega tal cual.
	log := filepath.Join(ms.dirEstado(), "proceso.log")
	esperarEnArchivo(t, log, "foo=[1] port=")
	esperarEnArchivo(t, log, "dsn=["+dsnDeProduccion+"]")
}

// Con la herramienta de errores montada, su DSN le gana al del .env: un entorno
// de pruebas no debe reportar al proyecto de producción.
func TestSecretosElDSNDeLaHerramientaDeErroresGanaAlDelEnv(t *testing.T) {
	const dsnDeProduccion = "https://de-produccion@sentry.example.com/1"
	ms := montarSecretosPrueba(t, integraciones.Config{}, nil)
	pf := nuevoPreset()
	ms.ents.Errores = &app.ErroresEntorno{
		Trabajo: ms.tr,
		Dir:     t.TempDir(),
		Config: func(string) (integraciones.Config, error) {
			return integraciones.Config{Errores: preset("trapline")}, nil
		},
		Trapline: func(string) app.ErroresPreset { return pf },
	}
	ms.env("SENTRY_DSN=" + dsnDeProduccion + "\nFOO=1\n")
	ms.comandoVars()
	ms.up()
	dsn := strings.Replace(dsnPrueba, "/7", "/1", 1)
	log := filepath.Join(ms.dirEstado(), "proceso.log")
	esperarEnArchivo(t, log, "foo=[1] port=")
	esperarEnArchivo(t, log, "dsn=["+dsn+"]")
	if b, _ := os.ReadFile(log); strings.Contains(string(b), dsnDeProduccion) {
		t.Errorf("el DSN del .env llegó al proceso: %s", b)
	}
}

// ---------------------------------------------------------------- compartir

func TestSecretosSinProveedorDeCompartirExplicaComoActivarlo(t *testing.T) {
	ms := montarSecretosPrueba(t, integraciones.Config{}, nil)
	ms.env("A=1\n")
	r := ms.estado()
	if r.Compartir.Configurado || r.Compartir.Disponible || r.Importar.Configurado ||
		!strings.Contains(r.Compartir.Ayuda, "proveedor: kip") || !strings.Contains(r.Importar.Ayuda, "kip") {
		t.Errorf("estado: %+v", r)
	}
	c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/compartir", "")
	if c != http.StatusServiceUnavailable || !strings.Contains(cuerpo, "proveedor: kip") || !strings.Contains(cuerpo, "no soportada") {
		t.Errorf("compartir sin proveedor: %d %s", c, cuerpo)
	}
	c, cuerpo = ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"https://x/s/a#b"}`)
	if c != http.StatusServiceUnavailable || !strings.Contains(cuerpo, "kip") {
		t.Errorf("importar sin proveedor: %d %s", c, cuerpo)
	}
	// El servicio devuelve el error del contrato.
	if _, err := ms.sec.Compartir(context.Background(), "per", "PER-001", app.PeticionCompartir{}); !errors.Is(err, contratos.ErrNoSoportado) || !errors.Is(err, app.ErrSecretosNoDisponible) {
		t.Errorf("Compartir: %v", err)
	}
}

func TestSecretosCompartirConKipDevuelveElEnlace(t *testing.T) {
	k := nuevoKip()
	ms := montarSecretosPrueba(t, integraciones.Config{Secretos: integraciones.Secretos{Compartir: integraciones.Origen{Proveedor: "kip"}}}, k)
	ms.env("DB_URL=" + valorSecreto + "\nTOKEN=otro-valor-secreto\nPORT=3000\n")

	c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/compartir", "")
	if c != 200 {
		t.Fatalf("compartir: %d %s", c, cuerpo)
	}
	r := decodificar[app.RespuestaCompartir](t, cuerpo)
	if r.Proveedor != "kip" || r.Enlace != "https://kip.example.com/s/abc123#"+claveEnlace || r.MaxLecturas != 1 ||
		!reflect.DeepEqual(r.Variables, []string{"DB_URL", "TOKEN"}) || !r.Caduca.Equal(time.Date(2026, 10, 14, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("respuesta: %+v", r)
	}
	if strings.Contains(cuerpo, valorSecreto) {
		t.Errorf("la respuesta lleva un valor: %s", cuerpo)
	}
	// El preset: una lectura, un día; sin PORT (lo fija amnesia).
	if len(k.compartidas) != 1 || k.opciones[0].TTL != 24*time.Hour || k.opciones[0].MaxLecturas != 1 ||
		!reflect.DeepEqual(k.compartidas[0], map[string]string{"DB_URL": valorSecreto, "TOKEN": "otro-valor-secreto"}) {
		t.Errorf("a kip llegó: %+v %+v", k.compartidas, k.opciones)
	}

	// El enlace se recuerda sin su fragmento; la bitácora anota qué se compartió, sin la clave.
	est := ms.estado()
	if len(est.Compartidos) != 1 || est.Compartidos[0].Enlace != "https://kip.example.com/s/abc123" ||
		!reflect.DeepEqual(est.Compartidos[0].Variables, []string{"DB_URL", "TOKEN"}) || est.Compartidos[0].Tarjeta != "PER-001" {
		t.Errorf("compartidos: %+v", est.Compartidos)
	}
	todo := ms.todoLoQueQuedo()
	for _, malo := range []string{claveEnlace, "#" + claveEnlace, valorSecreto, "otro-valor-secreto"} {
		if strings.Contains(todo, malo) {
			t.Errorf("quedó escrito %q en la bitácora, los logs o el disco", malo)
		}
	}
	tj, _ := ms.hub.Tarjeta("per", "PER-001")
	if n := len(tj.Bitacora); n == 0 || !strings.Contains(tj.Bitacora[n-1].Texto, "https://kip.example.com/s/abc123") ||
		!strings.Contains(tj.Bitacora[n-1].Texto, "DB_URL, TOKEN") || !strings.Contains(tj.Bitacora[n-1].Texto, "2 variables") {
		t.Errorf("bitácora: %+v", tj.Bitacora)
	}
	// El archivo de enlaces es privado.
	var privado bool
	_ = filepath.Walk(ms.dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() && fi.Mode().Perm() == 0o600 {
			privado = true
		}
		return nil
	})
	if !privado {
		t.Error("los enlaces recordados van con permisos 0600")
	}
}

func TestSecretosCompartirConOpcionesYSeleccion(t *testing.T) {
	k := nuevoKip()
	ms := montarSecretosPrueba(t, integraciones.Config{Secretos: integraciones.Secretos{Compartir: integraciones.Origen{Proveedor: "kip"}}}, k)
	ms.env("A=1\nB=2\nC=3\n")
	c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/compartir", `{"variables":["C","A"],"ttl_s":3600,"max_lecturas":3}`)
	if c != 200 {
		t.Fatalf("%d %s", c, cuerpo)
	}
	r := decodificar[app.RespuestaCompartir](t, cuerpo)
	if r.MaxLecturas != 3 || !reflect.DeepEqual(r.Variables, []string{"A", "C"}) {
		t.Errorf("respuesta: %+v", r)
	}
	if k.opciones[0].TTL != time.Hour || k.opciones[0].MaxLecturas != 3 || !reflect.DeepEqual(k.compartidas[0], map[string]string{"A": "1", "C": "3"}) {
		t.Errorf("a kip llegó: %+v %+v", k.compartidas, k.opciones)
	}
	// Las dos formas de ruta.
	if c, _ := ms.pedirRaw("POST", rutaSecretosTablero+"/compartir", ""); c != 200 {
		t.Errorf("forma /api/tableros: %d", c)
	}
}

func TestSecretosCompartirValidaLaPeticion(t *testing.T) {
	k := nuevoKip()
	ms := montarSecretosPrueba(t, integraciones.Config{Secretos: integraciones.Secretos{Compartir: integraciones.Origen{Proveedor: "kip"}}}, k)
	ms.env("A=1\nPORT=3000\n")
	for nombre, cuerpo := range map[string]string{
		"ttl corto":            `{"ttl_s":5}`,
		"ttl enorme":           `{"ttl_s":99999999}`,
		"ttl negativo":         `{"ttl_s":-1}`,
		"lecturas de más":      `{"max_lecturas":101}`,
		"lecturas negativas":   `{"max_lecturas":-2}`,
		"variable inexistente": `{"variables":["NO_ESTA"]}`,
		"variable de amnesia":  `{"variables":["PORT"]}`,
		"campo desconocido":    `{"comando":"rm -rf /"}`,
		"no es JSON":           `{`,
	} {
		if c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/compartir", cuerpo); c != http.StatusBadRequest {
			t.Errorf("%s: %d %s", nombre, c, cuerpo)
		}
	}
	if len(k.compartidas) != 0 {
		t.Error("una petición inválida no llega al proveedor")
	}
	// Sin variables que compartir: 400.
	ms.env("")
	if c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/compartir", ""); c != http.StatusBadRequest || !strings.Contains(cuerpo, "no hay variables") {
		t.Errorf("sin variables: %d %s", c, cuerpo)
	}
}

func TestSecretosCompartirKipSinInstalar(t *testing.T) {
	k := nuevoKip()
	k.disponible, k.motivo, k.ayuda = false, "kip no está instalado: no está en el PATH", kip.AyudaInstalar("")
	ms := montarSecretosPrueba(t, integraciones.Config{Secretos: integraciones.Secretos{Compartir: integraciones.Origen{Proveedor: "kip"}}}, k)
	ms.env("A=1\n")
	est := ms.estado()
	if est.Compartir.Proveedor != "kip" || !est.Compartir.Configurado || est.Compartir.Disponible ||
		!strings.Contains(est.Compartir.Motivo, "no está instalado") || !strings.Contains(est.Compartir.Ayuda, "kip config set --server") {
		t.Errorf("estado: %+v", est.Compartir)
	}
	c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/compartir", "")
	if c != http.StatusServiceUnavailable || !strings.Contains(cuerpo, "no está instalado") || !strings.Contains(cuerpo, "kip config set --server") {
		t.Errorf("compartir sin kip: %d %s", c, cuerpo)
	}
	if _, err := ms.sec.Compartir(context.Background(), "per", "PER-001", app.PeticionCompartir{}); !errors.Is(err, contratos.ErrNoSoportado) {
		t.Errorf("debe ser ErrNoSoportado: %v", err)
	}
	// Un daemon sin el adaptador lo dice igual.
	ms.kip = nil
	ms.sec = ms.nuevoServicio()
	ms.ents.Secretos = ms.sec
	ms.srv.Close()
	ms.srv = httptest.NewServer(ms.mux())
	if est := ms.estado(); est.Compartir.Disponible || !strings.Contains(est.Compartir.Motivo, "adaptador de kip") {
		t.Errorf("sin adaptador: %+v", est.Compartir)
	}
}

func TestSecretosCompartirFalla(t *testing.T) {
	k := nuevoKip()
	k.errCompartir = errors.New("kip push: salió con código 1: servidor no configurado")
	ms := montarSecretosPrueba(t, integraciones.Config{Secretos: integraciones.Secretos{Compartir: integraciones.Origen{Proveedor: "kip"}}}, k)
	ms.env("A=1\n")
	c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/compartir", "")
	if c != http.StatusBadGateway || !strings.Contains(cuerpo, "servidor no configurado") {
		t.Errorf("%d %s", c, cuerpo)
	}
	if len(ms.estado().Compartidos) != 0 {
		t.Error("lo que falló no se recuerda como compartido")
	}
	// Lo mismo si el .env está roto: no se comparte.
	k.errCompartir = nil
	ms.env("ROTO\n")
	if c, _ := ms.pedirRaw("POST", rutaSecretos+"/compartir", ""); c != http.StatusUnprocessableEntity {
		t.Errorf(".env roto: %d", c)
	}
}

// Con un proveedor por comando para compartir: recibe {variables, ttl_s,
// max_lecturas} y devuelve {link, caduca}; el 64 es «no soportado».
func TestSecretosCompartirPorComando(t *testing.T) {
	guion := `d=$(dirname "$0"); case "$1" in
compartir) cat > "$AMNESIA_DIR_TEST/entrada.json"; printf '{"link":"https://otro.example.com/x/9#%s","caduca":"2026-10-14T10:00:00Z"}' ` + claveEnlace + `;;
*) exit 64;;
esac`
	dirTest := t.TempDir()
	script := filepath.Join(dirTest, "prov.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nAMNESIA_DIR_TEST="+dirTest+"\n"+guion+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ms := montarSecretosPrueba(t, integraciones.Config{Secretos: integraciones.Secretos{Compartir: integraciones.Origen{Comando: integraciones.Comando{script}}}}, nil)
	ms.env("A=" + valorSecreto + "\n")
	c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/compartir", `{"ttl_s":7200,"max_lecturas":2}`)
	if c != 200 {
		t.Fatalf("%d %s", c, cuerpo)
	}
	r := decodificar[app.RespuestaCompartir](t, cuerpo)
	if r.Proveedor != "comando" || r.Enlace != "https://otro.example.com/x/9#"+claveEnlace {
		t.Errorf("respuesta: %+v", r)
	}
	b, _ := os.ReadFile(filepath.Join(dirTest, "entrada.json"))
	var in struct {
		Variables   map[string]string `json:"variables"`
		TTLS        int               `json:"ttl_s"`
		MaxLecturas int               `json:"max_lecturas"`
	}
	if err := json.Unmarshal(b, &in); err != nil || in.TTLS != 7200 || in.MaxLecturas != 2 || in.Variables["A"] != valorSecreto {
		t.Errorf("entrada del proveedor: %s (%v)", b, err)
	}
	if strings.Contains(ms.todoLoQueQuedo(), claveEnlace) {
		t.Error("la clave quedó escrita")
	}
	// Importar no está configurado para un comando de compartir: no hereda.
	if c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"https://x/s/a#b"}`); c != http.StatusServiceUnavailable {
		t.Errorf("importar sin traer: %d %s", c, cuerpo)
	}
}

// ---------------------------------------------------------------- importar

func configKip() integraciones.Config {
	return integraciones.Config{Secretos: integraciones.Secretos{Compartir: integraciones.Origen{Proveedor: "kip"}}}
}

func TestSecretosImportarMuestraElDiffYConfirma(t *testing.T) {
	k := nuevoKip()
	k.traer = map[string]string{"B": "nuevo-" + valorSecreto, "C": "3", "A": "1", "PORT": "9999"}
	ms := montarSecretosPrueba(t, configKip(), k)
	ms.env("# mío\nA=1\nB=viejo\nSOLO=local\n")
	enlace := "https://kip.example.com/s/zzz#" + claveEnlace

	// Sin aplicar: el diff, y el .env sigue igual.
	c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"`+enlace+`"}`)
	if c != 200 {
		t.Fatalf("importar: %d %s", c, cuerpo)
	}
	for _, malo := range []string{valorSecreto, claveEnlace, "viejo"} {
		if strings.Contains(cuerpo, malo) {
			t.Errorf("la respuesta lleva %q: %s", malo, cuerpo)
		}
	}
	r := decodificar[app.RespuestaImportar](t, cuerpo)
	d := r.Diferencia
	if r.Aplicado || r.Pendiente == "" || r.Proveedor != "kip" ||
		!reflect.DeepEqual(d.Nuevas, []string{"C"}) || !reflect.DeepEqual(d.Cambiadas, []string{"B"}) ||
		!reflect.DeepEqual(d.Iguales, []string{"A"}) || !reflect.DeepEqual(d.SoloLocales, []string{"SOLO"}) {
		t.Errorf("respuesta: %+v", r)
	}
	if got := ms.leerEnv(); got != "# mío\nA=1\nB=viejo\nSOLO=local\n" {
		t.Errorf("el .env no debía cambiar: %q", got)
	}
	if k.traidos != 1 || k.enlaces[0] != enlace {
		t.Errorf("kip recibió: %d %v", k.traidos, k.enlaces)
	}

	// Confirmar: se escribe, sin volver a gastar el enlace.
	c, cuerpo = ms.pedirRaw("POST", rutaSecretos+"/importar", `{"pendiente":"`+r.Pendiente+`"}`)
	if c != 200 {
		t.Fatalf("confirmar: %d %s", c, cuerpo)
	}
	r2 := decodificar[app.RespuestaImportar](t, cuerpo)
	if !r2.Aplicado || r2.Pendiente != "" || !reflect.DeepEqual(r2.Diferencia.Nuevas, []string{"C"}) {
		t.Errorf("confirmación: %+v", r2)
	}
	if got := ms.leerEnv(); got != "# mío\nA=1\nB=nuevo-"+valorSecreto+"\nSOLO=local\nC=3\n" {
		t.Errorf("el .env quedó: %q", got)
	}
	if k.traidos != 1 {
		t.Errorf("confirmar no vuelve a traer el enlace: %d", k.traidos)
	}
	// Una confirmación vale una vez.
	if c, _ := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"pendiente":"`+r.Pendiente+`"}`); c != http.StatusNotFound {
		t.Errorf("segunda confirmación: %d", c)
	}

	// Bitácora: qué se importó por nombre, sin valores ni enlace.
	todo := ms.todoLoQueQuedo()
	for _, malo := range []string{valorSecreto, claveEnlace, "kip.example.com/s/zzz"} {
		if strings.Contains(todo, malo) {
			t.Errorf("quedó escrito %q", malo)
		}
	}
	tj, _ := ms.hub.Tarjeta("per", "PER-001")
	if n := len(tj.Bitacora); n == 0 || !strings.Contains(tj.Bitacora[n-1].Texto, "1 nueva (C), 1 cambiada (B), 1 igual") {
		t.Errorf("bitácora: %+v", tj.Bitacora)
	}
	// Lo importado llega al próximo proceso del entorno: el valor importado llega de verdad al proceso (B cambió, C es nueva), junto a lo local.
	ms.manifiesto(manifiesto.Manifiesto{
		Nivel:   manifiesto.NivelProceso,
		Comando: `sh -c 'echo "b=[$B] c=[$C] a=[$A] solo=[$SOLO]"; exec sleep 300'`,
	})
	ms.up()
	esperarEnArchivo(t, filepath.Join(ms.dirEstado(), "proceso.log"), "b=[nuevo-"+valorSecreto+"] c=[3] a=[1] solo=[local]")
	if est := ms.estado(); !reflect.DeepEqual(est.Variables, []string{"A", "B", "C", "SOLO"}) {
		t.Errorf("variables: %+v", est.Variables)
	}
}

func TestSecretosImportarAplicandoDeUna(t *testing.T) {
	k := nuevoKip()
	k.traer = map[string]string{"NUEVA": "x y", "OTRA": "2"}
	ms := montarSecretosPrueba(t, configKip(), k)
	// Sin .env previo: se crea privado.
	c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"https://kip.example.com/s/a#k","aplicar":true}`)
	if c != 200 {
		t.Fatalf("%d %s", c, cuerpo)
	}
	r := decodificar[app.RespuestaImportar](t, cuerpo)
	if !r.Aplicado || r.Pendiente != "" || !reflect.DeepEqual(r.Diferencia.Nuevas, []string{"NUEVA", "OTRA"}) {
		t.Errorf("respuesta: %+v", r)
	}
	if got := ms.leerEnv(); got != "NUEVA=\"x y\"\nOTRA=2\n" {
		t.Errorf(".env: %q", got)
	}
	if fi, err := os.Stat(filepath.Join(ms.raiz, ".env")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("el .env nuevo es privado: %v %v", fi, err)
	}
}

func TestSecretosImportarSinCambiosNoEscribeNiDejaPendiente(t *testing.T) {
	k := nuevoKip()
	k.traer = map[string]string{"A": "1"}
	ms := montarSecretosPrueba(t, configKip(), k)
	ms.env("A=1\nOTRA=2 # nota\n")
	for _, aplicar := range []string{"false", "true"} {
		c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"https://kip.example.com/s/a#k","aplicar":`+aplicar+`}`)
		r := decodificar[app.RespuestaImportar](t, cuerpo)
		if c != 200 || r.Aplicado || r.Pendiente != "" || !reflect.DeepEqual(r.Diferencia.Iguales, []string{"A"}) {
			t.Errorf("aplicar=%s: %d %+v", aplicar, c, r)
		}
	}
	if got := ms.leerEnv(); got != "A=1\nOTRA=2 # nota\n" {
		t.Errorf("el .env no debía tocarse: %q", got)
	}
}

func TestSecretosImportarCaducaLoPendiente(t *testing.T) {
	k := nuevoKip()
	k.traer = map[string]string{"B": "2"}
	ms := montarSecretosPrueba(t, configKip(), k)
	_, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"https://kip.example.com/s/a#k"}`)
	r := decodificar[app.RespuestaImportar](t, cuerpo)
	if r.Pendiente == "" || !r.PendienteCaduca.Equal(ms.ahora.Add(10*time.Minute)) {
		t.Fatalf("respuesta: %+v", r)
	}
	ms.ahora = ms.ahora.Add(11 * time.Minute)
	if c, _ := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"pendiente":"`+r.Pendiente+`"}`); c != http.StatusNotFound {
		t.Errorf("lo pendiente caduca: %d", c)
	}
	if ms.leerEnv() != "" {
		t.Error("no se escribe lo caducado")
	}
}

// La confirmación calcula el diff sobre el .env de ahora, no sobre el que se vio.
func TestSecretosConfirmarVeLoQueCambioMientras(t *testing.T) {
	k := nuevoKip()
	k.traer = map[string]string{"B": "2", "C": "3"}
	ms := montarSecretosPrueba(t, configKip(), k)
	ms.env("A=1\n")
	_, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"https://kip.example.com/s/a#k"}`)
	r := decodificar[app.RespuestaImportar](t, cuerpo)
	ms.env("A=1\nB=2\n") // la persona ya añadió B a mano
	_, cuerpo = ms.pedirRaw("POST", rutaSecretos+"/importar", `{"pendiente":"`+r.Pendiente+`"}`)
	r2 := decodificar[app.RespuestaImportar](t, cuerpo)
	if !reflect.DeepEqual(r2.Diferencia.Nuevas, []string{"C"}) || !reflect.DeepEqual(r2.Diferencia.Iguales, []string{"B"}) || !r2.Aplicado {
		t.Errorf("confirmación: %+v", r2)
	}
	if got := ms.leerEnv(); got != "A=1\nB=2\nC=3\n" {
		t.Errorf(".env: %q", got)
	}
}

func TestSecretosImportarValidaLaPeticion(t *testing.T) {
	k := nuevoKip()
	k.traer = map[string]string{"B": "2"}
	ms := montarSecretosPrueba(t, configKip(), k)
	for nombre, cuerpo := range map[string]string{
		"sin cuerpo":         ``,
		"sin enlace":         `{}`,
		"enlace en blanco":   `{"enlace":"  "}`,
		"enlace y pendiente": `{"enlace":"https://x/s/a#b","pendiente":"abc"}`,
		"campo desconocido":  `{"enlace":"https://x/s/a#b","archivo":"/etc/passwd"}`,
		"enlace larguísimo":  `{"enlace":"https://x/` + strings.Repeat("a", 5000) + `"}`,
	} {
		if c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", cuerpo); c != http.StatusBadRequest {
			t.Errorf("%s: %d %s", nombre, c, cuerpo)
		}
	}
	if c, _ := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"pendiente":"no-existe"}`); c != http.StatusNotFound {
		t.Errorf("pendiente inexistente: %d", c)
	}
	if k.traidos != 0 {
		t.Error("una petición inválida no llega al proveedor")
	}
}

func TestSecretosImportarFalla(t *testing.T) {
	k := nuevoKip()
	k.errTraer = errors.New("kip pull: salió con código 1: secreto ya leído")
	ms := montarSecretosPrueba(t, configKip(), k)
	c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"https://kip.example.com/s/a#`+claveEnlace+`"}`)
	if c != http.StatusBadGateway || !strings.Contains(cuerpo, "ya leído") {
		t.Errorf("%d %s", c, cuerpo)
	}
	if strings.Contains(cuerpo, claveEnlace) || strings.Contains(ms.todoLoQueQuedo(), claveEnlace) {
		t.Error("la clave del enlace no debe repetirse en errores ni en logs")
	}
	// Un enlace sin variables no sirve.
	k.errTraer, k.traer = nil, map[string]string{"PORT": "1"}
	if c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"https://kip.example.com/s/a#k"}`); c != http.StatusBadGateway || !strings.Contains(cuerpo, "no trae variables") {
		t.Errorf("sin variables importables: %d %s", c, cuerpo)
	}
	// .env roto: no se escribe encima.
	k.traer = map[string]string{"B": "2"}
	ms.env("ROTO\n")
	if c, _ := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"https://kip.example.com/s/a#k","aplicar":true}`); c != http.StatusUnprocessableEntity {
		t.Errorf(".env roto: %d", c)
	}
	if ms.leerEnv() != "ROTO\n" {
		t.Error("no debe tocar un .env que no entiende")
	}
}

// Con un comando de cargar el .env no se entrega al entorno: importar lo avisa.
func TestSecretosImportarAvisaSiElWorkspaceCargaPorComando(t *testing.T) {
	k := nuevoKip()
	k.traer = map[string]string{"B": "2"}
	cfg := configKip()
	cfg.Secretos.Cargar = integraciones.Origen{Comando: cmdSh(`echo X=1`)}
	ms := montarSecretosPrueba(t, cfg, k)
	_, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"https://kip.example.com/s/a#k","aplicar":true}`)
	r := decodificar[app.RespuestaImportar](t, cuerpo)
	if !r.Aplicado || len(r.Avisos) != 1 || !strings.Contains(r.Avisos[0], "carga sus secretos con un comando") {
		t.Errorf("respuesta: %+v", r)
	}
}

// Traer sin traer configurado usa el kip de compartir; un comando de traer manda.
func TestSecretosImportarPorComando(t *testing.T) {
	guion := `#!/bin/sh
case "$1" in
traer) cat >/dev/null; printf '{"variables":{"DESDE_COMANDO":"1"}}';;
*) exit 64;;
esac
`
	script := filepath.Join(t.TempDir(), "prov.sh")
	if err := os.WriteFile(script, []byte(guion), 0o755); err != nil {
		t.Fatal(err)
	}
	k := nuevoKip()
	k.traer = map[string]string{"DESDE_KIP": "1"}
	cfg := configKip()
	cfg.Secretos.Traer = integraciones.Origen{Comando: integraciones.Comando{script}}
	ms := montarSecretosPrueba(t, cfg, k)
	_, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"https://x.example.com/s/a#k","aplicar":true}`)
	r := decodificar[app.RespuestaImportar](t, cuerpo)
	if r.Proveedor != "comando" || !reflect.DeepEqual(r.Diferencia.Nuevas, []string{"DESDE_COMANDO"}) || k.traidos != 0 {
		t.Errorf("respuesta: %+v (kip traídos: %d)", r, k.traidos)
	}
}

// ------------------------------------------------- de punta a punta con kip

// kipDePrueba es un `kip` que habla el contrato del README de kip («Use kip from scripts»).
const kipDePrueba = `#!/bin/sh
d=$(dirname "$0")
case "$1" in
push)
  cp "$2" "$d/store"
  printf '{"url":"https://kip.example.com/s/id1#` + claveEnlace + `","id":"id1","expires_at":"2026-10-14T10:00:00Z","max_reads":1}\n'
  ;;
pull)
  if [ -f "$d/store" ]; then cat "$d/store"; rm "$d/store"; else echo "secreto ya leído" >&2; exit 1; fi
  ;;
esac
`

// Compartir con kip devuelve un enlace, la bitácora no lleva la clave, e
// importarlo en otro workspace trae las variables con su diff.
func TestSecretosConElBinarioDeKip(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "kip")
	if err := os.WriteFile(bin, []byte(kipDePrueba), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := integraciones.Config{Secretos: integraciones.Secretos{Compartir: integraciones.Origen{Proveedor: "kip", Ruta: bin}}}
	ad := kip.Nuevo(kip.Config{})
	ms := montarSecretosPrueba(t, cfg, nil)
	ms.kip = func(ruta string) app.SecretosPreset { return ad.Secretos(ruta) }
	ms.sec = ms.nuevoServicio()
	ms.ents.Secretos = ms.sec
	ms.srv.Close()
	ms.srv = httptest.NewServer(ms.mux())
	ms.env("API_KEY=" + valorSecreto + "\nOTRA=con espacios\n")

	est := ms.estado()
	if !est.Compartir.Disponible || est.Compartir.Proveedor != "kip" || !est.Importar.Disponible {
		t.Fatalf("estado: %+v", est)
	}
	c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/compartir", "")
	if c != 200 {
		t.Fatalf("compartir: %d %s", c, cuerpo)
	}
	r := decodificar[app.RespuestaCompartir](t, cuerpo)
	if r.Enlace != "https://kip.example.com/s/id1#"+claveEnlace {
		t.Fatalf("enlace: %q", r.Enlace)
	}
	if strings.Contains(ms.todoLoQueQuedo(), claveEnlace) || strings.Contains(ms.todoLoQueQuedo(), valorSecreto) {
		t.Error("la clave o un valor quedó escrito")
	}

	// El otro lado: un .env vacío recibe lo compartido.
	ms.env("SOLO=mio\n")
	c, cuerpo = ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"`+r.Enlace+`","aplicar":true}`)
	if c != 200 {
		t.Fatalf("importar: %d %s", c, cuerpo)
	}
	ri := decodificar[app.RespuestaImportar](t, cuerpo)
	if !ri.Aplicado || !reflect.DeepEqual(ri.Diferencia.Nuevas, []string{"API_KEY", "OTRA"}) || !reflect.DeepEqual(ri.Diferencia.SoloLocales, []string{"SOLO"}) {
		t.Errorf("importar: %+v", ri)
	}
	if got := ms.leerEnv(); got != "SOLO=mio\nAPI_KEY="+valorSecreto+"\nOTRA=\"con espacios\"\n" {
		t.Errorf(".env: %q", got)
	}
	// El enlace era de una lectura: no se puede importar dos veces.
	if c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"`+r.Enlace+`","aplicar":true}`); c != http.StatusBadGateway || strings.Contains(cuerpo, claveEnlace) {
		t.Errorf("segunda lectura: %d %s", c, cuerpo)
	}
}

// Sin kip en el PATH, compartir es ErrNoSoportado explicado, con el adaptador real.
func TestSecretosSinElBinarioDeKip(t *testing.T) {
	ad := kip.Nuevo(kip.Config{Buscar: func(string) (string, error) { return "", exec.ErrNotFound }})
	ms := montarSecretosPrueba(t, configKip(), nil)
	ms.kip = func(ruta string) app.SecretosPreset { return ad.Secretos(ruta) }
	ms.sec = ms.nuevoServicio()
	ms.srv.Close()
	ms.srv = httptest.NewServer(ms.mux())
	ms.env("A=1\n")
	c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/compartir", "")
	if c != http.StatusServiceUnavailable || !strings.Contains(cuerpo, "no está instalado") || !strings.Contains(cuerpo, "kip config set --server") {
		t.Errorf("%d %s", c, cuerpo)
	}
	if _, err := ms.sec.Compartir(context.Background(), "per", "PER-001", app.PeticionCompartir{}); !errors.Is(err, contratos.ErrNoSoportado) {
		t.Errorf("Compartir: %v", err)
	}
}

func TestSecretosTarjetaInexistente(t *testing.T) {
	ms := montarSecretosPrueba(t, configKip(), nuevoKip())
	for _, c := range []struct{ metodo, ruta, cuerpo string }{
		{"GET", "/api/tarjetas/per/NO-001/entorno/secretos", ""},
		{"POST", "/api/tarjetas/per/NO-001/entorno/secretos/compartir", ""},
		{"POST", "/api/tarjetas/per/NO-001/entorno/secretos/importar", `{"enlace":"https://x/s/a#b"}`},
		{"GET", "/api/tarjetas/nada/PER-001/entorno/secretos", ""},
	} {
		if got, cuerpo := ms.pedirRaw(c.metodo, c.ruta, c.cuerpo); got != http.StatusNotFound {
			t.Errorf("%s %s: %d %s", c.metodo, c.ruta, got, cuerpo)
		}
	}
}

// ---------------------------------------------------------------- hallazgos de la revisión (de-6)

// El plazo agotado de un proveedor sale como 504, venga de un comando (ErrTimeout)
// o de kip (context.DeadlineExceeded); un fallo cualquiera del proveedor sigue siendo 502.
func TestCodigoSecretosPlazoAgotadoEs504(t *testing.T) {
	for nombre, c := range map[string]struct {
		err  error
		want int
	}{
		"plazo del contexto":    {fmt.Errorf("%w: kip compartir: %w", app.ErrSecretosProveedor, context.DeadlineExceeded), http.StatusGatewayTimeout},
		"plazo de un comando":   {fmt.Errorf("%w: %w (1s)", app.ErrSecretosProveedor, proveedor.ErrTimeout), http.StatusGatewayTimeout},
		"fallo del proveedor":   {fmt.Errorf("%w: salió con código 3", app.ErrSecretosProveedor), http.StatusBadGateway},
		"cancelado, no plazo":   {fmt.Errorf("%w: %w", app.ErrSecretosProveedor, context.Canceled), http.StatusBadGateway},
		"sin proveedor (503)":   {fmt.Errorf("%w: nada", app.ErrSecretosNoDisponible), http.StatusServiceUnavailable},
		"pendiente inexistente": {app.ErrSecretosPendiente, http.StatusNotFound},
	} {
		if got := codigoSecretos(c.err); got != c.want {
			t.Errorf("%s: %d, quería %d", nombre, got, c.want)
		}
	}
}

// De punta a punta: un comando de compartir que tarda más que su timeout_s da 504.
func TestSecretosCompartirConComandoLentoEs504(t *testing.T) {
	ms := montarSecretosPrueba(t, integraciones.Config{Secretos: integraciones.Secretos{
		Compartir: integraciones.Origen{Comando: cmdSh(`sleep 30`), TimeoutS: 1},
	}}, nil)
	ms.env("A=1\n")
	c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/compartir", "")
	if c != http.StatusGatewayTimeout || !strings.Contains(cuerpo, "tiempo máximo") {
		t.Errorf("compartir con un comando lento: %d %s", c, cuerpo)
	}
}

// Una confirmación que falla (el .env se rompió o pasó a ser un enlace simbólico)
// no gasta la importación: arreglado el .env se puede confirmar el mismo
// identificador sin volver a pedir el enlace (uno de una lectura ya no existe).
func TestSecretosConfirmarFallidoNoPierdeLaImportacion(t *testing.T) {
	for nombre, romper := range map[string]func(ms *mundoSecretos){
		"el .env no se entiende": func(ms *mundoSecretos) { ms.env("A=1\nROTA=\"sin cerrar\n") },
		"el .env es un enlace simbólico": func(ms *mundoSecretos) {
			destino := filepath.Join(ms.t.TempDir(), "otro.env")
			if err := os.WriteFile(destino, []byte("A=1\n"), 0o600); err != nil {
				ms.t.Fatal(err)
			}
			ruta := filepath.Join(ms.raiz, ".env")
			_ = os.Remove(ruta)
			if err := os.Symlink(destino, ruta); err != nil {
				ms.t.Fatal(err)
			}
		},
	} {
		t.Run(nombre, func(t *testing.T) {
			k := nuevoKip()
			k.traer = map[string]string{"B": "2"}
			ms := montarSecretosPrueba(t, configKip(), k)
			ms.env("A=1\n")
			_, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"https://kip.example.com/s/a#k"}`)
			r := decodificar[app.RespuestaImportar](t, cuerpo)
			if r.Pendiente == "" {
				t.Fatalf("sin pendiente: %s", cuerpo)
			}
			romper(ms)
			if c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"pendiente":"`+r.Pendiente+`"}`); c != http.StatusUnprocessableEntity {
				t.Fatalf("confirmar con el .env roto: %d %s", c, cuerpo)
			}
			// La persona lo arregla.
			_ = os.Remove(filepath.Join(ms.raiz, ".env"))
			ms.env("A=1\n")
			c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"pendiente":"`+r.Pendiente+`"}`)
			if c != 200 || !decodificar[app.RespuestaImportar](t, cuerpo).Aplicado {
				t.Fatalf("la importación se perdió: %d %s", c, cuerpo)
			}
			if got := ms.leerEnv(); got != "A=1\nB=2\n" {
				t.Errorf(".env: %q", got)
			}
			if k.traidos != 1 {
				t.Errorf("no se vuelve a gastar el enlace: %d", k.traidos)
			}
		})
	}
}

// Confirmar desde otra tarjeta es un 404 que no gasta la importación de la tarjeta que la pidió.
func TestSecretosConfirmarDeOtraTarjetaNoGastaLaPendiente(t *testing.T) {
	k := nuevoKip()
	k.traer = map[string]string{"B": "2"}
	ms := montarSecretosPrueba(t, configKip(), k)
	ms.env("A=1\n")
	if _, err := ms.tr.Svc.CrearTarjeta(context.Background(), "per", domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}, app.NuevaTarjeta{Titulo: "otra"}); err != nil {
		t.Fatal(err)
	}
	_, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"https://kip.example.com/s/a#k"}`)
	r := decodificar[app.RespuestaImportar](t, cuerpo)
	otra := "/api/tarjetas/per/PER-002/entorno/secretos/importar"
	if c, cuerpo := ms.pedirRaw("POST", otra, `{"pendiente":"`+r.Pendiente+`"}`); c != http.StatusNotFound {
		t.Fatalf("confirmar desde otra tarjeta: %d %s", c, cuerpo)
	}
	if ms.leerEnv() != "A=1\n" {
		t.Errorf("la otra tarjeta no debía escribir: %q", ms.leerEnv())
	}
	if c, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"pendiente":"`+r.Pendiente+`"}`); c != 200 {
		t.Errorf("la tarjeta dueña pierde su pendiente: %d %s", c, cuerpo)
	}
}

// Una confirmación sigue valiendo una vez aunque lleguen varias a la vez.
func TestSecretosConfirmacionesConcurrentesAplicanUna(t *testing.T) {
	k := nuevoKip()
	k.traer = map[string]string{"B": "2"}
	ms := montarSecretosPrueba(t, configKip(), k)
	ms.env("A=1\n")
	_, cuerpo := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"enlace":"https://kip.example.com/s/a#k"}`)
	r := decodificar[app.RespuestaImportar](t, cuerpo)
	const n = 8
	codigos := make(chan int, n)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, _ := ms.pedirRaw("POST", rutaSecretos+"/importar", `{"pendiente":"`+r.Pendiente+`"}`)
			codigos <- c
		}()
	}
	wg.Wait()
	close(codigos)
	cuenta := map[int]int{}
	for c := range codigos {
		cuenta[c]++
	}
	if cuenta[200] != 1 || cuenta[404] != n-1 {
		t.Errorf("códigos: %v", cuenta)
	}
	if got := ms.leerEnv(); got != "A=1\nB=2\n" {
		t.Errorf(".env: %q", got)
	}
}
