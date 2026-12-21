package app

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/antoniojosev/amnesia/internal/ajustes"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/workspace"
	"gopkg.in/yaml.v3"
)

// Ajustes lee y cambia desde la interfaz los ajustes de config.yaml y del yaml
// de cada workspace (lista cerrada en el paquete ajustes). Los del host se
// aplican al reiniciar el daemon; los del workspace, al momento.
type Ajustes struct {
	Home       string        // el home de amnesia: <home>/config.yaml
	EnUso      config.Config // la config con la que arrancó este daemon
	Workspaces *Workspaces
}

// VistaAjustes es la respuesta de GET y PATCH de los ajustes.
type VistaAjustes struct {
	Archivo string         `json:"archivo"`
	Ajustes []ajustes.Def  `json:"ajustes"`
	Valores map[string]any `json:"valores"` // lo escrito en el archivo (lo que falta vale su defecto)
	// EnUso y Pendientes (solo del host): lo que usa el daemon ahora y las claves
	// cuyo valor del archivo aún no se aplica (hace falta reiniciar).
	EnUso      map[string]any `json:"en_uso,omitempty"`
	Pendientes []string       `json:"pendientes,omitempty"`
}

func (a *Ajustes) archivoHost() ajustes.Archivo {
	return ajustes.Archivo{
		Ruta: filepath.Join(a.Home, "config.yaml"), Defs: ajustes.Host, Crear: true, Migracion: config.Migracion,
		Validar: func(b []byte) error { _, err := config.Parsear(b); return err },
	}
}

// Host devuelve los ajustes del host.
func (a *Ajustes) Host() (VistaAjustes, error) {
	v, err := a.archivoHost().Leer()
	if err != nil {
		return VistaAjustes{}, err
	}
	return a.vistaHost(v), nil
}

// CambiarHost escribe los cambios en config.yaml. local = la petición viene de este equipo.
func (a *Ajustes) CambiarHost(cambios map[string]json.RawMessage, local bool) (VistaAjustes, error) {
	v, err := a.archivoHost().Cambiar(cambios, local)
	if err != nil {
		return VistaAjustes{}, err
	}
	return a.vistaHost(v), nil
}

func (a *Ajustes) vistaHost(valores map[string]any) VistaAjustes {
	arch := a.archivoHost()
	enUso := ajustes.ValoresDe(a.EnUso, ajustes.Host)
	out := VistaAjustes{Archivo: arch.Ruta, Ajustes: ajustes.Host, Valores: valores, EnUso: enUso}
	// Lo que cargaría el daemon con el archivo de ahora, comparado con lo que usa.
	if b, err := yaml.Marshal(valoresAnidados(valores)); err == nil {
		if c, err := config.Parsear(b); err == nil {
			cargaria := ajustes.ValoresDe(c, ajustes.Host)
			for _, d := range ajustes.Host {
				if d.Reinicio && fmt.Sprint(cargaria[d.Clave]) != fmt.Sprint(enUso[d.Clave]) {
					out.Pendientes = append(out.Pendientes, d.Clave)
				}
			}
		}
	}
	return out
}

func (a *Ajustes) archivoWorkspace(nombre string) (ajustes.Archivo, error) {
	ruta, err := workspace.RutaDe(a.Workspaces.Dir, nombre)
	if err != nil {
		return ajustes.Archivo{}, err
	}
	return ajustes.Archivo{
		Ruta: ruta, Defs: ajustes.Workspace, Migracion: workspace.Migracion,
		Validar: func(b []byte) error {
			var ws workspace.Workspace
			if err := yaml.Unmarshal(b, &ws); err != nil {
				return err
			}
			if ws.Nombre != nombre {
				return fmt.Errorf("el nombre del workspace no puede cambiar")
			}
			return workspace.Validar(ws)
		},
	}, nil
}

// Workspace devuelve los ajustes del workspace nombre.
func (a *Ajustes) Workspace(nombre string) (VistaAjustes, error) {
	arch, err := a.archivoWorkspace(nombre)
	if err != nil {
		return VistaAjustes{}, err
	}
	v, err := arch.Leer()
	if err != nil {
		return VistaAjustes{}, err
	}
	return VistaAjustes{Archivo: arch.Ruta, Ajustes: ajustes.Workspace, Valores: v}, nil
}

// CambiarWorkspace escribe los cambios en el yaml del workspace y lo recarga en
// caliente: las sesiones y tarjetas nuevas ya usan lo nuevo.
func (a *Ajustes) CambiarWorkspace(nombre string, cambios map[string]json.RawMessage, local bool) (VistaAjustes, error) {
	a.Workspaces.mu.Lock()
	defer a.Workspaces.mu.Unlock()
	arch, err := a.archivoWorkspace(nombre)
	if err != nil {
		return VistaAjustes{}, err
	}
	v, err := arch.Cambiar(cambios, local)
	if err != nil {
		return VistaAjustes{}, err
	}
	if err := a.Workspaces.recargarSinCandado(nombre); err != nil {
		return VistaAjustes{}, err
	}
	return VistaAjustes{Archivo: arch.Ruta, Ajustes: ajustes.Workspace, Valores: v}, nil
}

// recargarSinCandado vuelve a leer del disco el workspace nombre y lo activa,
// conservando el resto. Quien llama tiene c.mu.
func (c *Workspaces) recargarSinCandado(nombre string) error {
	wss, err := workspace.Cargar(c.Dir)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(wss, func(w workspace.Workspace) bool { return w.Nombre == nombre })
	if i < 0 {
		return fmt.Errorf("%w: %q", workspace.ErrNoExiste, nombre)
	}
	actuales := c.Trabajo.Workspaces()
	j := slices.IndexFunc(actuales, func(w workspace.Workspace) bool { return w.Nombre == nombre })
	if j < 0 {
		return fmt.Errorf("%w: %q", workspace.ErrNoExiste, nombre)
	}
	nuevos := slices.Clone(actuales)
	nuevos[j] = wss[i]
	c.Trabajo.UsarWorkspaces(nuevos)
	return nil
}

// valoresAnidados pasa {«a.b»: v} a {a: {b: v}} para volver a armar un yaml.
func valoresAnidados(planos map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range planos {
		m := out
		partes := splitPuntos(k)
		for _, p := range partes[:len(partes)-1] {
			sig, ok := m[p].(map[string]any)
			if !ok {
				sig = map[string]any{}
				m[p] = sig
			}
			m = sig
		}
		m[partes[len(partes)-1]] = v
	}
	return out
}

func splitPuntos(s string) []string {
	var out []string
	ini := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '.' {
			out = append(out, s[ini:i])
			ini = i + 1
		}
	}
	return append(out, s[ini:])
}
