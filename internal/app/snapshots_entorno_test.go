package app

import (
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/datos"
	"github.com/antoniojosev/amnesia/internal/entorno/snapshots"
)

func TestFuentesDeConexiones(t *testing.T) {
	cs := []datos.Info{
		{Nombre: "app", Driver: datos.DriverSQLite, Destino: "data/app.db"},
		{Nombre: "prod", Driver: datos.DriverPostgres, Destino: "db.ejemplo.com:5432/app", Remoto: true},
		{Nombre: "local", Driver: datos.DriverMySQL, Destino: "127.0.0.1:3306/app"},
	}
	// Sin compose, un servidor local no está en un volumen del entorno: es externo.
	arch, ext := fuentesDeConexiones(cs, false)
	if len(arch) != 1 || arch[0] != "data/app.db" || len(ext) != 2 || ext[0].Nombre != "prod" || ext[1].Nombre != "local" {
		t.Fatalf("sin compose: %v %+v", arch, ext)
	}
	if !strings.Contains(ext[0].Motivo, "otro equipo") || !strings.Contains(ext[0].Motivo, "db.ejemplo.com") || !strings.Contains(ext[1].Motivo, "no está en un volumen") {
		t.Errorf("motivos: %+v", ext)
	}
	// Con compose, el servidor local vive en un volumen del proyecto (ya sale de Docker).
	arch, ext = fuentesDeConexiones(cs, true)
	if len(arch) != 1 || len(ext) != 1 || ext[0].Nombre != "prod" {
		t.Fatalf("con compose: %v %+v", arch, ext)
	}
	// El motivo no lleva credenciales: Info no las trae.
	for _, e := range ext {
		if strings.Contains(e.Motivo, "pw") || strings.Contains(e.Motivo, "@") {
			t.Errorf("el motivo no debe llevar credenciales: %q", e.Motivo)
		}
	}
}

func TestConexionesAfectadas(t *testing.T) {
	cs := []datos.Info{
		{Nombre: "a", Driver: datos.DriverSQLite, Destino: "data/app.db"},
		{Nombre: "b", Driver: datos.DriverSQLite, Destino: "database/otra.sqlite"},
		{Nombre: "c", Driver: datos.DriverSQLite, Destino: "datos-extra/x.db"},
		{Nombre: "d", Driver: datos.DriverPostgres, Destino: "127.0.0.1/db"},
	}
	nombres := func(sn domain.Snapshot) string {
		var out []string
		for _, c := range conexionesAfectadas(cs, sn) {
			out = append(out, c.Nombre)
		}
		return strings.Join(out, ",")
	}
	if got := nombres(domain.Snapshot{Tipo: domain.SnapshotArchivo, Fuente: "data/app.db"}); got != "a" {
		t.Errorf("archivo: %q", got)
	}
	// Una carpeta afecta a lo que tiene dentro, no a las que solo comparten prefijo de nombre.
	if got := nombres(domain.Snapshot{Tipo: domain.SnapshotCarpeta, Fuente: "data"}); got != "a" {
		t.Errorf("carpeta: %q", got)
	}
	if got := nombres(domain.Snapshot{Tipo: domain.SnapshotVolumen, Fuente: "data"}); got != "" {
		t.Errorf("un volumen no toca archivos: %q", got)
	}
}

// Guardar, volver y borrar una copia corren con el cerrojo del ciclo de vida
// del entorno: mientras un up, un down o un destroy lo tiene, esperan (si no,
// un destroy concurrente dejaría una copia huérfana).
func TestCopiasEsperanAlCicloDeVida(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	ents := &Entornos{}
	s := &SnapshotsEntorno{
		Trabajo: e.tr, Entornos: ents, Dir: t.TempDir(),
		Snapshots: &snapshots.Gestor{},
	}
	suelta := ents.bloquear(claveEntorno("ls", e.tj.ID))
	hechas := make(chan string, 3)
	go func() {
		_, _ = s.Guardar(e.ctx, "ls", e.tj.ID, snapshots.Pedido{Ruta: "x"})
		hechas <- "guardar"
	}()
	go func() {
		_, _ = s.Restaurar(e.ctx, "ls", e.tj.ID, "000000000000")
		hechas <- "restaurar"
	}()
	go func() {
		_ = s.Borrar(e.ctx, "ls", e.tj.ID, "000000000000")
		hechas <- "borrar"
	}()
	select {
	case quien := <-hechas:
		t.Fatalf("%s no esperó al cerrojo del ciclo de vida", quien)
	case <-time.After(300 * time.Millisecond):
	}
	suelta()
	for i := 0; i < 3; i++ {
		select {
		case <-hechas:
		case <-time.After(5 * time.Second):
			t.Fatal("tras soltar el cerrojo, las copias deben seguir")
		}
	}
}
