package memstore

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// TestMigracionV3AV4ConservaLosHilos abre una base que quedó en el esquema v3 (con
// un hilo y una sesión ya escritos) y comprueba que sube a v4 sin perder nada: el
// hilo viejo queda abierto, a la vista y con los campos nuevos vacíos.
func TestMigracionV3AV4ConservaLosHilos(t *testing.T) {
	ctx := context.Background()
	ruta := filepath.Join(t.TempDir(), "memoria.db")
	db, err := sql.Open("sqlite", "file:"+ruta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE meta (clave TEXT PRIMARY KEY, valor TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	for i, paso := range pasos[:3] { // el esquema tal como lo dejó la v3
		if _, err := db.Exec(paso); err != nil {
			t.Fatalf("paso v%d: %v", i+1, err)
		}
	}
	t0 := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	if _, err := db.Exec(`INSERT INTO hilos (id, workspace, nombre, repos, estado, creado, cerrado) VALUES ('viejo-1', 'personal', 'Checkout', '["web"]', 'abierto', ?, 0)`, ms(t0)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO sesiones (id, workspace, herramienta, origen, hilo, inicio) VALUES ('s1', 'personal', 'claude', 'amnesia', 'viejo-1', ?)`, ms(t0)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO meta (clave, valor) VALUES ('version_esquema', '3')`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	s, err := Abrir(ruta)
	if err != nil {
		t.Fatalf("abrir una base v3: %v", err)
	}
	defer s.Close()
	if v, _, _ := s.Meta(ctx, "version_esquema"); v != strconv.Itoa(versionEsquema) {
		t.Fatalf("versión: %q", v)
	}
	h, err := s.Hilo(ctx, "viejo-1")
	if err != nil {
		t.Fatal(err)
	}
	if h.Nombre != "Checkout" || !h.Activo() || len(h.Repos) != 1 || h.Carpeta != "" || h.Resumen != "" || h.UltimoAgente != "" || h.EstaArchivado() {
		t.Fatalf("hilo migrado: %+v", h)
	}
	if abiertos, err := s.ListarHilos(ctx, "personal", domain.HiloAbierto); err != nil || len(abiertos) != 1 {
		t.Fatalf("abiertos: %+v %v", abiertos, err)
	}
	if se, err := s.Sesion(ctx, "s1"); err != nil || se.Hilo != "viejo-1" {
		t.Fatalf("sesión: %+v %v", se, err)
	}
	// Los campos nuevos se guardan y se leen.
	h.Carpeta, h.Resumen, h.UltimoAgente = "/work/acme/web", "Quedó el cobro", domain.HerramientaCodex
	if err := s.GuardarHilo(ctx, h); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Hilo(ctx, "viejo-1"); got.Carpeta != "/work/acme/web" || got.Resumen != "Quedó el cobro" || got.UltimoAgente != domain.HerramientaCodex {
		t.Fatalf("campos nuevos: %+v", got)
	}
}

func TestListarHilosDistingueArchivadosYCerrados(t *testing.T) {
	ctx := context.Background()
	s, err := Abrir(Memoria)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	t0 := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	mk := func(id string, mut func(*domain.Hilo)) {
		h := domain.Hilo{ID: id, Workspace: "personal", Nombre: id, Estado: domain.HiloAbierto, Creado: t0}
		if mut != nil {
			mut(&h)
		}
		if err := s.GuardarHilo(ctx, h); err != nil {
			t.Fatal(err)
		}
	}
	mk("visible", nil)
	mk("archivado", func(h *domain.Hilo) { h.Archivado = t0.Add(time.Hour) })
	mk("cerrado", func(h *domain.Hilo) { *h = h.CerradoEn(t0.Add(time.Hour)) })

	ids := func(estado string) []string {
		hs, err := s.ListarHilos(ctx, "personal", estado)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, h := range hs {
			out = append(out, h.ID)
		}
		return out
	}
	if got := ids(domain.HiloAbierto); len(got) != 1 || got[0] != "visible" {
		t.Errorf("abiertos: %v", got)
	}
	if got := ids(HiloArchivado); len(got) != 1 || got[0] != "archivado" {
		t.Errorf("archivados: %v", got)
	}
	if got := ids(domain.HiloCerrado); len(got) != 1 || got[0] != "cerrado" {
		t.Errorf("cerrados: %v", got)
	}
	if got := ids(""); len(got) != 3 {
		t.Errorf("todos: %v", got)
	}
	// Un hilo cerrado no puede estar archivado.
	if err := s.GuardarHilo(ctx, domain.Hilo{ID: "x", Workspace: "personal", Nombre: "x", Estado: domain.HiloCerrado, Creado: t0, Archivado: t0}); err == nil {
		t.Error("un hilo cerrado archivado debe rechazarse")
	}
	// ArchivarHilo solo toca los abiertos a la vista.
	if cambio, _ := s.ArchivarHilo(ctx, "visible", t0.Add(2*time.Hour)); !cambio {
		t.Error("debe archivar el visible")
	}
	if cambio, _ := s.ArchivarHilo(ctx, "cerrado", t0.Add(2*time.Hour)); cambio {
		t.Error("no archiva un cerrado")
	}
	if cambio, _ := s.ArchivarHilo(ctx, "archivado", t0.Add(2*time.Hour)); cambio {
		t.Error("no re-archiva")
	}
}

func TestHilosInactivosYBorrarHiloVacio(t *testing.T) {
	ctx := context.Background()
	s, err := Abrir(Memoria)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	t0 := time.Date(2026, 9, 1, 9, 0, 0, 0, time.UTC)
	corte := t0.AddDate(0, 0, 10)
	for _, id := range []string{"sin-nada", "con-sesion-vieja", "con-sesion-viva", "con-sesion-nueva", "con-obs-nueva"} {
		if err := s.GuardarHilo(ctx, domain.Hilo{ID: id, Workspace: "personal", Nombre: id, Estado: domain.HiloAbierto, Creado: t0}); err != nil {
			t.Fatal(err)
		}
	}
	// Un hilo creado después del corte no es candidato aunque no tenga nada.
	if err := s.GuardarHilo(ctx, domain.Hilo{ID: "reciente", Workspace: "personal", Nombre: "reciente", Estado: domain.HiloAbierto, Creado: corte.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	sesion := func(id, hilo string, inicio, fin time.Time) {
		se := ses(id)
		se.Hilo, se.Inicio, se.Fin = hilo, inicio, fin
		if !fin.IsZero() {
			se.Resultado = "terminada"
		}
		if err := s.GuardarSesion(ctx, se); err != nil {
			t.Fatal(err)
		}
	}
	sesion("a", "con-sesion-vieja", t0, t0.Add(time.Hour))
	sesion("b", "con-sesion-viva", t0, time.Time{})
	sesion("c", "con-sesion-nueva", t0, corte.Add(time.Hour))
	o := obs("Algo nuevo")
	o.Hilo, o.TS = "con-obs-nueva", corte.Add(time.Hour)
	guardar(t, s, o)

	got, err := s.HilosInactivos(ctx, "personal", corte)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"sin-nada": true, "con-sesion-vieja": true}
	if len(got) != len(want) {
		t.Fatalf("inactivos: %v", got)
	}
	for _, id := range got {
		if !want[id] {
			t.Errorf("no debería estar inactivo: %s", id)
		}
	}
	// Otro workspace no se mira.
	if otros, _ := s.HilosInactivos(ctx, "empresa", corte); len(otros) != 0 {
		t.Fatalf("otro workspace: %v", otros)
	}

	// Borrar el vacío: solo si nadie cuelga.
	if ok, err := s.BorrarHiloVacio(ctx, "sin-nada"); err != nil || !ok {
		t.Fatalf("borrar el vacío: %v %v", ok, err)
	}
	if ok, _ := s.BorrarHiloVacio(ctx, "con-sesion-vieja"); ok {
		t.Error("no se borra un hilo con sesiones")
	}
	if ok, _ := s.BorrarHiloVacio(ctx, "con-obs-nueva"); ok {
		t.Error("no se borra un hilo con observaciones")
	}
}
