package incrustado

import (
	"errors"
	"testing"
)

// En el repo no hay binarios incrustados (los genera make dist-windows y los
// borra): Abrir debe fallar con ErrNoIncrustado y Hay decir que no.
func TestSinBinarioIncrustado(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		if Hay(arch) {
			t.Skipf("hay un binario incrustado de %s (make dist-windows a medias)", arch)
		}
		if _, err := Abrir(arch); !errors.Is(err, ErrNoIncrustado) {
			t.Errorf("Abrir(%s) = %v, quiero ErrNoIncrustado", arch, err)
		}
	}
}

func TestEsELF(t *testing.T) {
	var cab [20]byte
	copy(cab[:], "\x7fELF")
	cab[4] = 2
	cab[18] = 0x3E
	if !esELF(cab, "amd64") || esELF(cab, "arm64") {
		t.Error("cabecera amd64 mal clasificada")
	}
	cab[18] = 0xB7
	if !esELF(cab, "arm64") || esELF(cab, "amd64") {
		t.Error("cabecera arm64 mal clasificada")
	}
	cab[4] = 1
	if esELF(cab, "arm64") {
		t.Error("un ELF de 32 bits no vale")
	}
}
