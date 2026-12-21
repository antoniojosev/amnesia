// Package secretos es la implementación propia del contrato Secretos: las
// variables sensibles del workspace viven en su archivo .env, que amnesia lee
// para dárselas a los procesos que lanza y al que sabe añadir variables traídas
// de un enlace de compartir.
//
// El .env es el del workspace (su carpeta raíz), no el de cada repo: los repos
// tienen el suyo y amnesia no lo toca. Es el origen por defecto; un comando de
// `integraciones.secretos.cargar` lo sustituye.
//
// Reglas de seguridad de todo el paquete:
//   - Los valores nunca aparecen en errores ni en las diferencias: los mensajes
//     dicen la línea o el nombre, jamás el valor.
//   - El archivo se escribe de forma atómica y conserva sus permisos (0600 si lo
//     crea amnesia). No se escribe a través de un enlace simbólico.
package secretos

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/proveedor"
)

// Archivo es el nombre del archivo de variables del workspace.
const Archivo = ".env"

// maxBytes acota el tamaño del .env que se lee: uno mayor no es un .env.
const maxBytes = 1 << 20

// Errores del .env del workspace.
var (
	// ErrSinRaiz: el workspace no tiene carpeta raíz donde buscar su .env.
	ErrSinRaiz = errors.New("el workspace no declara su carpeta raíz: no hay dónde guardar el .env")
	// ErrArchivo: el .env existe pero no se puede usar (no es un archivo normal,
	// pesa demasiado o es un enlace simbólico donde se iba a escribir).
	ErrArchivo = errors.New("el .env del workspace no se puede usar")
)

// Propio implementa contratos.Secretos sobre el .env del workspace. Solo sabe
// cargar: compartir y traer necesitan un servicio externo (kip u otro proveedor).
type Propio struct{}

var _ contratos.Secretos = Propio{}

// Cargar lee el .env de la raíz del workspace. Que no exista no es un error:
// el workspace simplemente no tiene secretos.
func (Propio) Cargar(_ context.Context, w contratos.Workspace) (map[string]string, error) {
	return Leer(w.Raiz)
}

// Compartir no es de este origen: el .env no sabe publicar enlaces.
func (Propio) Compartir(context.Context, map[string]string, contratos.OpcionesCompartir) (contratos.Link, error) {
	return contratos.Link{}, fmt.Errorf("%w: el .env del workspace no comparte; configura integraciones.secretos.compartir", contratos.ErrNoSoportado)
}

// Traer no es de este origen: el .env no sabe leer enlaces.
func (Propio) Traer(context.Context, string) (map[string]string, error) {
	return nil, fmt.Errorf("%w: el .env del workspace no importa enlaces; configura integraciones.secretos.compartir o traer", contratos.ErrNoSoportado)
}

func rutaEnv(raiz string) string { return filepath.Join(raiz, Archivo) }

// Leer devuelve las variables del .env de la raíz dada. Raíz vacía o archivo
// ausente: ninguna variable.
func Leer(raiz string) (map[string]string, error) {
	if raiz == "" {
		return map[string]string{}, nil
	}
	b, err := leerArchivo(rutaEnv(raiz))
	if err != nil {
		return nil, err
	}
	vars, err := proveedor.ParsearEnv(b)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrArchivo, err)
	}
	if err := proveedor.ValidarVariables(vars); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrArchivo, err)
	}
	return vars, nil
}

// leerArchivo lee el archivo si es normal y no pasa del tope; nil, nil si no existe.
func leerArchivo(ruta string) ([]byte, error) {
	fi, err := os.Stat(ruta)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrArchivo, errorSinRuta(err))
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: no es un archivo normal", ErrArchivo)
	}
	if fi.Size() > maxBytes {
		return nil, fmt.Errorf("%w: pasa de %d bytes", ErrArchivo, maxBytes)
	}
	f, err := os.Open(ruta)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrArchivo, errorSinRuta(err))
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrArchivo, errorSinRuta(err))
	}
	if len(b) > maxBytes {
		return nil, fmt.Errorf("%w: pasa de %d bytes", ErrArchivo, maxBytes)
	}
	return b, nil
}

// errorSinRuta deja del error del sistema solo su causa («permission denied»),
// sin la ruta, que es del workspace de la persona.
func errorSinRuta(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// ---------------------------------------------------------------- diferencias

// Diferencia compara las variables de un origen entrante con las locales. Solo
// lleva nombres, ordenados: ni valores ni largos, para que se pueda mostrar y
// registrar sin riesgo.
type Diferencia struct {
	// Nuevas son las que el .env no tiene.
	Nuevas []string `json:"nuevas"`
	// Cambiadas las tiene con otro valor.
	Cambiadas []string `json:"cambiadas"`
	// Iguales las tiene con el mismo valor.
	Iguales []string `json:"iguales"`
	// SoloLocales están en el .env y no vienen en lo entrante; importar no las toca.
	SoloLocales []string `json:"solo_locales"`
}

// Hay dice si aplicar la diferencia cambiaría el .env.
func (d Diferencia) Hay() bool { return len(d.Nuevas)+len(d.Cambiadas) > 0 }

// Comparar calcula qué haría añadir entrante sobre local.
func Comparar(local, entrante map[string]string) Diferencia {
	d := Diferencia{Nuevas: []string{}, Cambiadas: []string{}, Iguales: []string{}, SoloLocales: []string{}}
	for k, v := range entrante {
		lv, hay := local[k]
		switch {
		case !hay:
			d.Nuevas = append(d.Nuevas, k)
		case lv != v:
			d.Cambiadas = append(d.Cambiadas, k)
		default:
			d.Iguales = append(d.Iguales, k)
		}
	}
	for k := range local {
		if _, hay := entrante[k]; !hay {
			d.SoloLocales = append(d.SoloLocales, k)
		}
	}
	sort.Strings(d.Nuevas)
	sort.Strings(d.Cambiadas)
	sort.Strings(d.Iguales)
	sort.Strings(d.SoloLocales)
	return d
}

// ------------------------------------------------------------------ escritura

// Mezclar añade las variables al .env de la raíz: las que ya existen se
// reemplazan en su línea, las nuevas van al final y el resto del archivo
// (comentarios, orden, otras variables) queda como estaba. Nunca borra
// variables. Crea el archivo con permisos 0600 si no existe; si existe,
// conserva los suyos. La escritura es atómica.
func Mezclar(raiz string, vars map[string]string) error {
	if raiz == "" {
		return ErrSinRaiz
	}
	if err := proveedor.ValidarVariables(vars); err != nil {
		return err
	}
	if fi, err := os.Stat(raiz); err != nil || !fi.IsDir() {
		return fmt.Errorf("%w: la carpeta raíz del workspace no existe", ErrArchivo)
	}
	ruta := rutaEnv(raiz)
	modo := os.FileMode(0o600)
	var actual []byte
	switch fi, err := os.Lstat(ruta); {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return fmt.Errorf("%w: %v", ErrArchivo, errorSinRuta(err))
	case fi.Mode()&os.ModeSymlink != 0:
		return fmt.Errorf("%w: es un enlace simbólico; amnesia no escribe a través de enlaces, edítalo a mano", ErrArchivo)
	default:
		modo = fi.Mode().Perm()
		var err error
		if actual, err = leerArchivo(ruta); err != nil {
			return err
		}
	}
	return escribirAtomico(ruta, reescribir(actual, vars), modo)
}

func escribirAtomico(ruta string, b []byte, modo os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(ruta), ".env.tmp-*")
	if err != nil {
		return fmt.Errorf("%w: %v", ErrArchivo, errorSinRuta(err))
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(modo); err != nil {
		tmp.Close()
		return fmt.Errorf("%w: %v", ErrArchivo, errorSinRuta(err))
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return fmt.Errorf("%w: %v", ErrArchivo, errorSinRuta(err))
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("%w: %v", ErrArchivo, errorSinRuta(err))
	}
	if err := os.Rename(tmp.Name(), ruta); err != nil {
		return fmt.Errorf("%w: %v", ErrArchivo, errorSinRuta(err))
	}
	return nil
}

// reescribir reemplaza en el texto las líneas de las variables que ya define y
// añade las que faltan al final, en orden alfabético.
func reescribir(actual []byte, vars map[string]string) []byte {
	texto := string(actual)
	fin := "\n"
	if strings.Contains(texto, "\r\n") {
		fin = "\r\n"
	}
	hechas := map[string]bool{}
	var lineas []string
	if texto != "" {
		lineas = strings.Split(strings.TrimSuffix(texto, "\n"), "\n")
	}
	for i, linea := range lineas {
		linea = strings.TrimSuffix(linea, "\r") // el salto se vuelve a poner al unir
		lineas[i] = linea
		limpia := strings.TrimSpace(linea)
		if limpia == "" || strings.HasPrefix(limpia, "#") {
			continue
		}
		export := ""
		if rest, ok := strings.CutPrefix(limpia, "export "); ok {
			limpia, export = strings.TrimSpace(rest), "export "
		}
		k, _, ok := strings.Cut(limpia, "=")
		k = strings.TrimSpace(k)
		if !ok {
			continue
		}
		if v, nueva := vars[k]; nueva {
			lineas[i] = export + k + "=" + Formatear(v)
			hechas[k] = true
		}
	}
	var faltan []string
	for k := range vars {
		if !hechas[k] {
			faltan = append(faltan, k)
		}
	}
	sort.Strings(faltan)
	for _, k := range faltan {
		lineas = append(lineas, k+"="+Formatear(vars[k]))
	}
	if len(lineas) == 0 {
		return nil
	}
	return []byte(strings.Join(lineas, fin) + fin)
}

var valorSimpleRe = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// Formatear escribe un valor para un archivo .env: tal cual si es simple, y
// entre comillas dobles (con \\, \", \$, \n, \r y \t) si lleva espacios,
// comillas, # o saltos de línea. Es lo que ParsearEnv lee de vuelta.
func Formatear(v string) string {
	if v == "" || valorSimpleRe.MatchString(v) {
		return v
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range v {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '$':
			b.WriteString(`\$`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// Serializar escribe las variables como un .env (ordenadas por nombre): lo que
// recibe un servicio que comparte un archivo.
func Serializar(vars map[string]string) []byte {
	claves := make([]string, 0, len(vars))
	for k := range vars {
		claves = append(claves, k)
	}
	sort.Strings(claves)
	var b strings.Builder
	for _, k := range claves {
		b.WriteString(k + "=" + Formatear(vars[k]) + "\n")
	}
	return []byte(b.String())
}
