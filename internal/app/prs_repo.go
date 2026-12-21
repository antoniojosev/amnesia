package app

// Deducir el repo de una rama: tarjetas importadas con «repo» vacío (o con un
// repo que no está en este host) pero con la rama correcta. Se busca la rama
// entre los repos del workspace y se usa el que la tenga; la tarjeta no se
// escribe, el repo deducido solo viaja en la respuesta (PR.repo).

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Vida de la caché de repos deducidos: larga si se encontró (la rama no se
// muda de repo) y corta si no (puede aparecer tras un fetch o un push).
const (
	TTLRepoDeducido   = 10 * time.Minute
	TTLRepoNoDeducido = time.Minute
)

type repoDeducido struct {
	repo, dir string
	ok        bool
	vence     time.Time
}

// ramaBuscable descarta ramas que no pueden ser un nombre de rama de git.
func ramaBuscable(rama string) bool {
	if rama == "" || strings.HasPrefix(rama, "-") || strings.HasPrefix(rama, "/") || strings.HasSuffix(rama, "/") ||
		strings.Contains(rama, "..") || strings.Contains(rama, "//") || strings.ContainsAny(rama, " \t\n\r~^:?*[\\\x00\x7f") {
		return false
	}
	return true
}

// reposDelWorkspace: gestionados y luego de contexto, sin repetir ni nombres raros.
func reposDelWorkspace(ws workspace.Workspace) []string {
	var out []string
	visto := map[string]bool{}
	for _, l := range [][]string{ws.Repos.Gestionados, ws.Repos.Contexto} {
		for _, r := range l {
			if !visto[r] && nombreRepoValido(r) {
				visto[r] = true
				out = append(out, r)
			}
		}
	}
	return out
}

// fechaRama da la fecha (unix) del último commit de refs/heads/<rama> y de
// refs/remotes/origin/<rama> en dir (0 = la ref no está).
func fechaRama(ctx context.Context, dir, rama string) (local, remota int64) {
	cx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	lh, lr := "refs/heads/"+rama, "refs/remotes/origin/"+rama
	out, err := git(cx, dir, "for-each-ref", "--format=%(refname)%09%(committerdate:unix)", lh, lr)
	if err != nil {
		return 0, 0
	}
	for _, l := range strings.Split(out, "\n") {
		ref, f, ok := strings.Cut(strings.TrimSpace(l), "\t")
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(f, 10, 64)
		if err != nil || n <= 0 {
			n = 1 // existe aunque no se sepa la fecha
		}
		// for-each-ref también casa prefijos («rama/otra»): solo vale la ref exacta.
		switch ref {
		case lh:
			local = n
		case lr:
			remota = n
		}
	}
	return local, remota
}

// deducirRepo busca la rama entre los repos del workspace que están en este
// host: primero como rama local; si en ninguno, como origin/<rama>. Si está en
// varios, gana el de commit más reciente en esa rama (empate: el primero según
// el orden del workspace).
func deducirRepo(ctx context.Context, ws workspace.Workspace, rama string) (repo, dir string, ok bool) {
	if !ramaBuscable(rama) || ws.Raiz == "" {
		return "", "", false
	}
	var mejorL, mejorR struct {
		repo, dir string
		f         int64
	}
	for _, r := range reposDelWorkspace(ws) {
		if ctx.Err() != nil {
			break
		}
		d := filepath.Join(ws.Raiz, r)
		if !esDir(d) {
			continue
		}
		l, rm := fechaRama(ctx, d, rama)
		if l > mejorL.f {
			mejorL.repo, mejorL.dir, mejorL.f = r, d, l
		}
		if rm > mejorR.f {
			mejorR.repo, mejorR.dir, mejorR.f = r, d, rm
		}
	}
	switch {
	case mejorL.repo != "":
		return mejorL.repo, mejorL.dir, true
	case mejorR.repo != "":
		return mejorR.repo, mejorR.dir, true
	}
	return "", "", false
}

// repoDeRama es deducirRepo con caché por host, objetivo (tablero e id de la
// tarjeta, o workspace e id del hilo) y rama.
func (s *PRsGitHub) repoDeRama(ctx context.Context, ws workspace.Workspace, clave, rama string) (string, string, bool) {
	k := ws.Host + "\x00" + clave + "\x00" + rama
	s.mu.Lock()
	s.iniciarLocked()
	e, hit := s.deducidos[k]
	s.mu.Unlock()
	if hit && s.ahora().Before(e.vence) && (!e.ok || esDir(e.dir)) {
		return e.repo, e.dir, e.ok
	}
	repo, dir, ok := deducirRepo(ctx, ws, rama)
	if ctx.Err() != nil { // a medias: no se recuerda
		return repo, dir, ok
	}
	ttl := TTLRepoNoDeducido
	if ok {
		ttl = TTLRepoDeducido
	}
	s.mu.Lock()
	s.deducidos[k] = repoDeducido{repo: repo, dir: dir, ok: ok, vence: s.ahora().Add(ttl)}
	s.mu.Unlock()
	return repo, dir, ok
}

// avisoRamaPerdida explica que no se encontró dónde está la rama.
func avisoRamaPerdida(repo, rama string) string {
	if repo == "" {
		return fmt.Sprintf("la rama %s no está en ningún repo de este workspace", rama)
	}
	return fmt.Sprintf("%s: el repo no está en este host y la rama %s no está en ningún otro repo de este workspace", repo, rama)
}

// avisoRepoNoEsta es el aviso de un repo sin checkout en este host (sin «: » colgando si falta el nombre).
func avisoRepoNoEsta(repo, rama string) string {
	if repo == "" {
		return fmt.Sprintf("la tarjeta tiene la rama %s pero no dice en qué repo", rama)
	}
	return repo + ": el repo no está en este host"
}
