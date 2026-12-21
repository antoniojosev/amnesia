package acceso

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// API son las rutas de acceso del daemon: el código del navegador, quién soy y
// los vínculos concedidos.
type API struct {
	Guardia *Guardia
	// Host, URL y Tipo de este daemon: van en los códigos de vínculo.
	Host string
	URL  string
	Tipo string
}

// Registrar monta las rutas en mux.
func (a *API) Registrar(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/acceso/codigo", a.codigo)
	mux.HandleFunc("GET "+RutaEntrar, a.entrar)
	mux.HandleFunc("GET /api/acceso/yo", a.yo)
	mux.HandleFunc("POST /api/acceso/salir", a.salir)
	mux.HandleFunc("GET /api/acceso/concedidos", a.listarConcedidos)
	mux.HandleFunc("POST /api/acceso/concedidos", a.crearConcedido)
	mux.HandleFunc("DELETE /api/acceso/concedidos/{id}", a.revocarConcedido)
}

func responder(w http.ResponseWriter, estado int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(estado)
	_ = json.NewEncoder(w).Encode(v)
}

// soloDeAqui: lo que gestiona el acceso solo lo hace quien corre el daemon (su
// token o su navegador). La guardia ya corta a los vínculos; esto corta además
// el modo permisivo.
func soloDeAqui(w http.ResponseWriter, r *http.Request) bool {
	q, ok := DeContexto(r.Context())
	if ok && (q.Clase == ClaseLocal || q.Clase == ClasePersona) {
		return true
	}
	responder(w, http.StatusForbidden, map[string]string{"error": "solo quien corre este daemon puede hacer esto"})
	return false
}

// codigo da un código de un uso para abrir la interfaz en un navegador.
func (a *API) codigo(w http.ResponseWriter, r *http.Request) {
	if !soloDeAqui(w, r) {
		return
	}
	c, err := a.Guardia.NuevoCodigo()
	if err != nil {
		responder(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	responder(w, http.StatusOK, map[string]any{
		"codigo": c, "ruta": RutaEntrar + "?codigo=" + c, "caduca_en_s": int(DuracionCodigo / time.Second),
	})
}

// entrar canjea el código, pone la cookie y lleva a la interfaz.
func (a *API) entrar(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if !a.Guardia.Canjear(r.URL.Query().Get("codigo")) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(paginaCodigoInvalido))
		return
	}
	a.Guardia.PonerCookie(w, r)
	destino := "/"
	if d := r.URL.Query().Get("a"); strings.HasPrefix(d, "/") && !strings.HasPrefix(d, "//") && !strings.ContainsAny(d, "\\\r\n") {
		destino = d
	}
	http.Redirect(w, r, destino, http.StatusSeeOther)
}

const paginaCodigoInvalido = `<!doctype html><html lang="es"><meta charset="utf-8"><title>amnesia</title>
<body style="font-family:system-ui,sans-serif;background:#09090a;color:#e8e6e3;display:grid;place-items:center;min-height:100vh;margin:0">
<main style="max-width:32rem;padding:2rem"><h1 style="font-size:1.25rem">Este enlace ya no sirve</h1>
<p>Los enlaces para entrar a amnesia valen una sola vez y caducan a los pocos minutos.</p>
<p>Pide otro en una terminal:</p><pre style="background:#17171a;padding:.75rem 1rem;border-radius:6px">amnesia open</pre></main></body></html>`

// yo dice con qué credencial llegó la petición (la interfaz lo usa para saber
// si tiene sesión).
func (a *API) yo(w http.ResponseWriter, r *http.Request) {
	q, _ := DeContexto(r.Context())
	modo := a.Guardia.Modo
	if modo == "" {
		modo = ModoExigir
	}
	responder(w, http.StatusOK, map[string]any{
		"clase": q.Clase, "origen": q.Origen, "vinculo": q.Vinculo, "alcance": q.Alcance, "modo": modo, "host": a.Host,
	})
}

// salir borra la cookie del navegador.
func (a *API) salir(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: NombreCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	responder(w, http.StatusOK, map[string]bool{"ok": true})
}

// ConcedidoDTO es un vínculo dado, sin la huella.
type ConcedidoDTO struct {
	ID        string     `json:"id"`
	Nombre    string     `json:"nombre"`
	Alcance   string     `json:"alcance"`
	Creado    time.Time  `json:"creado"`
	UltimoUso *time.Time `json:"ultimo_uso,omitempty"`
}

func aDTO(v Concedido) ConcedidoDTO {
	d := ConcedidoDTO{ID: v.ID, Nombre: v.Nombre, Alcance: v.Alcance, Creado: v.Creado}
	if !v.UltimoUso.IsZero() {
		u := v.UltimoUso
		d.UltimoUso = &u
	}
	return d
}

func (a *API) listarConcedidos(w http.ResponseWriter, r *http.Request) {
	if !soloDeAqui(w, r) {
		return
	}
	out := []ConcedidoDTO{}
	if a.Guardia.Concedidos != nil {
		for _, v := range a.Guardia.Concedidos.Listar() {
			out = append(out, aDTO(v))
		}
	}
	responder(w, http.StatusOK, out)
}

// crearConcedido da un vínculo y devuelve el código para pegar en el orquestador.
func (a *API) crearConcedido(w http.ResponseWriter, r *http.Request) {
	if !soloDeAqui(w, r) {
		return
	}
	if a.Guardia.Concedidos == nil {
		responder(w, http.StatusServiceUnavailable, map[string]string{"error": "este daemon no guarda vínculos"})
		return
	}
	var p struct {
		Nombre     string `json:"nombre"`
		Alcance    string `json:"alcance"`
		Reemplazar bool   `json:"reemplazar"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&p); err != nil {
		responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
		return
	}
	if p.Alcance == "" {
		p.Alcance = AlcanceControl
	}
	crear := a.Guardia.Concedidos.Crear
	if p.Reemplazar {
		crear = a.Guardia.Concedidos.Reemplazar
	}
	token, v, err := crear(strings.ToLower(strings.TrimSpace(p.Nombre)), p.Alcance, time.Now())
	if err != nil {
		responder(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	codigo := Codigo{Host: a.Host, URL: a.URL, Token: token, Alcance: v.Alcance, Tipo: a.Tipo}.Codificar()
	responder(w, http.StatusCreated, map[string]any{"concedido": aDTO(v), "codigo": codigo})
}

func (a *API) revocarConcedido(w http.ResponseWriter, r *http.Request) {
	if !soloDeAqui(w, r) {
		return
	}
	if a.Guardia.Concedidos == nil {
		responder(w, http.StatusNotFound, map[string]string{"error": ErrNoExiste.Error()})
		return
	}
	v, err := a.Guardia.Concedidos.Revocar(r.PathValue("id"))
	if errors.Is(err, ErrNoExiste) {
		responder(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		responder(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	responder(w, http.StatusOK, aDTO(v))
}
