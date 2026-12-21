// Package peers anuncia el daemon de cada distro en un directorio compartido
// (en WSL, /mnt/c/Users/<user>/.amnesia/peers) y lee los anuncios de los demás.
//
// Un anuncio solo lleva host, URL de loopback, distro, versión y latido: nada
// del workspace. Cualquiera con acceso al directorio podría escribir un anuncio,
// así que Leer descarta toda URL que no sea http a una IP de loopback.
package peers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

// CadaLatido es cada cuánto se reescribe el anuncio.
const CadaLatido = 15 * time.Second

// Anuncio es lo que un daemon publica de sí mismo.
type Anuncio struct {
	Host        string    `json:"host"`
	URL         string    `json:"url"` // http://127.0.0.1:<puerto>
	Distro      string    `json:"distro,omitempty"`
	Version     string    `json:"version"`
	PID         int       `json:"pid"`
	Orquestador bool      `json:"orquestador,omitempty"`
	Latido      time.Time `json:"latido"`
	// Apagado se fija al parar limpiamente: distingue "dormido" de "inaccesible".
	Apagado bool `json:"apagado,omitempty"`
}

var hostRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// Validar comprueba que el anuncio es usable y no apunta fuera de loopback.
func (a Anuncio) Validar() error {
	if !hostRe.MatchString(a.Host) {
		return fmt.Errorf("host inválido: %q", a.Host)
	}
	u, err := url.Parse(a.URL)
	if err != nil || u.Scheme != "http" || u.Path != "" && u.Path != "/" || u.User != nil {
		return fmt.Errorf("url inválida: %q", a.URL)
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsLoopback() || u.Port() == "" {
		return fmt.Errorf("url no es loopback con puerto: %q", a.URL)
	}
	return nil
}

// renombrar mueve origen sobre destino. En Windows el renombrado falla con «Access
// is denied» mientras otro proceso (o este mismo, al descubrir peers) tiene
// destino abierto sin permiso de borrado: unos reintentos cortos lo resuelven.
func renombrar(origen, destino string) error {
	var err error
	for i := 0; i < 8; i++ {
		if err = os.Rename(origen, destino); err == nil || runtime.GOOS != "windows" {
			return err
		}
		time.Sleep(time.Duration(i+1) * 15 * time.Millisecond)
	}
	return err
}

// Escribir guarda el anuncio en <dir>/<host>.json de forma atómica.
func Escribir(dir string, a Anuncio) error {
	if err := a.Validar(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+a.Host+"-*.tmp")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := renombrar(tmp.Name(), filepath.Join(dir, a.Host+".json")); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// Leer devuelve los anuncios válidos de dir, ordenados por host. Los archivos
// ilegibles o inválidos se ignoran (y se devuelven como avisos).
func Leer(dir string) ([]Anuncio, []error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, []error{err}
	}
	var out []Anuncio
	var avisos []error
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || strings.HasPrefix(n, ".") || filepath.Ext(n) != ".json" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			avisos = append(avisos, fmt.Errorf("%s: %w", n, err))
			continue
		}
		var a Anuncio
		if err := json.Unmarshal(b, &a); err != nil {
			avisos = append(avisos, fmt.Errorf("%s: %w", n, err))
			continue
		}
		if err := a.Validar(); err != nil || a.Host+".json" != n {
			avisos = append(avisos, fmt.Errorf("%s: anuncio descartado: %v", n, err))
			continue
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out, avisos
}

// Anunciar escribe el anuncio ya y luego cada `cada`, hasta que ctx se cancela;
// al salir lo marca como apagado. Los errores van a alError (puede ser nil).
func Anunciar(ctx context.Context, dir string, a Anuncio, cada time.Duration, reloj func() time.Time, alError func(error)) {
	if reloj == nil {
		reloj = time.Now
	}
	escribir := func() {
		a.Latido = reloj().UTC()
		if err := Escribir(dir, a); err != nil && alError != nil {
			alError(err)
		}
	}
	escribir()
	t := time.NewTicker(cada)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			a.Apagado = true
			escribir()
			return
		case <-t.C:
			escribir()
		}
	}
}

// DirPorDefecto resuelve el directorio compartido entre distros: en Windows,
// %USERPROFILE%\.amnesia\peers; en WSL, ese mismo directorio visto desde Linux
// (/mnt/c/Users/<user>/.amnesia/peers); fuera de ellos, "" (sin peers).
// Bajo systemd no suele haber interop con Windows (cmd.exe falla); entonces se
// usa el único usuario real de /mnt/c/Users, si solo hay uno.
func DirPorDefecto(ctx context.Context) string {
	if runtime.GOOS == "windows" {
		return dirWindows(os.Getenv("USERPROFILE"), os.UserHomeDir)
	}
	if os.Getenv("WSL_DISTRO_NAME") == "" {
		return ""
	}
	if p := perfilPorCmd(ctx); p != "" {
		return filepath.Join(p, ".amnesia", "peers")
	}
	if p := perfilUnico("/mnt/c/Users"); p != "" {
		return filepath.Join(p, ".amnesia", "peers")
	}
	return ""
}

// dirWindows es <perfil>\.amnesia\peers: el mismo directorio que ven las distros
// WSL en /mnt/c/Users/<user>/.amnesia/peers. perfil es %USERPROFILE%; si está
// vacío se pregunta a home.
func dirWindows(perfil string, home func() (string, error)) string {
	if perfil == "" {
		p, err := home()
		if err != nil || p == "" {
			return ""
		}
		perfil = p
	}
	return filepath.Join(perfil, ".amnesia", "peers")
}

func perfilPorCmd(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "cmd.exe", "/c", "echo %USERPROFILE%")
	cmd.Dir = "/mnt/c" // desde una ruta \\wsl$ cmd.exe se queja del cwd
	b, err := cmd.Output()
	if err != nil {
		return ""
	}
	win := strings.TrimSpace(string(b))
	if win == "" || strings.Contains(win, "%") {
		return ""
	}
	b, err = exec.CommandContext(ctx, "wslpath", "-u", win).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

var perfilesSistema = map[string]bool{"all users": true, "default": true, "default user": true, "public": true, "defaultaccount": true, "wdagutilityaccount": true}

// perfilUnico devuelve <usuarios>/<user> si hay exactamente un perfil real.
func perfilUnico(usuarios string) string {
	ents, err := os.ReadDir(usuarios)
	if err != nil {
		return ""
	}
	var reales []string
	for _, e := range ents {
		if !e.IsDir() || perfilesSistema[strings.ToLower(e.Name())] {
			continue
		}
		reales = append(reales, filepath.Join(usuarios, e.Name()))
	}
	if len(reales) != 1 {
		return ""
	}
	return reales[0]
}
