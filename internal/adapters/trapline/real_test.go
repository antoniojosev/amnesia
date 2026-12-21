package trapline_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/trapline"
	"github.com/antoniojosev/amnesia/internal/adapters/trapline/tltest"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/ejecutar"
)

func TestConElBinarioReal(t *testing.T) {
	bin := tltest.Binario(t)
	dir := filepath.Join(t.TempDir(), "trapline")
	ej, err := ejecutar.Nuevo(ejecutar.Config{Dir: filepath.Join(t.TempDir(), "ejecutar"), Gracia: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	cfg := trapline.Config{Dir: dir, Ejecutar: ej, Ruta: bin, Espera: 30 * time.Second}
	a := trapline.Nuevo(cfg)
	e := a.Errores("")
	ctx, cancelar := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancelar()
	t.Cleanup(func() { _ = ej.PararDueño(context.Background(), trapline.Dueño) })

	if ok, motivo, _ := e.Disponibilidad(ctx); !ok {
		t.Fatalf("con el binario a mano debía estar disponible: %s", motivo)
	}
	en := domain.Entorno{Workspace: "nimbo", Slug: "nub-144"}
	p, err := e.Proyecto(ctx, en)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID == "" || p.DSN == "" || !strings.HasPrefix(p.Panel, "http://127.0.0.1:") || !strings.HasSuffix(p.Panel, "/projects/"+p.ID) {
		t.Fatalf("proyecto incompleto: %+v", p)
	}
	if again, err := e.Proyecto(ctx, en); err != nil || again != p {
		t.Fatalf("el proyecto debe ser idempotente: %+v %v", again, err)
	}

	// Sin errores, el resumen está vacío.
	r, err := e.Resumen(ctx, p.ID)
	if err != nil || r.SinResolver != 0 {
		t.Fatalf("resumen inicial: %+v %v", r, err)
	}

	// Un error llega al DSN y aparece en el resumen en menos de 5 s.
	inicio := time.Now()
	tltest.EnviarError(t, p.DSN, "panic: boom desde la prueba")
	var visto contratos.ResumenErrores
	for time.Since(inicio) < 5*time.Second {
		if visto, err = e.Resumen(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
		if visto.SinResolver == 1 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if visto.SinResolver != 1 || len(visto.Ultimos) != 1 {
		t.Fatalf("el error no apareció en 5 s: %+v", visto)
	}
	if u := visto.Ultimos[0]; !strings.Contains(u.Titulo, "panic") || u.Veces != 1 || u.URL != p.Panel || u.UltimaVez.IsZero() {
		t.Errorf("error visto inesperado: %+v", u)
	}

	// Un daemon nuevo adopta el servidor en marcha y sus credenciales.
	a2 := trapline.Nuevo(cfg)
	if again, err := a2.Errores("").Proyecto(ctx, en); err != nil || again != p {
		t.Fatalf("tras reiniciar: %+v %v", again, err)
	}
	if fi, err := os.Stat(filepath.Join(dir, trapline.ArchivoAcceso)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("acceso.json debe existir con permisos 0600: %v %v", fi, err)
	}

	// Borrar el proyecto.
	if err := e.Borrar(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Resumen(ctx, p.ID); err == nil {
		t.Error("el proyecto borrado no debe responder")
	}
}
