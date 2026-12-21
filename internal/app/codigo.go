package app

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/archivos"
)

// Lectura del código de un workspace desde fuera de sus tarjetas: lo usan la
// Terminal general (su asistente, `amnesia ws …`) para consultar varios
// workspaces a la vez. Siempre sobre el checkout de cada repo, en solo lectura,
// y nunca devuelve archivos con pinta de secreto. Qué agente puede usarlo lo
// decide general_access (internal/transport/general).

// ErrSecreto: el archivo parece un secreto (.env, llaves…) y no se lee desde aquí.
var ErrSecreto = errors.New("parece un archivo de secretos: no se lee desde fuera de su tarjeta")

// ResultadoCodigo es una coincidencia de búsqueda en un repo del workspace.
type ResultadoCodigo struct {
	Repo  string `json:"repo"`
	Ruta  string `json:"ruta"`
	Linea int    `json:"linea"`
	Texto string `json:"texto"`
}

// EsSecreto dice si la ruta tiene pinta de guardar secretos.
func EsSecreto(ruta string) bool {
	b := strings.ToLower(path.Base(strings.ReplaceAll(ruta, "\\", "/")))
	switch {
	case b == ".env" || strings.HasPrefix(b, ".env.") && b != ".env.example" && b != ".env.sample" && b != ".env.template":
		return true
	case strings.HasPrefix(b, "id_rsa") || strings.HasPrefix(b, "id_ed25519") || strings.HasPrefix(b, "id_ecdsa"):
		return true
	case b == ".npmrc" || b == ".netrc" || b == ".pgpass" || b == "credentials" || b == "credentials.json" || b == ".git-credentials":
		return true
	}
	for _, ext := range []string{".pem", ".key", ".p12", ".pfx", ".keystore", ".jks", ".kdbx"} {
		if strings.HasSuffix(b, ext) {
			return true
		}
	}
	return false
}

// reposDe da los repos del workspace a mirar: uno (si se pide) o todos.
func (t *Trabajo) reposDe(ws, repo string) ([]string, error) {
	w, ok := t.WorkspacePorNombre(ws)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrSinWorkspace, ws)
	}
	todos := append(slices.Clone(w.Repos.Gestionados), w.Repos.Contexto...)
	if repo == "" {
		return todos, nil
	}
	if !slices.Contains(todos, repo) {
		return nil, fmt.Errorf("%w: el repo %q no está en el workspace %q", ErrSinWorkspace, repo, ws)
	}
	return []string{repo}, nil
}

func (t *Trabajo) raizRepo(ws, repo string) (archivos.Raiz, error) {
	dir, err := t.CarpetaRepo(ws, repo)
	if err != nil {
		return archivos.Raiz{}, err
	}
	return archivos.Raiz{Dir: dir, Tipo: archivos.TipoRepo, SoloLectura: true}, nil
}

// BuscarCodigo busca texto literal en los repos del workspace (git grep: sin
// binarios ni lo ignorado). Como mucho max coincidencias en total.
func (t *Trabajo) BuscarCodigo(ws, repo, q string, max int) ([]ResultadoCodigo, error) {
	if max <= 0 || max > 500 {
		max = 100
	}
	repos, err := t.reposDe(ws, repo)
	if err != nil {
		return nil, err
	}
	out := []ResultadoCodigo{}
	for _, r := range repos {
		raiz, err := t.raizRepo(ws, r)
		if err != nil {
			continue // un repo de contexto que no está en este host no rompe la búsqueda
		}
		res, err := raiz.Buscar(q, max-len(out))
		if err != nil {
			return nil, err
		}
		for _, x := range res {
			if EsSecreto(x.Ruta) {
				continue
			}
			texto := x.Texto
			if len(texto) > 300 {
				texto = texto[:300] + "…"
			}
			out = append(out, ResultadoCodigo{Repo: r, Ruta: x.Ruta, Linea: x.Linea, Texto: texto})
		}
		if len(out) >= max {
			break
		}
	}
	return out, nil
}

// LeerCodigo lee un archivo de un repo del workspace.
func (t *Trabajo) LeerCodigo(ws, repo, ruta string) (archivos.Contenido, error) {
	if EsSecreto(ruta) {
		return archivos.Contenido{}, ErrSecreto
	}
	raiz, err := t.raizRepo(ws, repo)
	if err != nil {
		return archivos.Contenido{}, err
	}
	return raiz.Leer(ruta)
}

// OperacionesGit son las consultas de git de solo lectura que se aceptan.
var OperacionesGit = map[string][]string{
	"status": {"status", "--short", "--branch"},
	"log":    {"log", "--oneline", "--decorate", "-n", "30"},
	"diff":   {"diff", "--stat"},
	"ramas":  {"branch", "--list", "--verbose", "--no-color"},
}

// MaxSalidaGit es lo más que se devuelve de una consulta de git.
const MaxSalidaGit = 64 << 10

// GitCodigo corre una consulta de solo lectura en el checkout de un repo.
func (t *Trabajo) GitCodigo(ctx context.Context, ws, repo, op string) (string, error) {
	args, ok := OperacionesGit[op]
	if !ok {
		return "", fmt.Errorf("%w: operación %q (status | log | diff | ramas)", ErrDirInvalido, op)
	}
	raiz, err := t.raizRepo(ws, repo)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.quotepath=off"}, args...)...)
	cmd.Dir = raiz.Dir
	b, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", op, err)
	}
	if len(b) > MaxSalidaGit {
		b = append(b[:MaxSalidaGit], []byte("\n… (cortado)")...)
	}
	return string(b), nil
}
