package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	dg "github.com/antoniojosev/amnesia/internal/diagnostico"
)

// sano es un sistema donde todo está bien; cada prueba rompe una cosa.
func sano() *medico {
	todas := []dg.Herramienta{
		{Nombre: "git", Ruta: "/usr/bin/git", Version: "git version 2.50"},
		{Nombre: "claude", Ruta: "/home/a/.local/bin/claude", Version: "2.1.300"},
		{Nombre: "opencode", Ruta: "/usr/bin/opencode", Version: "1.0"},
		{Nombre: "gh", Ruta: "/usr/bin/gh", Version: "gh 2.80"},
	}
	return &medico{
		goos: "linux", version: "v0.2.0", home: "/home/a/.amnesia", escuchar: "127.0.0.1:9810",
		ultima:    func(context.Context) (string, error) { return "v0.2.0", nil },
		salud:     func(context.Context) (salud, error) { return salud{OK: true, Version: "v0.2.0"}, nil },
		daemonVe:  func(context.Context) ([]dg.Herramienta, error) { return todas, nil },
		aquiVe:    func(context.Context) []dg.Herramienta { return todas },
		puertoUso: func() bool { return true },
		correr: func(_ context.Context, n string, a ...string) (string, error) {
			switch strings.Join(append([]string{n}, a...), " ") {
			case "systemctl --user is-enabled amnesia.service":
				return "enabled", nil
			case "systemctl --user is-active amnesia.service":
				return "active", nil
			}
			if n == "loginctl" {
				return "yes", nil
			}
			return "", nil
		},
		libre:    func(string) (uint64, bool) { return 50 << 30, true },
		permisos: func(string) (os.FileMode, error) { return 0o700, nil },
	}
}

func porID(cs []dg.Chequeo) map[string]dg.Chequeo {
	m := map[string]dg.Chequeo{}
	for _, c := range cs {
		m[c.ID] = c
	}
	return m
}

func TestDoctorTodoBien(t *testing.T) {
	cs := sano().revisar(context.Background())
	for _, c := range cs {
		if c.Estado != dg.OK {
			t.Errorf("%s: %s %q", c.ID, c.Estado, c.Detalle)
		}
	}
	var b bytes.Buffer
	imprimirChequeos(&b, cs)
	if !strings.Contains(b.String(), "✓ Versión") || !strings.Contains(b.String(), "0 problemas") {
		t.Fatalf("salida:\n%s", b.String())
	}
}

func TestDoctorDaemon(t *testing.T) {
	m := sano()
	m.salud = func(context.Context) (salud, error) { return salud{}, errors.New("rechazada") }
	m.puertoUso = func() bool { return false }
	c := porID(m.revisar(context.Background()))["daemon"]
	if c.Estado != dg.Fallo || !strings.Contains(c.Detalle, "no está corriendo") || !strings.Contains(c.Arreglo, "systemctl --user start amnesia") {
		t.Fatalf("apagado: %+v", c)
	}
	m.puertoUso = func() bool { return true }
	if c := porID(m.revisar(context.Background()))["daemon"]; c.Estado != dg.Fallo || !strings.Contains(c.Detalle, "ocupado por otro programa") {
		t.Fatalf("puerto de otro: %+v", c)
	}
	m = sano()
	m.salud = func(context.Context) (salud, error) { return salud{OK: true, Version: "v0.1.1"}, nil }
	if c := porID(m.revisar(context.Background()))["daemon"]; c.Estado != dg.Aviso || !strings.Contains(c.Arreglo, "restart") {
		t.Fatalf("daemon con otra versión: %+v", c)
	}
}

func TestDoctorVersion(t *testing.T) {
	m := sano()
	m.ultima = func(context.Context) (string, error) { return "v0.3.0", nil }
	if c := porID(m.revisar(context.Background()))["version"]; c.Estado != dg.Aviso || c.Arreglo != "amnesia update" {
		t.Fatalf("hay una más nueva: %+v", c)
	}
	m.ultima = func(context.Context) (string, error) { return "", errors.New("sin red") }
	if c := porID(m.revisar(context.Background()))["version"]; c.Estado != dg.Aviso || !strings.Contains(c.Detalle, "sin red") {
		t.Fatalf("sin red no es un fallo: %+v", c)
	}
}

func TestDoctorHerramientasSegunElDaemon(t *testing.T) {
	m := sano()
	m.daemonVe = func(context.Context) ([]dg.Herramienta, error) {
		return []dg.Herramienta{{Nombre: "git", Ruta: "/usr/bin/git"}, {Nombre: "claude"}, {Nombre: "opencode"}, {Nombre: "gh"}}, nil
	}
	cs := porID(m.revisar(context.Background()))
	if c := cs["claude"]; c.Estado != dg.Fallo || !strings.Contains(c.Detalle, "PATH del daemon") || !strings.Contains(c.Arreglo, "amnesia setup systemd") {
		t.Fatalf("la terminal ve claude pero el daemon no: %+v", c)
	}
	if c := cs["gh"]; c.Estado != dg.Aviso {
		t.Fatalf("gh es opcional: %+v", c)
	}
	// Con un agente basta.
	m.daemonVe = func(context.Context) ([]dg.Herramienta, error) {
		return []dg.Herramienta{{Nombre: "git", Ruta: "/g"}, {Nombre: "claude"}, {Nombre: "opencode", Ruta: "/o"}, {Nombre: "gh", Ruta: "/gh"}}, nil
	}
	cs = porID(m.revisar(context.Background()))
	if cs["claude"].Estado != dg.Omitido || cs["opencode"].Estado != dg.OK {
		t.Fatalf("un agente basta: %+v %+v", cs["claude"], cs["opencode"])
	}
	// Daemon antiguo (sin /api/diagnostico) o apagado: lo que ve esta terminal, diciéndolo.
	m.daemonVe = func(context.Context) ([]dg.Herramienta, error) { return nil, errors.New("404") }
	m.aquiVe = func(context.Context) []dg.Herramienta { return []dg.Herramienta{{Nombre: "git"}} }
	if c := porID(m.revisar(context.Background()))["git"]; c.Estado != dg.Fallo || !strings.Contains(c.Detalle, "PATH de esta terminal") {
		t.Fatalf("sin daemon: %+v", c)
	}
}

func TestDoctorServicio(t *testing.T) {
	m := sano()
	m.correr = func(_ context.Context, n string, a ...string) (string, error) {
		if n == "systemctl" {
			return "disabled", errors.New("exit 1")
		}
		return "no", nil
	}
	cs := porID(m.revisar(context.Background()))
	if cs["servicio"].Estado != dg.Aviso || !strings.Contains(cs["servicio"].Arreglo, "enable --now") {
		t.Fatalf("sin habilitar: %+v", cs["servicio"])
	}
	if cs["linger"].Estado != dg.Aviso || !strings.Contains(cs["linger"].Arreglo, "enable-linger") {
		t.Fatalf("sin linger: %+v", cs["linger"])
	}
	m.correr = func(context.Context, string, ...string) (string, error) { return "", exec.ErrNotFound }
	if c := porID(m.revisar(context.Background()))["servicio"]; c.Estado != dg.Omitido {
		t.Fatalf("sin systemd: %+v", c)
	}
	m = sano()
	m.goos = "windows"
	m.correr = func(context.Context, string, ...string) (string, error) { return "", errors.New("no existe") }
	cs = porID(m.revisar(context.Background()))
	if cs["servicio"].Estado != dg.Aviso || !strings.Contains(cs["servicio"].Arreglo, "setup task") || cs["wsl"].Estado != dg.Fallo {
		t.Fatalf("windows: %+v %+v", cs["servicio"], cs["wsl"])
	}
}

func TestDoctorDatos(t *testing.T) {
	m := sano()
	m.permisos = func(string) (os.FileMode, error) { return 0o755, nil }
	if c := porID(m.revisar(context.Background()))["datos"]; c.Estado != dg.Aviso || !strings.Contains(c.Arreglo, "chmod 700") {
		t.Fatalf("permisos abiertos: %+v", c)
	}
	m = sano()
	m.libre = func(string) (uint64, bool) { return 100 << 20, true }
	if c := porID(m.revisar(context.Background()))["datos"]; c.Estado != dg.Fallo {
		t.Fatalf("sin espacio: %+v", c)
	}
	m = sano()
	m.permisos = func(string) (os.FileMode, error) { return 0, os.ErrNotExist }
	if c := porID(m.revisar(context.Background()))["datos"]; c.Estado != dg.Aviso {
		t.Fatalf("aún sin carpeta: %+v", c)
	}
}
