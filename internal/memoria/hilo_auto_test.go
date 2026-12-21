package memoria

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

func enDir(d string) func(*domain.Sesion) { return func(s *domain.Sesion) { s.Dir = d } }

// relojFijo deja el reloj del servicio en un instante que la prueba mueve.
func relojFijo(s *Servicio, t0 time.Time) *time.Time {
	ahora := t0
	s.Reloj = func() time.Time { return ahora }
	return &ahora
}

func hiloDe(t *testing.T, s *Servicio, sesion string) domain.Hilo {
	t.Helper()
	id, ok, err := s.HiloDeSesion(context.Background(), "personal", sesion)
	if err != nil || !ok || id == "" {
		t.Fatalf("la sesión %s no tiene hilo: %q ok=%v err=%v", sesion, id, ok, err)
	}
	h, err := s.Hilo(context.Background(), "personal", id)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestSesionSueltaCreaHiloConCarpeta(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	sesionDe(t, s, "s1", enDir("/work/acme/web/"), enRepoSes("web"))

	a, err := s.AsegurarHilo(ctx, "personal", "s1")
	if err != nil || !a.Creado || a.Propuesto != nil {
		t.Fatalf("asegurar: %+v %v", a, err)
	}
	h := hiloDe(t, s, "s1")
	if h.ID != a.Hilo.ID || h.Carpeta != "/work/acme/web" || h.Nombre != "web" || !h.Activo() || h.UltimoAgente != domain.HerramientaClaude {
		t.Fatalf("hilo: %+v", h)
	}
	if auto, _ := s.HiloEsAuto(ctx, "personal", h.ID); !auto {
		t.Error("el hilo debe figurar como creado solo")
	}

	// Es idempotente: otra llamada devuelve el mismo hilo sin crear otro.
	b, err := s.AsegurarHilo(ctx, "personal", "s1")
	if err != nil || b.Creado || b.Hilo.ID != h.ID {
		t.Fatalf("segunda llamada: %+v %v", b, err)
	}
	if todos, _ := s.Hilos(ctx, "personal", ""); len(todos) != 1 {
		t.Fatalf("hilos: %+v", todos)
	}
}

func TestSegundaSesionEnLaMismaCarpetaProponeElMismoHilo(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	sesionDe(t, s, "s1", enDir("/work/acme/web"))
	primero, err := s.AsegurarHilo(ctx, "personal", "s1")
	if err != nil {
		t.Fatal(err)
	}

	sesionDe(t, s, "s2", enDir("/work/acme/web"))
	seg, err := s.AsegurarHilo(ctx, "personal", "s2")
	if err != nil || !seg.Creado {
		t.Fatalf("segunda: %+v %v", seg, err)
	}
	if seg.Hilo.ID == primero.Hilo.ID || seg.Hilo.Nombre != "web (2)" {
		t.Errorf("cada sesión suelta tiene su hilo, con nombre distinto: %+v", seg.Hilo)
	}
	if seg.Propuesto == nil || seg.Propuesto.Hilo.ID != primero.Hilo.ID || !seg.Propuesto.MismaCarpeta {
		t.Fatalf("debe proponer el hilo de la misma carpeta: %+v", seg.Propuesto)
	}
	// La propuesta queda guardada y la lee quien la pregunte.
	g, ok, err := s.HiloSugerido(ctx, "personal", "s2")
	if err != nil || !ok || g.ID != primero.Hilo.ID {
		t.Fatalf("sugerida: %+v ok=%v %v", g, ok, err)
	}
	if cs, err := s.SugerirHilos(ctx, "personal", "s2"); err != nil || len(cs) != 1 || cs[0].Hilo.ID != primero.Hilo.ID {
		t.Fatalf("candidatos: %+v %v", cs, err)
	}

	// La primera no se propone unirse a la segunda (más nueva): no hay propuestas mutuas.
	if cs, err := s.SugerirHilos(ctx, "personal", "s1"); err != nil || len(cs) != 0 {
		t.Fatalf("la primera no propone a la segunda: %+v %v", cs, err)
	}
	// Un hilo hecho a mano en la misma carpeta, aunque sea más nuevo, sí se propone a las dos.
	manual := crearHilo(t, s, "Web del cliente")
	mem, _ := s.Almacenes.De("personal")
	manual.Carpeta = "/work/acme/web"
	if err := mem.GuardarHilo(ctx, manual); err != nil {
		t.Fatal(err)
	}
	if cs, err := s.SugerirHilos(ctx, "personal", "s1"); err != nil || len(cs) != 1 || cs[0].Hilo.ID != manual.ID {
		t.Fatalf("el hilo manual se propone a la primera: %+v %v", cs, err)
	}

	// Otra carpeta: nada que proponer.
	sesionDe(t, s, "s3", enDir("/work/acme/api"))
	if o, err := s.AsegurarHilo(ctx, "personal", "s3"); err != nil || !o.Creado || o.Propuesto != nil {
		t.Fatalf("otra carpeta: %+v %v", o, err)
	}
}

func TestUnirAlHiloPropuestoBorraElHiloCreadoSolo(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	sesionDe(t, s, "s1", enDir("/work/acme/web"))
	primero, _ := s.AsegurarHilo(ctx, "personal", "s1")
	sesionDe(t, s, "s2", enDir("/work/acme/web"))
	seg, _ := s.AsegurarHilo(ctx, "personal", "s2")

	se, h, err := s.AsignarHilo(ctx, "personal", "s2", seg.Propuesto.Hilo.ID)
	if err != nil || se.Hilo != primero.Hilo.ID || h.ID != primero.Hilo.ID {
		t.Fatalf("unir: %+v %+v %v", se, h, err)
	}
	// El cascarón que se creó solo para s2 ya no existe; el hilo de s1 queda con las dos.
	todos, _ := s.Hilos(ctx, "personal", "")
	if len(todos) != 1 || todos[0].ID != primero.Hilo.ID {
		t.Fatalf("hilos: %+v", todos)
	}
	mem, _ := s.Almacenes.De("personal")
	if _, ok, _ := mem.Meta(ctx, ClaveHiloAuto(seg.Hilo.ID)); ok {
		t.Error("la marca del hilo borrado debe irse con él")
	}
	if ses, _ := mem.ListarSesiones(ctx, memstore.FiltroSesiones{Hilo: primero.Hilo.ID}); len(ses) != 2 {
		t.Fatalf("sesiones del hilo: %+v", ses)
	}
	// Con dos sesiones, el hilo ya no es «de una sola sesión»: no se le propone nada a s1.
	if ok, _ := s.AdmiteSugerenciaDeHilo(ctx, "personal", "s1"); ok {
		t.Error("el hilo con dos sesiones ya no admite propuestas")
	}
	// Sacar a una sesión de un hilo propio que se queda con otras no lo borra.
	if _, _, err := s.AsignarHilo(ctx, "personal", "s2", ""); err != nil {
		t.Fatal(err)
	}
	if todos, _ := s.Hilos(ctx, "personal", ""); len(todos) != 1 {
		t.Fatalf("el hilo con otra sesión se conserva: %+v", todos)
	}
}

func TestSesionSueltaProponePorPalabrasYRenombraConElPrimerMensaje(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	existente := crearHilo(t, s, "Checkout del cliente")

	// La sesión nace sin mensajes: el hilo lleva el nombre de la carpeta, provisional.
	sesionDe(t, s, "s1", enDir("/work/acme/tienda"))
	a, err := s.AsegurarHilo(ctx, "personal", "s1")
	if err != nil || a.Hilo.Nombre != "tienda" || a.Propuesto != nil {
		t.Fatalf("alta: %+v %v", a, err)
	}

	// Con el primer mensaje, el hilo toma su nombre y, como habla del checkout, se propone unirlo.
	if _, ok, err := s.RegistrarTurno(ctx, "personal", "s1", "Arregla el checkout: falla el cobro con descuento\ny revisa los tests"); err != nil || !ok {
		t.Fatalf("turno: ok=%v %v", ok, err)
	}
	h := hiloDe(t, s, "s1")
	if h.ID != a.Hilo.ID || h.Nombre != "Arregla el checkout: falla el cobro con descuento" {
		t.Fatalf("renombrado: %+v", h)
	}
	g, ok, err := s.HiloSugerido(ctx, "personal", "s1")
	if err != nil || !ok || g.ID != existente.ID {
		t.Fatalf("propuesta por palabras: %+v ok=%v %v", g, ok, err)
	}
	// El segundo mensaje no vuelve a renombrar.
	if _, _, err := s.RegistrarTurno(ctx, "personal", "s1", "otra cosa distinta"); err != nil {
		t.Fatal(err)
	}
	if h2 := hiloDe(t, s, "s1"); h2.Nombre != h.Nombre {
		t.Errorf("solo el primer mensaje nombra: %q", h2.Nombre)
	}
}

func TestSesionExternaConMensajesNombraElHiloConElMensaje(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	se := sesionDe(t, s, "ext1", enDir("/work/acme/api"), func(x *domain.Sesion) { x.Origen = domain.OrigenExterna })
	mem, _ := s.Almacenes.De("personal")
	if err := mem.GuardarTurno(ctx, domain.Turno{Sesion: se.ID, N: 1, TS: s.ahora(), Prompt: "Migra el login a OAuth"}); err != nil {
		t.Fatal(err)
	}
	a, err := s.AsegurarHilo(ctx, "personal", "ext1")
	if err != nil || !a.Creado || a.Hilo.Nombre != "Migra el login a OAuth" || a.Hilo.Carpeta != "/work/acme/api" {
		t.Fatalf("externa: %+v %v", a, err)
	}
	if _, ok, _ := mem.Meta(ctx, ClaveHiloNombreProvisional(a.Hilo.ID)); ok {
		t.Error("un nombre sacado del mensaje no es provisional")
	}
}

func TestAsegurarHiloNoTocaLoQueNoLeToca(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	ahora := relojFijo(s, time.Date(2026, 10, 20, 9, 0, 0, 0, time.UTC))
	existente := crearHilo(t, s, "Checkout")

	sesionDe(t, s, "tj", func(x *domain.Sesion) { x.Tablero, x.Tarjeta = "ls", "LS-1" })
	sesionDe(t, s, "ya", func(x *domain.Sesion) { x.Hilo = existente.ID })
	sesionDe(t, s, "imp", func(x *domain.Sesion) { x.Origen = domain.OrigenImport })
	sesionDe(t, s, "vieja", func(x *domain.Sesion) {
		x.Inicio = ahora.AddDate(0, 0, -40)
		x.Fin = ahora.AddDate(0, 0, -39)
	})
	for _, id := range []string{"tj", "imp", "vieja"} {
		a, err := s.AsegurarHilo(ctx, "personal", id)
		if err != nil || a.Creado || a.Hilo.ID != "" {
			t.Errorf("%s no debe recibir hilo: %+v %v", id, a, err)
		}
	}
	if a, err := s.AsegurarHilo(ctx, "personal", "ya"); err != nil || a.Creado || a.Hilo.ID != existente.ID {
		t.Errorf("la que ya tiene hilo lo conserva: %+v %v", a, err)
	}

	// Si la persona la saca del hilo que se le creó solo, no se le crea otro.
	sesionDe(t, s, "s1", enDir("/work/x"))
	a, _ := s.AsegurarHilo(ctx, "personal", "s1")
	if _, _, err := s.AsignarHilo(ctx, "personal", "s1", ""); err != nil {
		t.Fatal(err)
	}
	if b, err := s.AsegurarHilo(ctx, "personal", "s1"); err != nil || b.Creado || b.Hilo.ID != "" {
		t.Fatalf("no se vuelve a crear: %+v %v", b, err)
	}
	if _, err := s.Hilo(ctx, "personal", a.Hilo.ID); err == nil {
		t.Error("el hilo vacío que se creó solo se borra al sacarle la sesión")
	}
	if _, err := s.AsegurarHilo(ctx, "personal", "no-existe"); err == nil {
		t.Error("una sesión que la memoria no conoce es un error")
	}
}

// Un secreto pegado en el primer mensaje no queda como nombre del hilo.
func TestElNombreDelHiloTachaLosSecretosDelPrimerMensaje(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	sesionDe(t, s, "s1", enDir("/work/acme/tienda"))
	if _, err := s.AsegurarHilo(ctx, "personal", "s1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RegistrarTurno(ctx, "personal", "s1", "Prueba con ghp_abcdefghijklmnop1234 el deploy"); err != nil {
		t.Fatal(err)
	}
	if h := hiloDe(t, s, "s1"); strings.Contains(h.Nombre, "ghp_") || !strings.Contains(h.Nombre, "Prueba con") {
		t.Fatalf("renombrado sin tachar: %q", h.Nombre)
	}

	se := sesionDe(t, s, "ext1", enDir("/work/acme/api"), func(x *domain.Sesion) { x.Origen = domain.OrigenExterna })
	mem, _ := s.Almacenes.De("personal")
	if err := mem.GuardarTurno(ctx, domain.Turno{Sesion: se.ID, N: 1, TS: s.ahora(), Prompt: "export API_KEY=supersecreto123 y arranca"}); err != nil {
		t.Fatal(err)
	}
	if a, err := s.AsegurarHilo(ctx, "personal", "ext1"); err != nil || strings.Contains(a.Hilo.Nombre, "supersecreto123") {
		t.Fatalf("externa sin tachar: %+v %v", a, err)
	}
}

func TestHiloSinActividadSeArchivaALos14DiasYVuelveAlRetomar(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	t0 := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	ahora := relojFijo(s, t0)
	mem, _ := s.Almacenes.De("personal")

	sesionDe(t, s, "s1", enDir("/work/acme/web"))
	a, _ := s.AsegurarHilo(ctx, "personal", "s1")
	if err := mem.FijarFin(ctx, "s1", t0.Add(time.Hour), "terminada"); err != nil {
		t.Fatal(err)
	}
	// Otro hilo con una sesión viva: no se archiva aunque pasen los días.
	vivo := crearHilo(t, s, "Migración larga")
	sesionDe(t, s, "s-viva", func(x *domain.Sesion) { x.Hilo = vivo.ID })

	// A los 13 días todavía no.
	*ahora = t0.AddDate(0, 0, 13)
	if hs, err := s.ArchivarInactivos(ctx, "personal"); err != nil || len(hs) != 0 {
		t.Fatalf("13 días: %+v %v", hs, err)
	}
	// A los 15, sí; el de la sesión viva sigue a la vista.
	*ahora = t0.AddDate(0, 0, 15)
	hs, err := s.ArchivarInactivos(ctx, "personal")
	if err != nil || len(hs) != 1 || hs[0].ID != a.Hilo.ID || !hs[0].EstaArchivado() {
		t.Fatalf("15 días: %+v %v", hs, err)
	}
	abiertos, _ := s.Hilos(ctx, "personal", domain.HiloAbierto)
	if len(abiertos) != 1 || abiertos[0].ID != vivo.ID {
		t.Fatalf("abiertos a la vista: %+v", abiertos)
	}
	if arch, _ := s.Hilos(ctx, "personal", memstore.HiloArchivado); len(arch) != 1 || arch[0].ID != a.Hilo.ID {
		t.Fatalf("archivados: %+v", arch)
	}
	// Archivado no es cerrado: sigue admitiendo sesiones.
	if h, _ := s.Hilo(ctx, "personal", a.Hilo.ID); !h.Abierto() {
		t.Error("un hilo archivado sigue abierto")
	}
	// Archivar de nuevo no hace nada.
	if hs, _ := s.ArchivarInactivos(ctx, "personal"); len(hs) != 0 {
		t.Fatalf("segundo barrido: %+v", hs)
	}

	// Retomar la sesión (viva otra vez) lo devuelve a la vista.
	se, _ := mem.Sesion(ctx, "s1")
	se.Fin, se.Resultado = time.Time{}, ""
	if err := mem.GuardarSesion(ctx, se); err != nil {
		t.Fatal(err)
	}
	if abiertos, _ := s.Hilos(ctx, "personal", domain.HiloAbierto); len(abiertos) != 2 {
		t.Fatalf("tras retomar: %+v", abiertos)
	}
}

func TestAsignarUnaSesionAUnHiloArchivadoLoDevuelveALaVista(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	t0 := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	ahora := relojFijo(s, t0)
	h := crearHilo(t, s, "Checkout")
	*ahora = t0.AddDate(0, 0, 20)
	if hs, _ := s.ArchivarInactivos(ctx, "personal"); len(hs) != 1 {
		t.Fatalf("un hilo sin sesiones ni observaciones también se archiva: %+v", hs)
	}
	sesionDe(t, s, "s1")
	if _, _, err := s.AsignarHilo(ctx, "personal", "s1", h.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Hilo(ctx, "personal", h.ID); got.EstaArchivado() {
		t.Fatalf("debe volver: %+v", got)
	}
	// Cerrar un archivado lo saca del archivo.
	*ahora = t0.AddDate(0, 0, 60)
	_, _ = s.ArchivarInactivos(ctx, "personal")
	// s1 sigue viva, así que no se archivó: se cierra y se comprueba que cerrar limpia el archivado.
	c, err := s.CerrarHilo(ctx, "personal", h.ID)
	if err != nil || c.EstaArchivado() || c.Abierto() {
		t.Fatalf("cerrar: %+v %v", c, err)
	}
}

// `hilo set` de una sesión terminada hace más de 14 días a un hilo archivado lo
// devuelve a la vista, y el barrido siguiente no lo vuelve a archivar: asignar
// cuenta como actividad hasta que pasen otros 14 días.
func TestAsignarUnaSesionViejaAUnHiloArchivadoAguantaElBarrido(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	t0 := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	ahora := relojFijo(s, t0)
	mem, _ := s.Almacenes.De("personal")
	h := crearHilo(t, s, "Checkout")
	sesionDe(t, s, "vieja")
	if err := mem.FijarFin(ctx, "vieja", t0.Add(time.Hour), "terminada"); err != nil {
		t.Fatal(err)
	}
	*ahora = t0.AddDate(0, 0, 20)
	if hs, _ := s.ArchivarInactivos(ctx, "personal"); len(hs) != 1 {
		t.Fatalf("se archiva: %+v", hs)
	}
	if _, _, err := s.AsignarHilo(ctx, "personal", "vieja", h.ID); err != nil {
		t.Fatal(err)
	}
	*ahora = t0.AddDate(0, 0, 21)
	if hs, _ := s.ArchivarInactivos(ctx, "personal"); len(hs) != 0 {
		t.Fatalf("el barrido de después de asignar no lo archiva: %+v", hs)
	}
	if got, _ := s.Hilo(ctx, "personal", h.ID); got.EstaArchivado() {
		t.Fatalf("sigue a la vista: %+v", got)
	}
	*ahora = t0.AddDate(0, 0, 35)
	if hs, _ := s.ArchivarInactivos(ctx, "personal"); len(hs) != 1 {
		t.Fatalf("14 días después de asignar, sin más actividad, se archiva: %+v", hs)
	}
}

func TestResumenYUltimoAgenteDelHilo(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	h := crearHilo(t, s, "Checkout")
	sesionDe(t, s, "s1", func(x *domain.Sesion) { x.Hilo = h.ID })
	got, _ := s.Hilo(ctx, "personal", h.ID)
	if got.UltimoAgente != domain.HerramientaClaude || got.Resumen != "" {
		t.Fatalf("tras la primera sesión: %+v", got)
	}
	if err := s.FijarCierre(ctx, "personal", "s1", domain.CierreHecho, "Quedó el cobro con descuento"); err != nil {
		t.Fatal(err)
	}
	// Una sesión posterior de otra herramienta pasa a ser la última.
	sesionDe(t, s, "s2", func(x *domain.Sesion) {
		x.Hilo, x.Herramienta, x.Inicio = h.ID, domain.HerramientaCodex, s.ahora().Add(time.Hour)
	})
	got, _ = s.Hilo(ctx, "personal", h.ID)
	if got.UltimoAgente != domain.HerramientaCodex || got.Resumen != "Quedó el cobro con descuento" {
		t.Fatalf("hilo: %+v", got)
	}
	// El hilo muestra el resumen de su sesión MÁS RECIENTE (por inicio), no el de
	// la última que se escribió: s2 es la posterior a todas.
	if err := s.FijarCierre(ctx, "personal", "s2", domain.CierreHecho, "Quedó el pago con tarjeta"); err != nil {
		t.Fatal(err)
	}
	// Asignar una sesión más antigua que s2, con otro resumen, no pisa el de s2.
	sesionDe(t, s, "s3", func(x *domain.Sesion) { x.Resumen = "aaaaa"; x.Inicio = s.ahora().Add(-time.Hour) })
	if _, _, err := s.AsignarHilo(ctx, "personal", "s3", h.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.Hilo(ctx, "personal", h.ID); got.Resumen != "Quedó el pago con tarjeta" {
		t.Fatalf("una sesión anterior no pisa el resumen al asignarse: %+v", got)
	}
	// Tampoco el cierre tardío de una sesión anterior.
	if err := s.FijarCierre(ctx, "personal", "s1", domain.CierreHecho, "Cierre tardío de la primera"); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.Hilo(ctx, "personal", h.ID); got.Resumen != "Quedó el pago con tarjeta" {
		t.Fatalf("el cierre de una sesión anterior no pisa el resumen: %+v", got)
	}
	// Una posterior sí lo cambia.
	sesionDe(t, s, "s4", func(x *domain.Sesion) {
		x.Hilo, x.Resumen, x.Inicio = h.ID, "lo último", s.ahora().Add(2*time.Hour)
	})
	if got, _ = s.Hilo(ctx, "personal", h.ID); got.Resumen != "lo último" {
		t.Fatalf("la sesión más reciente fija el resumen: %+v", got)
	}
}

// Un hilo que se creó solo para la sesión nace vacío: no debe esconder lo que el
// repo ya tiene guardado. En cuanto otra sesión se une, deja de ser «solo de la
// sesión» y vuelve a acotar el paquete a lo suyo.
func TestPaqueteDeUnHiloAutoSoloSumaLoDelRepo(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	sesionDe(t, s, "s1", enRepoSes("catalogo"), enDir("/work/acme/tienda"))
	a, err := s.AsegurarHilo(ctx, "personal", "s1")
	if err != nil || !a.Creado {
		t.Fatalf("asegurar: %+v %v", a, err)
	}
	guardarObs(t, s, "personal", domain.ObsDecision, "Decisión del repo", "x", enRepo("catalogo"))
	guardarObs(t, s, "personal", domain.ObsResumenSesion, "r", "Resumen de otra sesión del repo.", enRepo("catalogo"), deSesion("vieja"))
	guardarObs(t, s, "personal", domain.ObsDecision, "Decisión del hilo auto", "y", enRepo("catalogo"), enHilo(a.Hilo.ID), deSesion("s1"))
	guardarObs(t, s, "personal", domain.ObsResumenSesion, "r", "Resumen propio del hilo.", enRepo("catalogo"), enHilo(a.Hilo.ID), deSesion("s1"))

	p, err := s.Paquete(ctx, EntradaPaquete{Workspace: "personal", Sesion: "s1", Repo: "catalogo", Hilo: a.Hilo.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, quiere := range []string{"Decisión del repo", "Decisión del hilo auto", "Resumen de otra sesión del repo"} {
		if !strings.Contains(p.Texto, quiere) {
			t.Errorf("el hilo auto solo debía sumar lo del repo, falta %q:\n%s", quiere, p.Texto)
		}
	}
	if strings.Contains(p.Texto, "Resumen propio del hilo") {
		t.Errorf("la sesión no recibe su propio resumen:\n%s", p.Texto)
	}

	// Otra sesión se une: el hilo ya es de dos y acota el paquete.
	sesionDe(t, s, "s2", enRepoSes("catalogo"), enDir("/work/acme/tienda"))
	mem, _ := s.Almacenes.De("personal")
	if _, _, err := mem.AsignarHilo(ctx, "s2", a.Hilo.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	p, err = s.Paquete(ctx, EntradaPaquete{Workspace: "personal", Sesion: "s1", Repo: "catalogo", Hilo: a.Hilo.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Texto, "Decisión del hilo auto") || strings.Contains(p.Texto, "Decisión del repo") {
		t.Errorf("con dos sesiones el hilo acota a lo suyo:\n%s", p.Texto)
	}
}

// Si falla meter la sesión en su hilo, no queda un hilo huérfano en la lista ni la
// sesión marcada como «ya tuvo hilo»: el siguiente intento lo crea normal.
func TestAsegurarHiloQueFallaNoDejaHuerfanoNiMarca(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	sesionDe(t, s, "s1", enDir("/work/acme/web"))
	mem, err := s.Almacenes.De("personal")
	if err != nil {
		t.Fatal(err)
	}
	// Un disparador en otra conexión hace fallar el UPDATE que mete la sesión en el hilo.
	db, err := sql.Open("sqlite", "file:"+filepath.Join(s.Almacenes.Dir, "personal", memstore.ArchivoMemoria))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER falla_asignar BEFORE UPDATE OF hilo ON sesiones BEGIN SELECT RAISE(ABORT, 'falla de prueba'); END`); err != nil {
		t.Fatal(err)
	}

	if _, err := s.AsegurarHilo(ctx, "personal", "s1"); err == nil {
		t.Fatal("debía fallar al asignar")
	}
	if hs, _ := s.Hilos(ctx, "personal", ""); len(hs) != 0 {
		t.Fatalf("no debe quedar un hilo huérfano: %+v", hs)
	}
	if _, ya, _ := mem.Meta(ctx, ClaveHiloAutoSesion("s1")); ya {
		t.Fatal("la sesión no debe quedar marcada como «ya tuvo hilo»")
	}

	if _, err := db.Exec(`DROP TRIGGER falla_asignar`); err != nil {
		t.Fatal(err)
	}
	a, err := s.AsegurarHilo(ctx, "personal", "s1")
	if err != nil || !a.Creado {
		t.Fatalf("el segundo intento crea el hilo: %+v %v", a, err)
	}
	if hs, _ := s.Hilos(ctx, "personal", ""); len(hs) != 1 || hs[0].ID != a.Hilo.ID {
		t.Fatalf("hilos: %+v", hs)
	}
}
