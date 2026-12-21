package trapline

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
)

// falsoTrapline es un trapline de mentira que habla la parte del contrato
// (docs/api/openapi.yaml de trapline) que amnesia usa: health, setup, tokens,
// proyectos y errores sin resolver. Hace cumplir lo que el real: la cabecera
// X-Trapline-Request en lo que escribe, los permisos de cada token y que el
// setup se cierre tras su primer uso.
type falsoTrapline struct {
	mu        sync.Mutex
	origen    string
	admin     bool
	tokens    map[string][]string // texto del token → permisos
	proyectos []*proyectoFalso
	sigID     int64
	Llamadas  []string // "METODO ruta" en orden
}

type proyectoFalso struct {
	ID        int64
	Nombre    string
	Clave     string
	Errores   []Incidencia
	Resueltos int
}

func nuevoFalso(origen string) *falsoTrapline {
	return &falsoTrapline{origen: origen, tokens: map[string][]string{}, sigID: 1}
}

func aleatorio(t string) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return t + hex.EncodeToString(b)
}

func (f *falsoTrapline) json(w http.ResponseWriter, estado int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(estado)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *falsoTrapline) error(w http.ResponseWriter, estado int, msg string) {
	f.json(w, estado, map[string]string{"error": msg})
}

// permiso comprueba el bearer y que tenga el permiso; escribe la respuesta de
// error si no.
func (f *falsoTrapline) permiso(w http.ResponseWriter, r *http.Request, quiero string) bool {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	permisos, existe := f.tokens[token]
	if !ok || !existe {
		f.error(w, http.StatusUnauthorized, "invalid credentials")
		return false
	}
	if !slices.Contains(permisos, quiero) {
		f.error(w, http.StatusForbidden, "missing scope "+quiero)
		return false
	}
	return true
}

func (f *falsoTrapline) proyectoJSON(p *proyectoFalso) map[string]any {
	dsn := fmt.Sprintf("http://%s@%s/%d", p.Clave, strings.TrimPrefix(f.origen, "http://"), p.ID)
	return map[string]any{
		"id": p.ID, "name": p.Nombre, "slug": strings.ReplaceAll(p.Nombre, " ", "-"),
		"url": fmt.Sprintf("%s/projects/%d", f.origen, p.ID), "dsn": dsn,
	}
}

func (f *falsoTrapline) buscar(id string) *proyectoFalso {
	n, _ := strconv.ParseInt(id, 10, 64)
	for _, p := range f.proyectos {
		if p.ID == n {
			return p
		}
	}
	return nil
}

func (f *falsoTrapline) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Llamadas = append(f.Llamadas, r.Method+" "+r.URL.Path)
	ruta, ok := strings.CutPrefix(r.URL.Path, "/api/v1")
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Header.Get("X-Trapline-Request") == "" {
		f.error(w, http.StatusForbidden, "missing X-Trapline-Request header")
		return
	}
	switch {
	case ruta == "/health" && r.Method == http.MethodGet:
		f.json(w, 200, map[string]string{"status": "ok"})
	case ruta == "/setup" && r.Method == http.MethodGet:
		f.json(w, 200, map[string]bool{"needs_setup": !f.admin})
	case ruta == "/setup" && r.Method == http.MethodPost:
		if f.admin {
			f.error(w, http.StatusConflict, "setup already done")
			return
		}
		var c struct{ Username, Password string }
		_ = json.NewDecoder(r.Body).Decode(&c)
		if c.Username == "" || len(c.Password) < 12 {
			f.error(w, http.StatusBadRequest, "password too short")
			return
		}
		f.admin = true
		boot := aleatorio("ek_")
		f.tokens[boot] = []string{"tokens:write"}
		f.json(w, 201, map[string]any{"id": 1, "username": c.Username, "bootstrap_token": boot})
	case ruta == "/tokens" && r.Method == http.MethodPost:
		if !f.permiso(w, r, "tokens:write") {
			return
		}
		var c struct {
			Name   string
			Scopes []string
		}
		_ = json.NewDecoder(r.Body).Decode(&c)
		t := aleatorio("ek_")
		f.tokens[t] = c.Scopes
		f.json(w, 201, map[string]any{"name": c.Name, "scopes": c.Scopes, "token": t})
	case ruta == "/projects" && r.Method == http.MethodGet:
		if !f.permiso(w, r, "projects:read") {
			return
		}
		out := []map[string]any{}
		for _, p := range f.proyectos {
			out = append(out, f.proyectoJSON(p))
		}
		f.json(w, 200, out)
	case ruta == "/projects" && r.Method == http.MethodPost:
		if !f.permiso(w, r, "projects:write") {
			return
		}
		var c struct{ Name string }
		_ = json.NewDecoder(r.Body).Decode(&c)
		if c.Name == "" {
			f.error(w, http.StatusBadRequest, "name required")
			return
		}
		p := &proyectoFalso{ID: f.sigID, Nombre: c.Name, Clave: aleatorio("")}
		f.sigID++
		f.proyectos = append(f.proyectos, p)
		f.json(w, 201, f.proyectoJSON(p))
	case strings.HasPrefix(ruta, "/projects/"):
		resto := strings.TrimPrefix(ruta, "/projects/")
		id, sub, _ := strings.Cut(resto, "/")
		p := f.buscar(id)
		quiero := "projects:read"
		if r.Method == http.MethodDelete {
			quiero = "projects:write"
		}
		if !f.permiso(w, r, quiero) {
			return
		}
		if p == nil {
			f.error(w, http.StatusNotFound, "project not found")
			return
		}
		switch {
		case sub == "" && r.Method == http.MethodGet:
			f.json(w, 200, f.proyectoJSON(p))
		case sub == "" && r.Method == http.MethodDelete:
			f.proyectos = slices.DeleteFunc(f.proyectos, func(x *proyectoFalso) bool { return x == p })
			f.json(w, 200, map[string]string{"status": "deleted"})
		case sub == "issues" && r.Method == http.MethodGet:
			if r.URL.Query().Get("status") != "unresolved" {
				f.error(w, http.StatusBadRequest, "el falso solo sirve status=unresolved")
				return
			}
			limite, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			if limite <= 0 {
				limite = 50
			}
			lista := p.Errores
			if len(lista) > limite {
				lista = lista[:limite]
			}
			issues := []map[string]any{}
			for _, e := range lista {
				issues = append(issues, map[string]any{
					"id": e.ID, "project_id": p.ID, "title": e.Titulo, "times": e.Veces,
					"last_seen": e.UltimaVez, "status": "unresolved",
				})
			}
			f.json(w, 200, map[string]any{
				"project": map[string]any{"id": p.ID, "name": p.Nombre},
				"issues":  issues,
				"counts":  map[string]int{"unresolved": len(p.Errores), "resolved": p.Resueltos, "ignored": 0},
			})
		default:
			http.NotFound(w, r)
		}
	default:
		http.NotFound(w, r)
	}
}

// revocarTodos borra los tokens que no son de bootstrap (los que operan).
func (f *falsoTrapline) revocarOperativos() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for t, ps := range f.tokens {
		if !slices.Contains(ps, "tokens:write") {
			delete(f.tokens, t)
		}
	}
}

func (f *falsoTrapline) revocarTodos() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens = map[string][]string{}
}

func (f *falsoTrapline) conError(proyecto string, titulo string, veces int64, cuando time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.proyectos {
		if p.Nombre == proyecto {
			p.Errores = append(p.Errores, Incidencia{ID: int64(len(p.Errores) + 1), Titulo: titulo, Veces: veces, UltimaVez: cuando})
		}
	}
}

func (f *falsoTrapline) llamadas(prefijo string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, l := range f.Llamadas {
		if strings.HasPrefix(l, prefijo) {
			n++
		}
	}
	return n
}

// ejecutorFalso es un contratos.Ejecutar que, en vez de lanzar un proceso,
// levanta el trapline de mentira en la dirección que el comando pide con -addr.
// Comprueba así que amnesia lanza `serve -addr -db -origin` bien armado.
type ejecutorFalso struct {
	mu          sync.Mutex
	Specs       []contratos.Spec
	unidad      map[string]*servidorFalso
	n           int
	falso       *falsoTrapline
	ErrAlLanzar error
	// MorirAlLanzar hace que la unidad nazca ya terminada (con ese código).
	MorirAlLanzar *int
	// NoResponder hace que el servidor se levante pero no sirva nada.
	NoResponder bool
}

type servidorFalso struct {
	srv  *http.Server
	vivo bool
	cod  *int
}

func nuevoEjecutorFalso(f *falsoTrapline) *ejecutorFalso {
	return &ejecutorFalso{falso: f, unidad: map[string]*servidorFalso{}}
}

func flag(cmd []string, nombre string) string {
	i := slices.Index(cmd, nombre)
	if i < 0 || i+1 >= len(cmd) {
		return ""
	}
	return cmd[i+1]
}

func (e *ejecutorFalso) Arrancar(_ context.Context, s contratos.Spec) (contratos.Unidad, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ErrAlLanzar != nil {
		return contratos.Unidad{}, e.ErrAlLanzar
	}
	e.Specs = append(e.Specs, s)
	e.n++
	id := fmt.Sprintf("u%d", e.n)
	sf := &servidorFalso{vivo: true}
	e.unidad[id] = sf
	if e.MorirAlLanzar != nil {
		sf.vivo, sf.cod = false, e.MorirAlLanzar
		return contratos.Unidad{ID: id, Log: s.Log}, nil
	}
	addr := flag(s.Cmd, "-addr")
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return contratos.Unidad{}, err
	}
	if e.falso != nil {
		e.falso.mu.Lock()
		e.falso.origen = flag(s.Cmd, "-origin")
		e.falso.mu.Unlock()
	}
	var h http.Handler = e.falso
	if e.NoResponder {
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusServiceUnavailable) })
	}
	sf.srv = &http.Server{Handler: h}
	go func() { _ = sf.srv.Serve(l) }()
	return contratos.Unidad{ID: id, Log: s.Log}, nil
}

func (e *ejecutorFalso) Parar(_ context.Context, id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	sf, ok := e.unidad[id]
	if !ok {
		return contratos.ErrNoEncontrado
	}
	sf.vivo = false
	if sf.srv != nil {
		_ = sf.srv.Close()
	}
	return nil
}

// Matar simula que el servidor murió solo.
func (e *ejecutorFalso) Matar(id string) {
	_ = e.Parar(context.Background(), id)
}

func (e *ejecutorFalso) Estado(_ context.Context, id string) (contratos.Estado, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	sf, ok := e.unidad[id]
	if !ok {
		return contratos.Estado{}, contratos.ErrNoEncontrado
	}
	return contratos.Estado{Vivo: sf.vivo, Salida: sf.cod}, nil
}

func (e *ejecutorFalso) Logs(context.Context, string, int64) (io.ReadCloser, error) {
	return nil, nil
}

func (e *ejecutorFalso) PararDueño(context.Context, string) error { return nil }

func (e *ejecutorFalso) arrancadas() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.Specs)
}

func (e *ejecutorFalso) cerrar() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, sf := range e.unidad {
		if sf.srv != nil {
			_ = sf.srv.Close()
		}
	}
}

func (e *ejecutorFalso) ultimaSpec(t *testing.T) contratos.Spec {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.Specs) == 0 {
		t.Fatal("no se lanzó ningún proceso")
	}
	return e.Specs[len(e.Specs)-1]
}
