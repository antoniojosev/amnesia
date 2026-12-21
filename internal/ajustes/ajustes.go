// Package ajustes edita desde la interfaz los ajustes de config.yaml (el del
// host) y del yaml de cada workspace. Solo se tocan las claves de una lista
// cerrada, cada una con su tipo y sus límites: nada de lo que llega elige otra
// clave, una ruta o un comando. El archivo se edita en sitio (se conservan los
// comentarios y el resto de claves), el resultado se valida entero con el mismo
// código con el que el daemon lo carga y solo entonces se escribe, de forma
// atómica. Si la validación falla, el archivo no cambia.
package ajustes

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/antoniojosev/amnesia/internal/yamlmigra"
	"gopkg.in/yaml.v3"
)

// ErrInvalido envuelve los errores de la petición: clave desconocida, valor del
// tipo equivocado o fuera de límites, o un archivo que no pasaría la validación.
var ErrInvalido = errors.New("ajuste inválido")

// ErrSoloLocal: la clave solo se cambia desde este mismo equipo.
var ErrSoloLocal = errors.New("este ajuste solo se cambia desde este equipo")

// Tipo de un ajuste.
type Tipo string

const (
	Texto  Tipo = "texto"
	Entero Tipo = "entero"
	Bool   Tipo = "bool"
	Lista  Tipo = "lista" // lista de textos
)

// Def es un ajuste editable.
type Def struct {
	Clave string `json:"clave"` // ruta en el yaml con puntos: «permissions.wait_s»
	Tipo  Tipo   `json:"tipo"`
	// Opciones, si las hay, son los únicos valores de texto admitidos.
	Opciones []string `json:"opciones,omitempty"`
	// Min y Max acotan un entero (los dos incluidos).
	Min int `json:"min,omitempty"`
	Max int `json:"max,omitempty"`
	// SoloLocal: cambia cómo se llega al daemon (red, nombres permitidos); solo
	// se acepta desde loopback, nunca a través de la red.
	SoloLocal bool `json:"solo_local,omitempty"`
	// Reinicio: el daemon lo lee al arrancar; el cambio se aplica al reiniciarlo.
	Reinicio bool `json:"reinicio,omitempty"`
}

const maxTexto = 512
const maxLista = 64

// Buscar devuelve la definición de clave en defs.
func Buscar(defs []Def, clave string) (Def, bool) {
	for _, d := range defs {
		if d.Clave == clave {
			return d, true
		}
	}
	return Def{}, false
}

// nodo convierte el valor JSON de un ajuste en su nodo yaml, comprobando tipo y
// límites. JSON null = quitar la clave (vuelve el valor por defecto): nodo nil.
func nodo(d Def, raw json.RawMessage) (*yaml.Node, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	mal := func(f string, a ...any) error {
		return fmt.Errorf("%w: %s: %s", ErrInvalido, d.Clave, fmt.Sprintf(f, a...))
	}
	switch d.Tipo {
	case Texto:
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, mal("debe ser un texto")
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, nil
		}
		if len(s) > maxTexto || strings.ContainsAny(s, "\n\r\x00") {
			return nil, mal("texto demasiado largo o con saltos de línea")
		}
		if len(d.Opciones) > 0 && !contiene(d.Opciones, s) {
			return nil, mal("debe ser uno de %s", strings.Join(d.Opciones, ", "))
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}, nil
	case Entero:
		var n int
		if json.Unmarshal(raw, &n) != nil {
			return nil, mal("debe ser un número entero")
		}
		if (d.Min != 0 || d.Max != 0) && (n < d.Min || n > d.Max) {
			return nil, mal("debe estar entre %d y %d", d.Min, d.Max)
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(n)}, nil
	case Bool:
		var b bool
		if json.Unmarshal(raw, &b) != nil {
			return nil, mal("debe ser true o false")
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(b)}, nil
	case Lista:
		var l []string
		if json.Unmarshal(raw, &l) != nil {
			return nil, mal("debe ser una lista de textos")
		}
		if len(l) > maxLista {
			return nil, mal("como mucho %d elementos", maxLista)
		}
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, s := range l {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			if len(s) > maxTexto || strings.ContainsAny(s, "\n\r\x00") {
				return nil, mal("elemento demasiado largo o con saltos de línea")
			}
			seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s})
		}
		return seq, nil
	}
	return nil, mal("tipo desconocido")
}

// Valores lee del mapa raíz los ajustes de defs que tiene escritos (los que
// faltan no aparecen: valen su defecto).
func Valores(raiz *yaml.Node, defs []Def) map[string]any {
	out := map[string]any{}
	for _, d := range defs {
		n := buscarNodo(raiz, strings.Split(d.Clave, "."))
		if n == nil {
			continue
		}
		var v any
		switch d.Tipo {
		case Texto:
			var s string
			if n.Decode(&s) == nil && s != "" {
				v = s
			}
		case Entero:
			var i int
			if n.Decode(&i) == nil {
				v = i
			}
		case Bool:
			var b bool
			if n.Decode(&b) == nil {
				v = b
			}
		case Lista:
			var l []string
			if n.Decode(&l) == nil && l != nil {
				v = l
			}
		}
		if v != nil {
			out[d.Clave] = v
		}
	}
	return out
}

// ValoresDe es Valores sobre un valor de Go (la config en uso), que se pasa por yaml.
func ValoresDe(v any, defs []Def) map[string]any {
	var n yaml.Node
	if err := n.Encode(v); err != nil || n.Kind != yaml.MappingNode {
		return map[string]any{}
	}
	return Valores(&n, defs)
}

// Archivo edita un yaml con una lista cerrada de ajustes.
type Archivo struct {
	Ruta string
	Defs []Def
	// Validar recibe el yaml ya editado y dice si el daemon lo aceptaría.
	Validar func([]byte) error
	// Crear: si el archivo no existe se crea (config.yaml es opcional).
	Crear bool
	// Migracion, si se da, renombra las claves antiguas del archivo (en
	// español) antes de leer o editar: así un archivo que el
	// daemon aún no migró se lee bien y queda con las nuevas al escribirlo.
	Migracion yamlmigra.Mapa
}

var candados sync.Map // ruta → *sync.Mutex: dos peticiones no se pisan

// Leer devuelve los ajustes escritos en el archivo.
func (a Archivo) Leer() (map[string]any, error) {
	doc, err := a.leerDoc()
	if err != nil {
		return nil, err
	}
	return Valores(doc.Content[0], a.Defs), nil
}

// Cambiar aplica cambios (clave → valor JSON; null la quita), valida el
// resultado entero y lo escribe. local dice si la petición viene de este equipo.
func (a Archivo) Cambiar(cambios map[string]json.RawMessage, local bool) (map[string]any, error) {
	if len(cambios) == 0 {
		return nil, fmt.Errorf("%w: no hay cambios", ErrInvalido)
	}
	m, _ := candados.LoadOrStore(filepath.Clean(a.Ruta), &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	doc, err := a.leerDoc()
	if err != nil {
		return nil, err
	}
	raiz := doc.Content[0]
	for clave, raw := range cambios {
		d, ok := Buscar(a.Defs, clave)
		if !ok {
			return nil, fmt.Errorf("%w: %q no se puede cambiar desde la interfaz", ErrInvalido, clave)
		}
		if d.SoloLocal && !local {
			return nil, fmt.Errorf("%w: %s", ErrSoloLocal, clave)
		}
		n, err := nodo(d, raw)
		if err != nil {
			return nil, err
		}
		fijar(raiz, strings.Split(clave, "."), n)
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if a.Validar != nil {
		if err := a.Validar(out); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalido, err)
		}
	}
	if err := escribir(a.Ruta, out); err != nil {
		return nil, err
	}
	return Valores(raiz, a.Defs), nil
}

func (a Archivo) leerDoc() (*yaml.Node, error) {
	b, err := os.ReadFile(a.Ruta)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && a.Crear {
			b = nil
		} else {
			return nil, err
		}
	}
	var doc yaml.Node
	if len(strings.TrimSpace(string(b))) > 0 {
		if err := yaml.Unmarshal(b, &doc); err != nil {
			return nil, fmt.Errorf("%s no es un yaml válido: %w", filepath.Base(a.Ruta), err)
		}
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s no es un mapa yaml", filepath.Base(a.Ruta))
	}
	yamlmigra.Migrar(&doc, a.Migracion)
	return &doc, nil
}

func buscarNodo(m *yaml.Node, ruta []string) *yaml.Node {
	for _, k := range ruta {
		if m == nil || m.Kind != yaml.MappingNode {
			return nil
		}
		var sig *yaml.Node
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == k {
				sig = m.Content[i+1]
			}
		}
		m = sig
	}
	return m
}

// fijar pone n en la ruta (creando los mapas que falten) o, con n nil, quita la
// clave y los mapas que queden vacíos. Conserva los comentarios de la clave.
func fijar(m *yaml.Node, ruta []string, n *yaml.Node) {
	k := ruta[0]
	idx := -1
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == k {
			idx = i
		}
	}
	if len(ruta) == 1 {
		switch {
		case n == nil && idx >= 0:
			m.Content = append(m.Content[:idx], m.Content[idx+2:]...)
		case n != nil && idx >= 0:
			viejo := m.Content[idx+1]
			n.HeadComment, n.LineComment, n.FootComment = viejo.HeadComment, viejo.LineComment, viejo.FootComment
			if n.Kind == yaml.SequenceNode {
				n.Style = viejo.Style & yaml.FlowStyle
			}
			m.Content[idx+1] = n
		case n != nil:
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}, n)
		}
		return
	}
	if idx < 0 || m.Content[idx+1].Kind != yaml.MappingNode {
		if n == nil {
			return
		}
		hijo := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		if idx < 0 {
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}, hijo)
			idx = len(m.Content) - 2
		} else {
			m.Content[idx+1] = hijo
		}
	}
	hijo := m.Content[idx+1]
	fijar(hijo, ruta[1:], n)
	if len(hijo.Content) == 0 && hijo.HeadComment == "" && hijo.FootComment == "" {
		m.Content = append(m.Content[:idx], m.Content[idx+2:]...)
	}
}

// escribir reemplaza el archivo de forma atómica (temporal + rename), 0600.
func escribir(ruta string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(ruta), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(ruta), ".ajustes-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, ruta)
}

func contiene(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
