package integraciones

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/entorno/pmcliente"
	"github.com/antoniojosev/pm/client"
)

// PMPorDefecto es donde escucha el daemon de pm si PM_DAEMON_URL no dice otra cosa.
const PMPorDefecto = "http://127.0.0.1:9797"

// Estado es lo que se sabe de una integración en este host. «Disponible»
// false nunca es un error: es la respuesta normal de una máquina que no la
// tiene, y Motivo lo explica en una frase para la persona.
type Estado struct {
	Disponible bool   `json:"disponible"`
	Version    string `json:"version,omitempty"`
	// URL es la dirección del servicio (solo pm), sin credenciales.
	URL    string `json:"url,omitempty"`
	Motivo string `json:"motivo,omitempty"`
	// Detalle son capacidades finas (systemd: scope, memoria, cpu).
	Detalle map[string]bool `json:"detalle,omitempty"`
}

// Deteccion reúne el estado de todas las integraciones conocidas.
type Deteccion struct {
	Plataforma string    `json:"plataforma"`
	Detectado  time.Time `json:"detectado"`
	PM         Estado    `json:"pm"`
	Docker     Estado    `json:"docker"`
	Trapline   Estado    `json:"trapline"`
	Kip        Estado    `json:"kip"`
	Caddy      Estado    `json:"caddy"`
	Systemd    Estado    `json:"systemd"`
}

// Detector sondea el host. El valor cero detecta de verdad; los campos son
// puntos de inyección para las pruebas y para que quien lo monte sustituya un
// sondeo por uno más fino (p. ej. el de systemd de ejecutar).
type Detector struct {
	// Getenv lee el entorno del daemon (por defecto os.Getenv).
	Getenv func(string) string
	// Buscar halla un binario en el PATH (por defecto exec.LookPath).
	Buscar func(string) (string, error)
	// PM consulta /api/v1/version del daemon de pm en la URL dada.
	PM func(ctx context.Context, url string) (client.VersionInfo, error)
	// Docker comprueba el socket de Docker y devuelve su ruta.
	Docker func(ctx context.Context) (string, error)
	// Systemd sondea systemd de usuario.
	Systemd func(ctx context.Context) Estado
	// Espera acota cada sondeo de red o de socket (0 = 2 s).
	Espera time.Duration
	// EsperaSystemd acota el sondeo de systemd, que lanza procesos (0 = 10 s).
	EsperaSystemd time.Duration
	// Ahora da la hora (por defecto time.Now).
	Ahora func() time.Time
}

func (d *Detector) getenv(k string) string {
	if d.Getenv != nil {
		return d.Getenv(k)
	}
	return os.Getenv(k)
}

func (d *Detector) buscar(n string) (string, error) {
	if d.Buscar != nil {
		return d.Buscar(n)
	}
	return exec.LookPath(n)
}

func (d *Detector) espera() time.Duration {
	if d.Espera > 0 {
		return d.Espera
	}
	return 2 * time.Second
}

func (d *Detector) esperaSystemd() time.Duration {
	if d.EsperaSystemd > 0 {
		return d.EsperaSystemd
	}
	return 10 * time.Second
}

// Detectar sondea todas las integraciones a la vez. Nunca falla: lo que no
// está o no responde queda como no disponible, con su motivo.
func (d *Detector) Detectar(ctx context.Context) Deteccion {
	ahora := time.Now
	if d.Ahora != nil {
		ahora = d.Ahora
	}
	r := Deteccion{Plataforma: runtime.GOOS}
	var wg sync.WaitGroup
	lanzar := func(f func()) {
		wg.Add(1)
		go func() { defer wg.Done(); f() }()
	}
	lanzar(func() { r.PM = d.detectarPM(ctx) })
	lanzar(func() { r.Docker = d.detectarDocker(ctx) })
	lanzar(func() { r.Systemd = d.detectarSystemd(ctx) })
	r.Trapline = d.detectarBinario("trapline", "trapline")
	r.Kip = d.detectarBinario("kip", "kip")
	r.Caddy = d.detectarBinario("caddy", "caddy")
	wg.Wait()
	r.Detectado = ahora().UTC()
	return r
}

// URLPM resuelve dónde buscar el daemon de pm: PM_DAEMON_URL o el puerto por
// defecto. Devuelve la URL (sin barra final) o un error en frases si la
// variable no es una URL http utilizable.
func (d *Detector) URLPM() (string, error) {
	crudo := strings.TrimSpace(d.getenv("PM_DAEMON_URL"))
	if crudo == "" {
		return PMPorDefecto, nil
	}
	u, err := url.Parse(crudo)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("PM_DAEMON_URL no es una URL http(s) válida")
	}
	return strings.TrimRight(crudo, "/"), nil
}

func (d *Detector) detectarPM(ctx context.Context) Estado {
	base, err := d.URLPM()
	if err != nil {
		return Estado{Motivo: err.Error()}
	}
	st := Estado{URL: sinCredenciales(base)}
	ctx, cancel := context.WithTimeout(ctx, d.espera())
	defer cancel()
	consulta := d.PM
	if consulta == nil {
		consulta = func(ctx context.Context, u string) (client.VersionInfo, error) {
			return pmcliente.Nuevo(u).Version(ctx)
		}
	}
	v, err := consulta(ctx, base)
	if err != nil {
		var ve *client.VersionError
		switch {
		case errors.As(err, &ve) && ve.Got == 0:
			// pm anterior a v0.2: no publica /api/v1/version (su panel responde
			// HTML a cualquier ruta). No es «otra generación», es que falta la API.
			st.Motivo = "este pm no publica /api/v1/version (es anterior a la 0.2): actualiza pm"
		case errors.As(err, &ve) || errors.Is(err, client.ErrIncompatible):
			st.Version = v.Version
			st.Motivo = "pm responde con otra generación de su API (" + strconv.Itoa(v.API) + "; amnesia habla la " + strconv.Itoa(client.APIVersion) + "): actualiza pm o amnesia"
		case errors.Is(err, context.DeadlineExceeded):
			st.Motivo = "pm no respondió a tiempo en " + st.URL
		default:
			// El texto del error de red incluye la URL completa; la frase propia no.
			st.Motivo = "pm no responde en " + st.URL + " (no está corriendo, o lo que escucha ahí no es pm)"
		}
		return st
	}
	st.Disponible = true
	st.Version = v.Version
	return st
}

// sinCredenciales quita usuario, contraseña y consulta de una URL: es lo que
// se muestra en la API.
func sinCredenciales(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	return strings.TrimRight(u.String(), "/")
}

func (d *Detector) detectarDocker(ctx context.Context) Estado {
	ctx, cancel := context.WithTimeout(ctx, d.espera())
	defer cancel()
	comprobar := d.Docker
	if comprobar == nil {
		comprobar = func(ctx context.Context) (string, error) {
			c, err := docker.Nuevo("")
			if err != nil {
				return "", err
			}
			return c.Socket(), c.Disponible(ctx)
		}
	}
	if _, err := comprobar(ctx); err != nil {
		return Estado{Motivo: err.Error() + " (Docker es recomendado, no requerido)"}
	}
	return Estado{Disponible: true}
}

func (d *Detector) detectarBinario(nombre, programa string) Estado {
	if _, err := d.buscar(programa); err != nil {
		return Estado{Motivo: programa + " no está en el PATH"}
	}
	return Estado{Disponible: true}
}

func (d *Detector) detectarSystemd(ctx context.Context) Estado {
	ctx, cancel := context.WithTimeout(ctx, d.esperaSystemd())
	defer cancel()
	if d.Systemd != nil {
		return d.Systemd(ctx)
	}
	if runtime.GOOS != "linux" {
		return Estado{Motivo: "systemd solo existe en Linux"}
	}
	if _, err := d.buscar("systemd-run"); err != nil {
		return Estado{Motivo: "systemd-run no está instalado"}
	}
	if fi, err := os.Stat("/run/systemd/system"); err != nil || !fi.IsDir() {
		return Estado{Motivo: "este sistema no arrancó con systemd"}
	}
	return Estado{Disponible: true}
}

// Procesos decide qué implementación de procesos se usa: pedido es el valor de
// Config.Procesos (auto, propio o pm). Devuelve «propio» o «pm» y, si lo
// pedido no se puede cumplir, el motivo. Con pm apagado siempre sale «propio»:
// nada falla.
func Procesos(pedido string, pm Estado) (efectivo, motivo string) {
	switch pedido {
	case ProcesosPropio:
		return ProcesosPropio, ""
	case ProcesosPM:
		if pm.Disponible {
			return ProcesosPM, ""
		}
		return ProcesosPropio, "se pidió pm pero no está disponible: se usa la implementación propia"
	}
	if pm.Disponible {
		return ProcesosPM, ""
	}
	return ProcesosPropio, ""
}
