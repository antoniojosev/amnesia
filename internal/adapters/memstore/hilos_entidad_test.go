package memstore

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// TestMigracionV5AV6NumeraLosHilos abre una base v5 con hilos de dos workspaces
// (uno cerrado con el nombre viejo) y comprueba que la v6 los numera por
// workspace en orden de creación y pasa «cerrado» a «confirmado».
func TestMigracionV5AV6NumeraLosHilos(t *testing.T) {
	ctx := context.Background()
	ruta := filepath.Join(t.TempDir(), "memoria.db")
	db, err := sql.Open("sqlite", "file:"+ruta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE meta (clave TEXT PRIMARY KEY, valor TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	for i, paso := range pasos[:5] {
		if _, err := db.Exec(paso); err != nil {
			t.Fatalf("paso v%d: %v", i+1, err)
		}
	}
	t0 := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	filas := []struct {
		id, ws, estado string
		creado         time.Time
		cerrado        time.Time
	}{
		{"c", "personal", "abierto", t0.Add(2 * time.Hour), time.Time{}},
		{"a", "personal", "cerrado", t0, t0.Add(time.Hour)},
		{"b", "personal", "abierto", t0, time.Time{}}, // mismo instante que «a»: desempata el id
		{"x", "otro", "abierto", t0.Add(time.Hour), time.Time{}},
	}
	for _, f := range filas {
		if _, err := db.Exec(`INSERT INTO hilos (id, workspace, nombre, repos, estado, creado, cerrado) VALUES (?, ?, ?, '[]', ?, ?, ?)`,
			f.id, f.ws, "hilo "+f.id, f.estado, ms(f.creado), ms(f.cerrado)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO meta (clave, valor) VALUES ('version_esquema', '5')`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	s, err := Abrir(ruta)
	if err != nil {
		t.Fatalf("abrir una base v5: %v", err)
	}
	defer s.Close()
	casos := []struct {
		id     string
		numero int
		estado string
	}{
		{"a", 1, domain.HiloConfirmado},
		{"b", 2, domain.HiloAbierto},
		{"c", 3, domain.HiloAbierto},
		{"x", 1, domain.HiloAbierto},
	}
	for _, c := range casos {
		h, err := s.Hilo(ctx, c.id)
		if err != nil || h.Numero != c.numero || h.Estado != c.estado {
			t.Errorf("%s: número %d estado %q (quiero %d %q) err=%v", c.id, h.Numero, h.Estado, c.numero, c.estado, err)
		}
	}
	// El siguiente alta sigue la cuenta de su workspace.
	nuevo := domain.Hilo{ID: "d", Workspace: "personal", Nombre: "nuevo", Estado: domain.HiloAbierto, Creado: t0.Add(3 * time.Hour)}
	if err := s.GuardarHilo(ctx, nuevo); err != nil {
		t.Fatal(err)
	}
	if h, _ := s.Hilo(ctx, "d"); h.Numero != 4 {
		t.Fatalf("número del alta: %d", h.Numero)
	}
	if h, err := s.HiloPorNumero(ctx, "personal", 2); err != nil || h.ID != "b" {
		t.Fatalf("por número: %+v %v", h, err)
	}
	if _, err := s.HiloPorNumero(ctx, "personal", 99); !errors.Is(err, ErrNoEncontrado) {
		t.Fatalf("número que no existe: %v", err)
	}
	if cs, err := s.ListarHilos(ctx, "personal", "cerrado"); err != nil || len(cs) != 1 || cs[0].ID != "a" {
		t.Fatalf("estado=cerrado (el nombre viejo): %+v %v", cs, err)
	}
}

func TestNumeroDeHiloNoCambiaAlGuardar(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	h := domain.Hilo{ID: "h", Workspace: "personal", Nombre: "uno", Estado: domain.HiloAbierto, Creado: t0}
	otro := domain.Hilo{ID: "o", Workspace: "personal", Nombre: "dos", Estado: domain.HiloAbierto, Creado: t0}
	for _, x := range []domain.Hilo{h, otro} {
		if err := s.GuardarHilo(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	h.Nombre = "uno bis" // se reescribe sin número: conserva el suyo
	if err := s.GuardarHilo(ctx, h); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Hilo(ctx, "h"); got.Numero != 1 || got.Nombre != "uno bis" {
		t.Fatalf("reescrito: %+v", got)
	}
	if got, _ := s.Hilo(ctx, "o"); got.Numero != 2 {
		t.Fatalf("el segundo: %+v", got)
	}
}

func TestFijarEstadoHilo(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	h := domain.Hilo{ID: "h", Workspace: "personal", Nombre: "uno", Estado: domain.HiloAbierto, Creado: t0}
	if err := s.GuardarHilo(ctx, h); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ArchivarHilo(ctx, "h", t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	pasos := []struct {
		estado      string
		cuando      time.Time
		cerrado     bool
		archivado   bool
		actualizado time.Time
	}{
		{domain.HiloTerminado, t0.Add(2 * time.Hour), false, false, t0.Add(2 * time.Hour)},
		{domain.HiloConfirmado, t0.Add(3 * time.Hour), true, false, t0.Add(3 * time.Hour)},
		{domain.HiloAbierto, t0.Add(4 * time.Hour), false, false, t0.Add(4 * time.Hour)},
	}
	for _, p := range pasos {
		got, err := s.FijarEstadoHilo(ctx, "h", p.estado, p.cuando)
		if err != nil {
			t.Fatalf("%s: %v", p.estado, err)
		}
		if got.Estado != p.estado || got.Cerrado.IsZero() == p.cerrado || got.EstaArchivado() != p.archivado || !got.Actualizado.Equal(p.actualizado) {
			t.Errorf("%s: %+v", p.estado, got)
		}
	}
	if _, err := s.FijarEstadoHilo(ctx, "h", "raro", t0); !errors.Is(err, domain.ErrMemoriaInvalida) {
		t.Fatalf("estado raro: %v", err)
	}
	if _, err := s.FijarEstadoHilo(ctx, "nada", domain.HiloAbierto, t0); !errors.Is(err, ErrNoEncontrado) {
		t.Fatalf("hilo que no existe: %v", err)
	}
	// Retomar una sesión del hilo terminado lo reabre.
	if _, err := s.FijarEstadoHilo(ctx, "h", domain.HiloTerminado, t0.Add(5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	se := ses("s1", func(x *domain.Sesion) { x.Hilo, x.Fin = "h", t0.Add(6*time.Hour) })
	if err := s.GuardarSesion(ctx, se); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Hilo(ctx, "h"); got.Estado != domain.HiloTerminado || !got.Actualizado.Equal(t0.Add(6*time.Hour)) {
		t.Fatalf("una sesión terminada no lo reabre, pero cuenta como actividad: %+v", got)
	}
	if err := s.FijarFin(ctx, "s1", time.Time{}, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Hilo(ctx, "h"); got.Estado != domain.HiloAbierto {
		t.Fatalf("retomada: %+v", got)
	}
}
