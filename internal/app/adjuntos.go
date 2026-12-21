package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Adjuntos: imágenes que la persona pega en el spec de una tarjeta o en el primer
// mensaje de un hilo. A diferencia de las imágenes pegadas en una terminal
// (pegados.go, se purgan a las 24 h) se conservan: son parte de lo que se pidió.
//
//   - Viven en <home>/adjuntos/<workspace>/<nombre>, fuera de cualquier repo,
//     legibles solo por la persona.
//   - El texto las referencia como ![captura 1](adjunto:<nombre>). No hay
//     registro aparte: el spec es la fuente, y así se pueden pegar al crear la
//     tarjeta, antes de que exista.
//   - Al agente le llegan con su ruta absoluta (ConRutasDeAdjuntos), y la carpeta
//     del workspace entra en additionalDirectories de su sesión para que pueda
//     abrirlas sin pedir permiso.
//   - Un modelo las transcribe a texto (Transcriptor) para que el spec se lea sin
//     abrir la imagen.

// PrefijoAdjunto es el esquema con el que el texto referencia un adjunto.
const PrefijoAdjunto = "adjunto:"

var (
	// ErrAdjuntoNoExiste: el nombre no es de un adjunto guardado en ese workspace.
	ErrAdjuntoNoExiste = errors.New("el adjunto no existe")
	// ErrSinAdjuntos: este daemon no tiene carpeta de adjuntos.
	ErrSinAdjuntos = errors.New("este daemon no guarda adjuntos")
	// ErrSinTranscriptor: este daemon no tiene con qué transcribir.
	ErrSinTranscriptor = errors.New("este daemon no transcribe imágenes")
)

// nombreAdjunto es el único formato de nombre que se acepta al leer: el que
// genera GuardarAdjunto. Nunca una ruta.
var nombreAdjunto = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{8}\.(png|jpg|gif|webp)$`)

// refAdjunto encuentra las referencias adjunto:<nombre> en un texto.
var refAdjunto = regexp.MustCompile(`adjunto:([0-9]{8}-[0-9]{6}-[0-9a-f]{8}\.(?:png|jpg|gif|webp))`)

// Adjunto es lo que queda de una imagen guardada.
type Adjunto struct {
	Nombre string `json:"nombre"`
	Ref    string `json:"ref"` // adjunto:<nombre>, lo que va en el texto
	Tipo   string `json:"tipo"`
	Bytes  int    `json:"bytes"`
}

// Transcriptor pasa una imagen a texto con un modelo. Lo implementa cierre.Transcripcion.
type Transcriptor interface {
	Transcribir(ctx context.Context, dir, nombre string, env []string) (string, error)
}

// dirAdjuntos es la carpeta de adjuntos de un workspace ("" si este daemon no guarda).
func (t *Trabajo) dirAdjuntos(ws string) string {
	if t.DirAdjuntos == "" || !workspace.NombreRepoValido(ws) {
		return ""
	}
	return filepath.Join(t.DirAdjuntos, ws)
}

// GuardarAdjunto guarda una imagen (PNG, JPEG, GIF o WebP, por su contenido) en
// el workspace y devuelve cómo referenciarla.
func (t *Trabajo) GuardarAdjunto(wsNombre string, datos io.Reader) (Adjunto, error) {
	if _, ok := t.WorkspacePorNombre(wsNombre); !ok {
		return Adjunto{}, fmt.Errorf("%w: %s", ErrSinWorkspace, wsNombre)
	}
	dir := t.dirAdjuntos(wsNombre)
	if dir == "" {
		return Adjunto{}, ErrSinAdjuntos
	}
	b, err := io.ReadAll(io.LimitReader(datos, MaxImagenPegada+1))
	if err != nil {
		return Adjunto{}, err
	}
	if len(b) > MaxImagenPegada {
		return Adjunto{}, ErrImagenGrande
	}
	tipo := http.DetectContentType(b)
	ext, ok := extensiones[tipo]
	if !ok {
		return Adjunto{}, ErrImagenInvalida
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Adjunto{}, err
	}
	var r [4]byte
	_, _ = rand.Read(r[:])
	nombre := t.ahora().Format("20060102-150405") + "-" + hex.EncodeToString(r[:]) + ext
	ruta := filepath.Join(dir, nombre)
	if err := escribirExclusivo(ruta, b); err != nil {
		return Adjunto{}, err
	}
	return Adjunto{Nombre: nombre, Ref: PrefijoAdjunto + nombre, Tipo: tipo, Bytes: len(b)}, nil
}

// RutaAdjunto da la ruta de un adjunto del workspace, comprobando el nombre.
func (t *Trabajo) RutaAdjunto(wsNombre, nombre string) (string, error) {
	if _, ok := t.WorkspacePorNombre(wsNombre); !ok {
		return "", fmt.Errorf("%w: %s", ErrSinWorkspace, wsNombre)
	}
	dir := t.dirAdjuntos(wsNombre)
	if dir == "" {
		return "", ErrSinAdjuntos
	}
	if !nombreAdjunto.MatchString(nombre) {
		return "", ErrAdjuntoNoExiste
	}
	ruta := filepath.Join(dir, nombre)
	if fi, err := os.Stat(ruta); err != nil || !fi.Mode().IsRegular() {
		return "", ErrAdjuntoNoExiste
	}
	return ruta, nil
}

// TranscribirAdjunto pasa a texto un adjunto del workspace.
func (t *Trabajo) TranscribirAdjunto(ctx context.Context, wsNombre, nombre string) (string, error) {
	if t.Transcriptor == nil {
		return "", ErrSinTranscriptor
	}
	ruta, err := t.RutaAdjunto(wsNombre, nombre)
	if err != nil {
		return "", err
	}
	ws, _ := t.WorkspacePorNombre(wsNombre)
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	texto, err := t.Transcriptor.Transcribir(ctx, filepath.Dir(ruta), nombre, workspace.EntornoProceso(ws, nil))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(tachado(texto)), nil
}

// ConRutasDeAdjuntos cambia cada adjunto:<nombre> del texto por la ruta absoluta
// del archivo, si existe en el workspace: es como el agente lo abre. Los que no
// existen se dejan como están.
func (t *Trabajo) ConRutasDeAdjuntos(wsNombre, texto string) string {
	dir := t.dirAdjuntos(wsNombre)
	if dir == "" || !strings.Contains(texto, PrefijoAdjunto) {
		return texto
	}
	return refAdjunto.ReplaceAllStringFunc(texto, func(m string) string {
		ruta := filepath.Join(dir, strings.TrimPrefix(m, PrefijoAdjunto))
		if _, err := os.Stat(ruta); err != nil {
			return m
		}
		return ruta
	})
}

// dirsExtraSesion son las carpetas que una sesión del workspace puede leer sin
// pedir permiso, además de la suya: la de sus adjuntos.
func (t *Trabajo) dirsExtraSesion(ws workspace.Workspace) []string {
	if d := t.dirAdjuntos(ws.Nombre); d != "" {
		return []string{d}
	}
	return nil
}

func escribirExclusivo(ruta string, b []byte) error {
	f, err := os.OpenFile(ruta, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(ruta)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(ruta)
		return err
	}
	return nil
}
