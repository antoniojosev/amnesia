// Package prapi expone la pestaña PR de tarjetas e hilos: lista, detalle, log
// de un check, borrador para crear y las acciones sobre el PR (todo con gh).
package prapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/gh"
	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// Servicio es lo que la API usa de app.PRsGitHub.
type Servicio interface {
	Listar(ctx context.Context, o app.ObjetivoPR, fresco bool) ([]gh.Resumen, []string, error)
	Detalle(ctx context.Context, o app.ObjetivoPR, repo string, n int, fresco bool) (gh.Detalle, error)
	Log(ctx context.Context, o app.ObjetivoPR, repo string, n int, job int64) (app.LogCheck, error)
	Borrador(ctx context.Context, o app.ObjetivoPR, repo string) (app.BorradorPR, error)
	Crear(ctx context.Context, o app.ObjetivoPR, p app.PeticionCrearPR) (app.ResultadoPR, error)
	Accion(ctx context.Context, o app.ObjetivoPR, repo string, n int, a app.AccionPR) (app.ResultadoPR, error)
	Editar(ctx context.Context, o app.ObjetivoPR, repo string, n int, e app.EdicionPR) (app.ResultadoPR, error)
}

// CabeceraAvisos lleva en GET …/prs los avisos (JSON, codificado como en una
// URL) sin cambiar la forma de la respuesta, que es una lista.
const CabeceraAvisos = "X-Amnesia-Avisos"

// maxCuerpo es el tope del cuerpo de una petición de escritura.
const maxCuerpo = 256 << 10

// Bases de las rutas.
const (
	BaseTarjeta = "/api/tableros/{t}/tarjetas/{id}/prs"
	BaseHilo    = "/api/workspaces/{ws}/hilos/{id}/prs"
)

// Registrar monta, bajo BaseTarjeta y BaseHilo (mismas subrutas):
//
//   - GET   …/prs[?fresco=1][&avisos=1]           [{repo, numero, url, titulo, estado, head, base, actualizado, checks, decision}]
//     (con avisos=1: {prs, avisos}; si no, los avisos van en la cabecera X-Amnesia-Avisos)
//   - POST  …/prs                                  {repo, titulo, cuerpo, base, borrador} crea el PR (en tarjetas, un cuerpo vacío o {} es el refresco de siempre)
//   - POST  …/prs/refrescar                        (solo hilos; en tarjetas la monta httpapi) consulta ya
//   - GET   …/prs/borrador[?repo=]                 {repo, head, titulo, cuerpo, base, avisos}
//   - GET   …/prs/{repo}/{n}[?fresco=1]            detalle
//   - PATCH …/prs/{repo}/{n}                       {titulo?, cuerpo?, labels_poner?, labels_quitar?, revisores_poner?, asignados_poner?}
//   - GET   …/prs/{repo}/{n}/checks/{job}/log      {lineas, url, avisos}
//   - POST  …/prs/{repo}/{n}/{accion}              fusionar | listo | borrador | actualizar-rama | cerrar | reabrir | reejecutar | revision | comentar
//   - POST  …/prs/{repo}/{n}/hilos/{hilo}/responder|resolver
//
// Las escrituras (POST, PATCH) las hace solo una persona desde la interfaz de
// este equipo: un agente (X-Amnesia-Autor «agente:…») recibe 403, y también lo
// que llega de fuera de este equipo (ver local). Como toda la API, van detrás
// de proteger (Host local y Origin propio).
func Registrar(mux *http.ServeMux, s Servicio) {
	for _, b := range []struct {
		base string
		obj  func(*http.Request) app.ObjetivoPR
	}{
		{BaseTarjeta, objetivoTarjeta},
		{BaseHilo, objetivoHilo},
	} {
		h := &handlers{s: s, obj: b.obj}
		mux.HandleFunc("GET "+b.base, h.listar)
		mux.HandleFunc("GET "+b.base+"/borrador", h.borrador)
		mux.HandleFunc("GET "+b.base+"/{repo}/{n}", h.detalle)
		mux.HandleFunc("PATCH "+b.base+"/{repo}/{n}", h.editar)
		mux.HandleFunc("GET "+b.base+"/{repo}/{n}/checks/{job}/log", h.log)
		mux.HandleFunc("POST "+b.base+"/{repo}/{n}/{accion}", h.accion)
		mux.HandleFunc("POST "+b.base+"/{repo}/{n}/hilos/{hilo}/{op}", h.hiloRevision)
	}
	hh := &handlers{s: s, obj: objetivoHilo}
	mux.HandleFunc("POST "+BaseHilo, hh.crear)
	mux.HandleFunc("POST "+BaseHilo+"/refrescar", hh.refrescar)
}

// CrearEnTarjeta es el handler de POST BaseTarjeta con un cuerpo de creación
// (httpapi lo llama cuando el cuerpo no es el {} del refresco).
func CrearEnTarjeta(s Servicio) http.Handler {
	h := &handlers{s: s, obj: objetivoTarjeta}
	return http.HandlerFunc(h.crear)
}

// EsRefresco dice si el cuerpo de POST …/prs pide el refresco de siempre
// (vacío o {}) y no crear un PR. Devuelve el cuerpo leído para reponerlo.
func EsRefresco(w http.ResponseWriter, r *http.Request) (bool, []byte, error) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCuerpo))
	if err != nil {
		return false, nil, err
	}
	t := bytes.TrimSpace(b)
	if len(t) == 0 {
		return true, b, nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(t, &m) == nil && len(m) == 0 {
		return true, b, nil
	}
	return false, b, nil
}

func objetivoTarjeta(r *http.Request) app.ObjetivoPR {
	return app.ObjetivoPR{Tablero: r.PathValue("t"), Tarjeta: r.PathValue("id")}
}

func objetivoHilo(r *http.Request) app.ObjetivoPR {
	return app.ObjetivoPR{Workspace: r.PathValue("ws"), Hilo: r.PathValue("id")}
}

type handlers struct {
	s   Servicio
	obj func(*http.Request) app.ObjetivoPR
}

// ---- Lectura ----

func (h *handlers) listar(w http.ResponseWriter, r *http.Request) {
	prs, avisos, err := h.s.Listar(r.Context(), h.obj(r), r.URL.Query().Get("fresco") == "1")
	if err != nil {
		fallo(w, err)
		return
	}
	if prs == nil {
		prs = []gh.Resumen{}
	}
	if avisos == nil {
		avisos = []string{}
	}
	if r.URL.Query().Get("avisos") == "1" {
		escribir(w, http.StatusOK, map[string]any{"prs": prs, "avisos": avisos})
		return
	}
	if len(avisos) > 0 {
		b, _ := json.Marshal(avisos)
		w.Header().Set(CabeceraAvisos, url.QueryEscape(string(b)))
	}
	escribir(w, http.StatusOK, prs)
}

func (h *handlers) refrescar(w http.ResponseWriter, r *http.Request) {
	prs, avisos, err := h.s.Listar(r.Context(), h.obj(r), true)
	if err != nil {
		fallo(w, err)
		return
	}
	if prs == nil {
		prs = []gh.Resumen{}
	}
	if avisos == nil {
		avisos = []string{}
	}
	escribir(w, http.StatusOK, map[string]any{"ok": true, "prs": prs, "avisos": avisos})
}

func (h *handlers) borrador(w http.ResponseWriter, r *http.Request) {
	b, err := h.s.Borrador(r.Context(), h.obj(r), r.URL.Query().Get("repo"))
	if err != nil {
		fallo(w, err)
		return
	}
	escribir(w, http.StatusOK, b)
}

func numero(r *http.Request) (int, error) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n <= 0 {
		return 0, errors.New("número de PR inválido")
	}
	return n, nil
}

func (h *handlers) detalle(w http.ResponseWriter, r *http.Request) {
	n, err := numero(r)
	if err != nil {
		escribir(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	d, err := h.s.Detalle(r.Context(), h.obj(r), r.PathValue("repo"), n, r.URL.Query().Get("fresco") == "1")
	if err != nil {
		fallo(w, err)
		return
	}
	escribir(w, http.StatusOK, d)
}

func (h *handlers) log(w http.ResponseWriter, r *http.Request) {
	n, err := numero(r)
	if err != nil {
		escribir(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	job, err := strconv.ParseInt(r.PathValue("job"), 10, 64)
	if err != nil || job <= 0 {
		escribir(w, http.StatusBadRequest, map[string]string{"error": "job inválido"})
		return
	}
	l, err := h.s.Log(r.Context(), h.obj(r), r.PathValue("repo"), n, job)
	if err != nil {
		fallo(w, err)
		return
	}
	escribir(w, http.StatusOK, l)
}

// ---- Escritura ----

// Cuerpos de las acciones (campos desconocidos = 400).
type (
	cuerpoFusionar struct {
		Metodo       string `json:"metodo"`
		BorrarRama   bool   `json:"borrar_rama"`
		Auto         bool   `json:"auto"`
		CancelarAuto bool   `json:"cancelar_auto"`
	}
	cuerpoReejecutar struct {
		SoloFallidos bool  `json:"solo_fallidos"`
		RunID        int64 `json:"run_id"`
	}
	cuerpoRevision struct {
		Evento string `json:"evento"`
		Cuerpo string `json:"cuerpo"`
	}
	cuerpoTexto struct {
		Cuerpo string `json:"cuerpo"`
	}
	cuerpoResolver struct {
		Resuelto *bool `json:"resuelto"`
	}
	vacio struct{}
)

// permitido niega las escrituras de un agente y las que no nacen en este equipo.
func permitido(w http.ResponseWriter, r *http.Request) bool {
	if strings.HasPrefix(strings.TrimSpace(r.Header.Get("X-Amnesia-Autor")), "agente:") {
		escribir(w, http.StatusForbidden, map[string]string{"error": "un agente no actúa sobre los PRs: lo hace la persona desde la interfaz"})
		return false
	}
	if !local(r) {
		escribir(w, http.StatusForbidden, map[string]string{"error": "las acciones sobre PRs solo se hacen desde la interfaz de este equipo"})
		return false
	}
	return true
}

// local: la petición nace en este equipo. Llega por loopback y, si la reenvía el
// proxy de otro daemon (/h/{host}/…, que también escucha en loopback), todos los
// saltos anotados en X-Forwarded-For son loopback. Lo que viene de la red (con
// permitir_red) no pasa, ni directo ni reenviado.
func local(r *http.Request) bool {
	if r.Header.Get("Forwarded") != "" {
		return false
	}
	if !loopback(r.RemoteAddr, true) {
		return false
	}
	for _, v := range r.Header.Values("X-Forwarded-For") {
		for _, ip := range strings.Split(v, ",") {
			if !loopback(strings.TrimSpace(ip), false) {
				return false
			}
		}
	}
	return true
}

func loopback(s string, conPuerto bool) bool {
	if conPuerto {
		h, _, err := net.SplitHostPort(s)
		if err != nil {
			return false
		}
		s = h
	}
	ip := net.ParseIP(strings.Trim(s, "[]"))
	return ip != nil && ip.IsLoopback()
}

func leer(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCuerpo))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		var grande *http.MaxBytesError
		if errors.As(err, &grande) {
			escribir(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "cuerpo demasiado grande"})
			return false
		}
		escribir(w, http.StatusBadRequest, map[string]string{"error": "JSON inválido: " + err.Error()})
		return false
	}
	return true
}

// plazoEscritura: gh pr create/merge pueden tardar.
const plazoEscritura = 2 * time.Minute

func (h *handlers) crear(w http.ResponseWriter, r *http.Request) {
	// Un cuerpo vacío o {} en un hilo es el refresco (en una tarjeta lo atiende httpapi).
	ref, cuerpo, err := EsRefresco(w, r)
	if err != nil {
		escribir(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "cuerpo demasiado grande"})
		return
	}
	if ref {
		h.refrescar(w, r)
		return
	}
	if !permitido(w, r) {
		return
	}
	var p app.PeticionCrearPR
	dec := json.NewDecoder(bytes.NewReader(cuerpo))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		escribir(w, http.StatusBadRequest, map[string]string{"error": "JSON inválido: " + err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), plazoEscritura)
	defer cancel()
	res, err := h.s.Crear(ctx, h.obj(r), p)
	responderEscritura(w, res, err, http.StatusCreated)
}

func (h *handlers) accion(w http.ResponseWriter, r *http.Request) {
	if !permitido(w, r) {
		return
	}
	n, err := numero(r)
	if err != nil {
		escribir(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	a := app.AccionPR{Tipo: r.PathValue("accion")}
	switch a.Tipo {
	case gh.OpFusionar:
		var c cuerpoFusionar
		if !leer(w, r, &c) {
			return
		}
		a.Metodo, a.BorrarRama, a.Auto, a.CancelarAuto = c.Metodo, c.BorrarRama, c.Auto, c.CancelarAuto
	case gh.OpReejecutar:
		var c cuerpoReejecutar
		if !leer(w, r, &c) {
			return
		}
		a.SoloFallidos, a.RunID = c.SoloFallidos, c.RunID
	case gh.OpRevision:
		var c cuerpoRevision
		if !leer(w, r, &c) {
			return
		}
		a.Evento, a.Cuerpo = c.Evento, c.Cuerpo
	case gh.OpComentar:
		var c cuerpoTexto
		if !leer(w, r, &c) {
			return
		}
		a.Cuerpo = c.Cuerpo
	case gh.OpListo, gh.OpBorrador, gh.OpActualizarRama, gh.OpCerrar, gh.OpReabrir:
		var c vacio
		if !leer(w, r, &c) {
			return
		}
	default:
		escribir(w, http.StatusNotFound, map[string]string{"error": "acción desconocida: " + a.Tipo})
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), plazoEscritura)
	defer cancel()
	res, err := h.s.Accion(ctx, h.obj(r), r.PathValue("repo"), n, a)
	responderEscritura(w, res, err, http.StatusOK)
}

func (h *handlers) hiloRevision(w http.ResponseWriter, r *http.Request) {
	if !permitido(w, r) {
		return
	}
	n, err := numero(r)
	if err != nil {
		escribir(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	a := app.AccionPR{Hilo: r.PathValue("hilo")}
	switch r.PathValue("op") {
	case "responder":
		var c cuerpoTexto
		if !leer(w, r, &c) {
			return
		}
		a.Tipo, a.Cuerpo = gh.OpResponder, c.Cuerpo
	case "resolver":
		var c cuerpoResolver
		if !leer(w, r, &c) {
			return
		}
		if c.Resuelto == nil {
			escribir(w, http.StatusBadRequest, map[string]string{"error": "falta resuelto (true o false)"})
			return
		}
		a.Tipo, a.Resuelto = gh.OpResolver, *c.Resuelto
	default:
		escribir(w, http.StatusNotFound, map[string]string{"error": "acción desconocida: " + r.PathValue("op")})
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), plazoEscritura)
	defer cancel()
	res, err := h.s.Accion(ctx, h.obj(r), r.PathValue("repo"), n, a)
	responderEscritura(w, res, err, http.StatusOK)
}

func (h *handlers) editar(w http.ResponseWriter, r *http.Request) {
	if !permitido(w, r) {
		return
	}
	n, err := numero(r)
	if err != nil {
		escribir(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	var e app.EdicionPR
	if !leer(w, r, &e) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), plazoEscritura)
	defer cancel()
	res, err := h.s.Editar(ctx, h.obj(r), r.PathValue("repo"), n, e)
	responderEscritura(w, res, err, http.StatusOK)
}

// responderEscritura: el detalle al día si se pudo releer; si no, {ok, avisos}.
func responderEscritura(w http.ResponseWriter, res app.ResultadoPR, err error, ok int) {
	if err != nil {
		fallo(w, err)
		return
	}
	if res.Detalle != nil {
		escribir(w, ok, res.Detalle)
		return
	}
	if res.Avisos == nil {
		res.Avisos = []string{}
	}
	escribir(w, ok, res)
}

// ---- Errores ----

func codigo(err error) int {
	switch {
	case errors.Is(err, app.ErrPRInvalido), errors.Is(err, domain.ErrMemoriaInvalida):
		return http.StatusBadRequest
	case errors.Is(err, app.ErrPRNoExiste), errors.Is(err, app.ErrSinWorkspace), errors.Is(err, app.ErrWorkspaceDesconocido),
		errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, hub.ErrTableroNoExiste), errors.Is(err, memstore.ErrNoEncontrado):
		return http.StatusNotFound
	case errors.Is(err, app.ErrPRConflicto):
		return http.StatusConflict
	case errors.Is(err, app.ErrPRRechazo):
		return http.StatusUnprocessableEntity
	case errors.Is(err, app.ErrSinMemoria):
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}

func fallo(w http.ResponseWriter, err error) {
	escribir(w, codigo(err), map[string]string{"error": err.Error()})
}

func escribir(w http.ResponseWriter, estado int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(estado)
	_ = json.NewEncoder(w).Encode(v)
}
