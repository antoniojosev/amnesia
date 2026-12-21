package acceso

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Un vínculo deja que otro daemon (el orquestador, que corre como otro usuario,
// en otra distro…) hable con este. Lo crea quien corre este daemon
// (`amnesia link create`) y produce un código que se pega en el orquestador
// (`amnesia link add`). Este daemon guarda solo la huella del token
// (Concedidos); el orquestador guarda el token para usarlo (Vinculos).

// Alcances de un vínculo.
const (
	// AlcanceControl: todo lo que puede la interfaz (terminales, cambios…),
	// salvo gestionar el acceso de este daemon.
	AlcanceControl = "control"
	// AlcanceVer: tableros, tarjetas, sesiones y estado. Sin terminales,
	// archivos, git, memoria ni cambios.
	AlcanceVer = "view"
)

// ValidarAlcance comprueba un alcance.
func ValidarAlcance(a string) error {
	if a == AlcanceControl || a == AlcanceVer {
		return nil
	}
	return fmt.Errorf("alcance %q no válido (control | view)", a)
}

var nombreRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// ValidarNombre comprueba el nombre de un host o de un vínculo.
func ValidarNombre(n string) error {
	if !nombreRe.MatchString(n) {
		return fmt.Errorf("nombre %q no válido: minúsculas, números, «.», «_» o «-», hasta 63", n)
	}
	return nil
}

// Concedido es un vínculo que este daemon dio a otro.
type Concedido struct {
	ID        string    `json:"id"`
	Nombre    string    `json:"nombre"`
	Alcance   string    `json:"alcance"`
	Huella    string    `json:"huella"`
	Creado    time.Time `json:"creado"`
	UltimoUso time.Time `json:"ultimo_uso,omitzero"`
}

// Concedidos es el registro de vínculos dados, en un archivo 0600.
type Concedidos struct {
	ruta string

	mu       sync.Mutex
	lista    []Concedido
	guardado time.Time
}

// AbrirConcedidos carga el registro de ruta (vacío si no existe).
func AbrirConcedidos(ruta string) (*Concedidos, error) {
	c := &Concedidos{ruta: ruta}
	b, err := os.ReadFile(ruta)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &c.lista); err != nil {
		return nil, fmt.Errorf("%s: %w", ruta, err)
	}
	return c, nil
}

// Crear da un vínculo nuevo y devuelve su token (solo esta vez) y su registro.
func (c *Concedidos) Crear(nombre, alcance string, ahora time.Time) (string, Concedido, error) {
	return c.crear(nombre, alcance, ahora, false)
}

// Reemplazar es Crear revocando antes los vínculos con el mismo nombre (p. ej. al
// reinstalar amnesia en una distro: el orquestador guarda el nuevo).
func (c *Concedidos) Reemplazar(nombre, alcance string, ahora time.Time) (string, Concedido, error) {
	return c.crear(nombre, alcance, ahora, true)
}

func (c *Concedidos) crear(nombre, alcance string, ahora time.Time, reemplazar bool) (string, Concedido, error) {
	if err := ValidarNombre(nombre); err != nil {
		return "", Concedido{}, err
	}
	if err := ValidarAlcance(alcance); err != nil {
		return "", Concedido{}, err
	}
	token, err := Aleatorio(32)
	if err != nil {
		return "", Concedido{}, err
	}
	id, err := Aleatorio(6)
	if err != nil {
		return "", Concedido{}, err
	}
	v := Concedido{ID: strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(id)), Nombre: nombre, Alcance: alcance, Huella: Huella(token), Creado: ahora.UTC()}
	c.mu.Lock()
	defer c.mu.Unlock()
	antes := c.lista
	if reemplazar {
		nueva := make([]Concedido, 0, len(c.lista)+1)
		for _, x := range c.lista {
			if x.Nombre != nombre {
				nueva = append(nueva, x)
			}
		}
		c.lista = nueva
	}
	c.lista = append(c.lista, v)
	if err := c.guardarLocked(); err != nil {
		c.lista = antes
		return "", Concedido{}, err
	}
	return token, v, nil
}

// Validar busca el vínculo de token y anota su último uso.
func (c *Concedidos) Validar(token string, ahora time.Time) (Concedido, bool) {
	h := Huella(token)
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.lista {
		if Iguales(c.lista[i].Huella, h) {
			c.lista[i].UltimoUso = ahora.UTC()
			// El último uso es informativo: no se escribe el disco en cada petición.
			if ahora.Sub(c.guardado) > 5*time.Minute {
				_ = c.guardarLocked()
			}
			return c.lista[i], true
		}
	}
	return Concedido{}, false
}

// Listar devuelve los vínculos dados, del más nuevo al más viejo.
func (c *Concedidos) Listar() []Concedido {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := append([]Concedido(nil), c.lista...)
	sort.Slice(out, func(i, j int) bool { return out[i].Creado.After(out[j].Creado) })
	return out
}

// ErrNoExiste: no hay un vínculo con ese id o nombre.
var ErrNoExiste = errors.New("no existe ese vínculo")

// Revocar quita el vínculo con ese id (o, si no hay, con ese nombre).
func (c *Concedidos) Revocar(idONombre string) (Concedido, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, campo := range []func(Concedido) string{
		func(v Concedido) string { return v.ID },
		func(v Concedido) string { return v.Nombre },
	} {
		for i, v := range c.lista {
			if campo(v) == idONombre {
				c.lista = append(c.lista[:i:i], c.lista[i+1:]...)
				return v, c.guardarLocked()
			}
		}
	}
	return Concedido{}, ErrNoExiste
}

func (c *Concedidos) guardarLocked() error {
	c.guardado = time.Now()
	return escribirJSON(c.ruta, c.lista)
}

// Vinculo es lo que el orquestador guarda de otro daemon para hablarle.
type Vinculo struct {
	Host    string `json:"host"`
	URL     string `json:"url"`
	Token   string `json:"token"`
	Alcance string `json:"alcance"`
	// Etiqueta es el nombre que se muestra (vacío = el host).
	Etiqueta string `json:"etiqueta,omitempty"`
	// Tipo de entorno: usuario | wsl | nativo | … (informativo).
	Tipo     string    `json:"tipo,omitempty"`
	Agregado time.Time `json:"agregado"`
}

// Vinculos es el registro de vínculos del orquestador (archivo 0600: lleva tokens).
type Vinculos struct {
	ruta string

	mu    sync.Mutex
	lista []Vinculo
}

// AbrirVinculos carga el registro de ruta (vacío si no existe).
func AbrirVinculos(ruta string) (*Vinculos, error) {
	v := &Vinculos{ruta: ruta}
	b, err := os.ReadFile(ruta)
	if errors.Is(err, fs.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &v.lista); err != nil {
		return nil, fmt.Errorf("%s: %w", ruta, err)
	}
	return v, nil
}

// Listar devuelve los vínculos ordenados por host.
func (v *Vinculos) Listar() []Vinculo {
	if v == nil {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	out := append([]Vinculo(nil), v.lista...)
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out
}

// De devuelve el vínculo de host.
func (v *Vinculos) De(host string) (Vinculo, bool) {
	if v == nil {
		return Vinculo{}, false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, x := range v.lista {
		if x.Host == host {
			return x, true
		}
	}
	return Vinculo{}, false
}

// TokenPara da el token del vínculo cuya URL apunta a dir ("127.0.0.1:9811").
func (v *Vinculos) TokenPara(dir string) string {
	if v == nil {
		return ""
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, x := range v.lista {
		if u, err := url.Parse(x.URL); err == nil && strings.EqualFold(u.Host, dir) {
			return x.Token
		}
	}
	return ""
}

// Guardar añade o reemplaza (por host) un vínculo.
func (v *Vinculos) Guardar(x Vinculo) error {
	if err := ValidarNombre(x.Host); err != nil {
		return err
	}
	if err := ValidarURLLoopback(x.URL); err != nil {
		return err
	}
	if err := ValidarAlcance(x.Alcance); err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	nueva := make([]Vinculo, 0, len(v.lista)+1)
	for _, y := range v.lista {
		if y.Host != x.Host {
			nueva = append(nueva, y)
		}
	}
	nueva = append(nueva, x)
	if err := escribirJSON(v.ruta, nueva); err != nil {
		return err
	}
	v.lista = nueva
	return nil
}

// Quitar borra el vínculo de host.
func (v *Vinculos) Quitar(host string) (Vinculo, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for i, y := range v.lista {
		if y.Host == host {
			nueva := append(v.lista[:i:i], v.lista[i+1:]...)
			if err := escribirJSON(v.ruta, nueva); err != nil {
				return Vinculo{}, err
			}
			v.lista = nueva
			return y, nil
		}
	}
	return Vinculo{}, ErrNoExiste
}

// ValidarURLLoopback: http a una IP de loopback con puerto, sin ruta ni usuario.
// Un vínculo a otra máquina irá por un túnel (ssh -L) que acaba en loopback.
func ValidarURLLoopback(u string) error {
	p, err := url.Parse(u)
	if err != nil || p.Scheme != "http" || (p.Path != "" && p.Path != "/") || p.User != nil || p.RawQuery != "" {
		return fmt.Errorf("url %q no válida: http://127.0.0.1:<puerto>", u)
	}
	ip := net.ParseIP(p.Hostname())
	if ip == nil || !ip.IsLoopback() || p.Port() == "" {
		return fmt.Errorf("url %q no es de loopback con puerto", u)
	}
	return nil
}

// PrefijoCodigo marca un código de vínculo.
const PrefijoCodigo = "amnesia-link-v1."

// Codigo es lo que lleva un código de vínculo.
type Codigo struct {
	Host    string `json:"host"`
	URL     string `json:"url"`
	Token   string `json:"token"`
	Alcance string `json:"alcance"`
	Tipo    string `json:"tipo,omitempty"`
}

// Codificar arma el texto que se pega en el orquestador.
func (c Codigo) Codificar() string {
	b, _ := json.Marshal(c)
	return PrefijoCodigo + base64.RawURLEncoding.EncodeToString(b)
}

// DecodificarCodigo lee y valida un código de vínculo.
func DecodificarCodigo(s string) (Codigo, error) {
	s = strings.TrimSpace(s)
	resto, ok := strings.CutPrefix(s, PrefijoCodigo)
	if !ok {
		return Codigo{}, errors.New("eso no es un código de vínculo de amnesia (empieza por " + PrefijoCodigo + ")")
	}
	b, err := base64.RawURLEncoding.DecodeString(resto)
	if err != nil {
		return Codigo{}, errors.New("el código de vínculo está cortado o mal copiado")
	}
	var c Codigo
	if err := json.Unmarshal(b, &c); err != nil {
		return Codigo{}, errors.New("el código de vínculo está cortado o mal copiado")
	}
	if err := ValidarNombre(c.Host); err != nil {
		return Codigo{}, err
	}
	if err := ValidarURLLoopback(c.URL); err != nil {
		return Codigo{}, err
	}
	if err := ValidarAlcance(c.Alcance); err != nil {
		return Codigo{}, err
	}
	if len(c.Token) < 32 {
		return Codigo{}, errors.New("el código de vínculo no trae un token válido")
	}
	return c, nil
}

// escribirJSON escribe v en ruta de forma atómica con permisos 0600.
func escribirJSON(ruta string, v any) error {
	if err := os.MkdirAll(filepath.Dir(ruta), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(ruta), "."+filepath.Base(ruta)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), ruta)
}
