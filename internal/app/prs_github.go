package app

// La pestaña PR de una tarjeta o un hilo: lista, detalle, log de un check y
// acciones (crear, fusionar, revisar, comentar…), todo con la CLI gh y la sesión
// de quien corre el daemon (con el GH_CONFIG_DIR de la identidad del workspace).
//
// Al día sin cron externo: una caché corta por PR y un ticker interno (Correr)
// que repasa como mucho N tarjetas en revisión o en curso, y los hilos abiertos
// que la interfaz ya listó, y deja su resumen (EstadoPR) para el tablero.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/gh"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// ClienteGitHub es lo que la pestaña PR usa de gh (adapters/gh.Cliente); los
// tests ponen uno falso.
type ClienteGitHub interface {
	Disponible() bool
	ListarPRs(ctx context.Context, dir, rama, ghConfigDir string) ([]gh.Resumen, error)
	VerPR(ctx context.Context, dir, ghConfigDir string, n int) (gh.Detalle, error)
	LogJob(ctx context.Context, dir, ghConfigDir, slug string, job int64, lineas int) ([]string, error)
	Operar(ctx context.Context, dir, ghConfigDir string, op gh.Operacion) (string, error)
}

// EstadoPR es el resumen de un PR que viaja con la tarjeta (pr_estado) y el hilo.
type EstadoPR struct {
	Numero   int    `json:"numero"`
	Estado   string `json:"estado"` // abierto | borrador | fusionado | cerrado
	Checks   string `json:"checks"` // ok | falla | corriendo | ninguno
	Decision string `json:"decision"`
}

// Errores de la pestaña PR (el transporte los traduce a 400/404/409/422).
var (
	ErrPRInvalido  = errors.New("petición inválida")
	ErrPRNoExiste  = errors.New("no existe")
	ErrPRConflicto = errors.New("conflicto")
	// ErrPRRechazo: gh o GitHub no hicieron lo pedido (sin gh, sin sesión, sin
	// permiso, validación de GitHub…).
	ErrPRRechazo = errors.New("GitHub no lo hizo")
)

func prInvalido(f string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrPRInvalido, fmt.Sprintf(f, a...))
}
func prNoExiste(f string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrPRNoExiste, fmt.Sprintf(f, a...))
}
func prConflicto(f string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrPRConflicto, fmt.Sprintf(f, a...))
}

// Valores por defecto.
const (
	TTLListaPRs       = 60 * time.Second
	TTLDetallePR      = 30 * time.Second
	IntervaloRefresco = 3 * time.Minute
	MaxPRsPorCiclo    = 15
	// LineasLogJob es cuántas líneas del final del log de un job se devuelven.
	LineasLogJob      = 200
	maxRunsReejecutar = 10
)

// ObjetivoPR es de quién son los PRs: una tarjeta o un hilo.
type ObjetivoPR struct {
	Tablero, Tarjeta string // tarjeta
	Workspace, Hilo  string // hilo (id, clave o nombre)
}

// EsHilo dice si el objetivo es un hilo.
func (o ObjetivoPR) EsHilo() bool { return o.Hilo != "" }

// repoPR es un repo del objetivo con rama, donde correr gh.
type repoPR struct {
	Repo, Dir, Rama, Base string
}

// contextoPR es el objetivo resuelto.
type contextoPR struct {
	clave   string // estable: «t:<tablero>/<id>» o «h:<workspace>/<id del hilo>»
	tablero string // el de la tarjeta ("" en un hilo)
	ws      workspace.Workspace
	titulo  string
	ref     string // ID de la tarjeta o clave del hilo, para «Refs»
	repos   []repoPR
	avisos  []string
	tj      *domain.Tarjeta
}

func (c contextoPR) repo(nombre string) (repoPR, bool) {
	for _, r := range c.repos {
		if r.Repo == nombre {
			return r, true
		}
	}
	return repoPR{}, false
}

type cacheLista struct {
	ts     time.Time
	prs    []gh.Resumen
	avisos []string
}

type cacheDetalle struct {
	ts time.Time
	d  gh.Detalle
}

// hiloVisto es un hilo cuya rama tiene (o puede tener) PR, anotado al listarlo.
type hiloVisto struct {
	ws     string
	hilo   string
	activo bool
	visto  time.Time
}

// PRsGitHub es el servicio de la pestaña PR.
type PRsGitHub struct {
	Trabajo *Trabajo
	GH      ClienteGitHub
	Git     GitPRs
	// Detector, si está, se refresca tras crear, fusionar, cerrar o reabrir (repos[].prs y despliegue).
	Detector *DetectorPRs
	// TTLLista, TTLDetalle: vida de la caché (0 = los valores por defecto).
	TTLLista, TTLDetalle time.Duration
	// Intervalo del refresco en segundo plano (0 = IntervaloRefresco; < 0 = apagado).
	Intervalo time.Duration
	// MaxPorCiclo: cuántas tarjetas o hilos consulta cada vuelta (0 = MaxPRsPorCiclo).
	MaxPorCiclo int
	Reloj       func() time.Time
	Logger      *slog.Logger

	mu       sync.Mutex
	listas   map[string]cacheLista
	detalles map[string]cacheDetalle
	estados  map[string]EstadoPR
	hilos    map[string]hiloVisto
	pedidos  map[string]time.Time
	// deducidos: repo deducido de la rama de un objetivo sin repo (ver prs_repo.go).
	deducidos map[string]repoDeducido
	subs      map[string]map[chan struct{}]struct{}
	cursor    int
	sinGH     bool // el último ciclo vio que gh no está o no tiene sesión
	wg        sync.WaitGroup
}

func (s *PRsGitHub) ahora() time.Time {
	if s.Reloj != nil {
		return s.Reloj()
	}
	return time.Now()
}

func (s *PRsGitHub) iniciarLocked() {
	if s.listas == nil {
		s.listas, s.detalles = map[string]cacheLista{}, map[string]cacheDetalle{}
		s.estados, s.hilos, s.pedidos = map[string]EstadoPR{}, map[string]hiloVisto{}, map[string]time.Time{}
		s.subs = map[string]map[chan struct{}]struct{}{}
	}
	if s.deducidos == nil {
		s.deducidos = map[string]repoDeducido{}
	}
}

func (s *PRsGitHub) ttlLista() time.Duration {
	if s.TTLLista > 0 {
		return s.TTLLista
	}
	return TTLListaPRs
}

func (s *PRsGitHub) ttlDetalle() time.Duration {
	if s.TTLDetalle > 0 {
		return s.TTLDetalle
	}
	return TTLDetallePR
}

// ---- Resolver el objetivo ----

func (s *PRsGitHub) contexto(ctx context.Context, o ObjetivoPR) (contextoPR, error) {
	if s.Trabajo == nil {
		return contextoPR{}, prNoExiste("este daemon no tiene workspaces")
	}
	if o.EsHilo() {
		ws, h, g, err := s.Trabajo.gitDeHilo(ctx, o.Workspace, o.Hilo)
		if err != nil {
			return contextoPR{}, err
		}
		c := contextoPR{clave: "h:" + ws.Nombre + "/" + h.ID, ws: ws, titulo: h.Nombre,
			ref: domain.ClaveHilo(domain.PrefijoHilos(ws.Tablero.Prefijo, ws.Nombre), h.Numero)}
		switch {
		case g.Rama == "":
			c.avisos = append(c.avisos, "el hilo no se trabaja en una rama de un repo del workspace")
		case g.Rama == g.Base:
			c.avisos = append(c.avisos, fmt.Sprintf("el hilo trabaja en la rama base (%s): sin PR propio", g.Base))
		case g.Repo == "":
			// La carpeta no es un repo del workspace, pero la rama puede estar en uno.
			if repo, dir, ok := s.repoDeRama(ctx, ws, c.clave, g.Rama); ok {
				c.repos = append(c.repos, repoPR{Repo: repo, Dir: dir, Rama: g.Rama, Base: g.Base})
			} else {
				c.avisos = append(c.avisos, avisoRamaPerdida("", g.Rama))
			}
		default:
			c.repos = append(c.repos, repoPR{Repo: g.Repo, Dir: g.Carpeta, Rama: g.Rama, Base: g.Base})
		}
		return c, nil
	}
	ws, ok := s.Trabajo.Workspace(o.Tablero)
	if !ok {
		return contextoPR{}, fmt.Errorf("%w: %s", ErrSinWorkspace, o.Tablero)
	}
	tj, err := s.Trabajo.Svc.Tarjeta(o.Tablero, o.Tarjeta)
	if err != nil {
		return contextoPR{}, err
	}
	c := contextoPR{clave: "t:" + o.Tablero + "/" + tj.ID, tablero: o.Tablero, ws: ws, titulo: tj.Titulo, ref: tj.ID, tj: &tj}
	for _, r := range tj.Repos {
		r.Repo, r.Rama = strings.TrimSpace(r.Repo), strings.TrimSpace(r.Rama)
		if r.Rama == "" {
			continue
		}
		repo, dir := r.Repo, ""
		if repo != "" {
			dir = dirRepoPRs(ws, r)
		}
		if dir == "" {
			// Sin repo (tarjetas importadas) o con uno que no está aquí: se deduce
			// de la rama, sin escribir la tarjeta.
			var ok bool
			if repo, dir, ok = s.repoDeRama(ctx, ws, c.clave, r.Rama); !ok {
				c.avisos = append(c.avisos, avisoRamaPerdida(r.Repo, r.Rama))
				continue
			}
		}
		if slices.ContainsFunc(c.repos, func(x repoPR) bool { return x.Repo == repo }) {
			continue
		}
		c.repos = append(c.repos, repoPR{Repo: repo, Dir: dir, Rama: r.Rama, Base: strings.TrimPrefix(r.Base, "origin/")})
	}
	if len(c.repos) == 0 && len(c.avisos) == 0 {
		c.avisos = append(c.avisos, "la tarjeta aún no tiene rama")
	}
	return c, nil
}

// avisoGH explica por qué no se pudo consultar GitHub.
func avisoGH(repo string, err error) string {
	pre := ""
	if repo != "" {
		pre = repo + ": "
	}
	var es *gh.ErrSalida
	switch {
	case errors.Is(err, gh.ErrNoDisponible) && strings.Contains(err.Error(), "instalado"):
		return pre + "falta la CLI de GitHub (gh): instálala desde https://cli.github.com y corre «gh auth login»"
	case errors.Is(err, gh.ErrNoDisponible):
		return pre + "gh no tiene sesión: corre «gh auth login» (con el GH_CONFIG_DIR del workspace si lo fija)"
	case errors.As(err, &es) && (strings.Contains(es.Stderr, "none of the git remotes") || strings.Contains(es.Stderr, "not a git repository") || strings.Contains(es.Stderr, "no git remotes")):
		return pre + "el repo no tiene un remoto de GitHub"
	}
	return pre + err.Error()
}

func (s *PRsGitHub) avisoSinCliente() []string {
	if s.GH == nil {
		return []string{"este daemon no consulta GitHub"}
	}
	if !s.GH.Disponible() {
		return []string{avisoGH("", fmt.Errorf("%w: no está instalado", gh.ErrNoDisponible))}
	}
	return nil
}

// ---- Lista ----

// Listar devuelve los PRs de las ramas del objetivo (de la caché si es reciente
// y no se pide fresco) y explica en avisos lo que no se pudo consultar.
func (s *PRsGitHub) Listar(ctx context.Context, o ObjetivoPR, fresco bool) ([]gh.Resumen, []string, error) {
	c, err := s.contexto(ctx, o)
	if err != nil {
		return nil, nil, err
	}
	prs, avisos := s.listar(ctx, c, fresco)
	return prs, avisos, nil
}

func (s *PRsGitHub) listar(ctx context.Context, c contextoPR, fresco bool) ([]gh.Resumen, []string) {
	avisos := slices.Clone(c.avisos)
	out := []gh.Resumen{}
	if len(c.repos) == 0 {
		return out, avisos
	}
	if a := s.avisoSinCliente(); a != nil {
		return out, append(avisos, a...)
	}
	consultado := false
	for _, r := range c.repos {
		prs, a, ok := s.listaRepo(ctx, c, r, fresco)
		avisos = append(avisos, a...)
		consultado = consultado || ok
		out = append(out, prs...)
	}
	ordenarResumenes(out)
	if consultado {
		s.fijarEstado(c, out)
	}
	return out, avisos
}

func claveLista(c contextoPR, r repoPR) string { return c.clave + "\x00" + r.Repo + "\x00" + r.Rama }

// listaRepo devuelve los PRs de la rama de un repo; ok = GitHub respondió (ahora o en caché).
func (s *PRsGitHub) listaRepo(ctx context.Context, c contextoPR, r repoPR, fresco bool) ([]gh.Resumen, []string, bool) {
	k := claveLista(c, r)
	s.mu.Lock()
	s.iniciarLocked()
	e, ok := s.listas[k]
	s.mu.Unlock()
	if ok && !fresco && s.ahora().Sub(e.ts) < s.ttlLista() {
		return slices.Clone(e.prs), slices.Clone(e.avisos), e.avisos == nil
	}
	prs, err := s.GH.ListarPRs(ctx, r.Dir, r.Rama, c.ws.Identidad.GhConfigDir)
	if err != nil {
		a := []string{avisoGH(r.Repo, err)}
		s.mu.Lock()
		s.listas[k] = cacheLista{ts: s.ahora(), prs: nil, avisos: a}
		s.pedidos[c.clave] = s.ahora()
		s.mu.Unlock()
		return nil, a, false
	}
	for i := range prs {
		prs[i].Repo = r.Repo
	}
	s.mu.Lock()
	s.listas[k] = cacheLista{ts: s.ahora(), prs: prs}
	s.pedidos[c.clave] = s.ahora()
	s.mu.Unlock()
	return slices.Clone(prs), nil, true
}

// ordenarResumenes: abiertos y borradores primero; dentro, el número más alto.
func ordenarResumenes(ps []gh.Resumen) {
	rango := func(e string) int {
		switch e {
		case gh.EstadoAbierto, gh.EstadoBorrador:
			return 0
		case gh.EstadoFusionado:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(ps, func(a, b gh.Resumen) int {
		if ra, rb := rango(a.Estado), rango(b.Estado); ra != rb {
			return ra - rb
		}
		return b.Numero - a.Numero
	})
}

// principalDe elige el PR que resume al objetivo: el abierto (o borrador) más
// alto; si no hay, el fusionado más reciente; si no, el cerrado más alto.
func principalDe(ps []gh.Resumen) (gh.Resumen, bool) {
	if len(ps) == 0 {
		return gh.Resumen{}, false
	}
	c := slices.Clone(ps)
	ordenarResumenes(c)
	mejor := c[0]
	if mejor.Estado == gh.EstadoFusionado {
		for _, p := range c {
			if p.Estado == gh.EstadoFusionado && p.Actualizado.After(mejor.Actualizado) {
				mejor = p
			}
		}
	}
	return mejor, true
}

func estadoDe(ps []gh.Resumen) (EstadoPR, bool) {
	p, ok := principalDe(ps)
	if !ok {
		return EstadoPR{}, false
	}
	return EstadoPR{Numero: p.Numero, Estado: p.Estado, Checks: p.Checks.Estado, Decision: p.Decision}, true
}

// fijarEstado guarda el resumen del objetivo y avisa al tablero si cambió.
func (s *PRsGitHub) fijarEstado(c contextoPR, ps []gh.Resumen) {
	e, ok := estadoDe(ps)
	s.mu.Lock()
	s.iniciarLocked()
	prev, tenia := s.estados[c.clave]
	cambio := tenia != ok || prev != e
	if ok {
		s.estados[c.clave] = e
	} else {
		delete(s.estados, c.clave)
	}
	var avisar []chan struct{}
	if cambio && c.tablero != "" {
		for ch := range s.subs[c.tablero] {
			avisar = append(avisar, ch)
		}
	}
	s.mu.Unlock()
	for _, ch := range avisar {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// EstadoTarjeta da lo último que se sabe del PR de una tarjeta (nil = nada).
// No consulta GitHub.
func (s *PRsGitHub) EstadoTarjeta(tablero, id string) *EstadoPR {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.estados["t:"+tablero+"/"+id]; ok {
		return &e
	}
	return nil
}

// Suscribir avisa (sin datos) cada vez que cambia el resumen del PR de una
// tarjeta del tablero. cancelar deja de avisar.
func (s *PRsGitHub) Suscribir(tablero string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.iniciarLocked()
	if s.subs[tablero] == nil {
		s.subs[tablero] = map[chan struct{}]struct{}{}
	}
	s.subs[tablero][ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		delete(s.subs[tablero], ch)
		s.mu.Unlock()
	}
}

// PRDeHilo da el PR de la rama de un hilo y su resumen, de la caché. Anota el
// hilo para el refresco y, si es activo y no se consultó hace poco, lanza una
// consulta en segundo plano. Nunca bloquea.
func (s *PRsGitHub) PRDeHilo(ws workspace.Workspace, hilo string, activo bool, _ PRHiloGit) (int, *EstadoPR) {
	clave := "h:" + ws.Nombre + "/" + hilo
	s.mu.Lock()
	s.iniciarLocked()
	s.hilos[clave] = hiloVisto{ws: ws.Nombre, hilo: hilo, activo: activo, visto: s.ahora()}
	e, ok := s.estados[clave]
	pedir := activo && s.GH != nil && !s.sinGH && s.ahora().Sub(s.pedidos[clave]) >= s.ttlLista()
	if pedir {
		s.pedidos[clave] = s.ahora()
	}
	s.mu.Unlock()
	if pedir {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), plazoPRs)
			defer cancel()
			_, _, _ = s.Listar(ctx, ObjetivoPR{Workspace: ws.Nombre, Hilo: hilo}, false)
		}()
	}
	if !ok {
		return 0, nil
	}
	return e.Numero, &e
}

// Esperar aguarda a las consultas en segundo plano (tests y apagado).
func (s *PRsGitHub) Esperar() { s.wg.Wait() }

// ---- Detalle ----

// Detalle devuelve el detalle del PR n del repo del objetivo. Sin gh o sin
// sesión, un detalle vacío con avisos (no un error).
func (s *PRsGitHub) Detalle(ctx context.Context, o ObjetivoPR, repo string, n int, fresco bool) (gh.Detalle, error) {
	c, r, err := s.resolverPR(ctx, o, repo, n)
	if err != nil {
		return gh.Detalle{}, err
	}
	return s.detalle(ctx, c, r, n, fresco)
}

// resolverPR valida que repo sea del objetivo y que n sea un PR de su rama.
// Si no se puede preguntar a GitHub, n se da por bueno (el detalle saldrá con avisos).
func (s *PRsGitHub) resolverPR(ctx context.Context, o ObjetivoPR, repo string, n int) (contextoPR, repoPR, error) {
	if n <= 0 {
		return contextoPR{}, repoPR{}, prInvalido("número de PR inválido")
	}
	c, err := s.contexto(ctx, o)
	if err != nil {
		return contextoPR{}, repoPR{}, err
	}
	r, ok := c.repo(repo)
	if !ok {
		return c, r, prNoExiste("%q no es un repo con rama de %s", repo, c.ref)
	}
	if s.avisoSinCliente() != nil {
		return c, r, nil
	}
	prs, _, consultado := s.listaRepo(ctx, c, r, false)
	if !consultado {
		return c, r, nil
	}
	if !slices.ContainsFunc(prs, func(p gh.Resumen) bool { return p.Numero == n }) {
		// Puede ser recién creado: una vez más, fresco.
		prs, _, _ = s.listaRepo(ctx, c, r, true)
		if !slices.ContainsFunc(prs, func(p gh.Resumen) bool { return p.Numero == n }) {
			return c, r, prNoExiste("el PR #%d no es de la rama %s", n, r.Rama)
		}
	}
	return c, r, nil
}

func claveDetalle(c contextoPR, r repoPR, n int) string {
	return fmt.Sprintf("%s\x00%s\x00%d", c.clave, r.Repo, n)
}

func (s *PRsGitHub) detalle(ctx context.Context, c contextoPR, r repoPR, n int, fresco bool) (gh.Detalle, error) {
	vacio := func(avisos ...string) gh.Detalle {
		d := gh.Detalle{Repo: r.Repo, Numero: n, Head: r.Rama, Fusionable: "desconocido", Bloqueo: "desconocido", Consultado: s.ahora().UTC()}
		d.Vacio()
		d.Avisos = append(d.Avisos, avisos...)
		return d
	}
	if a := s.avisoSinCliente(); a != nil {
		return vacio(a...), nil
	}
	k := claveDetalle(c, r, n)
	s.mu.Lock()
	s.iniciarLocked()
	e, ok := s.detalles[k]
	s.mu.Unlock()
	if ok && !fresco && s.ahora().Sub(e.ts) < s.ttlDetalle() {
		return e.d, nil
	}
	d, err := s.GH.VerPR(ctx, r.Dir, c.ws.Identidad.GhConfigDir, n)
	if err != nil {
		return vacio(avisoGH(r.Repo, err)), nil
	}
	d.Repo = r.Repo
	d.Consultado = s.ahora().UTC()
	d.Vacio()
	s.mu.Lock()
	s.detalles[k] = cacheDetalle{ts: s.ahora(), d: d}
	s.mu.Unlock()
	return d, nil
}

// LogCheck es GET …/checks/{job}/log.
type LogCheck struct {
	Lineas []string `json:"lineas"`
	URL    string   `json:"url"`
	Avisos []string `json:"avisos"`
}

// Log devuelve las últimas líneas del log de un job de los checks del PR.
func (s *PRsGitHub) Log(ctx context.Context, o ObjetivoPR, repo string, n int, job int64) (LogCheck, error) {
	out := LogCheck{Lineas: []string{}, Avisos: []string{}}
	if job <= 0 {
		return out, prInvalido("job inválido")
	}
	c, r, err := s.resolverPR(ctx, o, repo, n)
	if err != nil {
		return out, err
	}
	d, err := s.detalle(ctx, c, r, n, false)
	if err != nil {
		return out, err
	}
	if len(d.Avisos) > 0 && d.URL == "" {
		out.Avisos = d.Avisos
		return out, nil
	}
	i := slices.IndexFunc(d.Checks, func(x gh.Check) bool { return x.JobID == job })
	if i < 0 {
		// Un check nuevo (re-ejecutado) aún no visto: una vez más, fresco.
		if d, err = s.detalle(ctx, c, r, n, true); err == nil {
			i = slices.IndexFunc(d.Checks, func(x gh.Check) bool { return x.JobID == job })
		}
		if i < 0 {
			return out, prNoExiste("el job %d no es de los checks del PR #%d", job, n)
		}
	}
	out.URL = d.Checks[i].URL
	ls, err := s.GH.LogJob(ctx, r.Dir, c.ws.Identidad.GhConfigDir, d.Slug, job, LineasLogJob)
	if err != nil {
		out.Avisos = append(out.Avisos, avisoGH(r.Repo, err))
		return out, nil
	}
	out.Lineas = ls
	return out, nil
}

// ---- Borrador de un PR nuevo ----

// BorradorPR es GET …/prs/borrador: lo que se propone para crear el PR.
type BorradorPR struct {
	Repo   string   `json:"repo"`
	Head   string   `json:"head"`
	Titulo string   `json:"titulo"`
	Cuerpo string   `json:"cuerpo"`
	Base   string   `json:"base"`
	Avisos []string `json:"avisos"`
}

// Borrador arma título, cuerpo y base para crear el PR del repo (vacío = el
// último repo con rama del objetivo). No consulta GitHub.
func (s *PRsGitHub) Borrador(ctx context.Context, o ObjetivoPR, repo string) (BorradorPR, error) {
	c, err := s.contexto(ctx, o)
	if err != nil {
		return BorradorPR{}, err
	}
	b := BorradorPR{Titulo: c.titulo, Avisos: slices.Clone(c.avisos)}
	if b.Avisos == nil {
		b.Avisos = []string{}
	}
	var r repoPR
	switch {
	case repo != "":
		x, ok := c.repo(repo)
		if !ok {
			return BorradorPR{}, prNoExiste("%q no es un repo con rama de %s", repo, c.ref)
		}
		r = x
	case len(c.repos) > 0:
		r = c.repos[len(c.repos)-1]
	}
	b.Repo, b.Head, b.Base = r.Repo, r.Rama, r.Base
	if b.Base == "" && r.Dir != "" && s.Git != nil {
		if p, err := s.Git.RamaPorDefecto(ctx, r.Dir); err == nil {
			b.Base = strings.TrimPrefix(p, "origin/")
		}
	}
	b.Cuerpo = CuerpoPR(c.tj, c.ref)
	return b, nil
}

// CuerpoPR arma el cuerpo propuesto: el Qué de la spec, sus casillas, las
// decisiones de la bitácora y «Refs <ID>».
func CuerpoPR(tj *domain.Tarjeta, ref string) string {
	var b strings.Builder
	if tj != nil {
		if sp, ok := tj.SpecVigente(); ok {
			if q := strings.TrimSpace(sp.Que); q != "" {
				b.WriteString(q + "\n\n")
			}
			if len(sp.HechoCuando) > 0 {
				b.WriteString("## Hecho cuando\n\n")
				for _, cs := range sp.HechoCuando {
					marca := " "
					if cs.Marcada {
						marca = "x"
					}
					b.WriteString("- [" + marca + "] " + strings.TrimSpace(cs.Texto) + "\n")
				}
				b.WriteString("\n")
			}
		}
		if len(tj.Decisiones) > 0 || len(tj.DecisionesDEC) > 0 {
			b.WriteString("## Decisiones\n\n")
			for _, d := range tj.Decisiones {
				linea := "- " + strings.TrimSpace(d.Que)
				if pq := strings.TrimSpace(d.PorQue); pq != "" {
					linea += " — " + pq
				}
				b.WriteString(linea + "\n")
			}
			for _, d := range tj.DecisionesDEC {
				b.WriteString("- " + strings.TrimSpace(d) + "\n")
			}
			b.WriteString("\n")
		}
	}
	if ref != "" {
		b.WriteString("Refs " + ref + "\n")
	}
	out := b.String()
	if len([]rune(out)) > gh.MaxCuerpo {
		out = string([]rune(out)[:gh.MaxCuerpo-1]) + "…"
	}
	return out
}

// ---- Escritura ----

// PeticionCrearPR es el cuerpo de POST …/prs.
type PeticionCrearPR struct {
	Repo     string `json:"repo"`
	Titulo   string `json:"titulo"`
	Cuerpo   string `json:"cuerpo"`
	Base     string `json:"base"`
	Borrador bool   `json:"borrador"`
}

// Validar comprueba la forma de la petición (no lo que dice GitHub).
func (p PeticionCrearPR) Validar() error {
	switch {
	case strings.TrimSpace(p.Repo) == "":
		return prInvalido("falta repo")
	case strings.TrimSpace(p.Titulo) == "":
		return prInvalido("falta el título")
	case len([]rune(p.Titulo)) > gh.MaxTitulo:
		return prInvalido("el título es demasiado largo (máx. %d caracteres)", gh.MaxTitulo)
	case len([]rune(p.Cuerpo)) > gh.MaxCuerpo:
		return prInvalido("el cuerpo es demasiado largo (máx. %d caracteres)", gh.MaxCuerpo)
	case strings.ContainsRune(p.Titulo, '\n'):
		return prInvalido("el título va en una línea")
	}
	if p.Base != "" {
		if err := gh.ValidarRama(p.Base); err != nil {
			return prInvalido("base: %v", err)
		}
	}
	return nil
}

// AccionPR es una acción sobre un PR existente (la pide cada ruta POST).
type AccionPR struct {
	Tipo string // gh.OpFusionar, gh.OpListo…
	// fusionar
	Metodo       string
	BorrarRama   bool
	Auto         bool
	CancelarAuto bool
	// reejecutar
	SoloFallidos bool
	RunID        int64
	// revision / comentar / responder
	Evento string
	Cuerpo string
	// responder / resolver
	Hilo     string
	Resuelto bool
}

// Validar comprueba la forma de la acción.
func (a AccionPR) Validar() error {
	largo := func(nombre string, obligatorio bool) error {
		if obligatorio && strings.TrimSpace(a.Cuerpo) == "" {
			return prInvalido("falta %s", nombre)
		}
		if len([]rune(a.Cuerpo)) > gh.MaxCuerpo {
			return prInvalido("%s es demasiado largo (máx. %d caracteres)", nombre, gh.MaxCuerpo)
		}
		return nil
	}
	switch a.Tipo {
	case gh.OpFusionar:
		if a.CancelarAuto && a.Auto {
			return prInvalido("auto y cancelar_auto no van juntos")
		}
		if !a.CancelarAuto && a.Metodo != "" && a.Metodo != "squash" && a.Metodo != "merge" && a.Metodo != "rebase" {
			return prInvalido("método %q: squash, merge o rebase", a.Metodo)
		}
	case gh.OpListo, gh.OpBorrador, gh.OpActualizarRama, gh.OpCerrar, gh.OpReabrir:
	case gh.OpReejecutar:
		if a.RunID < 0 {
			return prInvalido("run_id inválido")
		}
	case gh.OpRevision:
		switch a.Evento {
		case "aprobar":
			return largo("el cuerpo", false)
		case "cambios", "comentario":
			return largo("el cuerpo", true)
		}
		return prInvalido("evento %q: aprobar, cambios o comentario", a.Evento)
	case gh.OpComentar:
		return largo("el comentario", true)
	case gh.OpResponder:
		if err := gh.ValidarNodo(a.Hilo); err != nil {
			return prInvalido("%v", err)
		}
		return largo("la respuesta", true)
	case gh.OpResolver:
		if err := gh.ValidarNodo(a.Hilo); err != nil {
			return prInvalido("%v", err)
		}
	default:
		return prInvalido("acción desconocida: %q", a.Tipo)
	}
	return nil
}

// EdicionPR es el cuerpo de PATCH …/prs/{repo}/{n}.
type EdicionPR struct {
	Titulo         *string  `json:"titulo,omitempty"`
	Cuerpo         *string  `json:"cuerpo,omitempty"`
	LabelsPoner    []string `json:"labels_poner,omitempty"`
	LabelsQuitar   []string `json:"labels_quitar,omitempty"`
	RevisoresPoner []string `json:"revisores_poner,omitempty"`
	AsignadosPoner []string `json:"asignados_poner,omitempty"`
}

// Validar comprueba la forma de la edición.
func (e EdicionPR) Validar() error {
	if e.Titulo == nil && e.Cuerpo == nil && len(e.LabelsPoner)+len(e.LabelsQuitar)+len(e.RevisoresPoner)+len(e.AsignadosPoner) == 0 {
		return prInvalido("no hay nada que editar")
	}
	if e.Titulo != nil {
		switch t := *e.Titulo; {
		case strings.TrimSpace(t) == "":
			return prInvalido("el título no puede quedar vacío")
		case len([]rune(t)) > gh.MaxTitulo:
			return prInvalido("el título es demasiado largo (máx. %d caracteres)", gh.MaxTitulo)
		case strings.ContainsRune(t, '\n'):
			return prInvalido("el título va en una línea")
		}
	}
	if e.Cuerpo != nil && len([]rune(*e.Cuerpo)) > gh.MaxCuerpo {
		return prInvalido("el cuerpo es demasiado largo (máx. %d caracteres)", gh.MaxCuerpo)
	}
	for _, l := range [][]string{e.LabelsPoner, e.LabelsQuitar, e.RevisoresPoner, e.AsignadosPoner} {
		if len(l) > gh.MaxLista {
			return prInvalido("como mucho %d valores por lista", gh.MaxLista)
		}
	}
	for _, l := range append(slices.Clone(e.LabelsPoner), e.LabelsQuitar...) {
		if err := gh.ValidarLabel(l); err != nil {
			return prInvalido("%v", err)
		}
	}
	for _, r := range e.RevisoresPoner {
		if err := gh.ValidarLogin(r, true); err != nil {
			return prInvalido("%v", err)
		}
	}
	for _, a := range e.AsignadosPoner {
		if err := gh.ValidarLogin(a, false); err != nil {
			return prInvalido("%v", err)
		}
	}
	return nil
}

// ResultadoPR es lo que devuelve una escritura: el detalle al día o, si no se
// pudo releer, ok y avisos.
type ResultadoPR struct {
	OK      bool        `json:"ok"`
	Avisos  []string    `json:"avisos"`
	Detalle *gh.Detalle `json:"-"`
}

// rechazo traduce un fallo de gh al hacer algo.
func rechazo(repo string, err error) error {
	if errors.Is(err, gh.ErrOperacion) {
		return fmt.Errorf("%w: %v", ErrPRInvalido, err)
	}
	var es *gh.ErrSalida
	if errors.As(err, &es) {
		return fmt.Errorf("%w: %s", ErrPRRechazo, strings.TrimSpace(es.Stderr))
	}
	return fmt.Errorf("%w: %s", ErrPRRechazo, avisoGH(repo, err))
}

func (s *PRsGitHub) exigirGH() error {
	if a := s.avisoSinCliente(); a != nil {
		return fmt.Errorf("%w: %s", ErrPRRechazo, a[0])
	}
	return nil
}

// Crear abre el PR de la rama del repo del objetivo. La rama tiene que estar
// empujada a origin (si no, ErrPRConflicto «empuja primero»).
func (s *PRsGitHub) Crear(ctx context.Context, o ObjetivoPR, p PeticionCrearPR) (ResultadoPR, error) {
	if err := p.Validar(); err != nil {
		return ResultadoPR{}, err
	}
	c, err := s.contexto(ctx, o)
	if err != nil {
		return ResultadoPR{}, err
	}
	r, ok := c.repo(p.Repo)
	if !ok {
		return ResultadoPR{}, prNoExiste("%q no es un repo con rama de %s", p.Repo, c.ref)
	}
	if err := s.exigirGH(); err != nil {
		return ResultadoPR{}, err
	}
	base := strings.TrimPrefix(strings.TrimSpace(p.Base), "origin/")
	if base == "" {
		base = r.Base
	}
	if base == "" && s.Git != nil {
		if pd, err := s.Git.RamaPorDefecto(ctx, r.Dir); err == nil {
			base = strings.TrimPrefix(pd, "origin/")
		}
	}
	if base == "" {
		return ResultadoPR{}, prInvalido("falta la base: no se conoce la rama principal del repo")
	}
	if base == r.Rama {
		return ResultadoPR{}, prInvalido("la base (%s) es la misma rama del trabajo", base)
	}
	if s.Git != nil && !s.Git.RefExiste(ctx, r.Dir, "refs/remotes/origin/"+r.Rama) {
		return ResultadoPR{}, prConflicto("la rama %s no está en origin: empuja primero", r.Rama)
	}
	prs, avisos, consultado := s.listaRepo(ctx, c, r, true)
	if !consultado {
		return ResultadoPR{}, fmt.Errorf("%w: %s", ErrPRRechazo, strings.Join(avisos, "; "))
	}
	for _, x := range prs {
		if x.Base == base && (x.Estado == gh.EstadoAbierto || x.Estado == gh.EstadoBorrador) {
			return ResultadoPR{}, prConflicto("ya hay un PR abierto de %s a %s: #%d", r.Rama, base, x.Numero)
		}
	}
	out, err := s.GH.Operar(ctx, r.Dir, c.ws.Identidad.GhConfigDir, gh.Operacion{
		Tipo: gh.OpCrear, Head: r.Rama, Base: base, Titulo: strings.TrimSpace(p.Titulo), Cuerpo: p.Cuerpo, Borrador: p.Borrador,
	})
	if err != nil {
		return ResultadoPR{}, rechazo(r.Repo, err)
	}
	n := gh.NumeroDeURL(out)
	return s.despues(ctx, c, r, n, gh.OpCrear), nil
}

// Accion hace algo sobre el PR n del repo del objetivo.
func (s *PRsGitHub) Accion(ctx context.Context, o ObjetivoPR, repo string, n int, a AccionPR) (ResultadoPR, error) {
	if err := a.Validar(); err != nil {
		return ResultadoPR{}, err
	}
	if err := s.exigirGH(); err != nil {
		return ResultadoPR{}, err
	}
	c, r, err := s.resolverPR(ctx, o, repo, n)
	if err != nil {
		return ResultadoPR{}, err
	}
	d, err := s.detalle(ctx, c, r, n, true)
	if err != nil {
		return ResultadoPR{}, err
	}
	if d.Slug == "" {
		return ResultadoPR{}, fmt.Errorf("%w: no se pudo leer el PR: %s", ErrPRRechazo, strings.Join(d.Avisos, "; "))
	}
	ops, err := operacionesDe(d, a)
	if err != nil {
		return ResultadoPR{}, err
	}
	var avisos []string
	for i, op := range ops {
		if _, err := s.GH.Operar(ctx, r.Dir, c.ws.Identidad.GhConfigDir, op); err != nil {
			if i == 0 {
				return ResultadoPR{}, rechazo(r.Repo, err)
			}
			avisos = append(avisos, fmt.Sprintf("run %d: %v", op.RunID, rechazo(r.Repo, err)))
		}
	}
	res := s.despues(ctx, c, r, n, a.Tipo)
	res.Avisos = append(res.Avisos, avisos...)
	if res.Detalle != nil {
		res.Detalle.Avisos = append(res.Detalle.Avisos, avisos...)
	}
	return res, nil
}

// operacionesDe comprueba que la acción tiene sentido en el estado del PR y la
// traduce a operaciones de gh.
func operacionesDe(d gh.Detalle, a AccionPR) ([]gh.Operacion, error) {
	base := gh.Operacion{Tipo: a.Tipo, Slug: d.Slug, Numero: d.Numero}
	abierto := d.Estado == gh.EstadoAbierto || d.Estado == gh.EstadoBorrador
	switch a.Tipo {
	case gh.OpFusionar:
		if a.CancelarAuto {
			if d.AutoMerge == nil {
				return nil, prConflicto("el PR #%d no tiene la fusión automática activada", d.Numero)
			}
			base.CancelarAuto = true
			return []gh.Operacion{base}, nil
		}
		if !abierto {
			return nil, prConflicto("el PR #%d está %s", d.Numero, d.Estado)
		}
		if d.Estado == gh.EstadoBorrador && !a.Auto {
			return nil, prConflicto("el PR #%d es borrador: márcalo listo antes de fusionar", d.Numero)
		}
		metodo := a.Metodo
		if metodo == "" {
			if len(d.Metodos) == 0 {
				return nil, prInvalido("falta el método (squash, merge o rebase)")
			}
			metodo = d.Metodos[0]
		}
		if len(d.Metodos) > 0 && !slices.Contains(d.Metodos, metodo) {
			return nil, prInvalido("el repo no permite fusionar con %s (permite: %s)", metodo, strings.Join(d.Metodos, ", "))
		}
		base.Metodo, base.BorrarRama, base.Auto = metodo, a.BorrarRama, a.Auto
	case gh.OpListo:
		if d.Estado != gh.EstadoBorrador {
			return nil, prConflicto("el PR #%d no es borrador", d.Numero)
		}
	case gh.OpBorrador:
		if d.Estado != gh.EstadoAbierto {
			return nil, prConflicto("solo un PR abierto pasa a borrador (está %s)", d.Estado)
		}
	case gh.OpActualizarRama, gh.OpCerrar:
		if !abierto {
			return nil, prConflicto("el PR #%d está %s", d.Numero, d.Estado)
		}
	case gh.OpReabrir:
		if d.Estado != gh.EstadoCerrado {
			return nil, prConflicto("solo se reabre un PR cerrado sin fusionar (está %s)", d.Estado)
		}
	case gh.OpReejecutar:
		runs := runsDe(d.Checks, a.SoloFallidos)
		if a.RunID > 0 {
			if !slices.ContainsFunc(d.Checks, func(c gh.Check) bool { return c.RunID == a.RunID }) {
				return nil, prNoExiste("el run %d no es de los checks del PR #%d", a.RunID, d.Numero)
			}
			runs = []int64{a.RunID}
		}
		if len(runs) == 0 {
			if a.SoloFallidos {
				return nil, prConflicto("no hay checks fallidos que reejecutar")
			}
			return nil, prConflicto("no hay checks de Actions terminados que reejecutar")
		}
		if len(runs) > maxRunsReejecutar {
			runs = runs[:maxRunsReejecutar]
		}
		ops := make([]gh.Operacion, 0, len(runs))
		for _, id := range runs {
			op := base
			op.RunID, op.SoloFallidos = id, a.SoloFallidos
			ops = append(ops, op)
		}
		return ops, nil
	case gh.OpRevision:
		if !abierto {
			return nil, prConflicto("el PR #%d está %s", d.Numero, d.Estado)
		}
		if a.Evento != "comentario" && d.Autor.Login != "" && !d.Puede.Revisar && d.Puede.Editar {
			return nil, prConflicto("no puedes aprobar ni pedir cambios en tu propio PR")
		}
		base.Evento, base.Cuerpo = a.Evento, a.Cuerpo
	case gh.OpComentar:
		base.Cuerpo = a.Cuerpo
	case gh.OpResponder, gh.OpResolver:
		if !slices.ContainsFunc(d.HilosRevision, func(h gh.HiloRevision) bool { return h.ID == a.Hilo }) {
			return nil, prNoExiste("el hilo de revisión %s no es del PR #%d", a.Hilo, d.Numero)
		}
		base.Hilo, base.Cuerpo, base.Resuelto = a.Hilo, a.Cuerpo, a.Resuelto
	}
	return []gh.Operacion{base}, nil
}

// runsDe son los runs de Actions (sin repetir) de los checks terminados; con
// soloFallidos, de los que fallaron o se cancelaron.
func runsDe(cs []gh.Check, soloFallidos bool) []int64 {
	var out []int64
	for _, c := range cs {
		if c.RunID <= 0 || c.Estado != "terminado" || slices.Contains(out, c.RunID) {
			continue
		}
		if soloFallidos && c.Conclusion != "falla" && c.Conclusion != "cancelado" {
			continue
		}
		out = append(out, c.RunID)
	}
	return out
}

// Editar cambia título, cuerpo, etiquetas, revisores o asignados del PR.
func (s *PRsGitHub) Editar(ctx context.Context, o ObjetivoPR, repo string, n int, e EdicionPR) (ResultadoPR, error) {
	if err := e.Validar(); err != nil {
		return ResultadoPR{}, err
	}
	if err := s.exigirGH(); err != nil {
		return ResultadoPR{}, err
	}
	c, r, err := s.resolverPR(ctx, o, repo, n)
	if err != nil {
		return ResultadoPR{}, err
	}
	d, err := s.detalle(ctx, c, r, n, false)
	if err != nil {
		return ResultadoPR{}, err
	}
	if d.Slug == "" {
		return ResultadoPR{}, fmt.Errorf("%w: no se pudo leer el PR: %s", ErrPRRechazo, strings.Join(d.Avisos, "; "))
	}
	op := gh.Operacion{Tipo: gh.OpEditar, Slug: d.Slug, Numero: n, TituloNuevo: e.Titulo, CuerpoNuevo: e.Cuerpo,
		LabelsPoner: e.LabelsPoner, LabelsQuitar: e.LabelsQuitar, RevisoresPoner: e.RevisoresPoner, AsignadosPoner: e.AsignadosPoner}
	if _, err := s.GH.Operar(ctx, r.Dir, c.ws.Identidad.GhConfigDir, op); err != nil {
		return ResultadoPR{}, rechazo(r.Repo, err)
	}
	return s.despues(ctx, c, r, n, gh.OpEditar), nil
}

// despues olvida la caché del objetivo, relee el PR y la lista, y, si la acción
// cambia el estado del PR, refresca la detección de la tarjeta.
func (s *PRsGitHub) despues(ctx context.Context, c contextoPR, r repoPR, n int, tipo string) ResultadoPR {
	s.mu.Lock()
	s.iniciarLocked()
	for k := range s.listas {
		if strings.HasPrefix(k, c.clave+"\x00") {
			delete(s.listas, k)
		}
	}
	for k := range s.detalles {
		if strings.HasPrefix(k, c.clave+"\x00") {
			delete(s.detalles, k)
		}
	}
	s.mu.Unlock()
	res := ResultadoPR{OK: true, Avisos: []string{}}
	_, avisos := s.listar(ctx, c, true)
	res.Avisos = append(res.Avisos, avisos...)
	if n > 0 {
		if d, err := s.detalle(ctx, c, r, n, true); err == nil && d.URL != "" {
			res.Detalle = &d
		}
	} else {
		res.Avisos = append(res.Avisos, "GitHub no devolvió el número del PR nuevo")
	}
	switch tipo {
	case gh.OpCrear, gh.OpFusionar, gh.OpCerrar, gh.OpReabrir:
		if s.Detector != nil && c.tj != nil {
			tab, id := c.tablero, c.tj.ID
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), plazoPRs)
				defer cancel()
				_, _ = s.Detector.Refrescar(ctx, tab, id)
			}()
		}
	}
	return res
}

// ---- Refresco en segundo plano ----

// Correr refresca, cada Intervalo, los PRs de las tarjetas en revisión o en
// curso y de los hilos abiertos vistos, como mucho MaxPorCiclo por vuelta.
// Termina con ctx. Si gh falta o no tiene sesión, lo dice una vez y espera.
func (s *PRsGitHub) Correr(ctx context.Context) {
	cada := s.Intervalo
	if cada < 0 || s.GH == nil {
		return
	}
	if cada == 0 {
		cada = IntervaloRefresco
	}
	espera := time.NewTimer(30 * time.Second)
	defer espera.Stop()
	select {
	case <-ctx.Done():
		return
	case <-espera.C:
	}
	t := time.NewTicker(cada)
	defer t.Stop()
	for {
		s.Ciclo(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Ciclo es una vuelta del refresco. Devuelve cuántos objetivos consultó.
func (s *PRsGitHub) Ciclo(ctx context.Context) int {
	if s.GH == nil {
		return 0
	}
	if !s.GH.Disponible() {
		s.marcarSinGH(avisoGH("", fmt.Errorf("%w: no está instalado", gh.ErrNoDisponible)))
		return 0
	}
	objs := s.objetivosActivos()
	max := s.MaxPorCiclo
	if max <= 0 {
		max = MaxPRsPorCiclo
	}
	if len(objs) == 0 {
		return 0
	}
	s.mu.Lock()
	inicio := s.cursor % len(objs)
	s.mu.Unlock()
	hechos := 0
	for i := 0; i < len(objs) && hechos < max; i++ {
		if ctx.Err() != nil {
			break
		}
		o := objs[(inicio+i)%len(objs)]
		c, err := s.contexto(ctx, o)
		if err != nil || len(c.repos) == 0 {
			continue
		}
		hechos++
		_, avisos := s.listar(ctx, c, true)
		if gh := s.avisoSinSesion(c, avisos); gh != "" {
			s.marcarSinGH(gh)
			break
		}
		s.mu.Lock()
		s.sinGH = false
		s.mu.Unlock()
	}
	s.mu.Lock()
	s.cursor = inicio + hechos
	s.mu.Unlock()
	return hechos
}

// avisoSinSesion devuelve el aviso si la lista falló por falta de gh o de sesión.
func (s *PRsGitHub) avisoSinSesion(c contextoPR, avisos []string) string {
	for _, a := range avisos {
		if strings.Contains(a, "gh auth login") || strings.Contains(a, "cli.github.com") {
			return a
		}
	}
	return ""
}

func (s *PRsGitHub) marcarSinGH(aviso string) {
	s.mu.Lock()
	ya := s.sinGH
	s.sinGH = true
	s.mu.Unlock()
	if !ya {
		log := s.Logger
		if log == nil {
			log = slog.Default()
		}
		log.Warn("pestaña PR: no se refrescan los PRs", "motivo", aviso)
	}
}

// objetivosActivos: tarjetas con rama en una columna de revisión o en una sin
// rol posterior a la inicial (en curso), y hilos abiertos vistos en el último día.
func (s *PRsGitHub) objetivosActivos() []ObjetivoPR {
	var out []ObjetivoPR
	if s.Trabajo == nil {
		return nil
	}
	for _, ws := range s.Trabajo.Workspaces() {
		if ws.Tablero.ID == "" || s.Trabajo.Svc == nil {
			continue
		}
		def, err := s.Trabajo.Svc.Tablero(ws.Tablero.ID)
		if err != nil {
			continue
		}
		ts, err := s.Trabajo.Svc.Tarjetas(ws.Tablero.ID)
		if err != nil {
			continue
		}
		for _, t := range ts {
			if columnaActiva(def, t.Estado) && tieneRama(t) {
				out = append(out, ObjetivoPR{Tablero: ws.Tablero.ID, Tarjeta: t.ID})
			}
		}
	}
	s.mu.Lock()
	s.iniciarLocked()
	var hilos []hiloVisto
	for k, h := range s.hilos {
		if s.ahora().Sub(h.visto) > 24*time.Hour {
			delete(s.hilos, k)
			continue
		}
		if h.activo {
			hilos = append(hilos, h)
		}
	}
	s.mu.Unlock()
	slices.SortFunc(hilos, func(a, b hiloVisto) int { return strings.Compare(a.ws+a.hilo, b.ws+b.hilo) })
	for _, h := range hilos {
		out = append(out, ObjetivoPR{Workspace: h.ws, Hilo: h.hilo})
	}
	return out
}

// columnaActiva: la de revisión o en curso, o una sin rol que no sea la inicial (por hacer…).
func columnaActiva(def domain.Tablero, col string) bool {
	c, ok := def.Columna(col)
	if !ok {
		return false
	}
	switch c.Rol.Normalizar() {
	case domain.RolRevision, domain.RolEnCurso:
		return true
	case domain.RolNinguno:
		return def.Indice(col) > def.Indice(def.ColumnaInicial())
	}
	return false
}
