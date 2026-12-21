package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/domain"
)

func TestErrorsEsDesconocidaVeLaSesionDesconocidaEnvuelta(t *testing.T) {
	if !errorsEsDesconocida(fmt.Errorf("%w: s1", canal.ErrSesionDesconocida)) {
		t.Fatal("el error envuelto con %w sigue siendo «sesión desconocida»")
	}
	if errorsEsDesconocida(errors.New("otro")) || errorsEsDesconocida(nil) {
		t.Fatal("cualquier otro error no lo es")
	}
}

// Una sesión que el canal no sigue (no se sabe su workspace) no recibe nada y no
// ensucia el log: no es un fallo, es que no hay canal para ella.
func TestEntregarDeUnaSesionQueElCanalNoSigueNoRegistraEnElLog(t *testing.T) {
	var buf bytes.Buffer
	previo := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previo) })

	av := &Avisos{Trabajo: &Trabajo{}, Canal: &canal.Canal{}}
	t.Cleanup(av.Canal.Cerrar)
	if texto := av.Entregar(agente.Sesion{ID: "s-sin-workspace"}); texto != "" {
		t.Fatalf("no hay nada que entregar: %q", texto)
	}
	if buf.Len() != 0 {
		t.Fatalf("una sesión desconocida no se registra en el log: %s", buf.String())
	}
}

// context_changes da por entregados solo los avisos que muestra (los más nuevos):
// los más antiguos que no caben siguen pendientes.
func TestCambiosSoloEntregaLoQueSeMuestra(t *testing.T) {
	mem := &memstore.Almacenes{Dir: t.TempDir()}
	t.Cleanup(func() { _ = mem.Cerrar() })
	av := &Avisos{Trabajo: &Trabajo{}, Canal: &canal.Canal{Memoria: mem}}
	t.Cleanup(av.Canal.Cerrar)
	st, err := mem.De("ws")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	t0 := time.Now().Add(-time.Hour)
	const total = MaxCambiosMostrados + 5
	for i := range total {
		a := domain.AvisoCanal{ID: fmt.Sprintf("a%03d", i), Sesion: "s1", Tipo: domain.AvisoTipoOtro, Clave: fmt.Sprint("k", i),
			Prioridad: domain.PrioridadNormal, Resumen: "x", Fecha: t0.Add(time.Duration(i) * time.Second), Cuenta: 1}
		if err := st.GuardarAvisoCanal(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	as, err := av.Cambios(ctx, agente.Sesion{ID: "s1", Workspace: "ws"}, t0)
	if err != nil || len(as) != total {
		t.Fatalf("%d avisos, %v", len(as), err)
	}
	ps, _ := st.AvisosPendientes(ctx, "s1")
	if len(ps) != 5 || ps[0].ID != "a000" || ps[4].ID != "a004" {
		t.Fatalf("siguen pendientes los 5 más antiguos: %+v", ps)
	}
}

// La pista del agente abierto a mano usa $AMNESIA_URL, no la dirección del daemon.
func TestPistaTerminalNoLlevaLaDireccionDelDaemon(t *testing.T) {
	av := &Avisos{Trabajo: &Trabajo{URLDaemon: "http://127.0.0.1:7600"}}
	p := av.pistaTerminal(canal.Alcance{Sesion: "t-mano"})
	if p != "pídelo con GET $AMNESIA_URL/api/sesiones/t-mano/avisos" || strings.Contains(p, "127.0.0.1") {
		t.Fatalf("%q", p)
	}
}
