package cierre

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
)

// ---- temas repetidos dentro de un cierre ----

func TestValidarRechazaTemasRepetidosEnElMismoCierre(t *testing.T) {
	for nombre, c := range map[string]struct {
		mut  func(*Resultado)
		want string
	}{
		"dos decisiones, mismo tema": {func(r *Resultado) { r.Decisiones[1].Tema = "pagos/webhook" }, "decisión 2 repite el tema"},
		"mismo tema tras normalizar": {func(r *Resultado) {
			r.Decisiones[0].Tema, r.Decisiones[1].Tema = "nuevo:Pagos / Webhook", " pagos/webhook"
		}, "repite el tema \"pagos/webhook\""},
		"el prefijo nuevo: no distingue": {func(r *Resultado) { r.Decisiones[0].Tema, r.Decisiones[1].Tema = "nuevo:a/b", "a/b" }, "decisión 2"},
		"dos convenciones, mismo tema": {func(r *Resultado) {
			r.Convenciones = append(r.Convenciones, Convencion{Regla: "Otra regla de montos", Tema: "pagos/montos"})
		}, "convención 2 repite el tema"},
	} {
		r := resultadoV2()
		c.mut(&r)
		err := r.Validar()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: quería un error con %q, obtuve %v", nombre, c.want, err)
		}
	}

	// Lo que no se aplica no pisa a nadie: una decisión vacía o sin razón, o el mismo
	// tema en una decisión y en una convención (tipos distintos), no es un choque.
	r := resultadoV2()
	r.Decisiones = append(r.Decisiones,
		Decision{Tema: "pagos/webhook"},
		Decision{Que: "algo", PorQue: " ", Tema: "pagos/webhook"})
	r.Convenciones = append(r.Convenciones, Convencion{Regla: " ", Tema: "pagos/montos"})
	r.Convenciones[0].Tema = "pagos/webhook" // misma clave que la decisión 1, pero otro tipo
	if err := r.Validar(); err != nil {
		t.Errorf("no es un choque: %v", err)
	}
}

// Con dos decisiones de un mismo tema, aplicar sin validar perdería una: es lo que
// Validar evita. El test fija la razón (un solo vigente por tema, tipo y repo).
func TestSinValidarDosDecisionesDelMismoTemaDejanUnaSolaVigente(t *testing.T) {
	w, _, _, _ := montar(t, &ejecutorFalso{})
	sesionEnMemoria(t, w, domain.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"})
	r := Resultado{Resumen: "x", Decisiones: []Decision{
		{Que: "Firmar el webhook con HMAC", PorQue: "a", Tema: "pagos/webhook"},
		{Que: "Reintentar el webhook con backoff", PorQue: "b", Tema: "pagos/webhook"},
	}}
	if err := r.Validar(); err == nil {
		t.Fatal("Validar debe rechazarlo")
	}
	if err := w.aplicar(context.Background(), Trabajo{Sesion: "libre", Workspace: "personal", Repo: "catalogo"}, domain.Tarjeta{}, r, nil); err != nil {
		t.Fatal(err)
	}
	if n := len(obsDeSesion(t, w, "personal", "libre")[domain.ObsDecision]); n != 2 {
		t.Fatalf("las dos se guardan: %d", n)
	}
	vig, err := w.Memoria.Buscar(context.Background(), "personal", memstoreVigentesDecision())
	if err != nil {
		t.Fatal(err)
	}
	if len(vig) != 1 || vig[0].Observacion.Titulo != "Reintentar el webhook con backoff" {
		t.Fatalf("la segunda reemplaza a la primera y queda una sola vigente: %+v", vig)
	}
}

// La captura real con la que Haiku dio el mismo tema a dos decisiones no valida:
// el cierre se reintenta y el tercer intento (Sonnet) lo deja con 2 decisiones vigentes.
func TestTemaRepetidoDeHaikuSeReintentaYSonnetLoCompleta(t *testing.T) {
	c := nuevoClaudeFalso(t, "claude_p_tema_repetido.json", "claude_p_ok.json")
	if _, err := c.ejecutor().Ejecutar(context.Background(), entradaDePrueba(c, "haiku")); err == nil || !strings.Contains(err.Error(), "repite el tema") {
		t.Fatalf("el ejecutor rechaza el tema repetido: %v", err)
	}
	_ = os.Remove(c.Modelos) // la llamada de arriba no cuenta como intento del cierre
	w, _, reg, _ := montar(t, nil)
	w.Ejecutor = c.ejecutor()
	w.Fuente = fuenteConEnv{env: c.env}
	sesionEnMemoria(t, w, domain.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, "monta el webhook de pagos", "añade reintentos")
	registrarEn(reg, agente.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, agente.Terminada)
	s, _ := reg.Obtener("libre")
	w.AlParar(s)
	for i := 0; i < 3; i++ {
		ts, _ := w.Cola.Tomar(time.Now().Add(time.Hour*time.Duration(i+1)), 1)
		if len(ts) != 1 {
			t.Fatalf("intento %d: sin trabajo", i+1)
		}
		w.procesar(context.Background(), ts[0])
	}
	if got := strings.Join(strings.Fields(c.leer(t, c.Modelos)), ","); got != "haiku,haiku,sonnet" {
		t.Fatalf("modelos: %s", got)
	}
	vig, _ := w.Memoria.Buscar(context.Background(), "personal", memstoreVigentesDecision())
	if len(vig) != 2 {
		t.Fatalf("las dos decisiones siguen vigentes: %d", len(vig))
	}
}

// ---- duplicados con textos largos ----

func TestDecisionConQueLargoNoSeDuplicaAlReintentar(t *testing.T) {
	w, _, _, _ := montar(t, &ejecutorFalso{})
	sesionEnMemoria(t, w, domain.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"})
	largo := "Validar el webhook de pagos con firma HMAC " + strings.Repeat("y comparar en tiempo constante ", 12) // > 200 caracteres
	r := Resultado{Resumen: strings.Repeat("Se montó el webhook de pagos. ", 400),                                 // > 8000 bytes
		Decisiones: []Decision{{Que: largo, PorQue: "no hay mTLS", Tema: "pagos/webhook"}},
		Bitacora:   []string{largo}, Problemas: []string{largo + " (riesgo)"}}
	tj := Trabajo{Sesion: "libre", Workspace: "personal", Repo: "catalogo"}
	for i := 0; i < 3; i++ {
		if err := w.aplicar(context.Background(), tj, domain.Tarjeta{}, r, nil); err != nil {
			t.Fatal(err)
		}
	}
	o := obsDeSesion(t, w, "personal", "libre")
	if len(o[domain.ObsDecision]) != 1 || len(o[domain.ObsNota]) != 1 || len(o[domain.ObsProblema]) != 1 || len(o[domain.ObsResumenSesion]) != 1 {
		t.Fatalf("sin duplicados tras 3 aplicaciones: %v", cuenta(o))
	}
	if d := o[domain.ObsDecision][0]; len([]rune(d.Titulo)) > memoria.MaxTitulo+1 || !strings.HasSuffix(d.Titulo, "…") || len(d.Titulo) >= len(largo) {
		t.Fatalf("el título largo quedó recortado a %d caracteres con «…»: %q", memoria.MaxTitulo, d.Titulo)
	}
}

// ---- reflejo al tablero ----

// reflejoIntermitente envuelve el reflejo real y falla mientras falla(o) sea cierto.
type reflejoIntermitente struct {
	memoria.Reflejo
	falla    func(domain.Observacion) bool
	llamadas int
}

func (r *reflejoIntermitente) Reflejar(ctx context.Context, tablero string, autor domain.Autor, o domain.Observacion, alt []string) (bool, error) {
	r.llamadas++
	if r.falla != nil && r.falla(o) {
		return false, errors.New("tablero caído")
	}
	return r.Reflejo.Reflejar(ctx, tablero, autor, o, alt)
}

func encolarYProcesar(t *testing.T, w *Worker, tr Trabajo, desfase time.Duration) Trabajo {
	t.Helper()
	_ = w.Cola.Encolar(tr, time.Now())
	ts, _ := w.Cola.Tomar(time.Now().Add(desfase), 1)
	if len(ts) != 1 {
		t.Fatal("sin trabajo")
	}
	w.procesar(context.Background(), ts[0])
	return ts[0]
}

// Un fallo al reflejar al tablero reintenta el cierre, y en el reintento lo ya
// guardado se refleja (no se salta) sin copiar dos veces lo que sí llegó.
func TestFalloDelReflejoReintentaElCierreYCompletaLaTarjeta(t *testing.T) {
	for nombre, falla := range map[string]func(domain.Observacion) bool{
		"el tablero está caído para todo": func(domain.Observacion) bool { return true },
		"solo falla con las decisiones":   func(o domain.Observacion) bool { return o.Tipo == domain.ObsDecision },
	} {
		t.Run(nombre, func(t *testing.T) {
			ej := &ejecutorFalso{res: resultadoV2()}
			ej.res.HiloSugerido = ""
			w, svc, reg, id := montar(t, ej)
			ri := &reflejoIntermitente{Reflejo: w.Memoria.Reflejo, falla: falla}
			w.Memoria.Reflejo = ri
			sesionEnMemoria(t, w, domain.Sesion{ID: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id}, "haz el filtro")
			reg.Actualizar("s1", func(x *agente.Sesion) { x.Estado = agente.Idle })
			tr := Trabajo{Sesion: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id, Worktree: "/wt"}

			// Primer intento: guarda en la memoria, no llega al tablero y el cierre NO se da por hecho.
			encolarYProcesar(t, w, tr, 0)
			l, _ := w.Cola.Listar("", "", 5)
			if l[0].Estado != Pendiente || l[0].Intentos != 0 || l[0].IntentosTablero != 1 || !strings.Contains(l[0].Error, "tablero caído") {
				t.Fatalf("el cierre queda para reintentar: %+v", l[0])
			}
			mem, _ := w.Memoria.Almacenes.De("personal")
			// La memoria es la fuente: con su cierre completo la sesión figura como hecha
			// aunque el tablero esté pendiente (no se vuelve a pedir otro cierre).
			if x, _ := mem.Sesion(context.Background(), "s1"); x.Cierre != domain.CierreHecho || x.Resumen == "" {
				t.Fatalf("con la memoria completa la sesión figura como hecha: %+v", x)
			}
			if o := obsDeSesion(t, w, "personal", "s1"); len(o[domain.ObsDecision]) != 2 || len(o[domain.ObsResumenSesion]) != 1 {
				t.Fatalf("la memoria sí quedó guardada: %v", cuenta(o))
			}
			if tj, _ := svc.Tarjeta("per", id); len(tj.Decisiones) != 1 { // la que ya traía la tarjeta
				t.Fatalf("las decisiones no llegaron: %d", len(tj.Decisiones))
			}

			// Segundo intento, con el tablero de vuelta: se refleja lo pendiente, una sola vez.
			ri.falla = nil
			ts, _ := w.Cola.Tomar(time.Now().Add(time.Hour), 1)
			if len(ts) != 1 {
				t.Fatal("el cierre se reprogramó")
			}
			w.procesar(context.Background(), ts[0])
			l, _ = w.Cola.Listar("", "", 5)
			if l[0].Estado != Hecho {
				t.Fatalf("cola: %+v", l[0])
			}
			if ej.llamas != 1 {
				t.Fatalf("el reintento del tablero no llama al modelo: %d llamadas", ej.llamas)
			}
			tj, _ := svc.Tarjeta("per", id)
			if len(tj.Bitacora) != 1 || len(tj.Decisiones) != 3 || len(tj.Problemas) != 1 || tj.Cierre != domain.CierreHecho {
				t.Fatalf("tarjeta tras el reintento: bit %d dec %d prob %d cierre %q", len(tj.Bitacora), len(tj.Decisiones), len(tj.Problemas), tj.Cierre)
			}
			for _, d := range tj.Decisiones {
				if d.Que == "Firmar el webhook con HMAC" && (len(d.Alternativas) != 1 || d.PorQue != "el proveedor no soporta mTLS") {
					t.Errorf("la decisión llega como la dio el modelo, con sus alternativas aparte: %+v", d)
				}
			}
			if o := obsDeSesion(t, w, "personal", "s1"); len(o[domain.ObsDecision]) != 2 || len(o[domain.ObsNota]) != 1 {
				t.Fatalf("la memoria no se duplicó: %v", cuenta(o))
			}
			if x, _ := mem.Sesion(context.Background(), "s1"); x.Cierre != domain.CierreHecho {
				t.Fatalf("sesión: %q", x.Cierre)
			}

			// Un cierre más sobre lo mismo no copia nada nuevo.
			antes := ri.llamadas
			if err := w.aplicar(context.Background(), tr, tj, ej.res, nil); err != nil {
				t.Fatal(err)
			}
			if tj2, _ := svc.Tarjeta("per", id); len(tj2.Bitacora) != 1 || len(tj2.Problemas) != 1 || ri.llamadas != antes {
				t.Fatalf("ya reflejado: no se vuelve a copiar (llamadas %d→%d)", antes, ri.llamadas)
			}
		})
	}
}

// Si el tablero no vuelve, los reintentos se agotan sin tocar al modelo. No es un
// cierre fallido: la memoria lo tiene completo y la sesión figura como hecha.
func TestReflejoCaidoAgotaLosIntentosDelTableroSinPerderElCierre(t *testing.T) {
	ej := &ejecutorFalso{res: resultadoV2()}
	w, _, reg, id := montar(t, ej)
	w.MaxIntentosTablero = 4
	w.Memoria.Reflejo = &reflejoIntermitente{Reflejo: w.Memoria.Reflejo, falla: func(domain.Observacion) bool { return true }}
	sesionEnMemoria(t, w, domain.Sesion{ID: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id}, "haz el filtro")
	reg.Actualizar("s1", func(x *agente.Sesion) { x.Estado = agente.Idle })
	_ = w.Cola.Encolar(Trabajo{Sesion: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id, Worktree: "/wt"}, time.Now())
	for i := 0; i < 4; i++ {
		ts, _ := w.Cola.Tomar(time.Now().Add(24*time.Hour*time.Duration(i+1)), 1)
		if len(ts) != 1 {
			t.Fatalf("intento %d: sin trabajo", i+1)
		}
		w.procesar(context.Background(), ts[0])
	}
	l, _ := w.Cola.Listar("", "", 5)
	if l[0].Estado != Fallido || !strings.Contains(l[0].Error, "tablero") {
		t.Fatalf("cola: %+v", l[0])
	}
	if ej.llamas != 1 || strings.Join(ej.modelos, ",") != "haiku" {
		t.Fatalf("el modelo se llama una sola vez y no escala: %v", ej.modelos)
	}
	mem, _ := w.Memoria.Almacenes.De("personal")
	if x, _ := mem.Sesion(context.Background(), "s1"); x.Cierre != domain.CierreHecho || x.Resumen == "" {
		t.Fatalf("la memoria tiene el cierre completo: %+v", x)
	}
	if ok, _ := w.Memoria.ParaCerrar(context.Background(), "personal", "s1"); ok {
		t.Fatal("no se vuelve a pedir un cierre que la memoria ya tiene")
	}
}

// ejecutorQueCambiaDeRedaccion se parece a un modelo real: no repite las mismas
// palabras en dos llamadas. Cualquier clave de no-duplicado por texto lo delata.
type ejecutorQueCambiaDeRedaccion struct {
	llamadas int
	modelos  []string
}

func (e *ejecutorQueCambiaDeRedaccion) Ejecutar(_ context.Context, en Entrada) (Resultado, error) {
	e.llamadas++
	e.modelos = append(e.modelos, en.Modelo)
	n := e.llamadas
	return Resultado{
		Bitacora: []string{fmt.Sprintf("Redacción %d: se añadió el endpoint de pagos", n)},
		Decisiones: []Decision{
			{Que: fmt.Sprintf("Redacción %d: firmar el webhook con HMAC", n), PorQue: "el proveedor no soporta mTLS", Tema: "nuevo:pagos/webhook", Alternativas: []string{"mTLS"}},
			{Que: fmt.Sprintf("Redacción %d: reintentar con backoff", n), PorQue: "fallos transitorios", Tema: "pagos/reintentos"},
		},
		Convenciones: []Convencion{{Regla: fmt.Sprintf("Redacción %d: los montos viajan en centavos", n), Tema: "nuevo:pagos/montos"}},
		Problemas:    []string{fmt.Sprintf("Redacción %d: falta idempotencia en el webhook", n)},
		Resumen:      fmt.Sprintf("Redacción %d: se montó el webhook de pagos.", n),
	}, nil
}

// Hallazgo bloqueante de la revisión: con el hub caído en los dos primeros
// intentos y un modelo que redacta distinto cada vez, el cierre llama al modelo
// una sola vez, no duplica nada (ni en la memoria ni en la tarjeta) y no escala
// a Sonnet por un fallo del hub.
func TestFalloDelHubConUnModeloQueCambiaDeRedaccionNoDuplicaNiEscala(t *testing.T) {
	ej := &ejecutorQueCambiaDeRedaccion{}
	w, svc, reg, id := montar(t, nil)
	w.Ejecutor = ej
	ri := &reflejoIntermitente{Reflejo: w.Memoria.Reflejo, falla: func(domain.Observacion) bool { return true }}
	w.Memoria.Reflejo = ri
	sesionEnMemoria(t, w, domain.Sesion{ID: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id}, "haz el endpoint de pagos")
	reg.Actualizar("s1", func(x *agente.Sesion) { x.Estado = agente.Idle })
	tr := Trabajo{Sesion: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id, Worktree: "/wt"}
	ctx := context.Background()

	encolarYProcesar(t, w, tr, 0) // intento 1: memoria completa, hub caído
	for i := 2; i <= 3; i++ {
		if i == 3 {
			ri.falla = nil // el hub vuelve para el tercer intento, el que antes escalaba a Sonnet
		}
		ts, _ := w.Cola.Tomar(time.Now().Add(24*time.Hour), 1)
		if len(ts) != 1 {
			t.Fatalf("intento %d: sin trabajo", i)
		}
		if ts[0].Aplicado == nil {
			t.Fatalf("intento %d: el resultado aplicado sobrevive en la cola", i)
		}
		w.procesar(ctx, ts[0])
	}

	if ej.llamadas != 1 || strings.Join(ej.modelos, ",") != "haiku" {
		t.Fatalf("una sola llamada al modelo, sin escalar: %d %v", ej.llamadas, ej.modelos)
	}
	l, _ := w.Cola.Listar("", "", 5)
	if l[0].Estado != Hecho || l[0].Intentos != 1 || l[0].IntentosTablero != 2 {
		t.Fatalf("cola: %+v", l[0])
	}
	o := obsDeSesion(t, w, "personal", "s1")
	if len(o[domain.ObsNota]) != 1 || len(o[domain.ObsResumenSesion]) != 1 || len(o[domain.ObsProblema]) != 1 || len(o[domain.ObsDecision]) != 2 || len(o[domain.ObsConvencion]) != 1 {
		t.Fatalf("memoria sin duplicados: %v", cuenta(o))
	}
	tj, _ := svc.Tarjeta("per", id)
	// La tarjeta ya traía 1 decisión («Usar H3»).
	if len(tj.Bitacora) != 1 || len(tj.Decisiones) != 3 || len(tj.Problemas) != 1 || tj.Cierre != domain.CierreHecho {
		t.Fatalf("tarjeta: bit %d dec %d prob %d cierre %q", len(tj.Bitacora), len(tj.Decisiones), len(tj.Problemas), tj.Cierre)
	}
	for _, d := range tj.Decisiones {
		if strings.Contains(d.Que, "firmar el webhook") && (len(d.Alternativas) != 1 || d.PorQue != "el proveedor no soporta mTLS") {
			t.Errorf("la decisión llega tal como la dio el modelo, con sus alternativas: %+v", d)
		}
	}
}

// El resultado aplicado sobrevive en la cola y un trabajo sin él sigue igual.
func TestColaGuardaElResultadoAplicado(t *testing.T) {
	c, err := Abrir(filepath.Join(t.TempDir(), "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Cerrar()
	_ = c.Encolar(Trabajo{Sesion: "s", Workspace: "personal", Worktree: "/x"}, time.Now())
	ts, _ := c.Tomar(time.Now(), 1)
	if len(ts) != 1 || ts[0].Aplicado != nil {
		t.Fatalf("sin resultado al principio: %+v", ts)
	}
	if err := c.GuardarAplicado(ts[0].ID, Aplicado{Resultado: resultadoV2(), UltimoTurno: 7}); err != nil {
		t.Fatal(err)
	}
	_ = c.Reprogramar(ts[0].ID, time.Now(), "tablero", true)
	ts, _ = c.Tomar(time.Now(), 1)
	if len(ts) != 1 || ts[0].Aplicado == nil || ts[0].Aplicado.UltimoTurno != 7 || ts[0].Aplicado.Resultado.Resumen != resultadoV2().Resumen {
		t.Fatalf("el resultado sobrevive al reintento: %+v", ts)
	}
}

// Si la sesión terminó mientras el trabajo esperaba con un resultado guardado, y
// hubo conversación después de lo que ese resultado cubre, al completarlo se pide
// otro cierre para lo posterior.
func TestResultadoGuardadoNoPierdeLaConversacionPosterior(t *testing.T) {
	ej := &ejecutorQueCambiaDeRedaccion{}
	w, _, reg, id := montar(t, nil)
	w.Ejecutor = ej
	ri := &reflejoIntermitente{Reflejo: w.Memoria.Reflejo, falla: func(domain.Observacion) bool { return true }}
	w.Memoria.Reflejo = ri
	ctx := context.Background()
	sesionEnMemoria(t, w, domain.Sesion{ID: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id}, "haz el endpoint de pagos")
	registrarEn(reg, agente.Sesion{ID: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id, Worktree: "/wt"}, agente.Idle)
	encolarYProcesar(t, w, Trabajo{Sesion: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id, Worktree: "/wt"}, 0)

	// Mientras el tablero sigue caído, la sesión conversa un poco más y termina.
	_, _, _ = w.Memoria.RegistrarTurno(ctx, "personal", "s1", "ahora documenta la firma")
	_, _, _ = w.Memoria.CompletarTurno(ctx, "personal", "s1", "documentada")
	reg.Actualizar("s1", func(x *agente.Sesion) { x.Estado = agente.Terminada })
	s, _ := reg.Obtener("s1")
	w.AlParar(s)

	ri.falla = nil
	ts, _ := w.Cola.Tomar(time.Now().Add(24*time.Hour), 1)
	if len(ts) != 1 || ts[0].Aplicado == nil {
		t.Fatalf("el mismo trabajo, con su resultado: %+v", ts)
	}
	w.procesar(ctx, ts[0])
	if ej.llamadas != 1 {
		t.Fatalf("este trabajo no llama al modelo: %d", ej.llamadas)
	}
	ts, _ = w.Cola.Tomar(time.Now().Add(48*time.Hour), 5)
	if len(ts) != 1 || ts[0].Aplicado != nil {
		t.Fatalf("queda un cierre nuevo para lo posterior: %+v", ts)
	}
	w.procesar(ctx, ts[0])
	if ej.llamadas != 2 {
		t.Fatalf("el cierre de lo posterior sí llama al modelo: %d", ej.llamadas)
	}
	if ok, _ := w.Memoria.ParaCerrar(ctx, "personal", "s1"); ok {
		t.Fatal("tras el segundo cierre no queda nada por cerrar")
	}
}

// ---- sesión que sigue tras un cierre a mitad de camino ----

func TestSesionQueSiguioConversandoTrasUnCierreSeVuelveACerrar(t *testing.T) {
	ej := &ejecutorFalso{res: resultadoV2()}
	ej.res.HiloSugerido = ""
	w, _, reg, _ := montar(t, ej)
	ctx := context.Background()
	sesionEnMemoria(t, w, domain.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, "monta el webhook", "añade reintentos")
	registrarEn(reg, agente.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, agente.Idle)
	// Un cierre a mitad de camino (cambio de estado o idle).
	encolarYProcesar(t, w, Trabajo{Sesion: "libre", Workspace: "personal", Repo: "catalogo"}, 0)
	mem, _ := w.Memoria.Almacenes.De("personal")
	if x, _ := mem.Sesion(ctx, "libre"); x.Cierre != domain.CierreHecho {
		t.Fatalf("cierre a mitad de camino: %q", x.Cierre)
	}

	// Terminar sin más conversación no lo repite.
	reg.Actualizar("libre", func(x *agente.Sesion) { x.Estado = agente.Terminada })
	s, _ := reg.Obtener("libre")
	w.AlParar(s)
	if l, _ := w.Cola.Listar("", "", 5); len(l) != 1 {
		t.Fatalf("el cierre ya cubre todo: %d trabajos", len(l))
	}

	// Siguió conversando (sin tocar código) y terminó: se cierra de nuevo, con los turnos nuevos.
	reg.Actualizar("libre", func(x *agente.Sesion) { x.Estado = agente.Idle })
	_, _, _ = w.Memoria.RegistrarTurno(ctx, "personal", "libre", "ahora documenta la firma")
	_, _, _ = w.Memoria.CompletarTurno(ctx, "personal", "libre", "documentada")
	reg.Actualizar("libre", func(x *agente.Sesion) { x.Estado = agente.Terminada })
	s, _ = reg.Obtener("libre")
	w.AlParar(s)
	ts, _ := w.Cola.Tomar(time.Now(), 5)
	if len(ts) != 1 {
		t.Fatalf("los turnos posteriores al cierre piden otro: %d", len(ts))
	}
	w.procesar(ctx, ts[0])
	if !strings.Contains(ej.visto.Turnos, "ahora documenta la firma") {
		t.Fatalf("el segundo resumen ve los últimos turnos:\n%s", ej.visto.Turnos)
	}
	if ok, _ := w.Memoria.ParaCerrar(ctx, "personal", "libre"); ok {
		t.Fatal("tras el segundo cierre no queda nada por cerrar")
	}
}

// ---- 30 turnos ----

// Criterio del hito: una sesión sin tarjeta de 30 turnos termina con resumen,
// decisiones con tema y problemas. La conversación que ve el modelo no pasa de
// MaxTurnos. El tiempo real depende del modelo (≈ 9–11 s en las capturas, bajo
// los 90 s del plan); aquí solo se acota lo que hace el worker.
func TestSesionDeTreintaTurnosEntraEnElPresupuestoYSeCierra(t *testing.T) {
	ej := &ejecutorFalso{res: resultadoV2()}
	ej.res.HiloSugerido = ""
	w, _, reg, _ := montar(t, ej)
	ctx := context.Background()
	var pedidos []string
	for i := 1; i <= 30; i++ {
		pedidos = append(pedidos, fmt.Sprintf("PEDIDO%02d %s", i, strings.Repeat("detalle del pedido ", 120))) // ≈ 2,3 KB cada uno
	}
	sesionEnMemoria(t, w, domain.Sesion{ID: "larga", Workspace: "personal", Repo: "catalogo"}, pedidos...)
	if ts, _ := w.Memoria.ResumenTurnos(ctx, "personal", "larga", 1<<30); len(ts) <= MaxTurnos {
		t.Fatalf("la conversación completa debe pasar del presupuesto para que el recorte cuente: %d", len(ts))
	}
	registrarEn(reg, agente.Sesion{ID: "larga", Workspace: "personal", Repo: "catalogo"}, agente.Terminada)
	s, _ := reg.Obtener("larga")

	inicio := time.Now()
	w.AlParar(s)
	ts, _ := w.Cola.Tomar(time.Now(), 1)
	if len(ts) != 1 {
		t.Fatal("la sesión terminada con conversación se encola")
	}
	w.procesar(ctx, ts[0])
	if d := time.Since(inicio); d > 90*time.Second {
		t.Fatalf("el worker tardó %s", d)
	}

	v := ej.visto
	if len(v.Turnos) > MaxTurnos {
		t.Fatalf("la Entrada trae %d bytes de turnos, el tope es %d", len(v.Turnos), MaxTurnos)
	}
	for _, quiero := range []string{"## Turno 1\n", "PEDIDO01", "## Turno 30\n", "PEDIDO30", "Turnos intermedios"} {
		if !strings.Contains(v.Turnos, quiero) {
			t.Errorf("el recorte conserva el principio, el final y comprime el medio: falta %q", quiero)
		}
	}
	o := obsDeSesion(t, w, "personal", "larga")
	if len(o[domain.ObsResumenSesion]) != 1 || len(o[domain.ObsDecision]) < 2 || len(o[domain.ObsProblema]) < 1 {
		t.Fatalf("resumen, 2+ decisiones y problemas: %v", cuenta(o))
	}
	for _, d := range o[domain.ObsDecision] {
		if d.Tema == "" {
			t.Errorf("decisión sin tema: %+v", d)
		}
	}
	if l, _ := w.Cola.Listar("", "", 5); l[0].Estado != Hecho {
		t.Fatalf("cola: %+v", l[0])
	}
}

// ---- aislamiento del contexto del usuario ----

func TestClaudeAisladoPorOmisionYConContextoSiSePide(t *testing.T) {
	c := nuevoClaudeFalso(t, "claude_p_ok.json", "")
	if _, err := c.ejecutor().Ejecutar(context.Background(), entradaDePrueba(c, "haiku")); err != nil {
		t.Fatal(err)
	}
	if args := c.leer(t, c.Args); !strings.Contains(args, "--setting-sources\n\n") || !strings.Contains(args, "--strict-mcp-config\n") {
		t.Errorf("por omisión corre sin el contexto del usuario:\n%s", args)
	}
	e := c.ejecutor()
	e.ConContextoDeUsuario = true
	if _, err := e.Ejecutar(context.Background(), entradaDePrueba(c, "haiku")); err != nil {
		t.Fatal(err)
	}
	if args := c.leer(t, c.Args); strings.Contains(args, "--setting-sources") || strings.Contains(args, "--strict-mcp-config") {
		t.Errorf("con ConContextoDeUsuario carga el de siempre:\n%s", args)
	}
}

func memstoreVigentesDecision() memstore.Consulta {
	return memstore.Consulta{Tipos: []domain.TipoObs{domain.ObsDecision}, Estados: []domain.EstadoObs{domain.ObsVigente}, Limite: 100}
}

// ---- fallos del tablero antes de poder reutilizar el resultado ----

// fuenteIntermitente falla Entorno (como cuando el workspace ya no existe)
// mientras caida sea cierto.
type fuenteIntermitente struct {
	fuenteFalsa
	caida bool
}

func (f *fuenteIntermitente) Entorno(workspace, tablero, wt string) (string, []string, string, error) {
	if f.caida {
		return "", nil, "", errors.New("workspace desaparecido")
	}
	return f.fuenteFalsa.Entorno(workspace, tablero, wt)
}

// aplicadoYHubCaido deja un cierre con la memoria completa y el reflejo caído
// (intento 1) y devuelve lo necesario para seguir reintentando.
func aplicadoYHubCaido(t *testing.T) (*Worker, *ejecutorFalso, *reflejoIntermitente, Trabajo) {
	t.Helper()
	ej := &ejecutorFalso{res: resultadoV2()}
	w, _, reg, id := montar(t, ej)
	ri := &reflejoIntermitente{Reflejo: w.Memoria.Reflejo, falla: func(domain.Observacion) bool { return true }}
	w.Memoria.Reflejo = ri
	sesionEnMemoria(t, w, domain.Sesion{ID: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id}, "haz el filtro")
	reg.Actualizar("s1", func(x *agente.Sesion) { x.Estado = agente.Idle })
	tr := Trabajo{Sesion: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id, Worktree: "/wt"}
	encolarYProcesar(t, w, tr, 0)
	return w, ej, ri, tr // tr.Tarjeta es la tarjeta real del tablero
}

// siguienteIntento toma el trabajo vencido, lo deja modificar y lo procesa.
func siguienteIntento(t *testing.T, w *Worker, mod func(*Trabajo)) {
	t.Helper()
	ts, _ := w.Cola.Tomar(time.Now().Add(24*time.Hour), 1)
	if len(ts) != 1 {
		t.Fatal("el cierre debía seguir en la cola")
	}
	if ts[0].Aplicado == nil {
		t.Fatal("el resultado aplicado sobrevive en la cola")
	}
	if mod != nil {
		mod(&ts[0])
	}
	w.procesar(context.Background(), ts[0])
}

func comprobarSigueHecho(t *testing.T, w *Worker, ej *ejecutorFalso, tarjeta string) {
	t.Helper()
	l, _ := w.Cola.Listar("", "", 5)
	if l[0].Estado != Pendiente {
		t.Fatalf("un fallo del tablero con la memoria completa no es definitivo: %+v", l[0])
	}
	mem, _ := w.Memoria.Almacenes.De("personal")
	if x, _ := mem.Sesion(context.Background(), "s1"); x.Cierre != domain.CierreHecho || x.Resumen == "" {
		t.Fatalf("la sesión sigue hecha, no fallida: %+v", x)
	}
	tj, err := w.Svc.Tarjeta("per", tarjeta) // la tarjeta real: si no se lee, la aserción no comprobaría nada
	if err != nil {
		t.Fatalf("tarjeta %q ilegible: %v", tarjeta, err)
	}
	if tj.Cierre == domain.CierreFallido {
		t.Fatalf("la tarjeta no se registra como cierre fallido: %q", tj.Cierre)
	}
	if ej.llamas != 1 {
		t.Fatalf("el modelo se llamó una sola vez: %d", ej.llamas)
	}
}

// Hallazgo medio: con la memoria completa, que el workspace ya no exista
// (Entorno falla) en los reintentos no es culpa del modelo. Antes salía sin envolver, gastaba los 3
// intentos del modelo y fijaba la sesión como fallida.
func TestWorkspaceDesaparecidoAlReintentarConLaMemoriaCompletaNoFijaCierreFallido(t *testing.T) {
	w, ej, ri, tr := aplicadoYHubCaido(t)
	f := &fuenteIntermitente{caida: true}
	w.Fuente = f
	siguienteIntento(t, w, nil) // intento 2
	siguienteIntento(t, w, nil) // intento 3: antes, definitivo
	l, _ := w.Cola.Listar("", "", 1)
	comprobarSigueHecho(t, w, ej, tr.Tarjeta)
	if l[0].Intentos != 0 || l[0].IntentosTablero != 3 || !strings.Contains(l[0].Error, "workspace desaparecido") {
		t.Fatalf("cola: %+v", l[0])
	}

	// El hub y el tablero vuelven: el cierre se completa sin llamar otra vez al modelo.
	f.caida, ri.falla = false, nil
	siguienteIntento(t, w, nil)
	l, _ = w.Cola.Listar("", "", 1)
	if l[0].Estado != Hecho || ej.llamas != 1 {
		t.Fatalf("cola %+v, llamadas %d", l[0], ej.llamas)
	}
}

// Igual si la tarjeta desaparece mientras esperan los reintentos del tablero.
func TestTarjetaQueDesapareceAlReintentarConLaMemoriaCompletaNoFijaCierreFallido(t *testing.T) {
	w, ej, _, tr := aplicadoYHubCaido(t)
	perdida := func(x *Trabajo) { x.Tarjeta = "tarjeta-que-no-existe" }
	siguienteIntento(t, w, perdida)
	siguienteIntento(t, w, perdida)
	comprobarSigueHecho(t, w, ej, tr.Tarjeta)
}

// Hallazgo menor: si el tablero no da la tarjeta en el primer intento, el modelo
// no tuvo la culpa: el fallo se cuenta como del tablero (tope propio, 8) y el
// modelo no llega a llamarse.
func TestTarjetaQueFallaAntesDelModeloEsUnFalloDelTablero(t *testing.T) {
	ej := &ejecutorFalso{res: resultadoV2()}
	w, _, reg, id := montar(t, ej)
	sesionEnMemoria(t, w, domain.Sesion{ID: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id}, "haz el filtro")
	reg.Actualizar("s1", func(x *agente.Sesion) { x.Estado = agente.Idle })
	tr := Trabajo{Sesion: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: "no-existe", Worktree: "/wt"}
	encolarYProcesar(t, w, tr, 0)
	for i := 2; i <= 3; i++ {
		ts, _ := w.Cola.Tomar(time.Now().Add(24*time.Hour), 1)
		if len(ts) != 1 {
			t.Fatalf("intento %d: sin trabajo", i)
		}
		w.procesar(context.Background(), ts[0])
	}
	l, _ := w.Cola.Listar("", "", 1)
	if l[0].Estado != Pendiente || l[0].Intentos != 0 || l[0].IntentosTablero != 3 || ej.llamas != 0 {
		t.Fatalf("sigue en reintento del tablero sin tocar al modelo: %+v, llamadas %d", l[0], ej.llamas)
	}
}

// Si el tablero no vuelve y la memoria aún no tenía el cierre, al agotarse los
// reintentos sí es un cierre fallido: nada quedó escrito.
func TestTarjetaQueNuncaLlegaAgotaLosIntentosYMarcaElCierreFallido(t *testing.T) {
	ej := &ejecutorFalso{res: resultadoV2()}
	w, _, reg, id := montar(t, ej)
	w.MaxIntentosTablero = 3
	sesionEnMemoria(t, w, domain.Sesion{ID: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id}, "haz el filtro")
	reg.Actualizar("s1", func(x *agente.Sesion) { x.Estado = agente.Idle })
	_ = w.Cola.Encolar(Trabajo{Sesion: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: "no-existe", Worktree: "/wt"}, time.Now())
	for i := 1; i <= 3; i++ {
		ts, _ := w.Cola.Tomar(time.Now().Add(24*time.Hour*time.Duration(i)), 1)
		if len(ts) != 1 {
			t.Fatalf("intento %d: sin trabajo", i)
		}
		w.procesar(context.Background(), ts[0])
	}
	l, _ := w.Cola.Listar("", "", 1)
	mem, _ := w.Memoria.Almacenes.De("personal")
	if x, _ := mem.Sesion(context.Background(), "s1"); l[0].Estado != Fallido || x.Cierre != domain.CierreFallido || ej.llamas != 0 {
		t.Fatalf("cola %+v, sesión %q, llamadas %d", l[0], x.Cierre, ej.llamas)
	}
}

// Hallazgo menor: Aplicado.UltimoTurno se usa. Si la anotación de hasta dónde
// llegó el cierre se perdió, la reutilización la repone.
func TestReutilizarElResultadoRepoeHastaQueTurnoLlegoElCierre(t *testing.T) {
	w, _, ri, _ := aplicadoYHubCaido(t)
	ctx := context.Background()
	mem, _ := w.Memoria.Almacenes.De("personal")
	if err := mem.PonerMeta(ctx, memoria.ClaveCierreCubre("s1"), "0"); err != nil { // como si no se hubiera podido anotar
		t.Fatal(err)
	}
	ri.falla = nil
	var esperado string
	siguienteIntento(t, w, func(x *Trabajo) { esperado = fmt.Sprint(x.Aplicado.UltimoTurno) })
	if v, ok, _ := mem.Meta(ctx, memoria.ClaveCierreCubre("s1")); !ok || v != esperado || esperado == "0" {
		t.Fatalf("cierre_cubre = %q (ok %v), quería %q", v, ok, esperado)
	}
}

// Invariante de cierreFallido: sin resultado aplicado la memoria no tiene el
// resumen y la sesión y la tarjeta lo anotan; con uno aplicado la memoria lo
// tiene completo y no se anota nada. Los dos casos juntos prueban que la
// comprobación sobre la tarjeta puede fallar (antes ningún test llegaba aquí).
func TestCierreFallidoSoloMarcaTarjetaYSesionSinResultadoAplicado(t *testing.T) {
	for _, aplicado := range []bool{false, true} {
		t.Run(fmt.Sprintf("aplicado=%v", aplicado), func(t *testing.T) {
			w, _, reg, id := montar(t, &ejecutorFalso{res: resultadoV2()})
			sesionEnMemoria(t, w, domain.Sesion{ID: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id}, "haz el filtro")
			reg.Actualizar("s1", func(x *agente.Sesion) { x.Estado = agente.Idle })
			mem, _ := w.Memoria.Almacenes.De("personal")
			if err := mem.FijarCierre(context.Background(), "s1", domain.CierreHecho, "resumen ya guardado"); err != nil {
				t.Fatal(err)
			}
			tr := Trabajo{Sesion: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id, Worktree: "/wt"}
			// Con el trabajo real de la cola (su ID no es 0): Terminar actúa sobre él.
			_ = w.Cola.Encolar(tr, time.Now())
			ts, _ := w.Cola.Tomar(time.Now(), 1)
			if len(ts) != 1 {
				t.Fatal("el trabajo encolado debía tomarse")
			}
			tr.ID, tr.Aplicado = ts[0].ID, nil
			if aplicado {
				tr.Aplicado = &Aplicado{Resultado: resultadoV2()}
			}
			w.cierreFallido(context.Background(), tr, errors.New("falla"))
			if l, _ := w.Cola.Listar("", "", 1); len(l) != 1 || l[0].ID != tr.ID || l[0].Estado != Fallido || l[0].Error != "falla" {
				t.Fatalf("el trabajo de la cola queda fallido: %+v", l)
			}

			tj, err := w.Svc.Tarjeta("per", id)
			if err != nil {
				t.Fatal(err)
			}
			x, _ := mem.Sesion(context.Background(), "s1")
			if aplicado {
				if tj.Cierre == domain.CierreFallido || x.Cierre != domain.CierreHecho {
					t.Fatalf("con el resultado aplicado no se anota fallo: tarjeta %q, sesión %q", tj.Cierre, x.Cierre)
				}
				return
			}
			if tj.Cierre != domain.CierreFallido || x.Cierre != domain.CierreFallido {
				t.Fatalf("sin resultado aplicado el fallo se anota: tarjeta %q, sesión %q", tj.Cierre, x.Cierre)
			}
		})
	}
}
