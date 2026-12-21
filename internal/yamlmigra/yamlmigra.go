// Package yamlmigra renombra claves de un yaml que cambiaron de nombre (las
// claves de configuración pasaron de español a inglés).
// Trabaja sobre el árbol de nodos de yaml.v3, así que conserva comentarios,
// orden y estilo; solo cambia el texto de las claves.
//
// Un Mapa va de «ruta nueva del padre + clave antigua» a «clave nueva»:
//
//	yamlmigra.Mapa{"cierre": "closing", "closing.modelo": "model"}
//
// La ruta del padre se escribe con los nombres nuevos porque el archivo puede
// estar a medias (el padre ya migrado y el hijo no, o al revés): al bajar por
// el árbol cada nivel se resuelve antes de mirar el siguiente. Un segmento «*»
// vale por cualquier clave («secrets.*.comando»). Una lista no añade segmento:
// los mapas dentro de una lista se migran con la ruta de la lista.
//
// Si la clave nueva ya existe en el mismo mapa, la antigua se deja como está
// (el decodificador la ignora) para no pisar un valor que la persona escribió
// a propósito.
package yamlmigra

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Mapa va de «<ruta nueva del padre>.<clave antigua>» a «<clave nueva>».
type Mapa map[string]string

// SufijoRespaldo es lo que se añade al nombre del archivo original cuando se
// reescribe migrado: config.yaml → config.yaml.antes-idioma.
const SufijoRespaldo = ".antes-idioma"

// ConPrefijo devuelve m con todas sus rutas colgando de prefijo (los nombres
// del prefijo son los nuevos). Sirve para anidar el mapa de un bloque que se
// comparte entre varios archivos (integraciones: config.yaml y workspaces).
func ConPrefijo(prefijo string, m Mapa) Mapa {
	out := make(Mapa, len(m))
	for k, v := range m {
		out[prefijo+"."+k] = v
	}
	return out
}

// Unir junta varios mapas en uno nuevo.
func Unir(ms ...Mapa) Mapa {
	out := Mapa{}
	for _, m := range ms {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// Migrar renombra en sitio las claves antiguas de doc (un documento o un mapa)
// y devuelve los cambios hechos como «ruta.antigua → nueva», en orden de
// aparición. Sin cambios devuelve nil.
func Migrar(doc *yaml.Node, m Mapa) []string {
	if doc == nil || len(m) == 0 {
		return nil
	}
	var cambios []string
	migrarNodo(doc, nil, m, &cambios)
	return cambios
}

func migrarNodo(n *yaml.Node, ruta []string, m Mapa, cambios *[]string) {
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			migrarNodo(c, ruta, m, cambios)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			nombre := k.Value
			if nuevo, ok := buscar(m, ruta, nombre); ok && k.Kind == yaml.ScalarNode && !tiene(n, nuevo) {
				antigua := strings.Join(append(append([]string{}, ruta...), nombre), ".")
				k.Value = nuevo
				nombre = nuevo
				*cambios = append(*cambios, antigua+" → "+nuevo)
			}
			migrarNodo(v, append(append([]string{}, ruta...), nombre), m, cambios)
		}
	}
}

// buscar resuelve la regla de la clave antigua bajo ruta: primero exacta,
// luego con comodines «*».
func buscar(m Mapa, ruta []string, clave string) (string, bool) {
	completa := append(append([]string{}, ruta...), clave)
	if v, ok := m[strings.Join(completa, ".")]; ok {
		return v, true
	}
	for patron, v := range m {
		if !strings.Contains(patron, "*") {
			continue
		}
		partes := strings.Split(patron, ".")
		if len(partes) != len(completa) {
			continue
		}
		ok := true
		for i, p := range partes {
			if p != "*" && p != completa[i] {
				ok = false
				break
			}
		}
		if ok {
			return v, true
		}
	}
	return "", false
}

func tiene(m *yaml.Node, clave string) bool {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == clave {
			return true
		}
	}
	return false
}

// Bytes migra un yaml en memoria. Devuelve el texto migrado (el mismo si no
// había nada que cambiar) y los cambios. Un yaml que no se puede interpretar se
// devuelve tal cual, sin cambios ni error: quien lo decodifique después dará
// su propio error, con su mensaje de siempre.
func Bytes(b []byte, m Mapa) ([]byte, []string) {
	if len(bytes.TrimSpace(b)) == 0 || len(m) == 0 {
		return b, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return b, nil
	}
	cambios := Migrar(&doc, m)
	if len(cambios) == 0 {
		return b, nil
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return b, nil
	}
	if err := enc.Close(); err != nil {
		return b, nil
	}
	return buf.Bytes(), cambios
}

// Archivo migra el contenido datos del archivo ruta (ya leído por quien llama).
// Si había claves antiguas, deja una copia del original en
// <ruta>.antes-idioma (si no existía ya una), reescribe el archivo de forma
// atómica y lo anota en el log. Devuelve siempre el texto migrado: si la
// escritura falla se avisa en el log y la carga sigue en memoria.
func Archivo(ruta string, datos []byte, m Mapa) []byte {
	out, cambios := Bytes(datos, m)
	if len(cambios) == 0 {
		return datos
	}
	if err := reescribir(ruta, datos, out); err != nil {
		slog.Warn("no se pudo reescribir el yaml con las claves nuevas; se usa migrado en memoria", "archivo", ruta, "error", err)
		return out
	}
	slog.Info("yaml migrado a las claves en inglés", "archivo", ruta, "respaldo", ruta+SufijoRespaldo, "claves", strings.Join(cambios, ", "))
	return out
}

func reescribir(ruta string, original, migrado []byte) error {
	modo := os.FileMode(0o600)
	if st, err := os.Stat(ruta); err == nil {
		modo = st.Mode().Perm()
	}
	respaldo := ruta + SufijoRespaldo
	f, err := os.OpenFile(respaldo, os.O_WRONLY|os.O_CREATE|os.O_EXCL, modo)
	switch {
	case err == nil:
		_, werr := f.Write(original)
		cerr := f.Close()
		if werr != nil {
			return fmt.Errorf("escribiendo %s: %w", respaldo, werr)
		}
		if cerr != nil {
			return fmt.Errorf("escribiendo %s: %w", respaldo, cerr)
		}
	case errors.Is(err, os.ErrExist):
		// Ya hay un respaldo de una migración anterior: se conserva el primero.
	default:
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(ruta), "."+filepath.Base(ruta)+".idioma-*.tmp")
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if err := tmp.Chmod(modo); err != nil {
		return err
	}
	if _, err := tmp.Write(migrado); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), ruta); err != nil {
		return err
	}
	ok = true
	return nil
}
