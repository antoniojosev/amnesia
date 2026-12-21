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

// guardarTests deja en la memoria el resultado de unos tests de la tarjeta, como
// lo hace amnesia env tests.
func guardarTests(t *testing.T, w *Worker, tarjeta, repo, linea string, ts time.Time) {
	t.Helper()
	_, err := w.Memoria.Observar(context.Background(), memoria.Peticion{
		Observacion: domain.Observacion{
			Workspace: "personal", Autor: domain.AutorObsTests, Tipo: domain.ObsHecho,
			Titulo: linea, Texto: linea + " en 3.2s.", Repo: repo, Tarjeta: tarjeta, TS: ts,
		},
		Tablero: "per", Autor: domain.Autor{Tipo: domain.AutorSistema, ID: domain.AutorObsTests},
	})
	if err != nil {
		t.Fatal(err)
	}
}

// cerrarSesion corre el cierre de la sesión s1 de montar (con tarjeta) y devuelve
// el resumen que quedó en la memoria.
func cerrarSesion(t *testing.T, w *Worker, reg *agente.Registro) string {
	t.Helper()
	reg.Actualizar("s1", func(x *agente.Sesion) { x.Tocado, x.UltimoMsg, x.Estado = true, "Hecho el filtro.", agente.Terminada })
	s, _ := reg.Obtener("s1")
	w.AlParar(s)
	ts, err := w.Cola.Tomar(time.Now(), 5)
	if err != nil || len(ts) != 1 {
		t.Fatalf("encolado: %v %d", err, len(ts))
	}
	w.procesar(context.Background(), ts[0])
	o := obsDeSesion(t, w, "personal", "s1")
	if len(o[domain.ObsResumenSesion]) != 1 {
		t.Fatalf("el cierre deja un resumen: %v", cuenta(o))
	}
	return o[domain.ObsResumenSesion][0].Texto
}

// Criterio de E2.5: el cierre incluye «tests: N ok, M falló» cuando amnesia
// corrió los tests de la tarjeta, y lo mismo va a su bitácora.
func TestCierreIncluyeElResultadoDeLosTests(t *testing.T) {
	ej := &ejecutorFalso{}
	ej.res.Resumen = "Filtro hecho; falta el radio."
	w, svc, reg, id := montar(t, ej)
	guardarTests(t, w, id, "mapa", "tests: 42 ok, 1 falló", time.Now())

	resumen := cerrarSesion(t, w, reg)
	if resumen != "Filtro hecho; falta el radio.\n\ntests: 42 ok, 1 falló" {
		t.Fatalf("resumen: %q", resumen)
	}
	// El tablero también lo ve: el resumen es una nota de la tarjeta.
	tj, _ := svc.Tarjeta("per", id)
	var enBitacora bool
	for _, e := range tj.Bitacora {
		if strings.Contains(e.Texto, "tests: 42 ok, 1 falló") {
			enBitacora = true
		}
	}
	if !enBitacora {
		t.Errorf("la bitácora de la tarjeta debe tener el resultado: %+v", tj.Bitacora)
	}
}

// Manda el resultado más reciente, no uno anterior.
func TestCierreUsaElResultadoMasReciente(t *testing.T) {
	ej := &ejecutorFalso{}
	ej.res.Resumen = "Listo."
	w, _, reg, id := montar(t, ej)
	ahora := time.Now()
	guardarTests(t, w, id, "mapa", "tests: 40 ok, 3 falló", ahora.Add(-time.Hour))
	guardarTests(t, w, id, "mapa", "tests: 43 ok, 0 falló", ahora)

	if resumen := cerrarSesion(t, w, reg); !strings.HasSuffix(resumen, "tests: 43 ok, 0 falló") || strings.Contains(resumen, "40 ok") {
		t.Fatalf("resumen: %q", resumen)
	}
}

// Sin tests corridos el resumen queda como lo dio el modelo; con los tests de
// otro repo de la tarjeta tampoco se mezclan; y no se repite si ya lo trae.
func TestCierreSinTestsOConLosDeOtroRepo(t *testing.T) {
	ej := &ejecutorFalso{}
	ej.res.Resumen = "Listo."
	w, _, reg, _ := montar(t, ej)
	if resumen := cerrarSesion(t, w, reg); resumen != "Listo." {
		t.Fatalf("sin tests: %q", resumen)
	}

	ej2 := &ejecutorFalso{}
	ej2.res.Resumen = "Listo."
	w2, _, reg2, id2 := montar(t, ej2)
	guardarTests(t, w2, id2, "otro-repo", "tests: 9 ok, 9 falló", time.Now())
	if resumen := cerrarSesion(t, w2, reg2); resumen != "Listo." {
		t.Fatalf("los tests de otro repo no son de esta sesión: %q", resumen)
	}

	ej3 := &ejecutorFalso{}
	ej3.res.Resumen = "Pasaron: tests: 5 ok, 0 falló, según el modelo."
	w3, _, reg3, id3 := montar(t, ej3)
	guardarTests(t, w3, id3, "mapa", "tests: 5 ok, 0 falló", time.Now())
	if resumen := cerrarSesion(t, w3, reg3); strings.Count(resumen, "tests: 5 ok, 0 falló") != 1 {
		t.Fatalf("no se repite lo que el resumen ya dice: %q", resumen)
	}
}

// Una observación de tests de otro autor (alguien escribió un hecho que empieza
// igual) no entra al cierre.
func TestCierreIgnoraHechosQueNoSonDeTests(t *testing.T) {
	ej := &ejecutorFalso{}
	ej.res.Resumen = "Listo."
	w, _, reg, id := montar(t, ej)
	_, err := w.Memoria.Observar(context.Background(), memoria.Peticion{
		Observacion: domain.Observacion{
			Workspace: "personal", Autor: domain.AutorObsPersona, Tipo: domain.ObsHecho,
			Titulo: "tests: 1 ok, 1 falló", Repo: "mapa", Tarjeta: id,
		},
		Tablero: "per",
	})
	if err != nil {
		t.Fatal(err)
	}
	if resumen := cerrarSesion(t, w, reg); resumen != "Listo." {
		t.Fatalf("solo cuenta lo que amnesia corrió: %q", resumen)
	}
}

// Una tarjeta vive días: los tests que se corrieron antes de que empezara la
// sesión no son de este trabajo y no entran a su cierre; los de dentro de la
// sesión sí.
func TestCierreNoUsaTestsCorridosAntesDeLaSesion(t *testing.T) {
	ej := &ejecutorFalso{}
	ej.res.Resumen = "Listo."
	w, _, reg, id := montar(t, ej)
	ahora := time.Now()
	sesionEnMemoria(t, w, domain.Sesion{
		ID: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id,
		Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia, Inicio: ahora.Add(-30 * time.Minute),
	})
	guardarTests(t, w, id, "mapa", "tests: 40 ok, 3 falló", ahora.Add(-72*time.Hour))
	if resumen := cerrarSesion(t, w, reg); resumen != "Listo." {
		t.Fatalf("los tests de hace tres días no son de esta sesión: %q", resumen)
	}

	// Con uno posterior al inicio de la sesión sí se añade, y es el más reciente.
	ej2 := &ejecutorFalso{}
	ej2.res.Resumen = "Listo."
	w2, _, reg2, id2 := montar(t, ej2)
	sesionEnMemoria(t, w2, domain.Sesion{
		ID: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: id2,
		Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia, Inicio: ahora.Add(-30 * time.Minute),
	})
	guardarTests(t, w2, id2, "mapa", "tests: 40 ok, 3 falló", ahora.Add(-72*time.Hour))
	guardarTests(t, w2, id2, "mapa", "tests: 43 ok, 0 falló", ahora.Add(-10*time.Minute))
	if resumen := cerrarSesion(t, w2, reg2); resumen != "Listo.\n\ntests: 43 ok, 0 falló" {
		t.Fatalf("resumen: %q", resumen)
	}
}
