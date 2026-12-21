// Package distribucion lleva a las sesiones de un workspace lo que amnesia les
// ofrece sin tocar jamás el repo de trabajo: los servidores MCP de amnesia y los
// agentes probador y mecánico. Todo va al directorio de configuración de Claude
// del workspace (identidad.claude_config_dir), que es de amnesia para ese
// workspace y no del repo.
//
//   - Servidores MCP: se anotan en «mcpServers» de <config_dir>/.claude.json, el
//     archivo donde Claude Code guarda los servidores MCP de alcance usuario.
//     (settings.json no los lee: se comprobó con `claude mcp list`.) Quedan
//     como `amnesia` (tarjeta y memoria) y `amnesia-env` (entorno), con la
//     sesión tomada de ${AMNESIA_SESSION}, que reciben las sesiones de agente
//     que lanza amnesia (los shells extra de una tarjeta no la reciben). Los
//     servidores están a la vista de cualquier `claude` con ese directorio,
//     pero solo funcionan en las sesiones lanzadas por amnesia; estas siguen
//     recibiéndolos además por --mcp-config, con su id explícito.
//   - Agentes: <config_dir>/agents/probador.md (Sonnet) y mecanico.md (Haiku).
//
// Sin claude_config_dir propio (el workspace usa ~/.claude) no se escribe nada:
// ese directorio es del usuario y sirve a todo lo que haga con Claude, no solo
// a amnesia. Lo que ya existe y no escribió amnesia no se pisa.
package distribucion

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/antoniojosev/amnesia/internal/acceso"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
)

// Nombres de los servidores MCP que amnesia distribuye.
const (
	ServidorTarjeta = "amnesia"     // card_*, mem_*, hilo_*
	ServidorEntorno = "amnesia-env" // env_*
)

// RutaMCPTarjeta y RutaMCPEntorno son donde el daemon sirve cada servidor.
const (
	RutaMCPTarjeta = "/mcp"
	RutaMCPEntorno = "/mcp-env"
)

// cabeceraSesion es la cabecera con la que cada servidor identifica la sesión
// (agente.CabeceraSesion; se repite aquí para que el paquete no dependa de él).
const cabeceraSesion = "X-Amnesia-Sesion"

// marca identifica un archivo de agente que escribió amnesia: solo esos se
// reescriben al actualizar.
const marca = "generado por amnesia"

//go:embed agentes/*.md
var agentesFS embed.FS

// Agentes son los nombres de los agentes que amnesia distribuye.
var Agentes = []string{"probador", "mecanico"}

// Resultado dice qué hizo Asegurar.
type Resultado struct {
	// Escritos son los agentes creados o actualizados.
	Escritos []string
	// Omitidos explica en una frase por qué algo no se tocó (ya existía y no es
	// de amnesia, no hay directorio propio…).
	Omitidos []string
	// MCP: se escribieron o actualizaron los servidores en .claude.json.
	MCP bool
}

// ServidoresMCP devuelve los servidores MCP de amnesia tal como se anotan en el
// directorio de configuración: la sesión sale de la variable de entorno
// AMNESIA_SESSION de la terminal (vacía si la terminal no es de una sesión).
func ServidoresMCP(urlDaemon string) map[string]any {
	base := strings.TrimRight(urlDaemon, "/")
	servidor := func(ruta string) map[string]any {
		return map[string]any{
			"type":    "http",
			"url":     base + ruta,
			"headers": acceso.ConAutorizacion(map[string]string{cabeceraSesion: "${AMNESIA_SESSION:-}"}),
		}
	}
	return map[string]any{
		ServidorTarjeta: servidor(RutaMCPTarjeta),
		ServidorEntorno: servidor(RutaMCPEntorno),
	}
}

// Asegurar deja en configDir los servidores MCP y los agentes de amnesia. Es
// idempotente: si ya está todo, no escribe nada. configDir debe ser absoluto;
// vacío no escribe nada (el workspace usa el directorio del usuario). Un error
// en una parte no impide la otra: se devuelve el primero.
func Asegurar(configDir, urlDaemon string) (Resultado, error) {
	var res Resultado
	if strings.TrimSpace(configDir) == "" {
		res.Omitidos = append(res.Omitidos, "el workspace no tiene claude_config_dir propio: no se toca el directorio de Claude del usuario")
		return res, nil
	}
	if !filepath.IsAbs(configDir) {
		return res, fmt.Errorf("claude_config_dir %q no es una ruta absoluta", configDir)
	}
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return res, fmt.Errorf("directorio de configuración de Claude: %w", err)
	}
	var primero error
	esc, omit, err := escribirAgentes(configDir)
	res.Escritos, res.Omitidos = esc, append(res.Omitidos, omit...)
	if err != nil {
		primero = err
	}
	if strings.TrimSpace(urlDaemon) != "" {
		cambio, err := asegurarMCP(configDir, ServidoresMCP(urlDaemon))
		res.MCP = cambio
		if err != nil && primero == nil {
			primero = err
		}
	}
	return res, primero
}

// escribirAgentes escribe probador.md y mecanico.md en <configDir>/agents.
func escribirAgentes(configDir string) (escritos, omitidos []string, err error) {
	dir := filepath.Join(configDir, "agents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, fmt.Errorf("directorio de agentes: %w", err)
	}
	for _, nombre := range Agentes {
		deseado, err := agentesFS.ReadFile("agentes/" + nombre + ".md")
		if err != nil {
			return escritos, omitidos, err
		}
		ruta := filepath.Join(dir, nombre+".md")
		actual, err := os.ReadFile(ruta)
		switch {
		case err == nil:
			if bytes.Equal(actual, deseado) {
				continue
			}
			if !bytes.Contains(actual[:min(len(actual), 2048)], []byte(marca)) {
				omitidos = append(omitidos, fmt.Sprintf("agents/%s.md ya existe y no lo escribió amnesia: no se toca", nombre))
				continue
			}
		case !errors.Is(err, fs.ErrNotExist):
			return escritos, omitidos, fmt.Errorf("leyendo agents/%s.md: %w", nombre, err)
		}
		if err := escribirAtomico(ruta, deseado, 0o644); err != nil {
			return escritos, omitidos, fmt.Errorf("escribiendo agents/%s.md: %w", nombre, err)
		}
		escritos = append(escritos, nombre)
	}
	return escritos, omitidos, nil
}

// intentosMCP es cuántas veces asegurarMCP relee el archivo si lo ve cambiar
// mientras prepara su escritura.
const intentosMCP = 4

// errArchivoCambio dice que el archivo cambió entre leerlo y renombrar el nuevo.
var errArchivoCambio = errors.New(".claude.json cambió mientras se preparaba su escritura")

// asegurarMCP anota los servidores en «mcpServers» de <configDir>/.claude.json
// sin tocar nada más del archivo (Claude Code guarda ahí su estado). Si el
// archivo existe y no es un objeto JSON, no se toca y se devuelve el error.
//
// Claude Code reescribe ese mismo archivo mientras hay sesiones abiertas del
// workspace. Para no pisar lo que guarde entre la lectura y el renombrado, justo
// antes de renombrar se vuelve a leer: si ya no es lo que se leyó, se rehace desde
// la lectura nueva. Queda una ventana mínima (entre esa comprobación y el
// renombrado, sin cerrojo compartido con Claude Code), y si el archivo no deja de
// cambiar se desiste con un error: el siguiente lanzamiento lo reintenta.
func asegurarMCP(configDir string, servidores map[string]any) (bool, error) {
	return asegurarMCPCon(configDir, servidores, nil)
}

// asegurarMCPCon es asegurarMCP con un gancho (para las pruebas) que corre tras
// cada lectura, antes de comprobar si el archivo cambió.
func asegurarMCPCon(configDir string, servidores map[string]any, trasLeer func()) (bool, error) {
	for i := 0; i < intentosMCP; i++ {
		cambio, err := intentarMCP(configDir, servidores, trasLeer)
		if !errors.Is(err, errArchivoCambio) {
			return cambio, err
		}
	}
	return false, fmt.Errorf("%w, y sigue cambiando: no se anotaron los servidores (se reintenta en el siguiente lanzamiento)", errArchivoCambio)
}

// intentarMCP es una lectura-modificación-escritura de .claude.json.
func intentarMCP(configDir string, servidores map[string]any, trasLeer func()) (bool, error) {
	ruta := filepath.Join(configDir, ".claude.json")
	raiz := map[string]json.RawMessage{}
	modo := os.FileMode(0o600)
	datos, err := os.ReadFile(ruta)
	switch {
	case err == nil:
		if st, e := os.Stat(ruta); e == nil {
			modo = st.Mode().Perm()
		}
		if len(bytes.TrimSpace(datos)) > 0 {
			if err := json.Unmarshal(datos, &raiz); err != nil || raiz == nil {
				return false, fmt.Errorf(".claude.json no es un objeto JSON: no se toca")
			}
		}
	case !errors.Is(err, fs.ErrNotExist):
		return false, fmt.Errorf("leyendo .claude.json: %w", err)
	}
	existia := err == nil
	if trasLeer != nil {
		trasLeer()
	}
	mcp := map[string]json.RawMessage{}
	if r, ok := raiz["mcpServers"]; ok && !bytes.Equal(bytes.TrimSpace(r), []byte("null")) {
		if err := json.Unmarshal(r, &mcp); err != nil || mcp == nil {
			return false, fmt.Errorf("mcpServers de .claude.json no es un objeto: no se toca")
		}
	}
	cambio := false
	for nombre, cfg := range servidores {
		b, err := json.Marshal(cfg)
		if err != nil {
			return false, err
		}
		if previo, ok := mcp[nombre]; ok && mismoJSON(previo, b) {
			continue
		}
		mcp[nombre], cambio = b, true
	}
	if !cambio {
		return false, nil
	}
	if raiz["mcpServers"], err = json.Marshal(mcp); err != nil {
		return false, err
	}
	salida, err := json.MarshalIndent(raiz, "", "  ")
	if err != nil {
		return false, err
	}
	// Lo leído sigue siendo lo que hay: si Claude Code guardó algo entre medias,
	// renombrar lo pisaría.
	sigueIgual := func() bool {
		ahora, err := os.ReadFile(ruta)
		if !existia {
			return errors.Is(err, fs.ErrNotExist)
		}
		return err == nil && bytes.Equal(ahora, datos)
	}
	err = escribirAtomicoSi(ruta, append(salida, '\n'), modo, sigueIgual)
	if errors.Is(err, errArchivoCambio) {
		return false, err
	}
	if err != nil {
		return false, fmt.Errorf("escribiendo .claude.json: %w", err)
	}
	return true, nil
}

// mismoJSON compara dos JSON por su valor, no por su texto.
func mismoJSON(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// escribirAtomico escribe en un temporal del mismo directorio y lo renombra: un
// lector (Claude Code) nunca ve el archivo a medias.
func escribirAtomico(ruta string, datos []byte, modo os.FileMode) error {
	return escribirAtomicoSi(ruta, datos, modo, nil)
}

// escribirAtomicoSi es escribirAtomico con una comprobación justo antes de
// renombrar: si devuelve false no se renombra y el error es errArchivoCambio.
func escribirAtomicoSi(ruta string, datos []byte, modo os.FileMode, vigente func() bool) error {
	f, err := os.CreateTemp(filepath.Dir(ruta), "."+filepath.Base(ruta)+".amnesia-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(datos); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(modo); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if vigente != nil && !vigente() {
		return errArchivoCambio
	}
	if err := os.Rename(tmp, ruta); err != nil {
		return err
	}
	ok = true
	return nil
}
