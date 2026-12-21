package logs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
)

func nuevaCol(t *testing.T, cfg Config) *Coleccion {
	t.Helper()
	if cfg.Sondeo == 0 {
		cfg.Sondeo = 10 * time.Millisecond
	}
	if cfg.Reposo == 0 {
		cfg.Reposo = -1
	}
	if cfg.Reconexion == 0 {
		cfg.Reconexion = 10 * time.Millisecond
	}
	c := Nueva(cfg)
	t.Cleanup(c.Cerrar)
	return c
}

func anexar(t *testing.T, ruta, texto string) {
	t.Helper()
	f, err := os.OpenFile(ruta, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(texto); err != nil {
		t.Fatal(err)
	}
}

func esperar(t *testing.T, descripcion string, cond func() bool) {
	t.Helper()
	fin := time.Now().Add(3 * time.Second)
	for time.Now().Before(fin) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no ocurrió a tiempo: %s", descripcion)
}

func tdl(c *Coleccion, f Filtro) string {
	ls, _ := c.Leer(f, 0, 1000)
	return textos(ls)
}

func TestColeccionPrecargaYSigueUnArchivo(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "proceso.log")
	anexar(t, ruta, "uno\ndos\nERROR tres\n")
	c := nuevaCol(t, Config{})
	c.Actualizar([]Fuente{{Nombre: "nub-144", Tipo: "proceso", Archivo: ruta}})
	if got := tdl(c, Filtro{}); got != "uno,dos,ERROR tres" {
		t.Fatalf("precarga: %s", got)
	}
	sub, cancelar := c.Suscribir(Filtro{})
	defer cancelar()
	anexar(t, ruta, "cuatro\ncin")
	anexar(t, ruta, "co\n")
	esperar(t, "las líneas nuevas", func() bool { return tdl(c, Filtro{}) == "uno,dos,ERROR tres,cuatro,cinco" })
	// La suscripción recibe solo lo nuevo, en orden, con su nivel y miembro.
	for _, quiero := range []string{"cuatro", "cinco"} {
		select {
		case l := <-sub.C:
			if l.Texto != quiero || l.Miembro != "nub-144" || l.Hora.IsZero() {
				t.Fatalf("%+v", l)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("la suscripción no recibió " + quiero)
		}
	}
	ms := c.Miembros()
	if len(ms) != 1 || ms[0].Nombre != "nub-144" || ms[0].Lineas != 5 || ms[0].Errores != 1 || ms[0].Origen != FuenteArchivo {
		t.Fatalf("%+v", ms)
	}
	if ls, _ := c.Leer(Filtro{Nivel: NivelError}, 0, 10); len(ls) != 1 || ls[0].Nivel != NivelError {
		t.Fatalf("errores resaltados: %+v", ls)
	}
}

func TestColeccionPrecargaSoloElFinal(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "p.log")
	var sb strings.Builder
	for i := 0; i < 1000; i++ {
		fmt.Fprintf(&sb, "linea %04d\n", i)
	}
	anexar(t, ruta, sb.String())
	c := nuevaCol(t, Config{Precarga: 100})
	c.Actualizar([]Fuente{{Nombre: "p", Archivo: ruta}})
	ls, _ := c.Leer(Filtro{}, 0, 1000)
	if len(ls) == 0 || len(ls) > 10 || ls[len(ls)-1].Texto != "linea 0999" {
		t.Fatalf("%d líneas, la última %q", len(ls), ls[len(ls)-1].Texto)
	}
	for _, l := range ls { // la primera línea cortada no se mete a medias
		if len(l.Texto) != len("linea 0000") {
			t.Fatalf("línea partida: %q", l.Texto)
		}
	}
}

func TestColeccionArchivoQueAparece(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "luego.log")
	c := nuevaCol(t, Config{})
	c.Actualizar([]Fuente{{Nombre: "x", Archivo: ruta}})
	anexar(t, ruta, "a\nb\n")
	esperar(t, "el archivo creado después", func() bool { return tdl(c, Filtro{}) == "a,b" })
}

func TestColeccionTruncado(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "p.log")
	anexar(t, ruta, "uno\ndos\ntres\n")
	c := nuevaCol(t, Config{})
	c.Actualizar([]Fuente{{Nombre: "x", Archivo: ruta}})
	if err := os.WriteFile(ruta, []byte("nuevo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	esperar(t, "lo que sigue a un truncado", func() bool { return strings.HasSuffix(tdl(c, Filtro{}), ",nuevo") })
}

func TestColeccionLineaSinSaltoSeCompletaSola(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "p.log")
	anexar(t, ruta, "")
	c := nuevaCol(t, Config{})
	c.Actualizar([]Fuente{{Nombre: "x", Archivo: ruta}})
	anexar(t, ruta, "ultima sin salto")
	esperar(t, "la línea final sin salto", func() bool { return tdl(c, Filtro{}) == "ultima sin salto" })
	time.Sleep(100 * time.Millisecond)
	if got := tdl(c, Filtro{}); got != "ultima sin salto" {
		t.Fatalf("no debe repetirse: %q", got)
	}
}

func TestColeccionFiltroPorMiembroYActualizar(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.log"), filepath.Join(dir, "b.log")
	anexar(t, a, "de a\n")
	anexar(t, b, "de b\nwarn de b\n")
	c := nuevaCol(t, Config{})
	c.Actualizar([]Fuente{{Nombre: "api", Tipo: "proceso", Archivo: a}, {Nombre: "web", Tipo: "proceso", Archivo: b}})
	if got := tdl(c, Filtro{Miembro: "web"}); got != "de b,warn de b" {
		t.Fatal(got)
	}
	if got := tdl(c, Filtro{Miembro: "web", Nivel: NivelAviso}); got != "warn de b" {
		t.Fatal(got)
	}
	if got := tdl(c, Filtro{Miembro: "nadie"}); got != "" {
		t.Fatal(got)
	}
	// Idempotente: repetir la misma lista no vuelve a precargar.
	c.Actualizar([]Fuente{{Nombre: "api", Tipo: "proceso", Archivo: a}, {Nombre: "web", Tipo: "proceso", Archivo: b}})
	if got := tdl(c, Filtro{}); got != "de a,de b,warn de b" {
		t.Fatalf("duplicó al actualizar: %s", got)
	}
	// Una fuente que se va deja de seguirse; su pasado queda.
	c.Actualizar([]Fuente{{Nombre: "api", Tipo: "proceso", Archivo: a}})
	anexar(t, b, "tarde\n")
	anexar(t, a, "nuevo de a\n")
	esperar(t, "lo nuevo de a", func() bool { return strings.Contains(tdl(c, Filtro{}), "nuevo de a") })
	if strings.Contains(tdl(c, Filtro{}), "tarde") {
		t.Fatal("siguió leyendo una fuente retirada")
	}
	if ms := c.Miembros(); len(ms) != 1 || ms[0].Nombre != "api" {
		t.Fatalf("%+v", ms)
	}
}

func TestColeccionLeerDesdeSeq(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "p.log")
	anexar(t, ruta, "1\n2\n3\n")
	c := nuevaCol(t, Config{})
	c.Actualizar([]Fuente{{Nombre: "x", Archivo: ruta}})
	ls, ultimo := c.Leer(Filtro{}, 0, 2)
	if textos(ls) != "2,3" || ultimo != 3 {
		t.Fatalf("%s %d", textos(ls), ultimo)
	}
	anexar(t, ruta, "4\n5\n")
	esperar(t, "4 y 5", func() bool { _, u := c.Leer(Filtro{}, 0, 1); return u == 5 })
	ls, ultimo = c.Leer(Filtro{}, 3, 100)
	if textos(ls) != "4,5" || ultimo != 5 {
		t.Fatalf("%s %d", textos(ls), ultimo)
	}
}

func TestLeerTandaAvisaDelHuecoCuandoElAnilloYaDescartoLineas(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "p.log")
	anexar(t, ruta, "1\n2\n3\n4\n5\n6\n")
	c := nuevaCol(t, Config{Lineas: 3}) // en el anillo quedan 4, 5 y 6
	c.Actualizar([]Fuente{{Nombre: "x", Archivo: ruta}})
	for _, caso := range []struct {
		desde  uint64
		hueco  bool
		textos string
	}{
		{1, true, "4,5,6"},  // faltan la 2 y la 3
		{2, true, "4,5,6"},  // falta la 3
		{3, false, "4,5,6"}, // la siguiente a la 3 es la primera que queda
		{5, false, "6"},
		{6, false, ""}, // al día
		{99, false, ""},
		{0, false, "4,5,6"}, // la cola no es una lectura «desde»
	} {
		r := c.LeerTanda(Filtro{}, caso.desde, 10)
		if r.Hueco != caso.hueco || textos(r.Lineas) != caso.textos || r.Primero != 4 || r.Ultimo != 6 {
			t.Errorf("desde %d: hueco=%v primero=%d ultimo=%d lineas=%s; quería hueco=%v %s",
				caso.desde, r.Hueco, r.Primero, r.Ultimo, textos(r.Lineas), caso.hueco, caso.textos)
		}
	}
	// Con un filtro que no deja pasar nada el hueco se avisa igual: lo perdido podía ser lo buscado.
	if r := c.LeerTanda(Filtro{Miembro: "otro"}, 1, 10); !r.Hueco || len(r.Lineas) != 0 {
		t.Errorf("el hueco no depende del filtro: %+v", r)
	}
	// Leer sigue dando lo mismo de antes.
	if ls, ultimo := c.Leer(Filtro{}, 1, 10); textos(ls) != "4,5,6" || ultimo != 6 {
		t.Errorf("%s %d", textos(ls), ultimo)
	}
	if got := NuevoAnillo(3, 0).Primero(); got != 0 {
		t.Errorf("un anillo vacío no tiene primero: %d", got)
	}
}

func TestSuscribirYLeerNoPierdeNiRepite(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "p.log")
	anexar(t, ruta, "1\n2\n")
	c := nuevaCol(t, Config{})
	c.Actualizar([]Fuente{{Nombre: "x", Archivo: ruta}})
	sub, cancelar, cola, ultimo := c.SuscribirYLeer(Filtro{}, 10)
	defer cancelar()
	if textos(cola) != "1,2" || ultimo != 2 {
		t.Fatalf("%s %d", textos(cola), ultimo)
	}
	anexar(t, ruta, "3\n")
	select {
	case l := <-sub.C:
		if l.Seq != ultimo+1 || l.Texto != "3" {
			t.Fatalf("%+v", l)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sin línea")
	}
}

func TestSuscripcionFiltraYCuentaPerdidas(t *testing.T) {
	c := nuevaCol(t, Config{})
	solo, cancelar := c.Suscribir(Filtro{Miembro: "b"})
	defer cancelar()
	c.agregar("a", "no es para mí", time.Time{})
	c.agregar("b", "sí", time.Time{})
	if l := <-solo.C; l.Texto != "sí" {
		t.Fatalf("%+v", l)
	}
	// Quien no lee deja que el búfer se llene: se descartan líneas y se cuentan.
	lento, cancelar2 := c.Suscribir(Filtro{})
	defer cancelar2()
	for i := 0; i < colaBuzon+50; i++ {
		c.agregar("a", "x", time.Time{})
	}
	if p := lento.Perdidas(); p != 50 {
		t.Fatalf("perdidas %d", p)
	}
	if p := lento.Perdidas(); p != 0 {
		t.Fatalf("el contador se pone a cero al leerlo: %d", p)
	}
}

func TestCerrarCierraSuscripcionesYEsIdempotente(t *testing.T) {
	c := Nueva(Config{Reposo: -1})
	sub, _ := c.Suscribir(Filtro{})
	c.Cerrar()
	c.Cerrar()
	if _, ok := <-sub.C; ok {
		t.Fatal("el canal debe cerrarse")
	}
	c.agregar("a", "tras cerrar", time.Time{}) // no entra ni entra en pánico
	c.Actualizar([]Fuente{{Nombre: "a", Archivo: "/no"}})
	if s2, _, _, _ := c.SuscribirYLeer(Filtro{}, 1); s2 == nil {
		t.Fatal("nil")
	}
	if !c.Cerrada() {
		t.Fatal("debe estar cerrada")
	}
}

func TestReposoCierraSoloYAvisa(t *testing.T) {
	var avisos atomic.Int32
	c := Nueva(Config{Reposo: 40 * time.Millisecond, AlCerrar: func() { avisos.Add(1) }})
	t.Cleanup(c.Cerrar)
	esperar(t, "el cierre por reposo", c.Cerrada)
	esperar(t, "el aviso de cierre", func() bool { return avisos.Load() == 1 })

	// Con un suscriptor no se considera ociosa.
	c2 := Nueva(Config{Reposo: 40 * time.Millisecond})
	t.Cleanup(c2.Cerrar)
	_, cancelar := c2.Suscribir(Filtro{})
	time.Sleep(200 * time.Millisecond)
	if c2.Cerrada() {
		t.Fatal("no debe cerrarse con una suscripción abierta")
	}
	cancelar()
	esperar(t, "el cierre tras soltar la suscripción", c2.Cerrada)
}

// ---------------------------------------------------------------- docker

type dockerFalso struct {
	mu       sync.Mutex
	llamadas []docker.OpcionesLogs
	// respuestas son los flujos sucesivos; al agotarse devuelve error.
	respuestas []string
	errs       int
}

func (d *dockerFalso) Logs(ctx context.Context, id string, o docker.OpcionesLogs) (io.ReadCloser, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.llamadas = append(d.llamadas, o)
	if len(d.respuestas) == 0 {
		d.errs++
		return nil, errors.New("sin más")
	}
	r := d.respuestas[0]
	d.respuestas = d.respuestas[1:]
	return io.NopCloser(strings.NewReader(r)), nil
}

func TestColeccionSigueUnContenedorYReconectaSinRepetir(t *testing.T) {
	dk := &dockerFalso{respuestas: []string{
		"2026-10-12T10:00:00.000000001Z arranca\n2026-10-12T10:00:01.000000001Z ERROR se cae\n",
		// Tras reconectar con «since», Docker puede repetir la última línea.
		"2026-10-12T10:00:01.000000001Z ERROR se cae\n2026-10-12T10:00:02.000000001Z vuelve\n",
	}}
	c := nuevaCol(t, Config{Docker: dk})
	c.Actualizar([]Fuente{{Nombre: "nub-144-db-1", Tipo: "contenedor", Contenedor: "abcdef123456"}})
	esperar(t, "las tres líneas", func() bool { return tdl(c, Filtro{}) == "arranca,ERROR se cae,vuelve" })
	ls, _ := c.Leer(Filtro{}, 0, 10)
	if ls[0].Hora.IsZero() || ls[1].Nivel != NivelError || ls[0].Miembro != "nub-144-db-1" {
		t.Fatalf("%+v", ls)
	}
	dk.mu.Lock()
	defer dk.mu.Unlock()
	if !dk.llamadas[0].Seguir || !dk.llamadas[0].Marcas || dk.llamadas[0].Cola == 0 {
		t.Fatalf("primera llamada: %+v", dk.llamadas[0])
	}
	if dk.llamadas[1].Desde.IsZero() || dk.llamadas[1].Cola != 0 {
		t.Fatalf("la reconexión pide lo posterior a la última línea: %+v", dk.llamadas[1])
	}
	if ms := c.Miembros(); ms[0].Origen != FuenteDocker {
		t.Fatalf("%+v", ms)
	}
}

func TestFuenteDockerSinDockerSeIgnora(t *testing.T) {
	c := nuevaCol(t, Config{})
	c.Actualizar([]Fuente{{Nombre: "db", Contenedor: "abcdef123456"}, {Nombre: "vacia"}})
	if ms := c.Miembros(); len(ms) != 0 {
		t.Fatalf("%+v", ms)
	}
}

func TestSepararHora(t *testing.T) {
	h, txt := separarHora("2026-10-12T10:00:00.123456789Z hola mundo")
	if h.IsZero() || txt != "hola mundo" || h.Nanosecond() != 123456789 {
		t.Fatalf("%v %q", h, txt)
	}
	for _, l := range []string{"sin hora", "", "2026-10-12 no es rfc3339 realmente x", "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx y"} {
		if h, txt := separarHora(l); !h.IsZero() || txt != l {
			t.Errorf("%q → %v %q", l, h, txt)
		}
	}
}

// ---------------------------------------------------------------- búsqueda

func TestColeccionBuscaEnArchivosYEnMemoriaDeDocker(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.log"), filepath.Join(dir, "b.log")
	anexar(t, a, "GET /x 200\nGET /y 500\nGET /z 500\n")
	anexar(t, b, "otra cosa\nbd 500 lenta\n")
	dk := &dockerFalso{respuestas: []string{"2026-10-12T10:00:00.000000001Z contenedor dice 500\n2026-10-12T10:00:01.000000001Z nada\n"}}
	c := nuevaCol(t, Config{Docker: dk})
	c.Actualizar([]Fuente{
		{Nombre: "api", Archivo: a}, {Nombre: "web", Archivo: b},
		{Nombre: "db", Tipo: "contenedor", Contenedor: "abcdef123456"},
	})
	esperar(t, "el log del contenedor", func() bool { return strings.Contains(tdl(c, Filtro{Miembro: "db"}), "nada") })

	res, err := c.Buscar(context.Background(), Consulta{Texto: "500"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range res.Coincidencias {
		got = append(got, fmt.Sprintf("%s:%d:%s", m.Miembro, m.Linea, m.Texto))
	}
	quiero := "api:2:GET /y 500,api:3:GET /z 500,web:2:bd 500 lenta,db:0:contenedor dice 500"
	if strings.Join(got, ",") != quiero {
		t.Fatalf("\n%s\n%s", strings.Join(got, ","), quiero)
	}
	if res.Coincidencias[3].Seq == 0 {
		t.Error("la coincidencia de memoria lleva su Seq")
	}
	// Filtro por miembro y por nivel.
	res, _ = c.Buscar(context.Background(), Consulta{Texto: "500", Miembro: "web"})
	if len(res.Coincidencias) != 1 || res.Coincidencias[0].Miembro != "web" {
		t.Fatalf("%+v", res.Coincidencias)
	}
	res, _ = c.Buscar(context.Background(), Consulta{Texto: "lenta", Nivel: NivelError})
	if len(res.Coincidencias) != 0 {
		t.Fatalf("lenta no es un error: %+v", res.Coincidencias)
	}
	// Límite global repartido entre fuentes.
	res, _ = c.Buscar(context.Background(), Consulta{Texto: "500", Limite: 3})
	if len(res.Coincidencias) != 3 || !res.Truncado {
		t.Fatalf("%+v", res)
	}
	// Insensible en la memoria de Docker.
	res, _ = c.Buscar(context.Background(), Consulta{Texto: "CONTENEDOR"})
	if len(res.Coincidencias) != 1 {
		t.Fatalf("%+v", res.Coincidencias)
	}
	if _, err := c.Buscar(context.Background(), Consulta{}); !errors.Is(err, ErrConsulta) {
		t.Fatal(err)
	}
}

func TestColeccionBuscaLoQueYaSalioDelAnillo(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "p.log")
	var sb strings.Builder
	sb.WriteString("la aguja\n")
	for i := 0; i < 500; i++ {
		fmt.Fprintf(&sb, "relleno %d\n", i)
	}
	anexar(t, ruta, sb.String())
	c := nuevaCol(t, Config{Lineas: 20, Precarga: 1 << 20})
	c.Actualizar([]Fuente{{Nombre: "x", Archivo: ruta}})
	if strings.Contains(tdl(c, Filtro{}), "aguja") {
		t.Fatal("el anillo de 20 líneas no debería tenerla")
	}
	res, err := c.Buscar(context.Background(), Consulta{Texto: "aguja"})
	if err != nil || len(res.Coincidencias) != 1 || res.Coincidencias[0].Linea != 1 {
		t.Fatalf("la búsqueda recorre el archivo entero, no el anillo: %+v %v", res, err)
	}
}

// textoLineasVariables arma n líneas «linea-NNNNNN xxx…» de largo variable, para
// que cualquier corte de lectura caiga a media línea.
func textoLineasVariables(n int) string {
	var sb strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&sb, "linea-%06d %s\n", i, strings.Repeat("x", 40+i%37))
	}
	return sb.String()
}

// esperarLineasMiembro espera por el contador del miembro (barato): con el
// detector de carreras leer decenas de miles de líneas en cada vuelta lo haría
// lentísimo.
func esperarLineasMiembro(t *testing.T, c *Coleccion, total int) {
	t.Helper()
	fin := time.Now().Add(60 * time.Second)
	for {
		if ms := c.Miembros(); len(ms) == 1 && ms[0].Lineas >= total {
			return
		}
		if time.Now().After(fin) {
			t.Fatalf("no llegaron las %d líneas del archivo", total)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// exigirLineasEnteras comprueba que hay exactamente total líneas, en orden y sin
// ninguna partida.
func exigirLineasEnteras(t *testing.T, c *Coleccion, total int) {
	t.Helper()
	time.Sleep(100 * time.Millisecond) // por si hubiera algo de más (p. ej. una cola partida)
	ls, _ := c.Leer(Filtro{}, 0, 2*total)
	if len(ls) != total {
		t.Fatalf("%d líneas en vez de %d: alguna se partió", len(ls), total)
	}
	for i, l := range ls {
		quiero := fmt.Sprintf("linea-%06d %s", i, strings.Repeat("x", 40+i%37))
		if l.Texto != quiero {
			t.Fatalf("línea %d partida o fuera de orden: %q", i, l.Texto)
		}
	}
}

// apareceDeGolpe hace aparecer el archivo entero de una vez (como un volcado o
// una rotación) y comprueba que se lee sin partir líneas.
func apareceDeGolpe(t *testing.T, total int, minimo int) {
	t.Helper()
	dir := t.TempDir()
	ruta := filepath.Join(dir, "grande.log")
	texto := textoLineasVariables(total)
	if len(texto) < minimo {
		t.Fatalf("la prueba necesita al menos %d bytes: %d", minimo, len(texto))
	}
	c := nuevaCol(t, Config{Lineas: 2 * total, Bytes: 128 << 20})
	c.Actualizar([]Fuente{{Nombre: "g", Archivo: ruta}}) // aún no existe
	tmp := filepath.Join(dir, "tmp")
	if err := os.WriteFile(tmp, []byte(texto), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, ruta); err != nil { // aparece entero de golpe
		t.Fatal(err)
	}
	esperarLineasMiembro(t, c, total)
	exigirLineasEnteras(t, c, total)
}

func TestColeccionArchivoGrandeNoPartePorLineas(t *testing.T) {
	apareceDeGolpe(t, 30000, 3*topeLecturaSeguir/2)
}

// Con 5 MB o más hacen falta 5 o más tandas de 1 MB: cada una termina con una
// cola sin salto de línea, y eso no debe confundirse con un proceso que acabó
// sin cerrar su última línea.
func TestColeccionArchivoMuyGrandeNoPartePorLineas(t *testing.T) {
	apareceDeGolpe(t, 80000, 5*topeLecturaSeguir)
}

// Un proceso con salida en bloques (stdio de C o Python a un archivo) vuelca 4 KB
// y corta a media línea; durante muchos sondeos seguidos la cola está suelta
// pero el archivo sigue creciendo, y esa cola no debe darse por línea completa.
func TestColeccionEscritorDeBloquesNoPartePorLineas(t *testing.T) {
	const total = 3000
	const bloque = 4096
	texto := []byte(textoLineasVariables(total))
	if len(texto) < 30*bloque { // bastantes más de ticksParaLineaSuelta bloques
		t.Fatalf("la prueba necesita más bloques: %d bytes", len(texto))
	}
	ruta := filepath.Join(t.TempDir(), "bloques.log")
	c := nuevaCol(t, Config{Lineas: 2 * total, Bytes: 64 << 20})
	c.Actualizar([]Fuente{{Nombre: "b", Archivo: ruta}})
	for ini := 0; ini < len(texto); ini += bloque {
		anexar(t, ruta, string(texto[ini:min(ini+bloque, len(texto))]))
		time.Sleep(15 * time.Millisecond)
	}
	esperarLineasMiembro(t, c, total)
	exigirLineasEnteras(t, c, total)
}

// lineasNormales escribe n líneas de log sin nada que resaltar.
func lineasNormales(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "2026-10-12T10:%02d:%02d.%03dZ INFO GET /api/usuarios -> 200 311 bytes 12ms ua=Mozilla/5.0 id=%08x\n", i/60%60, i%60, i%1000, i)
	}
	return b.String()
}

// La precarga de un archivo corre con el cerrojo de la colección tomado: lo que
// tarde es lo que se bloquean lecturas y altas de otras fuentes. Con 256 KB de
// líneas normales el prefiltro de Clasificar la deja muy por debajo de los ~30 ms
// que costaba clasificar cada línea con las expresiones regulares.
func TestPrecargaDeUnArchivoNoRetieneElCerrojoDeMas(t *testing.T) {
	if conCarrera {
		t.Skip("con el detector de carreras los tiempos no valen")
	}
	ruta := filepath.Join(t.TempDir(), "p.log")
	anexar(t, ruta, lineasNormales(3000)) // ~330 KB: la precarga lee los últimos 256 KB
	c := nuevaCol(t, Config{Lineas: 10000, Bytes: 64 << 20})
	mejor := time.Hour
	for i := 0; i < 5; i++ {
		c.mu.Lock()
		ini := time.Now()
		c.precargarLocked(Fuente{Nombre: "x", Archivo: ruta})
		if d := time.Since(ini); d < mejor {
			mejor = d
		}
		c.mu.Unlock()
	}
	t.Logf("precarga de 256 KB con el cerrojo tomado: %v", mejor)
	if mejor > 10*time.Millisecond {
		t.Fatalf("la precarga retuvo el cerrojo %v", mejor)
	}
}

func BenchmarkIngerirUnMBDeLineasNormales(b *testing.B) {
	ruta := filepath.Join(b.TempDir(), "p.log")
	if err := os.WriteFile(ruta, []byte(lineasNormales(9000)), 0o600); err != nil {
		b.Fatal(err)
	}
	c := Nueva(Config{Lineas: 20000, Bytes: 64 << 20, Reposo: -1})
	defer c.Cerrar()
	b.SetBytes(1 << 20)
	for i := 0; i < b.N; i++ {
		c.leerNuevo(Fuente{Nombre: "x", Archivo: ruta}, 0, 1<<20, true)
	}
}
