package manifiesto

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"

	"github.com/antoniojosev/amnesia/internal/archivos"
)

// maxArchivo es el tamaño máximo de un archivo de configuración que se lee.
// Un manifiesto de verdad pesa unos pocos KB; esto solo acota a un repo hostil.
const maxArchivo = 1 << 20

// errNoHay lo devuelve leerRepo cuando el archivo no existe.
var errNoHay = errors.New("no existe")

// repo es la carpeta de un checkout desde la que se leen las fuentes.
type repo struct{ raiz archivos.Raiz }

func nuevoRepo(dir string) repo {
	return repo{raiz: archivos.Raiz{Dir: dir, Tipo: archivos.TipoRepo, SoloLectura: true}}
}

// ruta devuelve la ruta real de rel dentro del repo. Rechaza lo que escapa por
// «..» o por un enlace simbólico: un repo ajeno no debe poder hacernos leer
// archivos de fuera.
func (r repo) ruta(rel string) (string, error) {
	abs, _, err := r.raiz.RutaSegura(rel)
	return abs, err
}

// leer lee un archivo del repo (errNoHay si no existe). Los errores no
// repiten el contenido.
func (r repo) leer(rel string) ([]byte, error) {
	abs, err := r.ruta(rel)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", rel, err)
	}
	st, err := os.Stat(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errNoHay
		}
		return nil, fmt.Errorf("%s: %w", rel, err)
	}
	if !st.Mode().IsRegular() {
		return nil, errNoHay
	}
	if st.Size() > maxArchivo {
		return nil, fmt.Errorf("%s: pesa más de %d KB", rel, maxArchivo>>10)
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", rel, err)
	}
	return b, nil
}

// existe dice si rel es un archivo regular del repo.
func (r repo) existe(rel string) bool {
	abs, err := r.ruta(rel)
	if err != nil {
		return false
	}
	st, err := os.Stat(abs)
	return err == nil && st.Mode().IsRegular()
}

// existeDir dice si rel es un directorio del repo.
func (r repo) existeDir(rel string) bool {
	abs, err := r.ruta(rel)
	if err != nil {
		return false
	}
	st, err := os.Stat(abs)
	return err == nil && st.IsDir()
}

// subdirs lista los nombres de los subdirectorios de rel, ordenados.
func (r repo) subdirs(rel string) []string {
	abs, err := r.ruta(rel)
	if err != nil {
		return nil
	}
	ents, err := os.ReadDir(abs)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".git") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}
