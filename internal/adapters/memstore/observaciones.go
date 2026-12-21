package memstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/antoniojosev/amnesia/internal/domain"
)

const colsObs = `o.id, o.workspace, o.ts, o.autor, o.tipo, o.tema, o.estado, o.repo, o.tarjeta, o.hilo, o.sesion,
	o.titulo, o.texto, o.archivos, o.reemplaza`

func escanearObs(r interface{ Scan(...any) error }, extra ...any) (domain.Observacion, error) {
	var o domain.Observacion
	var ts int64
	var tipo, estado, archivos string
	dst := append([]any{&o.ID, &o.Workspace, &ts, &o.Autor, &tipo, &o.Tema, &estado, &o.Repo, &o.Tarjeta, &o.Hilo,
		&o.Sesion, &o.Titulo, &o.Texto, &archivos, &o.Reemplaza}, extra...)
	err := r.Scan(dst...)
	o.TS, o.Tipo, o.Estado, o.Archivos = tiempo(ts), domain.TipoObs(tipo), domain.EstadoObs(estado), jsonLista(archivos)
	return o, err
}

// ejecutor es lo común a la conexión de escritura y a una transacción.
type ejecutor interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

// preparar normaliza y valida la observación antes de escribirla.
func preparar(o domain.Observacion) (domain.Observacion, error) {
	o.Normalizar(time.Now().UTC())
	if err := o.Validar(); err != nil {
		return domain.Observacion{}, err
	}
	return o, nil
}

func insertarObs(ctx context.Context, ex ejecutor, o domain.Observacion) error {
	_, err := ex.ExecContext(ctx, `INSERT INTO observaciones
		(id, workspace, ts, autor, tipo, tema, estado, repo, tarjeta, hilo, sesion, titulo, texto, archivos, reemplaza)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET workspace=excluded.workspace, ts=excluded.ts, autor=excluded.autor,
		tipo=excluded.tipo, tema=excluded.tema, estado=excluded.estado, repo=excluded.repo, tarjeta=excluded.tarjeta,
		hilo=excluded.hilo, sesion=excluded.sesion, titulo=excluded.titulo, texto=excluded.texto,
		archivos=excluded.archivos, reemplaza=excluded.reemplaza`,
		o.ID, o.Workspace, ms(o.TS), o.Autor, string(o.Tipo), o.Tema, string(o.Estado), o.Repo, o.Tarjeta, o.Hilo,
		o.Sesion, o.Titulo, o.Texto, listaJSON(o.Archivos), o.Reemplaza)
	if err != nil {
		return fmt.Errorf("guardar observación %s: %w", o.ID, err)
	}
	return nil
}

// GuardarObservacion da de alta la observación o reemplaza la que tenga el
// mismo id. La observación se normaliza y valida antes de escribir; el índice
// de texto se mantiene solo (triggers).
//
// Aquí no hay lógica de reemplazo por tema: para eso está
// GuardarObservacionConReemplazo.
func (s *Store) GuardarObservacion(ctx context.Context, o domain.Observacion) (domain.Observacion, error) {
	o, err := preparar(o)
	if err != nil {
		return domain.Observacion{}, err
	}
	if err := insertarObs(ctx, s.esc, o); err != nil {
		return domain.Observacion{}, err
	}
	return o, nil
}

// GuardarObservacionConReemplazo guarda o y, en la misma transacción, pasa a
// «reemplazada» las observaciones vigentes que la regla de dominio
// (domain.ReemplazadasPor) dice que o anula: mismo tema, tipo y repo. Si o no
// trae Reemplaza, queda con el id de la más reciente de ellas. Devuelve la
// observación guardada y los ids reemplazados (el más reciente primero).
// Buscar la anterior y escribir van juntos: dos observaciones simultáneas sobre
// un tema no dejan dos vigentes.
func (s *Store) GuardarObservacionConReemplazo(ctx context.Context, o domain.Observacion) (domain.Observacion, []string, error) {
	o, err := preparar(o)
	if err != nil {
		return domain.Observacion{}, nil, err
	}
	tx, err := s.esc.BeginTx(ctx, nil)
	if err != nil {
		return domain.Observacion{}, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var ids []string
	if o.Tema != "" && o.Estado == domain.ObsVigente && o.Tipo.ReemplazablePorTema() {
		filas, err := tx.QueryContext(ctx, `SELECT `+colsObs+` FROM observaciones o
			WHERE o.workspace = ? AND o.tema = ? AND o.tipo = ? AND o.estado = ?`,
			o.Workspace, o.Tema, string(o.Tipo), string(domain.ObsVigente))
		if err != nil {
			return domain.Observacion{}, nil, fmt.Errorf("buscar lo que reemplaza: %w", err)
		}
		var previas []domain.Observacion
		for filas.Next() {
			p, err := escanearObs(filas)
			if err != nil {
				_ = filas.Close()
				return domain.Observacion{}, nil, err
			}
			previas = append(previas, p)
		}
		err = filas.Err()
		_ = filas.Close()
		if err != nil {
			return domain.Observacion{}, nil, err
		}
		var ultima string
		ids, ultima = domain.ReemplazadasPor(o, previas)
		if o.Reemplaza == "" {
			o.Reemplaza = ultima
		}
	}
	if err := insertarObs(ctx, tx, o); err != nil {
		return domain.Observacion{}, nil, err
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE observaciones SET estado = ? WHERE id = ?`, string(domain.ObsReemplazada), id); err != nil {
			return domain.Observacion{}, nil, fmt.Errorf("marcar %s como reemplazada: %w", id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return domain.Observacion{}, nil, err
	}
	return o, ids, nil
}

// Observacion devuelve una observación por id, o ErrNoEncontrado.
func (s *Store) Observacion(ctx context.Context, id string) (domain.Observacion, error) {
	o, err := escanearObs(s.lec.QueryRowContext(ctx, `SELECT `+colsObs+` FROM observaciones o WHERE o.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Observacion{}, fmt.Errorf("%w: observación %s", ErrNoEncontrado, id)
	}
	return o, err
}

// CambiarEstadoObservacion archiva, restaura o marca como reemplazada una observación.
func (s *Store) CambiarEstadoObservacion(ctx context.Context, id string, estado domain.EstadoObs) error {
	if !estado.Valido() {
		return fmt.Errorf("%w: estado %q no válido", domain.ErrMemoriaInvalida, estado)
	}
	r, err := s.esc.ExecContext(ctx, `UPDATE observaciones SET estado = ? WHERE id = ?`, string(estado), id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: observación %s", ErrNoEncontrado, id)
	}
	return nil
}

// Consulta busca y lista observaciones de un workspace. Los campos vacíos no
// filtran. Con Q busca texto (FTS5) y ordena por relevancia; sin Q lista por
// fecha, la más reciente primero.
type Consulta struct {
	Workspace string // obligatorio
	Q         string
	// Cualquiera busca las observaciones que tengan alguno de los términos de Q
	// (O) en vez de todos (Y).
	Cualquiera bool
	Tipos      []domain.TipoObs
	Estados    []domain.EstadoObs
	Repo       string
	// Repos filtra por cualquiera de estos repos; "" vale por «sin repo», es
	// decir, lo que aplica a todo el workspace. Se combina con Repo (ambos deben cumplirse).
	Repos   []string
	Tema    string // clave exacta (se normaliza)
	Hilo    string
	Tarjeta string
	Sesion  string
	Autor   string
	Desde   time.Time // inclusive
	Hasta   time.Time // inclusive
	Limite  int       // 0 = 20; tope 1000
}

// Resultado es una observación hallada con su puntaje de relevancia.
type Resultado struct {
	Observacion domain.Observacion
	// Rank es el bm25 de FTS5 con pesos (tema 3, título 2, texto 1): MÁS NEGATIVO
	// = MÁS RELEVANTE. Es 0 cuando la consulta no tiene texto. Sirve para que el
	// llamador decida qué es una «coincidencia fuerte».
	Rank float64
}

// Buscar ejecuta la consulta. A igual relevancia gana la más reciente (a igual fecha, la última en guardarse).
func (s *Store) Buscar(ctx context.Context, c Consulta) ([]Resultado, error) {
	if strings.TrimSpace(c.Workspace) == "" {
		return nil, fmt.Errorf("%w: la consulta necesita workspace", domain.ErrMemoriaInvalida)
	}
	var donde []string
	var args []any
	filtro := func(col, v string) {
		if v != "" {
			donde = append(donde, "o."+col+" = ?")
			args = append(args, v)
		}
	}
	donde = append(donde, "o.workspace = ?")
	args = append(args, c.Workspace)
	filtro("repo", c.Repo)
	if len(c.Repos) > 0 {
		donde = append(donde, "o.repo IN ("+marcas(len(c.Repos))+")")
		for _, r := range c.Repos {
			args = append(args, r)
		}
	}
	filtro("tema", domain.NormalizarTema(c.Tema))
	filtro("hilo", c.Hilo)
	filtro("tarjeta", c.Tarjeta)
	filtro("sesion", c.Sesion)
	filtro("autor", c.Autor)
	if len(c.Tipos) > 0 {
		donde = append(donde, "o.tipo IN ("+marcas(len(c.Tipos))+")")
		for _, t := range c.Tipos {
			args = append(args, string(t))
		}
	}
	if len(c.Estados) > 0 {
		donde = append(donde, "o.estado IN ("+marcas(len(c.Estados))+")")
		for _, e := range c.Estados {
			args = append(args, string(e))
		}
	}
	if !c.Desde.IsZero() {
		donde = append(donde, "o.ts >= ?")
		args = append(args, ms(c.Desde))
	}
	if !c.Hasta.IsZero() {
		donde = append(donde, "o.ts <= ?")
		args = append(args, ms(c.Hasta))
	}

	var q string
	var qargs []any
	if strings.TrimSpace(c.Q) != "" {
		fts := consultaFTS(c.Q, c.Cualquiera)
		if fts == "" { // solo había palabras sueltas o signos: nada que buscar
			return []Resultado{}, nil
		}
		// Los pesos van en el orden de las columnas del índice: titulo, texto, tema.
		q = `SELECT ` + colsObs + `, bm25(observaciones_fts, 2.0, 1.0, 3.0) AS rank
			FROM observaciones_fts JOIN observaciones o ON o.rid = observaciones_fts.rowid
			WHERE observaciones_fts MATCH ? AND ` + strings.Join(donde, " AND ") + `
			ORDER BY rank, o.ts DESC, o.rid DESC LIMIT ?`
		qargs = append(qargs, fts)
	} else {
		q = `SELECT ` + colsObs + `, 0.0 AS rank FROM observaciones o
			WHERE ` + strings.Join(donde, " AND ") + ` ORDER BY o.ts DESC, o.rid DESC LIMIT ?`
	}
	qargs = append(qargs, args...)
	qargs = append(qargs, limite(c.Limite, 20))

	filas, err := s.lec.QueryContext(ctx, q, qargs...)
	if err != nil {
		return nil, fmt.Errorf("buscar observaciones: %w", err)
	}
	defer filas.Close()
	out := []Resultado{}
	for filas.Next() {
		var r Resultado
		o, err := escanearObs(filas, &r.Rank)
		if err != nil {
			return nil, err
		}
		r.Observacion = o
		out = append(out, r)
	}
	return out, filas.Err()
}

func marcas(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// TokenConsulta es una palabra de la consulta tal como la busca FTS5: las de 3
// o más letras (tras quitar un plural simple) por prefijo de su raíz, las
// demás por igualdad.
type TokenConsulta struct {
	Palabra string // en minúsculas, tal como la escribió la persona
	Raiz    string // Palabra sin plural simple; vale solo si Prefijo
	Prefijo bool
}

// TokensConsulta parte un texto libre en las palabras que busca consultaFTS: sin
// repetidos, en el orden en que aparecen. Un identificador como «pagos/webhook»
// o «errors.join» da un token por trozo, igual que el tokenizador del índice.
func TokensConsulta(q string) []TokenConsulta {
	palabras := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	var out []TokenConsulta
	vistos := map[string]bool{}
	for _, p := range palabras {
		if len([]rune(p)) < 2 {
			continue
		}
		t := TokenConsulta{Palabra: p}
		if raiz := sinPlural(p); len([]rune(raiz)) >= 3 {
			t.Raiz, t.Prefijo = raiz, true
		}
		if k := t.expresionFTS(); !vistos[k] {
			vistos[k] = true
			out = append(out, t)
		}
	}
	return out
}

// expresionFTS es el token entre comillas (así ningún operador de FTS5 se cuela
// desde el texto de la persona o del agente), con «*» si busca por prefijo.
func (t TokenConsulta) expresionFTS() string {
	if t.Prefijo {
		return `"` + t.Raiz + `"*`
	}
	return `"` + t.Palabra + `"`
}

// consultaFTS convierte texto libre en una consulta FTS5 segura (ver
// TokensConsulta). Los acentos los ignora el tokenizador del índice. Devuelve ""
// si no queda ninguna palabra.
func consultaFTS(q string, cualquiera bool) string {
	var ts []string
	for _, t := range TokensConsulta(q) {
		ts = append(ts, t.expresionFTS())
	}
	sep := " AND "
	if cualquiera {
		sep = " OR "
	}
	return strings.Join(ts, sep)
}

// sinPlural quita un plural simple del español: «-es» tras consonante («decisiones»,
// «clientes») y «-s» («ramas», «pagos»). Deliberadamente tosco: la raíz solo se
// usa como prefijo de búsqueda.
func sinPlural(p string) string {
	r := []rune(p)
	n := len(r)
	switch {
	case n > 5 && strings.HasSuffix(p, "es"):
		return string(r[:n-2])
	case n > 3 && strings.HasSuffix(p, "s"):
		return string(r[:n-1])
	}
	return p
}

// ObservacionesConTema devuelve, de más antigua a más reciente, las
// observaciones del workspace que tienen tema (de cualquier estado): la
// materia prima de las cadenas de reemplazo.
func (s *Store) ObservacionesConTema(ctx context.Context, workspace string) ([]domain.Observacion, error) {
	filas, err := s.lec.QueryContext(ctx, `SELECT `+colsObs+` FROM observaciones o
		WHERE o.workspace = ? AND o.tema <> '' ORDER BY o.ts, o.rid`, workspace)
	if err != nil {
		return nil, fmt.Errorf("observaciones con tema: %w", err)
	}
	defer filas.Close()
	out := []domain.Observacion{}
	for filas.Next() {
		o, err := escanearObs(filas)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, filas.Err()
}
