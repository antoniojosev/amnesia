package workspace

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/antoniojosev/amnesia/internal/yamlmigra"
	"gopkg.in/yaml.v3"
)

// Contexto es la carpeta de contexto del workspace: una carpeta (no un repo) con
// instrucciones, agentes, comandos y documentos para los agentes, la que antes
// quedaba «una carpeta arriba de los repos». Cada sesión de claude del workspace
// la hereda: la ve sin pedir permiso, carga su CLAUDE.md, sus agentes y sus
// comandos, y resuelve desde ella las rutas relativas que aparezcan ahí.
type Contexto struct {
	Carpeta string `yaml:"folder,omitempty"`
	// MemoriaCompartida hace que todas las sesiones del workspace usen la
	// memoria automática de claude de la carpeta de contexto en vez de la de su
	// repo. Apagada por defecto: encenderla deja de mostrar la memoria propia de
	// cada repo.
	MemoriaCompartida bool `yaml:"shared_memory,omitempty"`
}

// CarpetaContexto devuelve la carpeta de contexto resuelta (sin enlaces), o ""
// si el workspace no tiene o ya no existe: una carpeta borrada no impide
// trabajar, solo deja de heredarse.
func (ws Workspace) CarpetaContexto() string {
	c := ws.Contexto.Carpeta
	if c == "" || !filepath.IsAbs(c) {
		return ""
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(c))
	if err != nil {
		return ""
	}
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return ""
	}
	return real
}

// MemoriaContexto es la carpeta de memoria automática de claude de la carpeta de
// contexto (el valor de autoMemoryDirectory), o "" si la memoria no se comparte.
func (ws Workspace) MemoriaContexto() string {
	c := ws.CarpetaContexto()
	if c == "" || !ws.Contexto.MemoriaCompartida {
		return ""
	}
	return filepath.Join(DirConfigClaude(ws.Identidad.ClaudeConfigDir), "projects", NombreProyectoClaude(c), "memory")
}

// DirConfigClaude es el CLAUDE_CONFIG_DIR efectivo: el del workspace o ~/.claude.
func DirConfigClaude(configDir string) string {
	if configDir != "" {
		return configDir
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ".claude"
	}
	return filepath.Join(h, ".claude")
}

var noProyecto = regexp.MustCompile(`[^A-Za-z0-9-]`)

// NombreProyectoClaude es el nombre de la carpeta que claude usa en projects/
// para un directorio de trabajo: cada carácter que no es letra, número o guion
// pasa a guion (/home/a/.x → -home-a--x).
func NombreProyectoClaude(dir string) string { return noProyecto.ReplaceAllString(dir, "-") }

// ContextoSeguro valida una carpeta de contexto pedida desde la interfaz y la
// devuelve limpia: absoluta, existente, dentro del home y sin ser el home ni un
// repo. Vacía es válida (quita la carpeta). Se guarda tal como la escribió la
// persona; los enlaces se resuelven al usarla.
func ContextoSeguro(carpeta, home string) (string, error) {
	if carpeta == "" {
		return "", nil
	}
	if !filepath.IsAbs(carpeta) {
		return "", fmt.Errorf("%w: la carpeta de contexto debe ser una ruta absoluta", ErrInvalido)
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(carpeta))
	if err != nil {
		return "", fmt.Errorf("%w: la carpeta de contexto no existe: %s", ErrInvalido, carpeta)
	}
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return "", fmt.Errorf("%w: la carpeta de contexto no es un directorio: %s", ErrInvalido, carpeta)
	}
	h, err := filepath.EvalSymlinks(home)
	if err != nil || h == "" {
		return "", errors.New("no se pudo resolver el home")
	}
	h = strings.TrimSuffix(h, "/")
	// El home entero no: cada agente leería sin preguntar todo lo del usuario.
	if real == h || !dentroDe(real, h) {
		return "", fmt.Errorf("%w: la carpeta de contexto debe estar dentro de %s (y no ser el home)", ErrInvalido, home)
	}
	if dentroDeRepo(real) {
		return "", fmt.Errorf("%w: %s está dentro de un repo git; la carpeta de contexto es una carpeta normal (los repos se añaden como repos)", ErrInvalido, carpeta)
	}
	return filepath.Clean(carpeta), nil
}

// dentroDeRepo dice si dir o alguna carpeta por encima tiene .git.
func dentroDeRepo(dir string) bool {
	for d := dir; ; {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return true
		}
		p := filepath.Dir(d)
		if p == d {
			return false
		}
		d = p
	}
}

// FijarContexto escribe el bloque contexto del workspace nombre en su yaml,
// editándolo en sitio (conserva comentarios). Carpeta vacía lo quita.
func FijarContexto(dir, nombre string, c Contexto) error {
	return editarYAML(dir, nombre, func(raiz *yaml.Node) error {
		quitarClave(raiz, "context")
		if c.Carpeta == "" {
			return nil
		}
		var n yaml.Node
		if err := n.Encode(c); err != nil {
			return err
		}
		raiz.Content = append(raiz.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "context"}, &n)
		return nil
	})
}

// RutaDe devuelve el yaml del workspace nombre dentro de dir (el archivo cuyo
// campo nombre coincide). Error envuelve ErrNoExiste si no está.
func RutaDe(dir, nombre string) (string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, e := range ents {
		if e.IsDir() || filepath.Ext(e.Name()) != ".yaml" {
			continue
		}
		ruta := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(ruta)
		if err != nil {
			return "", err
		}
		var doc yaml.Node
		if yaml.Unmarshal(b, &doc) != nil || len(doc.Content) == 0 {
			continue
		}
		yamlmigra.Migrar(&doc, Migracion)
		if v := valor(doc.Content[0], "name"); v != nil && v.Value == nombre {
			return ruta, nil
		}
	}
	return "", fmt.Errorf("%w: %q", ErrNoExiste, nombre)
}

// editarYAML busca en dir el yaml del workspace nombre, aplica f a su mapa raíz
// y lo reemplaza de forma atómica.
func editarYAML(dir, nombre string, f func(raiz *yaml.Node) error) error {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if e.IsDir() || filepath.Ext(e.Name()) != ".yaml" {
			continue
		}
		ruta := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(ruta)
		if err != nil {
			return err
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(b, &doc); err != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
			continue
		}
		yamlmigra.Migrar(&doc, Migracion)
		raiz := doc.Content[0]
		if v := valor(raiz, "name"); v == nil || v.Value != nombre {
			continue
		}
		if err := f(raiz); err != nil {
			return err
		}
		out, err := yaml.Marshal(&doc)
		if err != nil {
			return err
		}
		return reemplazar(ruta, out)
	}
	return fmt.Errorf("%w: %q", ErrNoExiste, nombre)
}

func quitarClave(m *yaml.Node, clave string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == clave {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

// CandidataContexto es una carpeta que podría ser la de contexto del workspace.
type CandidataContexto struct {
	Ruta string `json:"ruta"`
	// Sesiones de claude abiertas en esa carpeta.
	Sesiones int `json:"sesiones"`
	// Menciones: de las sesiones recientes revisadas, cuántas tocan repos del workspace.
	Menciones int `json:"menciones"`
	// Instrucciones: tiene CLAUDE.md, AGENTS.md o .claude/.
	Instrucciones bool `json:"instrucciones"`
	// Contiene: los repos del workspace viven dentro de ella.
	Contiene bool `json:"contiene"`
}

const (
	sesionesRevisadas = 8       // transcriptos recientes por carpeta que se leen
	bytesRevisados    = 4 << 20 // de cada uno, como mucho
)

// SugerirContexto propone carpetas de contexto para ws a partir de cómo trabaja
// la persona, no de cómo organiza sus carpetas: las carpetas desde donde abre
// claude que no son repos, que existen dentro del home y cuyas sesiones tocan
// los repos del workspace (o que los contienen). Ordenadas de más a menos
// probable; como mucho 5. Nunca aplica nada.
func SugerirContexto(ws Workspace, home string) []CandidataContexto {
	proyectos := filepath.Join(DirConfigClaude(ws.Identidad.ClaudeConfigDir), "projects")
	ents, err := os.ReadDir(proyectos)
	if err != nil {
		return nil
	}
	h, err := filepath.EvalSymlinks(home)
	if err != nil {
		return nil
	}
	h = strings.TrimSuffix(h, "/")
	raiz, _ := filepath.EvalSymlinks(ws.Raiz)
	var marcas [][]byte // rutas de los repos del workspace, tal como aparecen en un transcripto
	for _, r := range append(append([]string(nil), ws.Repos.Gestionados...), ws.Repos.Contexto...) {
		marcas = append(marcas, []byte(filepath.Join(ws.Raiz, r)))
		if raiz != "" && raiz != ws.Raiz {
			marcas = append(marcas, []byte(filepath.Join(raiz, r)))
		}
	}

	porRuta := map[string]*CandidataContexto{}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(proyectos, e.Name())
		trans := transcriptos(dir)
		if len(trans) == 0 {
			continue
		}
		cwd := cwdDe(trans)
		if cwd == "" {
			continue
		}
		real, err := filepath.EvalSymlinks(cwd)
		if err != nil || real == h || !dentroDe(real, h) || dentroDeRepo(real) {
			continue
		}
		if st, err := os.Stat(real); err != nil || !st.IsDir() {
			continue
		}
		c := porRuta[real]
		if c == nil {
			c = &CandidataContexto{Ruta: real, Instrucciones: tieneInstrucciones(real)}
			c.Contiene = raiz != "" && dentroDe(raiz, real)
			porRuta[real] = c
		}
		c.Sesiones += len(trans)
		for i, t := range trans {
			if i >= sesionesRevisadas {
				break
			}
			if menciona(t, marcas) {
				c.Menciones++
			}
		}
	}
	var out []CandidataContexto
	for _, c := range porRuta {
		if c.Menciones > 0 || c.Contiene {
			out = append(out, *c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Menciones != b.Menciones {
			return a.Menciones > b.Menciones
		}
		if a.Contiene != b.Contiene {
			return a.Contiene
		}
		if a.Sesiones != b.Sesiones {
			return a.Sesiones > b.Sesiones
		}
		return a.Ruta < b.Ruta
	})
	if len(out) > 5 {
		out = out[:5]
	}
	return out
}

// transcriptos lista los .jsonl de una carpeta de projects/, del más reciente al más viejo.
func transcriptos(dir string) []string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type t struct {
		ruta string
		mod  int64
	}
	var l []t
	for _, e := range ents {
		if e.IsDir() || filepath.Ext(e.Name()) != ".jsonl" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		l = append(l, t{filepath.Join(dir, e.Name()), info.ModTime().UnixNano()})
	}
	sort.Slice(l, func(i, j int) bool { return l[i].mod > l[j].mod })
	out := make([]string, len(l))
	for i, x := range l {
		out[i] = x.ruta
	}
	return out
}

// cwdDe saca el directorio de trabajo de la primera línea con "cwd" de los
// transcriptos (el nombre de la carpeta de projects/ no se puede invertir).
func cwdDe(trans []string) string {
	for i, t := range trans {
		if i >= 3 {
			break
		}
		f, err := os.Open(t)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(io.LimitReader(f, 1<<20))
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for n := 0; sc.Scan() && n < 50; n++ {
			if !bytes.Contains(sc.Bytes(), []byte(`"cwd"`)) {
				continue
			}
			var l struct {
				Cwd string `json:"cwd"`
			}
			if json.Unmarshal(sc.Bytes(), &l) == nil && filepath.IsAbs(l.Cwd) {
				f.Close()
				return l.Cwd
			}
		}
		f.Close()
	}
	return ""
}

func menciona(ruta string, marcas [][]byte) bool {
	if len(marcas) == 0 {
		return false
	}
	f, err := os.Open(ruta)
	if err != nil {
		return false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, bytesRevisados))
	if err != nil {
		return false
	}
	for _, m := range marcas {
		if bytes.Contains(b, m) {
			return true
		}
	}
	return false
}

func tieneInstrucciones(dir string) bool {
	for _, n := range []string{"CLAUDE.md", "AGENTS.md", ".claude"} {
		if _, err := os.Stat(filepath.Join(dir, n)); err == nil {
			return true
		}
	}
	return false
}
