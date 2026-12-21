package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/logs"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

type dockerCaidoLogs struct{ err error }

func (d dockerCaidoLogs) Contenedores(context.Context, ...string) ([]docker.Contenedor, error) {
	return nil, d.err
}
func (dockerCaidoLogs) Logs(context.Context, string, docker.OpcionesLogs) (io.ReadCloser, error) {
	return nil, errors.New("sin docker")
}

func nombresDe(fs []logs.Fuente) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Nombre+":"+f.Tipo)
	}
	slices.Sort(out)
	return out
}

func logsPrueba(t *testing.T, dk ContenedoresLogs) (*LogsEntorno, string) {
	t.Helper()
	tr := &Trabajo{}
	tr.UsarWorkspaces([]workspace.Workspace{{Nombre: "mi ws/raro", Host: "h", Raiz: "/r", Tablero: workspace.Tablero{ID: "per", Prefijo: "PER"}}})
	dir := t.TempDir()
	return &LogsEntorno{Trabajo: tr, Dir: dir, Docker: dk}, dir
}

func carpetaEstado(t *testing.T, raiz string) string {
	t.Helper()
	d := filepath.Join(raiz, carpetaSegura("mi ws/raro"), "per-001")
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestFuentesDeArchivosNombranPorLoLanzado(t *testing.T) {
	l, raiz := logsPrueba(t, dockerCaidoLogs{err: docker.ErrNoDisponible})
	d := carpetaEstado(t, raiz)
	for _, n := range []string{"proceso.log", "receta.log", "otro.log", "notas.txt", "compose.log.1"} {
		if err := os.WriteFile(filepath.Join(d, n), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(d, "carpeta.log"), 0o700); err != nil {
		t.Fatal(err)
	}
	tj := domain.Tarjeta{ID: "PER-001", Entorno: domain.Entorno{Lanzados: []domain.Lanzado{{Nombre: "per-001", Tipo: "proceso", Log: filepath.Join(d, "proceso.log")}}}}
	fs, avisos := l.fuentes(context.Background(), "per", tj)
	if got := strings.Join(nombresDe(fs), ","); got != "otro:archivo,per-001:proceso,receta:receta" {
		t.Fatalf("%s", got)
	}
	if len(avisos) != 0 {
		t.Fatalf("sin compose no hay aviso de Docker: %v", avisos)
	}
	for _, f := range fs {
		if !strings.HasPrefix(f.Archivo, d+string(filepath.Separator)) || f.Contenedor != "" {
			t.Fatalf("%+v", f)
		}
	}
}

func TestFuentesAvisaDeDockerSoloConCompose(t *testing.T) {
	l, raiz := logsPrueba(t, dockerCaidoLogs{err: &docker.SinDocker{Motivo: "el daemon de Docker no responde"}})
	d := carpetaEstado(t, raiz)
	tj := domain.Tarjeta{ID: "PER-001", Entorno: domain.Entorno{Lanzados: []domain.Lanzado{{Nombre: "per-001", Tipo: "compose", Log: filepath.Join(d, "compose.log")}}}}
	_, avisos := l.fuentes(context.Background(), "per", tj)
	if len(avisos) != 1 || !strings.Contains(avisos[0], "el daemon de Docker no responde") {
		t.Fatalf("%v", avisos)
	}
	l.Docker = dockerCaidoLogs{err: errors.New("boom")}
	if _, avisos := l.fuentes(context.Background(), "per", tj); len(avisos) != 1 || !strings.Contains(avisos[0], "Docker no responde") || strings.Contains(avisos[0], "boom") {
		t.Fatalf("un error de Docker no se cita crudo: %v", avisos)
	}
}

func TestFuentesSinCarpetaSlugReservadoOCarpetaFuera(t *testing.T) {
	l, raiz := logsPrueba(t, dockerCaidoLogs{err: docker.ErrNoDisponible})
	d := carpetaEstado(t, raiz)
	if err := os.WriteFile(filepath.Join(d, "proceso.log"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tj := domain.Tarjeta{ID: "PER-001"}
	if fs, _ := l.fuentes(context.Background(), "per", tj); len(fs) != 1 {
		t.Fatalf("%+v", fs)
	}
	// Sin carpeta de entornos configurada no hay logs de archivo.
	l.Dir = ""
	if fs, _ := l.fuentes(context.Background(), "per", tj); len(fs) != 0 {
		t.Fatalf("%+v", fs)
	}
	l.Dir = raiz
	// Un tablero sin workspace y un id que no sirve de slug no dan nada.
	if fs, _ := l.fuentes(context.Background(), "otro", tj); len(fs) != 0 {
		t.Fatalf("%+v", fs)
	}
	if fs, _ := l.fuentes(context.Background(), "per", domain.Tarjeta{ID: "../x"}); len(fs) != 0 {
		t.Fatalf("%+v", fs)
	}
	// Si la carpeta del entorno es un symlink hacia fuera de Dir, no se lee.
	fuera := t.TempDir()
	if err := os.WriteFile(filepath.Join(fuera, "proceso.log"), []byte("ajeno\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(d)
	if err := os.Symlink(fuera, d); err != nil {
		t.Skip("sin symlinks")
	}
	if fs, _ := l.fuentes(context.Background(), "per", tj); len(fs) != 0 {
		t.Fatalf("una carpeta que escapa por symlink no se sigue: %+v", fs)
	}
}

func TestDentroDe(t *testing.T) {
	raiz := t.TempDir()
	if err := os.MkdirAll(filepath.Join(raiz, "a", "b"), 0o700); err != nil {
		t.Fatal(err)
	}
	if !dentroDe(raiz, filepath.Join(raiz, "a", "b")) {
		t.Error("dentro")
	}
	if dentroDe(raiz, raiz) {
		t.Error("la raíz misma no cuenta")
	}
	if dentroDe(raiz, filepath.Join(raiz, "no-existe")) || dentroDe(raiz, t.TempDir()) || dentroDe("/no/existe", raiz) {
		t.Error("fuera o inexistente")
	}
}
