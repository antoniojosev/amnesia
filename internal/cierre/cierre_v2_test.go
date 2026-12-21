package cierre

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
)

func resultadoV2() Resultado {
	return Resultado{
		Bitacora: []string{"Se añadió el endpoint de pagos"},
		Decisiones: []Decision{
			{Que: "Firmar el webhook con HMAC", PorQue: "el proveedor no soporta mTLS", Tema: "nuevo:Pagos / Webhook", Alternativas: []string{"mTLS"}},
			{Que: "Reintentar con backoff exponencial", PorQue: "los fallos son transitorios", Tema: "pagos/reintentos"},
		},
		Convenciones: []Convencion{{Regla: "Los montos viajan en centavos como enteros", Tema: "nuevo:pagos/montos"}},
		Problemas:    []string{"Falta idempotencia en el webhook"},
		Resumen:      "Se montó el webhook de pagos con firma HMAC y reintentos. Falta la idempotencia.",
		HiloSugerido: "h-checkout",
	}
}

func obsDeSesion(t *testing.T, w *Worker, ws, sesion string) map[domain.TipoObs][]domain.Observacion {
	t.Helper()
	rs, err := w.Memoria.Buscar(context.Background(), ws, memstore.Consulta{Sesion: sesion, Limite: 100})
	if err != nil {
		t.Fatal(err)
	}
	out := map[domain.TipoObs][]domain.Observacion{}
	for _, r := range rs {
		out[r.Observacion.Tipo] = append(out[r.Observacion.Tipo], r.Observacion)
	}
	return out
}

// Criterio del hito: una sesión sin tarjeta termina con resumen y decisiones con tema.
func TestSesionSinTarjetaTerminaConResumenYDecisionesConTema(t *testing.T) {
	ej := &ejecutorFalso{res: resultadoV2()}
	w, _, reg, _ := montar(t, ej)
	ctx := context.Background()

	// Un hilo abierto del repo y un tema que ya existe en el workspace.
	mem, _ := w.Memoria.Almacenes.De("personal")
	_ = mem.GuardarHilo(ctx, domain.Hilo{ID: "h-checkout", Workspace: "personal", Nombre: "checkout", Repos: []string{"catalogo"}, Estado: domain.HiloAbierto, Creado: time.Now()})
	_ = mem.GuardarHilo(ctx, domain.Hilo{ID: "h-otro", Workspace: "personal", Nombre: "de otro repo", Repos: []string{"api"}, Estado: domain.HiloAbierto, Creado: time.Now()})
	_ = mem.GuardarTema(ctx, "personal", "pagos/reintentos", "política de reintentos")

	se := domain.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo", Dir: "/wt"}
	sesionEnMemoria(t, w, se, "monta el webhook de pagos", "añade reintentos", "revisa la firma")
	registrarEn(reg, agente.Sesion{ID: "libre", Worktree: "/wt", Workspace: "personal", Repo: "catalogo"}, agente.Terminada)
	reg.Actualizar("libre", func(x *agente.Sesion) { x.UltimoMsg = "Listo el webhook." })

	// Terminó con conversación y sin tocar código: se encola igual (una sola vez).
	s, _ := reg.Obtener("libre")
	w.AlParar(s)
	ts, err := w.Cola.Tomar(time.Now(), 5)
	if err != nil || len(ts) != 1 {
		t.Fatalf("encolado: %v %d", err, len(ts))
	}
	if ts[0].Workspace != "personal" || ts[0].Repo != "catalogo" || ts[0].Tarjeta != "" || ts[0].Tablero != "" {
		t.Fatalf("el trabajo conserva workspace y repo, sin tarjeta: %+v", ts[0])
	}
	if x, _ := mem.Sesion(ctx, "libre"); x.Cierre != domain.CierrePendiente {
		t.Fatalf("la sesión queda con cierre pendiente: %q", x.Cierre)
	}
	w.procesar(ctx, ts[0])

	// Lo que vio el modelo.
	v := ej.visto
	if v.Tarjeta != "" || v.Repo != "catalogo" || !strings.Contains(v.Turnos, "monta el webhook") || !strings.Contains(v.Turnos, "listo: revisa la firma") {
		t.Fatalf("entrada: tarjeta %q repo %q turnos %q", v.Tarjeta, v.Repo, v.Turnos)
	}
	if len(v.Temas) != 1 || !strings.HasPrefix(v.Temas[0], "pagos/reintentos") {
		t.Fatalf("temas ofrecidos: %v", v.Temas)
	}
	if len(v.Hilos) != 1 || v.Hilos[0] != "h-checkout: checkout" {
		t.Fatalf("solo los hilos abiertos del repo: %v", v.Hilos)
	}
	if v.Modelo != "haiku" || v.UltimoMsg != "Listo el webhook." {
		t.Fatalf("modelo/último mensaje: %q %q", v.Modelo, v.UltimoMsg)
	}

	// Lo que quedó en la memoria: autor cierre, repo y sesión, tema normalizado.
	o := obsDeSesion(t, w, "personal", "libre")
	if len(o[domain.ObsResumenSesion]) != 1 || len(o[domain.ObsDecision]) != 2 || len(o[domain.ObsConvencion]) != 1 ||
		len(o[domain.ObsProblema]) != 1 || len(o[domain.ObsNota]) != 1 {
		t.Fatalf("observaciones por tipo: %v", cuenta(o))
	}
	for tipo, l := range o {
		for _, x := range l {
			if x.Autor != domain.AutorObsCierre || x.Repo != "catalogo" || x.Sesion != "libre" || x.Tarjeta != "" || x.Estado != domain.ObsVigente {
				t.Errorf("%s mal ubicada: %+v", tipo, x)
			}
		}
	}
	temas := map[string]bool{}
	for _, d := range o[domain.ObsDecision] {
		temas[d.Tema] = true
		if d.Titulo == "" || d.Texto == "" {
			t.Errorf("decisión sin título o razón: %+v", d)
		}
	}
	if !temas["pagos/webhook"] || !temas["pagos/reintentos"] {
		t.Fatalf("temas de las decisiones (sin «nuevo:», normalizados): %v", temas)
	}
	if d := o[domain.ObsDecision]; !strings.Contains(d[0].Texto+d[1].Texto, "Alternativas descartadas: mTLS") {
		t.Errorf("las alternativas se guardan en el texto: %+v", d)
	}
	if c := o[domain.ObsConvencion][0]; c.Tema != "pagos/montos" {
		t.Errorf("convención: %+v", c)
	}
	// Los temas nuevos quedan en la lista del workspace para el próximo cierre.
	lista, _ := mem.Temas(ctx, "personal")
	claves := []string{}
	for _, x := range lista {
		claves = append(claves, x.Clave)
	}
	if got := strings.Join(claves, ","); got != "pagos/montos,pagos/reintentos,pagos/webhook" {
		t.Fatalf("temas del workspace: %s", got)
	}

	// La sesión: cierre hecho con su resumen, y la sugerencia de hilo guardada.
	x, _ := mem.Sesion(ctx, "libre")
	if x.Cierre != domain.CierreHecho || !strings.HasPrefix(x.Resumen, "Se montó el webhook") {
		t.Fatalf("sesión tras el cierre: %q %q", x.Cierre, x.Resumen)
	}
	if h, ok, _ := mem.Meta(ctx, memoria.ClaveHiloSugerido("libre")); !ok || h != "h-checkout" {
		t.Fatalf("hilo sugerido: %q %v", h, ok)
	}
	if l, _ := w.Cola.Listar("", "", 5); l[0].Estado != Hecho {
		t.Fatalf("cola: %+v", l[0])
	}
	// Ya hay cierre: otro Stop o SessionEnd no lo vuelve a pedir.
	w.AlParar(s)
	if l, _ := w.Cola.Listar("", "", 5); len(l) != 1 {
		t.Fatalf("no se vuelve a encolar: %d", len(l))
	}
}

// registrarEn registra la sesión y la deja en el estado dado (Registrar la crea en «preparando»).
func registrarEn(reg *agente.Registro, s agente.Sesion, estado agente.Estado) {
	reg.Registrar(s)
	reg.Actualizar(s.ID, func(x *agente.Sesion) { x.Estado = estado })
}

func cuenta(o map[domain.TipoObs][]domain.Observacion) string {
	var b strings.Builder
	for t, l := range o {
		fmt.Fprintf(&b, "%s=%d ", t, len(l))
	}
	return b.String()
}

func TestHiloSugeridoNoOfrecidoSeIgnora(t *testing.T) {
	ej := &ejecutorFalso{res: resultadoV2()} // sugiere h-checkout, que no existe
	w, _, reg, _ := montar(t, ej)
	sesionEnMemoria(t, w, domain.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, "hola")
	registrarEn(reg, agente.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, agente.Idle)
	if err := w.Cola.Encolar(Trabajo{Sesion: "libre", Workspace: "personal", Repo: "catalogo"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	ts, _ := w.Cola.Tomar(time.Now(), 1)
	w.procesar(context.Background(), ts[0])
	mem, _ := w.Memoria.Almacenes.De("personal")
	if _, ok, _ := mem.Meta(context.Background(), memoria.ClaveHiloSugerido("libre")); ok {
		t.Fatal("un hilo que no se ofreció (inventado por el modelo) no se guarda")
	}
	if x, _ := mem.Sesion(context.Background(), "libre"); x.Cierre != domain.CierreHecho {
		t.Fatalf("el cierre se completa igual: %q", x.Cierre)
	}
}

func TestSesionConTarjetaEscribeEnMemoriaYReflejaAlTablero(t *testing.T) {
	ej := &ejecutorFalso{res: resultadoV2()}
	ej.res.HiloSugerido = ""
	ej.res.CasillasCumplidas = []int{1}
	w, svc, reg, id := montar(t, ej)
	sesionEnMemoria(t, w, domain.Sesion{ID: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id}, "haz el filtro")
	reg.Actualizar("s1", func(x *agente.Sesion) { x.Estado = agente.Idle })
	_ = w.Cola.Encolar(Trabajo{Sesion: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id, Worktree: "/wt"}, time.Now())
	ts, _ := w.Cola.Tomar(time.Now(), 1)
	w.procesar(context.Background(), ts[0])

	if !strings.Contains(ej.visto.Tarjeta, "1. [ ] filtra por estado") || !strings.Contains(ej.visto.Turnos, "haz el filtro") {
		t.Fatalf("con tarjeta, el modelo recibe tarjeta y conversación: %+v", ej.visto)
	}
	o := obsDeSesion(t, w, "personal", "s1")
	for _, x := range append(o[domain.ObsDecision], o[domain.ObsNota]...) {
		if x.Tarjeta != id {
			t.Errorf("la observación cuelga de la tarjeta: %+v", x)
		}
	}
	tj, _ := svc.Tarjeta("per", id)
	// Reflejo: 1 nota, 2 decisiones (+1 de antes), 1 problema; la convención y el resumen solo en memoria.
	if len(tj.Bitacora) != 1 || len(tj.Decisiones) != 3 || len(tj.Problemas) != 1 || !tj.Spec[0].HechoCuando[0].Marcada || tj.Cierre != domain.CierreHecho {
		t.Fatalf("tarjeta: bit %d dec %d prob %d cierre %q", len(tj.Bitacora), len(tj.Decisiones), len(tj.Problemas), tj.Cierre)
	}
	for _, d := range tj.Decisiones {
		if d.Que == "Firmar el webhook con HMAC" && len(d.Alternativas) != 1 {
			t.Errorf("las alternativas viajan al tablero: %+v", d)
		}
	}
}

func TestCierreEsIdempotenteAnteUnReintento(t *testing.T) {
	ej := &ejecutorFalso{res: resultadoV2()}
	w, _, reg, _ := montar(t, ej)
	sesionEnMemoria(t, w, domain.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, "hola")
	registrarEn(reg, agente.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, agente.Idle)
	tj := Trabajo{Sesion: "libre", Workspace: "personal", Repo: "catalogo"}
	for i := 0; i < 2; i++ { // un intento que escribió todo y no alcanzó a marcarse como hecho
		if err := w.aplicar(context.Background(), tj, domain.Tarjeta{}, ej.res, nil); err != nil {
			t.Fatal(err)
		}
	}
	o := obsDeSesion(t, w, "personal", "libre")
	if len(o[domain.ObsDecision]) != 2 || len(o[domain.ObsNota]) != 1 || len(o[domain.ObsResumenSesion]) != 1 || len(o[domain.ObsProblema]) != 1 || len(o[domain.ObsConvencion]) != 1 {
		t.Fatalf("sin duplicados: %v", cuenta(o))
	}
}

func TestDecisionNuevaConElMismoTemaReemplazaALaAnterior(t *testing.T) {
	ej := &ejecutorFalso{}
	w, _, _, _ := montar(t, ej)
	sesionEnMemoria(t, w, domain.Sesion{ID: "a", Workspace: "personal", Repo: "catalogo"})
	sesionEnMemoria(t, w, domain.Sesion{ID: "b", Workspace: "personal", Repo: "catalogo"})
	cierre := func(sesion, que string) {
		r := Resultado{Resumen: "x", Decisiones: []Decision{{Que: que, PorQue: "porque", Tema: "auth/sesiones"}}}
		if err := w.aplicar(context.Background(), Trabajo{Sesion: sesion, Workspace: "personal", Repo: "catalogo"}, domain.Tarjeta{}, r, nil); err != nil {
			t.Fatal(err)
		}
	}
	cierre("a", "Sesiones en cookie")
	cierre("b", "Sesiones con JWT")
	vig, _ := w.Memoria.Buscar(context.Background(), "personal", memstore.Consulta{Tema: "auth/sesiones", Estados: []domain.EstadoObs{domain.ObsVigente}})
	if len(vig) != 1 || vig[0].Observacion.Titulo != "Sesiones con JWT" {
		t.Fatalf("solo la última queda vigente: %+v", vig)
	}
}

func TestSinNadaQueContarNoLlamaAlModeloNiDejaCierrePendiente(t *testing.T) {
	ej := &ejecutorFalso{}
	w, _, reg, _ := montar(t, ej)
	w.Fuente = fuenteSinDiff{}
	sesionEnMemoria(t, w, domain.Sesion{ID: "vacia", Workspace: "personal", Cierre: domain.CierrePendiente})
	registrarEn(reg, agente.Sesion{ID: "vacia", Workspace: "personal"}, agente.Terminada)
	_ = w.Cola.Encolar(Trabajo{Sesion: "vacia", Workspace: "personal"}, time.Now())
	ts, _ := w.Cola.Tomar(time.Now(), 1)
	w.procesar(context.Background(), ts[0])
	if ej.llamas != 0 {
		t.Fatal("sin diff, sin mensaje y sin turnos no hay a quién preguntar")
	}
	mem, _ := w.Memoria.Almacenes.De("personal")
	if x, _ := mem.Sesion(context.Background(), "vacia"); x.Cierre != domain.CierreNinguno {
		t.Fatalf("el cierre pendiente se limpia: %q", x.Cierre)
	}
}

type fuenteSinDiff struct{ fuenteFalsa }

func (fuenteSinDiff) Diff(context.Context, string, string) (string, error) { return "", nil }

func TestSesionTerminadaSinConversacionNoSeEncola(t *testing.T) {
	ej := &ejecutorFalso{}
	w, _, reg, _ := montar(t, ej)
	sesionEnMemoria(t, w, domain.Sesion{ID: "muda", Workspace: "personal"}) // sin turnos
	registrarEn(reg, agente.Sesion{ID: "muda", Workspace: "personal"}, agente.Terminada)
	s, _ := reg.Obtener("muda")
	w.AlParar(s)
	if l, _ := w.Cola.Listar("", "", 5); len(l) != 0 {
		t.Fatalf("sin turnos ni código no hay cierre: %+v", l)
	}
}

// Criterio: reintentos 2 con Haiku y el tercero con Sonnet.
func TestReintentosDosConHaikuYElTerceroConSonnet(t *testing.T) {
	ej := &ejecutorFalso{res: resultadoV2(), fallan: 2}
	ej.res.HiloSugerido = ""
	w, _, reg, _ := montar(t, ej)
	sesionEnMemoria(t, w, domain.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, "hola")
	registrarEn(reg, agente.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, agente.Idle)
	_ = w.Cola.Encolar(Trabajo{Sesion: "libre", Workspace: "personal", Repo: "catalogo"}, time.Now())
	for i := 0; i < 3; i++ {
		ts, _ := w.Cola.Tomar(time.Now().Add(time.Hour*time.Duration(i+1)), 1)
		if len(ts) != 1 {
			t.Fatalf("intento %d: sin trabajo", i+1)
		}
		w.procesar(context.Background(), ts[0])
	}
	if got := strings.Join(ej.modelos, ","); got != "haiku,haiku,sonnet" {
		t.Fatalf("modelos por intento: %s", got)
	}
	l, _ := w.Cola.Listar("", "", 5)
	if l[0].Estado != Hecho || l[0].Intentos != 3 {
		t.Fatalf("el tercero (Sonnet) lo completa: %+v", l[0])
	}
	mem, _ := w.Memoria.Almacenes.De("personal")
	if x, _ := mem.Sesion(context.Background(), "libre"); x.Cierre != domain.CierreHecho {
		t.Fatalf("sesión: %q", x.Cierre)
	}
}

func TestFalloDefinitivoMarcaLaSesionSinTarjetaComoFallida(t *testing.T) {
	ej := &ejecutorFalso{err: fmt.Errorf("sin red")}
	w, _, reg, _ := montar(t, ej)
	sesionEnMemoria(t, w, domain.Sesion{ID: "libre", Workspace: "personal"}, "hola")
	registrarEn(reg, agente.Sesion{ID: "libre", Workspace: "personal"}, agente.Idle)
	_ = w.Cola.Encolar(Trabajo{Sesion: "libre", Workspace: "personal"}, time.Now())
	for i := 0; i < 3; i++ {
		ts, _ := w.Cola.Tomar(time.Now().Add(time.Hour*time.Duration(i+1)), 1)
		w.procesar(context.Background(), ts[0]) // sin tarjeta: no debe tocar el tablero
	}
	mem, _ := w.Memoria.Almacenes.De("personal")
	if x, _ := mem.Sesion(context.Background(), "libre"); x.Cierre != domain.CierreFallido {
		t.Fatalf("sesión: %q", x.Cierre)
	}
	if l, _ := w.Cola.Listar("", "", 5); l[0].Estado != Fallido {
		t.Fatalf("cola: %+v", l[0])
	}
}

func TestModeloIntento(t *testing.T) {
	for _, c := range []struct {
		base    string
		intento int
		want    string
	}{
		{"haiku", 1, "haiku"}, {"haiku", 2, "haiku"}, {"haiku", 3, "sonnet"}, {"haiku", 4, "sonnet"},
		{"", 1, ""}, {"", 3, "sonnet"},
		{"claude-haiku-4-5", 3, "sonnet"},
		{"opus", 3, "opus"}, {"sonnet", 3, "sonnet"}, {"opusplan", 3, "opusplan"},
	} {
		if got := ModeloIntento(c.base, c.intento); got != c.want {
			t.Errorf("ModeloIntento(%q, %d) = %q, quería %q", c.base, c.intento, got, c.want)
		}
	}
}

func TestResultadoValidar(t *testing.T) {
	ok := resultadoV2()
	if err := ok.Validar(); err != nil {
		t.Fatalf("válido: %v", err)
	}
	for nombre, mut := range map[string]func(*Resultado){
		"sin resumen":           func(r *Resultado) { r.Resumen = "  " },
		"decisión sin tema":     func(r *Resultado) { r.Decisiones[0].Tema = "" },
		"tema solo con prefijo": func(r *Resultado) { r.Decisiones[0].Tema = "nuevo:  " },
		"tema larguísimo":       func(r *Resultado) { r.Decisiones[1].Tema = strings.Repeat("a", 81) },
		"convención sin tema":   func(r *Resultado) { r.Convenciones[0].Tema = "" },
	} {
		r := resultadoV2()
		mut(&r)
		if err := r.Validar(); err == nil {
			t.Errorf("%s: debe fallar", nombre)
		}
	}
	// Una decisión vacía se ignora al aplicar, no invalida el cierre.
	r := resultadoV2()
	r.Decisiones = append(r.Decisiones, Decision{})
	if err := r.Validar(); err != nil {
		t.Errorf("decisión vacía: %v", err)
	}
	for in, want := range map[string]string{"nuevo:Pagos / Webhook": "pagos/webhook", "NUEVO: a/b": "a/b", " pagos/x ": "pagos/x", "": ""} {
		if got := TemaDeCierre(in); got != want {
			t.Errorf("TemaDeCierre(%q) = %q, quería %q", in, got, want)
		}
	}
}

func TestComponerConYSinTarjeta(t *testing.T) {
	sin := componer(Entrada{Repo: "catalogo", Turnos: "## Turno 1\nPersona: hola", Temas: []string{"a/b", "c/d"}, Hilos: []string{"h1: checkout"}, Diff: "+x", UltimoMsg: "ok"})
	for _, quiero := range []string{"(esta sesión no tiene tarjeta)", "<repo>\ncatalogo\n</repo>", "a/b\nc/d", "h1: checkout", "Persona: hola", "<diff>\n+x"} {
		if !strings.Contains(sin, quiero) {
			t.Errorf("falta %q", quiero)
		}
	}
	con := componer(Entrada{Tarjeta: "PER-001: Mapa"})
	if strings.Contains(con, "<tarjeta>\n(esta sesión no tiene tarjeta)") || !strings.Contains(con, "<tarjeta>\nPER-001: Mapa") {
		t.Error("con tarjeta va la tarjeta")
	}
}

// Una cola creada antes del cierre v2 (sin workspace, repo ni hilo) se migra sin perder trabajos.
func TestColaViejaSeMigra(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "amnesia.db")
	db, err := sql.Open("sqlite", "file:"+ruta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE cierres(
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		sesion TEXT NOT NULL, tablero TEXT NOT NULL, tarjeta TEXT NOT NULL, worktree TEXT NOT NULL,
		ultimo_msg TEXT NOT NULL DEFAULT '', estado TEXT NOT NULL, intentos INTEGER NOT NULL DEFAULT 0,
		ejecutar INTEGER NOT NULL, error TEXT NOT NULL DEFAULT '', creado INTEGER NOT NULL);
		CREATE UNIQUE INDEX cierres_pendiente ON cierres(sesion) WHERE estado IN ('pendiente','corriendo');
		INSERT INTO cierres(sesion, tablero, tarjeta, worktree, ultimo_msg, estado, ejecutar, creado)
		VALUES('vieja','per','PER-001','/wt','msg','pendiente',1,1);`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	c, err := Abrir(ruta)
	if err != nil {
		t.Fatalf("abrir una cola vieja: %v", err)
	}
	defer c.Cerrar()
	ts, err := c.Tomar(time.Now(), 5)
	if err != nil || len(ts) != 1 || ts[0].Sesion != "vieja" || ts[0].Tarjeta != "PER-001" || ts[0].Workspace != "" {
		t.Fatalf("el trabajo viejo sigue ahí: %+v %v", ts, err)
	}
	// Y ya admite sesiones sin tarjeta con workspace.
	if err := c.Encolar(Trabajo{Sesion: "nueva", Workspace: "personal", Repo: "catalogo", Hilo: "h1", Worktree: "/x"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	l, _ := c.Listar("", "", 10)
	if len(l) != 2 || l[0].Sesion != "nueva" || l[0].Workspace != "personal" || l[0].Repo != "catalogo" || l[0].Hilo != "h1" || l[0].Tarjeta != "" {
		t.Fatalf("listado: %+v", l)
	}
	// Reabrir es idempotente.
	c.Cerrar()
	c2, err := Abrir(ruta)
	if err != nil {
		t.Fatal(err)
	}
	c2.Cerrar()
}

func TestEncolarActualizaWorkspaceRepoYHilo(t *testing.T) {
	c, err := Abrir(filepath.Join(t.TempDir(), "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Cerrar()
	_ = c.Encolar(Trabajo{Sesion: "s", Workspace: "personal", Repo: "a", Worktree: "/x"}, time.Now())
	_ = c.Encolar(Trabajo{Sesion: "s", Hilo: "h1", Worktree: "/x"}, time.Now()) // el hilo se asignó entre tanto
	l, _ := c.Listar("", "", 10)
	if len(l) != 1 || l[0].Workspace != "personal" || l[0].Repo != "a" || l[0].Hilo != "h1" {
		t.Fatalf("un pendiente por sesión, sin perder datos: %+v", l)
	}
}
