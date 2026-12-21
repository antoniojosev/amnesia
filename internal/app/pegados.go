package app

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Imágenes pegadas en una terminal. El navegador no puede escribir una imagen en
// la terminal: la interfaz la sube al daemon, que la guarda en un archivo propio
// de la persona, y en la terminal se pega su ruta. Claude Code (y otros agentes)
// convierten la ruta de una imagen pegada en una imagen adjunta, igual que al
// arrastrar un archivo. Así funciona también con el navegador en otra máquina,
// donde el agente no tiene acceso al portapapeles.

// MaxImagenPegada es el tope de una imagen pegada.
const MaxImagenPegada = 20 << 20

// VidaImagenPegada es cuánto se conserva una imagen pegada: el agente la lee al
// recibir el mensaje, no hace falta guardarla más.
const VidaImagenPegada = 24 * time.Hour

var (
	// ErrImagenInvalida: lo pegado no es una imagen PNG, JPEG, GIF o WebP.
	ErrImagenInvalida = errors.New("lo pegado no es una imagen PNG, JPEG, GIF o WebP")
	// ErrImagenGrande: lo pegado pasa de MaxImagenPegada.
	ErrImagenGrande = fmt.Errorf("la imagen pasa de %d MB", MaxImagenPegada>>20)
)

// extensiones de las imágenes aceptadas, por el tipo que detecta el contenido
// (no el que dice el navegador).
var extensiones = map[string]string{
	"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp",
}

// GuardarImagenPegada guarda una imagen pegada en la terminal id y devuelve la
// ruta absoluta del archivo (solo legible por la persona).
func (t *Trabajo) GuardarImagenPegada(id string, datos io.Reader) (string, error) {
	if t.Terminales == nil {
		return "", errors.New("sin terminales")
	}
	if _, err := t.Terminales.Obtener(id); err != nil {
		return "", err
	}
	b, err := io.ReadAll(io.LimitReader(datos, MaxImagenPegada+1))
	if err != nil {
		return "", err
	}
	if len(b) > MaxImagenPegada {
		return "", ErrImagenGrande
	}
	ext, ok := extensiones[http.DetectContentType(b)]
	if !ok {
		return "", ErrImagenInvalida
	}
	dir := filepath.Join(t.DirRun, "pegados")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	limpiarPegados(dir, time.Now())
	var r [4]byte
	_, _ = rand.Read(r[:])
	nombre := "imagen-" + time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(r[:]) + ext
	ruta := filepath.Join(dir, nombre)
	f, err := os.OpenFile(ruta, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(ruta)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(ruta)
		return "", err
	}
	return ruta, nil
}

// limpiarPegados borra las imágenes pegadas más viejas que VidaImagenPegada.
func limpiarPegados(dir string, ahora time.Time) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "imagen-") {
			continue
		}
		if i, err := e.Info(); err == nil && ahora.Sub(i.ModTime()) > VidaImagenPegada {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
