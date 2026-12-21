// Package archivos da acceso acotado a los archivos de una raíz (worktree o
// checkout de un repo): listar un nivel, leer, escribir, crear y buscar. La
// raíz la decide el daemon; aquí solo llegan rutas RELATIVAS que se validan
// contra escapes (`..`, absolutas, symlinks) y nunca se entra en `.git`.
package archivos

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	// MaxTam es el tamaño máximo de un archivo que se lee o escribe.
	MaxTam = 2 << 20
	// TipoWorktree / TipoRepo dicen de dónde sale la raíz.
	TipoWorktree = "worktree"
	TipoRepo     = "repo"

	sondaBinario = 8 << 10
)

var (
	ErrRutaInvalida = errors.New("ruta inválida")
	ErrNoExiste     = errors.New("no existe")
	ErrExiste       = errors.New("ya existe")
	ErrSoloLectura  = errors.New("raíz de solo lectura")
	ErrGrande       = errors.New("archivo demasiado grande")
	ErrEsDir        = errors.New("es un directorio")
	ErrConsulta     = errors.New("consulta inválida")
)

// Raiz es el directorio sobre el que se opera.
type Raiz struct {
	Dir         string
	Tipo        string // TipoWorktree | TipoRepo
	SoloLectura bool
	Git         Git
}

// Entrada es un hijo directo de un directorio.
type Entrada struct {
	Nombre string `json:"nombre"`
	Ruta   string `json:"ruta"` // relativa a la raíz, con "/"
	Dir    bool   `json:"dir"`
	Marca  string `json:"marca"` // M | A | U | D | ""
}

// Listado es un nivel del árbol.
type Listado struct {
	Tipo        string    `json:"raiz_tipo"`
	SoloLectura bool      `json:"solo_lectura"`
	Rama        string    `json:"rama"`
	Entradas    []Entrada `json:"entradas"`
	// Carpeta es la ruta absoluta de la raíz en este host: la interfaz la usa
	// para abrir las rutas absolutas que imprime una terminal.
	Carpeta string `json:"carpeta,omitempty"`
}

// Contenido es un archivo leído.
type Contenido struct {
	Ruta            string `json:"ruta"`
	Contenido       string `json:"contenido"`
	Tam             int64  `json:"tam"`
	Binario         bool   `json:"binario"`
	Lenguaje        string `json:"lenguaje"`
	LineasCambiadas []int  `json:"lineas_cambiadas"`
	Nuevo           bool   `json:"nuevo"` // sin seguimiento: todas las líneas son nuevas
}

// limpiar valida una ruta relativa y la devuelve normalizada ("" = la raíz).
func limpiar(rel string) (string, error) {
	if strings.ContainsRune(rel, 0) || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: %q", ErrRutaInvalida, rel)
	}
	c := filepath.Clean(filepath.FromSlash(rel))
	if c == "." {
		return "", nil
	}
	for _, p := range strings.Split(c, string(filepath.Separator)) {
		if p == ".." || p == ".git" {
			return "", fmt.Errorf("%w: %q", ErrRutaInvalida, rel)
		}
	}
	return filepath.ToSlash(c), nil
}

// resolver devuelve la ruta absoluta real (symlinks resueltos) de rel y su forma
// limpia. El destino puede no existir (se resuelve el ancestro más cercano).
func (r Raiz) resolver(rel string) (abs, limpia string, err error) {
	limpia, err = limpiar(rel)
	if err != nil {
		return "", "", err
	}
	raiz, err := filepath.EvalSymlinks(r.Dir)
	if err != nil {
		return "", "", fmt.Errorf("raíz: %w", err)
	}
	abs = filepath.Join(raiz, filepath.FromSlash(limpia))
	real, resto := abs, ""
	for {
		e, err := filepath.EvalSymlinks(real)
		if err == nil {
			real = e
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", "", err
		}
		padre := filepath.Dir(real)
		if padre == real {
			return "", "", fmt.Errorf("%w: %q", ErrRutaInvalida, rel)
		}
		resto = filepath.Join(filepath.Base(real), resto)
		real = padre
	}
	real = filepath.Join(real, resto)
	dentro, err := filepath.Rel(raiz, real)
	if err != nil || dentro == ".." || strings.HasPrefix(dentro, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("%w: sale de la raíz", ErrRutaInvalida)
	}
	if dentro != "." {
		for _, p := range strings.Split(dentro, string(filepath.Separator)) {
			if p == ".git" {
				return "", "", fmt.Errorf("%w: .git", ErrRutaInvalida)
			}
		}
	}
	return real, limpia, nil
}

// Listar devuelve un nivel del árbol: carpetas primero, luego archivos, cada
// grupo alfabético. `.git` no aparece.
func (r Raiz) Listar(dir string) (Listado, error) {
	abs, limpia, err := r.resolver(dir)
	if err != nil {
		return Listado{}, err
	}
	ents, err := os.ReadDir(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Listado{}, ErrNoExiste
		}
		return Listado{}, fmt.Errorf("%w: %v", ErrRutaInvalida, err)
	}
	marcas := r.Git.estado(r.Dir)
	out := make([]Entrada, 0, len(ents))
	for _, e := range ents {
		if e.Name() == ".git" {
			continue
		}
		esDir := e.IsDir()
		if e.Type()&fs.ModeSymlink != 0 {
			if st, err := os.Stat(filepath.Join(abs, e.Name())); err == nil {
				esDir = st.IsDir()
			}
		}
		ruta := e.Name()
		if limpia != "" {
			ruta = limpia + "/" + e.Name()
		}
		out = append(out, Entrada{Nombre: e.Name(), Ruta: ruta, Dir: esDir, Marca: marcas.de(ruta, esDir)})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		a, b := strings.ToLower(out[i].Nombre), strings.ToLower(out[j].Nombre)
		if a != b {
			return a < b
		}
		return out[i].Nombre < out[j].Nombre
	})
	return Listado{Tipo: r.Tipo, SoloLectura: r.SoloLectura, Rama: r.Git.rama(r.Dir), Entradas: out, Carpeta: r.Dir}, nil
}

// Leer devuelve un archivo de texto con sus líneas cambiadas respecto a HEAD.
func (r Raiz) Leer(ruta string) (Contenido, error) {
	abs, limpia, err := r.resolver(ruta)
	if err != nil {
		return Contenido{}, err
	}
	if limpia == "" {
		return Contenido{}, ErrEsDir
	}
	st, err := os.Stat(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Contenido{}, ErrNoExiste
		}
		return Contenido{}, err
	}
	if st.IsDir() {
		return Contenido{}, ErrEsDir
	}
	if st.Size() > MaxTam {
		return Contenido{}, ErrGrande
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return Contenido{}, err
	}
	c := Contenido{Ruta: limpia, Tam: int64(len(b)), Lenguaje: Lenguaje(limpia), LineasCambiadas: []int{}}
	if esBinario(b) {
		c.Binario = true
		return c, nil
	}
	c.Contenido = string(b)
	if r.Git.seguido(r.Dir, limpia) {
		c.LineasCambiadas = r.Git.lineasCambiadas(r.Dir, limpia)
	} else {
		c.Nuevo = true
	}
	return c, nil
}

func esBinario(b []byte) bool {
	s := b
	if len(s) > sondaBinario {
		s = s[:sondaBinario]
	}
	for _, x := range s {
		if x == 0 {
			return true
		}
	}
	return !utf8.Valid(b)
}

// Escribir guarda el contenido de forma atómica (temporal + rename) conservando
// el modo. Crea los directorios padre solo si crear.
func (r Raiz) Escribir(ruta, contenido string, crear bool) error {
	if r.SoloLectura {
		return ErrSoloLectura
	}
	if len(contenido) > MaxTam {
		return ErrGrande
	}
	abs, limpia, err := r.resolver(ruta)
	if err != nil {
		return err
	}
	if limpia == "" {
		return ErrEsDir
	}
	modo := os.FileMode(0o644)
	if st, err := os.Stat(abs); err == nil {
		if st.IsDir() {
			return ErrEsDir
		}
		modo = st.Mode().Perm()
	}
	padre := filepath.Dir(abs)
	if _, err := os.Stat(padre); err != nil {
		if !crear {
			return ErrNoExiste
		}
		if err := os.MkdirAll(padre, 0o755); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(padre, ".amnesia-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(contenido); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(modo); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), abs)
}

// Crear crea un archivo vacío o una carpeta (con sus padres). ErrExiste si ya está.
func (r Raiz) Crear(ruta string, dir bool) error {
	if r.SoloLectura {
		return ErrSoloLectura
	}
	abs, limpia, err := r.resolver(ruta)
	if err != nil {
		return err
	}
	if limpia == "" {
		return ErrExiste
	}
	if _, err := os.Lstat(abs); err == nil {
		return ErrExiste
	}
	if dir {
		return os.MkdirAll(abs, 0o755)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(abs, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return ErrExiste
		}
		return err
	}
	return f.Close()
}
