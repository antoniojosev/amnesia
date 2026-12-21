package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/antoniojosev/amnesia/internal/yamlmigra"
	"gopkg.in/yaml.v3"
)

// Papeles de un repo dentro del workspace.
const (
	PapelTrabajo  = "trabajo"
	PapelContexto = "contexto"
)

// ErrNoExiste se devuelve cuando el workspace pedido no está en el directorio.
var ErrNoExiste = errors.New("workspace no encontrado")

var (
	nombreRepoRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	urlRepoRe    = regexp.MustCompile(`^(https?://|ssh://|git://|[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:)[^\s]+$`)
)

// NombreRepoValido exige un nombre simple de carpeta: sin separadores, sin
// puntos iniciales y sin ".." (ni nada que escape de la raíz).
func NombreRepoValido(n string) bool {
	return nombreRepoRe.MatchString(n) && !strings.Contains(n, "..")
}

// URLValida acepta https, ssh, git y la forma scp (git@host:ruta). Rechaza lo
// que empiece por "-" (opción) y transportes como ext:: o file::.
func URLValida(u string) bool { return urlRepoRe.MatchString(u) }

// NombreDeURL deduce el nombre de carpeta de una url de clonado:
// git@github.com:org/api.git -> api.
func NombreDeURL(u string) (string, error) {
	if !URLValida(u) {
		return "", fmt.Errorf("%w: la url no es https, ssh ni git@host:ruta", ErrInvalido)
	}
	t := strings.TrimRight(u, "/")
	t = strings.TrimSuffix(t, ".git")
	if i := strings.LastIndexAny(t, "/:"); i >= 0 {
		t = t[i+1:]
	}
	if !NombreRepoValido(t) {
		return "", fmt.Errorf("%w: no se pudo deducir un nombre de carpeta de la url; indícalo", ErrInvalido)
	}
	return t, nil
}

// AnadirRepo agrega repo a la lista gestionada o de contexto del workspace
// nombre, editando su yaml en sitio (conserva comentarios) y reemplazándolo de
// forma atómica. Si el repo ya figura en alguna de las dos listas, ErrDuplicado.
func AnadirRepo(dir, nombre, repo, papel string) error {
	if papel != PapelTrabajo && papel != PapelContexto {
		return fmt.Errorf("%w: papel %q desconocido", ErrInvalido, papel)
	}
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
		repos := valor(raiz, "repos")
		if repos == nil {
			repos = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			raiz.Content = append(raiz.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "repos"}, repos)
		}
		for _, k := range []string{"managed", "context"} {
			if l := valor(repos, k); l != nil {
				for _, x := range l.Content {
					if x.Value == repo {
						return fmt.Errorf("%w: %q ya está en el workspace %q", ErrDuplicado, repo, nombre)
					}
				}
			}
		}
		clave := "managed"
		if papel == PapelContexto {
			clave = "context"
		}
		lista := valor(repos, clave)
		if lista == nil || lista.Kind != yaml.SequenceNode {
			nueva := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			if lista != nil { // `clave: []` o `clave:` vacío: se reemplaza el valor
				*lista = *nueva
			} else {
				repos.Content = append(repos.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: clave}, nueva)
				lista = nueva
			}
		}
		lista.Style = 0
		lista.Content = append(lista.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: repo})
		out, err := yaml.Marshal(&doc)
		if err != nil {
			return err
		}
		return reemplazar(ruta, out)
	}
	return fmt.Errorf("%w: %q", ErrNoExiste, nombre)
}

func valor(m *yaml.Node, clave string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == clave {
			return m.Content[i+1]
		}
	}
	return nil
}

// reemplazar escribe en un temporal del mismo directorio y renombra encima.
func reemplazar(ruta string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(ruta), ".ws-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, ruta); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
