package inspector

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// registro es una petición guardada, tal como se escribe y se lee del almacén.
type registro struct {
	ID         int64
	Slug       string
	Hora       time.Time
	Origen     string
	RepetidaDe int64
	Webhook    string

	Metodo string
	Host   string
	Ruta   string // ruta y consulta tal como las ve la app

	ReqCab    http.Header
	ReqCuerpo []byte
	ReqTam    int64
	ReqTrunc  bool

	Estado     int
	RespCab    http.Header
	RespCuerpo []byte
	RespTam    int64
	RespTrunc  bool
	RespHuella string

	TTFB, Dur time.Duration
	Error     string
}

// bytes es lo que el registro ocupa en el almacén (para el tope por entorno).
func (r *registro) bytes() int64 {
	return int64(len(r.ReqCuerpo)+len(r.RespCuerpo)+len(r.Ruta)) + 512
}

func (i *Inspector) migrar() error {
	_, err := i.db.Exec(`
CREATE TABLE IF NOT EXISTS peticiones(
	id INTEGER PRIMARY KEY,
	slug TEXT NOT NULL,
	ts INTEGER NOT NULL,
	origen TEXT NOT NULL,
	repetida_de INTEGER NOT NULL DEFAULT 0,
	webhook TEXT NOT NULL DEFAULT '',
	metodo TEXT NOT NULL,
	host TEXT NOT NULL,
	ruta TEXT NOT NULL,
	req_cab TEXT NOT NULL,
	req_cuerpo BLOB,
	req_tam INTEGER NOT NULL,
	req_trunc INTEGER NOT NULL,
	estado INTEGER NOT NULL,
	resp_cab TEXT NOT NULL,
	resp_cuerpo BLOB,
	resp_tam INTEGER NOT NULL,
	resp_trunc INTEGER NOT NULL,
	resp_huella TEXT NOT NULL,
	ttfb_us INTEGER NOT NULL,
	dur_us INTEGER NOT NULL,
	error TEXT NOT NULL DEFAULT '',
	bytes INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS peticiones_slug ON peticiones(slug, id);
CREATE TABLE IF NOT EXISTS entornos(
	slug TEXT PRIMARY KEY,
	activo INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS meta(
	clave TEXT PRIMARY KEY,
	valor INTEGER NOT NULL
);`)
	return err
}

// ultimoID es el número más alto que se entregó alguna vez: el mayor entre lo
// guardado y lo anotado en meta (que sobrevive a Limpiar y a la poda).
func (i *Inspector) ultimoID() (int64, error) {
	var guardado, anotado sql.NullInt64
	if err := i.db.QueryRow(`SELECT MAX(id) FROM peticiones`).Scan(&guardado); err != nil {
		return 0, err
	}
	err := i.db.QueryRow(`SELECT valor FROM meta WHERE clave='ultimo_id'`).Scan(&anotado)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	return max(guardado.Int64, anotado.Int64), nil
}

func (i *Inspector) cargarActivos() (map[string]struct{}, error) {
	filas, err := i.db.Query(`SELECT slug FROM entornos WHERE activo=1`)
	if err != nil {
		return nil, err
	}
	defer filas.Close()
	m := map[string]struct{}{}
	for filas.Next() {
		var s string
		if err := filas.Scan(&s); err != nil {
			return nil, err
		}
		m[s] = struct{}{}
	}
	return m, filas.Err()
}

func booleano(b bool) int {
	if b {
		return 1
	}
	return 0
}

// insertar escribe un lote en una sola transacción.
func (i *Inspector) insertar(regs []*registro) error {
	tx, err := i.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.Prepare(`INSERT INTO peticiones(id, slug, ts, origen, repetida_de, webhook, metodo, host, ruta,
		req_cab, req_cuerpo, req_tam, req_trunc, estado, resp_cab, resp_cuerpo, resp_tam, resp_trunc, resp_huella,
		ttfb_us, dur_us, error, bytes) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer st.Close()
	var mayor int64
	for _, r := range regs {
		mayor = max(mayor, r.ID)
		rc, _ := json.Marshal(r.ReqCab)
		pc, _ := json.Marshal(r.RespCab)
		if _, err := st.Exec(r.ID, r.Slug, r.Hora.UnixMicro(), r.Origen, r.RepetidaDe, r.Webhook, r.Metodo, r.Host, r.Ruta,
			string(rc), r.ReqCuerpo, r.ReqTam, booleano(r.ReqTrunc), r.Estado, string(pc), r.RespCuerpo, r.RespTam,
			booleano(r.RespTrunc), r.RespHuella, r.TTFB.Microseconds(), r.Dur.Microseconds(), r.Error, r.bytes()); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO meta(clave, valor) VALUES('ultimo_id', ?1)
		ON CONFLICT(clave) DO UPDATE SET valor=MAX(valor, excluded.valor)`, mayor); err != nil {
		return err
	}
	return tx.Commit()
}

// podar anota los entornos que tocó el lote y poda los que ya toca. Un entorno
// podado hace menos de EntrePodas se deja pendiente: se poda al vencer ese plazo
// (temporizador del escritor), así que el tope se cumple también tras una ráfaga
// y no solo cuando llega otra escritura.
func (i *Inspector) podar(regs []*registro) {
	for _, r := range regs {
		i.porPodar[r.Slug] = struct{}{}
	}
	i.podarPendientes(false)
}

// podarPendientes deja a cada entorno pendiente dentro de sus topes (filas y
// bytes), quitando lo más viejo. Respeta EntrePodas por entorno salvo con
// forzar (al cerrar) y deja armado el temporizador para los que aún esperan.
func (i *Inspector) podarPendientes(forzar bool) {
	ahora := i.ahora()
	var espera time.Duration // lo que falta para el pendiente más próximo
	for slug := range i.porPodar {
		if ultima, ok := i.podado[slug]; ok && !forzar {
			if falta := i.cfg.EntrePodas - ahora.Sub(ultima); falta > 0 {
				if espera == 0 || falta < espera {
					espera = falta
				}
				continue
			}
		}
		i.podado[slug] = ahora
		delete(i.porPodar, slug)
		_, err := i.db.Exec(`DELETE FROM peticiones WHERE slug=?1 AND id IN (
			SELECT id FROM (
				SELECT id, ROW_NUMBER() OVER (ORDER BY id DESC) AS n, SUM(bytes) OVER (ORDER BY id DESC) AS acum
				FROM peticiones WHERE slug=?1)
			WHERE n > ?2 OR (acum > ?3 AND n > 1))`, slug, i.cfg.MaxFilas, i.cfg.MaxBytes)
		if err != nil {
			i.log().Warn("inspector: no se pudo podar", "err", err.Error())
		}
	}
	if espera > 0 {
		i.temporizar.Reset(espera)
	}
}

// Filtro de Listar. Los campos vacíos no filtran.
type Filtro struct {
	// Limite de resultados (0 = 100; máx. 500).
	Limite int
	// Antes: solo peticiones con número menor (paginación: el «siguiente» de la página anterior).
	Antes  int64
	Metodo string
	// EstadoMin y EstadoMax acotan el estado HTTP (ambos inclusive); 0 = sin cota.
	EstadoMin, EstadoMax int
	Origen               string
	// Texto se busca (sin distinguir mayúsculas) dentro de la ruta con consulta.
	Texto string
}

// Límites de Listar.
const (
	LimitePorDefecto = 100
	MaxLimite        = 500
)

// Resumen es una fila de la lista de peticiones. La ruta sale con los valores
// sensibles de la consulta enmascarados.
type Resumen struct {
	ID         int64     `json:"id"`
	Hora       time.Time `json:"hora"`
	Origen     string    `json:"origen"`
	Webhook    string    `json:"webhook,omitempty"`
	RepetidaDe int64     `json:"repetida_de,omitempty"`
	Metodo     string    `json:"metodo"`
	Host       string    `json:"host"`
	Ruta       string    `json:"ruta"`
	Estado     int       `json:"estado"`
	ReqTam     int64     `json:"req_tam"`
	RespTam    int64     `json:"resp_tam"`
	// TTFBMS es lo que tardó la app en responder; DuracionMS, hasta el último byte.
	TTFBMS     float64 `json:"ttfb_ms"`
	DuracionMS float64 `json:"duracion_ms"`
	Error      string  `json:"error,omitempty"`
}

// Pagina es una página de Listar.
type Pagina struct {
	Peticiones []Resumen `json:"peticiones"`
	// Siguiente, si no es 0, es el valor de «antes» para pedir la página que sigue.
	Siguiente int64 `json:"siguiente,omitempty"`
}

func ms(us int64) float64 { return float64(us) / 1000 }

// Listar devuelve las peticiones del entorno, de la más reciente a la más vieja.
func (i *Inspector) Listar(ctx context.Context, slug string, f Filtro) (Pagina, error) {
	if err := i.Vaciar(ctx); err != nil {
		return Pagina{}, err
	}
	lim := f.Limite
	if lim <= 0 {
		lim = LimitePorDefecto
	}
	lim = min(lim, MaxLimite)
	var (
		q    strings.Builder
		args = []any{slug}
	)
	q.WriteString(`SELECT id, ts, origen, webhook, repetida_de, metodo, host, ruta, estado, req_tam, resp_tam, ttfb_us, dur_us, error
		FROM peticiones WHERE slug=?`)
	if f.Antes > 0 {
		q.WriteString(` AND id<?`)
		args = append(args, f.Antes)
	}
	if f.Metodo != "" {
		q.WriteString(` AND metodo=?`)
		args = append(args, strings.ToUpper(f.Metodo))
	}
	if f.EstadoMin > 0 {
		q.WriteString(` AND estado>=?`)
		args = append(args, f.EstadoMin)
	}
	if f.EstadoMax > 0 {
		q.WriteString(` AND estado<=?`)
		args = append(args, f.EstadoMax)
	}
	if f.Origen != "" {
		q.WriteString(` AND origen=?`)
		args = append(args, f.Origen)
	}
	if f.Texto != "" {
		q.WriteString(` AND ruta LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escaparLike(f.Texto)+"%")
	}
	q.WriteString(` ORDER BY id DESC LIMIT ?`)
	args = append(args, lim+1)
	filas, err := i.db.QueryContext(ctx, q.String(), args...)
	if err != nil {
		return Pagina{}, fmt.Errorf("inspector: %w", err)
	}
	defer filas.Close()
	pg := Pagina{Peticiones: []Resumen{}}
	for filas.Next() {
		var (
			r        Resumen
			ts       int64
			ttfb, du int64
		)
		if err := filas.Scan(&r.ID, &ts, &r.Origen, &r.Webhook, &r.RepetidaDe, &r.Metodo, &r.Host, &r.Ruta, &r.Estado, &r.ReqTam, &r.RespTam, &ttfb, &du, &r.Error); err != nil {
			return Pagina{}, fmt.Errorf("inspector: %w", err)
		}
		if len(pg.Peticiones) == lim { // la fila de más solo dice que hay otra página
			pg.Siguiente = pg.Peticiones[len(pg.Peticiones)-1].ID
			break
		}
		r.Hora = time.UnixMicro(ts).UTC()
		r.Ruta = enmascararRuta(r.Ruta)
		r.TTFBMS, r.DuracionMS = ms(ttfb), ms(du)
		pg.Peticiones = append(pg.Peticiones, r)
	}
	if err := filas.Err(); err != nil {
		return Pagina{}, fmt.Errorf("inspector: %w", err)
	}
	return pg, nil
}

func escaparLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// obtener lee un registro completo del entorno.
func (i *Inspector) obtener(ctx context.Context, slug string, id int64) (*registro, error) {
	var (
		r         registro
		ts        int64
		rc, pc    string
		rt, pt    int
		ttfb, dur int64
	)
	err := i.db.QueryRowContext(ctx, `SELECT id, slug, ts, origen, repetida_de, webhook, metodo, host, ruta,
		req_cab, req_cuerpo, req_tam, req_trunc, estado, resp_cab, resp_cuerpo, resp_tam, resp_trunc, resp_huella,
		ttfb_us, dur_us, error FROM peticiones WHERE slug=? AND id=?`, slug, id).Scan(
		&r.ID, &r.Slug, &ts, &r.Origen, &r.RepetidaDe, &r.Webhook, &r.Metodo, &r.Host, &r.Ruta,
		&rc, &r.ReqCuerpo, &r.ReqTam, &rt, &r.Estado, &pc, &r.RespCuerpo, &r.RespTam, &pt, &r.RespHuella,
		&ttfb, &dur, &r.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoExiste
	}
	if err != nil {
		return nil, fmt.Errorf("inspector: %w", err)
	}
	r.Hora = time.UnixMicro(ts).UTC()
	r.ReqTrunc, r.RespTrunc = rt != 0, pt != 0
	r.TTFB, r.Dur = time.Duration(ttfb)*time.Microsecond, time.Duration(dur)*time.Microsecond
	_ = json.Unmarshal([]byte(rc), &r.ReqCab)
	_ = json.Unmarshal([]byte(pc), &r.RespCab)
	return &r, nil
}

// Limpiar borra las peticiones guardadas del entorno y devuelve cuántas eran.
func (i *Inspector) Limpiar(ctx context.Context, slug string) (int64, error) {
	if err := i.Vaciar(ctx); err != nil {
		return 0, err
	}
	i.secretos.olvidar(slug)
	res, err := i.db.ExecContext(ctx, `DELETE FROM peticiones WHERE slug=?`, slug)
	if err != nil {
		return 0, fmt.Errorf("inspector: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// Olvidar borra todo lo del entorno, también si estaba activo (al destruirlo).
// Es best-effort: un fallo se registra.
func (i *Inspector) Olvidar(slug string) {
	if i.cerrado.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := i.Activar(ctx, slug, false); err != nil {
		i.log().Warn("inspector: no se pudo apagar al destruir el entorno", "slug", slug, "err", err.Error())
	}
	if _, err := i.Limpiar(ctx, slug); err != nil {
		i.log().Warn("inspector: no se pudo borrar lo guardado del entorno", "slug", slug, "err", err.Error())
	}
}
