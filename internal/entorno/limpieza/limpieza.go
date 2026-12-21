// Package limpieza reconoce lo que sobra de los entornos: carpetas de estado y
// proyectos de Compose que amnesia creó y ninguna tarjeta reclama, y los
// worktrees de las «arenas» anteriores, que son de otros y solo se registran.
//
// Aquí no se borra nada de nadie: el paquete solo clasifica y da identificadores.
// La regla que lo gobierna es la del plan (E8): nada se borra sin la persona
// salvo lo que amnesia mismo creó, y lo que amnesia no creó se lista y no se toca.
package limpieza

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Tipos de huérfano.
const (
	// TipoEstado es una carpeta <home>/entornos/<workspace>/<slug> cuya tarjeta ya no existe.
	TipoEstado = "estado"
	// TipoCompose es un proyecto de Compose levantado por amnesia cuya tarjeta ya no existe.
	TipoCompose = "compose"
	// TipoArena es un worktree o una carpeta de una arena anterior (rama arena/*
	// o carpeta *-arena-*): no lo creó este amnesia y solo se registra.
	TipoArena = "arena"
)

// Origen dice quién creó lo que se lista.
const (
	// OrigenAmnesia: lo creó amnesia y puede borrarlo.
	OrigenAmnesia = "amnesia"
	// OrigenAjeno: lo creó otra persona o herramienta; solo se lista.
	OrigenAjeno = "ajeno"
)

// Huerfano es algo que sobra de un entorno.
type Huerfano struct {
	// ID identifica al huérfano en la API. Sale de lo que es (tipo, workspace y
	// clave), no de la ruta que viaja en la petición: borrar por ID nunca acepta
	// una ruta de quien pide.
	ID        string `json:"id"`
	Tipo      string `json:"tipo"`
	Workspace string `json:"workspace,omitempty"`
	// Nombre es el slug de la tarjeta (estado), el proyecto de Compose o el
	// nombre de la carpeta de la arena.
	Nombre string `json:"nombre"`
	// Ruta es la carpeta (estado y arena); vacía en Compose.
	Ruta string `json:"ruta,omitempty"`
	Repo string `json:"repo,omitempty"`
	Rama string `json:"rama,omitempty"`
	// Origen: OrigenAmnesia u OrigenAjeno.
	Origen string `json:"origen"`
	// Borrable es true solo si lo creó amnesia.
	Borrable bool `json:"borrable"`
	// Motivo explica por qué es huérfano y, si no es borrable, qué hacer.
	Motivo string `json:"motivo"`
}

// ID da el identificador estable de un huérfano: 16 hex del hash de sus datos.
func ID(tipo, workspace, clave string) string {
	h := sha256.Sum256([]byte(tipo + "\x00" + workspace + "\x00" + clave))
	return hex.EncodeToString(h[:8])
}

// Ordenar deja la lista en un orden estable: por tipo, workspace y nombre.
func Ordenar(hs []Huerfano) {
	sort.SliceStable(hs, func(i, j int) bool {
		a, b := hs[i], hs[j]
		if a.Tipo != b.Tipo {
			return a.Tipo < b.Tipo
		}
		if a.Workspace != b.Workspace {
			return a.Workspace < b.Workspace
		}
		return a.Nombre < b.Nombre
	})
}

// CarpetasSinTarjeta lista las subcarpetas de dir (la carpeta de estado de un
// workspace) para las que reclama devuelve false. Se saltan lo que empieza por
// «.» (carpetas internas de amnesia), los archivos y los enlaces simbólicos: un
// enlace nunca se considera una carpeta de estado, así que nunca se borra a
// través de él. Si dir no existe no hay nada.
func CarpetasSinTarjeta(dir string, reclama func(nombre string) bool) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range ents {
		n := e.Name()
		if strings.HasPrefix(n, ".") || !e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		if !reclama(n) {
			out = append(out, n)
		}
	}
	return out, nil
}

// EsArena dice si un worktree es de una arena anterior: su rama cuelga de
// «arena/» o su carpeta se llama «…-arena-…» (o empieza por «arena-»).
func EsArena(rama, ruta string) bool {
	if strings.HasPrefix(rama, "arena/") {
		return true
	}
	return NombreDeArena(filepath.Base(ruta))
}

// NombreDeArena dice si el nombre de una carpeta es el de una arena anterior
// (vitrina-arena-3, arena-qa…).
func NombreDeArena(nombre string) bool {
	n := strings.ToLower(nombre)
	return strings.Contains(n, "-arena-") || strings.HasPrefix(n, "arena-")
}

// CarpetasDeArena lista las carpetas de raiz (un solo nivel) con nombre de
// arena. Se saltan los enlaces simbólicos. Si raiz no existe no hay nada.
func CarpetasDeArena(raiz string) ([]string, error) {
	ents, err := os.ReadDir(raiz)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() && e.Type()&os.ModeSymlink == 0 && NombreDeArena(e.Name()) {
			out = append(out, filepath.Join(raiz, e.Name()))
		}
	}
	return out, nil
}

// MismaRuta compara dos rutas resolviendo enlaces simbólicos cuando se puede.
func MismaRuta(a, b string) bool {
	return Real(a) == Real(b)
}

// Real da la ruta limpia y, si existe, con los enlaces simbólicos resueltos.
func Real(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}
