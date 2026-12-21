package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
)

// CarpetaRepo devuelve la carpeta del checkout de un repo del workspace: la
// que el manifiesto de entorno lee. Solo resuelve repos que el workspace
// declara (gestionados o de contexto) y que existen como carpeta en su raíz;
// cualquier otro nombre es manifiesto.ErrNoExiste, de modo que lo que llega de
// una petición nunca se convierte en una ruta sin pasar por aquí.
func (t *Trabajo) CarpetaRepo(workspace, repo string) (string, error) {
	ws, ok := t.WorkspacePorNombre(workspace)
	if !ok {
		return "", fmt.Errorf("%w: el workspace %q", manifiesto.ErrNoExiste, workspace)
	}
	if !slices.Contains(ws.Repos.Gestionados, repo) && !slices.Contains(ws.Repos.Contexto, repo) {
		return "", fmt.Errorf("%w: el repo %q no está en el workspace %q", manifiesto.ErrNoExiste, repo, workspace)
	}
	dir := filepath.Join(ws.Raiz, repo)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return "", fmt.Errorf("%w: la carpeta del repo %q no existe en este host", manifiesto.ErrNoExiste, repo)
	}
	return dir, nil
}
