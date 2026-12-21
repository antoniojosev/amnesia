// Package httpapi expone el hub y los casos de uso de tarjetas por HTTP + WebSocket.
// Es un transporte delgado: decodifica, llama a app.Servicio y traduce errores.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/diffstat"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/transport/prapi"
)

// CabeceraAutor lleva quién actúa: `persona:<persona>` (p. ej. `persona:ana`) o `agente:<session_id>:<persona>`.
//
// SEGURIDAD: en el hub local (daemon en loopback) se confía en esta cabecera tal
// cual, porque cualquier proceso que llegue ahí ya es del usuario. En el hub
// remoto (F4) el autor saldrá del token autenticado y esta cabecera se ignorará.
const CabeceraAutor = "X-Amnesia-Autor"

// MaxCuerpo es el límite del cuerpo de las peticiones.
const MaxCuerpo = 1 << 20

// Dependencias son lo que necesita el transporte.
type Dependencias struct {
	Servicio *app.Servicio
	Hub      *hub.Hub
	// Tableros lista los ids de tableros existentes (el hub no expone el listado).
	Tableros func() []string
	// Persona es el autor por defecto cuando falta la cabecera (puede ir vacía).
	Persona string
	// PersonaPorDefecto: nadie la eligió (ni config, ni bandera, ni entorno); es el
	// usuario del sistema. La interfaz ofrece entonces el onboarding («¿cómo te llamas?»).
	PersonaPorDefecto bool
	// Host es el nombre de este host: solo se mide el diff de worktrees "<host>:<ruta>".
	Host string
	// Diff da el último diff cacheado de un worktree (nunca bloquea; ok=false si se desconoce).
	Diff func(worktree, base string) (diffstat.Stat, bool)
	// Puertos devuelve el puerto reservado por tarjeta (nil = sin datos).
	Puertos func() map[string]int
	// Hijas da las subtareas de una tarjeta con lo que este daemon sabe en vivo de
	// ellas: estado del agente, sensor de su terminal y archivos que tocan (nil =
	// solo lo que dice el tablero, sin datos en vivo).
	Hijas func(tablero, padre string) ([]app.Hija, error)
	// PRs detecta los pull requests de las tarjetas (nil = sin detección: la
	// ruta de refresco no existe y ver una tarjeta no pregunta nada).
	PRs DetectorPRs
	// CrearPR atiende POST …/prs cuando el cuerpo no es el {} del refresco
	// (prapi.CrearEnTarjeta). nil = ese POST solo refresca.
	CrearPR http.Handler
	// EstadoPR da lo último que se sabe del PR de una tarjeta, sin consultar
	// GitHub (nil = las tarjetas salen sin pr_estado).
	EstadoPR func(tablero, id string) *app.EstadoPR
	// AvisosPR avisa cuando cambia el pr_estado de alguna tarjeta del tablero: el
	// WebSocket del tablero lo manda como {"tipo":"pr_estado"} para que quien
	// sigue el tablero (el orquestador) relea la lista. nil = sin esos avisos.
	AvisosPR func(tablero string) (<-chan struct{}, func())
}

// DetectorPRs es lo que el transporte usa de app.DetectorPRs.
type DetectorPRs interface {
	// Pedir lanza la detección en segundo plano, con tope; nunca bloquea.
	Pedir(tablero string, tj domain.Tarjeta)
	Refrescar(ctx context.Context, tablero, id string) (app.ResultadoPRs, error)
}

// ---- DTOs compartidos con el cliente ----

// TableroResumen es un elemento de GET /api/tableros.
type TableroResumen struct {
	ID      string `json:"id"`
	Nombre  string `json:"nombre"`
	Prefijo string `json:"prefijo"`
	Cursor  uint64 `json:"cursor"`
}

// TableroDetalle es la definición del tablero más su cursor.
type TableroDetalle struct {
	domain.Tablero
	Cursor uint64 `json:"cursor"`
}

// NuevoTableroReq es el cuerpo de POST /api/tableros.
type NuevoTableroReq struct {
	ID       string   `json:"id"`
	Prefijo  string   `json:"prefijo"`
	Nombre   string   `json:"nombre"`
	Personas []string `json:"personas"`
}

// TarjetaResumen es un elemento de la lista de tarjetas.
type TarjetaResumen struct {
	ID                 string             `json:"id"`
	Titulo             string             `json:"titulo"`
	Estado             string             `json:"estado"`
	Responsable        string             `json:"responsable,omitempty"`
	Bloqueada          bool               `json:"bloqueada"`
	Tipo               domain.TipoTarjeta `json:"tipo"`
	Actualizada        time.Time          `json:"actualizada"`
	SpecVersion        int                `json:"spec_version"`
	CasillasPendientes int                `json:"casillas_pendientes"`
	CasillasTotal      int                `json:"casillas_total"`
	Prioridad          string             `json:"prioridad,omitempty"`
	Etiquetas          []string           `json:"etiquetas,omitempty"`
	Repo               string             `json:"repo,omitempty"` // el último repo de la tarjeta
	Rama               string             `json:"rama,omitempty"`
	Base               string             `json:"base,omitempty"`
	Puerto             int                `json:"puerto"` // reservado para la tarjeta; 0 = ninguno
	// Padre es la tarjeta madre si esta es una subtarea; Hijas cuenta las suyas y
	// HijasHechas las que ya están en una columna de rol hecho.
	Padre       string         `json:"padre,omitempty"`
	Grupo       *domain.Grupo  `json:"grupo,omitempty"`
	Hijas       int            `json:"hijas,omitempty"`
	HijasHechas int            `json:"hijas_hechas,omitempty"`
	Diff        *diffstat.Stat `json:"diff"` // null si no hay worktree aquí o aún no se midió
	// PREstado es lo último que se sabe del PR de la rama (número, estado, checks
	// y revisión); ausente si no se consultó o no hay.
	PREstado *app.EstadoPR `json:"pr_estado,omitempty"`
}

// NuevaTarjetaReq es el cuerpo de POST .../tarjetas.
type NuevaTarjetaReq struct {
	ID          string             `json:"id,omitempty"`
	Titulo      string             `json:"titulo"`
	Tipo        domain.TipoTarjeta `json:"tipo,omitempty"`
	Estado      string             `json:"estado,omitempty"`
	Responsable string             `json:"responsable,omitempty"`
	Prioridad   string             `json:"prioridad,omitempty"`
	Etiquetas   []string           `json:"etiquetas,omitempty"`
	Origen      domain.Origen      `json:"origen"`
	Spec        string             `json:"spec,omitempty"`
	Motivo      string             `json:"motivo,omitempty"`
	// Padre crea la tarjeta como subtarea de otra del mismo tablero.
	Padre string `json:"padre,omitempty"`
	// Grupo la mete en un cambio entre workspaces (ver domain.Grupo).
	Grupo *domain.Grupo `json:"grupo,omitempty"`
}

// Cuerpos de las acciones.
type (
	SpecReq struct {
		Texto  string        `json:"texto"`
		Origen domain.Origen `json:"origen"`
		Motivo string        `json:"motivo,omitempty"`
	}
	MotivoReq struct {
		Version int    `json:"version"`
		Motivo  string `json:"motivo"`
	}
	MoverReq struct {
		A string `json:"a"`
	}
	TextoReq struct {
		Texto string `json:"texto"`
	}
	DecisionReq struct {
		Que          string   `json:"que"`
		PorQue       string   `json:"por_que"`
		Alternativas []string `json:"alternativas,omitempty"`
	}
	CasillaReq struct {
		Indice int   `json:"indice"`
		Valor  *bool `json:"valor,omitempty"` // por defecto true
	}
	BloquearReq struct {
		Valor   *bool    `json:"valor,omitempty"` // por defecto true
		EsperaA []string `json:"espera_a,omitempty"`
	}
	// SubtareaReq es el cuerpo de POST .../tarjetas/{id}/subtareas: una tarjeta hija
	// de {id}, con su spec opcional (Qué y «Hecho cuando»).
	SubtareaReq struct {
		Titulo string `json:"titulo"`
		Spec   string `json:"spec,omitempty"`
	}
	// PadreReq es el cuerpo de la acción «padre»: la madre de la tarjeta (vacío =
	// deja de ser subtarea).
	PadreReq struct {
		Padre string `json:"padre"`
	}
	// GrupoReq es el cuerpo de la acción «grupo» (id vacío = sale del grupo).
	GrupoReq struct {
		ID     string `json:"id"`
		Titulo string `json:"titulo,omitempty"`
	}
	CampoReq struct {
		Campo string          `json:"campo"`
		Valor json.RawMessage `json:"valor"`
	}
)

// SpecResultado es el resultado de pegar una spec.
type SpecResultado struct {
	Version  int  `json:"version"`
	Cambio   bool `json:"cambio"`
	Anadidas int  `json:"anadidas"`
	Quitadas int  `json:"quitadas"`
}

// Respuesta de las acciones sobre una tarjeta.
type Respuesta struct {
	OK     bool           `json:"ok"`
	Avisos []domain.Aviso `json:"avisos"`
	Spec   *SpecResultado `json:"spec,omitempty"`
}

// ErrorCuerpo es el cuerpo de toda respuesta de error.
type ErrorCuerpo struct {
	Error string `json:"error"`
}

// Registrar añade las rutas /api al mux.
func Registrar(mux *http.ServeMux, d Dependencias) {
	a := &api{d}
	// Quién usa este daemon: la interfaz lo necesita para filtrar «mías».
	mux.HandleFunc("GET /api/yo", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"persona": a.Persona, "host": a.Host, "persona_por_defecto": a.PersonaPorDefecto})
	})
	mux.HandleFunc("GET /api/tableros", a.listarTableros)
	mux.HandleFunc("POST /api/tableros", a.crearTablero)
	mux.HandleFunc("GET /api/tableros/{t}", a.verTablero)
	mux.HandleFunc("GET /api/tableros/{t}/tarjetas", a.listarTarjetas)
	mux.HandleFunc("GET /api/tableros/{t}/tarjetas/{id}", a.verTarjeta)
	mux.HandleFunc("GET /api/tableros/{t}/tarjetas/{id}/resultado", a.resultado)
	mux.HandleFunc("POST /api/tableros/{t}/tarjetas", a.crearTarjeta)
	mux.HandleFunc("POST /api/tableros/{t}/tarjetas/{id}/subtareas", a.crearSubtarea)
	if d.PRs != nil {
		// Refresco explícito de PRs y despliegue: consulta ya, sin tope. POST …/prs
		// con un cuerpo que no sea {} crea un PR (CrearPR).
		mux.HandleFunc("POST /api/tableros/{t}/tarjetas/{id}/prs", a.refrescarPRs)
		mux.HandleFunc("POST /api/tableros/{t}/tarjetas/{id}/prs/refrescar", a.refrescarPRs)
	}
	mux.HandleFunc("POST /api/tableros/{t}/tarjetas/{id}/{accion}", a.accion)
	mux.HandleFunc("GET /api/tableros/{t}/ws", a.ws)
}

type api struct{ Dependencias }

// ---- Autor ----

func (a *api) autor(r *http.Request) (domain.Autor, error) {
	v := strings.TrimSpace(r.Header.Get(CabeceraAutor))
	if v == "" {
		if a.Persona == "" {
			return domain.Autor{}, fmt.Errorf("falta la cabecera %s y el daemon no tiene persona por defecto", CabeceraAutor)
		}
		return domain.Autor{Tipo: domain.AutorPersona, ID: a.Persona}, nil
	}
	partes := strings.Split(v, ":")
	switch {
	case len(partes) == 2 && partes[0] == "persona" && partes[1] != "":
		return domain.Autor{Tipo: domain.AutorPersona, ID: partes[1]}, nil
	case len(partes) == 3 && partes[0] == "agente" && partes[1] != "" && partes[2] != "":
		return domain.Autor{Tipo: domain.AutorAgente, ID: partes[1], Persona: partes[2]}, nil
	}
	return domain.Autor{}, fmt.Errorf("%s inválida: usa persona:<id> o agente:<session_id>:<persona>", CabeceraAutor)
}

// ---- Tableros ----

func (a *api) listarTableros(w http.ResponseWriter, _ *http.Request) {
	ids := append([]string(nil), a.Tableros()...)
	sort.Strings(ids)
	out := make([]TableroResumen, 0, len(ids))
	for _, id := range ids {
		def, cur, err := a.Hub.Tablero(id)
		if err != nil {
			continue
		}
		out = append(out, TableroResumen{ID: def.ID, Nombre: def.Nombre, Prefijo: def.Prefijo, Cursor: cur})
	}
	escribir(w, http.StatusOK, out)
}

func (a *api) crearTablero(w http.ResponseWriter, r *http.Request) {
	autor, err := a.autor(r)
	if err != nil {
		fallo(w, errEntrada(err))
		return
	}
	var req NuevoTableroReq
	if err := leer(w, r, &req); err != nil {
		fallo(w, err)
		return
	}
	prueba := domain.Tablero{ID: req.ID, Prefijo: strings.ToUpper(req.Prefijo), Nombre: req.Nombre, Columnas: domain.ColumnasBase(), Personas: req.Personas}
	if err := prueba.Validar(); err != nil {
		fallo(w, errEntrada(err))
		return
	}
	def, err := a.Servicio.NuevoTablero(r.Context(), req.ID, req.Prefijo, req.Nombre, req.Personas, autor)
	if err != nil {
		fallo(w, err)
		return
	}
	_, cur, _ := a.Hub.Tablero(def.ID)
	escribir(w, http.StatusCreated, TableroDetalle{Tablero: def, Cursor: cur})
}

func (a *api) verTablero(w http.ResponseWriter, r *http.Request) {
	def, cur, err := a.Hub.Tablero(r.PathValue("t"))
	if err != nil {
		fallo(w, err)
		return
	}
	escribir(w, http.StatusOK, TableroDetalle{Tablero: def, Cursor: cur})
}

// ---- Tarjetas ----

func (a *api) listarTarjetas(w http.ResponseWriter, r *http.Request) {
	ts, err := a.Servicio.Tarjetas(r.PathValue("t"))
	if err != nil {
		fallo(w, err)
		return
	}
	var puertos map[string]int
	if a.Puertos != nil {
		puertos = a.Puertos()
	}
	tab, _ := a.Servicio.Tablero(r.PathValue("t")) // sin tablero no hay columnas de hecho: nada cuenta como hecha
	hijas, hechas := map[string]int{}, map[string]int{}
	for _, t := range ts {
		if t.Padre == "" {
			continue
		}
		hijas[t.Padre]++
		if c, ok := tab.Columna(t.Estado); ok && c.Rol == domain.RolHecho {
			hechas[t.Padre]++
		}
	}
	tabID := r.PathValue("t")
	out := make([]TarjetaResumen, 0, len(ts))
	for _, t := range ts {
		r := TarjetaResumen{
			ID: t.ID, Titulo: t.Titulo, Estado: t.Estado, Responsable: t.Responsable,
			Bloqueada: t.Bloqueada, Tipo: t.Tipo, Actualizada: t.Actualizada,
			SpecVersion: len(t.Spec), CasillasPendientes: t.CasillasPendientes(),
			Prioridad: t.Prioridad, Etiquetas: t.Etiquetas, Puerto: puertos[t.ID],
			Padre: t.Padre, Grupo: t.Grupo, Hijas: hijas[t.ID], HijasHechas: hechas[t.ID],
		}
		if a.EstadoPR != nil {
			r.PREstado = a.EstadoPR(tabID, t.ID)
		}
		if s, ok := t.SpecVigente(); ok {
			r.CasillasTotal = len(s.HechoCuando)
		}
		if n := len(t.Repos); n > 0 {
			rt := t.Repos[n-1]
			r.Repo, r.Rama, r.Base = rt.Repo, rt.Rama, rt.Base
			if wt, ok := a.worktreeLocal(rt.Worktree); ok && a.Diff != nil {
				if st, ok := a.Diff(wt, rt.Base); ok {
					r.Diff = &st
				}
			}
		}
		out = append(out, r)
	}
	escribir(w, http.StatusOK, out)
}

// worktreeLocal devuelve la ruta de un worktree "<host>:<ruta>" si es de este host.
func (a *api) worktreeLocal(wt string) (string, bool) {
	if a.Host == "" {
		return "", false
	}
	ruta, ok := strings.CutPrefix(wt, a.Host+":")
	return ruta, ok && ruta != ""
}

func (a *api) verTarjeta(w http.ResponseWriter, r *http.Request) {
	t, err := a.Servicio.Tarjeta(r.PathValue("t"), r.PathValue("id"))
	if err != nil {
		fallo(w, err)
		return
	}
	tab := r.PathValue("t")
	if a.PRs != nil {
		a.PRs.Pedir(tab, t) // perezoso: lo que encuentre llega luego por eventos
	}
	var hijas []app.Hija
	if a.Hijas != nil {
		hijas, _ = a.Hijas(tab, t.ID)
	} else if def, err := a.Servicio.Tablero(tab); err == nil {
		if ts, err := a.Servicio.Tarjetas(tab); err == nil {
			hijas = app.ArmarHijas(def, ts, t.ID, nil)
		}
	}
	if len(hijas) == 0 {
		escribir(w, http.StatusOK, t)
		return
	}
	// domain.Tarjeta tiene su propio MarshalJSON: embeberla en otra estructura se
	// tragaría el campo nuevo, así que se le añade «hijas» sobre su JSON.
	b, err := json.Marshal(t)
	var m map[string]json.RawMessage
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	if err != nil {
		fallo(w, err)
		return
	}
	m["hijas"], _ = json.Marshal(hijas)
	escribir(w, http.StatusOK, m)
}

func (a *api) refrescarPRs(w http.ResponseWriter, r *http.Request) {
	if a.CrearPR != nil && !strings.HasSuffix(r.URL.Path, "/refrescar") {
		refresco, cuerpo, err := prapi.EsRefresco(w, r)
		if err != nil {
			fallo(w, errGrande)
			return
		}
		if !refresco {
			r.Body = io.NopCloser(bytes.NewReader(cuerpo))
			a.CrearPR.ServeHTTP(w, r)
			return
		}
	}
	res, err := a.PRs.Refrescar(r.Context(), r.PathValue("t"), r.PathValue("id"))
	if err != nil {
		fallo(w, err)
		return
	}
	escribir(w, http.StatusOK, res)
}

func (a *api) crearTarjeta(w http.ResponseWriter, r *http.Request) {
	autor, err := a.autor(r)
	if err != nil {
		fallo(w, errEntrada(err))
		return
	}
	var req NuevaTarjetaReq
	if err := leer(w, r, &req); err != nil {
		fallo(w, err)
		return
	}
	if strings.TrimSpace(req.Titulo) == "" {
		fallo(w, errEntrada(errors.New("tarjeta sin título")))
		return
	}
	t, err := a.Servicio.CrearTarjeta(r.Context(), r.PathValue("t"), autor, app.NuevaTarjeta{
		ID: req.ID, Titulo: req.Titulo, Tipo: req.Tipo, Estado: req.Estado, Responsable: req.Responsable,
		Prioridad: req.Prioridad, Etiquetas: req.Etiquetas, Origen: req.Origen, Spec: req.Spec, Motivo: req.Motivo,
		Padre: req.Padre,
	})
	if err != nil {
		fallo(w, err)
		return
	}
	if req.Grupo != nil && req.Grupo.ID != "" {
		if err := a.Servicio.FijarGrupo(r.Context(), r.PathValue("t"), t.ID, autor, *req.Grupo); err != nil {
			fallo(w, err)
			return
		}
		g := *req.Grupo
		t.Grupo = &g
	}
	escribir(w, http.StatusCreated, t)
}

func (a *api) crearSubtarea(w http.ResponseWriter, r *http.Request) {
	autor, err := a.autor(r)
	if err != nil {
		fallo(w, errEntrada(err))
		return
	}
	var req SubtareaReq
	if err := leer(w, r, &req); err != nil {
		fallo(w, err)
		return
	}
	if strings.TrimSpace(req.Titulo) == "" {
		fallo(w, errEntrada(errors.New("subtarea sin título")))
		return
	}
	t, err := a.Servicio.CrearSubtarea(r.Context(), r.PathValue("t"), autor, app.NuevaSubtarea{Padre: r.PathValue("id"), Titulo: req.Titulo, Spec: req.Spec})
	if err != nil {
		fallo(w, err)
		return
	}
	escribir(w, http.StatusCreated, t)
}

func (a *api) accion(w http.ResponseWriter, r *http.Request) {
	autor, err := a.autor(r)
	if err != nil {
		fallo(w, errEntrada(err))
		return
	}
	ctx, tab, id := r.Context(), r.PathValue("t"), r.PathValue("id")
	resp := Respuesta{OK: true, Avisos: []domain.Aviso{}}
	var e error
	switch acc := r.PathValue("accion"); acc {
	case "spec":
		var q SpecReq
		if e = leer(w, r, &q); e == nil {
			if strings.TrimSpace(q.Texto) == "" {
				e = errEntrada(errors.New("spec vacía"))
				break
			}
			var res app.ResultadoSpec
			if res, e = a.Servicio.PegarSpec(ctx, tab, id, autor, q.Texto, q.Origen, q.Motivo); e == nil {
				resp.Spec = &SpecResultado{Version: res.Version, Cambio: res.Cambio, Anadidas: res.Añadidas, Quitadas: res.Quitadas}
			}
		}
	case "motivo":
		var q MotivoReq
		if e = leer(w, r, &q); e == nil {
			e = a.Servicio.Motivo(ctx, tab, id, autor, q.Version, q.Motivo)
		}
	case "mover":
		var q MoverReq
		if e = leer(w, r, &q); e == nil {
			var av []domain.Aviso
			if av, e = a.Servicio.Mover(ctx, tab, id, autor, q.A); e == nil && av != nil {
				resp.Avisos = av
			}
		}
	case "nota", "problema":
		var q TextoReq
		if e = leer(w, r, &q); e == nil {
			if strings.TrimSpace(q.Texto) == "" {
				e = errEntrada(errors.New("texto vacío"))
			} else if acc == "nota" {
				e = a.Servicio.Nota(ctx, tab, id, autor, q.Texto)
			} else {
				e = a.Servicio.Problema(ctx, tab, id, autor, q.Texto)
			}
		}
	case "decision":
		var q DecisionReq
		if e = leer(w, r, &q); e == nil {
			if strings.TrimSpace(q.Que) == "" || strings.TrimSpace(q.PorQue) == "" {
				e = errEntrada(errors.New("una decisión necesita qué y por qué"))
			} else {
				e = a.Servicio.Decidir(ctx, tab, id, autor, domain.PayloadDecision{Que: q.Que, PorQue: q.PorQue, Alternativas: q.Alternativas})
			}
		}
	case "casilla":
		var q CasillaReq
		if e = leer(w, r, &q); e == nil {
			e = a.Servicio.Casilla(ctx, tab, id, autor, q.Indice, q.Valor == nil || *q.Valor)
		}
	case "bloquear":
		var q BloquearReq
		if e = leer(w, r, &q); e == nil {
			e = a.Servicio.Bloquear(ctx, tab, id, autor, q.Valor == nil || *q.Valor, q.EsperaA)
		}
	case "padre":
		var q PadreReq
		if e = leer(w, r, &q); e == nil {
			e = a.Servicio.FijarPadre(ctx, tab, id, autor, q.Padre)
		}
	case "grupo":
		var q GrupoReq
		if e = leer(w, r, &q); e == nil {
			e = a.Servicio.FijarGrupo(ctx, tab, id, autor, domain.Grupo{ID: strings.TrimSpace(q.ID), Titulo: strings.TrimSpace(q.Titulo)})
		}
	case "campo":
		var q CampoReq
		if e = leer(w, r, &q); e == nil {
			if q.Campo == "" || len(q.Valor) == 0 {
				e = errEntrada(errors.New("campo y valor son obligatorios"))
			} else {
				e = a.Servicio.Campo(ctx, tab, id, autor, q.Campo, q.Valor)
			}
		}
	default:
		e = errNoExiste(fmt.Errorf("acción desconocida: %s", acc))
	}
	if e != nil {
		fallo(w, e)
		return
	}
	escribir(w, http.StatusOK, resp)
}

// ---- WebSocket ----

// patronesOrigen son los únicos orígenes de navegador aceptados.
var patronesOrigen = []string{"127.0.0.1:*", "localhost:*", "[::1]:*", "amnesia.localhost", "amnesia.localhost:*", "*.amnesia.localhost", "*.amnesia.localhost:*"}

func (a *api) ws(w http.ResponseWriter, r *http.Request) {
	tab := r.PathValue("t")
	if _, _, err := a.Hub.Tablero(tab); err != nil {
		fallo(w, err)
		return
	}
	var desde uint64
	if s := r.URL.Query().Get("desde"); s != "" {
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			fallo(w, errEntrada(errors.New("desde debe ser un entero >= 0")))
			return
		}
		desde = n
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns:  patronesOrigen,
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return // Accept ya respondió
	}
	defer c.CloseNow()

	// CloseRead descarta lo que mande el cliente y cancela ctx al cerrarse la conexión.
	ctx := c.CloseRead(r.Context())
	sub, err := a.Hub.Suscribir(ctx, tab, desde)
	if err != nil {
		_ = c.Close(websocket.StatusInternalError, "no se pudo suscribir")
		return
	}
	defer sub.Cancelar()
	var avisosPR <-chan struct{} // nil: nunca listo
	if a.AvisosPR != nil {
		ch, cancelar := a.AvisosPR(tab)
		defer cancelar()
		avisosPR = ch
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-avisosPR:
			wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := c.Write(wctx, websocket.MessageText, []byte(`{"tipo":"pr_estado"}`))
			cancel()
			if err != nil {
				return
			}
		case ev, ok := <-sub.Eventos:
			if !ok {
				if errors.Is(sub.Err(), hub.ErrSuscriptorLento) {
					// El cliente debe reconectar con su último seq.
					_ = c.Close(websocket.StatusTryAgainLater, "lento")
				} else {
					_ = c.Close(websocket.StatusNormalClosure, "")
				}
				return
			}
			b, err := json.Marshal(ev)
			if err != nil {
				_ = c.Close(websocket.StatusInternalError, "evento no serializable")
				return
			}
			wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err = c.Write(wctx, websocket.MessageText, b)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// ---- Utilidades ----

func escribir(w http.ResponseWriter, estado int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(estado)
	_ = json.NewEncoder(w).Encode(v)
}

// leer decodifica el cuerpo JSON (máx. 1 MB, sin campos desconocidos).
func leer(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxCuerpo))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var grande *http.MaxBytesError
		if errors.As(err, &grande) {
			return errGrande
		}
		return errEntrada(fmt.Errorf("JSON inválido: %w", err))
	}
	return nil
}

type errHTTP struct {
	estado int
	err    error
}

func (e *errHTTP) Error() string { return e.err.Error() }
func (e *errHTTP) Unwrap() error { return e.err }

func errEntrada(err error) error  { return &errHTTP{http.StatusBadRequest, err} }
func errNoExiste(err error) error { return &errHTTP{http.StatusNotFound, err} }

var errGrande = &errHTTP{http.StatusRequestEntityTooLarge, errors.New("cuerpo demasiado grande (máx. 1 MB)")}

// estadoDe traduce errores de dominio a códigos HTTP.
func estadoDe(err error) int {
	var eh *errHTTP
	if errors.As(err, &eh) {
		return eh.estado
	}
	switch {
	case errors.Is(err, hub.ErrTableroNoExiste), errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, app.ErrSinWorkspace):
		return http.StatusNotFound
	case errors.Is(err, hub.ErrTableroExiste), errors.Is(err, domain.ErrTarjetaExiste):
		return http.StatusConflict
	case errors.Is(err, domain.ErrSinPayload), errors.Is(err, domain.ErrIDTarjeta):
		return http.StatusBadRequest
	case errors.Is(err, domain.ErrColumnaNoExiste), errors.Is(err, domain.ErrMismaColumna),
		errors.Is(err, domain.ErrRetroceso), errors.Is(err, domain.ErrSaltaRevision),
		errors.Is(err, domain.ErrRevisionPropia), errors.Is(err, domain.ErrSoloPersona),
		errors.Is(err, domain.ErrPersonaNoExiste), errors.Is(err, domain.ErrCampoNoEditable),
		errors.Is(err, domain.ErrVersionNoExiste), errors.Is(err, domain.ErrCasillaNoExiste),
		errors.Is(err, domain.ErrPadreNoExiste), errors.Is(err, domain.ErrPadreCiclo), errors.Is(err, domain.ErrGrupo),
		errors.Is(err, hub.ErrColumnaOcupada):
		return http.StatusUnprocessableEntity
	}
	return http.StatusInternalServerError
}

func fallo(w http.ResponseWriter, err error) {
	escribir(w, estadoDe(err), ErrorCuerpo{Error: err.Error()})
}
