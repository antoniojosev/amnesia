package domain

import (
	"fmt"
	"regexp"
	"strings"
)

// RolColumna marca columnas con significado para las reglas. Una columna sin rol
// es solo una posición del flujo. El diseño completo de columnas por tablero
// está pendiente (sesión de diseño); estos roles son el mínimo que exigen las
// reglas ya decididas.
type RolColumna string

// Los valores se guardan en inglés. Los tableros escritos antes del cambio de
// idioma traen los valores viejos (`revision`, `hecho`, `descartada`); se
// aceptan al leer (JSON, yaml, texto) y se normalizan a los nuevos, así que el
// resto del código compara siempre contra las constantes.
const (
	RolNinguno    RolColumna = ""
	RolEnCurso    RolColumna = "in-progress"
	RolRevision   RolColumna = "review"
	RolHecho      RolColumna = "done"
	RolDescartada RolColumna = "discarded"
)

// rolesViejos traduce los valores anteriores al cambio de idioma.
var rolesViejos = map[string]RolColumna{
	"revision":   RolRevision,
	"hecho":      RolHecho,
	"descartada": RolDescartada,
	"en-curso":   RolEnCurso,
}

// Normalizar devuelve el valor vigente del rol: traduce los valores viejos y
// deja los demás tal cual (sin espacios ni mayúsculas).
func (r RolColumna) Normalizar() RolColumna {
	v := strings.ToLower(strings.TrimSpace(string(r)))
	if n, ok := rolesViejos[v]; ok {
		return n
	}
	return RolColumna(v)
}

// Es compara dos roles tras normalizarlos.
func (r RolColumna) Es(o RolColumna) bool { return r.Normalizar() == o.Normalizar() }

// UnmarshalText normaliza al leer desde JSON, yaml o cualquier formato de texto.
func (r *RolColumna) UnmarshalText(b []byte) error {
	*r = RolColumna(b).Normalizar()
	return nil
}

// MarshalText escribe siempre el valor vigente.
func (r RolColumna) MarshalText() ([]byte, error) { return []byte(r.Normalizar()), nil }

type Columna struct {
	ID     string     `json:"id"`
	Nombre string     `json:"nombre"`
	Rol    RolColumna `json:"rol,omitempty"`
}

// Tablero define columnas (ordenadas: el orden es el sentido de avance) y personas.
type Tablero struct {
	ID       string    `json:"id"`
	Prefijo  string    `json:"prefijo"`
	Nombre   string    `json:"nombre"`
	Columnas []Columna `json:"columnas"`
	Personas []string  `json:"personas"`
}

// ColumnasBase es el set por defecto de un tablero nuevo.
func ColumnasBase() []Columna {
	return []Columna{
		{ID: "backlog", Nombre: "Backlog"},
		{ID: "por-hacer", Nombre: "Por hacer"},
		{ID: "en-curso", Nombre: "En curso", Rol: RolEnCurso},
		{ID: "revision", Nombre: "Revisión", Rol: RolRevision},
		{ID: "hecho", Nombre: "Hecho", Rol: RolHecho},
		{ID: "descartada", Nombre: "Descartada", Rol: RolDescartada},
	}
}

var rePrefijo = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,7}$`)

// Validar comprueba que el tablero es coherente.
func (t Tablero) Validar() error {
	if t.ID == "" {
		return fmt.Errorf("tablero sin id")
	}
	if !rePrefijo.MatchString(t.Prefijo) {
		return fmt.Errorf("prefijo %q inválido: 2-8 caracteres, mayúsculas y dígitos", t.Prefijo)
	}
	if len(t.Columnas) == 0 {
		return fmt.Errorf("tablero %s sin columnas", t.ID)
	}
	vistos := map[string]bool{}
	roles := map[RolColumna]int{}
	for _, c := range t.Columnas {
		if c.ID == "" {
			return fmt.Errorf("columna sin id en tablero %s", t.ID)
		}
		if vistos[c.ID] {
			return fmt.Errorf("columna %q repetida", c.ID)
		}
		vistos[c.ID] = true
		if rol := c.Rol.Normalizar(); rol != RolNinguno {
			roles[rol]++
		}
	}
	for rol, n := range roles {
		if n > 1 {
			return fmt.Errorf("más de una columna con rol %q", rol)
		}
	}
	if len(t.Personas) == 0 {
		return fmt.Errorf("tablero %s sin personas", t.ID)
	}
	return nil
}

// Indice devuelve la posición de una columna o -1.
func (t Tablero) Indice(col string) int {
	for i, c := range t.Columnas {
		if c.ID == col {
			return i
		}
	}
	return -1
}

// ConRol devuelve la columna con ese rol, si existe.
func (t Tablero) ConRol(rol RolColumna) (Columna, bool) {
	for _, c := range t.Columnas {
		if c.Rol.Es(rol) {
			return c, true
		}
	}
	return Columna{}, false
}

// Columna devuelve la columna por id.
func (t Tablero) Columna(id string) (Columna, bool) {
	if i := t.Indice(id); i >= 0 {
		return t.Columnas[i], true
	}
	return Columna{}, false
}

// EsPersona indica si p pertenece al tablero.
func (t Tablero) EsPersona(p string) bool {
	conNombre := false
	for _, x := range t.Personas {
		if x == p {
			return true
		}
		if strings.TrimSpace(x) != "" {
			conNombre = true
		}
	}
	// Un tablero sin ningún miembro con nombre (lo creó un daemon sin persona) no
	// tiene a quién restringir: acepta a cualquiera con nombre.
	return !conNombre && strings.TrimSpace(p) != ""
}

// ColumnaInicial es la primera columna sin rol (donde nace una tarjeta).
func (t Tablero) ColumnaInicial() string {
	for _, c := range t.Columnas {
		if c.Rol.Normalizar() == RolNinguno {
			return c.ID
		}
	}
	return t.Columnas[0].ID
}
