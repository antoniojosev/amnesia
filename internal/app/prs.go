package app

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// IntervaloPRs es cada cuánto, como mucho, se pregunta por los PRs de una
// tarjeta al abrirla. El refresco explícito no lo respeta.
const IntervaloPRs = 60 * time.Second

// plazoPRs acota una consulta perezosa entera (todos los repos de la tarjeta).
const plazoPRs = 90 * time.Second

// ConsultorPRs pregunta por los PRs de una rama (adapters/gh).
type ConsultorPRs interface {
	PRsDeRama(ctx context.Context, dir, rama, ghConfigDir string) ([]domain.PR, error)
}

// GitPRs es lo de git que necesita la detección: la rama principal y si
// existe la de QA.
type GitPRs interface {
	RamaPorDefecto(ctx context.Context, repo string) (string, error)
	RefExiste(ctx context.Context, repo, ref string) bool
}

// ResultadoPRs es lo que dejó una detección.
type ResultadoPRs struct {
	// Consultado: GitHub respondió por al menos un repo de la tarjeta.
	Consultado bool `json:"consultado"`
	// Cambio: se escribió algo en la tarjeta.
	Cambio bool `json:"cambio"`
	// Avisos explica lo que no se pudo consultar (gh ausente, repo en otro host…).
	Avisos     []string             `json:"avisos,omitempty"`
	Repos      []domain.RepoTrabajo `json:"repos"`
	Despliegue domain.Despliegue    `json:"despliegue"`
}

// DetectorPRs rellena repos[].prs y despliegue de una tarjeta con lo que dice
// GitHub de su rama. Sin cron: se pide al abrir la tarjeta (Pedir, con tope
// de una consulta por IntervaloPRs) o a mano (Refrescar).
type DetectorPRs struct {
	Trabajo   *Trabajo
	Consultor ConsultorPRs
	Git       GitPRs
	// Intervalo entre consultas perezosas de una tarjeta (0 = IntervaloPRs).
	Intervalo time.Duration
	// Reloj para tests (nil = time.Now).
	Reloj func() time.Time

	mu      sync.Mutex
	ultimo  map[string]time.Time
	enCurso map[string]bool
	wg      sync.WaitGroup
}

func (d *DetectorPRs) ahora() time.Time {
	if d.Reloj != nil {
		return d.Reloj()
	}
	return time.Now()
}

// Pedir lanza en segundo plano la detección de la tarjeta si tiene alguna
// rama y no se consultó hace menos del intervalo. Nunca bloquea.
func (d *DetectorPRs) Pedir(tablero string, tj domain.Tarjeta) {
	if d == nil || d.Consultor == nil || !tieneRama(tj) {
		return
	}
	intervalo := d.Intervalo
	if intervalo <= 0 {
		intervalo = IntervaloPRs
	}
	clave := tablero + "\x00" + tj.ID
	d.mu.Lock()
	if d.ultimo == nil {
		d.ultimo, d.enCurso = map[string]time.Time{}, map[string]bool{}
	}
	if d.enCurso[clave] || (!d.ultimo[clave].IsZero() && d.ahora().Sub(d.ultimo[clave]) < intervalo) {
		d.mu.Unlock()
		return
	}
	d.enCurso[clave], d.ultimo[clave] = true, d.ahora()
	d.mu.Unlock()
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer func() {
			d.mu.Lock()
			delete(d.enCurso, clave)
			d.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), plazoPRs)
		defer cancel()
		_, _ = d.Refrescar(ctx, tablero, tj.ID) // los fallos solo dejan la tarjeta como estaba
	}()
}

// Esperar aguarda a las detecciones en segundo plano (tests y apagado).
func (d *DetectorPRs) Esperar() { d.wg.Wait() }

// Refrescar consulta ya los PRs de todas las ramas de la tarjeta y escribe lo
// que cambió. Si gh falta o falla, no toca nada y lo cuenta en Avisos.
func (d *DetectorPRs) Refrescar(ctx context.Context, tablero, id string) (ResultadoPRs, error) {
	ws, ok := d.Trabajo.Workspace(tablero)
	if !ok {
		return ResultadoPRs{}, fmt.Errorf("%w: %s", ErrSinWorkspace, tablero)
	}
	tj, err := d.Trabajo.Svc.Tarjeta(tablero, id)
	if err != nil {
		return ResultadoPRs{}, err
	}
	d.mu.Lock()
	if d.ultimo == nil {
		d.ultimo, d.enCurso = map[string]time.Time{}, map[string]bool{}
	}
	d.ultimo[tablero+"\x00"+id] = d.ahora()
	d.mu.Unlock()

	res := ResultadoPRs{}
	if d.Consultor == nil {
		res.Avisos = append(res.Avisos, "este daemon no consulta PRs")
		return d.cerrar(res, tj), nil
	}
	detectados := map[int]deteccion{} // índice en tj.Repos → lo detectado
	for i, r := range tj.Repos {
		if strings.TrimSpace(r.Rama) == "" {
			continue
		}
		dir := dirRepoPRs(ws, r)
		if dir == "" {
			res.Avisos = append(res.Avisos, avisoRepoNoEsta(r.Repo, r.Rama))
			continue
		}
		prs, err := d.Consultor.PRsDeRama(ctx, dir, r.Rama, ws.Identidad.GhConfigDir)
		if err != nil {
			res.Avisos = append(res.Avisos, avisoGH(r.Repo, err))
			continue
		}
		res.Consultado = true
		detectados[i] = clasificarPRs(prs, d.ramaQA(ctx, ws, dir), d.principal(ctx, dir, r.Base))
	}
	if len(detectados) == 0 {
		return d.cerrar(res, tj), nil
	}

	// Se relee justo antes de escribir para pisar lo menos posible lo que otro
	// haya cambiado (p. ej. trabajar registra un worktree) mientras GitHub respondía.
	if fresca, err := d.Trabajo.Svc.Tarjeta(tablero, id); err == nil {
		tj = fresca
	}
	repos := slices.Clone(tj.Repos)
	desp := tj.Despliegue
	orden := make([]int, 0, len(detectados))
	for i := range detectados {
		orden = append(orden, i)
	}
	slices.Sort(orden)
	for _, i := range orden {
		det := detectados[i]
		if i >= len(repos) {
			continue
		}
		repos[i].PRs = det.fundir(repos[i].PRs)
		if det.qaConocido {
			desp.QA = det.despliegue.QA
		}
		if det.prodConocido {
			desp.Prod = det.despliegue.Prod
		}
	}
	autor := sistema()
	if !reflect.DeepEqual(normalizarRepos(repos), normalizarRepos(tj.Repos)) {
		if err := d.Trabajo.Svc.Campo(ctx, tablero, id, autor, "repos", repos); err != nil {
			return res, err
		}
		res.Cambio = true
		tj.Repos = repos
	}
	if desp != tj.Despliegue {
		if err := d.Trabajo.Svc.Campo(ctx, tablero, id, autor, "despliegue", desp); err != nil {
			return res, err
		}
		res.Cambio = true
		tj.Despliegue = desp
	}
	return d.cerrar(res, tj), nil
}

func (d *DetectorPRs) cerrar(res ResultadoPRs, tj domain.Tarjeta) ResultadoPRs {
	res.Repos, res.Despliegue = tj.Repos, tj.Despliegue
	if res.Repos == nil {
		res.Repos = []domain.RepoTrabajo{}
	}
	return res
}

// ramaQA es la del workspace o, si no fija una, «qa» si el repo la tiene.
func (d *DetectorPRs) ramaQA(ctx context.Context, ws workspace.Workspace, dir string) string {
	if ws.PRs.RamaQA != "" {
		return ws.PRs.RamaQA
	}
	if d.Git != nil && (d.Git.RefExiste(ctx, dir, "refs/remotes/origin/qa") || d.Git.RefExiste(ctx, dir, "refs/heads/qa")) {
		return "qa"
	}
	return ""
}

// principal es la rama por defecto del repo (sin «origin/»); si git no la da,
// la base de la tarjeta.
func (d *DetectorPRs) principal(ctx context.Context, dir, base string) string {
	if d.Git != nil {
		if r, err := d.Git.RamaPorDefecto(ctx, dir); err == nil && r != "" {
			return strings.TrimPrefix(r, "origin/")
		}
	}
	return strings.TrimPrefix(base, "origin/")
}

// dirRepoPRs es donde correr gh: el worktree de la tarjeta en este host o, si
// no, el checkout del repo bajo la raíz del workspace ("" si no está aquí).
func dirRepoPRs(ws workspace.Workspace, r domain.RepoTrabajo) string {
	if wt, ok := strings.CutPrefix(r.Worktree, ws.Host+":"); ok && wt != "" && esDir(wt) {
		return wt
	}
	if nombreRepoValido(r.Repo) {
		if dir := filepath.Join(ws.Raiz, r.Repo); esDir(dir) {
			return dir
		}
	}
	return ""
}

func tieneRama(tj domain.Tarjeta) bool {
	for _, r := range tj.Repos {
		if strings.TrimSpace(r.Rama) != "" {
			return true
		}
	}
	return false
}

// normalizarRepos iguala nil y [] para comparar sin escribir de más.
func normalizarRepos(rs []domain.RepoTrabajo) []domain.RepoTrabajo {
	out := slices.Clone(rs)
	for i := range out {
		if len(out[i].PRs.Main) == 0 {
			out[i].PRs.Main = nil
		}
		if len(out[i].PRs.Detalle) == 0 {
			out[i].PRs.Detalle = nil
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// deteccion es lo que se sacó de los PRs de una rama.
type deteccion struct {
	qa      *domain.PR
	main    []domain.PR
	detalle []domain.PR
	// qaConocido/prodConocido: hay algún PR hacia esa rama (si no, despliegue
	// no se toca de ese lado: puede venir de una importación o a mano).
	qaConocido, prodConocido bool
	despliegue               domain.Despliegue
}

// fundir aplica lo detectado sobre los PRs que ya tenía el repo: lo que no se
// detectó se deja como estaba.
func (d deteccion) fundir(prev domain.PRs) domain.PRs {
	out := prev
	if d.qa != nil {
		out.QA = d.qa.Numero
	}
	if len(d.main) > 0 {
		out.Main = make([]int, len(d.main))
		for i, p := range d.main {
			out.Main[i] = p.Numero
		}
	}
	if len(d.detalle) > 0 {
		out.Detalle = d.detalle
	}
	return out
}

// clasificarPRs reparte los PRs de una rama: el de QA (base = ramaQA; gana el
// fusionado más reciente, luego el abierto y luego el cerrado de número más
// alto) y los de la rama principal (los no cerrados). ramaQA vacía = sin QA.
func clasificarPRs(prs []domain.PR, ramaQA, principal string) deteccion {
	var det deteccion
	var aQA, aMain []domain.PR
	for _, p := range prs {
		switch {
		case ramaQA != "" && p.Base == ramaQA:
			aQA = append(aQA, p)
		case principal != "" && p.Base == principal:
			aMain = append(aMain, p)
		}
	}
	if len(aQA) > 0 {
		det.qaConocido = true
		qa := mejorPR(aQA)
		det.qa = &qa
		det.detalle = append(det.detalle, qa)
		det.despliegue.QA = textoDespliegue([]domain.PR{qa})
	}
	if len(aMain) > 0 {
		det.prodConocido = true
		slices.SortFunc(aMain, func(a, b domain.PR) int { return a.Numero - b.Numero })
		for _, p := range aMain {
			if p.Estado != domain.PRCerrado {
				det.main = append(det.main, p)
			}
		}
		if len(det.main) > 0 {
			det.detalle = append(det.detalle, det.main...)
		} else {
			det.detalle = append(det.detalle, aMain[len(aMain)-1])
		}
		det.despliegue.Prod = textoDespliegue(aMain)
	}
	return det
}

// mejorPR: el fusionado más reciente; si no, el abierto más alto; si no, el
// cerrado más alto.
func mejorPR(ps []domain.PR) domain.PR {
	var mejor domain.PR
	rango := func(p domain.PR) int {
		switch p.Estado {
		case domain.PRFusionado:
			return 3
		case domain.PRAbierto:
			return 2
		}
		return 1
	}
	for _, p := range ps {
		switch rm, rp := rango(mejor), rango(p); {
		case mejor.Numero == 0, rp > rm:
			mejor = p
		case rp == rm && p.Estado == domain.PRFusionado && p.Fusionado.After(mejor.Fusionado):
			mejor = p
		case rp == rm && p.Estado != domain.PRFusionado && p.Numero > mejor.Numero:
			mejor = p
		}
	}
	return mejor
}

// textoDespliegue: «fusionado AAAA-MM-DD», «PR abierto #N» o «PR cerrado #N».
func textoDespliegue(ps []domain.PR) string {
	if len(ps) == 0 {
		return ""
	}
	p := mejorPR(ps)
	switch p.Estado {
	case domain.PRFusionado:
		if p.Fusionado.IsZero() {
			return "fusionado"
		}
		return "fusionado " + p.Fusionado.Local().Format("2006-01-02")
	case domain.PRAbierto:
		return fmt.Sprintf("PR abierto #%d", p.Numero)
	}
	return fmt.Sprintf("PR cerrado #%d", p.Numero)
}
