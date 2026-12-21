package trabajoapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/dialogo"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// PeticionWorkspace es el cuerpo de POST /api/workspaces.
type PeticionWorkspace struct {
	Nombre         string   `json:"nombre"`
	Prefijo        string   `json:"prefijo"`
	Raiz           string   `json:"raiz"`
	Repos          []string `json:"repos"`
	Contexto       []string `json:"contexto,omitempty"`
	BasePorDefecto string   `json:"base_por_defecto,omitempty"`
}

// PeticionContexto es el cuerpo de PUT /api/workspaces/{nombre}/contexto.
type PeticionContexto struct {
	Carpeta           string `json:"carpeta"`
	MemoriaCompartida bool   `json:"memoria_compartida"`
}

// PeticionRepo es el cuerpo de POST /api/workspaces/{nombre}/repos: una url a
// clonar o una carpeta ya existente bajo la raíz del workspace.
type PeticionRepo struct {
	URL     string `json:"url,omitempty"`
	Carpeta string `json:"carpeta,omitempty"`
	Nombre  string `json:"nombre,omitempty"`
	Papel   string `json:"papel,omitempty"` // "trabajo" (por defecto) o "contexto"
}

// RegistrarWorkspaces monta:
//   - GET  /api/workspaces/sugerir?raiz=&nombre=  (raíz propuesta ~/amnesia/<nombre> si no se da, y sus repos)
//   - GET  /api/fs/carpetas?ruta=         (subdirectorios de una carpeta del home, para el selector)
//   - POST /api/fs/carpetas {ruta}        (crea una carpeta nueva dentro del home)
//   - POST /api/fs/elegir-carpeta {inicial?} (diálogo nativo de Windows; ver dialogo.go)
//   - POST /api/workspaces                (crea y activa un workspace)
//   - POST /api/workspaces/{nombre}/repos (clona una url o registra un checkout bajo la raíz; recarga en caliente)
//   - PUT  /api/workspaces/{nombre}/contexto {carpeta, memoria_compartida} (carpeta vacía la quita)
//   - GET  /api/workspaces/{nombre}/contexto/sugerencias (carpetas candidatas según las sesiones de claude)
func RegistrarWorkspaces(mux *http.ServeMux, c *app.Workspaces) {
	mux.HandleFunc("PUT /api/workspaces/{nombre}/contexto", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionContexto
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		ws, err := c.FijarContexto(r.PathValue("nombre"), workspace.Contexto{Carpeta: p.Carpeta, MemoriaCompartida: p.MemoriaCompartida})
		if err != nil {
			responder(w, codigoWorkspace(err), map[string]string{"error": err.Error()})
			return
		}
		responder(w, http.StatusOK, dtoWorkspace(ws))
	})
	mux.HandleFunc("GET /api/workspaces/{nombre}/contexto/sugerencias", func(w http.ResponseWriter, r *http.Request) {
		l, err := c.SugerirContexto(r.PathValue("nombre"))
		if err != nil {
			responder(w, codigoWorkspace(err), map[string]string{"error": err.Error()})
			return
		}
		if l == nil {
			l = []workspace.CandidataContexto{}
		}
		responder(w, http.StatusOK, map[string]any{"sugerencias": l})
	})
	mux.HandleFunc("GET /api/workspaces/sugerir", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		sug, err := c.Sugerir(q.Get("raiz"), q.Get("nombre"))
		if err != nil {
			responder(w, codigoWorkspace(err), map[string]string{"error": err.Error()})
			return
		}
		responder(w, http.StatusOK, sug)
	})
	mux.HandleFunc("GET /api/fs/carpetas", func(w http.ResponseWriter, r *http.Request) {
		l, err := workspace.ListarCarpetas(r.URL.Query().Get("ruta"), c.Home)
		if err != nil {
			responder(w, codigoWorkspace(err), map[string]string{"error": err.Error()})
			return
		}
		responder(w, http.StatusOK, l)
	})
	mux.HandleFunc("POST /api/fs/carpetas", func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Ruta string `json:"ruta"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		ruta, err := workspace.CrearCarpeta(p.Ruta, c.Home)
		if err != nil {
			responder(w, codigoWorkspace(err), map[string]string{"error": err.Error()})
			return
		}
		responder(w, http.StatusCreated, map[string]string{"ruta": ruta})
	})
	registrarElegirCarpeta(mux, dialogo.Nuevo(c.Home))
	mux.HandleFunc("POST /api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionWorkspace
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		ws, err := c.Crear(r.Context(), workspace.Nuevo{
			Nombre: p.Nombre, Prefijo: p.Prefijo, Raiz: p.Raiz, Repos: p.Repos, Contexto: p.Contexto, BasePorDefecto: p.BasePorDefecto,
		})
		if err != nil {
			responder(w, codigoWorkspace(err), map[string]string{"error": err.Error()})
			return
		}
		responder(w, http.StatusCreated, dtoWorkspace(ws))
	})
	mux.HandleFunc("POST /api/workspaces/{nombre}/repos", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionRepo
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		ws, err := c.AnadirRepo(r.Context(), r.PathValue("nombre"), app.NuevoRepo{URL: p.URL, Carpeta: p.Carpeta, Nombre: p.Nombre, Papel: p.Papel})
		if err != nil {
			responder(w, codigoWorkspace(err), map[string]string{"error": err.Error()})
			return
		}
		responder(w, http.StatusCreated, dtoWorkspace(ws))
	})
}

func codigoWorkspace(err error) int {
	switch {
	case errors.Is(err, workspace.ErrInvalido):
		return http.StatusBadRequest
	case errors.Is(err, workspace.ErrDuplicado):
		return http.StatusConflict
	case errors.Is(err, workspace.ErrNoExiste):
		return http.StatusNotFound
	case errors.Is(err, app.ErrClonado):
		return http.StatusUnprocessableEntity
	}
	return http.StatusInternalServerError
}

func dtoWorkspace(ws workspace.Workspace) WorkspaceDTO {
	return WorkspaceDTO{
		Nombre: ws.Nombre, Host: ws.Host, Raiz: ws.Raiz,
		Repos: ws.Repos.Gestionados, Contexto: ws.Repos.Contexto,
		Tablero: ws.Tablero.ID, Prefijo: ws.Tablero.Prefijo,
		IdentidadPropia: ws.Identidad.ClaudeConfigDir == "" && ws.Identidad.GhConfigDir == "",
		Avisos:          avisosRepos(ws),
		CarpetaContexto: ws.Contexto.Carpeta, MemoriaCompartida: ws.Contexto.MemoriaCompartida,
		ContextoPerdido: ws.Contexto.Carpeta != "" && ws.CarpetaContexto() == "",
		EntornoShell:    ws.Entorno.ModoShell(), ProblemaShell: workspace.ProblemaShell(ws),
		AccesoGeneral: ws.AccesoGeneral,
		Puertos:       rangoPuertos(ws),
	}
}

func avisosRepos(ws workspace.Workspace) map[string]string {
	var out map[string]string
	for _, r := range ws.Repos.Gestionados {
		if e := workspace.EstadoRepo(filepath.Join(ws.Raiz, r)); e != "" {
			if out == nil {
				out = map[string]string{}
			}
			out[r] = e
		}
	}
	return out
}

func rangoPuertos(ws workspace.Workspace) *[2]int {
	if ws.Puertos.Desde <= 0 || ws.Puertos.Hasta < ws.Puertos.Desde {
		return nil
	}
	return &[2]int{ws.Puertos.Desde, ws.Puertos.Hasta}
}
