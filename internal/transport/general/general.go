// Package general aplica general_access: lo que el asistente de la Terminal
// general (y todo agente que hable por el MCP de la interfaz) puede hacer en
// cada workspace de este daemon.
//
// Solo mira las peticiones con origen agente-general (acceso.Quien.Origen): la
// persona desde la interfaz, la CLI y los agentes de una tarjeta, que viven en
// su workspace, no pasan por aquí. Lo que va al proxy /h/<host>/ tampoco: lo
// decide el daemon de ese host, que es el dueño del workspace.
//
// Niveles (workspace.Acceso*):
//
//   - full: todo.
//   - delegate: ver tableros y tarjetas, crearlas, moverlas, anotarlas y
//     lanzarlas (que trabaje un agente con la cuenta del workspace), y leer el
//     resultado. Nada de código, memoria, terminales ni configuración.
//   - view: ver tableros y tarjetas.
//   - none: nada; el workspace ni aparece en las listas.
//
// Sea cual sea el nivel, un agente nunca cambia la configuración ni el acceso
// del daemon. Es una barrera para agentes que cooperan (declaran su origen): un
// proceso del mismo usuario puede llamar a la API sin declararlo.
package general

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/antoniojosev/amnesia/internal/acceso"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Resolver da el nivel efectivo de un workspace (por nombre o por su tablero).
type Resolver interface {
	NivelDeWorkspace(nombre string) (string, bool)
	NivelDeTablero(tablero string) (nivel, ws string, ok bool)
}

// Envolver aplica general_access a h.
func Envolver(h http.Handler, res Resolver) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q, ok := acceso.DeContexto(r.Context())
		if !ok || !q.EsAgenteGeneral() || strings.HasPrefix(r.URL.Path, "/h/") {
			h.ServeHTTP(w, r)
			return
		}
		if motivo := prohibidoSiempre(r); motivo != "" {
			negar(w, motivo)
			return
		}
		p := r.URL.Path
		// Listas que nombran workspaces: sin los de nivel none.
		if r.Method == http.MethodGet && (p == "/api/workspaces" || p == "/api/tableros") {
			filtrarLista(w, r, h, res, p == "/api/tableros")
			return
		}
		nivel, ws, deWorkspace := nivelDe(p, res)
		if !deWorkspace {
			if rutaSinWorkspacePermitida(r) {
				h.ServeHTTP(w, r)
				return
			}
			negar(w, "el asistente de la Terminal general no puede usar "+p)
			return
		}
		if !Permitido(nivel, r.Method, p) {
			negar(w, "el workspace "+ws+" solo deja al asistente de la Terminal general: "+describir(nivel))
			return
		}
		h.ServeHTTP(w, r)
	})
}

func negar(w http.ResponseWriter, motivo string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": motivo, "codigo": "general_access"})
}

func describir(nivel string) string {
	switch nivel {
	case workspace.AccesoDelegar:
		return "delegar trabajo (crear y lanzar tarjetas, ver su resultado)"
	case workspace.AccesoVer:
		return "ver tableros y tarjetas"
	case workspace.AccesoNinguno:
		return "nada"
	}
	return "todo"
}

// prohibidoSiempre: la configuración, el acceso y el ciclo de vida del daemon no
// los toca un agente, tenga el nivel que tenga.
func prohibidoSiempre(r *http.Request) string {
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, "/api/acceso/"):
		return "un agente no gestiona el acceso del daemon"
	case p == "/api/daemon/reiniciar":
		return "un agente no reinicia el daemon"
	case r.Method != http.MethodGet && (p == "/api/config" || strings.HasPrefix(p, "/api/workspaces/") && strings.HasSuffix(p, "/config")):
		return "un agente no cambia la configuración"
	}
	return ""
}

// nivelDe resuelve el workspace de la ruta: /api/workspaces/{ws}/… o
// /api/tableros/{t}/….
func nivelDe(p string, res Resolver) (nivel, ws string, ok bool) {
	if resto, es := strings.CutPrefix(p, "/api/workspaces/"); es {
		nombre, _, _ := strings.Cut(resto, "/")
		if nombre == "" || nombre == "sugerir" {
			return "", "", false
		}
		n, existe := res.NivelDeWorkspace(nombre)
		if !existe {
			// Un workspace que no existe: que responda el handler (404), sin
			// distinguir entre «no existe» y «no te dejo».
			return workspace.AccesoTotal, nombre, true
		}
		return n, nombre, true
	}
	if resto, es := strings.CutPrefix(p, "/api/tableros/"); es {
		tablero, _, _ := strings.Cut(resto, "/")
		if tablero == "" {
			return "", "", false
		}
		n, nombre, existe := res.NivelDeTablero(tablero)
		if !existe {
			return workspace.AccesoTotal, tablero, true
		}
		return n, nombre, true
	}
	return "", "", false
}

// rutaSinWorkspacePermitida: lo que no nombra un workspace y no lee contenido.
// El resto (terminales, sesiones, permisos…) no es para el asistente.
func rutaSinWorkspacePermitida(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	switch r.URL.Path {
	case "/api/hosts", "/api/mesa", "/api/foto", "/api/yo", "/api/version", "/api/workspaces/sugerir", "/api/integraciones":
		return true
	}
	return false
}

// Permitido dice si un nivel deja hacer metodo en la ruta p de su workspace.
func Permitido(nivel, metodo, p string) bool {
	switch nivel {
	case workspace.AccesoTotal:
		return true
	case workspace.AccesoNinguno:
		return false
	}
	lectura := metodo == http.MethodGet || metodo == http.MethodHead
	if lectura && esDeVer(p) {
		return true
	}
	if nivel != workspace.AccesoDelegar {
		return false
	}
	// delegate: escribir en tarjetas (crear, mover, anotar, lanzar) y leer su
	// resultado; nada de su código ni de sus terminales.
	if lectura {
		return strings.HasSuffix(p, "/resultado") && strings.HasPrefix(p, "/api/tableros/")
	}
	t, ok := strings.CutPrefix(p, "/api/tableros/")
	if !ok {
		return false
	}
	partes := strings.Split(t, "/")
	if len(partes) < 2 || partes[1] != "tarjetas" {
		return false
	}
	if len(partes) <= 3 {
		return true // POST /tarjetas, PATCH /tarjetas/{id}
	}
	return !accionDeCodigo[partes[3]]
}

// accionDeCodigo son las subrutas de una tarjeta que tocan código, terminales o
// el entorno: fuera de delegate.
var accionDeCodigo = map[string]bool{
	"archivo": true, "archivos": true, "buscar": true, "git": true, "diff": true, "commit": true,
	"entorno": true, "interfaces": true, "terminales": true, "shells": true, "ejecutar": true,
	"adjuntos": true, "imagen": true, "integrar": true, "prs": true,
}

// esDeVer: tablero, tarjetas, una tarjeta y los eventos del tablero.
func esDeVer(p string) bool {
	if r, ok := strings.CutPrefix(p, "/api/tableros/"); ok {
		partes := strings.Split(r, "/")
		switch len(partes) {
		case 1:
			return partes[0] != ""
		case 2:
			return partes[1] == "ws" || partes[1] == "tarjetas"
		case 3:
			return partes[1] == "tarjetas" && partes[2] != ""
		}
		return false
	}
	if r, ok := strings.CutPrefix(p, "/api/workspaces/"); ok {
		return !strings.Contains(r, "/") && r != ""
	}
	return false
}

// filtrarLista quita de /api/workspaces (o /api/tableros) lo de nivel none.
func filtrarLista(w http.ResponseWriter, r *http.Request, h http.Handler, res Resolver, tableros bool) {
	rec := &grabadora{cabecera: http.Header{}, codigo: http.StatusOK}
	h.ServeHTTP(rec, r)
	for k, v := range rec.cabecera {
		w.Header()[k] = v
	}
	if rec.codigo != http.StatusOK {
		w.WriteHeader(rec.codigo)
		_, _ = w.Write(rec.cuerpo.Bytes())
		return
	}
	var lista []map[string]any
	if err := json.Unmarshal(rec.cuerpo.Bytes(), &lista); err != nil {
		w.WriteHeader(rec.codigo)
		_, _ = w.Write(rec.cuerpo.Bytes())
		return
	}
	out := make([]map[string]any, 0, len(lista))
	for _, x := range lista {
		var nivel string
		var existe bool
		if tableros {
			id, _ := x["id"].(string)
			nivel, _, existe = res.NivelDeTablero(id)
		} else {
			nombre, _ := x["nombre"].(string)
			nivel, existe = res.NivelDeWorkspace(nombre)
		}
		if existe && nivel == workspace.AccesoNinguno {
			continue
		}
		out = append(out, x)
	}
	b, _ := json.Marshal(out)
	w.Header().Del("Content-Length")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(b, '\n'))
}

type grabadora struct {
	cabecera http.Header
	codigo   int
	cuerpo   bytes.Buffer
}

func (g *grabadora) Header() http.Header         { return g.cabecera }
func (g *grabadora) WriteHeader(c int)           { g.codigo = c }
func (g *grabadora) Write(b []byte) (int, error) { return g.cuerpo.Write(b) }
