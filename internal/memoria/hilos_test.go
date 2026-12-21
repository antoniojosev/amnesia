package memoria

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// sesionDe da de alta una sesión en la memoria del workspace.
func sesionDe(t *testing.T, s *Servicio, id string, mutar ...func(*domain.Sesion)) domain.Sesion {
	t.Helper()
	se := domain.Sesion{ID: id, Workspace: "personal", Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia, Inicio: s.ahora()}
	for _, m := range mutar {
		m(&se)
	}
	mem, err := s.Almacenes.De(se.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	if err := mem.GuardarSesion(context.Background(), se); err != nil {
		t.Fatal(err)
	}
	return se
}

func enRepoSes(r string) func(*domain.Sesion) { return func(s *domain.Sesion) { s.Repo = r } }

func crearHilo(t *testing.T, s *Servicio, nombre string, repos ...string) domain.Hilo {
	t.Helper()
	h, err := s.CrearHilo(context.Background(), "personal", nombre, repos)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestCrearYCerrarHilo(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	h := crearHilo(t, s, "Checkout del cliente", "catalogo")
	if !h.Abierto() || h.Workspace != "personal" || !strings.HasPrefix(h.ID, "checkout-del-cliente-") || h.Creado.IsZero() {
		t.Fatalf("hilo: %+v", h)
	}
	// El mismo nombre (sin importar mayúsculas ni acentos) no se repite entre los abiertos.
	if _, err := s.CrearHilo(ctx, "personal", "  CHECKOUT del  cliente ", nil); !errors.Is(err, ErrHiloDuplicado) {
		t.Fatalf("nombre repetido: %v", err)
	}
	// Otro workspace sí puede llamarse igual.
	if _, err := s.CrearHilo(ctx, "empresa", "Checkout del cliente", nil); err != nil {
		t.Fatalf("otro workspace: %v", err)
	}
	if _, err := s.CrearHilo(ctx, "personal", "   ", nil); !errors.Is(err, domain.ErrMemoriaInvalida) {
		t.Fatalf("nombre vacío: %v", err)
	}

	// Se encuentra por id y por nombre.
	if got, err := s.Hilo(ctx, "personal", h.ID); err != nil || got.ID != h.ID {
		t.Fatalf("por id: %+v %v", got, err)
	}
	if got, err := s.Hilo(ctx, "personal", "checkout DEL cliente"); err != nil || got.ID != h.ID {
		t.Fatalf("por nombre: %+v %v", got, err)
	}
	if _, err := s.Hilo(ctx, "personal", "no existe"); !errors.Is(err, memstore.ErrNoEncontrado) {
		t.Fatalf("inexistente: %v", err)
	}
	if _, err := s.Hilo(ctx, "personal", ""); !errors.Is(err, domain.ErrMemoriaInvalida) {
		t.Fatalf("referencia vacía: %v", err)
	}
	// El id de otro workspace no existe aquí.
	otro, _ := s.CrearHilo(ctx, "empresa", "Solo de la empresa", nil)
	if _, err := s.Hilo(ctx, "personal", otro.ID); !errors.Is(err, memstore.ErrNoEncontrado) {
		t.Fatalf("hilo de otro workspace: %v", err)
	}

	c, err := s.CerrarHilo(ctx, "personal", h.ID)
	if err != nil || c.Abierto() || c.Cerrado.IsZero() {
		t.Fatalf("cerrar: %+v %v", c, err)
	}
	if again, err := s.CerrarHilo(ctx, "personal", h.ID); err != nil || !again.Cerrado.Equal(c.Cerrado) {
		t.Fatalf("cerrar dos veces es inocuo: %+v %v", again, err)
	}
	if abiertos, _ := s.Hilos(ctx, "personal", domain.HiloAbierto); len(abiertos) != 0 {
		t.Fatalf("abiertos: %+v", abiertos)
	}
	if cerrados, _ := s.Hilos(ctx, "personal", domain.HiloCerrado); len(cerrados) != 1 {
		t.Fatalf("cerrados: %+v", cerrados)
	}
	if _, err := s.Hilos(ctx, "personal", "raro"); !errors.Is(err, domain.ErrMemoriaInvalida) {
		t.Fatalf("estado raro: %v", err)
	}
	// Con el nombre libre, vuelve a poder crearse; y por nombre gana el abierto.
	h2 := crearHilo(t, s, "Checkout del cliente")
	if got, err := s.Hilo(ctx, "personal", "checkout del cliente"); err != nil || got.ID != h2.ID {
		t.Fatalf("por nombre gana el abierto: %+v %v", got, err)
	}
}

func TestAsignarHilo(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	h := crearHilo(t, s, "checkout")
	sesionDe(t, s, "s1")
	o := guardarObs(t, s, "personal", domain.ObsResumenSesion, "r", "Se armó el carrito.", deSesion("s1"))

	se, hilo, err := s.AsignarHilo(ctx, "personal", "s1", "checkout") // por nombre
	if err != nil || se.Hilo != h.ID || hilo.ID != h.ID {
		t.Fatalf("asignar: %+v %+v %v", se, hilo, err)
	}
	got, _ := s.Observacion(ctx, "personal", o.ID)
	if got.Hilo != h.ID {
		t.Fatalf("lo que la sesión ya escribió pasa al hilo: %+v", got)
	}
	if id, ok, _ := s.HiloDeSesion(ctx, "personal", "s1"); !ok || id != h.ID {
		t.Fatalf("hilo de la sesión: %q %v", id, ok)
	}

	// Sacar la sesión del hilo.
	if se, hilo, err := s.AsignarHilo(ctx, "personal", "s1", ""); err != nil || se.Hilo != "" || hilo.ID != "" {
		t.Fatalf("quitar: %+v %+v %v", se, hilo, err)
	}
	if got, _ := s.Observacion(ctx, "personal", o.ID); got.Hilo != "" {
		t.Fatalf("y sus observaciones salen con ella: %+v", got)
	}

	// Un hilo cerrado, uno inexistente o una sesión inexistente se rechazan.
	cerrado := crearHilo(t, s, "viejo")
	_, _ = s.CerrarHilo(ctx, "personal", cerrado.ID)
	if _, _, err := s.AsignarHilo(ctx, "personal", "s1", cerrado.ID); !errors.Is(err, ErrHiloCerrado) {
		t.Fatalf("hilo cerrado: %v", err)
	}
	if _, _, err := s.AsignarHilo(ctx, "personal", "s1", "nada"); !errors.Is(err, memstore.ErrNoEncontrado) {
		t.Fatalf("hilo inexistente: %v", err)
	}
	if _, _, err := s.AsignarHilo(ctx, "personal", "no-hay", h.ID); !errors.Is(err, memstore.ErrNoEncontrado) {
		t.Fatalf("sesión inexistente: %v", err)
	}
	if id, ok, err := s.HiloDeSesion(ctx, "personal", "no-hay"); err != nil || ok || id != "" {
		t.Fatalf("sesión desconocida: %q %v %v", id, ok, err)
	}
}

// thread_list y la sugerencia solo ofrecen los hilos del repo de la sesión;
// asignarla a mano a uno limitado a otro repo se rechaza con el mismo criterio.
func TestAsignarHiloRespetaLosReposDelHilo(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	deApi := crearHilo(t, s, "llaves", "api")
	general := crearHilo(t, s, "notas")
	sesionDe(t, s, "en-web", enRepoSes("web"))
	sesionDe(t, s, "en-api", enRepoSes("api"))
	sesionDe(t, s, "sin-repo")

	if _, _, err := s.AsignarHilo(ctx, "personal", "en-web", deApi.ID); !errors.Is(err, domain.ErrMemoriaInvalida) {
		t.Fatalf("una sesión de web en un hilo de api: %v", err)
	}
	if id, _, _ := s.HiloDeSesion(ctx, "personal", "en-web"); id != "" {
		t.Errorf("el rechazo no asigna nada: %q", id)
	}
	if _, _, err := s.AsignarHilo(ctx, "personal", "en-api", deApi.ID); err != nil {
		t.Errorf("una sesión de api en un hilo de api: %v", err)
	}
	if _, _, err := s.AsignarHilo(ctx, "personal", "en-web", general.ID); err != nil {
		t.Errorf("un hilo sin repos sirve a cualquiera: %v", err)
	}
	// Sin repo no hay con qué comparar: igual que en la lista, que no filtra.
	if _, _, err := s.AsignarHilo(ctx, "personal", "sin-repo", deApi.ID); err != nil {
		t.Errorf("sesión sin repo: %v", err)
	}
	// Sacarla de su hilo no mira repos.
	if _, _, err := s.AsignarHilo(ctx, "personal", "en-api", ""); err != nil {
		t.Errorf("quitar: %v", err)
	}
}

func TestSugerirHilosPorTerminos(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	checkout := crearHilo(t, s, "Checkout del cliente", "catalogo")
	migracion := crearHilo(t, s, "Migración de la base", "catalogo")
	soloApi := crearHilo(t, s, "Checkout de la api", "api") // otro repo: no aplica
	general := crearHilo(t, s, "Notas sueltas")
	cerrado := crearHilo(t, s, "Checkout viejo", "catalogo")
	_, _ = s.CerrarHilo(ctx, "personal", cerrado.ID)
	// Lo que el hilo de la migración ya guarda: se reconoce por contenido aunque su nombre no lo diga.
	guardarObs(t, s, "personal", domain.ObsDecision, "Índices parciales en Postgres", "Los índices parciales aceleran las consultas de pagos pendientes.",
		enHilo(migracion.ID), enRepo("catalogo"), ctema("db/indices"))

	// Una sesión que habló del checkout: acierta el nombre del hilo.
	sesionDe(t, s, "s-checkout", enRepoSes("catalogo"))
	_, _, _ = s.RegistrarTurno(ctx, "personal", "s-checkout", "Arreglemos el checkout: el botón de pagar no responde")
	_ = s.FijarCierre(ctx, "personal", "s-checkout", domain.CierreHecho, "Se corrigió el checkout; el botón ya dispara el pago.")
	sug, err := s.SugerirHilos(ctx, "personal", "s-checkout")
	if err != nil || len(sug) == 0 || sug[0].Hilo.ID != checkout.ID || sug[0].EnNombre == 0 {
		t.Fatalf("por nombre: %+v %v", sug, err)
	}
	for _, c := range sug {
		if c.Hilo.ID == soloApi.ID || c.Hilo.ID == cerrado.ID {
			t.Errorf("no se sugiere un hilo de otro repo ni uno cerrado: %+v", c)
		}
	}

	// Una sesión sobre índices en Postgres: acierta por el contenido del hilo de la migración (FTS5).
	sesionDe(t, s, "s-indices", enRepoSes("catalogo"))
	_ = s.FijarCierre(ctx, "personal", "s-indices", domain.CierreHecho, "Probamos índices parciales sobre las consultas de pagos pendientes.")
	sug, err = s.SugerirHilos(ctx, "personal", "s-indices")
	if err != nil || len(sug) == 0 || sug[0].Hilo.ID != migracion.ID {
		t.Fatalf("por contenido: %+v %v", sug, err)
	}
	if sug[0].EnNombre != 0 || sug[0].EnContenido < 2 {
		t.Errorf("acierta por lo que el hilo guarda, no por el nombre: %+v", sug[0])
	}

	// Sin coincidencia no hay sugerencia, y no se toca la que hubiera.
	sesionDe(t, s, "s-nada", enRepoSes("catalogo"))
	_ = s.FijarCierre(ctx, "personal", "s-nada", domain.CierreHecho, "Se renombró una variable.")
	if sug, err := s.SugerirHilos(ctx, "personal", "s-nada"); err != nil || len(sug) != 0 {
		t.Fatalf("sin coincidencia: %+v %v", sug, err)
	}
	if id, err := s.SugerirHiloPorTerminos(ctx, "personal", "s-nada"); err != nil || id != "" {
		t.Fatalf("no deja sugerencia: %q %v", id, err)
	}
	// Sesión sin repo: solo los hilos que no limitan a ningún repo.
	sesionDe(t, s, "s-suelta")
	_ = s.FijarCierre(ctx, "personal", "s-suelta", domain.CierreHecho, "Pasé unas notas sueltas a limpio.")
	sug, _ = s.SugerirHilos(ctx, "personal", "s-suelta")
	if len(sug) != 1 || sug[0].Hilo.ID != general.ID {
		t.Fatalf("sesión sin repo: %+v", sug)
	}

	// SugerirHiloPorTerminos anota el mejor; HiloSugerido lo devuelve mientras valga.
	id, err := s.SugerirHiloPorTerminos(ctx, "personal", "s-checkout")
	if err != nil || id != checkout.ID {
		t.Fatalf("anotar: %q %v", id, err)
	}
	if h, ok, err := s.HiloSugerido(ctx, "personal", "s-checkout"); err != nil || !ok || h.ID != checkout.ID {
		t.Fatalf("sugerido: %+v %v %v", h, ok, err)
	}
	// Confirmarla (asignar) la borra.
	if _, _, err := s.AsignarHilo(ctx, "personal", "s-checkout", id); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.HiloSugerido(ctx, "personal", "s-checkout"); ok {
		t.Fatal("tras asignar ya no hay sugerencia pendiente")
	}
	// Una sugerencia anotada deja de valer si el hilo se cierra.
	_ = s.SugerirHilo(ctx, "personal", "s-indices", migracion.ID)
	_, _ = s.CerrarHilo(ctx, "personal", migracion.ID)
	if _, ok, _ := s.HiloSugerido(ctx, "personal", "s-indices"); ok {
		t.Fatal("el hilo cerrado ya no se sugiere")
	}
}

func TestSesionConHiloOTarjetaNoRecibeSugerencia(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	h := crearHilo(t, s, "Checkout")
	sesionDe(t, s, "con-hilo", func(x *domain.Sesion) { x.Hilo = h.ID })
	sesionDe(t, s, "con-tarjeta", func(x *domain.Sesion) { x.Tablero, x.Tarjeta = "ls", "LS-1" })
	for _, id := range []string{"con-hilo", "con-tarjeta"} {
		_ = s.FijarCierre(ctx, "personal", id, domain.CierreHecho, "Trabajé en el checkout.")
		if sug, err := s.SugerirHilos(ctx, "personal", id); err != nil || len(sug) != 0 {
			t.Errorf("%s: %+v %v", id, sug, err)
		}
	}
	if _, err := s.SugerirHilos(ctx, "personal", "no-hay"); !errors.Is(err, memstore.ErrNoEncontrado) {
		t.Errorf("sesión inexistente: %v", err)
	}
}

// El criterio de M1.7: tres sesiones del hilo «checkout» en días distintos; la
// tercera recibe los resúmenes de las dos anteriores. Las dos primeras se
// abrieron sin hilo: el cierre del lunes lo sugiere por términos y la persona lo
// confirma; el miércoles se abre ya dentro del hilo.
func TestTerceraSesionDelHiloRecibeLosResumenesDeLasDosAnteriores(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	h := crearHilo(t, s, "checkout", "catalogo")
	// Una sesión de otro tema en el mismo repo: no debe colarse en el paquete del hilo.
	guardarObs(t, s, "personal", domain.ObsResumenSesion, "r", "Otro tema: se rotaron las llaves de la api.", enRepo("catalogo"), deSesion("otro"))

	// Lunes: sin hilo. El cierre escribe el resumen y deja la sugerencia por términos.
	sesionDe(t, s, "lunes", enRepoSes("catalogo"))
	_, _, _ = s.RegistrarTurno(ctx, "personal", "lunes", "Arma el carrito del checkout")
	guardarObs(t, s, "personal", domain.ObsResumenSesion, "Resumen del lunes", "Lunes: se armó el carrito del checkout.", enRepo("catalogo"), deSesion("lunes"))
	_ = s.FijarCierre(ctx, "personal", "lunes", domain.CierreHecho, "Lunes: se armó el carrito del checkout.")
	if id, err := s.SugerirHiloPorTerminos(ctx, "personal", "lunes"); err != nil || id != h.ID {
		t.Fatalf("el cierre del lunes sugiere el hilo: %q %v", id, err)
	}
	if _, _, err := s.AsignarHilo(ctx, "personal", "lunes", h.ID); err != nil { // la persona confirma
		t.Fatal(err)
	}

	// Miércoles: se abre ya en el hilo; su cierre escribe el resumen con el hilo.
	sesionDe(t, s, "miercoles", enRepoSes("catalogo"), func(x *domain.Sesion) { x.Hilo = h.ID })
	guardarObs(t, s, "personal", domain.ObsResumenSesion, "Resumen del miércoles", "Miércoles: se integró el pago con tarjeta.", enRepo("catalogo"), enHilo(h.ID), deSesion("miercoles"))

	// Viernes: la tercera sesión del hilo.
	sesionDe(t, s, "viernes", enRepoSes("catalogo"), func(x *domain.Sesion) { x.Hilo = h.ID })
	p, err := s.Paquete(ctx, EntradaPaquete{Workspace: "personal", Sesion: "viernes", Repo: "catalogo", Hilo: h.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, quiere := range []string{"Lunes: se armó el carrito del checkout", "Miércoles: se integró el pago con tarjeta"} {
		if !strings.Contains(p.Texto, quiere) {
			t.Errorf("la tercera sesión debía recibir %q:\n%s", quiere, p.Texto)
		}
	}
	if strings.Contains(p.Texto, "rotaron las llaves") {
		t.Errorf("lo de otro tema no entra en el paquete del hilo:\n%s", p.Texto)
	}
}

func TestAsignarATarjetaAnotaElHilo(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	h := crearHilo(t, s, "checkout")
	sesionDe(t, s, "s1", func(x *domain.Sesion) { x.Hilo = h.ID })
	guardarObs(t, s, "personal", domain.ObsNota, "n", "algo", enHilo(h.ID))
	if _, _, ok, _ := s.TarjetaDeHilo(ctx, "personal", h.ID); ok {
		t.Fatal("aún no es tarjeta")
	}
	tr, err := s.AsignarATarjeta(ctx, "personal", memstore.OrigenTarjeta{Hilo: h.ID}, "ls", "LS-7")
	if err != nil || len(tr.Sesiones) != 1 || len(tr.Observaciones) != 1 {
		t.Fatalf("asignar: %+v %v", tr, err)
	}
	if tab, tj, ok, err := s.TarjetaDeHilo(ctx, "personal", h.ID); err != nil || !ok || tab != "ls" || tj != "LS-7" {
		t.Fatalf("tarjeta del hilo: %q %q %v %v", tab, tj, ok, err)
	}
}
