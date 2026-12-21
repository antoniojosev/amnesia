package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// MaxCarpetas es el tope de entradas que devuelve ListarCarpetas.
const MaxCarpetas = 500

// Carpeta es un subdirectorio listable en el selector de carpetas.
type Carpeta struct {
	Nombre string `json:"nombre"`
	Ruta   string `json:"ruta"`
	Repo   bool   `json:"repo"`
	Oculta bool   `json:"oculta"`
}

// Listado es el contenido de una carpeta dentro del home. Padre va vacío en el home.
type Listado struct {
	Ruta     string    `json:"ruta"`
	Padre    string    `json:"padre"`
	Home     string    `json:"home"`
	Carpetas []Carpeta `json:"carpetas"`
	Truncado bool      `json:"truncado,omitempty"`
}

// dentroDe dice si ruta es dir o está debajo, con el separador del sistema. En
// Windows las rutas no distinguen mayúsculas (C:\Users = c:\users).
func dentroDe(ruta, dir string) bool {
	if runtime.GOOS == "windows" {
		ruta, dir = strings.ToLower(ruta), strings.ToLower(dir)
	}
	sep := string(filepath.Separator)
	return ruta == dir || strings.HasPrefix(ruta, strings.TrimSuffix(dir, sep)+sep)
}

// ListarCarpetas lista los subdirectorios de ruta (el home si va vacía), con la
// misma regla de RaizSegura: nada fuera del home tras resolver enlaces. Solo
// directorios, sin distinguir mayúsculas, y las ocultas (punto) al final.
// Lo ilegible se omite.
func ListarCarpetas(ruta, home string) (Listado, error) {
	h, err := filepath.EvalSymlinks(home)
	if err != nil || h == "" {
		return Listado{}, fmt.Errorf("%w: no se pudo resolver el home", ErrInvalido)
	}
	if strings.TrimSpace(ruta) == "" {
		ruta = h
	}
	if _, err := RaizSegura(ruta, h); err != nil {
		return Listado{}, fmt.Errorf("%w: %v", ErrInvalido, err)
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(ruta))
	if err != nil {
		return Listado{}, fmt.Errorf("%w: la carpeta no existe: %s", ErrInvalido, ruta)
	}
	l := Listado{Ruta: real, Home: h, Carpetas: []Carpeta{}}
	if real != h {
		l.Padre = filepath.Dir(real)
	}
	ents, err := os.ReadDir(real)
	if err != nil {
		return Listado{}, fmt.Errorf("%w: no se puede leer %s", ErrInvalido, real)
	}
	var visibles, ocultas []Carpeta
	for _, e := range ents {
		p := filepath.Join(real, e.Name())
		if e.Type()&os.ModeSymlink != 0 {
			// Un enlace cuenta si apunta a un directorio que sigue dentro del home.
			destino, err := filepath.EvalSymlinks(p)
			if err != nil || !dentroDe(destino, h) {
				continue
			}
		}
		if st, err := os.Stat(p); err != nil || !st.IsDir() {
			continue
		}
		c := Carpeta{Nombre: e.Name(), Ruta: p, Repo: EsCheckout(p), Oculta: strings.HasPrefix(e.Name(), ".")}
		if c.Oculta {
			ocultas = append(ocultas, c)
		} else {
			visibles = append(visibles, c)
		}
	}
	orden := func(s []Carpeta) {
		sort.SliceStable(s, func(i, j int) bool {
			a, b := strings.ToLower(s[i].Nombre), strings.ToLower(s[j].Nombre)
			if a != b {
				return a < b
			}
			return s[i].Nombre < s[j].Nombre
		})
	}
	orden(visibles)
	orden(ocultas)
	todas := append(visibles, ocultas...)
	if len(todas) > MaxCarpetas {
		todas, l.Truncado = todas[:MaxCarpetas], true
	}
	l.Carpetas = append(l.Carpetas, todas...)
	return l, nil
}

// CrearCarpeta crea el directorio ruta (absoluta): su padre debe existir dentro
// del home y el nombre ser un solo segmento válido. Devuelve la ruta creada;
// ErrDuplicado si ya existe.
func CrearCarpeta(ruta, home string) (string, error) {
	invalido := func(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInvalido, fmt.Sprintf(f, a...)) }
	if !filepath.IsAbs(ruta) {
		return "", invalido("la ruta debe ser absoluta")
	}
	ruta = filepath.Clean(ruta)
	nombre := filepath.Base(ruta)
	if nombre == "/" || nombre == "." || nombre == ".." || strings.ContainsRune(nombre, 0) || len(nombre) > 255 {
		return "", invalido("nombre de carpeta inválido")
	}
	padre, err := RaizSegura(filepath.Dir(ruta), home)
	if err != nil {
		return "", invalido("%v", err)
	}
	real, err := filepath.EvalSymlinks(padre)
	if err != nil {
		return "", invalido("la carpeta padre no existe")
	}
	destino := filepath.Join(real, nombre)
	if err := os.Mkdir(destino, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("%w: ya existe %s", ErrDuplicado, nombre)
		}
		return "", invalido("no se pudo crear la carpeta: %v", err)
	}
	return destino, nil
}
