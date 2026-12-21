package nivel

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/adapters/docker/falso"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos/fakes"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/readiness"
)

// composeTienda es un compose con de todo lo que el override tiene que tratar:
// puerto publicado con variable, container_name fijo, servicio de datos con
// puerto, servicio de datos sin puerto, puertos sin publicar, red con alias y expose.
const composeTienda = `name: tienda
services:
  db:
    image: postgres:16-alpine
    container_name: tienda-db
    environment:
      POSTGRES_PASSWORD: no-es-un-secreto-real
    ports:
      - "5432:5432"
  cache:
    image: redis:7
  mailer:
    image: axllent/mailpit
    ports: ["8025:8025", "1025"]
  web:
    build: .
    container_name: tienda-web
    depends_on:
      db:
        condition: service_healthy
      cache:
        condition: service_started
    networks:
      interna:
        aliases: [tienda]
    expose: ["9000"]
    ports:
      - "${WEB_PORT:-8000}:8000"
networks:
  interna: {}
`

// serviciosConRango añade un servicio que publica un rango, que no se remapea.
const serviciosConRango = `  rango:
    image: busybox
    ports: ["9100-9102:9100-9102"]
`

func repoCon(t *testing.T, archivos map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, c := range archivos {
		ruta := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ruta, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func rapido(t *testing.T) {
	t.Helper()
	a, l := intervaloComposeArranque, intervaloComposeListo
	intervaloComposeArranque, intervaloComposeListo = 5*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { intervaloComposeArranque, intervaloComposeListo = a, l })
}

// sondasListas da por abierto cualquier puerto y por sana cualquier ruta.
func sondasListas() *readiness.Sondas {
	return &readiness.Sondas{
		Puerto: func(context.Context, int) bool { return true },
		Salud:  func(context.Context, int, string) bool { return true },
	}
}

func manifiestoDe(t *testing.T, dir string) manifiesto.Manifiesto {
	t.Helper()
	m := manifiesto.Analizar(dir).Borrador
	if m.Nivel != manifiesto.NivelCompose {
		t.Fatalf("el borrador de %s no es de nivel compose: %+v", dir, m)
	}
	return m
}

func pedidoDe(t *testing.T, raiz, tarjeta string, m manifiesto.Manifiesto, p *fakes.Puertos) PedidoCompose {
	t.Helper()
	slug := strings.ToLower(tarjeta)
	return PedidoCompose{
		Workspace: "nimbo", Tarjeta: tarjeta, Slug: slug,
		Dueño: "amnesia/nimbo/" + tarjeta, Raiz: raiz, Manifiesto: m, Puertos: p,
		Estado: filepath.Join(t.TempDir(), slug), Sondas: sondasListas(),
	}
}

// arrancarCompose arranca y se encarga de bajar el entorno al acabar la prueba, para
// que ninguna vigilancia siga corriendo cuando el siguiente test cambie los ritmos.
func arrancarCompose(t *testing.T, n *Compose, ped PedidoCompose) (*CorridaCompose, error) {
	t.Helper()
	c, err := n.Arrancar(context.Background(), ped)
	if c != nil {
		t.Cleanup(func() { _ = c.Parar(context.Background()) })
	}
	return c, err
}

func esperarCompose(t *testing.T, c *CorridaCompose) readiness.Resultado {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, err := c.Esperar(ctx)
	if err != nil {
		t.Fatalf("el entorno no salió de «arrancando»: %v (%+v)", err, c.Estado())
	}
	return r
}

func overrideDe(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := yaml.Unmarshal(b, &m); err != nil {
		t.Fatalf("el override no es YAML: %v\n%s", err, b)
	}
	return m
}

// El override solo toca etiquetas, puertos publicados y container_name; el
// resto del compose (redes, alias, expose, depends_on) queda como está.
func TestOverrideSoloTocaEtiquetasPuertosYNombre(t *testing.T) {
	conRango := strings.Replace(composeTienda, "\nnetworks:\n", "\n"+serviciosConRango+"networks:\n", 1)
	dir := repoCon(t, map[string]string{"compose.yaml": conRango})
	cmp, err := manifiesto.LeerCompose(dir, []string{"compose.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	p := planear(cmp, nil, nil)
	// db: 5432 · mailer: 8025 y 1025 · web: 8000 (cache no publica; rango no se toca)
	if p.total() != 4 {
		t.Fatalf("puertos a reservar: %d", p.total())
	}
	ov, err := p.generar("NUB-144", "nimbo", []int{20001, 20002, 20003, 20004})
	if err != nil {
		t.Fatal(err)
	}
	doc := overrideDe(t, ov.YAML)
	if len(doc) != 1 {
		t.Errorf("el override solo debe tener services: %v", doc)
	}
	permitido := map[string]bool{"labels": true, "ports": true, "container_name": true}
	svs := doc["services"].(map[string]any)
	for nombre, def := range svs {
		for k := range def.(map[string]any) {
			if !permitido[k] {
				t.Errorf("el servicio %s trae %q: el override no puede tocarlo", nombre, k)
			}
		}
	}
	if len(svs) != len(cmp.Servicios) {
		t.Errorf("todos los servicios llevan etiquetas: %d de %d", len(svs), len(cmp.Servicios))
	}
	for nombre, def := range svs {
		l := def.(map[string]any)["labels"].(map[string]any)
		if l["amnesia.tarjeta"] != "NUB-144" || l["amnesia.workspace"] != "nimbo" {
			t.Errorf("%s: etiquetas %v", nombre, l)
		}
	}
	// El texto lleva las etiquetas del YAML que Compose entiende.
	txt := string(ov.YAML)
	for _, quiero := range []string{"ports: !override", "container_name: !reset null"} {
		if !strings.Contains(txt, quiero) {
			t.Errorf("falta %q en:\n%s", quiero, txt)
		}
	}
	if strings.Contains(txt, "0.0.0.0") || !strings.Contains(txt, "host_ip: 127.0.0.1") {
		t.Errorf("los puertos se publican solo en loopback:\n%s", txt)
	}

	// Cada puerto interno se conserva y el de host es uno de los reservados.
	want := []PuertoServicio{
		{"db", 5432, "tcp", 20001}, {"mailer", 8025, "tcp", 20002}, {"mailer", 1025, "tcp", 20003}, {"web", 8000, "tcp", 20004},
	}
	if !slices.Equal(ov.Puertos, want) {
		t.Errorf("puertos: %+v", ov.Puertos)
	}
	// container_name: solo se suelta donde estaba fijo.
	for nombre, fijo := range map[string]bool{"db": true, "web": true, "cache": false, "mailer": false} {
		_, hay := svs[nombre].(map[string]any)["container_name"]
		if hay != fijo {
			t.Errorf("%s: container_name en el override = %v", nombre, hay)
		}
	}
	// El rango no se remapea: ni puertos ni !override, y se avisa.
	if _, hay := svs["rango"].(map[string]any)["ports"]; hay {
		t.Error("un rango de puertos no se toca")
	}
	if !slices.ContainsFunc(ov.Avisos, func(a string) bool { return strings.Contains(a, "rango") && strings.Contains(a, "rango de puertos") }) {
		t.Errorf("falta el aviso del rango: %v", ov.Avisos)
	}
	if !slices.ContainsFunc(ov.Avisos, func(a string) bool { return strings.Contains(a, "container_name") && strings.Contains(a, "tienda-web") }) {
		t.Errorf("falta el aviso del container_name: %v", ov.Avisos)
	}
}

// El servicio de datos se reconoce por su imagen y publica su puerto de siempre
// aunque el compose no lo haga; el manifiesto puede declararlo.
func TestOverrideServicioDeDatosPorImagen(t *testing.T) {
	cmp := &manifiesto.Compose{Servicios: []manifiesto.ServicioCompose{
		{Nombre: "api", Build: true, Puertos: []manifiesto.Puerto{{Publicado: 8000, Interno: 8000}}},
		{Nombre: "base", Imagen: "ghcr.io/acme/postgis:16", Datos: manifiesto.DatosPostgres},
		{Nombre: "kv", Imagen: "redis:7", Datos: manifiesto.DatosRedis},
	}}
	p := planear(cmp, nil, nil)
	if p.total() != 2 {
		t.Fatalf("api y la base: %d", p.total())
	}
	ov, err := p.generar("T-1", "ws", []int{21000, 21001})
	if err != nil {
		t.Fatal(err)
	}
	if ov.Datos == nil || ov.Datos.Tipo != "postgres" || ov.Datos.Servicio != "base" || ov.Datos.Interno != 5432 || ov.Datos.Publicado != 21001 {
		t.Fatalf("datos: %+v", ov.Datos)
	}
	// Declarado en el manifiesto: manda sobre lo que delata la imagen.
	p = planear(cmp, nil, &manifiesto.Datos{Tipo: manifiesto.DatosRedis, Servicio: "kv"})
	ov, err = p.generar("T-1", "ws", []int{21000, 21001})
	if err != nil {
		t.Fatal(err)
	}
	if ov.Datos == nil || ov.Datos.Servicio != "kv" || ov.Datos.Interno != 6379 || ov.Datos.Publicado != 21001 {
		t.Fatalf("datos declarados: %+v", ov.Datos)
	}
	// Una base que ya publica su puerto no lo duplica.
	cmp.Servicios[1].Puertos = []manifiesto.Puerto{{Publicado: 5432, Interno: 5432}}
	if n := planear(cmp, nil, nil).total(); n != 2 {
		t.Errorf("no debe duplicar el puerto de la base: %d", n)
	}
}

func TestOverrideRechazaPuertosQueNoCuadran(t *testing.T) {
	cmp := &manifiesto.Compose{Servicios: []manifiesto.ServicioCompose{{Nombre: "a", Puertos: []manifiesto.Puerto{{Interno: 80}}}}}
	if _, err := planear(cmp, nil, nil).generar("T", "w", nil); err == nil {
		t.Fatal("faltan puertos: debe fallar")
	}
}

// Etiquetas con caracteres que romperían un YAML armado a mano.
func TestOverrideEscapaLosValores(t *testing.T) {
	cmp := &manifiesto.Compose{Servicios: []manifiesto.ServicioCompose{{Nombre: "a"}}}
	ov, err := planear(cmp, nil, nil).generar("144", "ws: \"x\"\n  evil: true", nil)
	if err != nil {
		t.Fatal(err)
	}
	doc := overrideDe(t, ov.YAML)
	l := doc["services"].(map[string]any)["a"].(map[string]any)["labels"].(map[string]any)
	if l["amnesia.tarjeta"] != "144" || l["amnesia.workspace"] != "ws: \"x\"\n  evil: true" || len(l) != 2 {
		t.Fatalf("etiquetas: %#v", l)
	}
}

func TestNombreProyecto(t *testing.T) {
	casos := []struct{ ws, slug, want string }{
		{"nimbo", "nub-144", "amnesia-nimbo-nub-144"},
		{"mi_ws", "x-1", "amnesia-mi_ws-x-1"},
	}
	for _, c := range casos {
		if got := NombreProyecto(c.ws, c.slug); got != c.want {
			t.Errorf("%s/%s: %s", c.ws, c.slug, got)
		}
	}
	// Lo que hay que reescribir lleva huella: «Mi WS» y «mi-ws» no chocan.
	a, b := NombreProyecto("Mi WS", "x-1"), NombreProyecto("mi-ws", "x-1")
	if a == b || !strings.HasPrefix(a, "amnesia-mi-ws-x-1-") {
		t.Errorf("%q %q", a, b)
	}
	largo := NombreProyecto(strings.Repeat("w", 80), "slug-largo-0001")
	if len(largo) > maxProyecto || !strings.HasPrefix(largo, "amnesia-") {
		t.Errorf("largo: %q", largo)
	}
	for _, n := range []string{a, b, largo, NombreProyecto("日本", "ñ")} {
		if !proyectoValido(n) {
			t.Errorf("%q no es un nombre de proyecto de Compose", n)
		}
	}
}

func proyectoValido(n string) bool {
	if n == "" || !(n[0] >= 'a' && n[0] <= 'z' || n[0] >= '0' && n[0] <= '9') {
		return false
	}
	for _, c := range n {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// Dos entornos del mismo compose conviven; sin el override, no.
func TestDosEntornosDelMismoComposeConviven(t *testing.T) {
	rapido(t)
	dir := repoCon(t, map[string]string{"compose.yaml": composeTienda, "Dockerfile": "FROM scratch\n"})
	m := manifiestoDe(t, dir)
	ctx := context.Background()

	// Control: el compose tal cual, dos veces, choca (el falso es tan estricto como Docker).
	crudo := falso.NuevoDocker()
	base := docker.Orden{Archivos: []string{filepath.Join(dir, "compose.yaml")}}
	base.Proyecto = "uno"
	if err := crudo.Up(ctx, base, nil); err != nil {
		t.Fatal(err)
	}
	base.Proyecto = "dos"
	if err := crudo.Up(ctx, base, nil); err == nil {
		t.Fatal("sin el override, dos proyectos del mismo compose no deberían poder convivir")
	}

	dk := falso.NuevoDocker()
	puertos := &fakes.Puertos{}
	n := NuevoCompose(dk)
	a, err := arrancarCompose(t, n, pedidoDe(t, dir, "NUB-1", m, puertos))
	if err != nil {
		t.Fatal(err)
	}
	b, err := arrancarCompose(t, n, pedidoDe(t, dir, "NUB-2", m, puertos))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []*CorridaCompose{a, b} {
		if r := esperarCompose(t, c); r.Estado != readiness.Listo {
			t.Fatalf("%s: %+v (log %s)", c.Proyecto, r, c.Log)
		}
	}
	if got := dk.Proyectos(); !slices.Equal(got, []string{"amnesia-nimbo-nub-1", "amnesia-nimbo-nub-2"}) {
		t.Fatalf("proyectos levantados: %v", got)
	}
	if a.App == nil || b.App == nil || a.App.Puerto == b.App.Puerto {
		t.Fatalf("cada entorno tiene su puerto de app: %+v %+v", a.App, b.App)
	}
	// Ningún puerto de host se repite entre los dos entornos.
	vistos := map[int]string{}
	for _, c := range []*CorridaCompose{a, b} {
		for _, p := range c.Puertos {
			if otro, dup := vistos[p.Publicado]; dup {
				t.Errorf("puerto %d repetido entre %s y %s", p.Publicado, otro, c.Proyecto)
			}
			vistos[p.Publicado] = c.Proyecto
		}
	}
	// Etiquetas en todos los contenedores, cada uno con su tarjeta.
	for proyecto, tarjeta := range map[string]string{"amnesia-nimbo-nub-1": "NUB-1", "amnesia-nimbo-nub-2": "NUB-2"} {
		svs := dk.Servicios(proyecto)
		if len(svs) != 4 {
			t.Fatalf("%s: %d servicios", proyecto, len(svs))
		}
		for nombre, s := range svs {
			if s.Etiquetas["amnesia.tarjeta"] != tarjeta || s.Etiquetas["amnesia.workspace"] != "nimbo" {
				t.Errorf("%s/%s: etiquetas %v", proyecto, nombre, s.Etiquetas)
			}
			if strings.HasPrefix(s.Contenedor, "tienda-") {
				t.Errorf("%s/%s conserva el container_name fijo %q", proyecto, nombre, s.Contenedor)
			}
		}
	}
	// El compose del repo va primero y el override después; ambos con -p propio.
	for _, l := range dk.Llamadas() {
		if l.Verbo != "up" || l.Proyecto == "uno" || l.Proyecto == "dos" {
			continue
		}
		if len(l.Archivos) != 2 || l.Archivos[0] != filepath.Join(dir, "compose.yaml") || filepath.Base(l.Archivos[1]) != nombreOverride {
			t.Errorf("archivos de %s: %v", l.Proyecto, l.Archivos)
		}
	}
	// La app es la de web (8000) y el servicio de datos es la base.
	if a.Datos == nil || a.Datos.Servicio != "db" || a.Datos.Tipo != "postgres" || a.Datos.Publicado == 0 {
		t.Errorf("datos: %+v", a.Datos)
	}
	if r := a.Estado(); r.Motivo == "" || !strings.Contains(r.Motivo, "escucha en el puerto") {
		t.Errorf("motivo: %+v", r)
	}

	// Parar uno no toca al otro; Destruir pide borrar los volúmenes.
	if err := a.Parar(ctx); err != nil {
		t.Fatal(err)
	}
	if got := dk.Proyectos(); !slices.Equal(got, []string{"amnesia-nimbo-nub-2"}) {
		t.Fatalf("tras parar el primero: %v", got)
	}
	if a.Estado().Estado != domain.EntornoApagado {
		t.Errorf("estado tras parar: %+v", a.Estado())
	}
	if err := b.Destruir(ctx); err != nil {
		t.Fatal(err)
	}
	if len(dk.Proyectos()) != 0 {
		t.Fatalf("quedan proyectos: %v", dk.Proyectos())
	}
	var bajadas []bool
	for _, l := range dk.Llamadas() {
		if l.Verbo == "down" && (l.Proyecto == "amnesia-nimbo-nub-1" || l.Proyecto == "amnesia-nimbo-nub-2") {
			bajadas = append(bajadas, l.Volumenes)
		}
	}
	if !slices.Equal(bajadas, []bool{false, true}) {
		t.Errorf("down: volúmenes %v", bajadas)
	}
	// Idempotente: una vez bajado, no vuelve a llamar a docker.
	antes := len(dk.Llamadas())
	if err := a.Parar(ctx); err != nil || len(dk.Llamadas()) != antes {
		t.Errorf("Parar dos veces: %v, %d llamadas nuevas", err, len(dk.Llamadas())-antes)
	}
}

// Sin Docker: error que explica por qué, estado «no disponible» y nada escrito.
func TestSinDockerEsNoDisponibleConMotivo(t *testing.T) {
	dir := repoCon(t, map[string]string{"compose.yaml": composeTienda})
	m := manifiestoDe(t, dir)
	dk := falso.NuevoDocker()
	dk.Motivo = "no se encontró el comando docker en el PATH"
	n := NuevoCompose(dk)

	ped := pedidoDe(t, dir, "NUB-9", m, &fakes.Puertos{})
	c, err := n.Arrancar(context.Background(), ped)
	if c != nil || !errors.Is(err, ErrNoDisponible) || !errors.Is(err, docker.ErrNoDisponible) {
		t.Fatalf("quería ErrNoDisponible: %v %v", c, err)
	}
	r, ok := EstadoDeError(err)
	if !ok || r.Estado != domain.EntornoNoDisponible || r.Motivo != dk.Motivo {
		t.Errorf("estado: %+v %v", r, ok)
	}
	if r := n.Disponibilidad(context.Background()); r.Estado != domain.EntornoNoDisponible || r.Motivo != dk.Motivo {
		t.Errorf("disponibilidad: %+v", r)
	}
	if _, err := os.Stat(ped.Estado); !os.IsNotExist(err) {
		t.Errorf("sin Docker no se escribe nada: %v", err)
	}
	// Solo se pregunta si Docker está; ningún verbo de compose.
	if l := llamadasDeCompose(dk); len(l) != 0 {
		t.Errorf("sin Docker no se llama a compose: %v", l)
	}
	// Otro error no es «no disponible».
	if _, ok := EstadoDeError(errors.New("otro")); ok {
		t.Error("un error cualquiera no es no_disponible")
	}
	// Con Docker, Disponibilidad dice que sí.
	dk.Motivo = ""
	if r := n.Disponibilidad(context.Background()); r.Estado != readiness.Listo {
		t.Errorf("disponibilidad con Docker: %+v", r)
	}
}

func TestArrancarValidaElPedido(t *testing.T) {
	dir := repoCon(t, map[string]string{"compose.yaml": composeTienda})
	m := manifiestoDe(t, dir)
	n := NuevoCompose(falso.NuevoDocker())

	proc := m
	proc.Nivel = manifiesto.NivelProceso
	proc.Comando = "echo"
	if _, err := arrancarCompose(t, n, pedidoDe(t, dir, "A-1", proc, &fakes.Puertos{})); !errors.Is(err, ErrNivelCompose) {
		t.Errorf("nivel 1: %v", err)
	}
	for nombre, f := range map[string]func(*PedidoCompose){
		"sin puertos": func(p *PedidoCompose) { p.Puertos = nil },
		"sin estado":  func(p *PedidoCompose) { p.Estado = "" },
		"sin raíz":    func(p *PedidoCompose) { p.Raiz = "" },
		"sin dueño":   func(p *PedidoCompose) { p.Dueño = "" },
	} {
		ped := pedidoDe(t, dir, "A-1", m, &fakes.Puertos{})
		f(&ped)
		if _, err := arrancarCompose(t, n, ped); err == nil {
			t.Errorf("%s: debe fallar", nombre)
		}
	}
	// Un compose que no existe es un manifiesto inválido (400), no un fallo de docker.
	roto := m
	roto.Compose = manifiesto.Lista{"no-existe.yaml"}
	if _, err := arrancarCompose(t, n, pedidoDe(t, dir, "A-1", roto, &fakes.Puertos{})); !errors.Is(err, manifiesto.ErrInvalido) {
		t.Errorf("compose ausente: %v", err)
	}
	// Un compose fuera del repo se rechaza.
	roto = m
	roto.Devcontainer = ""
	roto.Compose = manifiesto.Lista{"../fuera.yaml"}
	if _, err := arrancarCompose(t, n, pedidoDe(t, dir, "A-1", roto, &fakes.Puertos{})); err == nil {
		t.Error("un compose fuera del repo debe rechazarse")
	}
	// Un servicio de la app que no existe en el compose es un manifiesto inválido,
	// y no se reserva ningún puerto ni se llama a compose.
	dk := falso.NuevoDocker()
	roto = m
	roto.App = &manifiesto.App{Servicio: "no-existe"}
	puertos := &fakes.Puertos{}
	_, err := arrancarCompose(t, NuevoCompose(dk), pedidoDe(t, dir, "A-1", roto, puertos))
	if !errors.Is(err, manifiesto.ErrInvalido) || !strings.Contains(err.Error(), "el servicio no-existe no existe en el compose") {
		t.Errorf("servicio inexistente: %v", err)
	}
	if l := llamadasDeCompose(dk); len(l) != 0 {
		t.Errorf("no debe llamarse a compose con un servicio inexistente: %v", l)
	}
	if r := puertos.Reservados("amnesia/nimbo/A-1"); len(r) != 0 {
		t.Errorf("no debe reservarse ningún puerto: %v", r)
	}
}

// llamadasDeCompose son las llamadas al motor que no son la comprobación de que
// Docker existe: up, down, ps, exec o logs.
func llamadasDeCompose(dk *falso.Docker) []falso.Llamada {
	var out []falso.Llamada
	for _, l := range dk.Llamadas() {
		if l.Verbo != "disponible" {
			out = append(out, l)
		}
	}
	return out
}

func TestUpQueFallaCaeConElMotivo(t *testing.T) {
	rapido(t)
	dir := repoCon(t, map[string]string{"compose.yaml": composeTienda, "Dockerfile": "FROM scratch\n"})
	m := manifiestoDe(t, dir)
	dk := falso.NuevoDocker()
	n := NuevoCompose(dk)
	ctx := context.Background()

	// Un puerto de host ya ocupado por otro proyecto: el log lo dice y el motivo lo nombra.
	if err := dk.Up(ctx, docker.Orden{Proyecto: "ajeno", Archivos: []string{filepath.Join(dir, "compose.yaml")}}, nil); err != nil {
		t.Fatal(err)
	}
	// El ajeno ocupa 8000, y el entorno pedirá puertos libres: se lo forzamos con
	// un reservador que da justo el 8000 al servicio web.
	forzado := &puertosFijos{lista: []int{20001, 20002, 20003, 8000}}
	c, err := arrancarCompose(t, n, pedidoDe(t, dir, "NUB-5", m, &fakes.Puertos{}))
	if err != nil {
		t.Fatal(err)
	}
	if r := esperarCompose(t, c); r.Estado != readiness.Listo {
		t.Fatalf("con puertos propios convive con el ajeno: %+v", r)
	}
	_ = c.Parar(ctx)

	ped := pedidoDe(t, dir, "NUB-6", m, nil)
	ped.Puertos = forzado
	estadoCompartido := ped.Estado
	c, err = arrancarCompose(t, n, ped)
	if err != nil {
		t.Fatal(err)
	}
	r := esperarCompose(t, c)
	if r.Estado != readiness.Caido || !strings.Contains(r.Motivo, "docker compose up falló") || !strings.Contains(r.Motivo, "el puerto ya está en uso") {
		t.Fatalf("estado: %+v", r)
	}
	if strings.Contains(r.Motivo, "Bind for") {
		t.Errorf("el motivo no cita el log: %q", r.Motivo)
	}
	b, _ := os.ReadFile(c.Log)
	if !strings.Contains(string(b), "port is already allocated") {
		t.Errorf("el log guarda la salida de compose: %q", b)
	}

	// Un fallo sin patrón conocido remite al log. Corre en la misma carpeta de
	// estado que el fallo anterior, cuyo log («port is already allocated») sigue
	// ahí: el motivo no puede heredarlo.
	dk.ErrUp = errors.New("boom")
	otra := pedidoDe(t, dir, "NUB-7", m, &fakes.Puertos{Base: 30000})
	otra.Estado = estadoCompartido
	c, err = arrancarCompose(t, n, otra)
	if err != nil {
		t.Fatal(err)
	}
	r = esperarCompose(t, c)
	if r.Estado != readiness.Caido || !strings.Contains(r.Motivo, "el detalle está en el log") || strings.Contains(r.Motivo, "el puerto ya está en uso") {
		t.Fatalf("estado: %+v", r)
	}
	if b, _ := os.ReadFile(c.Log); !strings.Contains(string(b), "port is already allocated") {
		t.Fatalf("el log compartido debía conservar la corrida anterior: %q", b)
	}
}

func TestColaDeArchivoRespetaElDesplazamiento(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "compose.log")
	if got := colaDeArchivo(ruta, 0, 100); got != "" {
		t.Errorf("archivo ausente: %q", got)
	}
	if err := os.WriteFile(ruta, []byte("viejo\nnuevo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		desde, n int64
		want     string
	}{
		{0, 100, "viejo\nnuevo\n"},
		{6, 100, "nuevo\n"},
		{0, 6, "nuevo\n"},           // el tope manda si el desplazamiento queda más atrás
		{99, 100, "viejo\nnuevo\n"}, // el archivo se truncó: se lee entero
	} {
		if got := colaDeArchivo(ruta, c.desde, c.n); got != c.want {
			t.Errorf("desde %d, n %d: %q, quería %q", c.desde, c.n, got, c.want)
		}
	}
	if tamañoArchivo(ruta) != 12 || tamañoArchivo(ruta+".no") != 0 {
		t.Error("tamañoArchivo")
	}
}

// puertosFijos entrega una lista fija de puertos, en orden.
type puertosFijos struct{ lista []int }

func (p *puertosFijos) Reservar(_ context.Context, _ string, n, _ int) ([]int, error) {
	out := p.lista[:n]
	p.lista = p.lista[n:]
	return out, nil
}
func (p *puertosFijos) Liberar(context.Context, string) error       { return nil }
func (p *puertosFijos) Publicar(context.Context, string, int) error { return nil }

func TestServicioQueCaeTumbaElEntorno(t *testing.T) {
	rapido(t)
	dir := repoCon(t, map[string]string{"compose.yaml": composeTienda, "Dockerfile": "FROM scratch\n"})
	m := manifiestoDe(t, dir)
	dk := falso.NuevoDocker()
	c, err := arrancarCompose(t, NuevoCompose(dk), pedidoDe(t, dir, "NUB-8", m, &fakes.Puertos{}))
	if err != nil {
		t.Fatal(err)
	}
	if r := esperarCompose(t, c); r.Estado != readiness.Listo {
		t.Fatalf("%+v", r)
	}
	// Un servicio que termina bien (una migración) no es una caída.
	dk.Terminar(c.Proyecto, "mailer", 0)
	time.Sleep(60 * time.Millisecond)
	if c.Estado().Estado != readiness.Listo {
		t.Fatalf("terminar con 0 no es caer: %+v", c.Estado())
	}
	dk.Terminar(c.Proyecto, "db", 137)
	limite := time.Now().Add(3 * time.Second)
	for c.Estado().Estado != readiness.Caido {
		if time.Now().After(limite) {
			t.Fatalf("no cayó: %+v", c.Estado())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if m := c.Estado().Motivo; m != "el servicio db terminó con código 137" {
		t.Errorf("motivo: %q", m)
	}
	if err := c.Parar(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// El puerto publicado por Docker acepta conexiones desde que el contenedor existe:
// mientras el servicio de la app tenga un healthcheck sin pasar, no está listo.
func TestNoEstaListoMientrasElHealthcheckNoPasa(t *testing.T) {
	rapido(t)
	dir := repoCon(t, map[string]string{"compose.yaml": composeTienda, "Dockerfile": "FROM scratch\n"})
	m := manifiestoDe(t, dir)
	dk := falso.NuevoDocker()
	dk.SaludInicial = map[string]string{"web": "starting"}
	c, err := arrancarCompose(t, NuevoCompose(dk), pedidoDe(t, dir, "NUB-16", m, &fakes.Puertos{}))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if r := c.Estado(); r.Estado != readiness.Arrancando {
		t.Fatalf("con el healthcheck en curso: %+v", r)
	}
	dk.PonerSalud(c.Proyecto, "web", "healthy")
	if r := esperarCompose(t, c); r.Estado != readiness.Listo {
		t.Fatalf("con el healthcheck pasado: %+v", r)
	}
	_ = c.Parar(context.Background())
}

func TestPatronDeFalloEnLosLogsDeLosContenedores(t *testing.T) {
	rapido(t)
	dir := repoCon(t, map[string]string{"compose.yaml": composeTienda, "Dockerfile": "FROM scratch\n"})
	m := manifiestoDe(t, dir)
	dk := falso.NuevoDocker()
	dk.TextoLogs = map[string]string{"amnesia-nimbo-nub-3": "web-1  | Fatal error: Uncaught Exception\n"}
	c, err := arrancarCompose(t, NuevoCompose(dk), pedidoDe(t, dir, "NUB-3", m, &fakes.Puertos{}))
	if err != nil {
		t.Fatal(err)
	}
	r := esperarCompose(t, c)
	if r.Estado != readiness.Caido || !strings.Contains(r.Motivo, "Fatal error") || strings.Contains(r.Motivo, "Uncaught") {
		t.Fatalf("estado: %+v", r)
	}
	_ = c.Parar(context.Background())
}

// El log y las respuestas no llevan los valores de Env.
func TestLosSecretosNoSalenEnLogsNiAvisos(t *testing.T) {
	rapido(t)
	dir := repoCon(t, map[string]string{"compose.yaml": composeTienda, "Dockerfile": "FROM scratch\n"})
	m := manifiestoDe(t, dir)
	dk := falso.NuevoDocker()
	ped := pedidoDe(t, dir, "NUB-4", m, &fakes.Puertos{})
	ped.Env = map[string]string{"DB_PASSWORD": "valor-secreto-123", "MALA=CLAVE": "x"}
	dk.ErrUp = errors.New("docker compose up terminó con código 1")
	c, err := arrancarCompose(t, NuevoCompose(dk), ped)
	if err != nil {
		t.Fatal(err)
	}
	r := esperarCompose(t, c)
	log, _ := os.ReadFile(c.Log)
	override, _ := os.ReadFile(c.Override)
	todo := strings.Join(append([]string{r.Motivo, string(log), string(override)}, c.Avisos...), "\n")
	if strings.Contains(todo, "valor-secreto-123") {
		t.Fatalf("el secreto se coló:\n%s", todo)
	}
	// Llega a docker por el entorno del proceso, y la clave malformada no.
	var visto []string
	for _, l := range dk.Llamadas() {
		if l.Verbo == "up" {
			visto = l.Env
		}
	}
	if !slices.Equal(visto, []string{"DB_PASSWORD=valor-secreto-123"}) {
		t.Errorf("env que recibe docker: %v", visto)
	}
	// Los archivos generados son solo de quien corre el daemon.
	for _, f := range []string{c.Override, c.Log} {
		if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", f, fi, err)
		}
	}
}

// devcontainer.json con imagen: se traduce a un compose de un servicio, fuera del repo.
func TestDevcontainerConImagenSobreDocker(t *testing.T) {
	rapido(t)
	dir := repoCon(t, map[string]string{
		".devcontainer/devcontainer.json": `{
  // comentario
  "name": "Mi app",
  "image": "mcr.microsoft.com/devcontainers/typescript-node:20",
  "forwardPorts": [3000, 9229],
  "postCreateCommand": "npm install"
}`,
		"package.json": `{}`,
	})
	m := manifiestoDe(t, dir)
	if m.Origen != manifiesto.OrigenDevcontainer || len(m.Compose) != 0 {
		t.Fatalf("manifiesto: %+v", m)
	}
	dk := falso.NuevoDocker()
	ped := pedidoDe(t, dir, "NUB-10", m, &fakes.Puertos{})
	ped.Repo = "mi app"
	ped.Env = map[string]string{"NPM_TOKEN": "valor-secreto-123"}
	c, err := arrancarCompose(t, NuevoCompose(dk), ped)
	if err != nil {
		t.Fatal(err)
	}
	if r := esperarCompose(t, c); r.Estado != readiness.Listo {
		t.Fatalf("%+v", r)
	}
	// El repo no se tocó: nada nuevo en él.
	if _, err := os.Stat(filepath.Join(dir, nombreDevcontainer)); !os.IsNotExist(err) {
		t.Error("el compose generado no va en el repo")
	}
	gen, err := os.ReadFile(filepath.Join(ped.Estado, nombreDevcontainer))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Services map[string]struct {
			Image      string   `yaml:"image"`
			Command    []string `yaml:"command"`
			WorkingDir string   `yaml:"working_dir"`
			Volumes    []struct {
				Source string `yaml:"source"`
				Target string `yaml:"target"`
			} `yaml:"volumes"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(gen, &doc); err != nil {
		t.Fatal(err)
	}
	sv := doc.Services[servicioDevcontainer]
	if sv.Image != "mcr.microsoft.com/devcontainers/typescript-node:20" || !slices.Equal(sv.Command, []string{"sleep", "infinity"}) ||
		len(sv.Volumes) != 1 || sv.Volumes[0].Source != dir || sv.Volumes[0].Target != "/workspaces/mi-app" || sv.WorkingDir != "/workspaces/mi-app" {
		t.Fatalf("compose generado:\n%s", gen)
	}
	// Los forwardPorts se publican en loopback con puertos de host propios; la app es el primero.
	if len(c.Puertos) != 2 || c.Puertos[0].Interno != 3000 || c.Puertos[1].Interno != 9229 {
		t.Fatalf("puertos: %+v", c.Puertos)
	}
	if c.App == nil || c.App.Puerto != c.Puertos[0].Publicado {
		t.Errorf("app: %+v", c.App)
	}
	// postCreateCommand se ejecuta una vez en el contenedor recién creado, sin shell.
	var execs [][]string
	for _, l := range dk.Llamadas() {
		if l.Verbo == "exec" {
			execs = append(execs, l.Servicios)
			// Las variables del pedido llegan al motor de exec (que las pasa por nombre).
			if !slices.Equal(l.Env, []string{"NPM_TOKEN=valor-secreto-123"}) {
				t.Errorf("env del exec: %v", l.Env)
			}
		}
	}
	if len(execs) != 1 || !slices.Equal(execs[0], []string{"devcontainer", "npm", "install"}) {
		t.Fatalf("exec: %v", execs)
	}
	for _, s := range dk.Servicios(c.Proyecto) {
		if s.Etiquetas["amnesia.tarjeta"] != "NUB-10" {
			t.Errorf("etiquetas: %v", s.Etiquetas)
		}
	}
	// Con el contenedor ya creado, volver a arrancar no repite la preparación.
	otra := pedidoDe(t, dir, "NUB-10", m, &fakes.Puertos{Base: 31000})
	otra.Estado = ped.Estado
	c2, err := arrancarCompose(t, NuevoCompose(dk), otra)
	if err != nil {
		t.Fatal(err)
	}
	esperarCompose(t, c2)
	n := 0
	for _, l := range dk.Llamadas() {
		if l.Verbo == "exec" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("la preparación se repitió: %d exec", n)
	}
	_ = c2.Parar(context.Background())
}

func TestDevcontainerConDockerfile(t *testing.T) {
	rapido(t)
	dir := repoCon(t, map[string]string{
		".devcontainer/devcontainer.json": `{"build": {"dockerfile": "Dockerfile", "context": ".."}, "forwardPorts": [8080]}`,
		".devcontainer/Dockerfile":        "FROM scratch\n",
	})
	m := manifiestoDe(t, dir)
	dk := falso.NuevoDocker()
	ped := pedidoDe(t, dir, "NUB-11", m, &fakes.Puertos{})
	c, err := arrancarCompose(t, NuevoCompose(dk), ped)
	if err != nil {
		t.Fatal(err)
	}
	esperarCompose(t, c)
	gen, _ := os.ReadFile(filepath.Join(ped.Estado, nombreDevcontainer))
	var doc struct {
		Services map[string]struct {
			Build struct {
				Context    string `yaml:"context"`
				Dockerfile string `yaml:"dockerfile"`
			} `yaml:"build"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(gen, &doc); err != nil {
		t.Fatal(err)
	}
	b := doc.Services[servicioDevcontainer].Build
	if b.Context != dir || b.Dockerfile != filepath.Join(dir, ".devcontainer", "Dockerfile") {
		t.Fatalf("build: %+v\n%s", b, gen)
	}
	_ = c.Parar(context.Background())
}

// devcontainer con compose: runServices, el servicio de desarrollo, forwardPorts
// que el compose no publica y comandos de preparación en el servicio de desarrollo.
func TestDevcontainerConComposeYServicioDeDesarrollo(t *testing.T) {
	rapido(t)
	dir := repoCon(t, map[string]string{
		".devcontainer/devcontainer.json": `{
  "dockerComposeFile": ["../docker-compose.yml"],
  "service": "app",
  "runServices": ["app", "db"],
  "forwardPorts": [3000, "db:5432"],
  "postCreateCommand": {"deps": "composer install", "front": ["npm", "ci"]}
}`,
		"docker-compose.yml": `services:
  app:
    image: php:8.3
    command: sleep infinity
  db:
    image: mysql:8
  extra:
    image: busybox
    ports: ["7000:7000"]
`,
	})
	m := manifiestoDe(t, dir)
	dk := falso.NuevoDocker()
	ped := pedidoDe(t, dir, "NUB-12", m, &fakes.Puertos{})
	c, err := arrancarCompose(t, NuevoCompose(dk), ped)
	if err != nil {
		t.Fatal(err)
	}
	if r := esperarCompose(t, c); r.Estado != readiness.Listo {
		t.Fatalf("%+v", r)
	}
	var up falso.Llamada
	var execs [][]string
	for _, l := range dk.Llamadas() {
		switch l.Verbo {
		case "up":
			up = l
		case "exec":
			execs = append(execs, l.Servicios)
		}
	}
	if !slices.Equal(up.Servicios, []string{"app", "db"}) {
		t.Errorf("servicios levantados: %v", up.Servicios)
	}
	want := [][]string{{"app", "composer", "install"}, {"app", "npm", "ci"}}
	if len(execs) != 2 || !slices.Equal(execs[0], want[0]) || !slices.Equal(execs[1], want[1]) {
		t.Errorf("preparación: %v", execs)
	}
	var pp []PuertoServicio
	pp = append(pp, c.Puertos...)
	hay := func(serv string, interno int) bool {
		return slices.ContainsFunc(pp, func(p PuertoServicio) bool { return p.Servicio == serv && p.Interno == interno && p.Publicado > 0 })
	}
	if !hay("app", 3000) || !hay("db", 5432) || !hay("extra", 7000) {
		t.Errorf("puertos: %+v", pp)
	}
	if c.App == nil || c.servicioApp != "app" {
		t.Errorf("app: %+v %q", c.App, c.servicioApp)
	}
	_ = c.Parar(context.Background())
}

func TestPrepararQueFallaTumbaElArranque(t *testing.T) {
	rapido(t)
	dir := repoCon(t, map[string]string{
		".devcontainer/devcontainer.json": `{"image": "node:20", "postCreateCommand": ["npm run build && deploy", "echo listo"]}`,
	})
	m := manifiestoDe(t, dir)
	dk := falso.NuevoDocker()
	dk.ErrExec = map[string]error{servicioDevcontainer: errors.New("exit 1")}
	c, err := arrancarCompose(t, NuevoCompose(dk), pedidoDe(t, dir, "NUB-13", m, &fakes.Puertos{}))
	if err != nil {
		t.Fatal(err)
	}
	if r := esperarCompose(t, c); r.Estado != readiness.Caido || !strings.Contains(r.Motivo, "comando de preparación 1 falló") {
		t.Fatalf("estado: %+v", r)
	}
	_ = c.Parar(context.Background())
}

func TestAvisoDeShellEnPreparar(t *testing.T) {
	av := avisosPreparar([]string{"npm install", "npm ci && npm run build", "echo `date`"})
	if len(av) != 2 || !strings.Contains(av[0], "preparación 2") || !strings.Contains(av[1], "preparación 3") {
		t.Fatalf("%v", av)
	}
}

func TestDevcontainerSinNadaQueArrancarEsInvalido(t *testing.T) {
	dir := repoCon(t, map[string]string{".devcontainer/devcontainer.json": `{"name": "vacío"}`})
	m := manifiesto.Manifiesto{Nivel: manifiesto.NivelCompose, Devcontainer: ".devcontainer/devcontainer.json"}
	_, err := arrancarCompose(t, NuevoCompose(falso.NuevoDocker()), pedidoDe(t, dir, "A-1", m, &fakes.Puertos{}))
	if !errors.Is(err, manifiesto.ErrInvalido) {
		t.Fatalf("%v", err)
	}
}

// Parar mientras `up` sigue en curso cancela y baja el proyecto.
func TestPararMientrasSube(t *testing.T) {
	dir := repoCon(t, map[string]string{"compose.yaml": composeTienda, "Dockerfile": "FROM scratch\n"})
	m := manifiestoDe(t, dir)
	dk := &lentoUp{Docker: falso.NuevoDocker(), entra: make(chan struct{})}
	c, err := arrancarCompose(t, NuevoCompose(dk), pedidoDe(t, dir, "NUB-14", m, &fakes.Puertos{}))
	if err != nil {
		t.Fatal(err)
	}
	<-dk.entra
	if c.Estado().Estado != readiness.Arrancando {
		t.Fatalf("mientras sube: %+v", c.Estado())
	}
	if err := c.Parar(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.Estado().Estado != domain.EntornoApagado {
		t.Fatalf("estado: %+v", c.Estado())
	}
	hubo := false
	for _, l := range dk.Llamadas() {
		hubo = hubo || (l.Verbo == "down" && l.Proyecto == c.Proyecto)
	}
	if !hubo {
		t.Error("Parar debe bajar el proyecto aunque no llegó a subir")
	}
}

// lentoUp es un falso cuyo Up espera a que se cancele el contexto.
type lentoUp struct {
	*falso.Docker
	entra chan struct{}
}

func (l *lentoUp) Up(ctx context.Context, o docker.Orden, s []string) error {
	close(l.entra)
	<-ctx.Done()
	return ctx.Err()
}

// Contra el Compose de verdad (si está instalado; no hace falta el daemon):
// el override es válido, reemplaza puertos y container_name, añade las
// etiquetas, y todo lo demás (redes, alias, expose, depends_on…) sale idéntico.
func TestOverrideContraDockerComposeReal(t *testing.T) {
	bin, err := exec.LookPath("docker")
	if err != nil {
		t.Skip("no hay docker")
	}
	if err := (&docker.CLI{Bin: bin}).ComposeDisponible(context.Background()); err != nil {
		t.Skip(err)
	}
	dir := repoCon(t, map[string]string{"compose.yaml": composeTienda, "Dockerfile": "FROM scratch\n"})
	cmp, err := manifiesto.LeerCompose(dir, []string{"compose.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	p := planear(cmp, nil, nil)
	hosts := make([]int, p.total())
	for i := range hosts {
		hosts[i] = 31000 + i
	}
	ov, err := p.generar("NUB-144", "nimbo", hosts)
	if err != nil {
		t.Fatal(err)
	}
	ruta := filepath.Join(t.TempDir(), "override.yaml")
	if err := os.WriteFile(ruta, ov.YAML, 0o600); err != nil {
		t.Fatal(err)
	}
	base := configReal(t, bin, dir, filepath.Join(dir, "compose.yaml"))
	con := configReal(t, bin, dir, filepath.Join(dir, "compose.yaml"), ruta)

	bs, cs := base["services"].(map[string]any), con["services"].(map[string]any)
	if len(bs) != len(cs) {
		t.Fatalf("servicios: %d y %d", len(bs), len(cs))
	}
	tocados := []string{"ports", "labels", "container_name"}
	for nombre, def := range cs {
		d, b := def.(map[string]any), bs[nombre].(map[string]any)
		labels, _ := d["labels"].(map[string]any)
		if labels["amnesia.tarjeta"] != "NUB-144" || labels["amnesia.workspace"] != "nimbo" {
			t.Errorf("%s: etiquetas %v", nombre, labels)
		}
		if _, fijo := d["container_name"]; fijo {
			t.Errorf("%s conserva container_name", nombre)
		}
		ps, _ := d["ports"].([]any)
		for _, p := range ps {
			pm := p.(map[string]any)
			if pm["host_ip"] != "127.0.0.1" {
				t.Errorf("%s: puerto fuera de loopback: %v", nombre, pm)
			}
			pub, _ := strconv.Atoi(pm["published"].(string))
			if pub < 31000 || pub >= 31000+len(hosts) {
				t.Errorf("%s: puerto publicado %v no es de los reservados", nombre, pm)
			}
		}
		if nombre == "web" {
			// El puerto interno sigue siendo el del repo.
			if len(ps) != 1 || ps[0].(map[string]any)["target"] != float64(8000) {
				t.Errorf("web: %v", ps)
			}
		}
		// Lo no tocado, idéntico.
		for _, k := range tocados {
			delete(d, k)
			delete(b, k)
		}
		if !reflect.DeepEqual(d, b) {
			t.Errorf("%s: el override cambió algo más que etiquetas, puertos y nombre:\n con: %v\nbase: %v", nombre, d, b)
		}
	}
	if !reflect.DeepEqual(base["networks"], con["networks"]) {
		t.Errorf("redes distintas: %v / %v", base["networks"], con["networks"])
	}
}

// configReal pide a docker compose la configuración combinada (JSON) de los archivos.
func configReal(t *testing.T, bin, dir string, archivos ...string) map[string]any {
	t.Helper()
	args := []string{"compose", "-p", "prueba"}
	for _, a := range archivos {
		args = append(args, "-f", a)
	}
	args = append(args, "config", "--format", "json")
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "WEB_PORT=")
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			t.Fatalf("docker compose config: %v\n%s", err, ee.Stderr)
		}
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// El compose generado para un devcontainer de imagen o Dockerfile, con su
// override, lo acepta el Compose de verdad.
func TestDevcontainerGeneradoEsValidoParaComposeReal(t *testing.T) {
	rapido(t)
	bin, err := exec.LookPath("docker")
	if err != nil {
		t.Skip("no hay docker")
	}
	if err := (&docker.CLI{Bin: bin}).ComposeDisponible(context.Background()); err != nil {
		t.Skip(err)
	}
	dir := repoCon(t, map[string]string{
		".devcontainer/devcontainer.json": `{"build": {"dockerfile": "Dockerfile", "context": ".."}, "forwardPorts": [8080]}`,
		".devcontainer/Dockerfile":        "FROM scratch\n",
	})
	ped := pedidoDe(t, dir, "NUB-15", manifiestoDe(t, dir), &fakes.Puertos{Base: 32000})
	c, err := arrancarCompose(t, NuevoCompose(falso.NuevoDocker()), ped)
	if err != nil {
		t.Fatal(err)
	}
	esperarCompose(t, c)
	cfg := configReal(t, bin, dir, c.Compose.Archivos...)
	sv := cfg["services"].(map[string]any)[servicioDevcontainer].(map[string]any)
	ports := sv["ports"].([]any)
	if len(ports) != 1 || ports[0].(map[string]any)["published"] != "32000" || ports[0].(map[string]any)["target"] != float64(8080) {
		t.Errorf("puertos: %v", ports)
	}
	if v := sv["volumes"].([]any); len(v) != 1 || v[0].(map[string]any)["source"] != dir {
		t.Errorf("volúmenes: %v", v)
	}
	_ = c.Parar(context.Background())
}

// Una entrada de ports que no se puede interpretar sin las variables no se
// pierde ni se deja a medias: el servicio no se toca y se avisa.
const composeSoloVariables = `services:
  solo:
    image: busybox
    ports:
      - "${PUERTO_SOLO}:${PUERTO_SOLO}"
  mezcla:
    image: busybox
    ports:
      - "${PUERTO_DEBUG}:${PUERTO_DEBUG}"
      - "8080:80"
  larga:
    image: busybox
    ports:
      - target: ${PUERTO_LARGO}
        published: "${PUERTO_LARGO}"
  normal:
    image: busybox
    ports: ["9000:9000"]
`

func TestPuertoSoloDeVariablesNoSePierdeEnSilencio(t *testing.T) {
	dir := repoCon(t, map[string]string{"compose.yaml": composeSoloVariables})
	cmp, err := manifiesto.LeerCompose(dir, []string{"compose.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	for _, nombre := range []string{"solo", "mezcla", "larga"} {
		var sv *manifiesto.ServicioCompose
		for i := range cmp.Servicios {
			if cmp.Servicios[i].Nombre == nombre {
				sv = &cmp.Servicios[i]
			}
		}
		if sv == nil || !slices.ContainsFunc(sv.Puertos, func(p manifiesto.Puerto) bool { return p.SinResolver }) {
			t.Fatalf("%s: la entrada sin resolver debe conservarse: %+v", nombre, sv)
		}
	}
	p := planear(cmp, nil, nil)
	if p.total() != 1 {
		t.Fatalf("solo «normal» se remapea: %d", p.total())
	}
	ov, err := p.generar("NUB-1", "nimbo", []int{20001})
	if err != nil {
		t.Fatal(err)
	}
	svs := overrideDe(t, ov.YAML)["services"].(map[string]any)
	for _, nombre := range []string{"solo", "mezcla", "larga"} {
		// Sin `ports` en el override: no se reemplaza (ni se borra) la lista del repo.
		if _, hay := svs[nombre].(map[string]any)["ports"]; hay {
			t.Errorf("%s no debe llevar ports en el override:\n%s", nombre, ov.YAML)
		}
		if _, hay := svs[nombre].(map[string]any)["labels"]; !hay {
			t.Errorf("%s conserva sus etiquetas", nombre)
		}
		avisado := false
		for _, a := range ov.Avisos {
			if !strings.Contains(a, "El servicio "+nombre+" ") || !strings.Contains(a, "variable sin valor") {
				continue
			}
			avisado = true
			// Compose falla con la variable sin valor («invalid proto:»): el aviso no
			// debe prometer que el servicio queda publicado como estaba (E1.3).
			if strings.Contains(a, "conserva su publicación original") {
				t.Errorf("%s: el aviso promete una publicación que Compose no hará: %s", nombre, a)
			}
			if !strings.Contains(a, "no levante") {
				t.Errorf("%s: el aviso debe decir que Compose probablemente no lo levante: %s", nombre, a)
			}
		}
		if !avisado {
			t.Errorf("%s: falta el aviso explícito: %v", nombre, ov.Avisos)
		}
	}
	if _, hay := svs["normal"].(map[string]any)["ports"]; !hay {
		t.Error("el servicio normal sí se remapea")
	}
}

// Con las variables definidas (en el pedido o en el .env junto al compose) las
// entradas se resuelven y se remapean como cualquier otra.
func TestPuertoDeVariablesSeResuelveConEnvYDotenv(t *testing.T) {
	rapido(t)
	dir := repoCon(t, map[string]string{
		"compose.yaml": composeSoloVariables,
		".env":         "# puertos\nPUERTO_SOLO=6000\nPUERTO_DEBUG=9229\nexport PUERTO_LARGO='7001'\n",
	})
	m := manifiestoDe(t, dir)
	dk := falso.NuevoDocker()
	ped := pedidoDe(t, dir, "NUB-2", m, &fakes.Puertos{})
	ped.Env = map[string]string{"PUERTO_SOLO": "7000"} // el del pedido gana al .env
	c, err := arrancarCompose(t, NuevoCompose(dk), ped)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Avisos) != 0 {
		t.Errorf("con todo definido no hay avisos: %v", c.Avisos)
	}
	hecho := map[string][]int{}
	for _, p := range c.Puertos {
		hecho[p.Servicio] = append(hecho[p.Servicio], p.Interno)
	}
	want := map[string][]int{"solo": {7000}, "mezcla": {9229, 80}, "larga": {7001}, "normal": {9000}}
	if !reflect.DeepEqual(hecho, want) {
		t.Errorf("puertos remapeados: %v, quería %v", hecho, want)
	}
	// Los valores de las variables no salen por las respuestas.
	if b, _ := json.Marshal(c.Avisos); strings.Contains(string(b), "7000") {
		t.Errorf("avisos: %s", b)
	}
}

// Compose lee el .env del directorio de proyecto, que es la carpeta del primer
// archivo -f, no el de la raíz del repo. amnesia debe resolver ports con la
// misma fuente o remapea el puerto equivocado (o deja el servicio sin remapear).
const composeConPuertoQ = `services:
  app:
    image: busybox
    ports:
      - "${Q}:${Q}"
`

// puertosInternos agrupa por servicio los puertos internos remapeados.
func puertosInternos(c *CorridaCompose) map[string][]int {
	out := map[string][]int{}
	for _, p := range c.Puertos {
		out[p.Servicio] = append(out[p.Servicio], p.Interno)
	}
	return out
}

func arrancarDevcontainerConEnv(t *testing.T, ficheros map[string]string) *CorridaCompose {
	t.Helper()
	ficheros[".devcontainer/devcontainer.json"] = `{"dockerComposeFile": ["docker-compose.yml"], "service": "app"}`
	dir := repoCon(t, ficheros)
	m := manifiestoDe(t, dir)
	if len(m.Compose) != 1 || m.Compose[0] != ".devcontainer/docker-compose.yml" {
		t.Fatalf("el manifiesto debe usar el compose del devcontainer: %v", m.Compose)
	}
	pedido := pedidoDe(t, dir, "NUB-4", m, &fakes.Puertos{})
	c, err := arrancarCompose(t, NuevoCompose(falso.NuevoDocker()), pedido)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// El .env que cuenta es el de la carpeta del compose: con el de la raíz distinto
// gana el de la subcarpeta, y el remapeo conserva el puerto interno correcto.
func TestPuertosSeResuelvenConElDotenvDelDirectorioDelCompose(t *testing.T) {
	rapido(t)
	c := arrancarDevcontainerConEnv(t, map[string]string{
		".devcontainer/docker-compose.yml": composeConPuertoQ,
		".devcontainer/.env":               "Q=2222\n",
		".env":                             "Q=1111\n",
	})
	if len(c.Avisos) != 0 {
		t.Errorf("con la variable definida junto al compose no hay avisos: %v", c.Avisos)
	}
	if got, want := puertosInternos(c), map[string][]int{"app": {2222}}; !reflect.DeepEqual(got, want) {
		t.Errorf("puertos remapeados: %v, quería %v (el .env de la raíz no cuenta)", got, want)
	}
}

// Si la variable solo está en el .env junto al compose, se resuelve y el
// servicio se remapea (no queda publicado en 0.0.0.0 chocando con otro entorno).
func TestPuertosConVariableSoloEnElDotenvAnidado(t *testing.T) {
	rapido(t)
	c := arrancarDevcontainerConEnv(t, map[string]string{
		".devcontainer/docker-compose.yml": composeConPuertoQ,
		".devcontainer/.env":               "Q=2222\n",
	})
	if len(c.Avisos) != 0 {
		t.Errorf("avisos: %v", c.Avisos)
	}
	if got, want := puertosInternos(c), map[string][]int{"app": {2222}}; !reflect.DeepEqual(got, want) {
		t.Errorf("puertos remapeados: %v, quería %v", got, want)
	}
}

// Si solo la raíz define la variable, Compose no la ve (su directorio de
// proyecto es la subcarpeta): amnesia tampoco, deja el servicio como está y
// avisa dónde definirla.
func TestPuertosConVariableSoloEnElDotenvDeLaRaizNoSeResuelven(t *testing.T) {
	rapido(t)
	c := arrancarDevcontainerConEnv(t, map[string]string{
		".devcontainer/docker-compose.yml": composeConPuertoQ,
		".env":                             "Q=1111\n",
	})
	if len(c.Puertos) != 0 {
		t.Errorf("no debe remapearse: %v", c.Puertos)
	}
	avisado := false
	for _, a := range c.Avisos {
		avisado = avisado || (strings.Contains(a, "variable sin valor") && strings.Contains(a, ".env junto al compose"))
	}
	if !avisado {
		t.Errorf("falta el aviso de la variable sin valor: %v", c.Avisos)
	}
	if b, _ := json.Marshal(c.Avisos); strings.Contains(string(b), "1111") {
		t.Errorf("el valor de la variable no sale en los avisos: %s", b)
	}
}
