package orqapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/acceso"
)

// Vinculos responde los vínculos que el orquestador usa para hablar con otros
// daemons: añadir (con el código que da `amnesia link create`), listar, quitar y
// sugerir daemons de esta máquina aún sin vincular. Va bajo /api/acceso/: la
// guardia no deja que un vínculo gestione vínculos.
type Vinculos struct {
	Registro   *acceso.Vinculos
	HostPropio string
	URLPropia  string
	// Revisar avisa al orquestador de que cambiaron los vínculos (nil = espera a
	// su próximo ciclo).
	Revisar func()
	HTTP    *http.Client
	// Puertos que se sondean en loopback para sugerir (vacío = 9810–9839).
	Puertos []int
}

// VinculoDTO es un vínculo sin su token.
type VinculoDTO struct {
	Host     string    `json:"host"`
	URL      string    `json:"url"`
	Alcance  string    `json:"alcance"`
	Etiqueta string    `json:"etiqueta,omitempty"`
	Tipo     string    `json:"tipo,omitempty"`
	Agregado time.Time `json:"agregado"`
}

// Registrar monta las rutas.
func (v *Vinculos) Registrar(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/acceso/vinculos", v.listar)
	mux.HandleFunc("POST /api/acceso/vinculos", v.agregar)
	mux.HandleFunc("PATCH /api/acceso/vinculos/{host}", v.editar)
	mux.HandleFunc("DELETE /api/acceso/vinculos/{host}", v.quitar)
	mux.HandleFunc("GET /api/acceso/vinculos/sugerencias", v.sugerencias)
}

func (v *Vinculos) cliente() *http.Client {
	if v.HTTP != nil {
		return v.HTTP
	}
	return &http.Client{Timeout: 3 * time.Second}
}

func (v *Vinculos) avisar() {
	if v.Revisar != nil {
		v.Revisar()
	}
}

func (v *Vinculos) listar(w http.ResponseWriter, _ *http.Request) {
	out := []VinculoDTO{}
	for _, x := range v.Registro.Listar() {
		out = append(out, VinculoDTO{Host: x.Host, URL: x.URL, Alcance: x.Alcance, Etiqueta: x.Etiqueta, Tipo: x.Tipo, Agregado: x.Agregado})
	}
	responder(w, http.StatusOK, out)
}

// agregar comprueba el código contra el daemon que lo dio antes de guardarlo:
// que responda, que sea el host que dice y que acepte el token.
func (v *Vinculos) agregar(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Codigo   string `json:"codigo"`
		Etiqueta string `json:"etiqueta"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&p); err != nil {
		responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
		return
	}
	x, version, codigo, err := v.Agregar(r.Context(), p.Codigo, p.Etiqueta)
	if err != nil {
		responder(w, codigo, map[string]string{"error": err.Error()})
		return
	}
	responder(w, http.StatusCreated, map[string]string{"host": x.Host, "alcance": x.Alcance, "version": version})
}

// Agregar comprueba un código de vínculo contra el daemon que lo dio y lo guarda.
// Devuelve el vínculo, la versión del otro daemon y, si falla, el código HTTP que
// corresponde al error.
func (v *Vinculos) Agregar(ctx context.Context, codigo, etiqueta string) (acceso.Vinculo, string, int, error) {
	c, err := acceso.DecodificarCodigo(codigo)
	if err != nil {
		return acceso.Vinculo{}, "", http.StatusBadRequest, err
	}
	// Primero el caso más común: el código se pegó en el mismo daemon que lo dio
	// (p. ej. «amnesia link add» en la misma terminal donde se creó).
	if mismaURL(c.URL, v.URLPropia) {
		return acceso.Vinculo{}, "", http.StatusConflict, fmt.Errorf(
			"ese código lo dio este mismo daemon («%s»): pégalo en el orquestador, en el otro usuario o entorno (allí: «amnesia link add» o Configuración › Entornos › Vincular)", c.Host)
	}
	if c.Host == v.HostPropio {
		return acceso.Vinculo{}, "", http.StatusConflict, fmt.Errorf(
			"ese daemon se llama «%s», igual que este: cambia «host» en el config.yaml de uno de los dos (p. ej. %s-%s), reinícialo y crea el vínculo de nuevo",
			c.Host, c.Host, "trabajo")
	}
	version, err := v.comprobar(ctx, c)
	if err != nil {
		return acceso.Vinculo{}, "", http.StatusBadGateway, err
	}
	x := acceso.Vinculo{Host: c.Host, URL: c.URL, Token: c.Token, Alcance: c.Alcance, Etiqueta: strings.TrimSpace(etiqueta), Tipo: c.Tipo, Agregado: time.Now().UTC()}
	if err := v.Registro.Guardar(x); err != nil {
		return acceso.Vinculo{}, "", http.StatusInternalServerError, err
	}
	v.avisar()
	return x, version, http.StatusCreated, nil
}

func (v *Vinculos) comprobar(ctx context.Context, c acceso.Codigo) (string, error) {
	var salud struct {
		Host    string `json:"host"`
		Version string `json:"version"`
	}
	if err := v.get(ctx, c.URL+"/healthz", "", &salud); err != nil {
		return "", fmt.Errorf("el daemon de %s no responde en %s: %w", c.Host, c.URL, err)
	}
	if salud.Host != c.Host {
		return "", fmt.Errorf("en %s responde el host «%s», no «%s»", c.URL, salud.Host, c.Host)
	}
	// /api/workspaces lo permite todo vínculo, también los de solo ver.
	var wss json.RawMessage
	if err := v.get(ctx, c.URL+"/api/workspaces", c.Token, &wss); err != nil {
		var e *errHTTP
		if errors.As(err, &e) && e.codigo == http.StatusUnauthorized {
			return "", fmt.Errorf("%s no reconoce el código (¿revocado o de otro daemon?)", c.Host)
		}
		return "", fmt.Errorf("comprobando el vínculo con %s: %w", c.Host, err)
	}
	return salud.Version, nil
}

type errHTTP struct{ codigo int }

func (e *errHTTP) Error() string { return "HTTP " + strconv.Itoa(e.codigo) }

func (v *Vinculos) get(ctx context.Context, u, token string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := v.cliente().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return &errHTTP{res.StatusCode}
	}
	return json.NewDecoder(http.MaxBytesReader(nil, res.Body, 1<<20)).Decode(out)
}

func (v *Vinculos) editar(w http.ResponseWriter, r *http.Request) {
	x, ok := v.Registro.De(r.PathValue("host"))
	if !ok {
		responder(w, http.StatusNotFound, map[string]string{"error": acceso.ErrNoExiste.Error()})
		return
	}
	var p struct {
		Etiqueta *string `json:"etiqueta"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&p); err != nil || p.Etiqueta == nil {
		responder(w, http.StatusBadRequest, map[string]string{"error": "falta etiqueta"})
		return
	}
	x.Etiqueta = strings.TrimSpace(*p.Etiqueta)
	if len(x.Etiqueta) > 60 {
		responder(w, http.StatusBadRequest, map[string]string{"error": "la etiqueta es demasiado larga (60 como mucho)"})
		return
	}
	if err := v.Registro.Guardar(x); err != nil {
		responder(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	v.avisar()
	responder(w, http.StatusOK, VinculoDTO{Host: x.Host, URL: x.URL, Alcance: x.Alcance, Etiqueta: x.Etiqueta, Tipo: x.Tipo, Agregado: x.Agregado})
}

func (v *Vinculos) quitar(w http.ResponseWriter, r *http.Request) {
	x, err := v.Registro.Quitar(r.PathValue("host"))
	if errors.Is(err, acceso.ErrNoExiste) {
		responder(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		responder(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	v.avisar()
	responder(w, http.StatusOK, map[string]string{"host": x.Host})
}

// Sugerencia es un daemon de esta máquina que responde y no está vinculado.
type Sugerencia struct {
	URL     string `json:"url"`
	Host    string `json:"host"`
	Version string `json:"version,omitempty"`
}

// sugerencias sondea /healthz en los puertos de amnesia de loopback. Solo
// sugiere: vincular siempre pide el código del otro lado.
func (v *Vinculos) sugerencias(w http.ResponseWriter, r *http.Request) {
	puertos := v.Puertos
	if len(puertos) == 0 {
		for p := 9810; p < 9840; p++ {
			puertos = append(puertos, p)
		}
	}
	ya := map[string]bool{}
	for _, x := range v.Registro.Listar() {
		ya[x.Host] = true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	cli := &http.Client{Timeout: 700 * time.Millisecond}
	var (
		mu  sync.Mutex
		out = []Sugerencia{}
		wg  sync.WaitGroup
	)
	for _, p := range puertos {
		u := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(p))
		if mismaURL(u, v.URLPropia) {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, u+"/healthz", nil)
			if err != nil {
				return
			}
			res, err := cli.Do(req)
			if err != nil {
				return
			}
			defer res.Body.Close()
			var s struct {
				OK      bool   `json:"ok"`
				Host    string `json:"host"`
				Version string `json:"version"`
			}
			if res.StatusCode != http.StatusOK || json.NewDecoder(http.MaxBytesReader(nil, res.Body, 64<<10)).Decode(&s) != nil || !s.OK || s.Host == "" {
				return
			}
			if s.Host == v.HostPropio || ya[s.Host] {
				return
			}
			mu.Lock()
			out = append(out, Sugerencia{URL: u, Host: s.Host, Version: s.Version})
			mu.Unlock()
		}()
	}
	wg.Wait()
	responder(w, http.StatusOK, out)
}

func mismaURL(a, b string) bool {
	norm := func(s string) string {
		s = strings.TrimRight(strings.ToLower(s), "/")
		return strings.Replace(s, "://localhost:", "://127.0.0.1:", 1)
	}
	return a != "" && b != "" && norm(a) == norm(b)
}
