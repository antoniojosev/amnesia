package app

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/pty"
)

// PNG de 1×1 px.
var pngDePrueba, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")

func TestGuardarImagenPegada(t *testing.T) {
	tr := trabajoConTerminales(t)
	tr.DirRun = t.TempDir()
	terminalConGuion(t, tr, pty.Opciones{ID: "t1", Persona: "ana"}, "true")

	ruta, err := tr.GuardarImagenPegada("t1", bytes.NewReader(pngDePrueba))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(ruta) != filepath.Join(tr.DirRun, "pegados") || !strings.HasSuffix(ruta, ".png") || strings.ContainsAny(ruta, " '\"") {
		t.Errorf("ruta: %s", ruta)
	}
	st, err := os.Stat(ruta)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("el archivo debe ser solo de la persona: %v %v", st.Mode(), err)
	}
	if d, _ := os.Stat(filepath.Dir(ruta)); d.Mode().Perm() != 0o700 {
		t.Errorf("la carpeta debe ser solo de la persona: %v", d.Mode())
	}
	if b, _ := os.ReadFile(ruta); !bytes.Equal(b, pngDePrueba) {
		t.Error("el contenido no es la imagen")
	}
}

func TestGuardarImagenPegadaRechaza(t *testing.T) {
	tr := trabajoConTerminales(t)
	tr.DirRun = t.TempDir()
	terminalConGuion(t, tr, pty.Opciones{ID: "t1", Persona: "ana"}, "true")

	if _, err := tr.GuardarImagenPegada("no-existe", bytes.NewReader(pngDePrueba)); !errors.Is(err, pty.ErrNoExiste) {
		t.Errorf("terminal inexistente: %v", err)
	}
	// El tipo se decide por el contenido, no por lo que diga el navegador.
	if _, err := tr.GuardarImagenPegada("t1", strings.NewReader("#!/bin/sh\nrm -rf ~\n")); !errors.Is(err, ErrImagenInvalida) {
		t.Errorf("un guion no es una imagen: %v", err)
	}
	grande := append(append([]byte{}, pngDePrueba...), make([]byte, MaxImagenPegada)...)
	if _, err := tr.GuardarImagenPegada("t1", bytes.NewReader(grande)); !errors.Is(err, ErrImagenGrande) {
		t.Errorf("imagen grande: %v", err)
	}
	if ents, _ := os.ReadDir(filepath.Join(tr.DirRun, "pegados")); len(ents) != 0 {
		t.Errorf("lo rechazado no deja archivos: %v", ents)
	}
}

func TestLimpiarPegadosBorraLasViejas(t *testing.T) {
	dir := t.TempDir()
	vieja, nueva, otra := filepath.Join(dir, "imagen-vieja.png"), filepath.Join(dir, "imagen-nueva.png"), filepath.Join(dir, "otra.txt")
	for _, f := range []string{vieja, nueva, otra} {
		_ = os.WriteFile(f, []byte("x"), 0o600)
	}
	hace := time.Now().Add(-VidaImagenPegada - time.Hour)
	_ = os.Chtimes(vieja, hace, hace)
	_ = os.Chtimes(otra, hace, hace)
	limpiarPegados(dir, time.Now())
	if _, err := os.Stat(vieja); !os.IsNotExist(err) {
		t.Error("la vieja debía borrarse")
	}
	for _, f := range []string{nueva, otra} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("%s no debía borrarse", filepath.Base(f))
		}
	}
}
