package proveedor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
)

// Secretos implementa contratos.Secretos sobre proveedores por comando. Cada
// operación tiene su propio proveedor (o ninguno): una operación sin proveedor
// devuelve contratos.ErrNoSoportado y quien llama degrada.
//
// Los valores de las variables nunca se registran ni se citan en errores.
type Secretos struct {
	CargarCon    *Proveedor
	CompartirCon *Proveedor
	TraerCon     *Proveedor
	// Contexto aporta AMNESIA_CARD, AMNESIA_ENV… cuando se conocen;
	// AMNESIA_WORKSPACE se toma del workspace de cada llamada.
	Contexto Contexto
}

var _ contratos.Secretos = (*Secretos)(nil)

// Cargar invoca el verbo «cargar» con «{}». La salida puede ser JSON
// ({"variables":{"K":"V"}}) o texto «K=V» por línea, así que
// `doppler secrets download --no-file --format env` o `op inject` sirven sin
// envoltorio.
func (s *Secretos) Cargar(ctx context.Context, w contratos.Workspace) (map[string]string, error) {
	if s.CargarCon == nil {
		return nil, contratos.ErrNoSoportado
	}
	c := s.Contexto
	c.Workspace = w.Nombre
	b, err := s.CargarCon.Invocar(ctx, "cargar", c, struct{}{})
	if err != nil {
		return nil, traducir(err)
	}
	vars, err := ParsearVariables(b)
	if err != nil {
		return nil, fmt.Errorf("proveedor %s cargar: %w", s.CargarCon.Programa(), err)
	}
	return vars, nil
}

type entradaCompartir struct {
	Variables   map[string]string `json:"variables"`
	TTLS        int64             `json:"ttl_s,omitempty"`
	MaxLecturas int               `json:"max_lecturas,omitempty"`
}

type salidaCompartir struct {
	Link   string `json:"link"`
	Caduca string `json:"caduca"`
}

// Compartir invoca «compartir» con {variables, ttl_s, max_lecturas} y espera
// {link, caduca}. El link devuelto conserva su fragmento: quien lo guarde debe
// quitárselo (es la clave).
func (s *Secretos) Compartir(ctx context.Context, vars map[string]string, o contratos.OpcionesCompartir) (contratos.Link, error) {
	if s.CompartirCon == nil {
		return contratos.Link{}, contratos.ErrNoSoportado
	}
	var out salidaCompartir
	in := entradaCompartir{Variables: vars, TTLS: int64(o.TTL / time.Second), MaxLecturas: o.MaxLecturas}
	if err := s.CompartirCon.InvocarJSON(ctx, "compartir", s.Contexto, in, &out); err != nil {
		return contratos.Link{}, traducir(err)
	}
	if strings.TrimSpace(out.Link) == "" {
		return contratos.Link{}, fmt.Errorf("proveedor %s compartir: la salida no trae «link»", s.CompartirCon.Programa())
	}
	l := contratos.Link{URL: out.Link}
	if out.Caduca != "" {
		t, err := time.Parse(time.RFC3339, out.Caduca)
		if err != nil {
			return contratos.Link{}, fmt.Errorf("proveedor %s compartir: «caduca» no es una fecha RFC 3339", s.CompartirCon.Programa())
		}
		l.Caduca = t
	}
	return l, nil
}

// Traer invoca «traer» con {link} y espera {variables}.
func (s *Secretos) Traer(ctx context.Context, link string) (map[string]string, error) {
	if s.TraerCon == nil {
		return nil, contratos.ErrNoSoportado
	}
	var out struct {
		Variables map[string]string `json:"variables"`
	}
	if err := s.TraerCon.InvocarJSON(ctx, "traer", s.Contexto, map[string]string{"link": link}, &out); err != nil {
		return nil, traducir(err)
	}
	if err := validarNombres(out.Variables); err != nil {
		return nil, fmt.Errorf("proveedor %s traer: %w", s.TraerCon.Programa(), err)
	}
	return out.Variables, nil
}

// traducir convierte el «no soporto este verbo» del protocolo en el error del contrato.
func traducir(err error) error {
	if errors.Is(err, ErrNoSoportado) {
		return fmt.Errorf("%w: %v", contratos.ErrNoSoportado, err)
	}
	return err
}

var nombreVarRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// maxVariables acota cuántas variables se aceptan de un proveedor.
const maxVariables = 4096

func validarNombres(m map[string]string) error {
	if len(m) > maxVariables {
		return fmt.Errorf("demasiadas variables (más de %d)", maxVariables)
	}
	for k, v := range m {
		if !nombreVarRe.MatchString(k) {
			return errors.New("hay un nombre de variable inválido (usa letras, dígitos y _; no empieza por dígito)")
		}
		if strings.ContainsRune(v, 0) {
			return fmt.Errorf("el valor de %s lleva un byte nulo", k)
		}
	}
	return nil
}

// ParsearVariables interpreta la salida del verbo «cargar»: un objeto JSON
// {"variables":{"K":"V"}} si empieza por «{», o texto «K=V» por línea. Los
// mensajes de error dicen la línea o el nombre, nunca el valor.
func ParsearVariables(b []byte) (map[string]string, error) {
	t := bytes.TrimSpace(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")))
	if len(t) == 0 {
		return map[string]string{}, nil
	}
	if t[0] == '{' {
		var out struct {
			Variables map[string]string `json:"variables"`
		}
		if err := decodificar(t, &out); err != nil {
			return nil, err
		}
		if out.Variables == nil {
			return nil, errors.New("la salida JSON no trae «variables»")
		}
		if err := validarNombres(out.Variables); err != nil {
			return nil, err
		}
		return out.Variables, nil
	}
	return parsearTextoEnv(t)
}

// ParsearEnv interpreta texto en formato .env («K=V» por línea), sin intentar
// leerlo como JSON: es lo que se usa con un archivo .env y con lo que imprime
// un comando que trae variables. Los errores dicen la línea, nunca el valor.
func ParsearEnv(b []byte) (map[string]string, error) {
	t := bytes.TrimSpace(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")))
	if len(t) == 0 {
		return map[string]string{}, nil
	}
	return parsearTextoEnv(t)
}

// ValidarVariables comprueba nombres y valores de un conjunto de variables que
// viene de fuera (cuántas son, nombres válidos, sin bytes nulos). Los errores
// no citan valores.
func ValidarVariables(m map[string]string) error { return validarNombres(m) }

// parsearTextoEnv lee el formato .env: «K=V», «export K=V», comentarios con # y
// valores opcionalmente entre comillas simples (literales) o dobles (con \n,
// \t, \" y \\).
func parsearTextoEnv(b []byte) (map[string]string, error) {
	vars := map[string]string{}
	for i, linea := range strings.Split(string(b), "\n") {
		linea = strings.TrimSpace(strings.TrimSuffix(linea, "\r"))
		if linea == "" || strings.HasPrefix(linea, "#") {
			continue
		}
		linea = strings.TrimSpace(strings.TrimPrefix(linea, "export "))
		k, v, ok := strings.Cut(linea, "=")
		k = strings.TrimSpace(k)
		if !ok || !nombreVarRe.MatchString(k) {
			return nil, fmt.Errorf("la línea %d no es «NOMBRE=valor»", i+1)
		}
		val, err := valorEnv(strings.TrimSpace(v))
		if err != nil {
			return nil, fmt.Errorf("la línea %d: %w", i+1, err)
		}
		vars[k] = val
		if len(vars) > maxVariables {
			return nil, fmt.Errorf("demasiadas variables (más de %d)", maxVariables)
		}
	}
	return vars, nil
}

func valorEnv(v string) (string, error) {
	if len(v) == 0 {
		return "", nil
	}
	switch v[0] {
	case '\'':
		if len(v) < 2 || v[len(v)-1] != '\'' {
			return "", errors.New("comilla simple sin cerrar")
		}
		return v[1 : len(v)-1], nil
	case '"':
		if len(v) < 2 || v[len(v)-1] != '"' {
			return "", errors.New("comilla doble sin cerrar")
		}
		var b strings.Builder
		cuerpo := v[1 : len(v)-1]
		for i := 0; i < len(cuerpo); i++ {
			c := cuerpo[i]
			if c != '\\' || i == len(cuerpo)-1 {
				b.WriteByte(c)
				continue
			}
			i++
			switch cuerpo[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '"', '\\', '$':
				b.WriteByte(cuerpo[i])
			default:
				b.WriteByte('\\')
				b.WriteByte(cuerpo[i])
			}
		}
		return b.String(), nil
	}
	// Sin comillas: un comentario en línea empieza en « #».
	if i := strings.Index(v, " #"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	return v, nil
}
