package acceso

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Clase dice con qué credencial llegó una petición.
type Clase string

const (
	// ClaseLocal: el token del daemon (CLI, hooks, agentes que lanzó este daemon).
	ClaseLocal Clase = "local"
	// ClasePersona: la cookie del navegador.
	ClasePersona Clase = "persona"
	// ClaseVinculo: el token de un vínculo concedido a otro daemon.
	ClaseVinculo Clase = "vinculo"
	// ClaseAnonima: sin credencial; solo existe en modo permisivo.
	ClaseAnonima Clase = "anonima"
)

// CabeceraOrigen es cómo un orquestador (o el propio daemon, para su asistente)
// declara quién está detrás de la petición: persona (la interfaz), agente-general
// (el asistente de la Terminal general y sus herramientas) o cli. Solo se cree a
// quien llega con el token del daemon o de un vínculo; a los demás se les quita.
const CabeceraOrigen = "X-Amnesia-Origen"

// Valores de CabeceraOrigen.
const (
	OrigenPersona       = "persona"
	OrigenAgenteGeneral = "agente-general"
	OrigenCLI           = "cli"
)

// Quien es lo que la guardia sabe de una petición autenticada.
type Quien struct {
	Clase Clase
	// Vinculo y Alcance, solo para ClaseVinculo.
	Vinculo string
	Alcance string
	// Origen es la CabeceraOrigen aceptada ("" = no declarada).
	Origen string
}

// EsAgenteGeneral dice si la petición la hace el asistente de la Terminal general.
func (q Quien) EsAgenteGeneral() bool { return q.Origen == OrigenAgenteGeneral }

type claveQuien struct{}

// DeContexto devuelve quién hizo la petición (ok=false si no pasó por la guardia).
func DeContexto(ctx context.Context) (Quien, bool) {
	q, ok := ctx.Value(claveQuien{}).(Quien)
	return q, ok
}

// ConQuien guarda q en el contexto (para pruebas y para llamadas internas).
func ConQuien(ctx context.Context, q Quien) context.Context {
	return context.WithValue(ctx, claveQuien{}, q)
}

// Guardia es el middleware de autenticación del daemon.
type Guardia struct {
	Token string
	Modo  string // ModoExigir (o "") | ModoPermisivo
	// Concedidos son los vínculos que este daemon dio a otros (nil = ninguno).
	Concedidos *Concedidos
	// Exento dice qué rutas no piden credencial (además de /healthz y el canje).
	Exento func(*http.Request) bool
	Log    *slog.Logger
	// Ahora, para pruebas.
	Ahora func() time.Time

	mu       sync.Mutex
	codigos  map[string]time.Time
	avisados map[string]time.Time
}

// RutaEntrar es donde el navegador canjea el código de un uso.
const RutaEntrar = "/acceso/entrar"

// rutas sin credencial. /healthz dice que hay un daemon y su versión: es lo que
// usa el sondeo de vínculos y no expone datos.
func (g *Guardia) exenta(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if r.URL.Path == "/healthz" || r.URL.Path == RutaEntrar {
		return true
	}
	return g.Exento != nil && g.Exento(r)
}

func (g *Guardia) ahora() time.Time {
	if g.Ahora != nil {
		return g.Ahora()
	}
	return time.Now()
}

func (g *Guardia) log() *slog.Logger {
	if g.Log != nil {
		return g.Log
	}
	return slog.Default()
}

// Autenticar dice quién es la petición (ok=false = sin credencial válida).
func (g *Guardia) Autenticar(r *http.Request) (Quien, bool) {
	if t := Bearer(r.Header.Get("Authorization")); t != "" {
		if Iguales(t, g.Token) {
			return Quien{Clase: ClaseLocal}, true
		}
		if g.Concedidos != nil {
			if v, ok := g.Concedidos.Validar(t, g.ahora()); ok {
				return Quien{Clase: ClaseVinculo, Vinculo: v.Nombre, Alcance: v.Alcance}, true
			}
		}
		return Quien{}, false
	}
	if c, err := r.Cookie(NombreCookie); err == nil {
		if _, ok := CookieValida(g.Token, c.Value, g.ahora()); ok {
			return Quien{Clase: ClasePersona, Origen: OrigenPersona}, true
		}
	}
	return Quien{}, false
}

// Envolver protege h: lo que no está exento exige credencial (o, en modo
// permisivo, se anota). Deja en el contexto quién es y limpia las cabeceras que
// solo puede poner alguien de confianza.
func (g *Guardia) Envolver(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g.exenta(r) {
			r.Header.Del(CabeceraOrigen)
			h.ServeHTTP(w, r)
			return
		}
		q, ok := g.Autenticar(r)
		if !ok {
			if g.Modo == ModoPermisivo {
				g.avisarAnonima(r)
				q = Quien{Clase: ClaseAnonima}
			} else {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("WWW-Authenticate", `Bearer realm="amnesia"`)
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"falta la credencial de amnesia: abre la interfaz con «amnesia open» o usa el token del daemon","codigo":"sin_credencial"}` + "\n"))
				return
			}
		}
		switch q.Clase {
		case ClaseLocal, ClaseVinculo:
			if o := r.Header.Get(CabeceraOrigen); o == OrigenPersona || o == OrigenAgenteGeneral || o == OrigenCLI {
				q.Origen = o
			}
		}
		r.Header.Del(CabeceraOrigen)
		if q.Clase == ClaseVinculo {
			if !g.permitidoAlVinculo(q, r) {
				http.Error(w, `{"error":"el vínculo de `+q.Vinculo+` no permite esto (alcance `+q.Alcance+`)","codigo":"fuera_de_alcance"}`, http.StatusForbidden)
				return
			}
			// Para este daemon, lo que llega por un vínculo nunca es local: los
			// ajustes del host (configapi) y lo que mira los saltos lo tratan como
			// reenviado.
			r.Header.Set("Forwarded", "for=vinculo")
		}
		if q.Clase == ClasePersona {
			g.renovarCookie(w, r)
		}
		h.ServeHTTP(w, r.WithContext(ConQuien(r.Context(), q)))
	})
}

// permitidoAlVinculo aplica el alcance. Un vínculo nunca gestiona el acceso del
// daemon (ni crea, ni revoca, ni pide códigos para el navegador). Con alcance
// de solo ver, solo lo que el orquestador necesita para la Mesa.
func (g *Guardia) permitidoAlVinculo(q Quien, r *http.Request) bool {
	p := r.URL.Path
	if strings.HasPrefix(p, "/api/acceso/") || p == "/api/acceso" {
		return false
	}
	if q.Alcance == AlcanceControl {
		return true
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	return rutaDeSoloVer(p)
}

// rutaDeSoloVer: tableros, tarjetas, sesiones y estado. Nada de terminales,
// archivos, git, memoria ni entornos.
func rutaDeSoloVer(p string) bool {
	switch p {
	case "/api/workspaces", "/api/tableros", "/api/sesiones", "/api/sesiones/ws", "/api/version", "/api/yo":
		return true
	}
	if r, ok := strings.CutPrefix(p, "/api/tableros/"); ok {
		partes := strings.Split(r, "/")
		switch len(partes) {
		case 1: // /api/tableros/{t}
			return partes[0] != ""
		case 2: // /api/tableros/{t}/ws | /tarjetas
			return partes[1] == "ws" || partes[1] == "tarjetas"
		case 3: // /api/tableros/{t}/tarjetas/{id}
			return partes[1] == "tarjetas" && partes[2] != ""
		}
	}
	return false
}

// renovarCookie extiende la cookie cuando le queda menos de la mitad.
func (g *Guardia) renovarCookie(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(NombreCookie)
	if err != nil {
		return
	}
	caduca, ok := CookieValida(g.Token, c.Value, g.ahora())
	if !ok || caduca.Sub(g.ahora()) > DuracionCookie/2 {
		return
	}
	g.PonerCookie(w, r)
}

// PonerCookie da al navegador una cookie nueva.
func (g *Guardia) PonerCookie(w http.ResponseWriter, r *http.Request) {
	caduca := g.ahora().Add(DuracionCookie)
	http.SetCookie(w, &http.Cookie{
		Name: NombreCookie, Value: Cookie(g.Token, caduca), Path: "/",
		Expires: caduca, HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: r.TLS != nil,
	})
}

// avisarAnonima anota en el log una petición sin credencial (modo permisivo),
// una vez cada 10 minutos por método, ruta y cliente.
func (g *Guardia) avisarAnonima(r *http.Request) {
	ruta := r.URL.Path
	if i := strings.Index(strings.TrimPrefix(ruta, "/"), "/"); i >= 0 {
		if j := strings.Index(ruta[i+2:], "/"); j >= 0 {
			ruta = ruta[:i+2+j]
		}
	}
	clave := r.Method + " " + ruta + " " + r.UserAgent()
	g.mu.Lock()
	if g.avisados == nil {
		g.avisados = map[string]time.Time{}
	}
	ultimo, visto := g.avisados[clave]
	if visto && g.ahora().Sub(ultimo) < 10*time.Minute {
		g.mu.Unlock()
		return
	}
	g.avisados[clave] = g.ahora()
	g.mu.Unlock()
	g.log().Warn("petición sin credencial (auth: permissive)", "metodo", r.Method, "ruta", r.URL.Path, "cliente", r.UserAgent())
}

// DuracionCodigo es cuánto vale un código de `amnesia open` sin canjear.
const DuracionCodigo = 2 * time.Minute

// NuevoCodigo crea un código de un solo uso para entrar desde el navegador.
func (g *Guardia) NuevoCodigo() (string, error) {
	c, err := Aleatorio(24)
	if err != nil {
		return "", err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.codigos == nil {
		g.codigos = map[string]time.Time{}
	}
	ahora := g.ahora()
	for k, exp := range g.codigos {
		if !ahora.Before(exp) {
			delete(g.codigos, k)
		}
	}
	g.codigos[c] = ahora.Add(DuracionCodigo)
	return c, nil
}

// Canjear consume un código: true si existía y no había caducado.
func (g *Guardia) Canjear(codigo string) bool {
	if codigo == "" {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for k, exp := range g.codigos {
		if Iguales(k, codigo) {
			delete(g.codigos, k)
			return g.ahora().Before(exp)
		}
	}
	return false
}
