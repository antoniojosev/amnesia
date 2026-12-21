package memoria

import (
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
)

// Transcript crudo de una sesión de Claude Code (<config>/projects/<cwd>/<id>.jsonl):
// se COPIA a <workspace>/transcripts/<id>.jsonl en cada Stop (solo lo que se
// agregó desde la última vez) y al terminar la sesión se comprime a
// <id>.jsonl.gz. Claude Code borra los suyos pasado un plazo (cleanupPeriodDays,
// 30 días por defecto): la copia es la que queda.

const (
	extJSONL = ".jsonl"
	extGZ    = ".jsonl.gz"
)

// idArchivo es lo que se acepta como id de sesión en un nombre de archivo: nada
// de separadores ni «..».
var idArchivo = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// FuenteTranscript dice de dónde sale el transcript original.
type FuenteTranscript struct {
	// ConfigDir es el CLAUDE_CONFIG_DIR de la sesión; vacío = ~/.claude.
	ConfigDir string
	// Sugerida es el transcript_path que Claude manda en los hooks. Solo se usa
	// si cae dentro de <ConfigDir>/projects y se llama <id>.jsonl; si no, se busca
	// <ConfigDir>/projects/*/<id>.jsonl. Nunca se confía en una ruta de fuera.
	Sugerida string
}

func (f FuenteTranscript) base() (string, error) {
	if f.ConfigDir != "" {
		return f.ConfigDir, nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".claude"), nil
}

// localizar devuelve el archivo fuente de la sesión, o ErrSinTranscript.
func (f FuenteTranscript) localizar(sesion string) (string, error) {
	base, err := f.base()
	if err != nil {
		return "", ErrSinTranscript
	}
	proyectos := filepath.Join(base, "projects")
	if f.Sugerida != "" && filepath.Base(f.Sugerida) == sesion+extJSONL {
		if ruta, ok := dentroDe(proyectos, f.Sugerida); ok {
			return ruta, nil
		}
	}
	candidatos, _ := filepath.Glob(filepath.Join(proyectos, "*", sesion+extJSONL))
	for _, c := range candidatos {
		if ruta, ok := dentroDe(proyectos, c); ok {
			return ruta, nil
		}
	}
	return "", ErrSinTranscript
}

// dentroDe resuelve enlaces simbólicos y comprueba que ruta es un archivo
// regular dentro de raiz.
func dentroDe(raiz, ruta string) (string, bool) {
	r, err := filepath.EvalSymlinks(raiz)
	if err != nil {
		return "", false
	}
	p, err := filepath.EvalSymlinks(ruta)
	if err != nil {
		return "", false
	}
	if rel, err := filepath.Rel(r, p); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	if st, err := os.Stat(p); err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	return p, true
}

// rutasCopia devuelve las rutas del .jsonl y del .jsonl.gz de la sesión.
func (s *Servicio) rutasCopia(workspace, sesion string) (jsonl, gz string, err error) {
	if !idArchivo.MatchString(sesion) {
		return "", "", fmt.Errorf("%w: id de sesión %q no apto para archivo", ErrSinTranscript, sesion)
	}
	dir, err := s.Almacenes.DirTranscripts(workspace)
	if err != nil {
		return "", "", err
	}
	return filepath.Join(dir, sesion+extJSONL), filepath.Join(dir, sesion+extGZ), nil
}

// CopiarTranscript lleva a la copia del workspace lo que el transcript original
// tiene de más desde la última copia (Claude solo agrega al final del .jsonl,
// así que basta seguir desde el tamaño ya copiado). Si el original quedó más
// corto que la copia (lo reescribieron), se copia entero de nuevo. Si la sesión
// ya estaba comprimida (se retoma una sesión terminada), se descomprime y se
// sigue. Devuelve la ruta de la copia vigente y anota esa ruta en la sesión.
// Sin original ni copia: ErrSinTranscript.
func (s *Servicio) CopiarTranscript(ctx context.Context, workspace, sesion string, f FuenteTranscript) (string, error) {
	jsonl, gz, err := s.rutasCopia(workspace, sesion)
	if err != nil {
		return "", err
	}
	defer s.bloquear(sesion)()
	ruta, err := s.copiar(jsonl, gz, sesion, f)
	if err != nil {
		return "", err
	}
	return ruta, s.anotarRuta(ctx, workspace, sesion, ruta)
}

// CerrarTranscript hace la copia final y comprime la copia a .jsonl.gz. Es
// idempotente: si ya está comprimida y el original no creció, no hace nada. Si
// el original ya no existe pero queda copia sin comprimir, la comprime.
func (s *Servicio) CerrarTranscript(ctx context.Context, workspace, sesion string, f FuenteTranscript) (string, error) {
	jsonl, gz, err := s.rutasCopia(workspace, sesion)
	if err != nil {
		return "", err
	}
	defer s.bloquear(sesion)()
	if _, err := s.copiar(jsonl, gz, sesion, f); err != nil && !errors.Is(err, ErrSinTranscript) {
		return "", err
	}
	if _, err := os.Stat(jsonl); err == nil {
		if err := comprimir(jsonl, gz); err != nil {
			return "", err
		}
	}
	if _, err := os.Stat(gz); err != nil {
		return "", ErrSinTranscript
	}
	return gz, s.anotarRuta(ctx, workspace, sesion, gz)
}

// AbrirTranscript abre la copia del transcript para leerla, siempre como .jsonl
// (si está comprimida la descomprime al vuelo). ErrSinTranscript si no hay copia.
func (s *Servicio) AbrirTranscript(workspace, sesion string) (io.ReadCloser, error) {
	jsonl, gz, err := s.rutasCopia(workspace, sesion)
	if err != nil {
		return nil, err
	}
	if f, err := os.Open(jsonl); err == nil {
		return f, nil
	}
	f, err := os.Open(gz)
	if err != nil {
		return nil, ErrSinTranscript
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("transcript comprimido ilegible: %w", err)
	}
	return lectorGz{zr, f}, nil
}

type lectorGz struct {
	*gzip.Reader
	f *os.File
}

func (l lectorGz) Close() error { return errors.Join(l.Reader.Close(), l.f.Close()) }

func (s *Servicio) anotarRuta(ctx context.Context, workspace, sesion, ruta string) error {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return err
	}
	if err := mem.FijarTranscript(ctx, sesion, ruta); err != nil && !errors.Is(err, memstore.ErrNoEncontrado) {
		return err
	}
	return nil
}

// copiar es la copia incremental, con el candado de la sesión ya tomado.
func (s *Servicio) copiar(jsonl, gz, sesion string, f FuenteTranscript) (string, error) {
	fuente, err := f.localizar(sesion)
	if err != nil {
		// Sin original: lo que ya se copió sigue valiendo.
		if existe(jsonl) {
			return jsonl, ErrSinTranscript
		}
		return "", err
	}
	st, err := os.Stat(fuente)
	if err != nil {
		return "", err
	}
	tam := st.Size()
	if err := os.MkdirAll(filepath.Dir(jsonl), 0o700); err != nil {
		return "", err
	}

	hecho := int64(0) // bytes del original que la copia ya tiene
	switch {
	case existe(jsonl):
		if hecho = tamano(jsonl); hecho > tam {
			hecho = 0 // el original es más corto que la copia: se rehace
		}
	case existe(gz):
		isz, err := tamanoDescomprimido(gz)
		switch {
		case err == nil && isz == tam:
			return gz, nil // ya comprimida y al día
		case err == nil && isz < tam:
			// Se retomó una sesión terminada: se restaura la copia y se sigue.
			if err := descomprimir(gz, jsonl); err != nil {
				return "", err
			}
			hecho = isz
		default:
			_ = os.Remove(gz) // ilegible o más larga que el original: se rehace
		}
	}
	if err := anexar(jsonl, fuente, hecho); err != nil {
		return "", err
	}
	return jsonl, nil
}

func existe(ruta string) bool {
	st, err := os.Stat(ruta)
	return err == nil && st.Mode().IsRegular()
}

func tamano(ruta string) int64 {
	st, err := os.Stat(ruta)
	if err != nil {
		return 0
	}
	return st.Size()
}

// anexar copia a dst los bytes de src desde desde. Si desde es 0 rehace dst entero.
func anexar(dst, src string, desde int64) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	flags := os.O_WRONLY | os.O_CREATE
	if desde == 0 {
		flags |= os.O_TRUNC
	}
	out, err := os.OpenFile(dst, flags, 0o600)
	if err != nil {
		return err
	}
	if _, err := in.Seek(desde, io.SeekStart); err != nil {
		_ = out.Close()
		return err
	}
	if _, err := out.Seek(desde, io.SeekStart); err != nil {
		_ = out.Close()
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// comprimir escribe gz con el contenido de jsonl (por un temporal y renombrando,
// para no dejar nunca un .gz a medias) y borra jsonl.
func comprimir(jsonl, gz string) error {
	in, err := os.Open(jsonl)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := gz + ".tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(out)
	_, err = io.Copy(zw, in)
	if e := zw.Close(); err == nil {
		err = e
	}
	if e := out.Close(); err == nil {
		err = e
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, gz); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Remove(jsonl)
}

// descomprimir restaura jsonl desde gz y borra gz.
func descomprimir(gz, jsonl string) error {
	in, err := os.Open(gz)
	if err != nil {
		return err
	}
	zr, err := gzip.NewReader(in)
	if err != nil {
		_ = in.Close()
		return err
	}
	out, err := os.OpenFile(jsonl, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		_ = in.Close()
		return err
	}
	_, err = io.Copy(out, zr)
	if e := out.Close(); err == nil {
		err = e
	}
	_ = in.Close()
	if err != nil {
		_ = os.Remove(jsonl)
		return err
	}
	return os.Remove(gz)
}

// tamanoDescomprimido lee el tamaño sin comprimir de un .gz de un solo miembro:
// son los últimos 4 bytes (módulo 2^32; los transcripts no llegan a 4 GB).
func tamanoDescomprimido(gz string) (int64, error) {
	f, err := os.Open(gz)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() < 4 {
		return 0, errors.New("gzip demasiado corto")
	}
	var b [4]byte
	if _, err := f.ReadAt(b[:], st.Size()-4); err != nil {
		return 0, err
	}
	return int64(binary.LittleEndian.Uint32(b[:])), nil
}
