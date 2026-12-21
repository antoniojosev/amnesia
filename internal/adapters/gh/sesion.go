package gh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Cuenta es una cuenta de gh en un host de GitHub, tal como la da
// `gh auth status --json hosts`. Nunca lleva el token.
type Cuenta struct {
	Host      string   `json:"host"`
	Login     string   `json:"login,omitempty"`
	Activa    bool     `json:"activa"`
	Valida    bool     `json:"valida"`              // el token funciona (state success)
	Error     string   `json:"error,omitempty"`     // por qué no, si gh lo dice
	Scopes    []string `json:"scopes,omitempty"`    // permisos del token
	Protocolo string   `json:"protocolo,omitempty"` // https | ssh: cómo clona y empuja git
}

// Sesion es lo que gh sabe de sus cuentas con una configuración dada.
type Sesion struct {
	Instalado bool     `json:"instalado"`
	Version   string   `json:"version,omitempty"`
	Cuentas   []Cuenta `json:"cuentas"`
	// SinDetalle: este gh no sabe dar sus cuentas en JSON (anterior a --json);
	// solo se sabe si hay una sesión que sirve.
	SinDetalle bool `json:"sin_detalle,omitempty"`
}

// ConSesion dice si alguna cuenta sirve.
func (s Sesion) ConSesion() bool {
	for _, c := range s.Cuentas {
		if c.Valida {
			return true
		}
	}
	return false
}

// Sesion pregunta a gh por sus cuentas con ghConfigDir (vacío = la configuración
// por defecto de quien corre el daemon). gh comprueba cada token contra GitHub,
// así que necesita red: sin ella las cuentas salen como no válidas con su motivo.
func (c Cliente) Sesion(ctx context.Context, ghConfigDir string) (Sesion, error) {
	if !c.Disponible() {
		return Sesion{Cuentas: []Cuenta{}}, nil
	}
	s := Sesion{Instalado: true, Cuentas: []Cuenta{}}
	if out, err := c.correrCrudo(ctx, "", ghConfigDir, "--version"); err == nil {
		s.Version = ParsearVersion(out)
	}
	out, err := c.correrCrudo(ctx, "", ghConfigDir, "auth", "status", "--json", "hosts")
	if err == nil {
		cs, perr := ParsearCuentas(out)
		if perr != nil {
			return s, perr
		}
		s.Cuentas = cs
		return s, nil
	}
	var es *ErrSalida
	if !errors.As(err, &es) || !strings.Contains(es.Stderr, "--json") {
		return s, err
	}
	// gh sin --json en auth status: solo el código de salida dice si hay sesión.
	s.SinDetalle = true
	if _, err := c.correrCrudo(ctx, "", ghConfigDir, "auth", "status"); err == nil {
		s.Cuentas = []Cuenta{{Host: "github.com", Activa: true, Valida: true}}
	} else if !errors.As(err, &es) {
		return s, err
	}
	return s, nil
}

// correrCrudo es como correr, pero deja el error de gh tal cual (sin traducir
// «sin sesión»): Sesion lo interpreta por su cuenta.
func (c Cliente) correrCrudo(ctx context.Context, dir, ghConfigDir string, args ...string) ([]byte, error) {
	t := c.Timeout
	if t <= 0 {
		t = TimeoutPorDefecto
	}
	ctx, cancel := context.WithTimeout(ctx, t)
	defer cancel()
	run := c.Ejecutar
	if run == nil {
		run = ejecutar
	}
	return run(ctx, dir, entornoGH(ghConfigDir), args...)
}

// ParsearVersion saca «2.108.0» de la primera línea de `gh --version`.
func ParsearVersion(b []byte) string {
	linea, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	campos := strings.Fields(linea)
	for i, f := range campos {
		if f == "version" && i+1 < len(campos) {
			return campos[i+1]
		}
	}
	return ""
}

// ParsearCuentas lee la salida de `gh auth status --json hosts`. Las cuentas
// salen con github.com primero y el resto de hosts por nombre; en cada host, la
// activa primero.
func ParsearCuentas(b []byte) ([]Cuenta, error) {
	var crudo struct {
		Hosts map[string][]struct {
			State       string `json:"state"`
			Error       string `json:"error"`
			Active      bool   `json:"active"`
			Host        string `json:"host"`
			Login       string `json:"login"`
			Scopes      string `json:"scopes"`
			GitProtocol string `json:"gitProtocol"`
		} `json:"hosts"`
	}
	if err := json.Unmarshal(b, &crudo); err != nil {
		return nil, fmt.Errorf("salida de gh auth status inesperada: %w", err)
	}
	out := []Cuenta{}
	for host, cs := range crudo.Hosts {
		for _, x := range cs {
			h := x.Host
			if h == "" {
				h = host
			}
			c := Cuenta{Host: h, Login: x.Login, Activa: x.Active, Valida: x.State == "success", Protocolo: x.GitProtocol}
			if !c.Valida {
				c.Error = strings.TrimSpace(x.Error)
				if c.Error == "" {
					c.Error = "el token no sirve (" + x.State + ")"
				}
			}
			for _, sc := range strings.Split(x.Scopes, ",") {
				if sc = strings.TrimSpace(sc); sc != "" {
					c.Scopes = append(c.Scopes, sc)
				}
			}
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Host != out[j].Host {
			if gi, gj := out[i].Host == "github.com", out[j].Host == "github.com"; gi != gj {
				return gi
			}
			return out[i].Host < out[j].Host
		}
		return out[i].Activa && !out[j].Activa
	})
	return out, nil
}
