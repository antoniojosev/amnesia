package memoria

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// Deuda de M1.6: dos mensajes simultáneos del mismo workspace no pierden
// entradas de la ventana de la vara (leer, modificar y escribir va atómico).
func TestActualizarVaraSimultaneaNoPierdeEntradas(t *testing.T) {
	s, ctx := memoriaConocida(t), context.Background()
	mem, err := s.Almacenes.De("personal")
	if err != nil {
		t.Fatal(err)
	}
	const n = 24 // menos que ventanaVara: ninguna se descarta por tope
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.actualizarVara(ctx, mem, -1); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if r := rangosGuardados(t, s, "personal"); len(r) != n {
		t.Fatalf("la ventana tiene %d entradas, quería %d", len(r), n)
	}
}

// Deuda de M1.6: la ventana de la vara se alimenta con el mejor rank por
// acierto de los resultados, no con el del primero (el orden de la búsqueda es
// el del rank crudo).
func TestMejorPorAciertoNoEsElDelPrimero(t *testing.T) {
	tokens := memstore.TokensConsulta("cola webhook pagos")
	// Primero (rank crudo -6, el mejor crudo): acierta 3 términos, -2 por acierto.
	tres := memstore.Resultado{Rank: -6, Observacion: domain.Observacion{Titulo: "Usar cola", Texto: "para el webhook de pagos"}}
	// Segundo (rank crudo -5): acierta 1 término, -5 por acierto.
	uno := memstore.Resultado{Rank: -5, Observacion: domain.Observacion{Titulo: "Usar cola"}}
	if got := rankPorAcierto(tokens, tres); math.Abs(got-(-2)) > 1e-9 {
		t.Fatalf("el primero divide por los 3 términos que aciertan: %v", got)
	}
	// Orden de la búsqueda: por rank crudo, tres primero. Gana el segundo.
	if got := mejorPorAcierto(tokens, []memstore.Resultado{tres, uno}); got != -5 {
		t.Fatalf("el mejor por acierto (-5) gana aunque no vaya primero: %v", got)
	}
	if got := mejorPorAcierto(tokens, []memstore.Resultado{uno}); got != -5 {
		t.Fatalf("con uno solo: %v", got)
	}
	if got := mejorPorAcierto(tokens, []memstore.Resultado{tres}); math.Abs(got-(-2)) > 1e-9 {
		t.Fatalf("divide por los términos que aciertan: %v", got)
	}
}

// Deuda de M1.6, a nivel de Sugerir: lo que entra en la ventana de la vara es el
// mejor rank por acierto de los candidatos, no el del primero. Aquí el primero
// por rank crudo acierta 3 términos (peor por acierto) y el segundo acierta 1
// con un rank por acierto mejor: la última entrada de la ventana debe ser la del
// segundo. Si Sugerir volviera a usar rs[0], este test falla.
func TestSugerirAnotaEnLaVaraElMejorPorAciertoNoElDelPrimero(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	guardarObs(t, s, "personal", domain.ObsDecision, "Usar cola para el webhook de pagos", "porque reintenta solo si el banco falla", enRepo("api"))
	guardarObs(t, s, "personal", domain.ObsNota, "webhook", "", enRepo("web"))
	// Relleno sin términos de la consulta: sube la rareza de «webhook».
	for i := 0; i < 10; i++ {
		guardarObs(t, s, "personal", domain.ObsNota, fmt.Sprintf("Relleno %d", i), "masa madre reposa doce horas", enRepo("web"))
	}
	prompt := "¿por qué usamos cola en el webhook de pagos?"

	// Lo que Sugerir ve: la misma búsqueda, para comprobar que el escenario es el
	// que dice (primero por crudo ≠ mejor por acierto).
	terminos := TerminosDePrompt(prompt)
	tokens := memstore.TokensConsulta(strings.Join(terminos, " "))
	mem, _ := s.Almacenes.De("personal")
	rs, err := mem.Buscar(ctx, memstore.Consulta{
		Workspace: "personal", Q: strings.Join(terminos, " "), Cualquiera: true,
		Estados: []domain.EstadoObs{domain.ObsVigente}, Limite: candidatosSug,
	})
	if err != nil || len(rs) < 2 {
		t.Fatalf("faltan resultados: %d %v", len(rs), err)
	}
	if rs[0].Observacion.Titulo != "Usar cola para el webhook de pagos" || aciertos(tokens, rs[0].Observacion) != 3 {
		t.Fatalf("el escenario pide que el primero por rank crudo acierte 3 términos: %q", rs[0].Observacion.Titulo)
	}
	primero, segundo := rankPorAcierto(tokens, rs[0]), rankPorAcierto(tokens, rs[1])
	if aciertos(tokens, rs[1].Observacion) != 1 || segundo >= primero {
		t.Fatalf("el escenario pide un segundo con mejor rank por acierto: primero=%v segundo=%v", primero, segundo)
	}

	if _, err := s.Sugerencia(ctx, "personal", "s1", "api", prompt); err != nil {
		t.Fatal(err)
	}
	r := rangosGuardados(t, s, "personal")
	if len(r) != 1 {
		t.Fatalf("una consulta, una entrada en la ventana: %v", r)
	}
	if math.Abs(r[0]-segundo) > 1e-4 { // la meta guarda pocos decimales
		t.Fatalf("la ventana recibe el mejor por acierto (%v), no el del primero (%v): %v", segundo, primero, r[0])
	}
}
