package pm

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/antoniojosev/pm/client"

	"github.com/antoniojosev/amnesia/internal/adapters/pm/pmfake"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos/fakes"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
)

func TestDueñoPMTraduceLaBarra(t *testing.T) {
	casos := []struct{ in, want string }{
		{"amnesia/nimbo/NUB-144", "amnesia.nimbo.NUB-144"},
		{"amnesia/mi ws/NUB 1", "amnesia.mi_ws.NUB_1"},
		{"amnesia/a.b/T.1", "amnesia.a_b.T_1"},
		{"/raro", "x.raro"},
		{"", "x"},
	}
	for _, c := range casos {
		got := DueñoPM(c.in)
		if got != c.want {
			t.Errorf("DueñoPM(%q) = %q, se esperaba %q", c.in, got, c.want)
		}
		if !nombreValidoPM(got) {
			t.Errorf("DueñoPM(%q) = %q no cumple la gramática de pm", c.in, got)
		}
	}
	largo := "amnesia/" + strings.Repeat("w", 80) + "/NUB-1"
	otro := "amnesia/" + strings.Repeat("w", 80) + "/NUB-2"
	a, b := DueñoPM(largo), DueñoPM(otro)
	if len(a) > 64 || !nombreValidoPM(a) || a == b {
		t.Errorf("un dueño largo debe acortarse sin chocar con otro: %q %q", a, b)
	}
}

func nombreValidoPM(s string) bool {
	if s == "" || len(s) > 64 || !alfanum(s[0]) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(alfanum(c) || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func TestTarjetaDe(t *testing.T) {
	ws, tj, ok := TarjetaDe(DueñoPM("amnesia/nimbo/NUB-144"))
	if !ok || ws != "nimbo" || tj != "NUB-144" {
		t.Fatalf("TarjetaDe: %q %q %v", ws, tj, ok)
	}
	for _, malo := range []string{"local", "amnesia", "amnesia.solo", "otro.nimbo.NUB-1", "amnesia.a.b.c"} {
		if _, _, ok := TarjetaDe(malo); ok {
			t.Errorf("%q no es un dueño de amnesia con workspace y tarjeta", malo)
		}
	}
}

func TestArrancarTraduceLaSpec(t *testing.T) {
	s := pmfake.Nuevo(t)
	dir, logs := t.TempDir(), t.TempDir()
	e := &Ejecutor{Cliente: s.Cliente(), DirLogs: logs, Entorno: func(sp contratos.Spec) map[string]string {
		return map[string]string{"A": "1", "DE": sp.Nombre}
	}}
	u, err := e.Arrancar(context.Background(), contratos.Spec{
		Nombre: "mi servicio", Dir: dir, Cmd: []string{"npm", "run", "dev"}, Dueño: "amnesia/nimbo/NUB-144",
		Env: map[string]string{"IGNORADA": "x"}, Limites: domain.Limites{CPUs: 1.5, MemoriaMB: 512},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u.ID, "pm:mi_servicio-nub-144-") {
		t.Errorf("ID de unidad inesperado: %q", u.ID)
	}
	sp := s.Runs()[strings.TrimPrefix(u.ID, "pm:")]
	if sp.Owner != "amnesia.nimbo.NUB-144" || sp.Dir != dir || !slices.Equal(sp.Cmd, []string{"npm", "run", "dev"}) {
		t.Errorf("RunSpec: %+v", sp)
	}
	if sp.Limits.Memory != "512M" || sp.Limits.CPU != "150%" {
		t.Errorf("límites: %+v", sp.Limits)
	}
	if sp.Env["A"] != "1" || sp.Env["IGNORADA"] != "" {
		t.Errorf("el entorno debe salir de Entorno: %+v", sp.Env)
	}
	if sp.Log != filepath.Join(logs, strings.TrimPrefix(u.ID, "pm:")+".log") || u.Log != sp.Log {
		t.Errorf("log: spec %q unidad %q", sp.Log, u.Log)
	}
	if len(u.PIDs) != 1 || u.PIDs[0] == 0 {
		t.Errorf("PIDs: %v", u.PIDs)
	}
}

func TestArrancarNoRepiteNombre(t *testing.T) {
	s := pmfake.Nuevo(t)
	e := &Ejecutor{Cliente: s.Cliente()}
	sp := contratos.Spec{Nombre: "api", Dir: t.TempDir(), Cmd: []string{"x"}, Dueño: "amnesia/a/T-1"}
	a, err := e.Arrancar(context.Background(), sp)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.Arrancar(context.Background(), sp)
	if err != nil || a.ID == b.ID {
		t.Fatalf("dos arranques del mismo servicio no deben chocar: %q %q %v", a.ID, b.ID, err)
	}
}

func TestArrancarRechazaLoQuePmNoAcepta(t *testing.T) {
	s := pmfake.Nuevo(t)
	e := &Ejecutor{Cliente: s.Cliente()}
	ctx := context.Background()
	base := contratos.Spec{Nombre: "x", Dir: t.TempDir(), Cmd: []string{"x"}}
	casos := map[string]func(*contratos.Spec){
		"sin comando":     func(sp *contratos.Spec) { sp.Cmd = nil },
		"dir relativo":    func(sp *contratos.Spec) { sp.Dir = "relativo" },
		"log relativo":    func(sp *contratos.Spec) { sp.Log = "rel.log" },
		"compose":         func(sp *contratos.Spec) { sp.Compose = &contratos.Compose{Proyecto: "p"} },
		"dir inexistente": func(sp *contratos.Spec) { sp.Dir = filepath.Join(sp.Dir, "no-existe") },
	}
	for nombre, mut := range casos {
		sp := base
		mut(&sp)
		if _, err := e.Arrancar(ctx, sp); err == nil {
			t.Errorf("%s: se esperaba un error", nombre)
		}
	}
	if _, err := e.Arrancar(ctx, contratos.Spec{Dir: t.TempDir(), Cmd: []string{"x"}, Compose: &contratos.Compose{}}); !errors.Is(err, contratos.ErrNoSoportado) {
		t.Errorf("compose debe ser ErrNoSoportado: %v", err)
	}
	// Una variable reservada la rechaza pm y el error no cita el entorno.
	_, err := e.Arrancar(ctx, contratos.Spec{Nombre: "x", Dir: t.TempDir(), Cmd: []string{"x"}, Env: map[string]string{"PM_OWNER": "secreto-123"}})
	if err == nil || strings.Contains(err.Error(), "secreto-123") {
		t.Errorf("el rechazo de pm no debe citar los valores del entorno: %v", err)
	}
}

func TestUnidadesQueNoSonDePmSeRechazan(t *testing.T) {
	s := pmfake.Nuevo(t)
	e := &Ejecutor{Cliente: s.Cliente()}
	ctx := context.Background()
	if err := e.Parar(ctx, "propia-1a2b3c4d"); !errors.Is(err, contratos.ErrNoEncontrado) {
		t.Errorf("Parar: %v", err)
	}
	if _, err := e.Estado(ctx, "propia-1a2b3c4d"); !errors.Is(err, contratos.ErrNoEncontrado) {
		t.Errorf("Estado: %v", err)
	}
	if _, err := e.Logs(ctx, "propia-1a2b3c4d", 0); !errors.Is(err, contratos.ErrNoEncontrado) {
		t.Errorf("Logs: %v", err)
	}
	if EsUnidadPM("propia-1a2b3c4d") || !EsUnidadPM("pm:x") {
		t.Error("EsUnidadPM")
	}
}

func TestEstadoDistingueVivaMuertaYOlvidada(t *testing.T) {
	s := pmfake.Nuevo(t)
	e := &Ejecutor{Cliente: s.Cliente()}
	ctx := context.Background()
	u, err := e.Arrancar(ctx, contratos.Spec{Nombre: "x", Dir: t.TempDir(), Cmd: []string{"x"}, Dueño: "amnesia/a/T-1"})
	if err != nil {
		t.Fatal(err)
	}
	if st, err := e.Estado(ctx, u.ID); err != nil || !st.Vivo || len(st.PIDs) != 1 {
		t.Fatalf("viva: %+v %v", st, err)
	}
	s.Morir(strings.TrimPrefix(u.ID, "pm:"), "oom-kill")
	if st, err := e.Estado(ctx, u.ID); err != nil || st.Vivo {
		t.Fatalf("fallida: %+v %v", st, err)
	}
	if err := e.Parar(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if st, err := e.Estado(ctx, u.ID); err != nil || st.Vivo {
		t.Fatalf("olvidada: %+v %v", st, err)
	}
}

func TestEstadoSinPSDegrada(t *testing.T) {
	s := pmfake.Nuevo(t, pmfake.Opciones{SinPS: true})
	e := &Ejecutor{Cliente: s.Cliente()}
	if _, err := e.Estado(context.Background(), "pm:x"); !errors.Is(err, contratos.ErrNoSoportado) {
		t.Fatalf("con pm sin /ps Estado debe decir que no está soportado: %v", err)
	}
}

func TestLogsLeeElArchivoConDesplazamientoYSinArchivoPideAPm(t *testing.T) {
	s := pmfake.Nuevo(t)
	logs := t.TempDir()
	e := &Ejecutor{Cliente: s.Cliente(), DirLogs: logs}
	ctx := context.Background()
	u, err := e.Arrancar(ctx, contratos.Spec{Nombre: "x", Dir: t.TempDir(), Cmd: []string{"x"}})
	if err != nil {
		t.Fatal(err)
	}
	nombre := strings.TrimPrefix(u.ID, "pm:")
	s.Escribir(nombre, "hola\nmundo\n")
	leer := func(e *Ejecutor, desde int64) string {
		rc, err := e.Logs(ctx, u.ID, desde)
		if err != nil {
			t.Fatal(err)
		}
		defer rc.Close()
		b, _ := io.ReadAll(rc)
		return string(b)
	}
	if got := leer(e, 0); got != "hola\nmundo\n" {
		t.Errorf("log completo: %q", got)
	}
	if got := leer(e, 5); got != "mundo\n" {
		t.Errorf("log con desplazamiento: %q", got)
	}
	// Otra instancia sin archivo conocido (p. ej. tras reiniciar sin DirLogs) lo pide a pm.
	otra := &Ejecutor{Cliente: s.Cliente()}
	if got := leer(otra, 0); !strings.HasPrefix(got, "hola") {
		t.Errorf("log por la API de pm: %q", got)
	}
	if _, err := e.Logs(ctx, u.ID, -1); err == nil {
		t.Error("un desplazamiento negativo debe fallar")
	}
	if _, err := os.Stat(u.Log); err != nil {
		t.Errorf("el log pedido a pm debe existir: %v", err)
	}
}

func TestParaDueñoSoloParaLoDelDueño(t *testing.T) {
	s := pmfake.Nuevo(t)
	e := &Ejecutor{Cliente: s.Cliente()}
	ctx := context.Background()
	a, _ := e.Arrancar(ctx, contratos.Spec{Nombre: "a", Dir: t.TempDir(), Cmd: []string{"x"}, Dueño: "amnesia/w/T-1"})
	b, _ := e.Arrancar(ctx, contratos.Spec{Nombre: "b", Dir: t.TempDir(), Cmd: []string{"x"}, Dueño: "amnesia/w/T-2"})
	if err := e.PararDueño(ctx, "amnesia/w/T-1"); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.Estado(ctx, a.ID); st.Vivo {
		t.Error("la unidad del dueño debía pararse")
	}
	if st, _ := e.Estado(ctx, b.ID); !st.Vivo {
		t.Error("la unidad de otro dueño no debe tocarse")
	}
	if err := e.PararDueño(ctx, ""); err == nil {
		t.Error("sin dueño debe fallar")
	}
}

func TestSinClienteNoHaceNada(t *testing.T) {
	ctx := context.Background()
	if _, err := (&Ejecutor{}).Arrancar(ctx, contratos.Spec{Dir: "/", Cmd: []string{"x"}}); !errors.Is(err, ErrSinCliente) {
		t.Errorf("Arrancar: %v", err)
	}
	if _, err := (&Puertos{}).Reservar(ctx, "amnesia/a/T-1", 1, 0); !errors.Is(err, ErrSinCliente) {
		t.Errorf("Reservar: %v", err)
	}
	d := &Descubrir{Propio: &fakes.Descubrir{Resultado: []domain.Miembro{{PID: 1}}}}
	if ms, err := d.Miembros(ctx, contratos.Busqueda{}); err != nil || len(ms) != 1 {
		t.Errorf("Descubrir sin cliente devuelve lo propio: %v %v", ms, err)
	}
}

// --- Puertos ----------------------------------------------------------------

func TestPuertosSiPmTieneElPuertoEnOtroArriendoSePideOtro(t *testing.T) {
	s := pmfake.Nuevo(t)
	cli := s.Cliente()
	ctx := context.Background()
	base := puertoLibre(t)
	// Otra herramienta ya arrendó en pm el primer puerto del rango.
	if _, err := cli.Leases.Create(ctx, client.LeaseRequest{Owner: "otra-herramienta", Count: 1, Prefer: base}); err != nil {
		t.Fatal(err)
	}
	propio := puertosentorno.Nuevo(puertosentorno.Config{
		Rangos: func(string) (int, int, bool) { return base, base + 40, true },
	})
	p := &Puertos{Cliente: cli, Propio: propio}
	dueño := "amnesia/ws/T-1"
	ps, err := p.Reservar(ctx, dueño, 2, 0)
	if err != nil {
		t.Fatalf("Reservar: %v", err)
	}
	if slices.Contains(ps, base) || len(ps) != 2 {
		t.Fatalf("no debía entregar el puerto que pm tiene en otro arriendo: %v (base %d)", ps, base)
	}
	if got := slices.Sorted(slices.Values(propio.Reservados(dueño))); !slices.Equal(got, slices.Sorted(slices.Values(ps))) {
		t.Fatalf("la reserva propia %v debe coincidir con lo entregado %v", got, ps)
	}
	ls, _ := cli.Leases.List(ctx, DueñoPM(dueño))
	var enPM []int
	for _, l := range ls {
		enPM = append(enPM, l.Ports...)
	}
	if !slices.Equal(slices.Sorted(slices.Values(enPM)), slices.Sorted(slices.Values(ps))) {
		t.Fatalf("pm %v, entregado %v", enPM, ps)
	}
}

func TestPuertosSinPmSeSigueConLoPropio(t *testing.T) {
	s := pmfake.Nuevo(t)
	cli := s.Cliente()
	s.Close() // pm apagado
	propio := puertosentorno.Nuevo(puertosentorno.Config{})
	p := &Puertos{Cliente: cli, Propio: propio}
	ctx := context.Background()
	ps, err := p.Reservar(ctx, "amnesia/ws/T-1", 2, 0)
	if err != nil || len(ps) != 2 {
		t.Fatalf("con pm apagado Reservar debe funcionar: %v %v", ps, err)
	}
	if err := p.Publicar(ctx, "t-1.localhost", ps[0]); err != nil {
		t.Fatalf("Publicar: %v", err)
	}
	if d, ok := propio.Destino("t-1"); !ok || d != ps[0] {
		t.Fatalf("el proxy del daemon debe enrutar: %d %v", d, ok)
	}
	if err := p.Liberar(ctx, "amnesia/ws/T-1"); err != nil {
		t.Fatalf("Liberar: %v", err)
	}
}

func TestPuertosSinRutasEnPmElNombreSigueFuncionando(t *testing.T) {
	s := pmfake.Nuevo(t, pmfake.Opciones{SinRutas: true})
	propio := puertosentorno.Nuevo(puertosentorno.Config{})
	p := &Puertos{Cliente: s.Cliente(), Propio: propio}
	ctx := context.Background()
	ps, err := p.Reservar(ctx, "amnesia/ws/T-1", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Publicar(ctx, "t-1.localhost", ps[0]); err != nil {
		t.Fatalf("Publicar con pm sin rutas: %v", err)
	}
	if d, ok := propio.Destino("t-1"); !ok || d != ps[0] {
		t.Fatalf("el proxy del daemon debe enrutar: %d %v", d, ok)
	}
	// Los arriendos sí se reflejan, y Liberar los suelta aunque no haya rutas.
	if ls, _ := s.Cliente().Leases.List(ctx, DueñoPM("amnesia/ws/T-1")); len(ls) != 1 {
		t.Fatalf("arriendos: %+v", ls)
	}
	if err := p.Liberar(ctx, "amnesia/ws/T-1"); err != nil {
		t.Fatal(err)
	}
	if ls, _ := s.Cliente().Leases.List(ctx, ""); len(ls) != 0 {
		t.Fatalf("quedaron arriendos: %+v", ls)
	}
}

func TestPublicarNormalizaElHostYNoSalePorPmSiElDaemonLoRechaza(t *testing.T) {
	s := pmfake.Nuevo(t)
	cli := s.Cliente()
	propio := puertosentorno.Nuevo(puertosentorno.Config{})
	p := &Puertos{Cliente: cli, Propio: propio}
	ctx := context.Background()
	ps, _ := p.Reservar(ctx, "amnesia/ws/T-1", 1, 0)
	if err := p.Publicar(ctx, "T-1.Localhost:9810", ps[0]); err != nil {
		t.Fatal(err)
	}
	rs, _ := cli.Routes.List(ctx)
	if len(rs) != 1 || rs[0].Host != "t-1.localhost" {
		t.Fatalf("la ruta en pm debe llevar el host normalizado: %+v", rs)
	}
	if err := p.Publicar(ctx, "ajeno.example.com", ps[0]); !errors.Is(err, puertosentorno.ErrHostInvalido) {
		t.Fatalf("un host que no es <slug>.localhost no se publica: %v", err)
	}
	if rs, _ := cli.Routes.List(ctx); len(rs) != 1 {
		t.Fatalf("pm no debe recibir rutas rechazadas por el daemon: %+v", rs)
	}
}

// El caso principal: app.puerto es el primer HTML observado, no una reserva. La
// ruta debe llevar el dueño del entorno y desaparecer con Liberar.
func TestPublicarPuertoObservadoLlevaElDueñoYLiberarLaQuita(t *testing.T) {
	s := pmfake.Nuevo(t)
	cli := s.Cliente()
	ctx := context.Background()
	observado := puertoLibre(t)
	propio := puertosentorno.Nuevo(puertosentorno.Config{
		Pertenece: func(slug string, puerto int) bool { return slug == "t-1" && puerto == observado },
	})
	p := &Puertos{Cliente: cli, Propio: propio}
	dueño := "amnesia/ws/T-1"
	if _, err := p.Reservar(ctx, dueño, 1, 0); err != nil {
		t.Fatal(err)
	}
	if err := p.Publicar(ctx, "t-1.localhost", observado); err != nil {
		t.Fatalf("Publicar: %v", err)
	}
	rs, _ := cli.Routes.List(ctx)
	if len(rs) != 1 || rs[0].Port != observado || rs[0].Owner != DueñoPM(dueño) {
		t.Fatalf("la ruta del puerto observado debe llevar el dueño del entorno: %+v", rs)
	}
	if err := p.Liberar(ctx, dueño); err != nil {
		t.Fatal(err)
	}
	if rs, _ := cli.Routes.List(ctx); len(rs) != 0 {
		t.Fatalf("Liberar debe quitar la ruta del puerto observado: %+v", rs)
	}
}

// Sin reserva en este adaptador el dueño no se conoce: la ruta va sin dueño, y
// Liberar igual quita la del nombre del entorno, sin tocar las de otros.
func TestLiberarQuitaLaRutaSinDueñoDelNombreDelEntornoYNoLaAjena(t *testing.T) {
	s := pmfake.Nuevo(t)
	cli := s.Cliente()
	ctx := context.Background()
	observado := puertoLibre(t)
	propio := puertosentorno.Nuevo(puertosentorno.Config{
		Pertenece: func(slug string, puerto int) bool { return slug == "t-1" && puerto == observado },
	})
	p := &Puertos{Cliente: cli, Propio: propio}
	if err := p.Publicar(ctx, "t-1.localhost", observado); err != nil {
		t.Fatalf("Publicar: %v", err)
	}
	if _, err := cli.Routes.Add(ctx, client.RouteRequest{Host: "otra.localhost", Port: 4000, Owner: "otra-herramienta"}); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.Routes.Add(ctx, client.RouteRequest{Host: "suelta.localhost", Port: 4001}); err != nil {
		t.Fatal(err)
	}
	if rs, _ := cli.Routes.List(ctx); len(rs) != 3 {
		t.Fatalf("preparación: %+v", rs)
	}
	if err := p.Liberar(ctx, "amnesia/ws/T-1"); err != nil {
		t.Fatal(err)
	}
	rs, _ := cli.Routes.List(ctx)
	hosts := []string{}
	for _, r := range rs {
		hosts = append(hosts, r.Host)
	}
	if !slices.Equal(hosts, []string{"otra.localhost", "suelta.localhost"}) {
		t.Fatalf("solo debía irse t-1.localhost: %v", hosts)
	}
}

// Publicar respeta una ruta sin dueño de <slug>.localhost que amnesia no puso;
// Liberar tampoco la borra (e0-6: la asimetría dejaba que la tarjeta quitara lo
// que Publicar se había negado a pisar).
func TestLiberarNoQuitaLaRutaSinDueñoQueAmnesiaNoPublico(t *testing.T) {
	s := pmfake.Nuevo(t)
	cli := s.Cliente()
	ctx := context.Background()
	if _, err := cli.Routes.Add(ctx, client.RouteRequest{Host: "t-1.localhost", Port: 3000}); err != nil {
		t.Fatal(err)
	}
	propio := puertosentorno.Nuevo(puertosentorno.Config{})
	p := &Puertos{Cliente: cli, Propio: propio}
	dueño := "amnesia/ws/T-1"
	ps, err := p.Reservar(ctx, dueño, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Publicar(ctx, "t-1.localhost", ps[0]); err != nil {
		t.Fatal(err)
	}
	if err := p.Liberar(ctx, dueño); err != nil {
		t.Fatal(err)
	}
	rs, _ := cli.Routes.List(ctx)
	if len(rs) != 1 || rs[0].Host != "t-1.localhost" || rs[0].Port != 3000 {
		t.Fatalf("la ruta sin dueño que puso otra persona debe quedar: %+v", rs)
	}
}

// Tras reiniciar el daemon el adaptador ya no recuerda lo que publicó; la ruta
// sin dueño cuyo puerto es un arriendo del dueño sí se reconoce como suya.
func TestLiberarQuitaLaRutaSinDueñoCuyoPuertoEsDelDueño(t *testing.T) {
	s := pmfake.Nuevo(t)
	cli := s.Cliente()
	ctx := context.Background()
	propio := puertosentorno.Nuevo(puertosentorno.Config{})
	p := &Puertos{Cliente: cli, Propio: propio}
	dueño := "amnesia/ws/T-1"
	ps, err := p.Reservar(ctx, dueño, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cli.Routes.Add(ctx, client.RouteRequest{Host: "t-1.localhost", Port: ps[0]}); err != nil {
		t.Fatal(err)
	}
	if err := p.Liberar(ctx, dueño); err != nil {
		t.Fatal(err)
	}
	if rs, _ := cli.Routes.List(ctx); len(rs) != 0 {
		t.Fatalf("la ruta sin dueño que apunta a un puerto del dueño debía irse: %+v", rs)
	}
}

// Si Reservar falla, el slug no debe quedar asociado al dueño: el dueño con el
// que luego se publica el nombre sale de pm, no de una reserva que no ocurrió.
func TestReservarFallidoNoRecuerdaAlDueño(t *testing.T) {
	s := pmfake.Nuevo(t)
	cli := s.Cliente()
	ctx := context.Background()
	base := puertoLibre(t)
	if _, err := cli.Leases.Create(ctx, client.LeaseRequest{Owner: "otra-herramienta", Count: 1, Prefer: base}); err != nil {
		t.Fatal(err)
	}
	propio := puertosentorno.Nuevo(puertosentorno.Config{
		Rangos:  func(string) (int, int, bool) { return base, base, true },
		Efimero: func() (int, error) { return 0, errors.New("sin puertos efímeros") },
	})
	p := &Puertos{Cliente: cli, Propio: propio}
	if _, err := p.Reservar(ctx, "amnesia/ws/T-1", 1, 0); err == nil {
		t.Fatal("pm tiene el único puerto del rango: Reservar debía fallar")
	}
	p.mu.Lock()
	_, recordado := p.dueños["t-1"]
	p.mu.Unlock()
	if recordado {
		t.Fatal("una reserva fallida no debe registrar el slug→dueño")
	}
}

// En un sistema compartido el conflicto no autoriza a pisar la ruta de otro.
func TestPublicarConConflictoNoPisaLaRutaDeOtraHerramienta(t *testing.T) {
	s := pmfake.Nuevo(t)
	cli := s.Cliente()
	ctx := context.Background()
	if _, err := cli.Routes.Add(ctx, client.RouteRequest{Host: "t-1.localhost", Port: 4000, Owner: "otra-herramienta"}); err != nil {
		t.Fatal(err)
	}
	propio := puertosentorno.Nuevo(puertosentorno.Config{})
	p := &Puertos{Cliente: cli, Propio: propio}
	ps, err := p.Reservar(ctx, "amnesia/ws/T-1", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Publicar(ctx, "t-1.localhost", ps[0]); err != nil {
		t.Fatalf("Publicar no debe fallar: %v", err)
	}
	rs, _ := cli.Routes.List(ctx)
	if len(rs) != 1 || rs[0].Port != 4000 || rs[0].Owner != "otra-herramienta" {
		t.Fatalf("la ruta ajena debe quedar intacta: %+v", rs)
	}
	if d, ok := propio.Destino("t-1"); !ok || d != ps[0] {
		t.Fatalf("el nombre sigue por el proxy del daemon: %d %v", d, ok)
	}
}

// Cuando la ruta es del mismo entorno (cambió de app y de puerto) sí se reemplaza.
func TestPublicarConConflictoReemplazaLaRutaDelMismoEntorno(t *testing.T) {
	s := pmfake.Nuevo(t)
	cli := s.Cliente()
	ctx := context.Background()
	dueño := "amnesia/ws/T-1"
	propio := puertosentorno.Nuevo(puertosentorno.Config{})
	p := &Puertos{Cliente: cli, Propio: propio}
	ps, err := p.Reservar(ctx, dueño, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Publicar(ctx, "t-1.localhost", ps[0]); err != nil {
		t.Fatal(err)
	}
	if err := p.Publicar(ctx, "t-1.localhost", ps[1]); err != nil {
		t.Fatal(err)
	}
	rs, _ := cli.Routes.List(ctx)
	if len(rs) != 1 || rs[0].Port != ps[1] || rs[0].Owner != DueñoPM(dueño) {
		t.Fatalf("debía apuntar al puerto nuevo: %+v", rs)
	}
}

// --- Descubrir ---------------------------------------------------------------

func TestDescubrirSumaLoQuePmAtribuyePorCwdPuertoYDueño(t *testing.T) {
	s := pmfake.Nuevo(t)
	wt := t.TempDir()
	s.AgregarFila(client.Row{Name: "?", Port: 5173, Status: "unclaimed", PID: 900, Cmd: "node vite", Cwd: filepath.Join(wt, "web")})
	s.AgregarFila(client.Row{Name: "?", Port: 8080, Status: "unclaimed", PID: 901, Cmd: "/usr/bin/api --serve", Owner: "amnesia.ws.T-1"})
	s.AgregarFila(client.Row{Name: "?", Port: 9999, Status: "unclaimed", PID: 902, Cmd: "otra cosa"})
	s.AgregarFila(client.Row{Name: "?", Port: 7000, Status: "unclaimed", PID: 903, Cmd: "del puerto reservado"})
	s.AgregarFila(client.Row{Name: "caida", Port: 7001, Status: "failed", PID: 0, Owner: "amnesia.ws.T-1"})
	s.AgregarFila(client.Row{Name: "yo", Port: 7002, Status: "up", PID: 77, Owner: "amnesia.ws.T-1"})
	d := &Descubrir{Cliente: s.Cliente()}
	ms, err := d.Miembros(context.Background(), contratos.Busqueda{
		Dueño: "amnesia/ws/T-1", Worktrees: []string{wt}, Puertos: []int{7000}, Excluir: []int{77},
	})
	if err != nil {
		t.Fatal(err)
	}
	porPID := map[int]domain.Miembro{}
	for _, m := range ms {
		porPID[m.PID] = m
	}
	if len(ms) != 3 {
		t.Fatalf("miembros: %+v", ms)
	}
	if porPID[900].Origen != domain.OrigenWorktree || porPID[901].Origen != domain.OrigenDueno || porPID[903].Origen != domain.OrigenPuerto {
		t.Errorf("orígenes: %+v", ms)
	}
	if porPID[901].Nombre != "api" || porPID[901].Dueño != "amnesia.ws.T-1" || !slices.Equal(porPID[901].Puertos, []int{8080}) {
		t.Errorf("miembro por dueño: %+v", porPID[901])
	}
}

func TestDescubrirEnriquecePorPuertoSinDuplicar(t *testing.T) {
	s := pmfake.Nuevo(t)
	s.AgregarFila(client.Row{Name: "api-t1-ab12", Port: 8080, Status: "up", PID: 500, Owner: "amnesia.ws.T-1", Unit: "pm-api-t1-ab12.service"})
	propio := &fakes.Descubrir{Resultado: []domain.Miembro{
		{Tipo: domain.MiembroProceso, PID: 612, Puertos: []int{8080}, Origen: domain.OrigenTerminal, HTML: true},
		{Tipo: domain.MiembroProceso, PID: 613, Puertos: []int{9090}, Origen: domain.OrigenTerminal},
	}}
	d := &Descubrir{Cliente: s.Cliente(), Propio: propio}
	ms, err := d.Miembros(context.Background(), contratos.Busqueda{Dueño: "amnesia/ws/T-1"})
	if err != nil || len(ms) != 2 {
		t.Fatalf("no debe duplicar: %+v %v", ms, err)
	}
	for _, m := range ms {
		switch m.PID {
		case 612:
			if m.Dueño != "amnesia.ws.T-1" || m.Unidad != "api-t1-ab12" || !m.HTML || m.Origen != domain.OrigenTerminal {
				t.Errorf("612 debía enriquecerse sin perder lo propio: %+v", m)
			}
		case 613:
			if m.Dueño != "" || m.Unidad != "" {
				t.Errorf("613 no es de pm: %+v", m)
			}
		}
	}
}

func TestDescubrirDegradaSinPmOSinPS(t *testing.T) {
	propio := &fakes.Descubrir{Resultado: []domain.Miembro{{Tipo: domain.MiembroProceso, PID: 5, Origen: domain.OrigenTerminal}}}
	ctx := context.Background()

	s := pmfake.Nuevo(t, pmfake.Opciones{SinPS: true})
	o, err := (&Descubrir{Cliente: s.Cliente(), Propio: propio}).Observar(ctx, contratos.Busqueda{})
	if err != nil || len(o.Miembros) != 1 || len(o.Avisos) != 1 || !strings.Contains(o.Avisos[0], "0.2.1") {
		t.Fatalf("pm sin /ps: %+v %v", o, err)
	}

	cli := pmfake.Nuevo(t)
	c := cli.Cliente()
	cli.Close()
	o, err = (&Descubrir{Cliente: c, Propio: propio}).Observar(ctx, contratos.Busqueda{})
	if err != nil || len(o.Miembros) != 1 || len(o.Avisos) != 1 || !strings.Contains(o.Avisos[0], "pm") {
		t.Fatalf("pm apagado: %+v %v", o, err)
	}
	if strings.Contains(o.Avisos[0], "127.0.0.1") {
		t.Errorf("el aviso no debe llevar la URL de pm: %q", o.Avisos[0])
	}

	// El error del descubrimiento propio sí se propaga: pm solo suma.
	propio.Err = errors.New("boom")
	if _, err := (&Descubrir{Cliente: c, Propio: propio}).Miembros(ctx, contratos.Busqueda{}); err == nil {
		t.Error("el error del descubrimiento propio debe propagarse")
	}
}

func TestEsTransporteDistingueRechazoDeCaida(t *testing.T) {
	s := pmfake.Nuevo(t)
	cli := s.Cliente()
	_, rechazo := cli.Leases.Create(context.Background(), client.LeaseRequest{Owner: "no valido!"})
	if rechazo == nil || EsTransporte(rechazo) {
		t.Errorf("un 400 de pm no es un fallo de transporte: %v", rechazo)
	}
	s.Close()
	_, caida := cli.Leases.List(context.Background(), "")
	if !EsTransporte(caida) {
		t.Errorf("pm apagado es un fallo de transporte: %v", caida)
	}
	if EsTransporte(nil) {
		t.Error("nil no es un fallo")
	}
}

// pm lista los proyectos «down» y los runs «failed» con un puerto: un miembro
// propio que escuche ahí no es esa fila y no hereda su dueño ni su unidad.
func TestDescubrirNoEmparejaPorPuertoConFilasMuertas(t *testing.T) {
	s := pmfake.Nuevo(t)
	s.AgregarFila(client.Row{Name: "viejo", Port: 8080, Status: "down", Owner: "amnesia.ws.T-9", Unit: "pm-viejo.service"})
	s.AgregarFila(client.Row{Name: "roto", Port: 9090, Status: "failed", Owner: "amnesia.ws.T-9"})
	propio := &fakes.Descubrir{Resultado: []domain.Miembro{
		{Tipo: domain.MiembroProceso, PID: 612, Puertos: []int{8080}, Origen: domain.OrigenTerminal},
		{Tipo: domain.MiembroProceso, PID: 613, Puertos: []int{9090}, Origen: domain.OrigenTerminal},
	}}
	d := &Descubrir{Cliente: s.Cliente(), Propio: propio}
	ms, err := d.Miembros(context.Background(), contratos.Busqueda{Dueño: "amnesia/ws/T-1"})
	if err != nil || len(ms) != 2 {
		t.Fatalf("%+v %v", ms, err)
	}
	for _, m := range ms {
		if m.Dueño != "" || m.Unidad != "" {
			t.Errorf("un miembro vivo no hereda lo de una fila muerta: %+v", m)
		}
	}
}
