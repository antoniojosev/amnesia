package memstore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// ArchivoMemoria es el nombre de la base dentro de la carpeta del workspace.
const ArchivoMemoria = "memoria.db"

// ErrWorkspaceInvalido indica que el nombre de workspace no sirve de carpeta.
var ErrWorkspaceInvalido = errors.New("memoria: nombre de workspace inválido")

var nombreWorkspaceRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// Almacenes abre, a demanda, la memoria de cada workspace:
// <Dir>/<workspace>/memoria.db (Dir es ~/.amnesia/workspaces). Una base por
// workspace: lo de un workspace no se mezcla con lo de otro. Es seguro para uso
// concurrente.
type Almacenes struct {
	Dir string

	mu       sync.Mutex
	abiertos map[string]*Store
}

func (a *Almacenes) ruta(workspace string) (string, error) {
	if !nombreWorkspaceRe.MatchString(workspace) || strings.Contains(workspace, "..") {
		return "", fmt.Errorf("%w: %q", ErrWorkspaceInvalido, workspace)
	}
	return filepath.Join(a.Dir, workspace, ArchivoMemoria), nil
}

// SubdirTranscripts es la carpeta, junto a memoria.db, con los transcripts crudos.
const SubdirTranscripts = "transcripts"

// DirTranscripts es la carpeta de los transcripts del workspace
// (<Dir>/<workspace>/transcripts). No la crea.
func (a *Almacenes) DirTranscripts(workspace string) (string, error) {
	ruta, err := a.ruta(workspace)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(ruta), SubdirTranscripts), nil
}

// Existe dice si el workspace ya tiene memoria en disco (o abierta), sin crearla.
func (a *Almacenes) Existe(workspace string) bool {
	ruta, err := a.ruta(workspace)
	if err != nil {
		return false
	}
	a.mu.Lock()
	_, abierto := a.abiertos[workspace]
	a.mu.Unlock()
	if abierto {
		return true
	}
	st, err := os.Stat(ruta)
	return err == nil && !st.IsDir()
}

// De devuelve la memoria del workspace, creándola y migrándola la primera vez.
func (a *Almacenes) De(workspace string) (*Store, error) {
	ruta, err := a.ruta(workspace)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if s, ok := a.abiertos[workspace]; ok {
		return s, nil
	}
	s, err := Abrir(ruta)
	if err != nil {
		return nil, fmt.Errorf("abrir la memoria de %s: %w", workspace, err)
	}
	if a.abiertos == nil {
		a.abiertos = map[string]*Store{}
	}
	a.abiertos[workspace] = s
	return s, nil
}

// Cerrar cierra todas las memorias abiertas.
func (a *Almacenes) Cerrar() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	var errs []error
	for k, s := range a.abiertos {
		errs = append(errs, s.Close())
		delete(a.abiertos, k)
	}
	return errors.Join(errs...)
}
