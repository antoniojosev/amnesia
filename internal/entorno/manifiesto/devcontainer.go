package manifiesto

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
)

// Devcontainer es el subconjunto de devcontainer.json que amnesia entiende
// (https://containers.dev): imagen o Dockerfile, compose, puertos reenviados y
// el comando de preparación. Lo demás (features, extensiones, mounts…) se
// ignora. Las rutas ya vienen relativas al repo, no al devcontainer.json.
type Devcontainer struct {
	// Ruta del devcontainer.json, relativa al repo.
	Ruta   string `json:"ruta"`
	Nombre string `json:"nombre,omitempty"`
	// Imagen es la imagen lista (image).
	Imagen string `json:"imagen,omitempty"`
	// Dockerfile y Contexto son el build (build.dockerfile o dockerFile, y
	// build.context o context).
	Dockerfile string `json:"dockerfile,omitempty"`
	Contexto   string `json:"contexto,omitempty"`
	// Compose son los archivos de dockerComposeFile y Servicio el servicio donde
	// vive el entorno de desarrollo; Servicios, los que se levantan (runServices).
	Compose   []string `json:"compose,omitempty"`
	Servicio  string   `json:"servicio,omitempty"`
	Servicios []string `json:"servicios,omitempty"`
	// Puertos son los forwardPorts.
	Puertos []PuertoReenviado `json:"puertos,omitempty"`
	// Preparar es el postCreateCommand: una línea por comando. Un texto es una
	// línea; una lista, una línea con los argumentos entrecomillados; un objeto,
	// una línea por clave, ordenadas por nombre.
	Preparar []string `json:"preparar,omitempty"`
}

// PuertoReenviado es un forwardPorts: un número («3000») o «servicio:puerto».
type PuertoReenviado struct {
	Servicio string `json:"servicio,omitempty"`
	Puerto   int    `json:"puerto"`
}

type devcontainerJSON struct {
	Name  string `json:"name"`
	Image string `json:"image"`
	// Forma antigua: dockerFile y context en la raíz.
	DockerFile string `json:"dockerFile"`
	Context    string `json:"context"`
	Build      struct {
		Dockerfile string `json:"dockerfile"`
		Context    string `json:"context"`
	} `json:"build"`
	DockerComposeFile json.RawMessage   `json:"dockerComposeFile"`
	Service           string            `json:"service"`
	RunServices       []string          `json:"runServices"`
	ForwardPorts      []json.RawMessage `json:"forwardPorts"`
	PostCreateCommand json.RawMessage   `json:"postCreateCommand"`
}

// rutasDevcontainer son los lugares donde la especificación permite el archivo,
// por orden de prioridad. Después van las subcarpetas de .devcontainer/.
var rutasDevcontainer = []string{".devcontainer/devcontainer.json", ".devcontainer.json"}

// leerDevcontainer busca y lee el devcontainer.json del repo. Devuelve nil sin
// error si no hay. Los avisos dicen qué se ignoró y por qué.
func (r repo) leerDevcontainer() (*Devcontainer, []string, error) {
	ruta := ""
	var avisos []string
	for _, c := range rutasDevcontainer {
		if r.existe(c) {
			ruta = c
			break
		}
	}
	if ruta == "" {
		var subs []string
		for _, d := range r.subdirs(".devcontainer") {
			if c := ".devcontainer/" + d + "/devcontainer.json"; r.existe(c) {
				subs = append(subs, c)
			}
		}
		if len(subs) == 0 {
			return nil, nil, nil
		}
		ruta = subs[0]
		if len(subs) > 1 {
			avisos = append(avisos, fmt.Sprintf("Hay varias configuraciones de devcontainer; se usa %s.", ruta))
		}
	}
	b, err := r.leer(ruta)
	if err != nil {
		return nil, avisos, err
	}
	dc, av, err := parsearDevcontainer(ruta, b)
	return dc, append(avisos, av...), err
}

// parsearDevcontainer interpreta el contenido de un devcontainer.json que vive
// en ruta (relativa al repo).
func parsearDevcontainer(ruta string, b []byte) (*Devcontainer, []string, error) {
	var raw devcontainerJSON
	if err := json.Unmarshal(quitarJSONC(b), &raw); err != nil {
		var se *json.SyntaxError
		if errors.As(err, &se) {
			return nil, nil, fmt.Errorf("%s: JSON inválido cerca del byte %d", ruta, se.Offset)
		}
		return nil, nil, fmt.Errorf("%s: no se pudo interpretar: %s", ruta, strings.TrimPrefix(err.Error(), "json: "))
	}
	base := path.Dir(ruta)
	var avisos []string
	// relativa lleva una ruta escrita respecto del devcontainer.json a una
	// relativa al repo, y descarta (con aviso) lo que sale de él.
	relativa := func(campo, p string) string {
		if p == "" {
			return ""
		}
		r := path.Join(base, p)
		if path.IsAbs(p) || !RutaRelativa(r) {
			avisos = append(avisos, fmt.Sprintf("%s: %q se ignora porque sale del repo.", campo, p))
			return ""
		}
		return r
	}

	dc := &Devcontainer{
		Ruta:      ruta,
		Nombre:    raw.Name,
		Imagen:    raw.Image,
		Servicio:  raw.Service,
		Servicios: raw.RunServices,
	}
	dockerfile, contexto := raw.Build.Dockerfile, raw.Build.Context
	if dockerfile == "" {
		dockerfile = raw.DockerFile
	}
	if contexto == "" {
		contexto = raw.Context
	}
	if dockerfile != "" {
		dc.Dockerfile = relativa("dockerFile", dockerfile)
		if contexto == "" {
			contexto = "." // la especificación: relativo al devcontainer.json
		}
		dc.Contexto = relativa("context", contexto)
	}
	for _, c := range textoOLista(raw.DockerComposeFile) {
		if r := relativa("dockerComposeFile", c); r != "" {
			dc.Compose = append(dc.Compose, r)
		}
	}
	for _, p := range raw.ForwardPorts {
		if pr, ok := puertoReenviado(p); ok {
			dc.Puertos = append(dc.Puertos, pr)
		} else {
			avisos = append(avisos, "Un forwardPorts no es un puerto ni «servicio:puerto»; se ignora.")
		}
	}
	dc.Preparar = comandosDe(raw.PostCreateCommand)
	return dc, avisos, nil
}

// textoOLista lee un valor JSON que es un texto o una lista de textos.
func textoOLista(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if s == "" {
			return nil
		}
		return []string{s}
	}
	var l []string
	if json.Unmarshal(raw, &l) == nil {
		return l
	}
	return nil
}

func puertoReenviado(raw json.RawMessage) (PuertoReenviado, bool) {
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return PuertoReenviado{Puerto: n}, n >= 1 && n <= 65535
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return PuertoReenviado{}, false
	}
	servicio, p, ok := strings.Cut(s, ":")
	if !ok {
		p, servicio = s, ""
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return PuertoReenviado{}, false
	}
	if servicio == "localhost" || servicio == "127.0.0.1" {
		servicio = ""
	}
	return PuertoReenviado{Servicio: servicio, Puerto: n}, true
}

// comandosDe normaliza un postCreateCommand (texto, lista u objeto) a líneas de
// comando que integraciones.Dividir sabe partir.
func comandosDe(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if strings.TrimSpace(s) == "" {
			return nil
		}
		return []string{s}
	}
	var l []string
	if json.Unmarshal(raw, &l) == nil {
		if len(l) == 0 {
			return nil
		}
		return []string{unirArgs(l)}
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) == nil {
		claves := make([]string, 0, len(obj))
		for k := range obj {
			claves = append(claves, k)
		}
		sort.Strings(claves)
		var out []string
		for _, k := range claves {
			out = append(out, comandosDe(obj[k])...)
		}
		return out
	}
	return nil
}

// unirArgs arma una línea que Dividir parte de nuevo en los mismos argumentos.
func unirArgs(args []string) string {
	p := make([]string, len(args))
	for i, a := range args {
		if a != "" && !strings.ContainsAny(a, " \t\n\r\"'\\") {
			p[i] = a
			continue
		}
		p[i] = "'" + strings.ReplaceAll(a, "'", `'"'"'`) + "'"
	}
	return strings.Join(p, " ")
}
