package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/config"
)

// primerArranque ajusta una instalación nueva (sin config.yaml) a una máquina
// donde ya corre amnesia para otro usuario: el puerto por defecto estaría
// ocupado y el nombre del host (el de la máquina) sería el mismo. Elige un
// puerto libre del rango de amnesia y «<máquina>-<usuario>», y los deja escritos
// en config.yaml. Con config.yaml no toca nada: lo que hay manda.
func primerArranque(home string, cfg config.Config) (config.Config, error) {
	ruta := filepath.Join(home, "config.yaml")
	if _, err := os.Stat(ruta); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if os.Getenv("WSL_DISTRO_NAME") != "" {
		return cfg, nil // en WSL el host es la distro y el puerto lo elige quien instala
	}
	host, puerto, err := net.SplitHostPort(cfg.Escuchar)
	if err != nil || puertoLibre(cfg.Escuchar) {
		return cfg, nil
	}
	ocupado := hostDe(cfg.Escuchar)
	libre := ""
	base, _ := strconv.Atoi(puerto)
	for p := base + 1; p < base+30; p++ {
		dir := net.JoinHostPort(host, strconv.Itoa(p))
		if puertoLibre(dir) {
			libre = dir
			break
		}
	}
	if libre == "" {
		return cfg, fmt.Errorf("el puerto %s está ocupado y no hay otro libre cerca: fija listen en %s", puerto, ruta)
	}
	cfg.Escuchar = libre
	cambios := "listen: " + libre + "\n"
	if ocupado == cfg.Host {
		if u, err := user.Current(); err == nil {
			cfg.Host = nombreHost(cfg.Host + "-" + u.Username)
			cambios = "host: " + cfg.Host + "\n" + cambios
		}
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return cfg, err
	}
	contenido := "# Escrito en el primer arranque: en este equipo ya corre amnesia para otro usuario.\n" + cambios
	if err := os.WriteFile(ruta, []byte(contenido), 0o600); err != nil {
		return cfg, err
	}
	slog.Info("primer arranque con amnesia de otro usuario en el equipo", "host", cfg.Host, "listen", cfg.Escuchar)
	return cfg, cfg.Validar()
}

func puertoLibre(dir string) bool {
	ln, err := net.Listen("tcp", dir)
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// hostDe pregunta a /healthz quién escucha en dir ("" si no es amnesia).
func hostDe(dir string) string {
	cli := &http.Client{Timeout: 800 * time.Millisecond}
	res, err := cli.Get("http://" + dir + "/healthz")
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	var s struct {
		Host string `json:"host"`
	}
	if json.NewDecoder(http.MaxBytesReader(nil, res.Body, 64<<10)).Decode(&s) != nil {
		return ""
	}
	return s.Host
}

var noHost = regexp.MustCompile(`[^a-z0-9._-]+`)

func nombreHost(s string) string {
	n := strings.Trim(noHost.ReplaceAllString(strings.ToLower(s), "-"), "._-")
	if len(n) > 63 {
		n = n[:63]
	}
	return n
}
