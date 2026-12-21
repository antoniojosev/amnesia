package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type transcriptorFalso struct {
	dir, nombre *string
	texto       string
	err         error
}

func (f transcriptorFalso) Transcribir(_ context.Context, dir, nombre string, _ []string) (string, error) {
	*f.dir, *f.nombre = dir, nombre
	return f.texto, f.err
}

func conAdjuntos(t *testing.T) *entornoSesiones {
	t.Helper()
	e := nuevoEntornoSesiones(t)
	e.tr.DirAdjuntos = filepath.Join(t.TempDir(), "adjuntos")
	return e
}

// Una imagen se guarda en la carpeta del workspace, fuera del repo, solo legible
// por la persona, con un nombre que no se puede elegir.
func TestGuardarAdjuntoYLeerlo(t *testing.T) {
	e := conAdjuntos(t)
	a, err := e.tr.GuardarAdjunto("personal", bytes.NewReader(pngDePrueba))
	if err != nil {
		t.Fatal(err)
	}
	if !nombreAdjunto.MatchString(a.Nombre) || a.Ref != "adjunto:"+a.Nombre || a.Tipo != "image/png" || a.Bytes != len(pngDePrueba) {
		t.Fatalf("adjunto: %+v", a)
	}
	ruta, err := e.tr.RutaAdjunto("personal", a.Nombre)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(ruta) != filepath.Join(e.tr.DirAdjuntos, "personal") || strings.HasPrefix(ruta, e.repo) {
		t.Errorf("ruta: %s", ruta)
	}
	if fi, _ := os.Stat(ruta); fi.Mode().Perm() != 0o600 {
		t.Errorf("permisos: %v", fi.Mode().Perm())
	}
}

func TestGuardarAdjuntoRechazaLoQueNoEsImagenYWorkspacesAjenos(t *testing.T) {
	e := conAdjuntos(t)
	if _, err := e.tr.GuardarAdjunto("personal", strings.NewReader("#!/bin/sh\necho hola\n")); !errors.Is(err, ErrImagenInvalida) {
		t.Errorf("texto: %v", err)
	}
	if _, err := e.tr.GuardarAdjunto("otro", bytes.NewReader(pngDePrueba)); !errors.Is(err, ErrSinWorkspace) {
		t.Errorf("workspace ajeno: %v", err)
	}
	e.tr.DirAdjuntos = ""
	if _, err := e.tr.GuardarAdjunto("personal", bytes.NewReader(pngDePrueba)); !errors.Is(err, ErrSinAdjuntos) {
		t.Errorf("sin carpeta: %v", err)
	}
}

// Leer solo acepta nombres con el formato que genera GuardarAdjunto: nunca una ruta.
func TestRutaAdjuntoNoSaleDeLaCarpeta(t *testing.T) {
	e := conAdjuntos(t)
	for _, n := range []string{"../../etc/passwd", "..", "x.png", "20261105-101010-abcdef01.png/../a", "20261105-101010-abcdef01.exe", "20261105-101010-abcdef01.png"} {
		if _, err := e.tr.RutaAdjunto("personal", n); !errors.Is(err, ErrAdjuntoNoExiste) {
			t.Errorf("%q: %v", n, err)
		}
	}
}

// Al agente le llegan los adjuntos con su ruta absoluta; lo que no existe se deja.
func TestConRutasDeAdjuntos(t *testing.T) {
	e := conAdjuntos(t)
	a, err := e.tr.GuardarAdjunto("personal", bytes.NewReader(pngDePrueba))
	if err != nil {
		t.Fatal(err)
	}
	texto := "Mira esto:\n![captura 1](" + a.Ref + ")\ny esto ![x](adjunto:20200101-000000-00000000.png)"
	got := e.tr.ConRutasDeAdjuntos("personal", texto)
	ruta, _ := e.tr.RutaAdjunto("personal", a.Nombre)
	if !strings.Contains(got, "![captura 1]("+ruta+")") || !strings.Contains(got, "adjunto:20200101-000000-00000000.png") {
		t.Errorf("texto:\n%s", got)
	}
}

// La transcripción corre en la carpeta de adjuntos del workspace y tacha secretos.
func TestTranscribirAdjunto(t *testing.T) {
	e := conAdjuntos(t)
	a, _ := e.tr.GuardarAdjunto("personal", bytes.NewReader(pngDePrueba))
	if _, err := e.tr.TranscribirAdjunto(e.ctx, "personal", a.Nombre); !errors.Is(err, ErrSinTranscriptor) {
		t.Errorf("sin transcriptor: %v", err)
	}
	var dir, nombre string
	e.tr.Transcriptor = transcriptorFalso{dir: &dir, nombre: &nombre, texto: "Error 500 en /checkout\nAPI_TOKEN=ghp_abcdefghijklmnopqrstuvwx"}
	texto, err := e.tr.TranscribirAdjunto(e.ctx, "personal", a.Nombre)
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join(e.tr.DirAdjuntos, "personal") || nombre != a.Nombre {
		t.Errorf("corrió en %s con %s", dir, nombre)
	}
	if !strings.Contains(texto, "Error 500 en /checkout") || strings.Contains(texto, "ghp_abcdefghijklmnopqrstuvwx") {
		t.Errorf("texto: %q", texto)
	}
}

// La sesión puede leer la carpeta de adjuntos de su workspace sin pedir permiso.
func TestSettingsDeSesionIncluyenLosAdjuntos(t *testing.T) {
	e := conAdjuntos(t)
	ruta, _, err := e.tr.escribirSettings("s1", "", e.tr.dirsExtraSesion(e.ws)...)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(ruta)
	var cfg struct {
		Permissions struct {
			AdditionalDirectories []string `json:"additionalDirectories"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Permissions.AdditionalDirectories) != 1 || cfg.Permissions.AdditionalDirectories[0] != filepath.Join(e.tr.DirAdjuntos, "personal") {
		t.Errorf("settings: %s", b)
	}
}
