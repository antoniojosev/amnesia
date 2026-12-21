package gh

// Lectura completa de los pull requests de una rama, para la pestaña PR:
//
//	gh pr list --head <rama> --state all --json <camposLista>
//	gh pr view <n> --json <camposVista>
//	gh api graphql (hilos de revisión, issues que cierra, checks por commit, permisos)
//	gh run view --job <id> --log
//
// Todo pasa por la sesión de gh de quien corre el daemon: aquí no hay tokens.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Estados de un PR en la pestaña.
const (
	EstadoAbierto   = "abierto"
	EstadoBorrador  = "borrador"
	EstadoFusionado = "fusionado"
	EstadoCerrado   = "cerrado"
)

// Resumen de checks: ok | falla | corriendo | ninguno.
const (
	ChecksOK        = "ok"
	ChecksFalla     = "falla"
	ChecksCorriendo = "corriendo"
	ChecksNinguno   = "ninguno"
)

// ResumenChecks cuenta los checks del último commit.
type ResumenChecks struct {
	Estado    string `json:"estado"`
	OK        int    `json:"ok"`
	Falla     int    `json:"falla"`
	Corriendo int    `json:"corriendo"`
	Total     int    `json:"total"`
}

// Resumen es un PR en la lista de la pestaña (GET …/prs).
type Resumen struct {
	// Repo es el nombre corto del repo en el workspace; lo pone quien llama.
	Repo        string        `json:"repo"`
	Numero      int           `json:"numero"`
	URL         string        `json:"url"`
	Titulo      string        `json:"titulo"`
	Estado      string        `json:"estado"`
	Head        string        `json:"head"`
	Base        string        `json:"base"`
	Actualizado time.Time     `json:"actualizado"`
	Checks      ResumenChecks `json:"checks"`
	Decision    string        `json:"decision"`
}

// Usuario es un login de GitHub.
type Usuario struct {
	Login string `json:"login"`
}

// Archivo cambiado por el PR.
type Archivo struct {
	Ruta      string `json:"ruta"`
	Adiciones int    `json:"adiciones"`
	Borrados  int    `json:"borrados"`
}

// Commit del PR; Checks es el estado de sus checks ("" = sin datos).
type Commit struct {
	Oid    string    `json:"oid"`
	Titulo string    `json:"titulo"`
	Autor  string    `json:"autor"`
	Fecha  time.Time `json:"fecha"`
	Checks string    `json:"checks"`
}

// Check es un check run (Actions u otra app) o un status de commit.
type Check struct {
	ID         string     `json:"id"`
	Nombre     string     `json:"nombre"`
	Flujo      string     `json:"flujo"`
	Estado     string     `json:"estado"`     // en-cola | corriendo | terminado
	Conclusion string     `json:"conclusion"` // ok | falla | cancelado | omitido | neutral | ""
	Inicio     *time.Time `json:"inicio,omitempty"`
	Fin        *time.Time `json:"fin,omitempty"`
	URL        string     `json:"url"`
	RunID      int64      `json:"run_id"`
	JobID      int64      `json:"job_id"`
}

// Revision es una revisión enviada.
type Revision struct {
	Autor  string    `json:"autor"`
	Estado string    `json:"estado"` // aprobado | cambios | comentario | descartada
	Fecha  time.Time `json:"fecha"`
	Cuerpo string    `json:"cuerpo"`
}

// Revisor pedido: una persona (login) o un equipo.
type Revisor struct {
	Login  string `json:"login,omitempty"`
	Equipo string `json:"equipo,omitempty"`
}

// Comentario de la conversación o de un hilo de revisión.
type Comentario struct {
	ID     string    `json:"id"`
	Autor  string    `json:"autor"`
	Fecha  time.Time `json:"fecha"`
	Cuerpo string    `json:"cuerpo"`
}

// HiloRevision es un hilo de comentarios sobre una línea del diff.
type HiloRevision struct {
	ID             string       `json:"id"`
	Ruta           string       `json:"ruta"`
	Linea          int          `json:"linea"`
	Resuelto       bool         `json:"resuelto"`
	Desactualizado bool         `json:"desactualizado"`
	Comentarios    []Comentario `json:"comentarios"`
}

// Label del PR.
type Label struct {
	Nombre string `json:"nombre"`
	Color  string `json:"color"`
}

// Issue que el PR cierra al fusionarse.
type Issue struct {
	Numero int    `json:"numero"`
	Titulo string `json:"titulo"`
	URL    string `json:"url"`
}

// AutoMerge activado en el PR.
type AutoMerge struct {
	Metodo string `json:"metodo"` // squash | merge | rebase
}

// Permisos del usuario de gh sobre el PR.
type Permisos struct {
	Fusionar bool `json:"fusionar"`
	Revisar  bool `json:"revisar"`
	Editar   bool `json:"editar"`
}

// Detalle es GET …/prs/{repo}/{n}.
type Detalle struct {
	Repo             string         `json:"repo"`
	Numero           int            `json:"numero"`
	URL              string         `json:"url"`
	Titulo           string         `json:"titulo"`
	Cuerpo           string         `json:"cuerpo"`
	Estado           string         `json:"estado"`
	Autor            Usuario        `json:"autor"`
	Head             string         `json:"head"`
	Base             string         `json:"base"`
	Creado           time.Time      `json:"creado"`
	Actualizado      time.Time      `json:"actualizado"`
	Fusionado        *time.Time     `json:"fusionado,omitempty"`
	Cerrado          *time.Time     `json:"cerrado,omitempty"`
	Fusionable       string         `json:"fusionable"` // si | conflictos | desconocido
	Bloqueo          string         `json:"bloqueo"`    // limpio | bloqueado | detras | conflictos | inestable | borrador | desconocido
	Decision         string         `json:"decision"`
	Adiciones        int            `json:"adiciones"`
	Borrados         int            `json:"borrados"`
	NArchivos        int            `json:"n_archivos"`
	Archivos         []Archivo      `json:"archivos"`
	Commits          []Commit       `json:"commits"`
	Checks           []Check        `json:"checks"`
	ResumenChecks    ResumenChecks  `json:"resumen_checks"`
	Revisiones       []Revision     `json:"revisiones"`
	RevisoresPedidos []Revisor      `json:"revisores_pedidos"`
	Comentarios      []Comentario   `json:"comentarios"`
	HilosRevision    []HiloRevision `json:"hilos_revision"`
	Labels           []Label        `json:"labels"`
	Asignados        []string       `json:"asignados"`
	Milestone        string         `json:"milestone"`
	Cierra           []Issue        `json:"cierra"`
	AutoMerge        *AutoMerge     `json:"auto_merge"`
	Puede            Permisos       `json:"puede"`
	Metodos          []string       `json:"metodos"`
	Consultado       time.Time      `json:"consultado"`
	Avisos           []string       `json:"avisos"`
	// Slug es «dueño/repo» en GitHub (de la URL): lo usan las acciones (-R).
	Slug string `json:"-"`
}

// Vacio deja las listas como [] (la interfaz no distingue null).
func (d *Detalle) Vacio() {
	if d.Archivos == nil {
		d.Archivos = []Archivo{}
	}
	if d.Commits == nil {
		d.Commits = []Commit{}
	}
	if d.Checks == nil {
		d.Checks = []Check{}
	}
	if d.Revisiones == nil {
		d.Revisiones = []Revision{}
	}
	if d.RevisoresPedidos == nil {
		d.RevisoresPedidos = []Revisor{}
	}
	if d.Comentarios == nil {
		d.Comentarios = []Comentario{}
	}
	if d.HilosRevision == nil {
		d.HilosRevision = []HiloRevision{}
	}
	if d.Labels == nil {
		d.Labels = []Label{}
	}
	if d.Asignados == nil {
		d.Asignados = []string{}
	}
	if d.Cierra == nil {
		d.Cierra = []Issue{}
	}
	if d.Metodos == nil {
		d.Metodos = []string{}
	}
	if d.Avisos == nil {
		d.Avisos = []string{}
	}
}

// ---- Campos que se piden ----

const camposLista = "number,url,title,state,isDraft,headRefName,baseRefName,updatedAt,mergedAt,statusCheckRollup,reviewDecision"

const camposVista = "number,url,title,body,state,isDraft,author,headRefName,baseRefName,createdAt,updatedAt,mergedAt,closedAt," +
	"mergeable,mergeStateStatus,reviewDecision,additions,deletions,changedFiles,files,commits,statusCheckRollup," +
	"reviews,reviewRequests,comments,labels,assignees,milestone,autoMergeRequest"

// consultaGraphQL trae lo que `gh pr view --json` no da (o no da en todas las
// versiones de gh): hilos de revisión, issues que cierra, el estado de los
// checks de cada commit, permisos y métodos de fusión del repo.
const consultaGraphQL = `query($owner:String!,$name:String!,$n:Int!){
  viewer{login}
  repository(owner:$owner,name:$name){
    viewerPermission squashMergeAllowed mergeCommitAllowed rebaseMergeAllowed
    pullRequest(number:$n){
      viewerCanUpdate
      closingIssuesReferences(first:20){nodes{number title url}}
      commits(last:100){nodes{commit{oid statusCheckRollup{state}}}}
      reviewThreads(first:100){nodes{id path line originalLine isResolved isOutdated
        comments(first:50){nodes{id author{login} createdAt body}}}}
    }
  }
}`

// ---- Lectura ----

// ListarPRs devuelve los PRs (cualquier estado) cuya rama de origen es rama,
// con checks y decisión de revisión.
func (c Cliente) ListarPRs(ctx context.Context, dir, rama, ghConfigDir string) ([]Resumen, error) {
	if err := ValidarRama(rama); err != nil {
		return nil, err
	}
	out, err := c.correr(ctx, dir, ghConfigDir, "pr", "list", "--head", rama, "--state", "all",
		"--json", camposLista, "--limit", limitePRs)
	if err != nil {
		return nil, err
	}
	return ParsearLista(out)
}

// VerPR devuelve el detalle del PR n del repo de dir. Si la consulta GraphQL
// falla, el detalle sale igual con lo de `gh pr view` y un aviso.
func (c Cliente) VerPR(ctx context.Context, dir, ghConfigDir string, n int) (Detalle, error) {
	if n <= 0 {
		return Detalle{}, fmt.Errorf("número de PR inválido: %d", n)
	}
	out, err := c.correr(ctx, dir, ghConfigDir, "pr", "view", strconv.Itoa(n), "--json", camposVista)
	if err != nil {
		return Detalle{}, err
	}
	d, err := ParsearVista(out)
	if err != nil {
		return Detalle{}, err
	}
	dueno, nombre, ok := SlugDeURL(d.URL)
	if !ok {
		d.Avisos = append(d.Avisos, "no se reconoce el repo de GitHub en la URL del PR: faltan hilos de revisión y permisos")
		return d, nil
	}
	d.Slug = dueno + "/" + nombre
	g, err := c.correr(ctx, dir, ghConfigDir, "api", "graphql",
		"-f", "query="+consultaGraphQL, "-f", "owner="+dueno, "-f", "name="+nombre, "-F", "n="+strconv.Itoa(n))
	if err == nil {
		err = CompletarGraphQL(&d, g)
	}
	if err != nil {
		d.Avisos = append(d.Avisos, "sin hilos de revisión ni permisos: "+err.Error())
	}
	return d, nil
}

// LogJob devuelve las últimas `lineas` líneas del log de un job de Actions.
func (c Cliente) LogJob(ctx context.Context, dir, ghConfigDir, slug string, job int64, lineas int) ([]string, error) {
	if job <= 0 {
		return nil, fmt.Errorf("job inválido: %d", job)
	}
	args := []string{"run", "view", "--job", strconv.FormatInt(job, 10), "--log"}
	if slug != "" {
		if !reSlug.MatchString(slug) {
			return nil, fmt.Errorf("repo inválido: %q", slug)
		}
		args = append(args, "-R", slug)
	}
	out, err := c.correr(ctx, dir, ghConfigDir, args...)
	if err != nil {
		return nil, err
	}
	return UltimasLineas(out, lineas, maxLargoLinea), nil
}

// maxLargoLinea recorta cada línea de log (en bytes, sin partir runas).
const maxLargoLinea = 2000

// UltimasLineas devuelve las últimas n líneas de b, cada una recortada a max bytes.
func UltimasLineas(b []byte, n, max int) []string {
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	s = strings.TrimRight(s, "\n")
	if s == "" || n <= 0 {
		return []string{}
	}
	ls := strings.Split(s, "\n")
	if len(ls) > n {
		ls = ls[len(ls)-n:]
	}
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = recortarTexto(l, max)
	}
	return out
}

func recortarTexto(s string, max int) string {
	if len(s) <= max {
		return s
	}
	corte := max
	for corte > 0 && !utf8Inicio(s[corte]) {
		corte--
	}
	return s[:corte] + "…"
}

func utf8Inicio(b byte) bool { return b&0xC0 != 0x80 }

// ---- Parseo ----

type autorCrudo struct {
	Login string `json:"login"`
	Name  string `json:"name"`
}

type rollupCrudo struct {
	Typename     string    `json:"__typename"`
	Name         string    `json:"name"`
	Context      string    `json:"context"`
	WorkflowName string    `json:"workflowName"`
	Status       string    `json:"status"`
	Conclusion   string    `json:"conclusion"`
	State        string    `json:"state"`
	StartedAt    time.Time `json:"startedAt"`
	CompletedAt  time.Time `json:"completedAt"`
	DetailsURL   string    `json:"detailsUrl"`
	TargetURL    string    `json:"targetUrl"`
}

// ParsearLista lee la salida de `gh pr list --json camposLista`.
func ParsearLista(b []byte) ([]Resumen, error) {
	var crudos []struct {
		Number            int           `json:"number"`
		URL               string        `json:"url"`
		Title             string        `json:"title"`
		State             string        `json:"state"`
		IsDraft           bool          `json:"isDraft"`
		HeadRefName       string        `json:"headRefName"`
		BaseRefName       string        `json:"baseRefName"`
		UpdatedAt         time.Time     `json:"updatedAt"`
		MergedAt          time.Time     `json:"mergedAt"`
		StatusCheckRollup []rollupCrudo `json:"statusCheckRollup"`
		ReviewDecision    string        `json:"reviewDecision"`
	}
	if err := json.Unmarshal(b, &crudos); err != nil {
		return nil, fmt.Errorf("salida de gh inesperada: %w", err)
	}
	out := make([]Resumen, 0, len(crudos))
	for _, c := range crudos {
		if c.Number <= 0 {
			continue
		}
		out = append(out, Resumen{
			Numero: c.Number, URL: c.URL, Titulo: c.Title, Estado: estadoPR(c.State, c.IsDraft, !c.MergedAt.IsZero()),
			Head: c.HeadRefName, Base: c.BaseRefName, Actualizado: c.UpdatedAt.UTC(),
			Checks: Resumir(checksDe(c.StatusCheckRollup)), Decision: decisionPR(c.ReviewDecision),
		})
	}
	return out, nil
}

// ParsearVista lee la salida de `gh pr view --json camposVista`.
func ParsearVista(b []byte) (Detalle, error) {
	var c struct {
		Number           int        `json:"number"`
		URL              string     `json:"url"`
		Title            string     `json:"title"`
		Body             string     `json:"body"`
		State            string     `json:"state"`
		IsDraft          bool       `json:"isDraft"`
		Author           autorCrudo `json:"author"`
		HeadRefName      string     `json:"headRefName"`
		BaseRefName      string     `json:"baseRefName"`
		CreatedAt        time.Time  `json:"createdAt"`
		UpdatedAt        time.Time  `json:"updatedAt"`
		MergedAt         time.Time  `json:"mergedAt"`
		ClosedAt         time.Time  `json:"closedAt"`
		Mergeable        string     `json:"mergeable"`
		MergeStateStatus string     `json:"mergeStateStatus"`
		ReviewDecision   string     `json:"reviewDecision"`
		Additions        int        `json:"additions"`
		Deletions        int        `json:"deletions"`
		ChangedFiles     int        `json:"changedFiles"`
		Files            []struct {
			Path      string `json:"path"`
			Additions int    `json:"additions"`
			Deletions int    `json:"deletions"`
		} `json:"files"`
		Commits []struct {
			Oid             string       `json:"oid"`
			MessageHeadline string       `json:"messageHeadline"`
			CommittedDate   time.Time    `json:"committedDate"`
			AuthoredDate    time.Time    `json:"authoredDate"`
			Authors         []autorCrudo `json:"authors"`
		} `json:"commits"`
		StatusCheckRollup []rollupCrudo `json:"statusCheckRollup"`
		Reviews           []struct {
			Author      autorCrudo `json:"author"`
			State       string     `json:"state"`
			SubmittedAt time.Time  `json:"submittedAt"`
			Body        string     `json:"body"`
		} `json:"reviews"`
		ReviewRequests []struct {
			Typename string `json:"__typename"`
			Login    string `json:"login"`
			Name     string `json:"name"`
			Slug     string `json:"slug"`
		} `json:"reviewRequests"`
		Comments []struct {
			ID        string     `json:"id"`
			Author    autorCrudo `json:"author"`
			CreatedAt time.Time  `json:"createdAt"`
			Body      string     `json:"body"`
		} `json:"comments"`
		Labels []struct {
			Name  string `json:"name"`
			Color string `json:"color"`
		} `json:"labels"`
		Assignees []autorCrudo `json:"assignees"`
		Milestone *struct {
			Title string `json:"title"`
		} `json:"milestone"`
		AutoMergeRequest *struct {
			MergeMethod string `json:"mergeMethod"`
		} `json:"autoMergeRequest"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return Detalle{}, fmt.Errorf("salida de gh inesperada: %w", err)
	}
	if c.Number <= 0 {
		return Detalle{}, fmt.Errorf("salida de gh inesperada: PR sin número")
	}
	d := Detalle{
		Numero: c.Number, URL: c.URL, Titulo: c.Title, Cuerpo: c.Body,
		Estado: estadoPR(c.State, c.IsDraft, !c.MergedAt.IsZero()), Autor: Usuario{Login: c.Author.Login},
		Head: c.HeadRefName, Base: c.BaseRefName, Creado: c.CreatedAt.UTC(), Actualizado: c.UpdatedAt.UTC(),
		Fusionado: fechaOpcional(c.MergedAt), Cerrado: fechaOpcional(c.ClosedAt),
		Fusionable: fusionable(c.Mergeable), Bloqueo: bloqueo(c.MergeStateStatus), Decision: decisionPR(c.ReviewDecision),
		Adiciones: c.Additions, Borrados: c.Deletions, NArchivos: c.ChangedFiles,
	}
	if c.Milestone != nil {
		d.Milestone = c.Milestone.Title
	}
	if c.AutoMergeRequest != nil {
		d.AutoMerge = &AutoMerge{Metodo: strings.ToLower(c.AutoMergeRequest.MergeMethod)}
	}
	for _, f := range c.Files {
		d.Archivos = append(d.Archivos, Archivo{Ruta: f.Path, Adiciones: f.Additions, Borrados: f.Deletions})
	}
	for _, cm := range c.Commits {
		fecha := cm.CommittedDate
		if fecha.IsZero() {
			fecha = cm.AuthoredDate
		}
		autor := ""
		if len(cm.Authors) > 0 {
			autor = cm.Authors[0].Login
			if autor == "" {
				autor = cm.Authors[0].Name
			}
		}
		d.Commits = append(d.Commits, Commit{Oid: cm.Oid, Titulo: cm.MessageHeadline, Autor: autor, Fecha: fecha.UTC()})
	}
	d.Checks = checksDe(c.StatusCheckRollup)
	d.ResumenChecks = Resumir(d.Checks)
	for _, r := range c.Reviews {
		e := estadoRevision(r.State)
		if e == "" {
			continue // PENDING: borrador de revisión aún no enviado
		}
		d.Revisiones = append(d.Revisiones, Revision{Autor: r.Author.Login, Estado: e, Fecha: r.SubmittedAt.UTC(), Cuerpo: r.Body})
	}
	for _, rr := range c.ReviewRequests {
		switch {
		case rr.Typename == "Team" || (rr.Login == "" && (rr.Slug != "" || rr.Name != "")):
			eq := rr.Slug
			if eq == "" {
				eq = rr.Name
			}
			d.RevisoresPedidos = append(d.RevisoresPedidos, Revisor{Equipo: eq})
		case rr.Login != "":
			d.RevisoresPedidos = append(d.RevisoresPedidos, Revisor{Login: rr.Login})
		}
	}
	for _, cm := range c.Comments {
		d.Comentarios = append(d.Comentarios, Comentario{ID: cm.ID, Autor: cm.Author.Login, Fecha: cm.CreatedAt.UTC(), Cuerpo: cm.Body})
	}
	for _, l := range c.Labels {
		d.Labels = append(d.Labels, Label{Nombre: l.Name, Color: l.Color})
	}
	for _, a := range c.Assignees {
		if a.Login != "" {
			d.Asignados = append(d.Asignados, a.Login)
		}
	}
	d.Vacio()
	return d, nil
}

// CompletarGraphQL añade al detalle lo que trae consultaGraphQL.
func CompletarGraphQL(d *Detalle, b []byte) error {
	var r struct {
		Data struct {
			Viewer struct {
				Login string `json:"login"`
			} `json:"viewer"`
			Repository *struct {
				ViewerPermission   string `json:"viewerPermission"`
				SquashMergeAllowed bool   `json:"squashMergeAllowed"`
				MergeCommitAllowed bool   `json:"mergeCommitAllowed"`
				RebaseMergeAllowed bool   `json:"rebaseMergeAllowed"`
				PullRequest        *struct {
					ViewerCanUpdate         bool `json:"viewerCanUpdate"`
					ClosingIssuesReferences struct {
						Nodes []struct {
							Number int    `json:"number"`
							Title  string `json:"title"`
							URL    string `json:"url"`
						} `json:"nodes"`
					} `json:"closingIssuesReferences"`
					Commits struct {
						Nodes []struct {
							Commit struct {
								Oid               string `json:"oid"`
								StatusCheckRollup *struct {
									State string `json:"state"`
								} `json:"statusCheckRollup"`
							} `json:"commit"`
						} `json:"nodes"`
					} `json:"commits"`
					ReviewThreads struct {
						Nodes []struct {
							ID           string `json:"id"`
							Path         string `json:"path"`
							Line         *int   `json:"line"`
							OriginalLine *int   `json:"originalLine"`
							IsResolved   bool   `json:"isResolved"`
							IsOutdated   bool   `json:"isOutdated"`
							Comments     struct {
								Nodes []struct {
									ID        string     `json:"id"`
									Author    autorCrudo `json:"author"`
									CreatedAt time.Time  `json:"createdAt"`
									Body      string     `json:"body"`
								} `json:"nodes"`
							} `json:"comments"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return fmt.Errorf("respuesta GraphQL inesperada: %w", err)
	}
	repo := r.Data.Repository
	if repo == nil || repo.PullRequest == nil {
		if len(r.Errors) > 0 {
			return fmt.Errorf("GitHub: %s", recortar(r.Errors[0].Message))
		}
		return fmt.Errorf("GitHub no devolvió el PR")
	}
	pr := repo.PullRequest
	perm := strings.ToUpper(repo.ViewerPermission)
	escribe := perm == "ADMIN" || perm == "MAINTAIN" || perm == "WRITE"
	viewer := r.Data.Viewer.Login
	d.Puede = Permisos{
		Fusionar: escribe,
		Revisar:  viewer != "" && !strings.EqualFold(viewer, d.Autor.Login),
		Editar:   pr.ViewerCanUpdate,
	}
	d.Metodos = []string{}
	if repo.SquashMergeAllowed {
		d.Metodos = append(d.Metodos, "squash")
	}
	if repo.MergeCommitAllowed {
		d.Metodos = append(d.Metodos, "merge")
	}
	if repo.RebaseMergeAllowed {
		d.Metodos = append(d.Metodos, "rebase")
	}
	d.Cierra = []Issue{}
	for _, n := range pr.ClosingIssuesReferences.Nodes {
		d.Cierra = append(d.Cierra, Issue{Numero: n.Number, Titulo: n.Title, URL: n.URL})
	}
	porOid := map[string]string{}
	for _, n := range pr.Commits.Nodes {
		if n.Commit.StatusCheckRollup != nil {
			porOid[n.Commit.Oid] = estadoRollup(n.Commit.StatusCheckRollup.State)
		}
	}
	for i := range d.Commits {
		d.Commits[i].Checks = porOid[d.Commits[i].Oid]
	}
	d.HilosRevision = []HiloRevision{}
	for _, t := range pr.ReviewThreads.Nodes {
		h := HiloRevision{ID: t.ID, Ruta: t.Path, Resuelto: t.IsResolved, Desactualizado: t.IsOutdated, Comentarios: []Comentario{}}
		switch {
		case t.Line != nil:
			h.Linea = *t.Line
		case t.OriginalLine != nil:
			h.Linea = *t.OriginalLine
		}
		for _, c := range t.Comments.Nodes {
			h.Comentarios = append(h.Comentarios, Comentario{ID: c.ID, Autor: c.Author.Login, Fecha: c.CreatedAt.UTC(), Cuerpo: c.Body})
		}
		d.HilosRevision = append(d.HilosRevision, h)
	}
	return nil
}

// ---- Traducciones ----

func estadoPR(state string, borrador, fusionado bool) string {
	switch {
	case strings.EqualFold(state, "MERGED") || fusionado:
		return EstadoFusionado
	case strings.EqualFold(state, "OPEN") && borrador:
		return EstadoBorrador
	case strings.EqualFold(state, "OPEN"):
		return EstadoAbierto
	}
	return EstadoCerrado
}

func decisionPR(s string) string {
	switch strings.ToUpper(s) {
	case "APPROVED":
		return "aprobado"
	case "CHANGES_REQUESTED":
		return "cambios"
	case "REVIEW_REQUIRED":
		return "pendiente"
	}
	return ""
}

func fusionable(s string) string {
	switch strings.ToUpper(s) {
	case "MERGEABLE":
		return "si"
	case "CONFLICTING":
		return "conflictos"
	}
	return "desconocido"
}

func bloqueo(s string) string {
	switch strings.ToUpper(s) {
	case "CLEAN", "HAS_HOOKS":
		return "limpio"
	case "BLOCKED":
		return "bloqueado"
	case "BEHIND":
		return "detras"
	case "DIRTY":
		return "conflictos"
	case "UNSTABLE":
		return "inestable"
	case "DRAFT":
		return "borrador"
	}
	return "desconocido"
}

func estadoRevision(s string) string {
	switch strings.ToUpper(s) {
	case "APPROVED":
		return "aprobado"
	case "CHANGES_REQUESTED":
		return "cambios"
	case "COMMENTED":
		return "comentario"
	case "DISMISSED":
		return "descartada"
	}
	return ""
}

// estadoRollup traduce el estado agregado de los checks de un commit.
func estadoRollup(s string) string {
	switch strings.ToUpper(s) {
	case "SUCCESS":
		return ChecksOK
	case "FAILURE", "ERROR":
		return ChecksFalla
	case "PENDING", "EXPECTED":
		return ChecksCorriendo
	}
	return ""
}

var reJob = regexp.MustCompile(`/actions/runs/(\d+)/jobs?/(\d+)`)
var reRun = regexp.MustCompile(`/actions/runs/(\d+)`)

func checksDe(rs []rollupCrudo) []Check {
	out := make([]Check, 0, len(rs))
	for _, r := range rs {
		c := Check{Nombre: r.Name, Flujo: r.WorkflowName, Inicio: fechaOpcional(r.StartedAt), Fin: fechaOpcional(r.CompletedAt)}
		if r.Typename == "StatusContext" || (r.Name == "" && r.Context != "") {
			c.Nombre, c.URL = r.Context, r.TargetURL
			switch strings.ToUpper(r.State) {
			case "PENDING", "EXPECTED":
				c.Estado = "corriendo"
			default:
				c.Estado = "terminado"
				c.Conclusion = conclusion(r.State)
			}
		} else {
			c.URL = r.DetailsURL
			switch strings.ToUpper(r.Status) {
			case "COMPLETED":
				c.Estado = "terminado"
				c.Conclusion = conclusion(r.Conclusion)
			case "IN_PROGRESS":
				c.Estado = "corriendo"
			default: // QUEUED, WAITING, PENDING, REQUESTED
				c.Estado = "en-cola"
			}
		}
		if m := reJob.FindStringSubmatch(c.URL); m != nil {
			c.RunID, _ = strconv.ParseInt(m[1], 10, 64)
			c.JobID, _ = strconv.ParseInt(m[2], 10, 64)
		} else if m := reRun.FindStringSubmatch(c.URL); m != nil {
			c.RunID, _ = strconv.ParseInt(m[1], 10, 64)
		}
		if c.JobID > 0 {
			c.ID = strconv.FormatInt(c.JobID, 10)
		} else {
			c.ID = c.Nombre
		}
		out = append(out, c)
	}
	return out
}

func conclusion(s string) string {
	switch strings.ToUpper(s) {
	case "SUCCESS":
		return "ok"
	case "FAILURE", "ERROR", "TIMED_OUT", "ACTION_REQUIRED", "STARTUP_FAILURE":
		return "falla"
	case "CANCELLED":
		return "cancelado"
	case "SKIPPED", "STALE":
		return "omitido"
	case "NEUTRAL":
		return "neutral"
	}
	return ""
}

// Resumir cuenta los checks: un cancelado cuenta como falla (bloquea igual).
func Resumir(cs []Check) ResumenChecks {
	r := ResumenChecks{Total: len(cs)}
	for _, c := range cs {
		switch {
		case c.Estado != "terminado":
			r.Corriendo++
		case c.Conclusion == "falla" || c.Conclusion == "cancelado":
			r.Falla++
		default:
			r.OK++
		}
	}
	switch {
	case r.Falla > 0:
		r.Estado = ChecksFalla
	case r.Corriendo > 0:
		r.Estado = ChecksCorriendo
	case r.Total == 0:
		r.Estado = ChecksNinguno
	default:
		r.Estado = ChecksOK
	}
	return r
}

func fechaOpcional(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

var reSlug = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._-]{0,99})/[A-Za-z0-9._-]{1,100}$`)

// SlugDeURL saca dueño y repo de https://<host>/<dueño>/<repo>/pull/<n>.
func SlugDeURL(u string) (dueno, nombre string, ok bool) {
	p, err := url.Parse(u)
	if err != nil || p.Host == "" {
		return "", "", false
	}
	partes := strings.Split(strings.Trim(p.Path, "/"), "/")
	if len(partes) < 2 {
		return "", "", false
	}
	if !reSlug.MatchString(partes[0] + "/" + partes[1]) {
		return "", "", false
	}
	return partes[0], partes[1], true
}
