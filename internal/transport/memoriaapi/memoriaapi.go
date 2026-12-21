// Package memoriaapi expone la bitácora de memoria de un workspace por HTTP:
// buscar y listar observaciones, escribir una a mano, archivar o restaurar y
// ver los temas con sus cadenas de reemplazo. Todo va en el mux del daemon, así
// que queda detrás de proteger (Host local y Origin propio en lo que escribe)
// como el resto de la API.
package memoriaapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/engram"
	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
)

// Resultado es una fila de GET .../memoria: la observación y, si se buscó por
// texto, su relevancia (bm25: más negativo = más relevante).
type Resultado struct {
	domain.Observacion
	Rank float64 `json:"rank,omitempty"`
}

// PeticionObservacion es el cuerpo de POST .../memoria. Solo el título es
// obligatorio; el tipo por omisión es «nota». El autor es siempre la persona.
type PeticionObservacion struct {
	Tipo     domain.TipoObs `json:"tipo,omitempty"`
	Titulo   string         `json:"titulo"`
	Texto    string         `json:"texto,omitempty"`
	Tema     string         `json:"tema,omitempty"`
	Repo     string         `json:"repo,omitempty"`
	Hilo     string         `json:"hilo,omitempty"`
	Tarjeta  string         `json:"tarjeta,omitempty"`
	Archivos []string       `json:"archivos,omitempty"`
}

// PeticionEstado es el cuerpo de PATCH .../memoria/{id}.
type PeticionEstado struct {
	Estado domain.EstadoObs `json:"estado"`
}

// RespuestaObservacion es lo que devuelve POST .../memoria.
type RespuestaObservacion struct {
	Observacion  domain.Observacion `json:"observacion"`
	Reemplazadas []string           `json:"reemplazadas,omitempty"`
	// Reflejada: se copió también a la bitácora de la tarjeta.
	Reflejada bool `json:"reflejada,omitempty"`
	// AvisoReflejo: la observación quedó en la memoria pero no se pudo copiar a la tarjeta.
	AvisoReflejo string `json:"aviso_reflejo,omitempty"`
}

const maxCuerpo = 256 << 10

// PeticionImportEngram es el cuerpo de POST /api/memoria/importar/engram:
// el export de `engram export` tal cual y a dónde va cada proyecto.
type PeticionImportEngram struct {
	// Mapa asigna cada proyecto de engram a un workspace (y repo) de este host.
	// La clave vacía es «sin proyecto». Lo que no cubre no se importa.
	Mapa map[string]memoria.DestinoEngram `json:"mapa"`
	// Simular calcula el informe sin escribir nada.
	Simular bool `json:"simular,omitempty"`
	// Exportacion es el contenido del archivo de `engram export`.
	Exportacion json.RawMessage `json:"exportacion"`
}

// maxCuerpoImport admite el export más grande que se lee (engram.MaxArchivo) y el sobre.
const maxCuerpoImport = engram.MaxArchivo + 1<<20

// Registrar monta:
//   - GET   /api/workspaces/{ws}/memoria?q&tipo&repo&tema&hilo&tarjeta&sesion&estado&desde&hasta&limite
//     busca (con q, por relevancia) o lista (sin q, lo más reciente primero).
//     tipo y estado admiten varios valores separados por coma. desde y hasta son
//     AAAA-MM-DD o RFC 3339 (hasta con solo fecha incluye ese día entero).
//   - POST  /api/workspaces/{ws}/memoria          escribe una observación (autor «persona»)
//   - PATCH /api/workspaces/{ws}/memoria/{id}     {"estado":"archivada"|"vigente"}
//   - GET   /api/workspaces/{ws}/memoria/temas    temas y cadenas de reemplazo (v1 → v2)
//   - GET   /api/workspaces/{ws}/memoria/paquete?sesion=  previsualiza el paquete de arranque de
//     una sesión (sin anotar nada como enviado). Sin sesion, para una nueva: repo, hilo y tarjeta.
//   - GET   /api/workspaces/{ws}/memoria/config   por_mensaje, paquete_chars y commits (con los defectos aplicados)
//   - PUT   /api/workspaces/{ws}/memoria/config   los reemplaza; lo omitido toma el valor del bloque
//     `memoria:` del yaml del workspace (para el modo de commits, también el `commits:` de la raíz, ver
//     workspace.Workspace.ConfigMemoria) y, si tampoco está ahí, el defecto de amnesia
//   - GET   /api/workspaces/{ws}/memoria/contexto-uso?desde=  qué bloques de contexto (entorno, terminales,
//     relevo, memoria) se entregaron a las sesiones del workspace y cuáles usaron: {workspace, desde, bloques}.
//     desde es una duración hacia atrás (24h, 7d), AAAA-MM-DD o RFC 3339; por omisión, los últimos 7 días.
//   - POST  /api/memoria/importar/engram          importa un export de engram (PeticionImportEngram) y
//     devuelve el informe (memoria.InformeEngram): cuántas por tipo y cuántas sin mapeo. Es idempotente.
//   - los hilos (hilos.go): /api/workspaces/{ws}/hilos y lo que cuelga de ella, y
//     /api/workspaces/{ws}/sesiones/{id}/hilo|tarjeta
//   - el relevo (relevo.go): armar la hoja de un hilo o una tarjeta y seguir con otro agente
func Registrar(mux *http.ServeMux, tr *app.Trabajo, persona string) {
	registrarHilos(mux, tr, persona)
	registrarRelevo(mux, tr, persona)
	mux.HandleFunc("POST /api/memoria/importar/engram", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionImportEngram
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCuerpoImport)).Decode(&p); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido: " + err.Error()})
			return
		}
		exp, err := engram.Leer(bytes.NewReader(p.Exportacion))
		if err != nil {
			responderError(w, err)
			return
		}
		inf, err := tr.ImportarEngram(r.Context(), exp, p.Mapa, p.Simular)
		if err != nil {
			responderError(w, err)
			return
		}
		responder(w, http.StatusOK, inf)
	})
	mux.HandleFunc("GET /api/workspaces/{ws}/memoria", func(w http.ResponseWriter, r *http.Request) {
		c, err := consultaDe(r)
		if err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		rs, err := tr.BuscarMemoria(r.Context(), r.PathValue("ws"), c)
		if err != nil {
			responderError(w, err)
			return
		}
		out := make([]Resultado, 0, len(rs))
		for _, x := range rs {
			out = append(out, Resultado{Observacion: x.Observacion, Rank: x.Rank})
		}
		responder(w, http.StatusOK, out)
	})
	mux.HandleFunc("POST /api/workspaces/{ws}/memoria", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionObservacion
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCuerpo)).Decode(&p); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		res, err := tr.Observar(r.Context(), app.PeticionObservacion{
			Workspace: r.PathValue("ws"), Tipo: p.Tipo, Titulo: p.Titulo, Texto: p.Texto, Tema: p.Tema, Repo: p.Repo,
			Hilo: p.Hilo, Tarjeta: p.Tarjeta, Archivos: p.Archivos, Autor: autor(r, persona),
		})
		if err != nil {
			responderError(w, err)
			return
		}
		out := RespuestaObservacion{Observacion: res.Observacion, Reemplazadas: res.Reemplazadas, Reflejada: res.Reflejada}
		if res.ErrReflejo != nil {
			out.AvisoReflejo = res.ErrReflejo.Error()
		}
		responder(w, http.StatusCreated, out)
	})
	mux.HandleFunc("PATCH /api/workspaces/{ws}/memoria/{id}", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionEstado
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&p); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		o, err := tr.EstadoObservacion(r.Context(), r.PathValue("ws"), r.PathValue("id"), p.Estado)
		if err != nil {
			responderError(w, err)
			return
		}
		responder(w, http.StatusOK, o)
	})
	mux.HandleFunc("GET /api/workspaces/{ws}/memoria/temas", func(w http.ResponseWriter, r *http.Request) {
		ts, err := tr.TemasMemoria(r.Context(), r.PathValue("ws"))
		if err != nil {
			responderError(w, err)
			return
		}
		if ts == nil {
			ts = []memoria.TemaVista{}
		}
		responder(w, http.StatusOK, ts)
	})
	mux.HandleFunc("GET /api/workspaces/{ws}/memoria/paquete", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		p, err := tr.PaqueteMemoria(r.Context(), r.PathValue("ws"), app.PeticionPaquete{
			Sesion: q.Get("sesion"), Repo: q.Get("repo"), Hilo: q.Get("hilo"), Tarjeta: q.Get("tarjeta"),
		})
		if err != nil {
			responderError(w, err)
			return
		}
		if p.Secciones == nil {
			p.Secciones = []memoria.SeccionPaquete{}
		}
		if p.Observaciones == nil {
			p.Observaciones = []string{}
		}
		responder(w, http.StatusOK, p)
	})
	mux.HandleFunc("GET /api/workspaces/{ws}/memoria/contexto-uso", func(w http.ResponseWriter, r *http.Request) {
		desde, err := desdeUso(r.URL.Query().Get("desde"), time.Now())
		if err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		u, err := tr.UsoDeContexto(r.Context(), r.PathValue("ws"), desde)
		if err != nil {
			responderError(w, err)
			return
		}
		responder(w, http.StatusOK, u)
	})
	mux.HandleFunc("GET /api/workspaces/{ws}/memoria/config", func(w http.ResponseWriter, r *http.Request) {
		c, err := tr.ConfigMemoria(r.Context(), r.PathValue("ws"))
		if err != nil {
			responderError(w, err)
			return
		}
		responder(w, http.StatusOK, c)
	})
	mux.HandleFunc("PUT /api/workspaces/{ws}/memoria/config", func(w http.ResponseWriter, r *http.Request) {
		var c domain.ConfigMemoria
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
		dec.DisallowUnknownFields() // un campo mal escrito no se ignora en silencio
		if err := dec.Decode(&c); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido: " + err.Error()})
			return
		}
		out, err := tr.GuardarConfigMemoria(r.Context(), r.PathValue("ws"), c)
		if err != nil {
			responderError(w, err)
			return
		}
		responder(w, http.StatusOK, out)
	})
}

func consultaDe(r *http.Request) (app.ConsultaMemoria, error) {
	q := r.URL.Query()
	c := app.ConsultaMemoria{
		Q: q.Get("q"), Repo: q.Get("repo"), Tema: q.Get("tema"), Hilo: q.Get("hilo"), Tarjeta: q.Get("tarjeta"), Sesion: q.Get("sesion"),
	}
	for _, t := range lista(q.Get("tipo")) {
		c.Tipos = append(c.Tipos, domain.TipoObs(t))
	}
	for _, e := range lista(q.Get("estado")) {
		c.Estados = append(c.Estados, domain.EstadoObs(e))
	}
	var err error
	if c.Desde, err = fecha(q.Get("desde"), false); err != nil {
		return c, err
	}
	if c.Hasta, err = fecha(q.Get("hasta"), true); err != nil {
		return c, err
	}
	if l := q.Get("limite"); l != "" {
		if c.Limite, err = strconv.Atoi(l); err != nil || c.Limite < 0 {
			return c, errors.New("limite debe ser un entero positivo")
		}
	}
	return c, nil
}

func lista(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// fecha lee AAAA-MM-DD o RFC 3339 en UTC. Una fecha sin hora como límite
// superior abarca el día entero.
func fecha(s string, finDeDia bool) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, errors.New("fecha " + strconv.Quote(s) + " no válida: usa AAAA-MM-DD o RFC 3339")
	}
	if finDeDia {
		t = t.Add(24*time.Hour - time.Millisecond)
	}
	return t, nil
}

// desdePorDefectoUso es hasta dónde mira atrás el uso del contexto si no se dice.
const desdePorDefectoUso = 7 * 24 * time.Hour

// desdeUso lee el «desde» del uso del contexto: una duración hacia atrás (24h,
// 7d), AAAA-MM-DD o RFC 3339. Vacío = los últimos 7 días.
func desdeUso(s string, ahora time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return ahora.Add(-desdePorDefectoUso), nil
	}
	if dias, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.Atoi(dias); err == nil && n >= 0 && n <= 3650 {
			return ahora.Add(-time.Duration(n) * 24 * time.Hour), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return ahora.Add(-d), nil
	}
	t, err := fecha(s, false)
	if err != nil {
		return time.Time{}, errors.New("«desde» debe ser una duración hacia atrás (24h, 7d), AAAA-MM-DD o RFC 3339")
	}
	return t, nil
}

func autor(r *http.Request, persona string) domain.Autor {
	if v := r.Header.Get("X-Amnesia-Autor"); strings.HasPrefix(v, "persona:") {
		return domain.Autor{Tipo: domain.AutorPersona, ID: strings.TrimPrefix(v, "persona:")}
	}
	return domain.Autor{Tipo: domain.AutorPersona, ID: persona}
}

func responderError(w http.ResponseWriter, err error) {
	codigo := http.StatusInternalServerError
	switch {
	case errors.Is(err, app.ErrWorkspaceDesconocido), errors.Is(err, memstore.ErrNoEncontrado), errors.Is(err, domain.ErrTarjetaNoExiste):
		codigo = http.StatusNotFound
	case errors.Is(err, app.ErrPeticionMemoria), errors.Is(err, domain.ErrMemoriaInvalida), errors.Is(err, memstore.ErrWorkspaceInvalido),
		errors.Is(err, engram.ErrFormato), errors.Is(err, memoria.ErrMapaEngram):
		codigo = http.StatusBadRequest
	case errors.Is(err, memoria.ErrHiloCerrado), errors.Is(err, memoria.ErrHiloDuplicado), errors.Is(err, memoria.ErrYaEsTarjeta):
		codigo = http.StatusConflict
	case errors.Is(err, app.ErrSinMemoria):
		codigo = http.StatusServiceUnavailable
	}
	responder(w, codigo, map[string]string{"error": err.Error()})
}

func responder(w http.ResponseWriter, codigo int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(v)
}
