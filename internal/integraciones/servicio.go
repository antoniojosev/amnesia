package integraciones

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/gh"
)

// ErrWorkspaceDesconocido lo devuelve Servicio cuando se pide la configuración
// de un workspace que el daemon no tiene cargado.
var ErrWorkspaceDesconocido = errors.New("workspace desconocido")

// TTLPorDefecto es cuánto vale una detección: lo bastante corto para que
// arrancar pm o Docker se note pronto, lo bastante largo para que una interfaz
// que consulta a menudo no lance procesos cada vez.
const TTLPorDefecto = 10 * time.Second

// MinEntreSondeosPorDefecto es el tiempo mínimo entre dos sondeos completos
// aunque se pida refrescar: cada sondeo lanza procesos (systemd-run), y un GET
// local con ?refrescar=1 en bucle no debe convertirse en una avalancha de ellos.
const MinEntreSondeosPorDefecto = 2 * time.Second

// Servicio responde por las integraciones del daemon: detección cacheada y
// configuración efectiva por workspace.
type Servicio struct {
	Detector *Detector // nil = detección real
	// Daemon es la sección integraciones: de config.yaml.
	Daemon Config
	// Workspace devuelve la sección integraciones: de un workspace cargado.
	// Nil = ningún workspace aporta configuración propia.
	Workspace func(nombre string) (Config, bool)
	// TTL es la vigencia de la detección (0 = TTLPorDefecto).
	TTL time.Duration
	// MinEntreSondeos es lo mínimo que debe pasar desde el último sondeo para que
	// refrescar vuelva a sondear; antes de eso se devuelve el reciente
	// (0 = MinEntreSondeosPorDefecto).
	MinEntreSondeos time.Duration
	// SesionGitHub pregunta a gh por sus cuentas con un GH_CONFIG_DIR (vacío =
	// el de quien corre el daemon). Nil = no se informa de GitHub.
	SesionGitHub func(ctx context.Context, ghConfigDir string) (gh.Sesion, error)
	// GhConfigDir da el GH_CONFIG_DIR de un workspace (vacío = el por defecto).
	GhConfigDir func(workspace string) string

	mu    sync.Mutex
	cache Deteccion
	desde time.Time

	muPM    sync.Mutex
	pm      Estado
	pmDesde time.Time

	muGH sync.Mutex
	gh   map[string]cacheGitHub
}

func (s *Servicio) detector() *Detector {
	if s.Detector != nil {
		return s.Detector
	}
	return &Detector{}
}

// Detectar devuelve la detección vigente; con refrescar sondea de nuevo aunque
// la anterior no haya caducado, salvo que el último sondeo sea de hace menos de
// MinEntreSondeos. Las llamadas simultáneas comparten un solo sondeo.
func (s *Servicio) Detectar(ctx context.Context, refrescar bool) Deteccion {
	ttl := s.TTL
	if ttl <= 0 {
		ttl = TTLPorDefecto
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.desde.IsZero() {
		vigencia := ttl
		if refrescar {
			vigencia = s.MinEntreSondeos
			if vigencia <= 0 {
				vigencia = MinEntreSondeosPorDefecto
			}
		}
		if time.Since(s.desde) < vigencia {
			return s.cache
		}
	}
	// Los sondeos tienen su propio plazo; que el cliente que preguntó se vaya
	// no debe dejar en la caché una detección a medias.
	s.cache = s.detector().Detectar(context.WithoutCancel(ctx))
	s.desde = time.Now()
	return s.cache
}

// EstadoPM devuelve solo el estado de pm, con la misma vigencia que Detectar.
// Es lo que consultan los adaptadores en cada operación: sondear solo pm es mucho
// más barato que la detección completa (que lanza procesos para systemd).
func (s *Servicio) EstadoPM(ctx context.Context) Estado {
	ttl := s.TTL
	if ttl <= 0 {
		ttl = TTLPorDefecto
	}
	s.muPM.Lock()
	defer s.muPM.Unlock()
	if !s.pmDesde.IsZero() && time.Since(s.pmDesde) < ttl {
		return s.pm
	}
	s.pm = s.detector().detectarPM(context.WithoutCancel(ctx))
	s.pmDesde = time.Now()
	return s.pm
}

// Config devuelve la configuración efectiva de un workspace: la del daemon con
// lo que el workspace fije por encima. Con nombre vacío, la del daemon.
func (s *Servicio) Config(nombre string) (Config, error) {
	if nombre == "" {
		return s.Daemon, nil
	}
	if s.Workspace != nil {
		if c, ok := s.Workspace(nombre); ok {
			return Combinar(s.Daemon, c), nil
		}
	}
	return Config{}, ErrWorkspaceDesconocido
}

// ProcesosEfectivos dice qué implementación de procesos corresponde.
type ProcesosEfectivos struct {
	Pedido   string `json:"pedido"`
	Efectivo string `json:"efectivo"` // propio | pm
	Motivo   string `json:"motivo,omitempty"`
}

// Respuesta es el cuerpo de GET /api/integraciones.
type Respuesta struct {
	Plataforma string `json:"plataforma"`
	// Workspace es el workspace cuya configuración se resolvió; vacío = la del daemon.
	Workspace     string            `json:"workspace,omitempty"`
	Detectado     time.Time         `json:"detectado"`
	Integraciones Integraciones     `json:"integraciones"`
	Config        Resumen           `json:"config"`
	Procesos      ProcesosEfectivos `json:"procesos"`
	// GitHub es el detalle de gh para ese workspace (o el daemon): cuentas,
	// configuración y lo que se pierde sin él. Ausente si el daemon no lo informa.
	GitHub *GitHub `json:"github,omitempty"`
}

// Integraciones agrupa el estado por nombre, con claves estables en el JSON.
type Integraciones struct {
	PM       Estado `json:"pm"`
	Docker   Estado `json:"docker"`
	Trapline Estado `json:"trapline"`
	Kip      Estado `json:"kip"`
	Caddy    Estado `json:"caddy"`
	Systemd  Estado `json:"systemd"`
	// GitHub es la fila resumida; el detalle va en Respuesta.GitHub.
	GitHub *Estado `json:"github,omitempty"`
}

// estadoRuta dice si la ruta configurada de un programa es un ejecutable.
func estadoRuta(programa, ruta string) Estado {
	fi, err := os.Stat(ruta)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return Estado{Motivo: "la ruta configurada de " + programa + " no es un programa ejecutable"}
	}
	return Estado{Disponible: true}
}

// Respuesta arma la respuesta de la API para un workspace (vacío = daemon).
func (s *Servicio) Respuesta(ctx context.Context, workspace string, refrescar bool) (Respuesta, error) {
	cfg, err := s.Config(workspace)
	if err != nil {
		return Respuesta{}, err
	}
	d := s.Detectar(ctx, refrescar)
	// Un binario configurado por ruta (fuera del PATH) cuenta como detectado.
	if r := cfg.Errores; r.Proveedor == PresetTrapline && r.Ruta != "" {
		d.Trapline = estadoRuta("trapline", r.Ruta)
	}
	// Compartir e importar pueden apuntar a rutas de kip distintas: kip está
	// disponible si alguna sirve (compartir manda si las dos sirven o las dos fallan).
	var kip *Estado
	for _, r := range []Origen{cfg.Secretos.Compartir, cfg.Secretos.Traer} {
		if r.Proveedor == PresetKip && r.Ruta != "" {
			if e := estadoRuta("kip", r.Ruta); kip == nil || (e.Disponible && !kip.Disponible) {
				kip = &e
			}
		}
	}
	if kip != nil {
		d.Kip = *kip
	}
	g := s.GitHub(ctx, workspace, refrescar)
	var filaGH *Estado
	if g != nil {
		e := g.Resumen()
		filaGH = &e
	}
	pedido := cfg.ProcesosPedido()
	efectivo, motivo := Procesos(pedido, d.PM)
	return Respuesta{
		Plataforma: d.Plataforma,
		Workspace:  workspace,
		Detectado:  d.Detectado,
		Integraciones: Integraciones{
			PM: d.PM, Docker: d.Docker, Trapline: d.Trapline, Kip: d.Kip, Caddy: d.Caddy, Systemd: d.Systemd, GitHub: filaGH,
		},
		GitHub:   g,
		Config:   cfg.Resumen(),
		Procesos: ProcesosEfectivos{Pedido: pedido, Efectivo: efectivo, Motivo: motivo},
	}, nil
}
