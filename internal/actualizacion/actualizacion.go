// Package actualizacion avisa de versiones nuevas de amnesia.
//
// El daemon consulta la última release publicada en GitHub como mucho una vez al
// día (la primera, un minuto después de arrancar) y guarda lo que vio en
// <home>/actualizacion.json, para que reiniciar no vuelva a preguntar. Solo
// contacta con api.github.com, sin credenciales ni datos de quien lo usa (la
// cabecera User-Agent lleva la versión). Sin red o si GitHub no contesta, no pasa
// nada: se reintenta en una hora.
//
// Se apaga con «updates.check: false» en config.yaml. Un binario sin versión
// publicada (compilado a mano: «dev» o un hash de git) no consulta: no hay con qué
// comparar.
package actualizacion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// APIPorDefecto es la release más reciente (sin borradores ni prereleases) del repo.
const APIPorDefecto = "https://api.github.com/repos/antoniojosev/amnesia/releases/latest"

// Estado es lo que la interfaz necesita para avisar.
type Estado struct {
	// Activa: la comprobación está encendida y la versión instalada es comparable.
	Activa bool   `json:"activa"`
	Actual string `json:"actual"`
	// Ultima es la última versión publicada que se vio, si alguna vez se consultó.
	Ultima string `json:"ultima,omitempty"`
	// Hay: Ultima es más nueva que Actual.
	Hay bool `json:"hay"`
	// Seguridad: las notas de Ultima traen una sección «Security».
	Seguridad  bool      `json:"seguridad"`
	URL        string    `json:"url,omitempty"`
	Publicada  time.Time `json:"publicada,omitzero"`
	Comprobada time.Time `json:"comprobada,omitzero"`
}

// visto es lo que se guarda en disco de la última consulta con respuesta.
type visto struct {
	Tag        string    `json:"tag"`
	URL        string    `json:"url"`
	Seguridad  bool      `json:"seguridad"`
	Publicada  time.Time `json:"publicada"`
	Comprobada time.Time `json:"comprobada"`
}

// Comprobador consulta GitHub en segundo plano y responde el Estado.
type Comprobador struct {
	Actual string // version.Version
	Activa bool   // updates.check
	Ruta   string // archivo de caché (<home>/actualizacion.json)
	// Opcionales (las pruebas los fijan).
	API     string        // APIPorDefecto
	Cliente *http.Client  // con un plazo de 15 s
	Cada    time.Duration // 24 h entre consultas con respuesta
	Espera  time.Duration // 1 min tras arrancar
	Ahora   func() time.Time
	Log     *slog.Logger

	mu    sync.Mutex
	v     visto
	leido bool
}

const reintento = time.Hour

func (c *Comprobador) ahora() time.Time {
	if c.Ahora != nil {
		return c.Ahora()
	}
	return time.Now()
}

func (c *Comprobador) log() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}

// activa dice si hay algo que comprobar.
func (c *Comprobador) activa() bool {
	_, ok := parsear(c.Actual)
	return c.Activa && ok
}

// Estado devuelve lo último que se sabe, sin consultar la red.
func (c *Comprobador) Estado() Estado {
	c.cargar()
	c.mu.Lock()
	v := c.v
	c.mu.Unlock()
	e := Estado{Activa: c.activa(), Actual: c.Actual}
	if !e.Activa || v.Tag == "" {
		return e
	}
	e.Ultima, e.URL, e.Publicada, e.Comprobada = v.Tag, v.URL, v.Publicada, v.Comprobada
	e.Hay = MasNueva(v.Tag, c.Actual)
	e.Seguridad = e.Hay && v.Seguridad
	return e
}

// Correr consulta al ritmo de Cada hasta que ctx se cancela. Sin nada que
// comprobar vuelve enseguida.
func (c *Comprobador) Correr(ctx context.Context) {
	if !c.activa() {
		return
	}
	c.cargar()
	espera := c.Espera
	if espera == 0 {
		espera = time.Minute
	}
	c.mu.Lock()
	if hasta := c.v.Comprobada.Add(c.cada()).Sub(c.ahora()); hasta > espera {
		espera = hasta
	}
	c.mu.Unlock()
	for {
		t := time.NewTimer(espera)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		if err := c.Consultar(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			c.log().Debug("comprobando versión nueva", "err", err.Error())
			espera = reintento
			continue
		}
		espera = c.cada()
	}
}

func (c *Comprobador) cada() time.Duration {
	if c.Cada > 0 {
		return c.Cada
	}
	return 24 * time.Hour
}

// Consultar pregunta a GitHub ahora y guarda la respuesta.
func (c *Comprobador) Consultar(ctx context.Context) error {
	api := c.API
	if api == "" {
		api = APIPorDefecto
	}
	cli := c.Cliente
	if cli == nil {
		cli = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "amnesia/"+c.Actual)
	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	ahora := c.ahora().UTC()
	if resp.StatusCode == http.StatusNotFound {
		// Aún no hay ninguna release publicada: cuenta como consulta con respuesta.
		return c.guardar(visto{Comprobada: ahora})
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub respondió %s", resp.Status)
	}
	var r struct {
		Tag       string    `json:"tag_name"`
		URL       string    `json:"html_url"`
		Cuerpo    string    `json:"body"`
		Publicada time.Time `json:"published_at"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r); err != nil {
		return fmt.Errorf("leyendo la release: %w", err)
	}
	if _, ok := parsear(r.Tag); !ok {
		return fmt.Errorf("la última release no tiene una versión válida: %q", r.Tag)
	}
	if !strings.HasPrefix(r.URL, "https://github.com/") {
		r.URL = ""
	}
	return c.guardar(visto{Tag: r.Tag, URL: r.URL, Seguridad: TraeSeguridad(r.Cuerpo), Publicada: r.Publicada, Comprobada: ahora})
}

func (c *Comprobador) cargar() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.leido || c.Ruta == "" {
		return
	}
	c.leido = true
	b, err := os.ReadFile(c.Ruta)
	if err != nil {
		return
	}
	var v visto
	if json.Unmarshal(b, &v) == nil {
		c.v = v
	}
}

func (c *Comprobador) guardar(v visto) error {
	c.mu.Lock()
	c.v, c.leido = v, true
	c.mu.Unlock()
	if c.Ruta == "" {
		return nil
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.Ruta), ".actualizacion-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return errors.Join(os.Chmod(tmp.Name(), 0o600), os.Rename(tmp.Name(), c.Ruta))
}

// Manejador sirve el Estado en JSON (GET /api/actualizacion).
func (c *Comprobador) Manejador() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(c.Estado())
	})
}

var seccionSeguridad = regexp.MustCompile(`(?mi)^#{2,4}\s*security\b`)

// TraeSeguridad dice si las notas de una release tienen una sección «Security»
// (el formato del CHANGELOG).
func TraeSeguridad(notas string) bool { return seccionSeguridad.MatchString(notas) }

// version es X.Y.Z más si es una prerelease (v1.2.0-rc.1).
type version struct {
	n   [3]int
	pre bool
}

// parsear lee «v1.2.3», «1.2.3», «v1.2.3-rc.1» o lo que da git describe tras un
// tag («v1.2.3-4-gabc123», «v1.2.3-dirty»). Lo de git describe es posterior a la
// versión, no una prerelease. «dev» o un hash suelto no son versiones.
func parsear(s string) (version, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	nucleo, resto, _ := strings.Cut(s, "-")
	partes := strings.Split(nucleo, ".")
	if len(partes) != 3 {
		return version{}, false
	}
	var v version
	for i, p := range partes {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || p == "" {
			return version{}, false
		}
		v.n[i] = n
	}
	if resto != "" {
		r := []rune(resto)
		v.pre = unicode.IsLetter(r[0]) && !strings.HasPrefix(resto, "dirty")
	}
	return v, true
}

// MasNueva dice si la versión a es posterior a b. Si alguna no se entiende, no.
func MasNueva(a, b string) bool {
	va, okA := parsear(a)
	vb, okB := parsear(b)
	if !okA || !okB {
		return false
	}
	for i := range 3 {
		if va.n[i] != vb.n[i] {
			return va.n[i] > vb.n[i]
		}
	}
	// Mismo número: la versión final gana a su prerelease.
	return !va.pre && vb.pre
}
