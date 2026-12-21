// Package incrustado lleva, dentro del amnesia.exe de Windows, el ejecutable de
// amnesia para Linux que el orquestador copia a una distro WSL al instalarla. Así
// la instalación en Windows es un solo archivo.
//
// `make dist-windows` compila el binario de Linux, lo comprime como
// datos/amnesia-linux-<arch>.gz y compila el .exe con él dentro; luego lo borra
// para que las compilaciones de Linux y de desarrollo no lo lleven. Sin ese
// archivo Abrir devuelve ErrNoIncrustado y el orquestador sigue buscando el
// binario como siempre (variable AMNESIA_LINUX_BINARY o amnesia-linux-<arch>
// junto al .exe).
package incrustado

import (
	"bytes"
	"compress/gzip"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
)

//go:embed all:datos
var datos embed.FS

// ErrNoIncrustado: este ejecutable no lleva el binario de Linux de esa arquitectura.
var ErrNoIncrustado = errors.New("este amnesia.exe no lleva dentro el binario de Linux")

// Hay dice si el ejecutable lleva el binario de Linux de la arquitectura.
func Hay(arch string) bool {
	_, err := fs.Stat(datos, nombre(arch))
	return err == nil
}

// Abrir devuelve el binario de Linux de la arquitectura descomprimido en
// streaming. Comprueba que sea un ELF de 64 bits de esa arquitectura: un paquete
// mal generado no se copia a una distro.
func Abrir(arch string) (io.ReadCloser, error) {
	b, err := datos.ReadFile(nombre(arch))
	if err != nil {
		return nil, fmt.Errorf("%w (%s)", ErrNoIncrustado, arch)
	}
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("binario de Linux incrustado (%s) corrupto: %w", arch, err)
	}
	var cab [20]byte
	if _, err := io.ReadFull(gz, cab[:]); err != nil {
		gz.Close()
		return nil, fmt.Errorf("binario de Linux incrustado (%s) corrupto: %w", arch, err)
	}
	if !esELF(cab, arch) {
		gz.Close()
		return nil, fmt.Errorf("binario de Linux incrustado (%s) no es un ELF de esa arquitectura", arch)
	}
	return &lector{Reader: io.MultiReader(bytes.NewReader(cab[:]), gz), gz: gz}, nil
}

type lector struct {
	io.Reader
	gz *gzip.Reader
}

func (l *lector) Close() error { return l.gz.Close() }

func nombre(arch string) string { return "datos/amnesia-linux-" + arch + ".gz" }

func esELF(cab [20]byte, arch string) bool {
	if string(cab[:4]) != "\x7fELF" || cab[4] != 2 {
		return false
	}
	m := uint16(cab[18]) | uint16(cab[19])<<8
	return (m == 0x3E && arch == "amd64") || (m == 0xB7 && arch == "arm64")
}
