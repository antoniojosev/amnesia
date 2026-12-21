package manifiesto

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/antoniojosev/amnesia/internal/archivos"
	"github.com/antoniojosev/amnesia/internal/yamlmigra"
)

// ErrNoExiste lo devuelve la resolución de un workspace o de un repo que el
// daemon no conoce: son un 404.
var ErrNoExiste = errors.New("no existe")

// maxPropio es el tamaño máximo del archivo propio que se lee.
const maxPropio = 256 << 10

// Servicio lee y guarda los manifiestos de entorno de los repos de los
// workspaces cargados.
type Servicio struct {
	// Dir es el directorio de workspaces (<home>/workspaces): el manifiesto
	// propio de cada repo vive en <Dir>/<workspace>/entornos/<repo>.yaml.
	Dir string
	// Repo devuelve la carpeta del checkout de un repo del workspace. Devuelve un
	// error que envuelve ErrNoExiste si el workspace o el repo no existen; es
	// quien decide qué repos son válidos (los del workspace), de modo que ni el
	// workspace ni el repo de la petición llegan a una ruta sin pasar por él.
	Repo func(workspace, repo string) (string, error)

	mu sync.Mutex // serializa las escrituras del archivo propio
}

// Respuesta es el cuerpo de GET y PUT /api/workspaces/{ws}/entornos/{repo}/manifiesto.
type Respuesta struct {
	Workspace string `json:"workspace"`
	Repo      string `json:"repo"`
	// Origen es el del manifiesto efectivo: «propio» si la persona guardó uno;
	// si no, el del borrador.
	Origen string `json:"origen"`
	// Efectivo es el manifiesto que se usa para arrancar: el propio, o el
	// borrador mientras nadie lo haya guardado.
	Efectivo Manifiesto `json:"efectivo"`
	// Propio es el guardado en el workspace (null si no hay).
	Propio *Manifiesto `json:"propio"`
	// Borrador es lo que se propone leyendo el repo ahora mismo.
	Borrador Manifiesto `json:"borrador"`
	Fuentes  Fuentes    `json:"fuentes"`
	Stacks   []string   `json:"stacks"`
	Avisos   []string   `json:"avisos"`
}

// Obtener lee el manifiesto de un repo: el propio, si lo hay, y el borrador.
func (s *Servicio) Obtener(workspace, repo string) (Respuesta, error) {
	dir, err := s.Repo(workspace, repo)
	if err != nil {
		return Respuesta{}, err
	}
	return s.obtener(workspace, repo, dir)
}

// EfectivoEn es el manifiesto con el que se arranca el entorno de una tarjeta:
// el propio del workspace, si lo hay, y si no el borrador que sale de leer dir,
// que es el worktree de la tarjeta y no el checkout del workspace (lo que un
// repo trae sin commitear no viaja al worktree, y es el worktree donde corre el
// entorno). El workspace y el repo se validan igual que en Obtener; dir lo
// decide quien llama, nunca una petición.
func (s *Servicio) EfectivoEn(workspace, repo, dir string) (Manifiesto, error) {
	if _, err := s.Repo(workspace, repo); err != nil {
		return Manifiesto{}, err
	}
	res, err := s.obtener(workspace, repo, dir)
	if err != nil {
		return Manifiesto{}, err
	}
	return res.Efectivo, nil
}

func (s *Servicio) obtener(workspace, repo, dir string) (Respuesta, error) {
	ruta, err := s.rutaPropio(workspace, repo)
	if err != nil {
		return Respuesta{}, err
	}
	a := analizar(nuevoRepo(dir))
	res := Respuesta{
		Workspace: workspace, Repo: repo, Origen: a.Borrador.Origen,
		Efectivo: a.Borrador, Borrador: a.Borrador, Fuentes: a.Fuentes,
		Stacks: nonNil(a.Stacks), Avisos: nonNil(a.Avisos),
	}
	propio, antiguas, err := leerPropio(ruta)
	switch {
	case err != nil:
		res.Avisos = append(res.Avisos, fmt.Sprintf("El manifiesto propio no se pudo leer y se ignora: %v", err))
	case propio != nil:
		res.Propio, res.Efectivo, res.Origen = propio, *propio, OrigenPropio
		if len(antiguas) > 0 {
			res.Avisos = append(res.Avisos, "El manifiesto propio usa claves antiguas ("+strings.Join(antiguas, ", ")+"); se lee igual y quedará con las nuevas al guardarlo.")
		}
	}
	return res, nil
}

// Guardar valida m y lo escribe como el manifiesto propio del repo, y devuelve
// el manifiesto tal como queda. El archivo se reemplaza de forma atómica con
// permisos 0600; nada se escribe en el repo. Los errores de validación
// envuelven ErrInvalido.
func (s *Servicio) Guardar(workspace, repo string, m Manifiesto) (Respuesta, error) {
	dir, err := s.Repo(workspace, repo)
	if err != nil {
		return Respuesta{}, err
	}
	ruta, err := s.rutaPropio(workspace, repo)
	if err != nil {
		return Respuesta{}, err
	}
	m.Origen = ""
	if err := m.Validar(); err != nil {
		return Respuesta{}, err
	}
	// Lo que el manifiesto señala dentro del repo no puede escapar por un enlace
	// simbólico (la comprobación léxica ya pasó). Puede no existir todavía.
	r := nuevoRepo(dir)
	rutas := append([]string{m.Dir, m.Devcontainer}, m.Compose...)
	if m.Receta != "" && !esAbsoluta(m.Receta) {
		rutas = append(rutas, m.Receta)
	}
	for _, rel := range rutas {
		if rel == "" {
			continue
		}
		if _, err := r.ruta(rel); err != nil {
			// Solo una ruta que escapa es un error de quien manda el manifiesto;
			// un fallo de E/S, de permisos o una raíz que ya no está es nuestro.
			if errors.Is(err, archivos.ErrRutaInvalida) {
				return Respuesta{}, fmt.Errorf("%w: %s sale del repo", ErrInvalido, rel)
			}
			return Respuesta{}, fmt.Errorf("comprobando %s: %w", rel, err)
		}
	}
	var buf bytes.Buffer
	buf.WriteString("# Manifiesto de entorno de " + repo + " (amnesia). Se puede editar a mano.\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(m); err != nil {
		return Respuesta{}, err
	}
	if err := enc.Close(); err != nil {
		return Respuesta{}, err
	}
	s.mu.Lock()
	err = escribirAtomico(ruta, buf.Bytes())
	s.mu.Unlock()
	if err != nil {
		return Respuesta{}, err
	}
	return s.Obtener(workspace, repo)
}

func nonNil(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// rutaPropio es el archivo del manifiesto propio. Los nombres ya vienen de
// Repo, pero esta ruta se arma con ellos, así que se vuelven a comprobar.
func (s *Servicio) rutaPropio(workspace, repo string) (string, error) {
	for _, n := range []string{workspace, repo} {
		if !servicioRe.MatchString(n) || n == "." || n == ".." {
			return "", fmt.Errorf("%w: nombre inválido", ErrNoExiste)
		}
	}
	return filepath.Join(s.Dir, workspace, "entornos", repo+".yaml"), nil
}

// leerPropio lee el manifiesto propio; nil sin error si no existe. Es
// tolerante con campos que esta versión no conoce (el archivo puede venir de
// una versión más nueva) pero no con un manifiesto inválido. Las claves
// antiguas se migran en memoria y se devuelven como antiguas;
// el archivo no se reescribe aquí: queda con las nuevas en el siguiente Guardar.
func leerPropio(ruta string) (m *Manifiesto, antiguas []string, err error) {
	st, err := os.Stat(ruta)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	if st.Size() > maxPropio {
		return nil, nil, errors.New("pesa demasiado")
	}
	b, err := os.ReadFile(ruta)
	if err != nil {
		return nil, nil, err
	}
	b, antiguas = yamlmigra.Bytes(b, Migracion)
	if len(antiguas) > 0 {
		slog.Warn("el manifiesto propio usa claves antiguas; se lee migrado en memoria", "archivo", ruta, "claves", strings.Join(antiguas, ", "))
	}
	var leido Manifiesto
	if err := yaml.Unmarshal(b, &leido); err != nil {
		return nil, nil, errors.New("YAML inválido: " + yamlMotivo(err))
	}
	if err := leido.Validar(); err != nil {
		return nil, nil, err
	}
	leido.Origen = OrigenPropio
	return &leido, antiguas, nil
}

// escribirAtomico escribe el archivo entero o no lo toca: temporal en la misma
// carpeta y renombrado. La carpeta y el archivo son solo de quien corre el daemon.
func escribirAtomico(ruta string, datos []byte) error {
	dir := filepath.Dir(ruta)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".manifiesto-*.tmp")
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if _, err := f.Write(datos); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), ruta); err != nil {
		return err
	}
	ok = true
	return nil
}
