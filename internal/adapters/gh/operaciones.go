package gh

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Operaciones de escritura sobre un PR. Cada una se traduce a argumentos de gh
// (nunca a una línea de shell): el texto del usuario va siempre como valor de
// una opción «--x=valor» o de un campo «-f clave=valor», que gh no interpreta.
//
// Las que actúan sobre un PR existente llevan -R <dueño/repo>: así gh no toca el
// checkout local (sin -R, `gh pr merge --delete-branch` borraría la rama local
// y cambiaría el worktree de rama).
const (
	OpCrear          = "crear"
	OpFusionar       = "fusionar"
	OpListo          = "listo"
	OpBorrador       = "borrador"
	OpActualizarRama = "actualizar-rama"
	OpCerrar         = "cerrar"
	OpReabrir        = "reabrir"
	OpReejecutar     = "reejecutar"
	OpRevision       = "revision"
	OpComentar       = "comentar"
	OpResponder      = "responder"
	OpResolver       = "resolver"
	OpEditar         = "editar"
)

// Topes de lo que se manda a GitHub.
const (
	MaxTitulo = 256
	// MaxCuerpo es el tope de GitHub para el cuerpo de un PR o comentario (65536
	// caracteres), algo por debajo.
	MaxCuerpo = 60000
	MaxLista  = 20
)

// Operacion es una acción sobre un PR.
type Operacion struct {
	Tipo string
	// Slug es «dueño/repo» en GitHub (obligatorio salvo al crear).
	Slug   string
	Numero int

	// crear
	Titulo, Cuerpo, Head, Base string
	Borrador                   bool

	// fusionar
	Metodo       string // squash | merge | rebase
	BorrarRama   bool
	Auto         bool
	CancelarAuto bool

	// reejecutar
	RunID        int64
	SoloFallidos bool

	// revision: aprobar | cambios | comentario (Cuerpo es el texto)
	Evento string

	// responder / resolver (hilo de revisión)
	Hilo     string
	Resuelto bool

	// editar
	TituloNuevo, CuerpoNuevo                                  *string
	LabelsPoner, LabelsQuitar, RevisoresPoner, AsignadosPoner []string
}

// ErrOperacion es una operación mal formada (la valida quien llama, esto es la última red).
var ErrOperacion = errors.New("operación inválida")

var (
	reLogin  = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	reEquipo = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})/[A-Za-z0-9._-]{1,100}$`)
	reNodo   = regexp.MustCompile(`^[A-Za-z0-9_=-]{1,200}$`)
)

// ValidarLogin acepta un usuario de GitHub (o, con equipo, «org/equipo»).
func ValidarLogin(s string, equipo bool) error {
	if reLogin.MatchString(s) || (equipo && reEquipo.MatchString(s)) {
		return nil
	}
	return fmt.Errorf("usuario de GitHub inválido: %q", s)
}

// ValidarLabel acepta el nombre de una etiqueta (sin comas: gh las separa por ellas).
func ValidarLabel(s string) error {
	if strings.TrimSpace(s) == "" || utf8.RuneCountInString(s) > 50 || strings.ContainsAny(s, ",\n\r\x00") || strings.HasPrefix(s, "-") {
		return fmt.Errorf("etiqueta inválida: %q", s)
	}
	return nil
}

// ValidarNodo acepta un id de nodo de GitHub (hilos de revisión).
func ValidarNodo(s string) error {
	if !reNodo.MatchString(s) {
		return fmt.Errorf("id de GitHub inválido: %q", s)
	}
	return nil
}

// ValidarSlug acepta «dueño/repo».
func ValidarSlug(s string) error {
	if !reSlug.MatchString(s) {
		return fmt.Errorf("repo de GitHub inválido: %q", s)
	}
	return nil
}

func validarTexto(nombre, s string, max int, obligatorio bool) error {
	if obligatorio && strings.TrimSpace(s) == "" {
		return fmt.Errorf("%w: falta %s", ErrOperacion, nombre)
	}
	if utf8.RuneCountInString(s) > max {
		return fmt.Errorf("%w: %s demasiado largo (máx. %d caracteres)", ErrOperacion, nombre, max)
	}
	if strings.ContainsRune(s, 0) {
		return fmt.Errorf("%w: %s con caracteres nulos", ErrOperacion, nombre)
	}
	return nil
}

const mutResponder = `mutation($id:ID!,$body:String!){addPullRequestReviewThreadReply(input:{pullRequestReviewThreadId:$id,body:$body}){comment{id}}}`
const mutResolver = `mutation($id:ID!){resolveReviewThread(input:{threadId:$id}){thread{id isResolved}}}`
const mutReabrirHilo = `mutation($id:ID!){unresolveReviewThread(input:{threadId:$id}){thread{id isResolved}}}`

// Args traduce la operación a los argumentos de gh (una o más llamadas: rerun
// sin run no existe aquí; quien llama elige el run).
func Args(op Operacion) ([]string, error) {
	if op.Tipo != OpCrear {
		if op.Numero <= 0 && op.Tipo != OpReejecutar && op.Tipo != OpResponder && op.Tipo != OpResolver {
			return nil, fmt.Errorf("%w: falta el número del PR", ErrOperacion)
		}
		if err := ValidarSlug(op.Slug); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrOperacion, err)
		}
	}
	n := strconv.Itoa(op.Numero)
	R := []string{"-R", op.Slug}
	switch op.Tipo {
	case OpCrear:
		if err := ValidarRama(op.Head); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrOperacion, err)
		}
		if err := ValidarRama(op.Base); err != nil {
			return nil, fmt.Errorf("%w: base: %v", ErrOperacion, err)
		}
		if err := validarTexto("el título", op.Titulo, MaxTitulo, true); err != nil {
			return nil, err
		}
		if err := validarTexto("el cuerpo", op.Cuerpo, MaxCuerpo, false); err != nil {
			return nil, err
		}
		a := []string{"pr", "create", "--head=" + op.Head, "--base=" + op.Base, "--title=" + op.Titulo, "--body=" + op.Cuerpo}
		if op.Borrador {
			a = append(a, "--draft")
		}
		if op.Slug != "" {
			if err := ValidarSlug(op.Slug); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrOperacion, err)
			}
			a = append(a, R...)
		}
		return a, nil
	case OpFusionar:
		if op.CancelarAuto {
			return append([]string{"pr", "merge", n, "--disable-auto"}, R...), nil
		}
		a := []string{"pr", "merge", n}
		switch op.Metodo {
		case "squash", "merge", "rebase":
			a = append(a, "--"+op.Metodo)
		default:
			return nil, fmt.Errorf("%w: método %q (squash, merge o rebase)", ErrOperacion, op.Metodo)
		}
		if op.BorrarRama {
			a = append(a, "--delete-branch")
		}
		if op.Auto {
			a = append(a, "--auto")
		}
		return append(a, R...), nil
	case OpListo:
		return append([]string{"pr", "ready", n}, R...), nil
	case OpBorrador:
		return append([]string{"pr", "ready", n, "--undo"}, R...), nil
	case OpActualizarRama:
		return []string{"api", "-X", "PUT", "repos/" + op.Slug + "/pulls/" + n + "/update-branch"}, nil
	case OpCerrar:
		return append([]string{"pr", "close", n}, R...), nil
	case OpReabrir:
		return append([]string{"pr", "reopen", n}, R...), nil
	case OpReejecutar:
		if op.RunID <= 0 {
			return nil, fmt.Errorf("%w: falta el run", ErrOperacion)
		}
		a := []string{"run", "rerun", strconv.FormatInt(op.RunID, 10)}
		if op.SoloFallidos {
			a = append(a, "--failed")
		}
		return append(a, R...), nil
	case OpRevision:
		var bandera string
		switch op.Evento {
		case "aprobar":
			bandera = "--approve"
		case "cambios":
			bandera = "--request-changes"
		case "comentario":
			bandera = "--comment"
		default:
			return nil, fmt.Errorf("%w: evento %q (aprobar, cambios o comentario)", ErrOperacion, op.Evento)
		}
		if err := validarTexto("el cuerpo", op.Cuerpo, MaxCuerpo, op.Evento != "aprobar"); err != nil {
			return nil, err
		}
		a := []string{"pr", "review", n, bandera}
		if op.Cuerpo != "" {
			a = append(a, "--body="+op.Cuerpo)
		}
		return append(a, R...), nil
	case OpComentar:
		if err := validarTexto("el comentario", op.Cuerpo, MaxCuerpo, true); err != nil {
			return nil, err
		}
		return append([]string{"pr", "comment", n, "--body=" + op.Cuerpo}, R...), nil
	case OpResponder:
		if err := ValidarNodo(op.Hilo); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrOperacion, err)
		}
		if err := validarTexto("la respuesta", op.Cuerpo, MaxCuerpo, true); err != nil {
			return nil, err
		}
		return []string{"api", "graphql", "-f", "query=" + mutResponder, "-f", "id=" + op.Hilo, "-f", "body=" + op.Cuerpo}, nil
	case OpResolver:
		if err := ValidarNodo(op.Hilo); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrOperacion, err)
		}
		q := mutResolver
		if !op.Resuelto {
			q = mutReabrirHilo
		}
		return []string{"api", "graphql", "-f", "query=" + q, "-f", "id=" + op.Hilo}, nil
	case OpEditar:
		a := []string{"pr", "edit", n}
		if op.TituloNuevo != nil {
			if err := validarTexto("el título", *op.TituloNuevo, MaxTitulo, true); err != nil {
				return nil, err
			}
			a = append(a, "--title="+*op.TituloNuevo)
		}
		if op.CuerpoNuevo != nil {
			if err := validarTexto("el cuerpo", *op.CuerpoNuevo, MaxCuerpo, false); err != nil {
				return nil, err
			}
			a = append(a, "--body="+*op.CuerpoNuevo)
		}
		listas := []struct {
			vals   []string
			opcion string
			valida func(string) error
		}{
			{op.LabelsPoner, "--add-label=", ValidarLabel},
			{op.LabelsQuitar, "--remove-label=", ValidarLabel},
			{op.RevisoresPoner, "--add-reviewer=", func(s string) error { return ValidarLogin(s, true) }},
			{op.AsignadosPoner, "--add-assignee=", func(s string) error { return ValidarLogin(s, false) }},
		}
		for _, l := range listas {
			if len(l.vals) > MaxLista {
				return nil, fmt.Errorf("%w: como mucho %d valores por lista", ErrOperacion, MaxLista)
			}
			for _, v := range l.vals {
				if err := l.valida(v); err != nil {
					return nil, fmt.Errorf("%w: %v", ErrOperacion, err)
				}
				a = append(a, l.opcion+v)
			}
		}
		if len(a) == 3 {
			return nil, fmt.Errorf("%w: no hay nada que editar", ErrOperacion)
		}
		return append(a, R...), nil
	}
	return nil, fmt.Errorf("%w: %q", ErrOperacion, op.Tipo)
}

// Operar corre la operación en dir y devuelve la salida de gh recortada (en
// crear, la URL del PR nuevo).
func (c Cliente) Operar(ctx context.Context, dir, ghConfigDir string, op Operacion) (string, error) {
	args, err := Args(op)
	if err != nil {
		return "", err
	}
	out, err := c.correr(ctx, dir, ghConfigDir, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

var reNumeroPR = regexp.MustCompile(`/pull/(\d+)\s*$`)

// NumeroDeURL saca el número de https://github.com/o/r/pull/<n> (0 si no hay).
func NumeroDeURL(u string) int {
	u = strings.TrimSpace(u)
	if i := strings.LastIndexByte(u, '\n'); i >= 0 {
		u = u[i+1:]
	}
	if m := reNumeroPR.FindStringSubmatch(u); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}
