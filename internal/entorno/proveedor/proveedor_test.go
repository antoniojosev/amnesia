//go:build unix

package proveedor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/integraciones"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

const rutaEjemplo = "testdata/proveedor.sh"

// ejemplo devuelve el proveedor de testdata/proveedor.sh con un entorno
// base mínimo más extra.
func ejemplo(t *testing.T, extra ...string) Proveedor {
	t.Helper()
	ruta, err := filepath.Abs(rutaEjemplo)
	if err != nil {
		t.Fatal(err)
	}
	return Proveedor{Comando: []string{ruta}, Entorno: append(workspace.EntornoMinimo(nil), extra...), Timeout: 10 * time.Second}
}

// script escribe un proveedor de prueba en un directorio temporal.
func script(t *testing.T, cuerpo string) Proveedor {
	t.Helper()
	d := t.TempDir()
	ruta := filepath.Join(d, "p.sh")
	if err := os.WriteFile(ruta, []byte("#!/bin/sh\n"+cuerpo), 0o700); err != nil {
		t.Fatal(err)
	}
	return Proveedor{Comando: []string{ruta}, Timeout: 10 * time.Second}
}

func TestEjemploCargarEnJSON(t *testing.T) {
	s := &Secretos{CargarCon: ptr(ejemplo(t))}
	vars, err := s.Cargar(context.Background(), contratos.Workspace{Nombre: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if vars["API_URL"] != "https://api.example.test" || vars["TOKEN"] != "abc 123" || vars["WORKSPACE"] != "demo" {
		t.Fatalf("variables inesperadas: %v", vars)
	}
}

func TestEjemploCargarEnTextoKV(t *testing.T) {
	s := &Secretos{CargarCon: ptr(ejemplo(t, "EJEMPLO_FORMATO=env"))}
	vars, err := s.Cargar(context.Background(), contratos.Workspace{Nombre: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if vars["API_URL"] != "https://api.example.test" || vars["TOKEN"] != "abc 123" || vars["WORKSPACE"] != "demo" || len(vars) != 3 {
		t.Fatalf("variables inesperadas: %v", vars)
	}
}

func TestEjemploCompartirYTraer(t *testing.T) {
	p := ptr(ejemplo(t))
	s := &Secretos{CompartirCon: p, TraerCon: p}
	l, err := s.Compartir(context.Background(), map[string]string{"A": "1"}, contratos.OpcionesCompartir{TTL: time.Hour, MaxLecturas: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(l.URL, "https://share.example.test/s/") || l.Caduca.Year() != 2030 {
		t.Fatalf("link inesperado: %+v", l)
	}
	vars, err := s.Traer(context.Background(), l.URL)
	if err != nil || vars["API_URL"] != "https://api.example.test" {
		t.Fatalf("traer: %v %v", vars, err)
	}
}

func TestEjemploErrores(t *testing.T) {
	e := &Errores{Proveedor: ejemplo(t)}
	en := domain.Entorno{Slug: "nub-144", Workspace: "demo", Repo: "api"}
	pr, err := e.Proyecto(context.Background(), en)
	if err != nil {
		t.Fatal(err)
	}
	if pr.ID != "p-nub-144" || pr.DSN == "" || !strings.HasSuffix(pr.Panel, "/nub-144") {
		t.Fatalf("proyecto inesperado: %+v", pr)
	}
	r, err := e.Resumen(context.Background(), pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.SinResolver != 2 || len(r.Ultimos) != 1 || r.Ultimos[0].Titulo != "panic: boom" || r.Ultimos[0].Veces != 3 || r.Ultimos[0].UltimaVez.Year() != 2030 {
		t.Fatalf("resumen inesperado: %+v", r)
	}
	if err := e.Borrar(context.Background(), pr.ID); err != nil {
		t.Fatal(err)
	}
}

func TestVerboDesconocidoEsNoSoportado(t *testing.T) {
	_, err := ejemplo(t).Invocar(context.Background(), "inventado", Contexto{}, nil)
	if !errors.Is(err, ErrNoSoportado) {
		t.Fatalf("esperaba ErrNoSoportado, llegó %v", err)
	}
	// y el contrato lo ve como ErrNoSoportado de contratos
	s := &Secretos{CompartirCon: ptr(script(t, "cat >/dev/null; exit 64\n"))}
	if _, err := s.Compartir(context.Background(), nil, contratos.OpcionesCompartir{}); !errors.Is(err, contratos.ErrNoSoportado) {
		t.Fatalf("esperaba contratos.ErrNoSoportado, llegó %v", err)
	}
}

func TestOperacionSinProveedorEsNoSoportada(t *testing.T) {
	s := &Secretos{}
	if _, err := s.Cargar(context.Background(), contratos.Workspace{}); !errors.Is(err, contratos.ErrNoSoportado) {
		t.Fatalf("cargar: %v", err)
	}
	if _, err := s.Compartir(context.Background(), nil, contratos.OpcionesCompartir{}); !errors.Is(err, contratos.ErrNoSoportado) {
		t.Fatalf("compartir: %v", err)
	}
	if _, err := s.Traer(context.Background(), "x"); !errors.Is(err, contratos.ErrNoSoportado) {
		t.Fatalf("traer: %v", err)
	}
}

func TestEntradaLlegaPorStdinYVerboComoArgumento(t *testing.T) {
	p := script(t, `printf '{"verbo":"%s","entrada":%s}' "$1" "$(cat)"`+"\n")
	var out struct {
		Verbo   string         `json:"verbo"`
		Entrada map[string]any `json:"entrada"`
	}
	err := p.InvocarJSON(context.Background(), "demo", Contexto{}, map[string]any{"a": 1, "b": "dos"}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if out.Verbo != "demo" || out.Entrada["a"] != float64(1) || out.Entrada["b"] != "dos" {
		t.Fatalf("salida inesperada: %+v", out)
	}
	// sin entrada, el proveedor recibe un objeto vacío
	b, err := p.Invocar(context.Background(), "demo", Contexto{}, nil)
	if err != nil || !strings.Contains(string(b), `"entrada":{}`) {
		t.Fatalf("sin entrada: %s %v", b, err)
	}
}

func TestEntornoDelProveedorEsMinimoMasAmnesia(t *testing.T) {
	t.Setenv("SECRETO_DEL_DAEMON", "no-debe-llegar")
	p := script(t, `env`+"\n")
	b, err := p.Invocar(context.Background(), "x", Contexto{
		Workspace: "ws", Tarjeta: "NUB-144", Entorno: "nub-144", Worktree: "/tmp/wt", URL: "http://nub-144.localhost:9810",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	env := string(b)
	if strings.Contains(env, "SECRETO_DEL_DAEMON") {
		t.Fatal("el proveedor heredó el entorno del daemon")
	}
	for _, quiero := range []string{
		"AMNESIA_WORKSPACE=ws", "AMNESIA_CARD=NUB-144", "AMNESIA_ENV=nub-144",
		"AMNESIA_WORKTREE=/tmp/wt", "AMNESIA_URL=http://nub-144.localhost:9810",
	} {
		if !strings.Contains(env, quiero+"\n") {
			t.Errorf("falta %s en el entorno:\n%s", quiero, env)
		}
	}
	// aun sin datos, las cinco variables existen
	b, _ = p.Invocar(context.Background(), "x", Contexto{}, nil)
	if !strings.Contains(string(b), "AMNESIA_URL=\n") || !strings.Contains(string(b), "AMNESIA_CARD=\n") {
		t.Fatalf("las variables sin dato deben definirse vacías:\n%s", b)
	}
}

func TestEntornoBaseDelLlamadorSePrefiere(t *testing.T) {
	p := script(t, `env`+"\n")
	p.Entorno = []string{"PATH=/usr/bin:/bin", "AMNESIA_URL=pisada", "DEL_WORKSPACE=si"}
	b, err := p.Invocar(context.Background(), "x", Contexto{URL: "http://app"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "DEL_WORKSPACE=si\n") || !strings.Contains(string(b), "AMNESIA_URL=http://app\n") || strings.Contains(string(b), "pisada") {
		t.Fatalf("entorno inesperado:\n%s", b)
	}
}

func TestSalidaDistintaDeCeroLlevaStderr(t *testing.T) {
	p := script(t, "echo 'no hay conexión con la API' >&2\nexit 3\n")
	_, err := p.Invocar(context.Background(), "x", Contexto{}, nil)
	if err == nil || !strings.Contains(err.Error(), "código 3") || !strings.Contains(err.Error(), "no hay conexión con la API") {
		t.Fatalf("error inesperado: %v", err)
	}
	if errors.Is(err, ErrNoSoportado) || errors.Is(err, ErrTimeout) {
		t.Fatal("un código 3 es un error común")
	}
}

// stderr guarda la cola, no el principio: un proveedor que escribe muchos logs y
// al final el error debe verlo citado (el error incluye «su cola»).
func TestErrorCitaLaColaDeStderrAunqueHayaMuchosLogs(t *testing.T) {
	p := script(t, "i=0\nwhile [ $i -lt 2000 ]; do echo \"log de arranque numero $i con relleno para pasar de 16 KiB\" >&2; i=$((i+1)); done\necho ERROR_FINAL_REAL >&2\nexit 2\n")
	_, err := p.Invocar(context.Background(), "x", Contexto{}, nil)
	if err == nil || !strings.Contains(err.Error(), "código 2") || !strings.Contains(err.Error(), "ERROR_FINAL_REAL") {
		t.Fatalf("el error debe citar el final de stderr: %v", err)
	}
	if strings.Contains(err.Error(), "numero 0 ") {
		t.Fatalf("no debe citar el principio de stderr: %v", err)
	}
}

func TestColaBufferGuardaLosUltimosBytes(t *testing.T) {
	b := colaBuffer{max: 8}
	for _, trozo := range []string{"abc", "defg", "hijklmnopq", "r", "stu"} {
		if n, err := b.Write([]byte(trozo)); n != len(trozo) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", trozo, n, err)
		}
	}
	if got := b.String(); got != "nopqrstu" {
		t.Fatalf("cola = %q", got)
	}
	// Un trozo mayor que el tope entra recortado por delante.
	b.Write([]byte("0123456789"))
	if got := b.String(); got != "23456789" {
		t.Fatalf("cola = %q", got)
	}
}

// Un proveedor que sale bien pero deja un hijo en segundo plano con stdout
// heredado no pierde su respuesta ni deja huérfano al hijo.
func TestSalidaCeroConNietoVivoAceptaLaSalidaYMataElGrupo(t *testing.T) {
	marca := filepath.Join(t.TempDir(), "nieto-vivo")
	p := script(t, "(while :; do date +%s%N >> '"+marca+"'; sleep 0.05; done) &\nprintf '{\"ok\":true}'\n")
	ini := time.Now()
	var out struct{ OK bool }
	if err := p.InvocarJSON(context.Background(), "x", Contexto{}, nil, &out); err != nil || !out.OK {
		t.Fatalf("la salida válida con código 0 debe aceptarse: %+v %v", out, err)
	}
	if dur := time.Since(ini); dur > 8*time.Second {
		t.Fatalf("tardó %s", dur)
	}
	time.Sleep(200 * time.Millisecond)
	a, _ := os.Stat(marca)
	time.Sleep(300 * time.Millisecond)
	b, _ := os.Stat(marca)
	if a == nil || b == nil || a.Size() != b.Size() {
		t.Fatal("el nieto sigue vivo tras terminar el proveedor")
	}
}

// Con código distinto de cero y un nieto vivo el error sigue siendo el del código.
func TestSalidaNoCeroConNietoVivoSigueSiendoElErrorDelCodigo(t *testing.T) {
	marca := filepath.Join(t.TempDir(), "nieto-vivo")
	p := script(t, "(while :; do date +%s%N >> '"+marca+"'; sleep 0.05; done) &\necho falló >&2\nexit 3\n")
	_, err := p.Invocar(context.Background(), "x", Contexto{}, nil)
	if err == nil || !strings.Contains(err.Error(), "código 3") {
		t.Fatalf("error inesperado: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	a, _ := os.Stat(marca)
	time.Sleep(300 * time.Millisecond)
	b, _ := os.Stat(marca)
	if a == nil || b == nil || a.Size() != b.Size() {
		t.Fatal("el nieto sigue vivo tras fallar el proveedor")
	}
}

func TestTimeoutMataElGrupoDeProcesos(t *testing.T) {
	d := t.TempDir()
	marca := filepath.Join(d, "nieto-vivo")
	// El nieto sigue escribiendo mientras viva; el padre espera.
	p := script(t, "(while :; do date +%s%N >> '"+marca+"'; sleep 0.05; done) &\nwait\n")
	p.Timeout = 300 * time.Millisecond
	ini := time.Now()
	_, err := p.Invocar(context.Background(), "x", Contexto{}, nil)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("esperaba ErrTimeout, llegó %v", err)
	}
	if dur := time.Since(ini); dur > 5*time.Second {
		t.Fatalf("tardó %s en cortar", dur)
	}
	// Tras matar el grupo, la marca deja de crecer.
	time.Sleep(200 * time.Millisecond)
	a, _ := os.Stat(marca)
	time.Sleep(300 * time.Millisecond)
	b, _ := os.Stat(marca)
	if a == nil || b == nil || a.Size() != b.Size() {
		t.Fatalf("el nieto sigue vivo tras el timeout")
	}
}

func TestCancelarElContexto(t *testing.T) {
	p := script(t, "sleep 30\n")
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	_, err := p.Invocar(ctx, "x", Contexto{}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("esperaba context.Canceled, llegó %v", err)
	}
}

func TestProgramaInexistente(t *testing.T) {
	p := Proveedor{Comando: []string{"amnesia-proveedor-que-no-existe"}}
	_, err := p.Invocar(context.Background(), "x", Contexto{}, nil)
	if err == nil || !strings.Contains(err.Error(), "no se encontró el programa") {
		t.Fatalf("error inesperado: %v", err)
	}
}

func TestRutaRelativaSeResuelveDesdeDir(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "p.sh"), []byte("#!/bin/sh\nprintf '{\"ok\":true}'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	p := Proveedor{Comando: []string{"./p.sh"}, Dir: d}
	var out struct{ OK bool }
	if err := p.InvocarJSON(context.Background(), "x", Contexto{}, nil, &out); err != nil || !out.OK {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestVerbosInvalidosSeRechazan(t *testing.T) {
	p := script(t, "echo '{}'\n")
	for _, v := range []string{"", "-rf", "dos palabras", "a\nb"} {
		if _, err := p.Invocar(context.Background(), v, Contexto{}, nil); err == nil {
			t.Errorf("el verbo %q debió rechazarse", v)
		}
	}
	if _, err := (Proveedor{}).Invocar(context.Background(), "x", Contexto{}, nil); err == nil {
		t.Error("un proveedor sin comando debe fallar")
	}
}

func TestSalidaEnormeSeRechaza(t *testing.T) {
	p := script(t, "head -c 5000000 /dev/zero | tr '\\0' 'a'\n")
	_, err := p.Invocar(context.Background(), "x", Contexto{}, nil)
	if err == nil || !strings.Contains(err.Error(), "la salida pasa de") {
		t.Fatalf("error inesperado: %v", err)
	}
}

// Un error de formato dice qué falló, nunca el contenido: puede ser un secreto.
func TestLosErroresNoCitanLaSalida(t *testing.T) {
	const secreto = "SUPERSECRETO-123"
	casos := map[string]string{
		"json roto":       "printf '{\"variables\":{\"TOKEN\":\"" + secreto + "\"'\n",
		"tipo erróneo":    "printf '{\"variables\":{\"TOKEN\":12345}}'\n",
		"nombre inválido": "printf '{\"variables\":{\"MAL NOMBRE\":\"" + secreto + "\"}}'\n",
		"línea sin =":     "printf 'esto-no-es-kv-" + secreto + "\\n'\n",
		"comilla abierta": "printf 'A=\"" + secreto + "\\n'\n",
		"sin variables":   "printf '{\"otro\":\"" + secreto + "\"}'\n",
	}
	for nombre, cuerpo := range casos {
		s := &Secretos{CargarCon: ptr(script(t, cuerpo))}
		_, err := s.Cargar(context.Background(), contratos.Workspace{Nombre: "w"})
		if err == nil {
			t.Errorf("%s: esperaba error", nombre)
			continue
		}
		if strings.Contains(err.Error(), secreto) {
			t.Errorf("%s: el error cita la salida del proveedor: %v", nombre, err)
		}
	}
}

func TestDesdeOrigenYConfig(t *testing.T) {
	if DesdeOrigen(integraciones.Origen{Proveedor: "kip"}, "", nil) != nil {
		t.Fatal("un preset no es un comando")
	}
	o := integraciones.Origen{Comando: integraciones.Comando{"./x", "--a"}, TimeoutS: 5}
	p := DesdeOrigen(o, "/dir", nil)
	if p == nil || p.Timeout != 5*time.Second || p.Dir != "/dir" || p.Comando[1] != "--a" {
		t.Fatalf("%+v", p)
	}
	o.Comando[0] = "mutado"
	if p.Comando[0] != "./x" {
		t.Fatal("el proveedor debe copiar el comando")
	}
	if ErroresDe(integraciones.Origen{}, "", nil, Contexto{}) != nil {
		t.Fatal("sin comando no hay adaptador de errores")
	}
	s := SecretosDe(integraciones.Secretos{Cargar: integraciones.Origen{Comando: integraciones.Comando{"x"}}}, "", nil, Contexto{})
	if s.CargarCon == nil || s.CompartirCon != nil || s.TraerCon != nil {
		t.Fatalf("%+v", s)
	}
}

func ptr[T any](v T) *T { return &v }
