// Package engram lee el archivo que produce `engram export <archivo>`: un JSON
// con las sesiones, observaciones y prompts de una memoria de engram. Solo
// convierte formato (tolerante con campos que falten o sobren); qué se hace con
// ello lo decide internal/memoria.
package engram

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// MaxArchivo es el tamaño máximo que se acepta de un export (el real de un uso
// intenso ronda unos pocos MB).
const MaxArchivo = 64 << 20

// Exportacion es el contenido de un export de engram.
type Exportacion struct {
	Version       string        `json:"version,omitempty"`
	ExportadoEn   string        `json:"exported_at,omitempty"`
	Sesiones      []Sesion      `json:"sessions"`
	Observaciones []Observacion `json:"observations"`
	Prompts       []Prompt      `json:"prompts"`
}

// Sesion es una sesión de engram. El proyecto puede venir vacío.
type Sesion struct {
	ID         string `json:"id"`
	Proyecto   string `json:"project"`
	Directorio string `json:"directory,omitempty"`
	Inicio     string `json:"started_at,omitempty"`
	Fin        string `json:"ended_at,omitempty"`
}

// Observacion es una observación de engram. BorradaEn no vacío = borrada
// (engram no la quita del export: la marca).
type Observacion struct {
	ID        int64   `json:"id"`
	SyncID    string  `json:"sync_id,omitempty"`
	SesionID  string  `json:"session_id,omitempty"`
	Tipo      string  `json:"type"`
	Titulo    string  `json:"title"`
	Contenido string  `json:"content"`
	Proyecto  *string `json:"project,omitempty"`
	Scope     string  `json:"scope,omitempty"`
	TopicKey  *string `json:"topic_key,omitempty"`
	Creada    string  `json:"created_at,omitempty"`
	Editada   string  `json:"updated_at,omitempty"`
	BorradaEn *string `json:"deleted_at,omitempty"`
}

// Prompt es un mensaje de la persona guardado por engram.
type Prompt struct {
	ID        int64  `json:"id"`
	SyncID    string `json:"sync_id,omitempty"`
	SesionID  string `json:"session_id"`
	Contenido string `json:"content"`
	Proyecto  string `json:"project,omitempty"`
	Creado    string `json:"created_at,omitempty"`
}

// Clave identifica la observación entre exports: el sync_id si lo trae (único
// entre máquinas) y, si no, el id numérico (válido solo dentro de una base).
func (o Observacion) Clave() string {
	if s := strings.TrimSpace(o.SyncID); s != "" {
		return s
	}
	return fmt.Sprintf("id-%d", o.ID)
}

// Borrada dice si engram la marcó como borrada.
func (o Observacion) Borrada() bool {
	return o.BorradaEn != nil && strings.TrimSpace(*o.BorradaEn) != ""
}

// ProyectoDe devuelve el proyecto de la observación («» si no tiene).
func (o Observacion) ProyectoDe() string {
	if o.Proyecto == nil {
		return ""
	}
	return strings.TrimSpace(*o.Proyecto)
}

// Tema devuelve el topic_key de engram («» si no tiene).
func (o Observacion) Tema() string {
	if o.TopicKey == nil {
		return ""
	}
	return strings.TrimSpace(*o.TopicKey)
}

// ErrFormato indica que el archivo no es un export de engram.
var ErrFormato = errors.New("no es un export de engram")

// Leer interpreta un export. Rechaza lo que no parece uno (JSON que no es un
// objeto, o sin ninguna de las tres listas) en vez de importar «nada» sin avisar.
func Leer(r io.Reader) (Exportacion, error) {
	b, err := io.ReadAll(io.LimitReader(r, MaxArchivo+1))
	if err != nil {
		return Exportacion{}, err
	}
	if len(b) > MaxArchivo {
		return Exportacion{}, fmt.Errorf("%w: el archivo pasa de %d MB", ErrFormato, MaxArchivo>>20)
	}
	var e Exportacion
	if err := json.Unmarshal(b, &e); err != nil {
		return Exportacion{}, fmt.Errorf("%w: %v", ErrFormato, err)
	}
	if e.Sesiones == nil && e.Observaciones == nil && e.Prompts == nil {
		return Exportacion{}, fmt.Errorf("%w: faltan «sessions», «observations» y «prompts»", ErrFormato)
	}
	return e, nil
}

// LeerArchivo lee el export de una ruta.
func LeerArchivo(ruta string) (Exportacion, error) {
	f, err := os.Open(ruta)
	if err != nil {
		return Exportacion{}, err
	}
	defer f.Close()
	return Leer(f)
}

// Fecha interpreta una fecha de engram: «2006-01-02 15:04:05» (UTC, lo que
// escribe SQLite) o RFC 3339. Vacía o ilegible devuelve ok false.
func Fecha(s string) (t time.Time, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	for _, f := range []string{"2006-01-02 15:04:05", time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(f, s, time.UTC); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}
