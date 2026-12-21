package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/sensor"
)

// Dar contexto a un host remoto. Cuando alguien pregunta por la terminal (OSC 7600)
// desde un ssh, un contenedor o un pod, el daemon no responde sin que la persona
// lo confirme: crea un pedido en la misma ventana de los permisos («dar contexto a
// qa-server»), con «siempre para este host». Mientras nadie decide, la pregunta
// queda sin respuesta (quien pregunta espera una fracción de segundo y sigue sin
// contexto). Lo decidido vale así:
//
//   - aprobar: la próxima pregunta de esa terminal a ese destino se contesta (una vez,
//     dentro de VigenciaConcesion).
//   - siempre: ese destino queda autorizado para todas las terminales y se guarda en
//     disco (si el daemon tiene dónde); se quita desde la lista de reglas.
//   - rechazar: no se vuelve a preguntar por ese destino en esa terminal durante
//     EnfriamientoRechazo.
//
// El destino sale de la línea de comando del proceso en primer plano: es una
// etiqueta que da quien arma el comando, no una identidad verificada de la otra máquina.
// Lo autorizado es el par programa+destino («ssh:qa-server»): el «siempre» de un
// contenedor llamado web-1 no autoriza a «ssh web-1».

// TipoContexto marca, en Permiso y ReglaPermiso, la confirmación de dar contexto a un host.
const TipoContexto = "contexto"

// vigenciaPedido es VigenciaPedidoContexto; una variable para que las pruebas la acorten.
var vigenciaPedido = VigenciaPedidoContexto

const (
	// VigenciaPedidoContexto es cuánto espera una confirmación a que la persona la decida.
	VigenciaPedidoContexto = 5 * time.Minute
	// VigenciaConcesion es cuánto vale un «aprobar» antes de que quien preguntó vuelva a hacerlo.
	VigenciaConcesion = 10 * time.Minute
	// EnfriamientoRechazo es cuánto se deja de pedir confirmación tras un «rechazar».
	EnfriamientoRechazo = 10 * time.Minute
	// maxHostsFijos acota el archivo de hosts autorizados.
	maxHostsFijos = 500
)

// ContextoRemoto es una pregunta de la terminal que viene de otra máquina.
type ContextoRemoto struct {
	Terminal  string
	Workspace string
	Tarjeta   string
	// Programa es el que lleva la terminal a otra máquina (ssh, docker, kubectl…), en
	// minúsculas y sin «:». Destino es el host, contenedor o pod al que sale (en
	// minúsculas y sin caracteres de control). Se autorizan juntos.
	Programa string
	Destino  string
	// Detalle es lo que se le mostrará a la persona: qué se compartiría.
	Detalle string
}

// claveHost identifica lo que autoriza un «siempre»: el programa y el destino.
func claveHost(programa, destino string) string { return programa + ":" + destino }

func claveContexto(terminal, programa, destino string) string {
	return terminal + "\x00" + claveHost(programa, destino)
}

// programaValido: una etiqueta limpia y sin «:», que separa el programa del destino.
func programaValido(programa string) bool {
	return programa != "" && !strings.Contains(programa, ":") && sensor.LimpiarDestino(programa) == programa
}

// AutorizarContextoRemoto dice si la pregunta se puede contestar ahora. Si no, y
// no hay ya un pedido igual ni se rechazó hace poco, crea el pedido para la persona.
// Nunca autoriza nada por su cuenta: solo una regla «siempre» o un «aprobar» de la
// persona dejan pasar.
func (p *Permisos) AutorizarContextoRemoto(c ContextoRemoto) bool {
	// Un destino que no es una etiqueta limpia (con controles, con «=», o que Tachar
	// modificaría) podría ser un secreto de la línea de comando: nunca se muestra ni se guarda.
	if p == nil || c.Terminal == "" || c.Destino == "" || sensor.LimpiarDestino(c.Destino) != c.Destino || !programaValido(c.Programa) {
		return false
	}
	clave := claveContexto(c.Terminal, c.Programa, c.Destino)
	ahora := p.ahora()
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.hostsFijos[claveHost(c.Programa, c.Destino)]; ok {
		return true
	}
	if hasta, ok := p.concesiones[clave]; ok {
		delete(p.concesiones, clave)
		if ahora.Before(hasta) {
			return true
		}
	}
	if hasta, ok := p.rechazos[clave]; ok {
		if ahora.Before(hasta) {
			return false
		}
		delete(p.rechazos, clave)
	}
	for _, pd := range p.pendientes {
		if pd.Tipo == TipoContexto && pd.Terminal == c.Terminal && pd.Programa == c.Programa && pd.Destino == c.Destino {
			return false
		}
	}
	if len(p.pendientes) >= MaxPermisosPendientes {
		return false
	}
	if p.pendientes == nil {
		p.pendientes = map[string]*pendiente{}
	}
	perm := Permiso{
		ID: nuevoID(), Sesion: c.Terminal, Terminal: c.Terminal, Workspace: c.Workspace, Tarjeta: c.Tarjeta,
		Agente: "terminal", Herramienta: "dar contexto a " + c.Destino + " (" + c.Programa + ")", Detalle: c.Detalle,
		Tipo: TipoContexto, Programa: c.Programa, Destino: c.Destino, Fecha: ahora,
	}
	pd := &pendiente{Permiso: perm}
	id := perm.ID
	pd.vence = time.AfterFunc(vigenciaPedido, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if x, ok := p.pendientes[id]; ok && x == pd {
			delete(p.pendientes, id)
			p.avisar()
		}
	})
	p.pendientes[id] = pd
	p.avisar()
	return false
}

// resolverContexto aplica la decisión sobre una confirmación de contexto. Con p.mu tomado.
func (p *Permisos) resolverContexto(pd *pendiente, decision string) {
	if pd.vence != nil {
		pd.vence.Stop()
	}
	delete(p.pendientes, pd.ID)
	ahora := p.ahora()
	clave := claveContexto(pd.Terminal, pd.Programa, pd.Destino)
	switch decision {
	case DecisionAprobar:
		if p.concesiones == nil {
			p.concesiones = map[string]time.Time{}
		}
		p.concesiones[clave] = ahora.Add(VigenciaConcesion)
	case DecisionRechazar:
		if p.rechazos == nil {
			p.rechazos = map[string]time.Time{}
		}
		p.rechazos[clave] = ahora.Add(EnfriamientoRechazo)
	case DecisionSiempre:
		p.fijarHost(pd.Programa, pd.Destino, pd.Workspace)
		p.guardarHosts()
	}
	p.avisar()
}

// fijarHost deja el par programa+destino autorizado (una sola regla por par). Con p.mu tomado.
func (p *Permisos) fijarHost(programa, destino, workspace string) {
	clave := claveHost(programa, destino)
	if _, ya := p.hostsFijos[clave]; ya {
		return
	}
	if p.hostsFijos == nil {
		p.hostsFijos = map[string]string{}
	}
	if p.reglas == nil {
		p.reglas = map[string]ReglaPermiso{}
	}
	id := nuevoID()
	p.hostsFijos[clave] = id
	p.reglas[id] = ReglaPermiso{
		ID: id, Workspace: workspace, Herramienta: "contexto a " + destino + " (" + programa + ")",
		Tipo: TipoContexto, Programa: programa, Destino: destino, Desde: p.ahora(),
	}
}

// olvidarContexto olvida las concesiones y los rechazos de la terminal (se cerró). Con p.mu tomado.
func (p *Permisos) olvidarContexto(terminal string) {
	prefijo := terminal + "\x00"
	cambio := false
	for k := range p.concesiones {
		if strings.HasPrefix(k, prefijo) {
			delete(p.concesiones, k)
		}
	}
	for k := range p.rechazos {
		if strings.HasPrefix(k, prefijo) {
			delete(p.rechazos, k)
		}
	}
	for id, pd := range p.pendientes {
		if pd.Tipo == TipoContexto && pd.Terminal == terminal {
			if pd.vence != nil {
				pd.vence.Stop()
			}
			delete(p.pendientes, id)
			cambio = true
		}
	}
	if cambio {
		p.avisar()
	}
}

// ---- Hosts «siempre» en disco ----

// archivoHosts es lo que se guarda: solo pares «programa:destino», nunca nada de la sesión.
type archivoHosts struct {
	Version int      `json:"version"`
	Hosts   []string `json:"hosts"`
}

// UsarArchivoHosts hace que los hosts «siempre» se guarden en ruta y carga los que
// ya hubiera. Un archivo que no existe no es un error; uno ilegible sí (y no se
// pisa: la persona decide qué hacer con él). ruta vacía = solo en memoria.
func (p *Permisos) UsarArchivoHosts(ruta string) error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.archivoHost = ruta
	if ruta == "" {
		return nil
	}
	b, err := os.ReadFile(ruta)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		p.archivoHost = ""
		return fmt.Errorf("leer los hosts autorizados: %w", err)
	}
	var a archivoHosts
	if err := json.Unmarshal(b, &a); err != nil {
		p.archivoHost = ""
		return fmt.Errorf("los hosts autorizados de %s no son JSON válido: %w", ruta, err)
	}
	for i, h := range a.Hosts {
		if i >= maxHostsFijos {
			break
		}
		// Cada entrada es «programa:destino»; una sin programa no se sabe a qué autoriza y se ignora.
		prog, dest, ok := strings.Cut(strings.ToLower(strings.TrimSpace(h)), ":")
		if ok && programaValido(prog) && dest != "" && sensor.LimpiarDestino(dest) == dest {
			p.fijarHost(prog, dest, "")
		}
	}
	return nil
}

// guardarHosts escribe los hosts «siempre» (en un archivo temporal que luego reemplaza
// al otro, con permisos de solo la persona). Un fallo no deshace la decisión: el host
// sigue autorizado hasta que el daemon se apague. Con p.mu tomado.
func (p *Permisos) guardarHosts() {
	if p.archivoHost == "" {
		return
	}
	hosts := make([]string, 0, len(p.hostsFijos))
	for h := range p.hostsFijos {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	b, _ := json.MarshalIndent(archivoHosts{Version: 1, Hosts: hosts}, "", "  ")
	if err := os.MkdirAll(filepath.Dir(p.archivoHost), 0o700); err != nil {
		return
	}
	tmp := p.archivoHost + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, p.archivoHost); err != nil {
		_ = os.Remove(tmp)
	}
}
