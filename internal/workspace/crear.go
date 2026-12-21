package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Errores de Nuevo: ErrInvalido es un dato mal puesto; ErrDuplicado, un choque
// con un workspace ya cargado.
var (
	ErrInvalido  = errors.New("workspace inválido")
	ErrDuplicado = errors.New("workspace duplicado")
)

var (
	nombreRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)
	prefijoRe = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,7}$`)
)

const (
	// DesdePuertos es el primer puerto de los rangos de workspaces creados desde la UI.
	DesdePuertos = 4700
	// AnchoPuertos es el tamaño de cada rango.
	AnchoPuertos = 100
	maxRepos     = 200
)

// Nuevo es la petición de crear un workspace.
type Nuevo struct {
	Nombre         string
	Prefijo        string
	Raiz           string
	Repos          []string
	Contexto       []string
	BasePorDefecto string
}

// Construir valida la petición contra los workspaces cargados y arma el Workspace
// con los valores por defecto. home acota dónde puede estar la raíz.
func Construir(n Nuevo, host, home string, existentes []Workspace) (Workspace, error) {
	invalido := func(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInvalido, fmt.Sprintf(f, a...)) }
	if !nombreRe.MatchString(n.Nombre) {
		return Workspace{}, invalido("el nombre va en minúsculas, dígitos y guiones (máx. 31)")
	}
	if !prefijoRe.MatchString(n.Prefijo) {
		return Workspace{}, invalido("el prefijo son 2 a 8 letras mayúsculas o dígitos, empezando por letra")
	}
	id := strings.ToLower(n.Prefijo)
	for _, e := range existentes {
		if e.Nombre == n.Nombre {
			return Workspace{}, fmt.Errorf("%w: ya existe un workspace %q", ErrDuplicado, n.Nombre)
		}
		if e.Tablero.ID == id || strings.EqualFold(e.Tablero.Prefijo, n.Prefijo) {
			return Workspace{}, fmt.Errorf("%w: el prefijo %s ya lo usa %q", ErrDuplicado, n.Prefijo, e.Nombre)
		}
	}
	raiz, err := RaizSegura(n.Raiz, home)
	if err != nil {
		return Workspace{}, invalido("%v", err)
	}
	for _, lista := range [][]string{n.Repos, n.Contexto} {
		for _, r := range lista {
			if !EsCheckout(filepath.Join(raiz, r)) || r != filepath.Base(r) {
				return Workspace{}, invalido("%q no es un repo git bajo %s", r, raiz)
			}
		}
	}
	ws := Workspace{
		Nombre: n.Nombre, Host: host, Raiz: raiz,
		Repos:     Repos{Gestionados: n.Repos, Contexto: n.Contexto},
		Worktrees: Worktrees{Ruta: "{repo}/.claude/worktrees/{slug}", Rama: "{tipo}/{slug}", BasePorDefecto: strings.TrimSpace(n.BasePorDefecto)},
		Puertos:   AsignarPuertos(existentes),
		Tablero:   Tablero{ID: id, Prefijo: n.Prefijo},
		Cierre:    Cierre{Modelo: "haiku"},
	}
	if err := Validar(ws); err != nil {
		return Workspace{}, fmt.Errorf("%w: %v", ErrInvalido, err)
	}
	return ws, nil
}

// RaizGestionada es la carpeta que amnesia propone y controla para un
// workspace: ~/amnesia/<nombre>. Se crea al crear el workspace si no existe.
func RaizGestionada(home, nombre string) string {
	if nombre == "" {
		nombre = "nuevo"
	}
	return filepath.Join(home, "amnesia", nombre)
}

// AsignarPuertos da el primer rango de 100 puertos desde 4700 que no solapa con
// ningún workspace cargado.
func AsignarPuertos(existentes []Workspace) Puertos {
	for desde := DesdePuertos; desde+AnchoPuertos-1 <= 65535; desde += AnchoPuertos {
		hasta := desde + AnchoPuertos - 1
		libre := true
		for _, e := range existentes {
			if desde <= e.Puertos.Hasta && e.Puertos.Desde <= hasta {
				libre = false
				break
			}
		}
		if libre {
			return Puertos{Desde: desde, Hasta: hasta}
		}
	}
	return Puertos{}
}

// RaizSegura exige una ruta absoluta, existente, directorio y dentro de home
// (tras resolver enlaces simbólicos). Devuelve la ruta limpia.
func RaizSegura(raiz, home string) (string, error) {
	if !filepath.IsAbs(raiz) {
		return "", errors.New("la raíz debe ser una ruta absoluta")
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(raiz))
	if err != nil {
		return "", fmt.Errorf("la raíz no existe: %s", raiz)
	}
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return "", fmt.Errorf("la raíz no es un directorio: %s", raiz)
	}
	h, err := filepath.EvalSymlinks(home)
	if err != nil || h == "" {
		return "", errors.New("no se pudo resolver el home")
	}
	if !dentroDe(real, h) {
		return "", fmt.Errorf("la raíz debe estar dentro de %s", home)
	}
	return filepath.Clean(raiz), nil
}

// EsCheckout dice si dir es un checkout principal (tiene .git como directorio).
func EsCheckout(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil && st.IsDir()
}

// SugerirRepos lista los subdirectorios inmediatos de raiz que son checkouts
// principales, ordenados y como mucho 200.
func SugerirRepos(raiz, home string) ([]string, error) {
	r, err := RaizSegura(raiz, home)
	if err != nil {
		return nil, err
	}
	ents, err := os.ReadDir(r)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, e := range ents {
		if EsCheckout(filepath.Join(r, e.Name())) {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	if len(out) > maxRepos {
		out = out[:maxRepos]
	}
	return out, nil
}

// Escribir guarda ws en <dir>/<nombre>.yaml sin pisar uno existente.
func Escribir(dir string, ws Workspace) error {
	b, err := yaml.Marshal(ws)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, ws.Nombre+".yaml"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%w: ya existe %s.yaml", ErrDuplicado, ws.Nombre)
		}
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(f.Name())
		return err
	}
	return f.Close()
}
