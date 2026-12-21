package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// entornoHilos es el entorno de las tarjetas con repos declarados en los workspaces.
func entornoHilos(t *testing.T) *entornoPaquete {
	t.Helper()
	e := nuevoEntornoPaquete(t)
	e.tr.UsarWorkspaces([]workspace.Workspace{
		{Nombre: "personal", Host: "h", Raiz: t.TempDir(), Tablero: workspace.Tablero{ID: "ls", Prefijo: "LS"},
			Repos: workspace.Repos{Gestionados: []string{"catalogo"}, Contexto: []string{"api"}}},
		{Nombre: "empresa", Host: "h", Raiz: t.TempDir(), Repos: workspace.Repos{Gestionados: []string{"core"}}},
	})
	return e
}

func (e *entornoPaquete) hilo(t *testing.T, ws, nombre string, repos ...string) domain.Hilo {
	t.Helper()
	h, err := e.tr.CrearHilo(e.ctx, PeticionHilo{Workspace: ws, Nombre: nombre, Repos: repos})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestCrearYListarHilos(t *testing.T) {
	e := entornoHilos(t)
	h := e.hilo(t, "personal", "Checkout", "catalogo")
	e.hilo(t, "personal", "Notas sueltas")
	otro := e.hilo(t, "personal", "Llaves", "api")
	_, _ = e.tr.CerrarHilo(e.ctx, "personal", otro.ID)

	// Un repo que el workspace no declara, un workspace que no existe y un hilo repetido se rechazan.
	if _, err := e.tr.CrearHilo(e.ctx, PeticionHilo{Workspace: "personal", Nombre: "x", Repos: []string{"core"}}); !errors.Is(err, ErrPeticionMemoria) {
		t.Fatalf("repo ajeno: %v", err)
	}
	if _, err := e.tr.CrearHilo(e.ctx, PeticionHilo{Workspace: "nada", Nombre: "x"}); !errors.Is(err, ErrWorkspaceDesconocido) {
		t.Fatalf("workspace desconocido: %v", err)
	}
	if _, err := e.tr.CrearHilo(e.ctx, PeticionHilo{Workspace: "personal", Nombre: "checkout"}); !errors.Is(err, memoria.ErrHiloDuplicado) {
		t.Fatalf("duplicado: %v", err)
	}
	if _, err := e.tr.CrearHilo(e.ctx, PeticionHilo{Workspace: "empresa", Nombre: "Checkout"}); err != nil {
		t.Fatalf("otro workspace: %v", err)
	}

	// Dos sesiones en el hilo de checkout.
	e.sesion(t, "personal", func(se *domain.Sesion) { se.ID, se.Hilo = "s1", h.ID })
	e.sesion(t, "personal", func(se *domain.Sesion) { se.ID, se.Hilo = "s2", h.ID })

	todos, err := e.tr.ListarHilos(e.ctx, "personal", "", "")
	if err != nil || len(todos) != 3 {
		t.Fatalf("todos: %+v %v", todos, err)
	}
	abiertos, _ := e.tr.ListarHilos(e.ctx, "personal", domain.HiloAbierto, "")
	if len(abiertos) != 2 {
		t.Fatalf("abiertos: %+v", abiertos)
	}
	for _, v := range abiertos {
		if v.ID == h.ID && v.Sesiones != 2 {
			t.Errorf("cuenta de sesiones: %+v", v)
		}
	}
	deCatalogo, _ := e.tr.ListarHilos(e.ctx, "personal", domain.HiloAbierto, "catalogo")
	if len(deCatalogo) != 2 { // el suyo y el que no limita repos
		t.Fatalf("de catalogo: %+v", deCatalogo)
	}
	deApi, _ := e.tr.ListarHilos(e.ctx, "personal", domain.HiloAbierto, "api")
	if len(deApi) != 1 || deApi[0].Nombre != "Notas sueltas" {
		t.Fatalf("de api (el de las llaves está cerrado): %+v", deApi)
	}
	if _, err := e.tr.ListarHilos(e.ctx, "personal", "raro", ""); !errors.Is(err, domain.ErrMemoriaInvalida) {
		t.Fatalf("estado raro: %v", err)
	}
}

func TestAsignarHiloActualizaElRegistroVivo(t *testing.T) {
	e := entornoHilos(t)
	h := e.hilo(t, "personal", "Checkout", "catalogo")
	e.sesion(t, "personal", func(se *domain.Sesion) { se.ID, se.Repo = "s1", "catalogo" })
	e.tr.Sesiones.Registrar(agente.Sesion{ID: "s1", Workspace: "personal", Repo: "catalogo"})

	se, got, err := e.tr.AsignarHilo(e.ctx, "personal", "s1", "checkout") // por nombre
	if err != nil || se.Hilo != h.ID || got.ID != h.ID {
		t.Fatalf("asignar: %+v %+v %v", se, got, err)
	}
	if v, _ := e.tr.Sesiones.Obtener("s1"); v.Hilo != h.ID {
		t.Fatalf("el registro vivo lleva el hilo: %+v", v)
	}
	if _, _, err := e.tr.AsignarHilo(e.ctx, "personal", "s1", ""); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.tr.Sesiones.Obtener("s1"); v.Hilo != "" {
		t.Fatalf("y al quitarlo lo pierde: %+v", v)
	}
	if _, _, err := e.tr.AsignarHilo(e.ctx, "personal", "no-hay", h.ID); !errors.Is(err, memstore.ErrNoEncontrado) {
		t.Fatalf("sesión inexistente: %v", err)
	}
}

func TestSugerenciaDeHiloGuardadaYCandidatas(t *testing.T) {
	e := entornoHilos(t)
	h := e.hilo(t, "personal", "Checkout", "catalogo")
	e.sesion(t, "personal", func(se *domain.Sesion) {
		se.ID, se.Repo, se.Resumen, se.Cierre = "s1", "catalogo", "Se arregló el checkout del carrito.", domain.CierreHecho
	})
	sg, err := e.tr.SugerenciaDeHilo(e.ctx, "personal", "s1")
	if err != nil || sg.Guardada != nil || len(sg.Candidatas) != 1 || sg.Candidatas[0].Hilo.ID != h.ID {
		t.Fatalf("candidatas: %+v %v", sg, err)
	}
	if err := e.tr.ServicioMemoria().SugerirHilo(e.ctx, "personal", "s1", h.ID); err != nil {
		t.Fatal(err)
	}
	if sg, _ := e.tr.SugerenciaDeHilo(e.ctx, "personal", "s1"); sg.Guardada == nil || sg.Guardada.ID != h.ID {
		t.Fatalf("guardada: %+v", sg)
	}
	// Una sesión sin nada que comparar devuelve listas vacías, no nil.
	e.sesion(t, "personal", func(se *domain.Sesion) { se.ID = "vacia" })
	if sg, err := e.tr.SugerenciaDeHilo(e.ctx, "personal", "vacia"); err != nil || sg.Candidatas == nil || len(sg.Candidatas) != 0 {
		t.Fatalf("vacía: %+v %v", sg, err)
	}
}

func TestConvertirHiloEnTarjeta(t *testing.T) {
	e := entornoHilos(t)
	h := e.hilo(t, "personal", "Checkout del cliente", "catalogo")
	fin := time.Now().Add(time.Hour)
	e.sesion(t, "personal", func(se *domain.Sesion) {
		se.ID, se.Hilo, se.Repo, se.Fin, se.Resultado = "lunes", h.ID, "catalogo", fin, "terminada"
	})
	e.sesion(t, "personal", func(se *domain.Sesion) { se.ID, se.Hilo, se.Repo = "viva", h.ID, "catalogo" }) // sigue en curso
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsNota, Titulo: "Se armó el carrito", Hilo: h.ID, Repo: "catalogo", Sesion: "lunes"})
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsDecision, Titulo: "Cobrar al confirmar", Texto: "evita cobros dobles", Hilo: h.ID, Repo: "catalogo", Sesion: "lunes", Tema: "checkout/cobro"})
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsProblema, Titulo: "El botón no responde en móvil", Hilo: h.ID, Sesion: "lunes"})
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsResumenSesion, Titulo: "Resumen", Texto: "Lunes: carrito.", Hilo: h.ID, Sesion: "lunes"})
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsNota, Titulo: "De otro hilo", Repo: "catalogo"})

	res, err := e.tr.ConvertirEnTarjeta(e.ctx, PeticionConversion{Workspace: "personal", Hilo: "checkout del cliente", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	if res.Tarjeta.ID == "" || res.Tarjeta.Titulo != "Checkout del cliente" || len(res.Avisos) != 0 {
		t.Fatalf("tarjeta: %+v avisos=%v", res.Tarjeta, res.Avisos)
	}
	if res.Sesiones != 2 || res.Observaciones != 4 {
		t.Fatalf("traspaso: %d sesiones, %d observaciones", res.Sesiones, res.Observaciones)
	}

	// La memoria: sesiones y observaciones cuelgan de la tarjeta.
	mem, _ := e.tr.Memoria.De("personal")
	for _, id := range []string{"lunes", "viva"} {
		if se, _ := mem.Sesion(e.ctx, id); se.Tarjeta != res.Tarjeta.ID || se.Tablero != "ls" {
			t.Errorf("sesión %s: %+v", id, se)
		}
	}
	colgadas, _ := mem.Buscar(e.ctx, memstore.Consulta{Workspace: "personal", Tarjeta: res.Tarjeta.ID})
	if len(colgadas) != 4 {
		t.Fatalf("observaciones de la tarjeta: %d", len(colgadas))
	}

	// El tablero: la nota, la decisión y el problema se reflejan; la sesión terminada figura en su historial.
	tj, err := e.tr.Svc.Tarjeta("ls", res.Tarjeta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tj.Bitacora) != 1 || !strings.Contains(tj.Bitacora[0].Texto, "Se armó el carrito") {
		t.Errorf("bitácora: %+v", tj.Bitacora)
	}
	if len(tj.Decisiones) != 1 || tj.Decisiones[0].Que != "Cobrar al confirmar" || tj.Decisiones[0].PorQue != "evita cobros dobles" {
		t.Errorf("decisiones: %+v", tj.Decisiones)
	}
	if len(tj.Problemas) != 1 || !strings.Contains(tj.Problemas[0].Texto, "no responde") {
		t.Errorf("problemas: %+v", tj.Problemas)
	}
	if len(tj.SesionIDs) != 1 || tj.SesionIDs[0] != "lunes" || tj.Sesiones[0].Fin.IsZero() {
		t.Errorf("solo la sesión terminada entra al historial: %+v", tj.SesionIDs)
	}

	// Un hilo se convierte una sola vez; el resultado se ve en la lista.
	if _, err := e.tr.ConvertirEnTarjeta(e.ctx, PeticionConversion{Workspace: "personal", Hilo: h.ID, Autor: olga}); !errors.Is(err, memoria.ErrYaEsTarjeta) {
		t.Fatalf("convertir dos veces: %v", err)
	}
	if hs, _ := e.tr.ListarHilos(e.ctx, "personal", "", ""); len(hs) != 1 || hs[0].Tarjeta != res.Tarjeta.ID || hs[0].Sesiones != 2 {
		t.Fatalf("lista: %+v", hs)
	}
	// Una conversión no crea tarjetas de más.
	if ts, _ := e.tr.Svc.Tarjetas("ls"); len(ts) != 2 { // la del entorno y esta
		t.Fatalf("tarjetas: %d", len(ts))
	}
}

// Convertido en tarjeta, el hilo se cierra: deja de ofrecerse (thread_list, el
// arranque, la sugerencia del cierre) y ninguna sesión nueva puede entrar, porque
// el traspaso a la tarjeta es de una sola vez y no alcanzaría a las siguientes.
func TestConvertirHiloEnTarjetaCierraElHilo(t *testing.T) {
	e := entornoHilos(t)
	h := e.hilo(t, "personal", "Checkout del cliente", "catalogo")
	e.sesion(t, "personal", func(se *domain.Sesion) {
		se.ID, se.Hilo, se.Repo, se.Fin = "lunes", h.ID, "catalogo", time.Now().Add(time.Hour)
	})
	e.sesion(t, "personal", func(se *domain.Sesion) { se.ID, se.Repo = "despues", "catalogo" })

	if _, err := e.tr.ConvertirEnTarjeta(e.ctx, PeticionConversion{Workspace: "personal", Hilo: h.ID, Autor: olga}); err != nil {
		t.Fatal(err)
	}
	if hs, _ := e.tr.ListarHilos(e.ctx, "personal", domain.HiloAbierto, ""); len(hs) != 0 {
		t.Errorf("un hilo convertido no sigue abierto: %+v", hs)
	}
	if abiertos, _ := e.tr.ServicioMemoria().HilosAbiertos(e.ctx, "personal", "catalogo"); len(abiertos) != 0 {
		t.Errorf("ni se ofrece a las sesiones nuevas: %+v", abiertos)
	}
	if hs, _ := e.tr.ListarHilos(e.ctx, "personal", domain.HiloCerrado, ""); len(hs) != 1 || hs[0].Tarjeta == "" {
		t.Errorf("sigue en la lista de cerrados, con su tarjeta: %+v", hs)
	}
	if _, _, err := e.tr.AsignarHilo(e.ctx, "personal", "despues", h.ID); !errors.Is(err, memoria.ErrHiloCerrado) {
		t.Errorf("una sesión nueva ya no entra al hilo convertido: %v", err)
	}
}

func TestConvertirSesionEnTarjeta(t *testing.T) {
	e := entornoHilos(t)
	e.sesion(t, "personal", func(se *domain.Sesion) {
		se.ID, se.Repo, se.Fin, se.Resultado = "suelta", "catalogo", time.Now().Add(time.Hour), "terminada"
		se.Resumen = "Se migró el carrito a la nueva API.\nQuedó pendiente el cupón."
	})
	e.sesion(t, "personal", func(se *domain.Sesion) { se.ID = "otra" })
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsNota, Titulo: "Migrado", Sesion: "suelta"})
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsNota, Titulo: "Ajena", Sesion: "otra"})

	res, err := e.tr.ConvertirEnTarjeta(e.ctx, PeticionConversion{Workspace: "personal", Sesion: "suelta", Autor: olga})
	if err != nil || res.Tarjeta.Titulo != "Se migró el carrito a la nueva API." || res.Sesiones != 1 || res.Observaciones != 1 {
		t.Fatalf("convertir: %+v %v", res, err)
	}
	mem, _ := e.tr.Memoria.De("personal")
	if se, _ := mem.Sesion(e.ctx, "otra"); se.Tarjeta != "" {
		t.Errorf("la otra sesión no se toca: %+v", se)
	}
	if _, err := e.tr.ConvertirEnTarjeta(e.ctx, PeticionConversion{Workspace: "personal", Sesion: "suelta", Autor: olga}); !errors.Is(err, memoria.ErrYaEsTarjeta) {
		t.Fatalf("ya cuelga de una tarjeta: %v", err)
	}
	// Con título dado manda el título.
	res, err = e.tr.ConvertirEnTarjeta(e.ctx, PeticionConversion{Workspace: "personal", Sesion: "otra", Titulo: "Mi título", Autor: olga})
	if err != nil || res.Tarjeta.Titulo != "Mi título" {
		t.Fatalf("título dado: %+v %v", res, err)
	}
}

func TestConvertirEnTarjetaValida(t *testing.T) {
	e := entornoHilos(t)
	h := e.hilo(t, "personal", "Checkout")
	hEmp := e.hilo(t, "empresa", "Checkout")
	e.sesion(t, "personal", func(se *domain.Sesion) { se.ID = "sin-texto" })

	casos := []struct {
		nombre string
		p      PeticionConversion
		quiero error
	}{
		{"ni hilo ni sesión", PeticionConversion{Workspace: "personal"}, ErrPeticionMemoria},
		{"los dos", PeticionConversion{Workspace: "personal", Hilo: h.ID, Sesion: "sin-texto"}, ErrPeticionMemoria},
		{"workspace sin tablero", PeticionConversion{Workspace: "empresa", Hilo: hEmp.ID}, ErrPeticionMemoria},
		{"tablero ajeno", PeticionConversion{Workspace: "personal", Hilo: h.ID, Tablero: "otro"}, ErrPeticionMemoria},
		{"hilo inexistente", PeticionConversion{Workspace: "personal", Hilo: "nada"}, memstore.ErrNoEncontrado},
		{"sesión inexistente", PeticionConversion{Workspace: "personal", Sesion: "nada"}, memstore.ErrNoEncontrado},
		{"sin de dónde sacar el título", PeticionConversion{Workspace: "personal", Sesion: "sin-texto"}, ErrPeticionMemoria},
		{"workspace desconocido", PeticionConversion{Workspace: "nada", Hilo: h.ID}, ErrWorkspaceDesconocido},
	}
	for _, c := range casos {
		c.p.Autor = olga
		if _, err := e.tr.ConvertirEnTarjeta(e.ctx, c.p); !errors.Is(err, c.quiero) {
			t.Errorf("%s: %v (quiero %v)", c.nombre, err, c.quiero)
		}
	}
	if ts, _ := e.tr.Svc.Tarjetas("ls"); len(ts) != 1 {
		t.Errorf("ninguna petición inválida crea tarjeta: %d", len(ts))
	}
}

// El criterio de M1.7 de punta a punta en la capa app: tres sesiones del hilo
// «checkout» en días distintos; la tercera arranca con los resúmenes de las dos
// anteriores. La primera se abrió sin hilo y se asignó al confirmar la
// sugerencia del cierre; la segunda se abrió ya en el hilo.
func TestTerceraSesionDelHiloArrancaConLosResumenesDeLasDos(t *testing.T) {
	e := entornoHilos(t)
	h := e.hilo(t, "personal", "checkout", "catalogo")
	c := Contextos{Svc: e.tr.Svc, Trabajo: e.tr}
	dia := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)

	// Lunes: sesión suelta; su cierre deja el resumen y la sugerencia por términos.
	e.sesion(t, "personal", func(se *domain.Sesion) {
		se.ID, se.Repo, se.Inicio, se.Fin = "lunes", "catalogo", dia, dia.Add(time.Hour)
	})
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsResumenSesion, Titulo: "Resumen del lunes", Texto: "Lunes: se armó el carrito del checkout.", Repo: "catalogo", Sesion: "lunes", TS: dia.Add(time.Hour)})
	if err := e.tr.ServicioMemoria().FijarCierre(e.ctx, "personal", "lunes", domain.CierreHecho, "Lunes: se armó el carrito del checkout."); err != nil {
		t.Fatal(err)
	}
	sg, err := e.tr.SugerenciaDeHilo(e.ctx, "personal", "lunes")
	if err != nil || len(sg.Candidatas) == 0 || sg.Candidatas[0].Hilo.ID != h.ID {
		t.Fatalf("el cierre del lunes sugiere el hilo: %+v %v", sg, err)
	}
	if _, _, err := e.tr.AsignarHilo(e.ctx, "personal", "lunes", sg.Candidatas[0].Hilo.ID); err != nil { // la persona confirma
		t.Fatal(err)
	}

	// Miércoles: abierta ya en el hilo, con su resumen.
	e.sesion(t, "personal", func(se *domain.Sesion) {
		se.ID, se.Repo, se.Hilo, se.Inicio, se.Fin = "miercoles", "catalogo", h.ID, dia.AddDate(0, 0, 2), dia.AddDate(0, 0, 2).Add(time.Hour)
	})
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsResumenSesion, Titulo: "Resumen del miércoles", Texto: "Miércoles: se integró el pago con tarjeta.", Repo: "catalogo", Hilo: h.ID, Sesion: "miercoles", TS: dia.AddDate(0, 0, 2).Add(time.Hour)})

	// Otro tema del repo, sin hilo: no debe aparecer en el arranque del hilo.
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsResumenSesion, Titulo: "Resumen de otro tema", Texto: "Otro tema: se rotaron las llaves.", Repo: "catalogo", Sesion: "otro"})

	// Viernes: tercera sesión del hilo.
	e.sesion(t, "personal", func(se *domain.Sesion) {
		se.ID, se.Repo, se.Hilo, se.Inicio = "viernes", "catalogo", h.ID, dia.AddDate(0, 0, 4)
	})
	txt, _, err := c.Inicio(agente.Sesion{ID: "viernes", Workspace: "personal", Repo: "catalogo"})
	if err != nil {
		t.Fatal(err)
	}
	for _, quiere := range []string{"Lunes: se armó el carrito del checkout", "Miércoles: se integró el pago con tarjeta"} {
		if !strings.Contains(txt, quiere) {
			t.Errorf("la tercera sesión debía recibir %q:\n%s", quiere, txt)
		}
	}
	if strings.Contains(txt, "rotaron las llaves") {
		t.Errorf("lo de otro tema no entra:\n%s", txt)
	}
	// Cada resumen lleva el día en que se escribió (lunes 5 y miércoles 7) y el
	// más reciente va primero.
	lunes, miercoles := strings.Index(txt, "2026-10-05 · "), strings.Index(txt, "2026-10-07 · ")
	if lunes < 0 || miercoles < 0 || miercoles > lunes {
		t.Errorf("«Últimas sesiones» debía listar el miércoles (07) antes que el lunes (05):\n%s", txt)
	}
}
