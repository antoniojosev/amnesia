package logs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func escribir(t testing.TB, contenido string) string {
	t.Helper()
	ruta := filepath.Join(t.TempDir(), "x.log")
	if err := os.WriteFile(ruta, []byte(contenido), 0o600); err != nil {
		t.Fatal(err)
	}
	return ruta
}

func TestBuscarArchivoLineasYOffsets(t *testing.T) {
	ruta := escribir(t, "uno\nGET /x 500 error\r\ntres\nOtro 500 mas\nsin salto 500")
	res, err := BuscarArchivo(context.Background(), ruta, "api", Consulta{Texto: "500", Sensible: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Coincidencias) != 3 || res.Truncado {
		t.Fatalf("%+v", res)
	}
	quiero := []struct {
		linea  int
		offset int64
		texto  string
		nivel  string
	}{
		{2, 4, "GET /x 500 error", NivelError}, // el \r final no queda en el texto
		{4, 27, "Otro 500 mas", ""},
		{5, 40, "sin salto 500", ""},
	}
	for i, q := range quiero {
		c := res.Coincidencias[i]
		if c.Linea != q.linea || c.Offset != q.offset || c.Texto != q.texto || c.Nivel != q.nivel || c.Miembro != "api" {
			t.Errorf("coincidencia %d: %+v, quería %+v", i, c, q)
		}
	}
	if res.Bytes != int64(len("uno\nGET /x 500 error\r\ntres\nOtro 500 mas\nsin salto 500")) {
		t.Errorf("bytes %d", res.Bytes)
	}
}

func TestBuscarArchivoSensibilidad(t *testing.T) {
	ruta := escribir(t, "Error Fatal\nerror fatal\nERROR FATAL\nÉRROR\n")
	cuenta := func(c Consulta) int {
		res, err := BuscarArchivo(context.Background(), ruta, "m", c)
		if err != nil {
			t.Fatal(err)
		}
		return len(res.Coincidencias)
	}
	if n := cuenta(Consulta{Texto: "error"}); n != 3 {
		t.Errorf("insensible a ASCII: %d", n)
	}
	if n := cuenta(Consulta{Texto: "error", Sensible: true}); n != 1 {
		t.Errorf("sensible: %d", n)
	}
	if n := cuenta(Consulta{Texto: "ERROR", Sensible: true}); n != 1 {
		t.Errorf("sensible mayúsculas: %d", n)
	}
	// Fuera de ASCII se compara tal cual: «érror» no encuentra «ÉRROR».
	if n := cuenta(Consulta{Texto: "érror"}); n != 0 {
		t.Errorf("no ASCII: %d", n)
	}
}

func TestBuscarArchivoLimiteNivelYArchivoAusente(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 50; i++ {
		fmt.Fprintf(&sb, "linea %d paso 500\n", i)
		if i%10 == 0 {
			fmt.Fprintf(&sb, "linea %d ERROR 500\n", i)
		}
	}
	ruta := escribir(t, sb.String())
	res, _ := BuscarArchivo(context.Background(), ruta, "m", Consulta{Texto: "500", Limite: 5})
	if len(res.Coincidencias) != 5 || !res.Truncado {
		t.Fatalf("límite: %d truncado=%v", len(res.Coincidencias), res.Truncado)
	}
	res, _ = BuscarArchivo(context.Background(), ruta, "m", Consulta{Texto: "500", Nivel: NivelError})
	if len(res.Coincidencias) != 5 || res.Truncado {
		t.Fatalf("nivel: %d", len(res.Coincidencias))
	}
	for _, c := range res.Coincidencias {
		if c.Nivel != NivelError {
			t.Fatalf("%+v", c)
		}
	}
	res, err := BuscarArchivo(context.Background(), filepath.Join(t.TempDir(), "no.log"), "m", Consulta{Texto: "x"})
	if err != nil || len(res.Coincidencias) != 0 {
		t.Fatalf("un archivo ausente no es error: %+v %v", res, err)
	}
	// Con exactamente el límite de coincidencias no hay truncado.
	res, _ = BuscarArchivo(context.Background(), ruta, "m", Consulta{Texto: "ERROR", Limite: 5})
	if len(res.Coincidencias) != 5 || res.Truncado {
		t.Fatalf("justo en el límite: %d %v", len(res.Coincidencias), res.Truncado)
	}
}

func TestConsultaInvalida(t *testing.T) {
	ruta := escribir(t, "x\n")
	for _, c := range []Consulta{{}, {Texto: "a\nb"}, {Texto: "a\rb"}, {Texto: "a", Nivel: "grave"}} {
		if _, err := BuscarArchivo(context.Background(), ruta, "m", c); !errors.Is(err, ErrConsulta) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	if l := (Consulta{Limite: 1 << 30}).limite(); l != MaxLimite {
		t.Errorf("tope de límite: %d", l)
	}
}

func TestBuscarArchivoCancelado(t *testing.T) {
	ruta := escribir(t, strings.Repeat("linea de relleno\n", 200000))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := BuscarArchivo(ctx, ruta, "m", Consulta{Texto: "zzz"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
}

// ingenuo busca línea por línea: es la referencia contra la que se compara.
func ingenuo(datos []byte, aguja string, sensible bool) (lineas []int, offsets []int64) {
	if !sensible {
		aguja = strings.ToLower(aguja)
	}
	var off int64
	for i, l := range bytes.SplitAfter(datos, []byte{'\n'}) {
		txt := strings.TrimSuffix(string(l), "\n")
		cmp := txt
		if !sensible {
			cmp = strings.ToLower(txt)
		}
		if strings.Contains(cmp, aguja) {
			lineas = append(lineas, i+1)
			offsets = append(offsets, off)
		}
		off += int64(len(l))
	}
	return
}

// Con un archivo de varios bloques (la lectura corta en el último salto de
// línea) el resultado debe ser el mismo que línea por línea.
func TestBuscarArchivoCruzaBloques(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	var b bytes.Buffer
	for b.Len() < 3*topeBloque+12345 {
		n := r.Intn(200)
		for i := 0; i < n; i++ {
			b.WriteByte(byte('a' + r.Intn(26)))
		}
		if r.Intn(40) == 0 {
			b.WriteString(" Needle-500 ")
		}
		if r.Intn(30) != 0 { // alguna línea sin cortar queda larga
			b.WriteByte('\n')
		}
	}
	b.WriteString("final needle-500") // sin salto
	datos := b.Bytes()
	ruta := escribir(t, string(datos))
	for _, sensible := range []bool{false, true} {
		aguja := "needle-500"
		if sensible {
			aguja = "Needle-500"
		}
		var lineas []int
		var offsets []int64
		_, err := buscarArchivo(context.Background(), ruta, []byte(aguja), sensible, func(l int, o int64, txt []byte) bool {
			lineas = append(lineas, l)
			offsets = append(offsets, o)
			if !bytes.Contains(bytes.ToLower(txt), []byte("needle-500")) {
				t.Fatalf("la línea emitida no contiene lo buscado: %q", txt)
			}
			return true
		})
		if err != nil {
			t.Fatal(err)
		}
		wl, wo := ingenuo(datos, aguja, sensible)
		if fmt.Sprint(lineas) != fmt.Sprint(wl) || fmt.Sprint(offsets) != fmt.Sprint(wo) {
			t.Fatalf("sensible=%v: %d coincidencias contra %d de la referencia", sensible, len(lineas), len(wl))
		}
		if len(wl) < 50 {
			t.Fatalf("el fixture es pobre: %d coincidencias", len(wl))
		}
	}
}

// generar50MB escribe un log con ~50 MB de líneas de tipo acceso HTTP, con pocas
// coincidencias de «500» (el caso que obliga a recorrerlo todo). Las hay de dos
// clases: las del estado HTTP y las casuales (milisegundos de la marca de tiempo
// e id hexadecimal), por eso son del orden del millar y no solo las del estado.
func generar50MB(t testing.TB) string {
	t.Helper()
	ruta := filepath.Join(t.TempDir(), "grande.log")
	f, err := os.Create(ruta)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := rand.New(rand.NewSource(1))
	rutas := []string{"/api/usuarios", "/api/pedidos", "/static/app.js", "/health", "/api/login"}
	var total int
	var buf bytes.Buffer
	for i := 0; total < 50<<20; i++ {
		estado := 200
		switch {
		case i%4000 == 0:
			estado = 500
		case i%97 == 0:
			estado = 404
		}
		// Tamaños y latencias en un rango que no produce «500»; sí puede salir en la
		// marca de tiempo (.%03d con i%1000 == 500) y en el id hexadecimal.
		fmt.Fprintf(&buf, "2026-10-12T10:%02d:%02d.%03dZ INFO GET %s -> %d %d bytes %dms ua=Mozilla/5.0 (X11; Linux x86_64) id=%08x\n",
			i/60%60, i%60, i%1000, rutas[r.Intn(len(rutas))], estado, 100+r.Intn(399), 1+r.Intn(48), r.Uint32())
		if buf.Len() > 1<<20 {
			total += buf.Len()
			f.Write(buf.Bytes())
			buf.Reset()
		}
	}
	f.Write(buf.Bytes())
	return ruta
}

// presupuestoBusqueda es el hito E2.1: «500» en 50 MB en menos de 300 ms.
const presupuestoBusqueda = 300 * time.Millisecond

func TestBusquedaDe50MBEntraEnElPresupuesto(t *testing.T) {
	if testing.Short() {
		t.Skip("genera 50 MB")
	}
	if conCarrera {
		t.Skip("con el detector de carreras los tiempos no valen")
	}
	ruta := generar50MB(t)
	fi, _ := os.Stat(ruta)
	if fi.Size() < 50<<20 {
		t.Fatalf("el fixture mide %d", fi.Size())
	}
	mejor := time.Hour
	var res Resultado
	for i := 0; i < 5; i++ { // la mejor de varias: el primer paso puede traer el archivo a la caché
		ini := time.Now()
		var err error
		res, err = BuscarArchivo(context.Background(), ruta, "api", Consulta{Texto: "500", Limite: MaxLimite})
		if err != nil {
			t.Fatal(err)
		}
		if d := time.Since(ini); d < mejor {
			mejor = d
		}
	}
	if len(res.Coincidencias) == 0 || res.Bytes != fi.Size() {
		t.Fatalf("no recorrió todo el archivo o no encontró nada: %d coincidencias, %d bytes de %d", len(res.Coincidencias), res.Bytes, fi.Size())
	}
	t.Logf("«500» en %d MB: %v (%d coincidencias)", fi.Size()>>20, mejor, len(res.Coincidencias))
	if mejor > presupuestoBusqueda {
		t.Fatalf("la búsqueda tardó %v; el presupuesto es %v", mejor, presupuestoBusqueda)
	}
}

// Con filtro de nivel hay que clasificar cada línea que trae la aguja. Aquí todas
// la traen («INFO») y ninguna es un error, así que se recorren y clasifican las
// ~400 000 líneas sin llegar nunca al límite: es el peor caso de q + nivel.
func TestBusquedaConNivelYAltaDensidadEntraEnElPresupuesto(t *testing.T) {
	if testing.Short() {
		t.Skip("genera 50 MB")
	}
	if conCarrera {
		t.Skip("con el detector de carreras los tiempos no valen")
	}
	ruta := generar50MB(t)
	mejor := time.Hour
	var res Resultado
	for i := 0; i < 5; i++ {
		ini := time.Now()
		var err error
		res, err = BuscarArchivo(context.Background(), ruta, "api", Consulta{Texto: "INFO", Nivel: NivelError, Limite: MaxLimite})
		if err != nil {
			t.Fatal(err)
		}
		if d := time.Since(ini); d < mejor {
			mejor = d
		}
	}
	if len(res.Coincidencias) != 0 || res.Truncado {
		t.Fatalf("ninguna línea del fixture es un error: %d coincidencias", len(res.Coincidencias))
	}
	t.Logf("«INFO» con nivel=error en %d MB: %v", res.Bytes>>20, mejor)
	if mejor > presupuestoBusqueda {
		t.Fatalf("la búsqueda con nivel tardó %v; el presupuesto es %v", mejor, presupuestoBusqueda)
	}
}

func BenchmarkBuscar500En50MB(b *testing.B) {
	ruta := generar50MB(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := BuscarArchivo(context.Background(), ruta, "api", Consulta{Texto: "500", Limite: MaxLimite})
		if err != nil || len(res.Coincidencias) == 0 {
			b.Fatal(err)
		}
	}
}

func BenchmarkBuscarSinCoincidenciasInsensible50MB(b *testing.B) {
	ruta := generar50MB(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := BuscarArchivo(context.Background(), ruta, "api", Consulta{Texto: "NoExiste-xyz"}); err != nil {
			b.Fatal(err)
		}
	}
}
