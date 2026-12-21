package cierre

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
)

// procesarSesion encola y procesa el cierre de una sesión ya registrada.
func procesarSesion(t *testing.T, w *Worker, tr Trabajo) {
	t.Helper()
	if err := w.Cola.Encolar(tr, time.Now()); err != nil {
		t.Fatal(err)
	}
	ts, _ := w.Cola.Tomar(time.Now(), 1)
	if len(ts) != 1 {
		t.Fatalf("no hay trabajo que tomar: %+v", ts)
	}
	w.procesar(context.Background(), ts[0])
}

// Sin sugerencia del modelo, el cierre sugiere por términos (FTS5, sin modelo) el
// hilo abierto del repo que más se parece a lo trabajado.
func TestCierreSugierePorTerminosSiElModeloNoSugiere(t *testing.T) {
	ej := &ejecutorFalso{res: Resultado{
		Bitacora: []string{"Se arregló el botón de pago"},
		Resumen:  "Se arregló el flujo de checkout: el botón de pago ya dispara la orden.",
	}}
	w, _, reg, _ := montar(t, ej)
	ctx := context.Background()
	mem, _ := w.Memoria.Almacenes.De("personal")
	_ = mem.GuardarHilo(ctx, domain.Hilo{ID: "h-checkout", Workspace: "personal", Nombre: "checkout", Repos: []string{"catalogo"}, Estado: domain.HiloAbierto, Creado: time.Now()})
	_ = mem.GuardarHilo(ctx, domain.Hilo{ID: "h-api", Workspace: "personal", Nombre: "llaves de la api", Repos: []string{"catalogo"}, Estado: domain.HiloAbierto, Creado: time.Now()})

	sesionEnMemoria(t, w, domain.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, "el botón del checkout no responde")
	registrarEn(reg, agente.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, agente.Terminada)
	procesarSesion(t, w, Trabajo{Sesion: "libre", Workspace: "personal", Repo: "catalogo"})

	if h, ok, _ := mem.Meta(ctx, memoria.ClaveHiloSugerido("libre")); !ok || h != "h-checkout" {
		t.Fatalf("hilo sugerido por términos: %q %v", h, ok)
	}
	if h, ok, _ := w.Memoria.HiloSugerido(ctx, "personal", "libre"); !ok || h.ID != "h-checkout" {
		t.Fatalf("HiloSugerido: %+v %v", h, ok)
	}
	// Solo se sugiere: la sesión no queda asignada hasta que la persona confirme.
	if x, _ := mem.Sesion(ctx, "libre"); x.Hilo != "" || x.Cierre != domain.CierreHecho {
		t.Fatalf("sesión: %+v", x)
	}
}

// Si el modelo sugiere un hilo ofrecido, manda su sugerencia; los términos no la pisan.
func TestCierreConservaLaSugerenciaDelModelo(t *testing.T) {
	ej := &ejecutorFalso{res: Resultado{Resumen: "Se arregló el checkout.", HiloSugerido: "h-api"}}
	w, _, reg, _ := montar(t, ej)
	ctx := context.Background()
	mem, _ := w.Memoria.Almacenes.De("personal")
	_ = mem.GuardarHilo(ctx, domain.Hilo{ID: "h-checkout", Workspace: "personal", Nombre: "checkout", Estado: domain.HiloAbierto, Creado: time.Now()})
	_ = mem.GuardarHilo(ctx, domain.Hilo{ID: "h-api", Workspace: "personal", Nombre: "llaves de la api", Estado: domain.HiloAbierto, Creado: time.Now()})
	sesionEnMemoria(t, w, domain.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, "arregla el checkout")
	registrarEn(reg, agente.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, agente.Terminada)
	procesarSesion(t, w, Trabajo{Sesion: "libre", Workspace: "personal", Repo: "catalogo"})
	if h, _, _ := mem.Meta(ctx, memoria.ClaveHiloSugerido("libre")); h != "h-api" {
		t.Fatalf("manda el modelo: %q", h)
	}
}

// El hilo se pudo asignar después de encolar el cierre: lo que escribe el cierre
// lleva el hilo que dice la memoria, y no se sugiere otro.
func TestCierreUsaElHiloAsignadoDespuesDeEncolar(t *testing.T) {
	ej := &ejecutorFalso{res: Resultado{
		Bitacora: []string{"Se probó el carrito"},
		Resumen:  "Se probó el carrito del checkout.",
	}}
	w, _, reg, _ := montar(t, ej)
	ctx := context.Background()
	mem, _ := w.Memoria.Almacenes.De("personal")
	_ = mem.GuardarHilo(ctx, domain.Hilo{ID: "h-checkout", Workspace: "personal", Nombre: "checkout", Estado: domain.HiloAbierto, Creado: time.Now()})
	sesionEnMemoria(t, w, domain.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, "prueba el carrito")
	registrarEn(reg, agente.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, agente.Terminada)
	if err := w.Cola.Encolar(Trabajo{Sesion: "libre", Workspace: "personal", Repo: "catalogo"}, time.Now()); err != nil { // sin hilo
		t.Fatal(err)
	}
	if _, _, err := w.Memoria.AsignarHilo(ctx, "personal", "libre", "h-checkout"); err != nil { // la persona lo asigna
		t.Fatal(err)
	}
	ts, _ := w.Cola.Tomar(time.Now(), 1)
	w.procesar(ctx, ts[0])

	o := obsDeSesion(t, w, "personal", "libre")
	if len(o[domain.ObsResumenSesion]) != 1 || o[domain.ObsResumenSesion][0].Hilo != "h-checkout" {
		t.Fatalf("el resumen lleva el hilo: %+v", o[domain.ObsResumenSesion])
	}
	for tipo, l := range o {
		for _, x := range l {
			if x.Hilo != "h-checkout" {
				t.Errorf("%s sin el hilo: %+v", tipo, x)
			}
		}
	}
	if h, _, _ := mem.Meta(ctx, memoria.ClaveHiloSugerido("libre")); h != "" {
		t.Errorf("una sesión con hilo no recibe sugerencia: %q", h)
	}
}

// Una sesión con el hilo que amnesia le creó solo sigue admitiendo sugerencia al
// cerrar: el cierre sugiere por términos el hilo abierto que se parece, y el
// propio hilo de la sesión no se ofrece ni se sugiere.
func TestCierreSugiereAUnaSesionConHiloCreadoSolo(t *testing.T) {
	ej := &ejecutorFalso{res: Resultado{
		Bitacora: []string{"Se arregló el botón de pago"},
		Resumen:  "Se arregló el flujo de checkout: el botón de pago ya dispara la orden.",
	}}
	w, _, reg, _ := montar(t, ej)
	ctx := context.Background()
	mem, _ := w.Memoria.Almacenes.De("personal")
	_ = mem.GuardarHilo(ctx, domain.Hilo{ID: "h-checkout", Workspace: "personal", Nombre: "checkout", Estado: domain.HiloAbierto, Creado: time.Now()})

	sesionEnMemoria(t, w, domain.Sesion{ID: "suelta", Workspace: "personal", Repo: "catalogo", Dir: "/work/acme/catalogo"})
	a, err := w.Memoria.AsegurarHilo(ctx, "personal", "suelta")
	if err != nil || !a.Creado {
		t.Fatalf("hilo propio: %+v %v", a, err)
	}
	if _, _, err := w.Memoria.RegistrarTurno(ctx, "personal", "suelta", "el botón del checkout no responde"); err != nil {
		t.Fatal(err)
	}
	_ = mem.PonerMeta(ctx, memoria.ClaveHiloSugerido("suelta"), "") // que lo decida el cierre
	registrarEn(reg, agente.Sesion{ID: "suelta", Workspace: "personal", Repo: "catalogo", Hilo: a.Hilo.ID}, agente.Terminada)
	procesarSesion(t, w, Trabajo{Sesion: "suelta", Workspace: "personal", Repo: "catalogo", Hilo: a.Hilo.ID})

	if h, ok, _ := w.Memoria.HiloSugerido(ctx, "personal", "suelta"); !ok || h.ID != "h-checkout" {
		t.Fatalf("el cierre debe sugerir el hilo que se parece: %+v %v", h, ok)
	}
	if x, _ := mem.Sesion(ctx, "suelta"); x.Hilo != a.Hilo.ID {
		t.Fatalf("solo se sugiere: la sesión sigue en su hilo propio: %+v", x)
	}
	for _, o := range ej.visto.Hilos {
		if strings.HasPrefix(o, a.Hilo.ID+":") {
			t.Errorf("el hilo propio no se ofrece como alternativa: %v", ej.visto.Hilos)
		}
	}
}
